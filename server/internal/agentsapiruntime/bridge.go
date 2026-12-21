package agentsapiruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/managedbridge"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const Provider = "agents_api"
const ProductName = "ContextDB Agents API"

type Config struct {
	DaemonID, Name                              string
	LoadState                                   func(context.Context) ([]byte, error)
	SaveState                                   func(context.Context, []byte) error
	OnReady                                     func(context.Context, string) error
	BeforeStep                                  func(context.Context) (func(), error)
	BeforeResume                                func(context.Context, string) error
	RecoverLeaderToken                          func(ctx context.Context, runtimeID, taskID, issueID string) (string, error)
	ReloadLimits                                func(context.Context) (int, time.Duration, error)
	MulticaURL, MulticaToken, WorkspaceID       string
	SessionServerURL                            string
	APIURL, APIToken, JournalEnvironmentID      string
	PassTokenViaEnvironment                     bool
	StateDir                                    string
	RunTimeout, SubmissionTimeout, PollInterval time.Duration
	SSEPreviewInterval                          time.Duration
	MaxConcurrency                              int
}

// MaxConcurrencyLimit caps how many sessions one connection may run at once.
const MaxConcurrencyLimit = 1000

type Bridge struct {
	cfg             Config
	multica, remote *api
	state           *journal
	path            string
	log             *slog.Logger
	turn            int
	rootCtx         context.Context
	streamEvents    chan streamItem
	streams         map[string]*streamWorker
	nextStreamID    uint64
	historyDue      map[string]bool
	preview         map[previewKey]previewBuffer
	previewOrder    []previewKey
	previewTimer    *time.Timer
}

func New(cfg Config, log *slog.Logger) (*Bridge, error) {
	workspace, err := uuid.Parse(cfg.WorkspaceID)
	if err != nil {
		return nil, fmt.Errorf("workspace ID must be a UUID")
	}
	cfg.WorkspaceID = workspace.String()
	if (cfg.LoadState == nil) != (cfg.SaveState == nil) ||
		(cfg.LoadState == nil && cfg.StateDir == "") {
		return nil, fmt.Errorf("a journal store is required")
	}
	if cfg.Name == "" {
		cfg.Name = ProductName
	}
	if cfg.PollInterval == 0 {
		cfg.PollInterval = 3 * time.Second
	}
	if cfg.PollInterval < time.Millisecond {
		return nil, fmt.Errorf("poll interval must be positive")
	}
	if cfg.SSEPreviewInterval == 0 {
		cfg.SSEPreviewInterval = 100 * time.Millisecond
	}
	if cfg.SSEPreviewInterval < time.Millisecond {
		return nil, fmt.Errorf("SSE preview interval must be positive")
	}
	if cfg.RunTimeout == 0 {
		cfg.RunTimeout = time.Hour
	}
	if cfg.SubmissionTimeout == 0 {
		cfg.SubmissionTimeout = 2 * time.Minute
	}
	if cfg.RunTimeout < time.Second || cfg.SubmissionTimeout < time.Second {
		return nil, fmt.Errorf("timeouts must be positive")
	}
	if cfg.MaxConcurrency == 0 {
		cfg.MaxConcurrency = 1
	}
	if cfg.MaxConcurrency < 1 || cfg.MaxConcurrency > MaxConcurrencyLimit {
		return nil, fmt.Errorf("max concurrency must be between 1 and %d", MaxConcurrencyLimit)
	}
	m, err := newAPI(cfg.MulticaURL, cfg.MulticaToken, cfg.WorkspaceID)
	if err != nil {
		return nil, fmt.Errorf("Multica: %w", err)
	}
	base := managedAPIBase(cfg.APIURL)
	q, err := newAPI(base, cfg.APIToken, "")
	if err != nil {
		return nil, fmt.Errorf("ContextDB Agents API: %w", err)
	}
	if cfg.LoadState != nil {
		q.client, err = ManagedHTTPClient(context.Background(), base)
		if err != nil {
			return nil, err
		}
	}
	if log == nil {
		log = slog.Default()
	}
	return &Bridge{cfg: cfg, multica: m, remote: q, path: filepath.Join(cfg.StateDir, "state.json"), log: log}, nil
}

// Run is single-instance per journal and processes up to MaxConcurrency runs.
func (b *Bridge) Run(ctx context.Context) error {
	b.rootCtx = ctx
	b.streamEvents = make(chan streamItem, 1024)
	b.streams = make(map[string]*streamWorker)
	b.historyDue = make(map[string]bool)
	b.preview = make(map[previewKey]previewBuffer)
	defer b.stopAllStreams()

	binding := b.binding()
	var err error
	if b.cfg.LoadState != nil {
		var raw []byte
		raw, err = b.cfg.LoadState(ctx)
		if err == nil {
			b.state, err = decodeJournal(raw, binding)
		}
	} else {
		if err := os.MkdirAll(b.cfg.StateDir, 0700); err != nil {
			return err
		}
		lock, lockErr := managedbridge.LockState(filepath.Join(b.cfg.StateDir, "bridge.lock"))
		if lockErr != nil {
			return lockErr
		}
		defer lock.Close()
		b.state, err = readJournal(b.path, binding)
	}
	if err != nil {
		return err
	}
	// Only pre-upgrade runs inherit the connection environment. New tasks use the agent binding.
	for _, r := range b.state.Runs {
		if r.EnvironmentID == "" {
			r.EnvironmentID = b.cfg.JournalEnvironmentID
		}
	}
	// Validate remote access before accepting work. Existing runs still reconcile
	// even if the live agent/environment was removed after the session snapshot.
	if len(b.state.Runs) == 0 {
		if err := b.Check(ctx); err != nil {
			return err
		}
	}

	// A stable daemon identity reconnects to the same runtime registration.
	if err = b.register(ctx, binding); err != nil {
		return err
	}
	if err = b.persist(); err != nil {
		return err
	}
	b.log.InfoContext(ctx, "Agents API runtime registered", "runtime_id", b.state.RuntimeID)
	if b.cfg.OnReady != nil {
		if err := b.cfg.OnReady(ctx, b.state.RuntimeID); err != nil {
			return err
		}
	}
	ticker := time.NewTicker(b.cfg.PollInterval)
	defer ticker.Stop()
	for {
		if err := ctx.Err(); err != nil {
			return nil
		}
		b.cleanup(ctx)
		// Heartbeats run even while event delivery or submission reconciliation is failing.
		if err := b.multica.call(ctx, http.MethodPost, "/api/daemon/heartbeat", map[string]any{"runtime_id": b.state.RuntimeID}, nil); err != nil {
			b.log.WarnContext(ctx, "runtime heartbeat failed", "error", err)
			var denied *apiError
			if errors.As(err, &denied) && (denied.Status == 401 || denied.Status == 403 || denied.Status == 404) {
				if cancelErr := b.cancelActive(ctx); cancelErr != nil {
					b.log.WarnContext(ctx, "waiting to stop remote work after runtime access was lost", "error", cancelErr)
					select {
					case <-ctx.Done():
						return nil
					case <-ticker.C:
						continue
					}
				}
				return fmt.Errorf("runtime access lost: %w", err)
			}
		} else if err := b.guardedStep(ctx); err != nil {
			if errors.Is(err, context.Canceled) {
				return nil
			}
			var diskErr *persistenceError
			if errors.As(err, &diskErr) {
				return err
			}
			b.log.WarnContext(ctx, "Agents API bridge will retry reconciliation", "error", err)
		}
		for {
			var previewC <-chan time.Time
			if b.previewTimer != nil {
				previewC = b.previewTimer.C
			}
			select {
			case <-ctx.Done():
				return nil
			case <-ticker.C:
				// Keep heartbeats and status checks independent of the SSE reader.
				goto nextPoll
			case item := <-b.streamEvents:
				eventCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
				err := b.handleStreamItem(eventCtx, item)
				cancel()
				if err != nil {
					var diskErr *persistenceError
					if errors.As(err, &diskErr) {
						return err
					}
					b.log.WarnContext(ctx, "Agents API stream processing failed", "task_id", item.TaskID, "error", err)
				}
			case <-previewC:
				b.previewTimer = nil
				eventCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
				err := b.flushPreviews(eventCtx, "")
				cancel()
				if err != nil {
					var diskErr *persistenceError
					if errors.As(err, &diskErr) {
						return err
					}
					b.log.WarnContext(ctx, "Agents API preview delivery failed", "error", err)
				}
			}
		}
	nextPoll:
	}
}
func (b *Bridge) register(ctx context.Context, binding string) error {
	daemonID := b.cfg.DaemonID
	if daemonID == "" {
		daemonID = "agents-api-" + binding[:24]
	}
	var response struct {
		Runtimes []struct {
			ID       string `json:"id"`
			Provider string `json:"provider"`
		} `json:"runtimes"`
	}
	registration := *b.multica
	registration.capabilities = protocol.DaemonCapabilitySourceContextQuickCreateV1
	err := registration.call(ctx, http.MethodPost, "/api/daemon/register", map[string]any{
		"workspace_id": b.cfg.WorkspaceID, "daemon_id": daemonID, "device_name": b.cfg.Name,
		"runtimes": []map[string]string{{"name": b.cfg.Name, "type": Provider, "status": "online", "runtime_mode": "cloud"}},
	}, &response)
	if err != nil {
		return err
	}
	if len(response.Runtimes) != 1 || response.Runtimes[0].ID == "" || response.Runtimes[0].Provider != Provider {
		return fmt.Errorf("invalid runtime registration response")
	}
	if len(b.state.Runs) > 0 && b.state.RuntimeID != "" && b.state.RuntimeID != response.Runtimes[0].ID {
		return fmt.Errorf("active journal belongs to a deleted runtime; reconcile its remote session before restarting")
	}
	b.state.RuntimeID = response.Runtimes[0].ID
	return nil
}
func (b *Bridge) taskCall(ctx context.Context, r *run, suffix string, body, out any) error {
	return b.multica.call(ctx, http.MethodPost, "/api/daemon/tasks/"+url.PathEscape(r.TaskID)+suffix, body, out)
}

// stepRuns advances every active run, then claims new work while capacity remains.
// One failing run must not stall the others, so errors are collected and the
// first is returned after all runs had their turn. Rotating the starting run
// keeps a slow provider call from starving the same run on every tick.
func (b *Bridge) stepRuns(ctx context.Context) error {
	// Reload mutable limits on each poll so changes take effect
	// without restarting the bridge or interrupting active runs.
	if err := b.reloadLimits(ctx); err != nil {
		return err
	}
	var firstErr error
	keep := func(r *run, err error) error {
		var diskErr *persistenceError
		if errors.As(err, &diskErr) {
			return err
		}
		if firstErr == nil {
			firstErr = fmt.Errorf("run %s: %w", r.TaskID, err)
		}
		return nil
	}
	runs := append([]*run(nil), b.state.Runs...)
	for i := range runs {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		r := runs[(b.turn+i)%len(runs)]
		if err := b.stepRun(ctx, r); err != nil {
			if err := keep(r, err); err != nil {
				return err
			}
		}
	}
	b.turn++
	if err := b.reconcileUsage(ctx); err != nil {
		return err
	}
	for len(b.state.Runs) < b.cfg.MaxConcurrency && ctx.Err() == nil {
		r, err := b.claim(ctx)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			break
		}
		if r == nil {
			break
		}
		if err := b.stepRun(ctx, r); err != nil {
			if err := keep(r, err); err != nil {
				return err
			}
		}
	}
	return firstErr
}

func (b *Bridge) reloadLimits(ctx context.Context) error {
	if b.cfg.ReloadLimits == nil {
		return nil
	}
	maxConcurrency, runTimeout, err := b.cfg.ReloadLimits(ctx)
	if err != nil {
		return err
	}
	if maxConcurrency < 1 || maxConcurrency > MaxConcurrencyLimit {
		return fmt.Errorf("max concurrency must be between 1 and %d", MaxConcurrencyLimit)
	}
	if runTimeout < time.Second {
		return fmt.Errorf("run timeout must be positive")
	}
	b.cfg.MaxConcurrency = maxConcurrency
	b.cfg.RunTimeout = runTimeout
	return nil
}

func (b *Bridge) claim(ctx context.Context) (*run, error) {
	var response struct {
		Task *claimedTask `json:"task"`
	}
	claimAPI := *b.multica
	claimAPI.capabilities = protocol.DaemonCapabilitySkillBundlesV1 + "," + protocol.DaemonCapabilityPlatformSkillV1
	if err := claimAPI.call(ctx, http.MethodPost, "/api/daemon/runtimes/"+url.PathEscape(b.state.RuntimeID)+"/tasks/claim", map[string]any{}, &response); err != nil {
		return nil, err
	}
	if response.Task == nil {
		return nil, nil
	}
	r, err := b.prepare(ctx, response.Task)
	if err != nil {
		r = &run{TaskID: response.Task.ID, Phase: "final", Outcome: "failed", Failure: err.Error()}
	}
	r.RunLimit = b.cfg.RunTimeout
	r.Deadline = time.Now().Add(r.RunLimit)
	b.state.Runs = append(b.state.Runs, r)
	if err := b.persist(); err != nil {
		return nil, err
	}
	return r, nil
}

func (b *Bridge) stepRun(ctx context.Context, r *run) error {
	var status struct {
		Status        string                 `json:"status"`
		AgentsAPIStop protocol.AgentsAPIStop `json:"agents_api_stop"`
	}
	err := b.multica.call(ctx, http.MethodGet, "/api/daemon/tasks/"+url.PathEscape(r.TaskID)+"/status", nil, &status)
	var remoteErr *apiError
	if err != nil && !(errors.As(err, &remoteErr) && remoteErr.Status == 404) {
		return err
	}
	if status.Status == "cancelled" && status.AgentsAPIStop != protocol.AgentsAPIStopConfirmed {
		// Older servers and automatic cancellations can mark the task cancelled first.
		return b.stopRun(ctx, r, "")
	}
	if err == nil && status.AgentsAPIStop.Pending() {
		return b.stopRun(ctx, r, status.AgentsAPIStop)
	}
	if err != nil || status.Status == "cancelled" || status.Status == "failed" || status.Status == "completed" {
		// Do not leave remote work running after deletion or server-side timeout.
		if status.AgentsAPIStop != protocol.AgentsAPIStopConfirmed &&
			r.RemoteStop != protocol.AgentsAPIStopConfirmed &&
			r.SessionID != "" && r.Phase != "final" && !r.preparingContinuation() {
			b.queueCleanup(r.SessionID)
			if err := b.persist(); err != nil {
				return err
			}
			b.cleanup(ctx)
		}
		b.stopStream(r.TaskID)
		b.state.remove(r)
		return b.persist()
	}
	if r.Phase == "final" {
		return b.deliver(ctx, r)
	}
	if r.Phase != "final" {
		if r.Deadline.IsZero() {
			r.RunLimit = b.cfg.RunTimeout
			r.Deadline = time.Now().Add(r.RunLimit)
			if err := b.persist(); err != nil {
				return err
			}
		}
		if time.Now().After(r.Deadline) || (!r.SubmissionDeadline.IsZero() && !r.Started && time.Now().After(r.SubmissionDeadline)) {
			r.DeadlineExceeded = true
			reason := "This run reached its time limit and ended."
			if time.Now().After(r.Deadline) && r.RunLimit > 0 {
				reason = fmt.Sprintf("This run reached its %s time limit and ended.", r.RunLimit)
			}
			if r.preparingContinuation() {
				// A timed-out waiter has no input of its own to cancel on the old session.
				if r.SessionID == "" {
					r.SessionID = r.PriorSessionID
				}
				return b.reject(ctx, r, reason+" The continuation was not submitted.")
			}
			// Persist compensating cancellation separately; a provider outage must
			// not block the next task or discard the remote session identity.
			if r.SessionID != "" {
				b.queueCleanup(r.SessionID)
				if err := b.persist(); err != nil {
					return err
				}
				b.cleanup(ctx)
			}
			return b.reject(ctx, r, reason)
		}
		if r.preparingContinuation() {
			// A slow preflight must not submit a new turn past the run deadline.
			var cancel context.CancelFunc
			ctx, cancel = context.WithDeadline(ctx, r.Deadline)
			defer cancel()
		}
	}
	if time.Now().Before(r.RetryAt) {
		return nil
	}
	if r.Phase == "creating" {
		// The provider may have created a session before the response was lost.
		// Never create a second session automatically for the same run.
		return b.reject(ctx, r, "ContextDB Agents API session creation was not confirmed; inspect remote sessions before retrying")
	}
	if status.Status == "dispatched" {
		if err := b.taskCall(ctx, r, "/start", map[string]any{}, nil); err != nil {
			return err
		}
	} else if status.Status != "running" {
		return fmt.Errorf("unexpected Multica run status %q", status.Status)
	}
	if r.Phase == "prepared" {
		if ready, err := b.followIssueReplacement(ctx, r); !ready || err != nil {
			return err
		}
		// Only attach files. Never resubmit repository resources from older journals.
		resources := append([]map[string]any{}, r.Files...)
		// Keep the original fingerprint for sessions without repository resources.
		fingerprintBytes := sha256.Sum256([]byte("multica-agents-api-resources-v1\n"))
		fingerprint := hex.EncodeToString(fingerprintBytes[:])
		if r.preparingContinuation() {
			continued, err := b.continueSession(ctx, r, fingerprint)
			if errors.Is(err, errIssueSessionSettled) {
				if reserved, err := b.reserveIssueReplacement(ctx, r); !reserved || err != nil {
					return err
				}
				err = nil
			}
			if err != nil {
				if errors.Is(err, errSessionEnvironmentPending) {
					r.RetryAt = time.Now().Add(b.cfg.PollInterval)
					return b.persist()
				}
				if definitelyRejected(err) && !sessionRecoveryPending(err) {
					r.SessionID = r.PriorSessionID
					reason := "ContextDB Agents API could not resume the previous session: " + err.Error()
					var rejected *apiError
					if errors.As(err, &rejected) && rejected.Code == "runtime_history_unavailable" {
						reason = "ContextDB Agents API could not verify the original runtime history; the previous session was retained. Check its recovery status before retrying."
					}
					return b.reject(ctx, r, reason)
				}
				return err
			}
			if continued {
				r.SessionID = r.PriorSessionID
				r.Continued = true
				if r.ContinuationPrompt != "" {
					r.Prompt = r.ContinuationPrompt
					r.ContinuationPrompt = ""
				}
				r.Phase = "created"
				if err := b.persist(); err != nil {
					return err
				}
			}
		}
		if r.Phase == "prepared" {
			if err := b.createSession(ctx, r, resources, fingerprint); err != nil || r.Phase != "created" {
				return err
			}
		}
	}
	// Persisting the sending phase already proves that the session was pinned.
	// Event polling and journal recovery can use the existing association.
	if r.Phase == "created" {
		if err := b.taskCall(ctx, r, "/session", map[string]string{"session_id": r.SessionID}, nil); err != nil {
			return err
		}
		if r.FallbackFrom != "" && !r.FallbackNoted {
			if err := b.postRunNotice(ctx, r, "text", "session-replaced", "Started a new session to continue this issue."); err != nil {
				return err
			}
			r.FallbackNoted = true
			if err := b.persist(); err != nil {
				return err
			}
		}
	}
	if r.Phase == "created" && r.Continued {
		// A continued session lacks this message's files; mount them before the
		// message that names them. The cursor is already set, and events before
		// the message are skipped, so the mounts do not read as this turn.
		for r.MountedFiles < len(r.Files) {
			err := b.remote.call(ctx, http.MethodPost, "/sessions/"+url.PathEscape(r.SessionID)+"/resources", r.Files[r.MountedFiles], nil)
			if rateLimited(err) {
				r.RetryAt = time.Now().Add(30 * time.Second)
				return b.persist()
			}
			if definitelyRejected(err) {
				// Preserve the session on attachment failure so a retry retains the conversation.
				return b.reject(ctx, r, "ContextDB Agents API could not attach files to the previous session: "+err.Error())
			}
			if err != nil {
				return err
			}
			r.MountedFiles++
			if err := b.persist(); err != nil {
				return err
			}
		}
	}
	if r.Phase == "created" {
		// Persist send intent before submitting. Recovery uses the original task key and body.
		r.Phase = "sending"
		r.SubmissionDeadline = time.Now().Add(b.cfg.SubmissionTimeout)
		if err := b.persist(); err != nil {
			return err
		}
	}
	if r.Phase == "sending" {
		if err := b.sendInput(ctx, r); err != nil || r.Phase != "running" {
			return err
		}
	}
	if b.historyDue[r.TaskID] {
		if err := b.events(ctx, r); err != nil {
			return err
		}
		delete(b.historyDue, r.TaskID)
		if b.run(r.TaskID) == nil {
			return nil
		}
	}
	if b.startStream(r) {
		return nil
	}
	return b.events(ctx, r)
}

// createSession moves the run to "created" on success. A rate-limited request
// leaves it "prepared" for a later retry; a definite refusal finalizes it.
func (b *Bridge) createSession(ctx context.Context, r *run, resources []map[string]any, fingerprint string) error {
	var session struct {
		ID string `json:"id"`
	}
	r.Phase = "creating"
	if err := b.persist(); err != nil {
		return err
	}
	metadata := map[string]string{"multica_task_id": r.TaskID, "multica_workspace_id": b.cfg.WorkspaceID, resourcesMetadataKey: fingerprint}
	request := map[string]any{
		"agent":          r.AgentID,
		"environment_id": r.EnvironmentID,
		"title":          "Multica run " + r.TaskID,
		"metadata":       metadata,
	}
	if len(resources) > 0 {
		request["resources"] = resources
	}
	sessionEnv := b.sessionEnvironment(r)
	if b.cfg.PassTokenViaEnvironment {
		if r.TaskToken == "" {
			return b.reject(ctx, r, "Multica task token is unavailable for ContextDB Agents API session creation")
		}
		// Only expose the current task token when explicitly enabled.
		// The connection's personal access token must stay outside the sandbox.
		sessionEnv["MULTICA_TOKEN"] = r.TaskToken
		sessionEnv["MULTICA_TASK_ID"] = r.TaskID
	}
	if len(sessionEnv) > 0 {
		request["environment_variables"] = sessionEnv
	}
	if r.IssueContext != nil {
		request["additional_system_instructions"] = issueBridgeInstructions
	}
	err := b.remote.call(ctx, http.MethodPost, "/sessions", request, &session)
	var rejected *apiError
	if _, hasInstructions := request["additional_system_instructions"]; hasInstructions &&
		errors.As(err, &rejected) && rejected.UnsupportedSessionFields {
		// The older server rejects unknown top-level fields before creating a Session.
		delete(request, "additional_system_instructions")
		err = b.remote.call(ctx, http.MethodPost, "/sessions", request, &session)
	}
	if err != nil {
		if rateLimited(err) {
			r.Phase = "prepared"
			r.RetryAt = time.Now().Add(30 * time.Second)
			return b.persist()
		}
		if definitelyRejected(err) {
			return b.reject(ctx, r, "ContextDB Agents API rejected session creation: "+err.Error())
		}
		return err
	}
	if session.ID == "" {
		return fmt.Errorf("ContextDB Agents API create returned no session ID")
	}
	if _, initialized := request["additional_system_instructions"]; initialized {
		r.Prompt = strings.Replace(r.Prompt, issueBridgeInstructions+"\n", "", 1)
	}
	r.SessionID = session.ID
	if r.FallbackFrom != "" {
		key := r.replacementScope()
		replacement := b.state.SessionFallbacks[key]
		replacement.New = session.ID
		b.state.SessionFallbacks[key] = replacement
	}
	r.Phase = "created"
	return b.persist()
}

const resourcesMetadataKey = "multica_resources"

func (r *run) preparingContinuation() bool {
	return (r.Phase == "prepared" && r.PriorSessionID != "" && (len(r.Files) == 0 || r.MountFiles)) ||
		(r.Phase == "created" && r.Continued)
}

// continueSession verifies the previous session and prepares it for this run's input.
func (b *Bridge) continueSession(ctx context.Context, r *run, fingerprint string) (bool, error) {
	for _, other := range b.state.Runs {
		if other != r && other.SessionID == r.PriorSessionID {
			return false, fmt.Errorf("waiting for the previous ContextDB Agents API session to be released")
		}
	}
	var s struct {
		Status string `json:"status"`
		Agent  struct {
			ID string `json:"id"`
		} `json:"agent"`
		EnvironmentID string            `json:"environment_id"`
		Metadata      map[string]string `json:"metadata"`
		Usage         *sessionUsage     `json:"usage"`
		ArchivedAt    *string           `json:"archived_at"`
	}
	if err := b.remote.call(ctx, http.MethodGet, "/sessions/"+url.PathEscape(r.PriorSessionID), nil, &s); err != nil {
		return false, err
	}
	if s.ArchivedAt != nil || s.Status == "terminated" {
		if s.ArchivedAt == nil && r.replacementScope() != "" &&
			s.Agent.ID == r.AgentID && s.EnvironmentID == r.EnvironmentID &&
			s.Metadata[resourcesMetadataKey] == fingerprint && b.issueSessionSettled(ctx, r.PriorSessionID) {
			return false, errIssueSessionSettled
		}
		return false, &apiError{Status: http.StatusConflict, Code: "session_unavailable"}
	}
	if s.Agent.ID != r.AgentID || s.EnvironmentID != r.EnvironmentID {
		return false, nil
	}
	if s.Metadata[resourcesMetadataKey] != fingerprint {
		return false, nil
	}
	if s.Status != "idle" && s.Status != "rescheduling" {
		return false, fmt.Errorf("waiting for the previous ContextDB Agents API session to become idle")
	}
	if err := b.updateContinuedSessionEnvironment(ctx, r); err != nil {
		return false, err
	}
	if b.cfg.BeforeResume != nil {
		if err := b.cfg.BeforeResume(ctx, r.PriorSessionID); err != nil {
			return false, err
		}
	}
	// A previous task's deferred cancellation must not interrupt a resumed session.
	changed := r.SessionID != r.PriorSessionID
	r.SessionID = r.PriorSessionID
	for i := 0; i < len(b.state.Cleanup); {
		if b.state.Cleanup[i] == r.SessionID {
			b.state.Cleanup = append(b.state.Cleanup[:i], b.state.Cleanup[i+1:]...)
			changed = true
		} else {
			i++
		}
	}
	if changed {
		if err := b.persist(); err != nil {
			return false, err
		}
	}
	if s.Status == "rescheduling" {
		// Resume on explicit input without replaying earlier inputs or tools.
		if err := b.resumeControl(ctx, r, "user.interrupt"); err != nil {
			return false, err
		}
	}
	r.advanceUsageBase(s.Usage)
	r.ReconcileUsageBase = s.Status == "rescheduling"
	return true, nil
}

var errSessionEnvironmentPending = errors.New("ContextDB Agents API session environment update is pending")

// updateContinuedSessionEnvironment refreshes task variables on a resumed session.
// Only self-hosted environments support updating session configuration.
func (b *Bridge) updateContinuedSessionEnvironment(ctx context.Context, r *run) error {
	sessionEnv := b.sessionEnvironment(r)
	if b.cfg.PassTokenViaEnvironment {
		if r.TaskToken == "" {
			return &apiError{Status: http.StatusBadRequest, Code: "task_token_unavailable"}
		}
		sessionEnv["MULTICA_TOKEN"] = r.TaskToken
		sessionEnv["MULTICA_TASK_ID"] = r.TaskID
	}
	if len(sessionEnv) == 0 {
		return nil
	}
	selfHosted, err := b.remote.isSelfHosted(ctx, r.EnvironmentID)
	if err != nil {
		return err
	}
	if !selfHosted {
		return nil
	}
	request := map[string]any{
		"environment_variables": sessionEnv,
	}
	if err := b.remote.call(ctx, http.MethodPost, "/sessions/"+url.PathEscape(r.PriorSessionID), request, nil,
		"multica:"+r.TaskID+":environment"); err != nil {
		var remoteErr *apiError
		// The previous turn may still be closing. Retry with the same idempotency key.
		if errors.As(err, &remoteErr) && (remoteErr.Status == http.StatusConflict || rateLimited(err)) {
			return errSessionEnvironmentPending
		}
		return err
	}
	return nil
}

func (a *api) isSelfHosted(ctx context.Context, environmentID string) (bool, error) {
	var environment struct {
		ID     string `json:"id"`
		Config struct {
			Type string `json:"type"`
		} `json:"config"`
	}
	if err := a.call(ctx, http.MethodGet, "/environments/"+url.PathEscape(environmentID), nil, &environment); err != nil {
		return false, err
	}
	if environment.ID != environmentID {
		return false, fmt.Errorf("ContextDB Agents API returned an unexpected environment identity")
	}
	if environment.Config.Type != "cloud" && environment.Config.Type != "self_hosted" {
		return false, fmt.Errorf("ContextDB Agents API returned an unsupported environment type")
	}
	return environment.Config.Type == "self_hosted", nil
}

// sessionEnvironment returns stable Multica identity fields safe to share with the sandbox.
// The caller controls whether to include a task token.
func (b *Bridge) sessionEnvironment(r *run) map[string]string {
	serverURL := strings.TrimSpace(b.cfg.SessionServerURL)
	if serverURL == "" {
		// Direct callers can use this fallback. Managed runtimes supply a sandbox-reachable URL.
		serverURL = strings.TrimSpace(b.cfg.MulticaURL)
	}
	environment := map[string]string{
		"MULTICA_AGENT_ID":     strings.TrimSpace(r.MulticaAgentID),
		"MULTICA_AGENT_NAME":   strings.TrimSpace(r.AgentName),
		"MULTICA_WORKSPACE_ID": strings.TrimSpace(b.cfg.WorkspaceID),
		"MULTICA_SERVER_URL":   serverURL,
	}
	for key, value := range environment {
		if value == "" {
			delete(environment, key)
		}
	}
	return environment
}

func (b *Bridge) resumeControl(ctx context.Context, r *run, kind string) error {
	var receipt eventPage
	// Send controls separately. Key each operation by task to avoid duplicate interrupts after a restart.
	err := b.remote.call(ctx, http.MethodPost, sessionEventsPath(r.SessionID),
		map[string]any{"events": []map[string]string{{"type": kind}}}, &receipt,
		"multica:"+r.TaskID+":"+strings.TrimPrefix(kind, "user."))
	if err != nil {
		return err
	}
	if len(receipt.Data) != 1 || receipt.Data[0].ID == "" || receipt.Data[0].Type != kind {
		return fmt.Errorf("ContextDB Agents API returned an invalid recovery receipt")
	}
	return nil
}

func sessionRecoveryPending(err error) bool {
	var remoteErr *apiError
	return errors.As(err, &remoteErr) && remoteErr.Status == http.StatusConflict &&
		(remoteErr.Code == "runtime_recovering" || remoteErr.Code == "runtime_stopping")
}

func (b *Bridge) stopRun(ctx context.Context, r *run, requested protocol.AgentsAPIStop) error {
	b.stopStream(r.TaskID)
	delete(b.historyDue, r.TaskID)
	if r.RemoteStop != protocol.AgentsAPIStopConfirmed {
		if r.ownsSessionForStop() {
			confirmed, err := b.confirmRemoteStop(ctx, r, requested == "")
			if err != nil {
				var diskErr *persistenceError
				if requested == protocol.AgentsAPIStopStopping && !errors.As(err, &diskErr) {
					err = errors.Join(err, b.taskCall(ctx, r, "/cancel-ack", protocol.AgentsAPIStopReport{
						AgentsAPIStop: protocol.AgentsAPIStopUnconfirmed, SessionID: r.SessionID,
					}, nil))
				}
				return err
			}
			if !confirmed {
				return nil
			}
		}
		r.RemoteStop = protocol.AgentsAPIStopConfirmed
		if err := b.persist(); err != nil {
			return err
		}
	}
	var report protocol.AgentsAPIStopReport
	if requested.Pending() {
		report = protocol.AgentsAPIStopReport{AgentsAPIStop: protocol.AgentsAPIStopConfirmed, SessionID: r.SessionID}
	}
	if err := b.taskCall(ctx, r, "/cancel-ack", report, nil); err != nil {
		return err
	}
	b.state.remove(r)
	return b.persist()
}

func (r *run) ownsSessionForStop() bool {
	if r.SessionID == "" {
		return false
	}
	if r.SessionID != r.PriorSessionID && !r.Continued {
		return true
	}
	// A continuation may have pinned the old session before submitting its own input.
	return r.Phase == "sending" || r.Phase == "running" || r.InputEventID != "" || !r.SubmissionDeadline.IsZero()
}

func (b *Bridge) confirmRemoteStop(ctx context.Context, r *run, allowMissing bool) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	path := "/sessions/" + url.PathEscape(r.SessionID)
	var cancelErr error
	if r.RemoteStop != remoteStopAccepted {
		cancelErr = b.remote.call(ctx, http.MethodPost, path+"/cancel", map[string]any{}, nil, "multica:"+r.TaskID+":cancel")
		var remoteErr *apiError
		if allowMissing && errors.As(cancelErr, &remoteErr) && remoteErr.Status == http.StatusNotFound {
			return true, nil
		}
		if cancelErr != nil && (!errors.As(cancelErr, &remoteErr) || remoteErr.Status != http.StatusConflict) {
			return false, cancelErr
		}
		if cancelErr == nil {
			r.RemoteStop = remoteStopAccepted
			if err := b.persist(); err != nil {
				return false, err
			}
		}
	}
	var session struct {
		ID         string  `json:"id"`
		Status     string  `json:"status"`
		ArchivedAt *string `json:"archived_at"`
	}
	if err := b.remote.call(ctx, http.MethodGet, path, nil, &session); err != nil {
		var remoteErr *apiError
		if allowMissing && errors.As(err, &remoteErr) && remoteErr.Status == http.StatusNotFound {
			return true, nil
		}
		return false, err
	}
	if session.ID != "" && session.ID != r.SessionID {
		return false, fmt.Errorf("ContextDB Agents API returned an unexpected session identity")
	}
	switch session.Status {
	case "idle":
		return true, nil
	case "terminated":
		if session.ArchivedAt == nil && b.issueSessionSettled(ctx, r.SessionID) {
			return true, nil
		}
		return false, fmt.Errorf("ContextDB Agents API ended the session but has not confirmed execution stopped")
	case "running":
		return false, cancelErr
	default:
		return false, fmt.Errorf("ContextDB Agents API stop cannot be verified in session status %q", session.Status)
	}
}

const remoteStopAccepted protocol.AgentsAPIStop = "accepted"

// cancelActive stops every remote session that is still executing.
func (b *Bridge) cancelActive(ctx context.Context) error {
	var firstErr error
	for _, r := range b.state.Runs {
		if r.RemoteStop == protocol.AgentsAPIStopConfirmed || r.SessionID == "" || r.Phase == "final" || r.preparingContinuation() {
			continue
		}
		if r.RemoteStop == remoteStopAccepted {
			confirmed, err := b.confirmRemoteStop(ctx, r, true)
			if err == nil && !confirmed {
				err = fmt.Errorf("waiting for ContextDB Agents API cancellation")
			}
			if err != nil && firstErr == nil {
				firstErr = err
			}
			continue
		}
		if err := b.cancelSession(ctx, r.SessionID); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
func (b *Bridge) cancelSession(ctx context.Context, sessionID string) error {
	cancelErr := b.remote.call(ctx, http.MethodPost, "/sessions/"+url.PathEscape(sessionID)+"/cancel", map[string]any{}, nil)
	if cancelErr != nil {
		var ae *apiError
		if errors.As(cancelErr, &ae) && ae.Status == 404 {
			return nil
		}
		if !errors.As(cancelErr, &ae) || ae.Status != http.StatusConflict {
			return cancelErr
		}
	}
	var s struct {
		Status string `json:"status"`
	}
	if err := b.remote.call(ctx, http.MethodGet, "/sessions/"+url.PathEscape(sessionID), nil, &s); err != nil {
		var ae *apiError
		if errors.As(err, &ae) && ae.Status == 404 {
			return nil
		}
		return err
	}
	// Cancellation can return 409 for a terminal session. Verify the final state before retiring it.
	if s.Status == "terminated" {
		return nil
	}
	if cancelErr != nil {
		return cancelErr
	}
	if s.Status != "idle" {
		return fmt.Errorf("waiting for ContextDB Agents API cancellation")
	}
	return nil
}
func (b *Bridge) deliver(ctx context.Context, r *run) error {
	if r.DeadlineExceeded && !r.DeadlineNoted {
		if err := b.postRunNotice(ctx, r, "error", "deadline", r.Failure); err != nil {
			return err
		}
		r.DeadlineNoted = true
		if err := b.persist(); err != nil {
			return err
		}
	}
	if r.QuickCreate != nil && !r.QuickCreate.Created && r.Outcome == "completed" {
		if err := b.createQuickIssue(ctx, r); err != nil {
			return err
		}
	}
	if r.Leader != nil && r.Outcome == "completed" {
		if err := b.deliverLeader(ctx, r); err != nil {
			return err
		}
	}
	body := map[string]any{"session_id": r.SessionID}
	if r.FallbackFrom != "" && r.SessionID != "" {
		body["retired_session_id"] = r.FallbackFrom
	}
	suffix := "/complete"
	if r.Outcome == "completed" {
		body["output"] = r.Output
	} else {
		suffix = "/fail"
		body["error"] = r.Failure
		body["failure_reason"] = "agents_api_execution"
		if r.Leader != nil && r.Leader.DeliveryFailed {
			body["failure_reason"] = "squad_leader_delivery"
		}
	}
	if err := b.taskCall(ctx, r, suffix, body, nil); err != nil {
		return err
	}
	if r.Outcome == "completed" {
		b.rememberIssueContext(r)
	}
	b.stopStream(r.TaskID)
	b.state.remove(r)
	return b.persist()
}

func definitelyRejected(err error) bool {
	var rejected *apiError
	return errors.As(err, &rejected) && rejected.Status >= 400 && rejected.Status < 500 && rejected.Status != 408 && rejected.Status != 429
}
func (b *Bridge) reject(ctx context.Context, r *run, reason string) error {
	r.Phase = "final"
	r.Outcome = "failed"
	r.Failure = reason
	if err := b.persist(); err != nil {
		return err
	}
	return b.deliver(ctx, r)
}

// Check validates access without registering a runtime or executing a task.
func (b *Bridge) Check(ctx context.Context) error {
	if b.cfg.LoadState == nil {
		var workspace struct {
			ID string `json:"id"`
		}
		if err := b.multica.call(ctx, http.MethodGet, "/api/workspaces/"+url.PathEscape(b.cfg.WorkspaceID), nil, &workspace); err != nil {
			return err
		}
		if workspace.ID != b.cfg.WorkspaceID {
			return fmt.Errorf("unexpected Multica workspace identity")
		}
	}
	var catalog struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := b.remote.call(ctx, http.MethodGet, "/agents?page_size=1", nil, &catalog); err != nil {
		return err
	}
	if catalog.Data == nil {
		return fmt.Errorf("invalid ContextDB Agents API agent catalog")
	}
	return nil
}

func (b *Bridge) guardedStep(ctx context.Context) error {
	if b.cfg.BeforeStep != nil {
		acquireCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		release, err := b.cfg.BeforeStep(acquireCtx)
		cancel()
		if err != nil {
			return err
		}
		defer release()
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	return b.stepRuns(ctx)
}

func rateLimited(err error) bool {
	var ae *apiError
	return errors.As(err, &ae) && ae.Status == http.StatusTooManyRequests
}

func (b *Bridge) queueCleanup(id string) {
	for _, existing := range b.state.Cleanup {
		if existing == id {
			return
		}
	}
	b.state.Cleanup = append(b.state.Cleanup, id)
}
func (b *Bridge) cleanup(ctx context.Context) {
	if len(b.state.Cleanup) == 0 {
		return
	}
	cleanupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := b.cancelSession(cleanupCtx, b.state.Cleanup[0]); err != nil {
		return
	}
	b.state.Cleanup = b.state.Cleanup[1:]
	if err := b.persist(); err != nil {
		b.log.ErrorContext(ctx, "cannot persist remote cleanup", "error", err)
	}
}

// Bind the journal to the connection so a restart cannot adopt another configuration's tasks.
func (b *Bridge) binding() string {
	multicaURL := b.multica.base
	if b.cfg.LoadState != nil {
		multicaURL = ""
	}
	sum := sha256.Sum256([]byte(strings.Join([]string{
		multicaURL, b.cfg.WorkspaceID, b.remote.base, b.cfg.JournalEnvironmentID,
	}, "\n")))
	return hex.EncodeToString(sum[:])
}
