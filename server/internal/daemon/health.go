package daemon

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/repocache"
	"github.com/multica-ai/multica/server/internal/runtimeapps"
	"github.com/multica-ai/multica/server/internal/util"
)

// HealthResponse is returned by the daemon's local health endpoint.
type HealthResponse struct {
	CommandFallbacks int    `json:"command_fallbacks,omitempty"`
	Status           string `json:"status"`
	PID              int    `json:"pid"`
	// OS is the daemon's runtime.GOOS. The desktop app compares it against its
	// own host OS to detect a daemon it cannot manage — e.g. a Windows desktop
	// reaching a Linux daemon inside WSL2 over localhost forwarding. The
	// lifecycle CLI (`daemon start/stop`) acts on the host process namespace,
	// so a foreign-OS daemon can't be started/stopped by the app even though
	// /health is reachable. See #3916.
	OS     string `json:"os"`
	Uptime string `json:"uptime"`
	// Profile names the CLI profile this daemon was started with, empty for
	// the default profile. Health ports are derived by hashing the profile
	// name into a 1000-port range, so two names can collide and a caller has
	// no other way to tell whose daemon answered: `--profile a daemon stop`
	// would happily kill profile b's daemon (#6694).
	//
	// Deliberately NOT omitempty. The empty string is a real answer — "I am
	// the default profile's daemon" — and must stay distinguishable from a
	// pre-#6694 daemon that cannot identify itself at all. Callers key off
	// the field's presence, so collapsing the two would make every default
	// daemon look unidentifiable.
	Profile    string `json:"profile"`
	DaemonID   string `json:"daemon_id"`
	DeviceName string `json:"device_name"`
	ServerURL  string `json:"server_url"`
	CLIVersion string `json:"cli_version"`
	// CLICommit belongs to this running process, not an installed replacement.
	// Empty or unknown values do not attest a revision; never fall back to version.
	CLICommit string `json:"cli_commit"`
	// LaunchedBy is "desktop" when the Electron app spawned this daemon, empty
	// for a standalone one. Already reported to the server on registration;
	// surfaced here so `daemon status` can say who manages the daemon instead
	// of leaving the user to guess why a daemon they never started is running.
	LaunchedBy string `json:"launched_by,omitempty"`
	// Local Desktop settings only. Never include hook definitions or paths.
	CodexInheritUserHooks bool `json:"codex_inherit_user_hooks"`
	CodexHooksEnvOverride bool `json:"codex_hooks_env_override"`
	// Omitted until environment adoption finishes. Desktop must distinguish
	// an unknown snapshot (including older daemons) from a confirmed idle one.
	HasActiveEnvironments *bool `json:"has_active_environments,omitempty"`
	// ActiveTaskCount remains the compatibility/safety count of every claimed
	// handleTask lifecycle. The additive counters split actual provider
	// execution from local-directory parking for throughput and diagnostics.
	ActiveTaskCount       int64 `json:"active_task_count"`
	RunningTaskCount      int64 `json:"running_task_count"`
	ResourceWaitTaskCount int64 `json:"resource_wait_task_count"`
	// Repo maintenance stays a liveness-safe background activity, so health
	// remains HTTP 200/running. These additive counters explain degraded repo
	// checkout capacity to operators without exposing local cache paths.
	RepoMaintenanceActive int `json:"repo_maintenance_active,omitempty"`
	RepoCheckoutWaiters   int `json:"repo_checkout_waiters,omitempty"`
	// Terminal report queue diagnostics are additive and expose only counts and
	// bytes, never payloads or local paths. Failed records require operator
	// attention; pending records are still being replayed automatically.
	PendingTerminalReportCount int      `json:"pending_terminal_report_count"`
	PendingTerminalReportBytes int64    `json:"pending_terminal_report_bytes"`
	FailedTerminalReportCount  int      `json:"failed_terminal_report_count"`
	FailedTerminalReportBytes  int64    `json:"failed_terminal_report_bytes"`
	Agents                     []string `json:"agents"`
	// SkippedAgents maps a provider that WAS discovered on this machine to the
	// reason the last registration round dropped it (version undetectable,
	// below the minimum supported version). Purely diagnostic, and omitted when
	// empty so older consumers see no change.
	//
	// Without it, "CLI not installed" and "CLI installed but rejected" both
	// render as an absent runtime, which is what made GH #6077 unactionable for
	// the reporter (MUL-5439).
	SkippedAgents map[string]string `json:"skipped_agents,omitempty"`
	// ReloadPendingReason explains why the daemon has confirmed a multica
	// version change on disk but hasn't restarted into it yet — it was busy at
	// the last barrier check and will retry when idle. Omitted when empty, so
	// older consumers see no change. Diagnostic only: nothing keys off it.
	ReloadPendingReason string `json:"reload_pending_reason,omitempty"`
	// ClaimsPausedReason explains why the daemon is not claiming new tasks
	// although it is running: the disk it works on is nearly full. Omitted
	// when empty. Diagnostic only, and it names sizes, never a local path.
	ClaimsPausedReason string            `json:"claims_paused_reason,omitempty"`
	Workspaces         []healthWorkspace `json:"workspaces"`
	// ActiveTasks lists sanitized metadata for in-flight tasks owned by this
	// daemon so the Desktop menu bar can display live task details across all
	// workspaces even when no Desktop window is open. Contains no prompts,
	// secrets, or local filesystem paths.
	ActiveTasks []HealthTaskSummary `json:"active_tasks,omitempty"`
	// RecentTasks holds a bounded ring (newest first, up to maxRecentHealthTasks)
	// of recently finished tasks owned by this daemon process.
	RecentTasks []HealthTaskSummary `json:"recent_tasks,omitempty"`
}

// HealthTaskSummary is the sanitized per-task metadata surfaced on local /health.
type HealthTaskSummary struct {
	TaskID          string `json:"task_id"`
	AgentName       string `json:"agent_name"`
	Provider        string `json:"provider,omitempty"`
	Kind            string `json:"kind"`
	Title           string `json:"title"`
	IssueID         string `json:"issue_id,omitempty"`
	IssueIdentifier string `json:"issue_identifier,omitempty"`
	ChatSessionID   string `json:"chat_session_id,omitempty"`
	DocID           string `json:"doc_id,omitempty"`
	AutopilotID     string `json:"autopilot_id,omitempty"`
	WorkspaceSlug   string `json:"workspace_slug,omitempty"`
	Phase           string `json:"phase"`
	StartedAt       string `json:"started_at"`
	CompletedAt     string `json:"completed_at,omitempty"`
	DurationMs      int64  `json:"duration_ms,omitempty"`
}

const (
	maxRecentHealthTasks      = 5
	maxHealthTaskTitleRunes   = 120
	healthTaskPhaseRunning    = "running"
	healthTaskPhaseWaitingDir = "waiting_local_directory"
)

func clampHealthTaskTitle(raw string) string {
	collapsed := strings.Join(strings.Fields(raw), " ")
	runes := []rune(collapsed)
	if len(runes) <= maxHealthTaskTitleRunes {
		return collapsed
	}
	return string(runes[:maxHealthTaskTitleRunes-1]) + "…"
}

func buildHealthTaskSummary(task Task, provider string, startedAt time.Time) HealthTaskSummary {
	agentName := "Agent"
	if task.Agent != nil && strings.TrimSpace(task.Agent.Name) != "" {
		agentName = strings.TrimSpace(task.Agent.Name)
	}

	kind := "agent"
	title := ""
	switch {
	case task.IssueID != "":
		kind = "issue"
		title = clampHealthTaskTitle(task.ThreadName)
		if title == "" {
			title = strings.TrimSpace(task.IssueIdentifier)
		}
	case task.ChatSessionID != "":
		kind = "chat"
		// Use the session's semantic title only; never leak raw untitled
		// message body text on localhost /health.
		if strings.TrimSpace(task.ThreadName) != "" && task.ThreadName != task.ChatMessage {
			title = clampHealthTaskTitle(task.ThreadName)
		}
	case task.DocID != "":
		kind = "doc"
		if strings.TrimSpace(task.DocTitle) != "" {
			title = clampHealthTaskTitle(task.DocTitle)
		} else {
			title = clampHealthTaskTitle(task.ThreadName)
		}
	case task.AutopilotRunID != "" || task.AutopilotID != "":
		kind = "autopilot"
		if strings.TrimSpace(task.AutopilotTitle) != "" {
			title = clampHealthTaskTitle(task.AutopilotTitle)
		} else {
			title = clampHealthTaskTitle(task.ThreadName)
		}
	case task.QuickCreatePrompt != "":
		kind = "quick_create"
		// Keep quick-create prompts off /health; clients render a localized label.
		title = ""
	default:
		title = clampHealthTaskTitle(task.ThreadName)
	}

	return HealthTaskSummary{
		TaskID:          task.ID,
		AgentName:       agentName,
		Provider:        strings.TrimSpace(provider),
		Kind:            kind,
		Title:           title,
		IssueID:         task.IssueID,
		IssueIdentifier: strings.TrimSpace(task.IssueIdentifier),
		ChatSessionID:   task.ChatSessionID,
		DocID:           task.DocID,
		AutopilotID:     task.AutopilotID,
		WorkspaceSlug:   strings.TrimSpace(task.WorkspaceSlug),
		Phase:           healthTaskPhaseRunning,
		StartedAt:       startedAt.UTC().Format(time.RFC3339),
	}
}

func (d *Daemon) beginActiveTaskSummary(task Task, provider string) {
	if task.ID == "" {
		return
	}
	summary := buildHealthTaskSummary(task, provider, time.Now())
	d.taskSummariesMu.Lock()
	if d.activeTaskSummaries == nil {
		d.activeTaskSummaries = make(map[string]HealthTaskSummary)
	}
	d.activeTaskSummaries[task.ID] = summary
	d.taskSummariesMu.Unlock()
}

func (d *Daemon) setActiveTaskPhase(taskID, phase string) {
	if taskID == "" || phase == "" {
		return
	}
	d.taskSummariesMu.Lock()
	if cur, ok := d.activeTaskSummaries[taskID]; ok {
		cur.Phase = phase
		d.activeTaskSummaries[taskID] = cur
	}
	d.taskSummariesMu.Unlock()
}

// finishActiveTaskSummary removes taskID from activeTaskSummaries and, when
// terminalPhase is non-empty ("completed" | "failed" | "cancelled"), prepends
// it to recentTaskSummaries (capped at maxRecentHealthTasks).
func (d *Daemon) finishActiveTaskSummary(taskID, terminalPhase string) {
	if taskID == "" {
		return
	}
	now := time.Now().UTC()
	d.taskSummariesMu.Lock()
	cur, ok := d.activeTaskSummaries[taskID]
	delete(d.activeTaskSummaries, taskID)
	if ok && terminalPhase != "" {
		cur.Phase = terminalPhase
		cur.CompletedAt = now.Format(time.RFC3339)
		if started, err := time.Parse(time.RFC3339, cur.StartedAt); err == nil {
			if dur := now.Sub(started).Milliseconds(); dur >= 0 {
				cur.DurationMs = dur
			}
		}
		// Deduplicate by TaskID and keep newest first, bounded.
		next := make([]HealthTaskSummary, 0, maxRecentHealthTasks)
		next = append(next, cur)
		for _, prev := range d.recentTaskSummaries {
			if prev.TaskID == cur.TaskID {
				continue
			}
			if len(next) >= maxRecentHealthTasks {
				break
			}
			next = append(next, prev)
		}
		d.recentTaskSummaries = next
	}
	d.taskSummariesMu.Unlock()
}

func (d *Daemon) snapshotTaskSummaries() (active []HealthTaskSummary, recent []HealthTaskSummary) {
	d.taskSummariesMu.RLock()
	if len(d.activeTaskSummaries) > 0 {
		active = make([]HealthTaskSummary, 0, len(d.activeTaskSummaries))
		for _, item := range d.activeTaskSummaries {
			active = append(active, item)
		}
	}
	if len(d.recentTaskSummaries) > 0 {
		recent = make([]HealthTaskSummary, len(d.recentTaskSummaries))
		copy(recent, d.recentTaskSummaries)
	}
	d.taskSummariesMu.RUnlock()

	if len(active) > 1 {
		sort.Slice(active, func(i, j int) bool {
			if active[i].StartedAt != active[j].StartedAt {
				return active[i].StartedAt < active[j].StartedAt
			}
			return active[i].TaskID < active[j].TaskID
		})
	}
	return active, recent
}

type healthWorkspace struct {
	ID       string   `json:"id"`
	Runtimes []string `json:"runtimes"`
}

type drainResponse struct {
	Generation       uint64 `json:"generation"`
	Status           string `json:"status"`
	ActiveTaskCount  int64  `json:"active_task_count"`
	RunningTaskCount int64  `json:"running_task_count"`
	ClaimsInFlight   int    `json:"claims_in_flight"`
	StartedPaused    bool   `json:"started_paused,omitempty"`
	// ClaimsPausedReason reports the independent disk guard, not the drain state.
	ClaimsPausedReason string `json:"claims_paused_reason,omitempty"`
}

type drainRequest struct {
	TimeoutMS int `json:"timeout_ms"`
}

// listenHealth binds the health port for callers without a prebound listener.
func (d *Daemon) listenHealth() (net.Listener, error) {
	addr := fmt.Sprintf("127.0.0.1:%d", d.cfg.HealthPort)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("bind health port %s: %w", addr, err)
	}
	return ln, nil
}

// repoCheckoutRequest is the body of a POST /repo/checkout request.
type repoCheckoutRequest struct {
	URL          string `json:"url"`
	WorkspaceID  string `json:"workspace_id"`
	WorkDir      string `json:"workdir"`
	Ref          string `json:"ref,omitempty"`
	AgentName    string `json:"agent_name"`
	TaskID       string `json:"task_id"`
	CheckoutMode string `json:"checkout_mode,omitempty"`
	// RetryBusy is sent by clients that understand 503 + Retry-After. Older
	// clients omit it and retain their historical unbounded lock-wait behavior.
	RetryBusy bool `json:"retry_busy,omitempty"`
	// Fresh asks to discard an existing checkout's uncommitted changes and
	// untracked files and start over on a new branch (`multica repo checkout
	// --fresh`). Without it an existing checkout that holds work is kept; older
	// daemons ignore the field and always start over.
	Fresh bool `json:"fresh,omitempty"`
	// SparsePaths optionally overrides repository/project sparse-checkout
	// defaults for this checkout (`multica repo checkout --sparse-paths`).
	SparsePaths []string `json:"sparse_paths,omitempty"`
	// NoSparse explicitly requests a full checkout, bypassing any project or
	// workspace default sparse paths (`multica repo checkout --no-sparse`).
	NoSparse bool `json:"no_sparse,omitempty"`
}

type activeRepoCheckoutTask struct {
	WorkspaceID          string
	TaskID               string
	IssueID              string
	AgentID              string
	AgentName            string
	WorkDir              string
	RuntimeMode          string
	RuntimeOwnerID       string
	AccountableUserID    string
	InitiatorID          string
	InitiatorName        string
	InitiatorGitHubLogin string
	InitiatorGitName     string
	InitiatorGitEmail    string
	AgentGitIdentityMode string
	GitHubBotName        string
	GitHubBotEmail       string
	RuntimeID            string
	ConnectedApps        []runtimeapps.ConnectedApp
	AppsGatewayToken     string
	TaskCtx              context.Context
	turnCancel           context.CancelFunc
}

// registerActiveRepoCheckoutTask binds checkout identity to the active task.
// The token prevents unauthenticated localhost callers from choosing another
// task's identity or workdir. It is not an OS-user isolation boundary: another
// process that can steal the child's environment token can authenticate as
// that task and already holds its API credential.
func (d *Daemon) registerActiveRepoCheckoutTask(token string, task activeRepoCheckoutTask) {
	parentCtx := task.TaskCtx
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	turnCtx, turnCancel := context.WithCancel(parentCtx)
	task.TaskCtx = turnCtx
	task.turnCancel = turnCancel

	d.repoCheckoutTasksMu.Lock()
	defer d.repoCheckoutTasksMu.Unlock()
	if d.repoCheckoutTasks == nil {
		d.repoCheckoutTasks = make(map[string]activeRepoCheckoutTask)
	}
	if prev, exists := d.repoCheckoutTasks[token]; exists && prev.turnCancel != nil {
		prev.turnCancel()
	}
	d.repoCheckoutTasks[token] = task
}

func (d *Daemon) clearActiveRepoCheckoutTask(token string) {
	d.repoCheckoutTasksMu.Lock()
	removed, ok := d.repoCheckoutTasks[token]
	delete(d.repoCheckoutTasks, token)
	if ok && removed.turnCancel != nil {
		removed.turnCancel()
	}
	if ok && removed.TaskID != "" {
		d.clearGHRepoTokensForTask(removed.TaskID)
	}
	d.repoCheckoutTasksMu.Unlock()
	if ok && removed.TaskID != "" {
		d.unregisterLarkProxyTask(removed.TaskID)
	}
}

// registerLarkProxyIfTaskActive atomically verifies under repoCheckoutTasksMu
// that bearerToken still belongs to an active taskID whose turn context is not
// cancelled, and registers its daemon Lark proxy route while holding that read
// lock so a concurrent clearActiveRepoCheckoutTask cannot race past registration
// and leave an orphaned route behind.
func (d *Daemon) registerLarkProxyIfTaskActive(
	bearerToken, taskID, proxyURL, gatewayToken string,
) (larkProxyBinding, bool, error) {
	d.repoCheckoutTasksMu.RLock()
	defer d.repoCheckoutTasksMu.RUnlock()
	cur, ok := d.repoCheckoutTasks[bearerToken]
	if !ok || cur.TaskID != taskID || cur.TaskCtx == nil || cur.TaskCtx.Err() != nil {
		return larkProxyBinding{}, false, nil
	}
	binding, err := d.ensureLarkProxy().RegisterTask(cur.TaskCtx, taskID, proxyURL, gatewayToken)
	if err != nil {
		return larkProxyBinding{}, true, err
	}
	return binding, true, nil
}

// repoCheckoutAuthResult distinguishes the two ways /repo/checkout auth fails.
// They look identical to a caller but have completely different fixes, and
// collapsing them into one 401 is what made #7520 take 13 hours to diagnose.
type repoCheckoutAuthResult int

const (
	repoCheckoutAuthOK repoCheckoutAuthResult = iota
	// repoCheckoutAuthNoCredential: the request carried no usable Authorization
	// header. The current CLI always sends one, so in practice this is a
	// `multica` binary older than repoCheckoutMinCLIVersion — a permanent
	// failure that no retry fixes.
	repoCheckoutAuthNoCredential
	// repoCheckoutAuthUnknownCredential: a token was presented but is not bound
	// to a task running in THIS daemon — the task already finished, or the
	// daemon restarted while the agent process kept running.
	repoCheckoutAuthUnknownCredential
)

// repoCheckoutMinCLIVersion is the first release whose `multica repo checkout`
// sends the Authorization header this endpoint requires. The header and the
// check landed in the same commit (#7205), so every older CLI is rejected here
// no matter how healthy the task is.
const repoCheckoutMinCLIVersion = "v0.4.30"

func (d *Daemon) activeRepoCheckoutTask(r *http.Request) (activeRepoCheckoutTask, repoCheckoutAuthResult) {
	task, _, authResult := d.activeRepoCheckoutTaskWithToken(r)
	return task, authResult
}

func (d *Daemon) activeRepoCheckoutTaskWithToken(r *http.Request) (activeRepoCheckoutTask, string, repoCheckoutAuthResult) {
	const bearer = "Bearer "
	header := strings.TrimSpace(r.Header.Get("Authorization"))
	if !strings.HasPrefix(header, bearer) {
		return activeRepoCheckoutTask{}, "", repoCheckoutAuthNoCredential
	}
	token := strings.TrimSpace(strings.TrimPrefix(header, bearer))
	if token == "" {
		return activeRepoCheckoutTask{}, "", repoCheckoutAuthNoCredential
	}
	d.repoCheckoutTasksMu.RLock()
	task, ok := d.repoCheckoutTasks[token]
	d.repoCheckoutTasksMu.RUnlock()
	if !ok {
		return activeRepoCheckoutTask{}, "", repoCheckoutAuthUnknownCredential
	}
	return task, token, repoCheckoutAuthOK
}

// repoCheckoutListBinariesCommand names the platform's "show every copy on
// PATH" command. The whole point of the rejection is that the caller ran the
// wrong binary, so handing them a command their shell does not have just moves
// the dead end.
func repoCheckoutListBinariesCommand() string {
	if runtime.GOOS == "windows" {
		return "where.exe multica"
	}
	return "which -a multica"
}

// repoCheckoutAuthErrorMessage builds the rejection body. It has to be
// self-explanatory: the caller is an agent inside a task, and the CLI prints
// this string as the whole failure. Anything it does not say has to be
// reconstructed from daemon logs the agent cannot read.
//
// Compatibility advice deliberately lives HERE rather than in the CLI. The
// population that hits repoCheckoutAuthNoCredential is, by definition, running
// a CLI too old to have received any client-side fix; the daemon is the only
// component on this path guaranteed to be current.
//
// Every claim here has to survive Windows and Linux as well as macOS, and has
// to be true rather than merely likely — advice that is wrong on the reader's
// platform, or that asserts a version match nobody verified, recreates exactly
// the misdirection this message exists to end.
func (d *Daemon) repoCheckoutAuthErrorMessage(result repoCheckoutAuthResult) string {
	if result == repoCheckoutAuthUnknownCredential {
		return "repo checkout credential is not bound to a task running in this daemon: " +
			"the task it belongs to has already finished, or the daemon restarted after this agent started. " +
			"Repo checkout is only available while the task that owns this workdir is still running."
	}

	var b strings.Builder
	b.WriteString("repo checkout requires an active task credential, and this request carried none. ")
	b.WriteString("The multica CLI has sent that credential since ")
	b.WriteString(repoCheckoutMinCLIVersion)
	b.WriteString(", so this request came from an older `multica` binary")
	if daemonVersion := strings.TrimSpace(d.cfg.CLIVersion); daemonVersion != "" {
		b.WriteString(" (this daemon runs ")
		b.WriteString(daemonVersion)
		b.WriteString(")")
	}
	b.WriteString(" and will fail every time, not intermittently. List every copy on PATH with `")
	b.WriteString(repoCheckoutListBinariesCommand())
	b.WriteString("`, check each one's version, then upgrade the stale one with `multica update`")
	b.WriteString(" — it handles Homebrew and direct installs on every platform.")
	// os.Executable() reports where this process was STARTED from, which is not
	// a promise about the bytes on disk now: the daemon deliberately supports a
	// binary being replaced out of band while a restart is deferred (see
	// trySelfReload). Claiming a version match here could hand a version-skew
	// victim a second stale binary, so state the provenance and let the reader
	// verify the version.
	if selfBin, err := resolveSelfExecutable(); err == nil {
		b.WriteString(" This daemon started from ")
		b.WriteString(selfBin)
		if pending := d.reloadPending(); pending != "" {
			b.WriteString(", whose on-disk copy has since changed (")
			b.WriteString(pending)
			b.WriteString(")")
		}
		b.WriteString("; check that copy's version before running it directly.")
	}
	return b.String()
}

// writeRepoCheckoutAuthError rejects the request and leaves a trace in
// daemon.log. Before this, the 401 branch logged nothing at all, so a failure
// the agent saw on stderr was invisible to whoever went looking for it (#7520).
// The token is never logged: it is a live task credential.
func (d *Daemon) writeRepoCheckoutAuthError(w http.ResponseWriter, result repoCheckoutAuthResult) {
	message := d.repoCheckoutAuthErrorMessage(result)
	reason := "no_credential"
	if result == repoCheckoutAuthUnknownCredential {
		reason = "unknown_credential"
	}
	d.logger.Warn("repo checkout rejected",
		"reason", reason,
		"min_cli_version", repoCheckoutMinCLIVersion,
		"daemon_version", d.cfg.CLIVersion,
	)
	http.Error(w, message, http.StatusUnauthorized)
}

// authorizeRepoCheckoutWorkDir proves the requested checkout directory lies
// inside the active task's workdir and returns its resolved form. Both sides
// are resolved the way the kernel opens them — util.ResolveSymlinks, not
// filepath.EvalSymlinks, which on Windows cannot pass through a directory
// junction: a workspaces root moved to another drive and left behind as a
// junction made every checkout fail here (#8946). Any path that cannot be
// resolved is refused; the error says which side and why, because the caller
// surfaces it instead of a bare "not owned".
func authorizeRepoCheckoutWorkDir(activeRoot, requested string) (string, error) {
	_, workdir, err := resolveRepoCheckoutWorkDir(activeRoot, requested)
	return workdir, err
}

// resolveRepoCheckoutWorkDir is authorizeRepoCheckoutWorkDir that also returns
// the resolved task root.
func resolveRepoCheckoutWorkDir(activeRoot, requested string) (root, workdir string, err error) {
	root, err = filepath.Abs(activeRoot)
	if err == nil {
		root, err = util.ResolveSymlinks(root)
	}
	if err != nil {
		return "", "", fmt.Errorf("resolve active task workdir: %w", err)
	}
	workdir, err = filepath.Abs(requested)
	if err == nil {
		workdir, err = util.ResolveSymlinks(workdir)
	}
	if err != nil {
		return "", "", fmt.Errorf("resolve requested workdir: %w", err)
	}
	rel, err := filepath.Rel(root, workdir)
	if err != nil || !filepath.IsLocal(rel) {
		return "", "", fmt.Errorf("%s is outside the active task workdir %s", workdir, root)
	}
	return root, workdir, nil
}

// checkoutWorkDirOutsideOwnCheckout returns the directory a checkout of the
// repository cached at barePath, requested from workdir, belongs in: the
// parent of the outermost checkout of that same repository between root
// (exclusive) and workdir (inclusive), or workdir itself when it is not inside
// one. The CLI sends the agent's shell directory, which persists across
// commands, so re-running checkout from inside an existing checkout would
// otherwise create a second worktree nested in it — one a later `git add -A`
// in the outer checkout commits as an embedded repository (MUL-9099).
// Climbing out makes the re-run land on the existing checkout and reuse it.
// Checkouts of other repositories are not climbed out of, so checking one
// repository out inside another still places it there.
// Both paths must already be resolved, with workdir inside root.
func checkoutWorkDirOutsideOwnCheckout(ctx context.Context, root, workdir, barePath string) string {
	rel, err := filepath.Rel(root, workdir)
	if err != nil || rel == "." || barePath == "" {
		return workdir
	}
	dir := root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		dir = filepath.Join(dir, part)
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err != nil {
			continue
		}
		if repocache.CheckoutBelongsTo(ctx, barePath, dir) {
			return filepath.Dir(dir)
		}
	}
	return workdir
}

const (
	repoCheckoutLockWaitTimeout = 10 * time.Second
	repoCheckoutRetryAfter      = 2 * time.Second
	repoCheckoutRetryHeader     = "X-Multica-Retryable"
	repoCheckoutRetryValueBusy  = "repo-busy"
)

// healthHandler returns the /health HTTP handler. Extracted from serveHealth
// so tests can exercise it without spinning up a listener.
func (d *Daemon) healthHandler(startedAt time.Time) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		d.mu.Lock()
		var wsList []healthWorkspace
		for id, ws := range d.workspaces {
			wsList = append(wsList, healthWorkspace{
				ID:       id,
				Runtimes: ws.runtimeIDs,
			})
		}
		d.mu.Unlock()

		agents := make([]string, 0, len(d.agents()))
		for name := range d.agents() {
			agents = append(agents, name)
		}

		// "starting" until preflight (PAT renew + initial workspace sync +
		// runtime registration) completes; "running" once the daemon can
		// actually claim tasks. The health port is bound before preflight for
		// liveness/diagnostics, so callers must not treat a reachable endpoint
		// as ready — they gate on this status. Consumers that only know
		// "running" (older CLI/desktop) safely treat "starting" as not-ready.
		status := "starting"
		if d.ready.Load() {
			status = "running"
		}

		activeSummaries, recentSummaries := d.snapshotTaskSummaries()

		resp := HealthResponse{
			Status:                status,
			PID:                   os.Getpid(),
			OS:                    runtime.GOOS,
			Uptime:                time.Since(startedAt).Truncate(time.Second).String(),
			Profile:               d.cfg.Profile,
			LaunchedBy:            d.cfg.LaunchedBy,
			DaemonID:              d.cfg.DaemonID,
			DeviceName:            d.cfg.DeviceName,
			ServerURL:             d.cfg.ServerBaseURL,
			CLIVersion:            d.cfg.CLIVersion,
			CLICommit:             d.cfg.CLICommit,
			CodexInheritUserHooks: d.cfg.CodexInheritUserHooks,
			CodexHooksEnvOverride: d.cfg.CodexHooksEnvOverride,
			ActiveTaskCount:       d.activeTasks.Load(),
			RunningTaskCount:      d.runningTasks.Load(),
			ResourceWaitTaskCount: d.resourceWaitTasks.Load(),
			Agents:                agents,
			SkippedAgents:         d.skippedAgentsSnapshot(),

			CommandFallbacks:    d.fallbackCount(),
			ReloadPendingReason: d.reloadPending(),
			ClaimsPausedReason:  d.claimsPausedForDisk(),
			Workspaces:          wsList,
			ActiveTasks:         activeSummaries,
			RecentTasks:         recentSummaries,
		}
		if d.environments == nil || d.environments.initialized.Load() {
			active := d.environments.hasActive()
			resp.HasActiveEnvironments = &active
		}
		if reporter, ok := d.repoCache.(interface{ Activity() repocache.Activity }); ok {
			activity := reporter.Activity()
			resp.RepoMaintenanceActive = activity.MaintenanceActive
			resp.RepoCheckoutWaiters = activity.ForegroundWaiters
		}
		if stats, err := d.terminalReports.stats(); err != nil {
			d.logger.Warn("health: scan terminal report queue", "error", err)
		} else {
			resp.PendingTerminalReportCount = stats.PendingCount
			resp.PendingTerminalReportBytes = stats.PendingBytes
			resp.FailedTerminalReportCount = stats.FailedCount
			resp.FailedTerminalReportBytes = stats.FailedBytes
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(resp)
	}
}

// shutdownHandler triggers a graceful daemon shutdown by cancelling the
// top-level context. Used by `multica daemon stop` so we don't depend on
// OS-signal delivery, which is unreliable on Windows once the daemon is
// spawned with DETACHED_PROCESS (no shared console with the stop caller).
// The listener is bound to 127.0.0.1 only, so only local processes can hit
// this endpoint.
func (d *Daemon) shutdownHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(map[string]string{"status": "shutting down"})
		if d.cancelFunc != nil {
			// Cancel asynchronously so the response flushes first; otherwise
			// srv.Close() races with the writer.
			go d.cancelFunc()
		}
	}
}

// drainSnapshot returns the externally visible admission state.
func (d *Daemon) drainSnapshot() drainResponse {
	d.claimMu.Lock()
	paused := d.drainPaused
	generation := d.drainGeneration
	claims := d.claimsInFlight
	startedPaused := d.startedPaused
	d.claimMu.Unlock()
	active := d.activeTasks.Load()
	status := "running"
	if paused {
		status = "draining"
		if claims == 0 && active == 0 {
			status = "drained"
		}
	}
	return drainResponse{
		Generation:         generation,
		Status:             status,
		ActiveTaskCount:    active,
		RunningTaskCount:   d.runningTasks.Load(),
		ClaimsInFlight:     claims,
		StartedPaused:      startedPaused,
		ClaimsPausedReason: d.claimsPausedForDisk(),
	}
}

// startPausedWarnInterval is how often a daemon that started paused reminds
// the operator that it is not claiming runs.
const startPausedWarnInterval = 5 * time.Minute

// warnWhileStartPaused logs a warning until the start pause is lifted, so a
// daemon left paused after maintenance is visible in its logs.
func (d *Daemon) warnWhileStartPaused(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		d.claimMu.Lock()
		paused := d.startedPaused
		d.claimMu.Unlock()
		if !paused {
			return
		}
		d.logger.Warn("daemon started paused and is not claiming runs; POST /resume on the health port to start")
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// endDrain lifts the operator pause if it still belongs to generation and no
// request has reported it as drained yet, so a stale timeout or a caller that
// went away cannot cancel a newer drain or one the operator already relies on.
func (d *Daemon) endDrain(generation uint64) {
	d.claimMu.Lock()
	if d.drainPaused && d.drainGeneration == generation && !d.drainHeld {
		d.drainPaused = false
	}
	d.claimMu.Unlock()
}

// holdDrain records that generation reached drained. It returns false when
// that generation was already lifted, in which case the caller must not
// report success.
func (d *Daemon) holdDrain(ctx context.Context, generation uint64) bool {
	d.claimMu.Lock()
	defer d.claimMu.Unlock()
	if ctx.Err() != nil || !d.drainPaused || d.drainGeneration != generation {
		return false
	}
	if d.claimsInFlight != 0 || d.activeTasks.Load() != 0 {
		return false
	}
	d.drainHeld = true
	return true
}

// authorizeControl gates the admission-control writes. With
// MULTICA_DAEMON_CONTROL_TOKEN_FILE set, a request must carry
// "Authorization: Bearer <file contents>"; the file is read on every request
// so it can be rotated without a restart, and an unreadable or empty file
// rejects everything. Without it the endpoints rely on the loopback bind
// only, which also lets processes started by tasks reach them.
func (d *Daemon) authorizeControl(w http.ResponseWriter, r *http.Request) bool {
	path := d.cfg.ControlTokenFile
	if path == "" {
		return true
	}
	raw, err := os.ReadFile(path)
	want := strings.TrimSpace(string(raw))
	if err != nil || want == "" {
		http.Error(w, "admission control unavailable", http.StatusServiceUnavailable)
		return false
	}
	got, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok || subtle.ConstantTimeCompare([]byte(strings.TrimSpace(got)), []byte(want)) != 1 {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}

// drainHandler pauses admission and waits until no claim is in flight and no
// claimed task is still running. Running tasks are never interrupted. If the
// wait times out or the caller goes away before any request has seen the
// drain complete, admission resumes automatically so an abandoned drain
// cannot leave the runtime idle forever. Once a request reports drained, the
// pause holds until POST /resume or process exit; repeated requests join the
// same generation. It is local-only: serveHealth binds only to loopback.
func (d *Daemon) drainHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(d.drainSnapshot())
			return
		}
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !d.authorizeControl(w, r) {
			return
		}
		req := drainRequest{TimeoutMS: 30000}
		if r.Body != nil {
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
				http.Error(w, "invalid request body", http.StatusBadRequest)
				return
			}
		}
		if req.TimeoutMS <= 0 {
			req.TimeoutMS = 30000
		}
		if req.TimeoutMS > 60*60*1000 {
			req.TimeoutMS = 60 * 60 * 1000
		}
		d.claimMu.Lock()
		if !d.drainPaused {
			d.drainPaused = true
			d.drainHeld = false
			d.drainGeneration++
		}
		generation := d.drainGeneration
		d.claimMu.Unlock()

		deadline := time.NewTimer(time.Duration(req.TimeoutMS) * time.Millisecond)
		defer deadline.Stop()
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			snapshot := d.drainSnapshot()
			if snapshot.Generation != generation || snapshot.Status == "running" {
				// Resumed (or superseded) while waiting.
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusConflict)
				_ = json.NewEncoder(w).Encode(snapshot)
				return
			}
			if snapshot.Status == "drained" && d.holdDrain(r.Context(), generation) {
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(snapshot)
				return
			}
			select {
			case <-r.Context().Done():
				d.endDrain(generation)
				return
			case <-deadline.C:
				d.endDrain(generation)
				snapshot = d.drainSnapshot()
				if snapshot.Generation == generation && snapshot.Status == "drained" {
					// Another request completed this generation first; it holds.
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(snapshot)
					return
				}
				snapshot.Status = "timeout"
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusRequestTimeout)
				_ = json.NewEncoder(w).Encode(snapshot)
				return
			case <-ticker.C:
			}
		}
	}
}

// resumeHandler lifts the operator drain. It never touches the auto-update
// barrier.
func (d *Daemon) resumeHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if !d.authorizeControl(w, r) {
			return
		}
		d.claimMu.Lock()
		d.drainPaused = false
		d.drainHeld = false
		d.startedPaused = false
		d.claimMu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(d.drainSnapshot())
	}
}

// gcHandler runs an on-demand GC cycle (or dry-run preview) inside the live
// daemon process so active tasks, running local environments, and repo locks
// are respected atomically. Bound to 127.0.0.1 only.
func (d *Daemon) gcHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		var opts ManualGCOptions
		if r.Body != nil {
			dec := json.NewDecoder(r.Body)
			if err := dec.Decode(&opts); err != nil && !errors.Is(err, io.EOF) {
				http.Error(w, "invalid request body: "+err.Error(), http.StatusBadRequest)
				return
			}
		}
		if opts.HasMaxBytes && opts.MaxBytes < 0 {
			http.Error(w, "max_bytes must be >= 0", http.StatusBadRequest)
			return
		}
		report := d.RunManualGC(r.Context(), opts)
		report.ViaDaemon = true
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(report)
	}
}

// serveHealth runs the health HTTP server on the given listener.
// Blocks until ctx is cancelled.
func (d *Daemon) serveHealth(ctx context.Context, ln net.Listener, startedAt time.Time) {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", d.healthHandler(startedAt))
	mux.HandleFunc("/shutdown", d.shutdownHandler())
	mux.HandleFunc("/drain", d.drainHandler())
	mux.HandleFunc("/resume", d.resumeHandler())
	mux.HandleFunc("/gc", d.gcHandler())
	mux.HandleFunc("/disk-usage", d.diskUsageHandler())
	mux.HandleFunc("/storage/clean", d.storageCleanHandler())
	mux.HandleFunc("/repo/checkout", d.repoCheckoutHandler())
	mux.HandleFunc("/repo/git-credential", d.gitCredentialHandler())
	mux.HandleFunc("/repo/gh-auth", d.ghAuthHandler())
	mux.HandleFunc("/repo/gh-sync-pr", d.ghSyncPRHandler())
	mux.HandleFunc("/environments/start", d.environmentStartHandler())
	mux.HandleFunc("/environments/stop", d.environmentStopHandler())
	mux.HandleFunc("/environments/list", d.environmentListHandler())
	mux.HandleFunc("/environments/focus", d.environmentFocusHandler())
	mux.HandleFunc("/apps/cli/list", d.cliAppsListHandler())
	mux.HandleFunc("/apps/cli/activate", d.cliAppsActivateHandler())

	srv := &http.Server{Handler: mux}

	go func() {
		<-ctx.Done()
		srv.Close()
	}()

	d.logger.Info("health server listening", "addr", ln.Addr().String())
	// net.ErrClosed is a shutdown too: when startup fails, run closes the
	// listener on return, before the context is cancelled.
	if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
		d.logger.Warn("health server error", "error", err)
	}
}

func (d *Daemon) repoCheckoutHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		activeTask, authResult := d.activeRepoCheckoutTask(r)
		if authResult != repoCheckoutAuthOK {
			d.writeRepoCheckoutAuthError(w, authResult)
			return
		}

		var req repoCheckoutRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "invalid request body: "+err.Error(), http.StatusBadRequest)
			return
		}
		req.URL = strings.TrimSpace(req.URL)
		if req.URL == "" {
			http.Error(w, "url is required", http.StatusBadRequest)
			return
		}
		if req.WorkspaceID == "" {
			http.Error(w, "workspace_id is required", http.StatusBadRequest)
			return
		}
		if req.WorkDir == "" {
			http.Error(w, "workdir is required", http.StatusBadRequest)
			return
		}
		if req.CheckoutMode != "" && req.CheckoutMode != repoCheckoutModeIsolated {
			http.Error(w, "invalid checkout_mode", http.StatusBadRequest)
			return
		}
		if req.NoSparse && len(req.SparsePaths) > 0 {
			http.Error(w, "no_sparse cannot be combined with sparse_paths", http.StatusBadRequest)
			return
		}
		reqSparsePaths, sparseErr := repocache.NormalizeSparsePaths(req.SparsePaths)
		if sparseErr != nil {
			http.Error(w, sparseErr.Error(), http.StatusBadRequest)
			return
		}
		if req.WorkspaceID != activeTask.WorkspaceID || req.TaskID != activeTask.TaskID {
			http.Error(w, "repo checkout task context does not match the active task", http.StatusForbidden)
			return
		}
		taskRoot, authorizedWorkDir, authErr := resolveRepoCheckoutWorkDir(activeTask.WorkDir, req.WorkDir)
		if authErr != nil {
			// The reason goes to both the agent and daemon.log: a refusal that
			// says only "not owned" sent #8946 looking at ownership when the
			// real failure was resolving a junctioned path. Both paths come from
			// the requesting task — its own workdir and the path it sent — so
			// the message tells it nothing it could not read for itself.
			d.logger.Warn("repo checkout rejected",
				"reason", "workdir_not_owned",
				"task_id", activeTask.TaskID,
				"error", authErr,
			)
			http.Error(w, "repo checkout workdir is not owned by the active task: "+authErr.Error(), http.StatusForbidden)
			return
		}
		// Identity is derived from the token-bound active task. AgentName and the
		// other caller-supplied fields are compatibility inputs only and never
		// decide branch ownership.
		req.WorkspaceID = activeTask.WorkspaceID
		req.TaskID = activeTask.TaskID
		req.AgentName = activeTask.AgentName

		if d.repoCache == nil {
			http.Error(w, "repo cache not initialized", http.StatusInternalServerError)
			return
		}

		// In Managed Bot mode the cache clone and refresh fetch authenticate
		// with the workspace GitHub App token, so a runtime with no host GitHub
		// credentials can still check out a private repository
		// (multica-ai/multica#12723). The identity mode is decided only after
		// ensureRepoReady has refreshed the workspace settings: the clone asks
		// for credentials from inside readiness, after that refresh, and the
		// worktree below uses the same refreshed mode. The token is minted at
		// most once per checkout and reused for the worktree's identity.
		var managedToken *managedRepoToken
		checkoutCtx := r.Context()
		if d.client != nil {
			managedToken = &managedRepoToken{client: d.client, workspaceID: req.WorkspaceID}
			checkoutCtx = repocache.WithRemoteAuth(checkoutCtx, d.managedCacheRemoteAuth(managedToken, activeTask, req.URL))
		}

		registeredURL, err := d.ensureRepoReady(checkoutCtx, req.WorkspaceID, req.URL)
		if err != nil {
			if r.Context().Err() != nil {
				d.logger.Debug("repo checkout readiness cancelled", "url", req.URL, "error", err)
				return
			}
			if tokenErr := managedToken.failure(); tokenErr != nil {
				// The clone most likely failed for want of the token; report
				// the cause the user can act on rather than Git's prompt error.
				d.logger.Warn("repo checkout: failed to resolve managed GitHub App token for cache sync",
					"workspace_id", req.WorkspaceID,
					"task_id", activeTask.TaskID,
					"error", tokenErr,
					"sync_error", err,
				)
				http.Error(w, "failed to verify workspace GitHub App repository access: "+tokenErr.Error(), http.StatusBadGateway)
				return
			}
			statusCode := http.StatusInternalServerError
			if errors.Is(err, ErrRepoNotConfigured) {
				statusCode = http.StatusBadRequest
			}
			d.logger.Error("repo checkout readiness failed", "workspace_id", req.WorkspaceID, "url", req.URL, "error", err)
			http.Error(w, err.Error(), statusCode)
			return
		}
		req.URL = registeredURL
		effectiveGitMode := d.checkoutGitIdentityMode(activeTask)
		if effectiveGitMode != "bot" {
			checkoutCtx = r.Context()
		}

		req.WorkDir = checkoutWorkDirOutsideOwnCheckout(r.Context(), taskRoot, authorizedWorkDir, d.repoCache.Lookup(req.WorkspaceID, req.URL))
		if req.WorkDir != authorizedWorkDir {
			d.logger.Info("repo checkout: requested workdir is inside a checkout of this repository, using its parent",
				"task_id", activeTask.TaskID,
				"requested", authorizedWorkDir,
				"workdir", req.WorkDir,
			)
		}

		checkoutRef := strings.TrimSpace(req.Ref)
		if checkoutRef == "" {
			checkoutRef = d.taskRepoDefaultRef(req.WorkspaceID, req.TaskID, req.URL)
		}

		// Resolution precedence:
		// --no-sparse > CLI --sparse-paths > project github_repo.sparse_paths > workspace repo sparse_paths > full checkout.
		var sparsePaths []string
		if !req.NoSparse {
			if len(reqSparsePaths) > 0 {
				sparsePaths = reqSparsePaths
			} else {
				sparsePaths = d.taskRepoDefaultSparsePaths(req.WorkspaceID, req.TaskID, req.URL)
			}
		}

		var gitIdentity *repocache.GitIdentityConfig
		if effectiveGitMode == "bot" && managedToken != nil {
			tokenResp, tokenErr := managedToken.get(r.Context(), req.URL)
			if tokenErr != nil {
				d.logger.Warn("repo checkout: failed to resolve managed GitHub App token",
					"workspace_id", req.WorkspaceID,
					"task_id", activeTask.TaskID,
					"error", tokenErr,
				)
				http.Error(w, "failed to verify workspace GitHub App repository access: "+tokenErr.Error(), http.StatusBadGateway)
				return
			}
			if tokenResp != nil && tokenResp.Managed {
				authorName := strings.TrimSpace(req.AgentName)
				if authorName == "" {
					authorName = "Multica Agent"
				} else {
					authorName = authorName + " (Multica)"
				}
				botLogin := strings.TrimSpace(tokenResp.BotLogin)
				if botLogin == "" {
					botLogin = strings.TrimSpace(activeTask.GitHubBotName)
				}
				if botLogin == "" {
					botLogin = "multica[bot]"
				}
				botEmail := strings.TrimSpace(tokenResp.BotEmail)
				if botEmail == "" {
					botEmail = strings.TrimSpace(activeTask.GitHubBotEmail)
				}
				if botEmail == "" {
					botEmail = "github@multica.ai"
				}
				trailer := repocache.CoAuthorTrailerNone
				if email := strings.TrimSpace(activeTask.InitiatorGitEmail); email != "" {
					coName := strings.TrimSpace(activeTask.InitiatorGitName)
					if coName == "" {
						coName = strings.TrimSpace(activeTask.InitiatorName)
					}
					if coName == "" {
						coName = strings.TrimSpace(activeTask.InitiatorGitHubLogin)
					}
					if coName != "" {
						trailer = fmt.Sprintf("Co-authored-by: %s <%s>", coName, email)
					}
				}
				var credHelperURL string
				if d.cfg.HealthPort > 0 && tokenResp.Owner != "" && tokenResp.Repo != "" {
					credHelperURL = fmt.Sprintf("http://127.0.0.1:%d/repo/git-credential", d.cfg.HealthPort)
				}
				var remoteHTTPS string
				if tokenResp.Owner != "" && tokenResp.Repo != "" {
					remoteHTTPS = fmt.Sprintf("https://github.com/%s/%s.git", tokenResp.Owner, tokenResp.Repo)
				}
				gitIdentity = &repocache.GitIdentityConfig{
					AuthorName:          authorName,
					AuthorEmail:         botEmail,
					CommitterName:       botLogin,
					CommitterEmail:      botEmail,
					DisableSigning:      true,
					SourceRepoURL:       req.URL,
					RemoteHTTPSURL:      remoteHTTPS,
					GitHubOwner:         tokenResp.Owner,
					GitHubRepo:          tokenResp.Repo,
					CredentialHelperURL: credHelperURL,
					CoAuthorTrailer:     trailer,
				}
			} else if isCrossUserUnconnectedTrigger(activeTask) {
				// Hard security guard (MUL-10855): in Managed Bot mode, never
				// silently borrow the local runtime owner's personal SSH/Git
				// credentials for an unconnected repository triggered by
				// another user or an unattended autopilot owned by someone else.
				reason := "git checkout blocked: repository is not connected to the workspace GitHub App, and this task was not triggered by the local runtime owner. Connect the repository in Workspace Settings -> Code to avoid borrowing host personal Git credentials."
				if tokenResp != nil && tokenResp.PermissionsMissing {
					reason = "git checkout blocked: the workspace GitHub App installation is missing required write permissions (Contents / Pull requests) for this repository. Update the GitHub App permissions in Workspace Settings -> Code."
				}
				d.logger.Warn("repo checkout blocked by cross-user git identity guard",
					"workspace_id", req.WorkspaceID,
					"task_id", activeTask.TaskID,
					"initiator_id", activeTask.InitiatorID,
					"accountable_user_id", activeTask.AccountableUserID,
					"runtime_owner_id", activeTask.RuntimeOwnerID,
				)
				http.Error(w, reason, http.StatusForbidden)
				return
			}
		}

		params := repocache.WorktreeParams{
			WorkspaceID:         req.WorkspaceID,
			RepoURL:             req.URL,
			WorkDir:             req.WorkDir,
			Ref:                 checkoutRef,
			AgentName:           req.AgentName,
			TaskID:              req.TaskID,
			CoAuthoredByEnabled: d.workspaceCoAuthoredByEnabled(req.WorkspaceID),
			GitHubPaused:        !d.workspaceGitHubEnabled(req.WorkspaceID),
			IsolatedGitMetadata: req.CheckoutMode == repoCheckoutModeIsolated,
			Fresh:               req.Fresh,
			WorkspacesRoot:      d.cfg.WorkspacesRoot,
			SparsePaths:         sparsePaths,
			GitIdentity:         gitIdentity,
		}
		if req.RetryBusy {
			params.LockWaitTimeout = repoCheckoutLockWaitTimeout
		}
		var result *repocache.WorktreeResult
		if cache, ok := d.repoCache.(interface {
			CreateWorktreeContext(context.Context, repocache.WorktreeParams) (*repocache.WorktreeResult, error)
		}); ok {
			result, err = cache.CreateWorktreeContext(checkoutCtx, params)
		} else {
			result, err = d.repoCache.CreateWorktree(params)
		}
		if err != nil {
			if errors.Is(err, repocache.ErrRepoBusy) && req.RetryBusy {
				w.Header().Set(repoCheckoutRetryHeader, repoCheckoutRetryValueBusy)
				w.Header().Set("Retry-After", fmt.Sprintf("%.0f", repoCheckoutRetryAfter.Seconds()))
				http.Error(w, "repository is busy with another operation; retry later", http.StatusServiceUnavailable)
				return
			}
			if r.Context().Err() != nil {
				d.logger.Debug("repo checkout cancelled", "url", req.URL, "error", err)
				return
			}
			if errors.Is(err, repocache.ErrCheckoutPathTaken) {
				d.logger.Warn("repo checkout rejected", "reason", "path_taken", "url", req.URL, "error", err)
				http.Error(w, err.Error()+"; run the checkout from a different directory", http.StatusConflict)
				return
			}
			if errors.Is(err, repocache.ErrInvalidSparsePath) {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			d.logger.Error("repo checkout failed", "url", req.URL, "error", err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(result)
	}
}

// gitCredentialHandler responds to Git credential helper `get` requests from
// managed Bot worktrees. It authenticates the caller with the active task's
// MULTICA_TOKEN, parses host+path from git-credential stdin format, mints a
// fresh single-repository GitHub App token via the server, and replies in
// git-credential key=value format so tokens never rest on disk.
func (d *Daemon) gitCredentialHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		activeTask, authResult := d.activeRepoCheckoutTask(r)
		if authResult != repoCheckoutAuthOK {
			d.writeRepoCheckoutAuthError(w, authResult)
			return
		}
		if d.client == nil {
			http.Error(w, "daemon client unavailable", http.StatusServiceUnavailable)
			return
		}
		raw, err := io.ReadAll(io.LimitReader(r.Body, 8<<10))
		if err != nil {
			http.Error(w, "failed to read credential request", http.StatusBadRequest)
			return
		}
		var host, repoPath string
		for _, line := range strings.Split(string(raw), "\n") {
			line = strings.TrimRight(line, "\r")
			key, val, ok := strings.Cut(line, "=")
			if !ok {
				continue
			}
			switch strings.TrimSpace(key) {
			case "host":
				host = strings.TrimSpace(val)
			case "path":
				repoPath = strings.TrimPrefix(strings.TrimSpace(val), "/")
			}
		}
		if !strings.EqualFold(host, "github.com") || repoPath == "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		repoURL := "https://github.com/" + repoPath
		tokenResp, err := d.client.IssueGitHubRepoToken(r.Context(), activeTask.WorkspaceID, repoURL)
		if err != nil {
			d.logger.Warn("git credential helper: token fetch failed",
				"workspace_id", activeTask.WorkspaceID,
				"task_id", activeTask.TaskID,
				"error", err,
			)
			http.Error(w, "failed to obtain GitHub App token", http.StatusBadGateway)
			return
		}
		if tokenResp == nil || !tokenResp.Managed || tokenResp.Token == "" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		fmt.Fprintf(w, "username=x-access-token\npassword=%s\n", tokenResp.Token)
	}
}

func isCrossUserTask(initiatorID, accountableUserID, runtimeOwnerID string) bool {
	if runtimeOwnerID == "" {
		return false
	}
	if initiatorID != "" {
		return initiatorID != runtimeOwnerID
	}
	// Unattended tasks (e.g. autopilot) have no direct human originator; allow
	// local-owner fallback only when the accountable owner matches the runtime owner.
	return accountableUserID != runtimeOwnerID
}

func isCrossUserUnconnectedTrigger(task activeRepoCheckoutTask) bool {
	return isCrossUserTask(task.InitiatorID, task.AccountableUserID, task.RuntimeOwnerID)
}
