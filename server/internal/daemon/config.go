package daemon

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/mattn/go-shellwords"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/daemon/localenv"
	"github.com/multica-ai/multica/server/pkg/agent"
)

const (
	DefaultServerURL    = "ws://localhost:8080/ws"
	DefaultPollInterval = 30 * time.Second
	// DefaultWSClaimPollInterval is the upper bound for missed-event safety
	// polls while task availability and claims use a healthy WebSocket. The
	// poller applies downward-only jitter before each sleep.
	DefaultWSClaimPollInterval = 3 * time.Minute
	DefaultHeartbeatInterval   = 15 * time.Second
	// DefaultAgentTimeout is the optional absolute wall-clock cap on a single
	// agent run. 0 = no cap: a run is bounded only by the inactivity watchdog
	// (DefaultAgentIdleWatchdog), so a session that keeps emitting events is
	// never killed merely for running long (MUL-3064). Operators who want a
	// hard ceiling for cost/resource control can set MULTICA_AGENT_TIMEOUT.
	DefaultAgentTimeout                   = 0
	DefaultCodexSemanticInactivityTimeout = 10 * time.Minute
	DefaultCodexHandshakeTimeout          = 30 * time.Second
	DefaultCodexTurnInterruptTimeout      = 2 * time.Second
	// DefaultCodexResumeContextPercent sits well below Codex's own
	// auto-compaction point (about 90% of the window): a thread already that
	// full re-compacts within a few tool calls of a resumed run, and each
	// compaction keeps every earlier run prompt (GH #11652).
	DefaultCodexResumeContextPercent   = 60
	DefaultCodexThreadHandshakeTimeout = 60 * time.Second
	// DefaultOpenCodeIdleWatchdog shortens the no-message budget for OpenCode
	// runs while they are not executing a tool. OpenCode streams text and tool
	// events incrementally, so a completely silent interval here covers both a
	// missing first model token and a stalled response stream. The generic
	// AgentIdleWatchdog remains the global enable/disable switch.
	DefaultOpenCodeIdleWatchdog = 10 * time.Minute
	// DefaultAgentIdleWatchdog is the per-task safety net that force-stops a
	// run when the backend has emitted no message for this long AND its
	// message queue is empty. Backends like Claude Code can hang indefinitely
	// on a stuck child process (e.g. `docker ps` against a frozen dockerd),
	// in which case `cmd.Wait()` never returns. With no wall-clock cap
	// (DefaultAgentTimeout = 0) such a run would otherwise sit at "running"
	// forever, so this watchdog is its sole liveness net.
	//
	// The budget answers one question: how long may the LONGEST legitimate
	// silent step take? Not "how fast do we want to notice a hang". Those
	// two costs are wildly asymmetric — force-stopping a healthy run throws
	// away the work and flips the issue to blocked, while noticing a hang
	// late only holds a concurrency slot. So the value tracks the legitimate
	// end: a single RFC-length assistant message (MUL-2300, which moved this
	// from 5 min to 30 min), a subagent, a full test suite. 30 min still cut
	// real work short, so this is 2h.
	//
	// Set MULTICA_AGENT_IDLE_WATCHDOG=0 to disable the whole watchdog suite.
	DefaultAgentIdleWatchdog                    = 2 * time.Hour
	DefaultRuntimeName                          = "Local Agent"
	DefaultWorkspaceBootstrapSyncInterval       = 30 * time.Second
	DefaultWorkspaceLegacySyncInterval          = 5 * time.Minute
	DefaultWorkspaceSyncInterval                = 30 * time.Minute
	DefaultWorkspaceSyncMaxBackoff              = 30 * time.Minute
	DefaultHealthPort                           = 19514
	DefaultMaxConcurrentTasks                   = 20
	DefaultGCInterval                           = 2 * time.Hour
	DefaultGCTTL                                = 24 * time.Hour          // 1 day — AI-coding issues rarely stay open long
	DefaultGCCompletedTaskTTL                   = 14 * 24 * time.Hour     // 14 days — bound completed issue-task env retention on every server; see the MULTICA_GC_COMPLETED_TASK_TTL comment in LoadConfig
	DefaultGCUnchangedCheckoutTTL               = 24 * time.Hour          // 1 day — reclaim clean read-only workdir/<repo> checkouts on open issues while keeping logs/output
	DefaultGCIdleChatCheckoutTTL                = 7 * 24 * time.Hour      // 7 days — reclaim clean workdir/<repo> checkouts on idle active chats while keeping metadata and history
	DefaultGCOrphanTTL                          = 72 * time.Hour          // 3 days — orphans with no meta (crashes, pre-GC leftovers)
	DefaultGCArtifactTTL                        = 12 * time.Hour          // 12h — drop regenerable artifacts once a task has been completed this long
	DefaultGCMaxBytes                     int64 = 50 * 1024 * 1024 * 1024 // 50 GiB — soft disk quota ceiling for WorkspacesRoot triggering tiered LRU eviction (0 disables)
	DefaultGCGoCacheMaxBytes              int64 = 20 * 1024 * 1024 * 1024 // 20 GiB — size cap of the Go build cache tasks share (0 leaves tasks on the user's own GOCACHE)
	DefaultGCDiskLowWatermark             int64 = 30 * 1024 * 1024 * 1024 // 30 GiB — free space below which a GC cycle runs at once instead of on the next tick (0 disables)
	DefaultGCDiskCriticalWatermark        int64 = 5 * 1024 * 1024 * 1024  // 5 GiB — free space below which no new task is claimed (0 disables)
	DefaultGCCodexSessionTTL                    = 14 * 24 * time.Hour     // 14 days — reclaim per-issue Codex session stores untouched this long
	DefaultGCHermesMemoryTTL                    = 90 * 24 * time.Hour     // 90 days — reclaim per-agent Hermes memory stores untouched this long (long: reclaiming these is visible amnesia, and they are a few markdown files)
	DefaultGCHermesSessionTTL                   = 14 * 24 * time.Hour     // 14 days — reclaim per-conversation Hermes session stores untouched this long (matches Codex: these hold transcripts, and losing an idle one restarts the thread rather than the agent's notes)
	DefaultGCRepoTTL                            = 30 * 24 * time.Hour     // 30 days — evict a bare repo cache no task has checked out this long
	DefaultGCRepoMaintenancePruneAge            = 7 * 24 * time.Hour      // 7 days — reflog expiry and `git gc --prune` horizon for bare repo maintenance
	DefaultRepoCachePartialClone                = true                    // enable `--filter=blob:none` partial bare clones with automatic fallback when unsupported
	// DefaultGCTaskTempLegacyTTL is 0 — disabled. Per-task temp dirs left by a
	// daemon predating the temp dir execution lock carry no liveness signal at
	// all, and age cannot supply one: a task may legitimately run for weeks
	// (DefaultAgentTimeout is 0), a pre-lock daemon on another profile can
	// still be running one, and every daemon on the machine shares the temp
	// base. Reclaiming those is therefore an operator's explicit call, made
	// when no pre-lock daemon is running here. Dirs that DO carry the lock are
	// reclaimed on liveness and never touch this knob.
	DefaultGCTaskTempLegacyTTL     = time.Duration(0)
	DefaultAutoUpdateCheckInterval = 6 * time.Hour // how often the daemon polls GitHub for a newer CLI release
)

// DefaultGCArtifactPatterns lists basename matches that the GC loop treats as
// regenerable build and dependency caches. Removal always protects Git-tracked
// files (`git ls-files`), nested Git checkouts, and symlinks/Windows junctions.
// Generic names (`dist`, `build`, `out`, `target`, `venv`, `coverage`) inside a
// Git checkout additionally require positive `.gitignore` confirmation
// (`git check-ignore`) before removal. Set MULTICA_GC_ARTIFACT_PATTERNS to
// override the list per deployment.
var DefaultGCArtifactPatterns = []string{
	// JavaScript / TypeScript / Frontend
	"node_modules",
	".next",
	".turbo",
	"dist",
	"build",
	"out",
	".vite",
	".cache",
	".nuxt",
	".svelte-kit",
	"coverage",
	".parcel-cache",
	".pnpm-store",
	// Rust
	"target",
	// Python
	".venv",
	"venv",
	"__pycache__",
	".pytest_cache",
	".mypy_cache",
	".ruff_cache",
	".tox",
	// Mobile / JVM / Swift / Dart
	"DerivedData",
	"Pods",
	".gradle",
	".dart_tool",
	".build",
}

// Config holds all daemon configuration.
type Config struct {
	ServerBaseURL                  string
	DaemonID                       string
	LegacyDaemonIDs                []string // historical daemon_ids this machine may have registered under; reported at register time so the server can merge old runtime rows
	DeviceName                     string
	RuntimeName                    string
	CLIVersion                     string                // multica CLI version (e.g. "0.1.13")
	CLICommit                      string                // full build revision embedded in the running CLI; empty/unknown if unavailable
	LaunchedBy                     string                // "desktop" when spawned by the Electron app, empty for standalone
	HandoffSuccessor               bool                  // started by a daemon that restarted itself; startup then waits out server outages instead of exiting
	Profile                        string                // profile name (empty = default)
	Agents                         map[string]AgentEntry // keyed by provider: claude, codebuddy, codex, copilot, opencode, codearts, deveco, openclaw, hermes, pi, cursor, kimi, reasonix, dsh, kiro, antigravity, qoder, qoderclicn, traecli, grok, qwen, qwenpaw, droid, amp, mcode, muse, devin, dim, zeroclaw, museapp (plus built-in runtime identities from agent.BuiltinRuntimes, e.g. omp)
	WorkspacesRoot                 string                // base path for execution envs (default: ~/multica_workspaces)
	HealthPort                     int                   // local HTTP port for health checks (default: 19514)
	MaxConcurrentTasks             int                   // max tasks running in parallel (default: 20)
	GCEnabled                      bool                  // enable periodic workspace garbage collection (default: true)
	GCInterval                     time.Duration         // how often the GC loop runs (default: 2h)
	GCTTL                          time.Duration         // clean dirs whose issue is done/cancelled and updated_at < now()-TTL (default: 24h)
	GCCompletedTaskTTL             time.Duration         // fully clean inactive issue-task envs; local_directory envs expire only codex-home, preserving daemon logs/output and externally stored sessions (default: 14d; 0 disables)
	GCUnchangedCheckoutTTL         time.Duration         // reclaim clean read-only workdir/<repo> checkouts on open issues while keeping envRoot logs/output (default: 24h; 0 disables)
	GCIdleChatCheckoutTTL          time.Duration         // reclaim clean workdir/<repo> checkouts on idle active chats while keeping chat metadata and history (default: 7d; 0 disables)
	GCOrphanTTL                    time.Duration         // clean orphan dirs with no meta, or dirs whose issue gc-check returns 404, once they exceed this age (default: 72h). The 404 path uses the same TTL — a scoped-down token can't instantly wipe live workspaces.
	GCArtifactTTL                  time.Duration         // once a task has been completed for at least this long, drop regenerable artifacts: pattern-matched build outputs when the parent record keeps the directory (an open issue), and the exact daemon-managed Codex cache for every task kind (default: 12h, set 0 to disable both)
	GCArtifactPatterns             []string              // basename patterns whose subtrees are removed during artifact cleanup
	GCMaxBytes                     int64                 // soft disk quota ceiling for WorkspacesRoot triggering tiered LRU eviction (default: 50 GiB; 0 disables)
	GCGoCacheMaxBytes              int64                 // size cap of the daemon-owned Go build cache that tasks get as GOCACHE; least recently used entries are evicted past it (default: 20 GiB; 0 leaves tasks on the user's own GOCACHE and the daemon touches no Go cache). A GOCACHE the user set, in the environment or with `go env -w`, is always left in charge
	GCDiskLowWatermark             int64                 // free space on the volume holding WorkspacesRoot below which a GC cycle runs immediately, build cache first and then the workspace quota tightened by the shortfall (default: 30 GiB, capped at 15% of the volume but never below GCDiskCriticalWatermark; 0 disables)
	GCDiskCriticalWatermark        int64                 // free space below which the daemon stops claiming new tasks until space is back, so a full disk does not fail the tasks already running (default: 5 GiB, capped at 10% of the volume unless GCDiskCriticalWatermarkSet; 0 disables)
	GCDiskCriticalWatermarkSet     bool                  // GCDiskCriticalWatermark was set by the user, so it applies as is whatever the volume's size
	GCRepoTTL                      time.Duration         // evict a cached bare repo under .repos once no task has created a worktree from it for this long, it has no worktrees left, and it is no longer attached to any watched workspace (default: 30d, set 0 to disable)
	GCRepoMaintenanceEnabled       bool                  // run reflog expiry and git gc after stale agent refs are removed (default: true; disable independently as an operational kill switch)
	GCRepoMaintenancePruneAge      time.Duration         // reflog expiry and `git gc --prune` horizon for bare repo maintenance (default: 7d)
	RepoCachePartialClone          bool                  // enable `--filter=blob:none` partial bare clones with automatic fallback when unsupported (default: true)
	GCCodexSessionTTL              time.Duration         // reclaim a per-issue Codex session store (~/.codex/multica-sessions/<agent>/<issue>) untouched for at least this long, so a done/abandoned issue's conversation history does not accumulate forever (default: 14d, set 0 to disable)
	GCClaudeSessionTTL             time.Duration         // reclaim orphan Claude project transcript dirs (~/.claude/projects/<encoded-cwd>/) whose Multica task workdir no longer exists (default: 14d, set 0 to disable)
	GCHermesMemoryTTL              time.Duration         // reclaim a per-agent Hermes memory store (<profile dir>/hermes-state/<agent>/<profile>) untouched for at least this long, so a deleted agent's memory does not sit on disk forever (default: 90d, set 0 to disable)
	GCHermesSessionTTL             time.Duration         // reclaim a per-conversation Hermes session store (<profile dir>/hermes-sessions/<agent>/<profile>/<conversation>) untouched for at least this long, so a done or abandoned conversation's transcript does not accumulate forever (default: 14d, set 0 to disable)
	GCTaskTempLegacyTTL            time.Duration         // reclaim a per-task temp dir (<temp base>/multica-task-*) that carries no execution lock — i.e. left by a daemon predating the lock — once nothing inside it has been touched for this long. Dirs that DO carry the lock are reclaimed on liveness, never on age, so this knob does not apply to them. Neither does it reclaim a dir holding no task content — an old empty leftover, or a shell left by a daemon that died between creating the dir and publishing its lock — because holding no content is exactly what a dir currently being published looks like (default: 0, disabled — see DefaultGCTaskTempLegacyTTL)
	AutoUpdateEnabled              bool                  // periodically check for a newer CLI release and self-update when idle (default: true on Multica Cloud, false on self-host)
	AutoUpdateCheckInterval        time.Duration         // how often the auto-update loop polls for a new release (default: 6h)
	AutoReloadEnabled              bool                  // restart when the multica binary on disk no longer matches the running version (default: true for CLI-launched daemons)
	EnvPublicHost                  string                // host in issue environment URLs, as localenv.ParsePublicHost returns it (default: localhost, which opens only on this machine)
	PollInterval                   time.Duration
	WSClaimPollInterval            time.Duration // upper bound for healthy WS batch-claim safety polls; actual sleeps use downward-only jitter
	HeartbeatInterval              time.Duration
	AgentTimeout                   time.Duration
	CodexSemanticInactivityTimeout time.Duration
	// CodexFirstTurnNoProgressTimeout is an explicit override for the Codex
	// first-turn no-progress ceiling (MULTICA_CODEX_FIRST_TURN_TIMEOUT). 0 means
	// unset: the backend checks a silent turn once per default window and keeps
	// waiting for a few windows unless something points to a failure. A positive
	// value is a fixed ceiling instead (GH #3262).
	CodexFirstTurnNoProgressTimeout time.Duration
	CodexHandshakeTimeout           time.Duration
	CodexInheritUserHooks           bool
	CodexHooksEnvOverride           bool
	// CodexTurnInterruptTimeout is the bounded grace period after cancellation
	// for app-server to acknowledge turn/interrupt and emit turn/completed.
	// Operators can tune it with MULTICA_CODEX_TURN_INTERRUPT_TIMEOUT using the
	// latency recorded in the Codex lifecycle logs.
	CodexTurnInterruptTimeout   time.Duration
	CodexThreadHandshakeTimeout time.Duration
	// CodexResumeContextPercent starts a fresh Codex thread instead of
	// resuming one whose latest request used at least this percentage of the
	// model's context window (MULTICA_CODEX_RESUME_CONTEXT_PERCENT). 0 disables.
	CodexResumeContextPercent int
	OpenCodeIdleWatchdog      time.Duration // OpenCode-specific no-message window; 0 falls back to AgentIdleWatchdog and values above it cannot extend the global bound
	AgentIdleWatchdog         time.Duration // force-stop a run when the backend goes silent this long with an empty queue (0 = disabled)
	AgentToolWatchdog         time.Duration // force-stop a run when a single tool call stays in flight (silent) this long (0 = never force-stop during a tool call, which now also covers a live Cursor background shell); defaults to AgentIdleWatchdog, so operators tune one number unless they deliberately want a wider tool budget
	ClaudeArgs                []string
	CodexArgs                 []string
	CodebuddyArgs             []string
	QwenArgs                  []string
	DroidArgs                 []string
	AmpArgs                   []string
	QwenpawArgs               []string

	// ProfileCommandOverrides maps a custom runtime profile_id -> the absolute
	// executable path to use for that profile on THIS machine (MUL-3284).
	// Sourced from the local CLI config (cli.CLIConfig.ProfileCommandOverrides),
	// written by `multica runtime profile set-path`. appendProfileRuntimes
	// prefers a matching, executable override over resolving the profile's
	// command_name on PATH. nil/empty means "always resolve via PATH".
	ProfileCommandOverrides map[string]string
}

// Overrides allows CLI flags to override environment variables and defaults.
// Zero values are ignored and the env/default value is used instead.
type Overrides struct {
	ServerURL           string
	WorkspacesRoot      string
	PollInterval        time.Duration
	WSClaimPollInterval time.Duration
	HeartbeatInterval   time.Duration
	// AgentTimeout is a pointer so an explicit `--agent-timeout 0` (no cap) is
	// distinguishable from "flag not passed". nil = use env/default.
	AgentTimeout                   *time.Duration
	AgentIdleWatchdog              *time.Duration
	AgentToolWatchdog              *time.Duration
	CodexSemanticInactivityTimeout time.Duration
	CodexHandshakeTimeout          time.Duration
	CodexInheritUserHooks          bool
	MaxConcurrentTasks             int
	DaemonID                       string
	DeviceName                     string
	RuntimeName                    string
	Profile                        string // profile name (empty = default)
	HealthPort                     int    // health check port (0 = use default)
	// AllowNoAgents is reserved for read-only local configuration probes. Daemon
	// startup keeps the default false and still refuses to run with no agent CLI.
	AllowNoAgents bool
	// DisableAutoUpdate, when true, forces the auto-update poller off. There
	// is no symmetric "force on" override because the env/default already
	// resolves to enabled; the flag exists so users can opt out from the CLI.
	DisableAutoUpdate       bool
	AutoUpdateCheckInterval time.Duration // 0 = use env/default
	// DisableAutoReload, when true, forces the on-disk version watcher off.
	// Single-direction for the same reason as DisableAutoUpdate: the
	// env/default already resolves to enabled.
	DisableAutoReload bool
}

// installAgentCLIHint tells the user what to do when this machine has no agent
// to run.
const installAgentCLIHint = "install claude, codebuddy, codearts, codex, copilot, opencode, deveco, openclaw, hermes, pi, omp, cursor-agent, kimi, reasonix, dsh, kiro-cli, agy, qodercli, qoderclicn, traecli, grok, qwen, qwenpaw, droid, amp, mcode, muse, devin, dim, zeroclaw, or zcode and ensure it is on PATH"

// LoadConfig builds the daemon configuration from environment variables
// and optional CLI flag overrides.
func LoadConfig(overrides Overrides) (Config, error) {
	// Server URL: override > env > default
	rawServerURL := envOrDefault("MULTICA_SERVER_URL", DefaultServerURL)
	if overrides.ServerURL != "" {
		rawServerURL = overrides.ServerURL
	}
	serverBaseURL, err := NormalizeServerBaseURL(rawServerURL)
	if err != nil {
		return Config{}, err
	}

	// Apply backend overrides from the CLI config file (issue #3875).
	//
	// CLIConfig.Backends.OpenClaw lets users record "which OpenClaw on this
	// machine, and where its state lives" in a versioned, UI-editable file
	// instead of a launchctl env hack. We translate those fields into the
	// same env vars the rest of LoadConfig already honors:
	//
	//   - MULTICA_OPENCLAW_PATH: read by probe() via envOrDefault for the
	//     binary lookup; pre-existing path.
	//   - OPENCLAW_STATE_DIR:    OpenClaw's own env var; the daemon already
	//     forwards it to spawned children via mergeEnv (server/pkg/agent/...).
	//   - MULTICA_OPENCLAW_CLI_TIMEOUT: read by execenv when it sets the
	//     deadline on each `openclaw config ...` call during task prep.
	//
	// Precedence is "env wins over config wins over default" — same shape
	// users already get with MULTICA_OPENCLAW_PATH today. We achieve it with
	// LookupEnv guards: if the user already exported the env var (in their
	// shell, via launchctl, or via the systemd unit), we leave it alone;
	// otherwise we Setenv from the config file. This keeps every downstream
	// consumer (probe, buildEnv, child processes) on the existing code path
	// without inventing a new plumbing channel.
	//
	// Errors loading CLIConfig are non-fatal: a missing or malformed config
	// file should not prevent daemon startup, since the daemon can still run
	// purely from env-var configuration. We log a warning and proceed with
	// no overrides.
	var profileCommandOverrides map[string]string
	if cliCfg, err := cli.LoadCLIConfigForProfile(overrides.Profile); err != nil {
		slog.Warn("could not load CLI config for backend overrides; proceeding without",
			"profile", overrides.Profile, "err", err)
	} else {
		if oc := openclawOverrideFrom(cliCfg); oc != nil {
			applyOpenclawOverride(oc)
		}
		// Per-machine custom-runtime command path overrides (MUL-3284).
		// Copy into our own map so later mutation of the loaded config can't
		// alias daemon state, and so an empty map normalizes to nil.
		if len(cliCfg.ProfileCommandOverrides) > 0 {
			profileCommandOverrides = make(map[string]string, len(cliCfg.ProfileCommandOverrides))
			for id, path := range cliCfg.ProfileCommandOverrides {
				if id == "" || strings.TrimSpace(path) == "" {
					continue
				}
				profileCommandOverrides[id] = path
			}
		}
	}

	// Discover installed agent CLIs. Extracted so the periodic workspace sync
	// can re-run the same discovery on a live daemon (MUL-5439).
	agents := probeAgentCLIs()
	if len(agents) == 0 && !overrides.AllowNoAgents {
		return Config{}, fmt.Errorf("no agent CLI found: %s", installAgentCLIHint)
	}

	claudeArgs, err := shellArgsFromEnv("MULTICA_CLAUDE_ARGS")
	if err != nil {
		return Config{}, err
	}
	codexArgs, err := shellArgsFromEnv("MULTICA_CODEX_ARGS")
	if err != nil {
		return Config{}, err
	}
	codebuddyArgs, err := shellArgsFromEnv("MULTICA_CODEBUDDY_ARGS")
	if err != nil {
		return Config{}, err
	}
	qwenArgs, err := shellArgsFromEnv("MULTICA_QWEN_ARGS")
	if err != nil {
		return Config{}, err
	}
	ampArgs, err := shellArgsFromEnv("MULTICA_AMP_ARGS")
	if err != nil {
		return Config{}, err
	}
	droidArgs, err := shellArgsFromEnv("MULTICA_DROID_ARGS")
	if err != nil {
		return Config{}, err
	}
	qwenpawArgs, err := shellArgsFromEnv("MULTICA_QWENPAW_ARGS")
	if err != nil {
		return Config{}, err
	}

	// Host info
	host, err := os.Hostname()
	if err != nil || strings.TrimSpace(host) == "" {
		host = "local-machine"
	}

	// Durations: override > env > default
	pollInterval, err := durationFromEnv("MULTICA_DAEMON_POLL_INTERVAL", DefaultPollInterval)
	if err != nil {
		return Config{}, err
	}
	if overrides.PollInterval > 0 {
		pollInterval = overrides.PollInterval
	}
	wsClaimPollInterval, err := durationFromEnv("MULTICA_DAEMON_WS_CLAIM_POLL_INTERVAL", DefaultWSClaimPollInterval)
	if err != nil {
		return Config{}, err
	}
	if overrides.WSClaimPollInterval > 0 {
		wsClaimPollInterval = overrides.WSClaimPollInterval
	}
	if wsClaimPollInterval <= 0 {
		return Config{}, fmt.Errorf("MULTICA_DAEMON_WS_CLAIM_POLL_INTERVAL must be positive (got %s)", wsClaimPollInterval)
	}

	heartbeatInterval, err := durationFromEnv("MULTICA_DAEMON_HEARTBEAT_INTERVAL", DefaultHeartbeatInterval)
	if err != nil {
		return Config{}, err
	}
	if overrides.HeartbeatInterval > 0 {
		heartbeatInterval = overrides.HeartbeatInterval
	}

	agentTimeout, err := durationFromEnv("MULTICA_AGENT_TIMEOUT", DefaultAgentTimeout)
	if err != nil {
		return Config{}, err
	}
	if overrides.AgentTimeout != nil {
		agentTimeout = *overrides.AgentTimeout
	}

	// MULTICA_AGENT_IDLE_WATCHDOG=0 disables the per-task idle watchdog. We
	// route 0 through durationFromEnv so the operator can opt out without
	// patching the binary; any positive duration overrides DefaultAgentIdleWatchdog.
	agentIdleWatchdog, err := durationFromEnv("MULTICA_AGENT_IDLE_WATCHDOG", DefaultAgentIdleWatchdog)
	if err != nil {
		return Config{}, err
	}
	if overrides.AgentIdleWatchdog != nil {
		agentIdleWatchdog = *overrides.AgentIdleWatchdog
	}
	// MULTICA_OPENCODE_IDLE_WATCHDOG narrows the no-message window for
	// OpenCode's streamed model responses. Zero removes the provider-specific
	// override and falls back to MULTICA_AGENT_IDLE_WATCHDOG; positive values
	// cannot extend the global bound, and the global zero still disables the
	// whole mechanism.
	openCodeIdleWatchdog, err := durationFromEnv("MULTICA_OPENCODE_IDLE_WATCHDOG", DefaultOpenCodeIdleWatchdog)
	if err != nil {
		return Config{}, err
	}

	// The in-flight-tool budget defaults to the idle budget: the tool window
	// only ever existed because 30 min was too short for a real build/install/
	// test, and now that the idle budget is sized for the longest legitimate
	// silent step it already covers those.
	//
	// The derivation tracks in BOTH directions, which is the point of collapsing
	// this to one number. Raising MULTICA_AGENT_IDLE_WATCHDOG no longer leaves
	// tool calls silently pinned to the old ceiling — and lowering it now also
	// lowers the tool budget, where previously a shortened idle window left
	// tools at a separate, larger 2h. That second direction is a real behaviour
	// change for anyone who had deliberately shortened the idle window; the
	// override below is how they keep the two apart.
	//
	// MULTICA_AGENT_TOOL_WATCHDOG still overrides for the deliberate "tools may
	// run longer than the model may think" case, and 0 keeps its meaning: never
	// force-stop while a tool is in flight.
	//
	// A Cursor background shell counts as in flight for as long as the launched
	// process lives, not just until Cursor reports the launch complete — that is
	// what keeps a legitimate long background job on the tool budget instead of
	// the shorter idle one. The consequence at 0 is the same one a foreground
	// tool that never returns already has: such a run is bounded only by
	// MULTICA_AGENT_TIMEOUT, which is itself 0 by default. Operators who want a
	// stalled background shell bounded must leave this non-zero.
	agentToolWatchdog, err := durationFromEnv("MULTICA_AGENT_TOOL_WATCHDOG", agentIdleWatchdog)
	if err != nil {
		return Config{}, err
	}
	if overrides.AgentToolWatchdog != nil {
		agentToolWatchdog = *overrides.AgentToolWatchdog
	}

	// Codex runs a semantic-inactivity timer of its own inside the app-server
	// protocol, and unlike the daemon's watchdog it is NOT tool-aware: a
	// commandExecution that emits nothing for the whole window trips it even
	// though a tool is plainly in flight. That one timer therefore stands in
	// for BOTH daemon watchdogs on a Codex run, so it has to be sized like the
	// larger of them — otherwise a quiet test suite or an output-buffering
	// `docker build` dies at the Codex ceiling long before the daemon budget
	// that was supposed to protect it, and "we raised the budget to 2h" is
	// simply false for Codex users.
	//
	// A tool budget of 0 means "never force-stop while a tool is in flight",
	// which this timer cannot express — it has no way to see the tool. It falls
	// back to the idle budget rather than running unbounded, which is the
	// conservative reading.
	//
	// When the whole watchdog suite is disabled (idle = 0), Codex keeps its own
	// built-in default. Disabling the daemon's watchdogs has never disabled this
	// timer, and quietly turning it into "unbounded" here would be a much larger
	// change than this one.
	codexSemanticDefault := DefaultCodexSemanticInactivityTimeout
	if agentIdleWatchdog > 0 {
		codexSemanticDefault = max(agentIdleWatchdog, agentToolWatchdog)
	}
	codexSemanticInactivityTimeout, err := durationFromEnv("MULTICA_CODEX_SEMANTIC_INACTIVITY_TIMEOUT", codexSemanticDefault)
	if err != nil {
		return Config{}, err
	}
	if overrides.CodexSemanticInactivityTimeout > 0 {
		codexSemanticInactivityTimeout = overrides.CodexSemanticInactivityTimeout
	}

	// 0 = unset: the codex backend keeps its default first-turn ceiling. A
	// positive value is an explicit operator override (GH #3262 / #5959).
	codexFirstTurnNoProgressTimeout, err := durationFromEnv("MULTICA_CODEX_FIRST_TURN_TIMEOUT", 0)
	if err != nil {
		return Config{}, err
	}
	// The first-turn override only raises the first-turn watchdog, not the
	// concurrent semantic-inactivity timer that the same first status:running
	// arms — and the semantic timer is armed FIRST (codex.go resets it before
	// creating the first-turn timer). When the override is >= the semantic
	// timeout the effective first-item wait is truncated to the semantic
	// timeout: at equal durations the semantic deadline is reached first, and
	// even when both fire together Go's select does not deterministically
	// favour the first-turn branch. The failure is then classified as semantic
	// inactivity rather than first-turn no-progress, which disables the
	// transient model-catalog startup retry (GH #3291). Warn unless the semantic
	// timeout is set strictly above the first-turn timeout.
	if codexFirstTurnNoProgressTimeout > 0 {
		effectiveSemanticTimeout := codexSemanticInactivityTimeout
		if effectiveSemanticTimeout <= 0 {
			effectiveSemanticTimeout = DefaultCodexSemanticInactivityTimeout
		}
		if codexFirstTurnNoProgressTimeout >= effectiveSemanticTimeout {
			slog.Warn("MULTICA_CODEX_FIRST_TURN_TIMEOUT is greater than or equal to the semantic-inactivity timeout; the effective first-turn wait is truncated to the semantic timeout and the model-catalog startup retry is disabled. Because the semantic timer is armed first and equal durations do not deterministically favour the first-turn deadline, set MULTICA_CODEX_SEMANTIC_INACTIVITY_TIMEOUT strictly above MULTICA_CODEX_FIRST_TURN_TIMEOUT (with some margin) to preserve it.",
				"first_turn_timeout", codexFirstTurnNoProgressTimeout.String(),
				"semantic_inactivity_timeout", effectiveSemanticTimeout.String(),
			)
		}
	}

	codexHandshakeTimeout, err := durationFromEnv("MULTICA_CODEX_HANDSHAKE_TIMEOUT", DefaultCodexHandshakeTimeout)
	if err != nil {
		return Config{}, err
	}
	if codexHandshakeTimeout <= 0 {
		codexHandshakeTimeout = DefaultCodexHandshakeTimeout
	}
	if overrides.CodexHandshakeTimeout > 0 {
		codexHandshakeTimeout = overrides.CodexHandshakeTimeout
	}
	// Preserve the legacy global override semantics while giving the heavy
	// thread RPCs a wider built-in default. The CLI resolves flag, env and
	// persisted config values into Overrides, while embedded callers may reach
	// LoadConfig with the environment directly.
	codexThreadHandshakeTimeout := DefaultCodexThreadHandshakeTimeout
	if raw, ok := os.LookupEnv("MULTICA_CODEX_HANDSHAKE_TIMEOUT"); ok && strings.TrimSpace(raw) != "" {
		if parsed, parseErr := parseFlexDuration(strings.TrimSpace(raw)); parseErr == nil && parsed > 0 {
			codexThreadHandshakeTimeout = codexHandshakeTimeout
		}
	}
	if overrides.CodexHandshakeTimeout > 0 {
		codexThreadHandshakeTimeout = overrides.CodexHandshakeTimeout
	}
	codexTurnInterruptTimeout, err := durationFromEnv("MULTICA_CODEX_TURN_INTERRUPT_TIMEOUT", DefaultCodexTurnInterruptTimeout)
	if err != nil {
		return Config{}, err
	}
	if codexTurnInterruptTimeout <= 0 {
		codexTurnInterruptTimeout = DefaultCodexTurnInterruptTimeout
	}

	codexResumeContextPercent, err := intFromEnv("MULTICA_CODEX_RESUME_CONTEXT_PERCENT", DefaultCodexResumeContextPercent)
	if err != nil {
		return Config{}, err
	}
	if codexResumeContextPercent < 0 || codexResumeContextPercent > 100 {
		return Config{}, fmt.Errorf("MULTICA_CODEX_RESUME_CONTEXT_PERCENT: must be between 0 and 100, got %d", codexResumeContextPercent)
	}

	maxConcurrentTasks, err := intFromEnv("MULTICA_DAEMON_MAX_CONCURRENT_TASKS", DefaultMaxConcurrentTasks)
	if err != nil {
		return Config{}, err
	}
	if overrides.MaxConcurrentTasks > 0 {
		maxConcurrentTasks = overrides.MaxConcurrentTasks
	}

	// Profile
	profile := overrides.Profile

	// daemon_id resolution: override > env > persistent UUID on disk.
	// The persistent UUID is written once to `<profile-dir>/daemon.id` and
	// then reused forever so hostname drift (.local suffix, system rename,
	// mDNS state, profile switch) no longer mints a new runtime identity.
	// Callers may still pin a specific id via MULTICA_DAEMON_ID or the
	// override field (e.g. for tests or embedded environments).
	daemonID := strings.TrimSpace(os.Getenv("MULTICA_DAEMON_ID"))
	if overrides.DaemonID != "" {
		daemonID = overrides.DaemonID
	}
	if daemonID == "" {
		persisted, err := EnsureDaemonID(profile)
		if err != nil {
			return Config{}, fmt.Errorf("ensure daemon id: %w", err)
		}
		daemonID = persisted
	}
	// Historical daemon_ids derived from the current hostname/profile. The
	// server uses these at register time to merge any pre-UUID runtime rows
	// for this machine into the new UUID-keyed row and delete the stale ones.
	legacyDaemonIDs := LegacyDaemonIDs(host, profile)
	// Pre-change (#1220) daemon identity was stored per profile, which means
	// the same machine could end up with multiple leftover daemon.id files
	// — e.g. ~/.multica/daemon.id (default) plus ~/.multica/profiles/<x>/
	// daemon.id. Surface those UUIDs so the server can merge their runtime
	// rows into the canonical machine UUID. Fatal-free: a broken profiles
	// dir shouldn't block startup.
	if uuids, err := LegacyDaemonUUIDs(); err == nil {
		legacyDaemonIDs = append(legacyDaemonIDs, uuids...)
	}
	// Strip anything that collides with the resolved daemon_id (e.g. when
	// the user explicitly pins MULTICA_DAEMON_ID=<hostname>, or when the
	// canonical id was itself promoted from a pre-change profile file).
	legacyDaemonIDs = filterLegacyIDs(legacyDaemonIDs, daemonID)

	deviceName := envOrDefault("MULTICA_DAEMON_DEVICE_NAME", host)
	if overrides.DeviceName != "" {
		deviceName = overrides.DeviceName
	}

	runtimeName := envOrDefault("MULTICA_AGENT_RUNTIME_NAME", DefaultRuntimeName)
	if overrides.RuntimeName != "" {
		runtimeName = overrides.RuntimeName
	}

	// Workspaces root: override > env > default (~/multica_workspaces or ~/multica_workspaces_<profile>)
	workspacesRoot, err := ResolveWorkspacesRoot(profile, overrides.WorkspacesRoot)
	if err != nil {
		return Config{}, err
	}

	// Health port: override > default
	healthPort := DefaultHealthPort
	if overrides.HealthPort > 0 {
		healthPort = overrides.HealthPort
	}

	// GC config: env > defaults
	gcEnabled := true
	if v := os.Getenv("MULTICA_GC_ENABLED"); v == "false" || v == "0" {
		gcEnabled = false
	}
	gcInterval, err := durationFromEnv("MULTICA_GC_INTERVAL", DefaultGCInterval)
	if err != nil {
		return Config{}, err
	}
	gcTTL, err := durationFromEnv("MULTICA_GC_TTL", DefaultGCTTL)
	if err != nil {
		return Config{}, err
	}
	// Full removal of a completed task environment is irreversible: it takes
	// the checkout, .git (including work an agent left uncommitted), output/
	// and logs/ with it. The default is bounded on every server, self-host
	// included, because unbounded retention fills the disk of any long-lived
	// daemon whose issues sit open (in review, awaiting response, backlog) and
	// nobody is watching it. 14d is deliberately generous: past that much idle
	// time main has usually moved far enough that a fresh checkout beats a
	// stale worktree. Operators who want the old keep-until-terminal behavior
	// set MULTICA_GC_COMPLETED_TASK_TTL=0.
	// Local-directory tasks keep their daemon logs and output; this TTL removes
	// only their Codex home, and only when session history is stored elsewhere.
	gcCompletedTaskTTL, err := durationFromEnv("MULTICA_GC_COMPLETED_TASK_TTL", DefaultGCCompletedTaskTTL)
	if err != nil {
		return Config{}, err
	}
	gcUnchangedCheckoutTTL, err := durationFromEnv("MULTICA_GC_UNCHANGED_CHECKOUT_TTL", DefaultGCUnchangedCheckoutTTL)
	if err != nil {
		return Config{}, err
	}
	gcIdleChatCheckoutTTL, err := durationFromEnv("MULTICA_GC_IDLE_CHAT_CHECKOUT_TTL", DefaultGCIdleChatCheckoutTTL)
	if err != nil {
		return Config{}, err
	}
	gcOrphanTTL, err := durationFromEnv("MULTICA_GC_ORPHAN_TTL", DefaultGCOrphanTTL)
	if err != nil {
		return Config{}, err
	}
	gcArtifactTTL, err := durationFromEnv("MULTICA_GC_ARTIFACT_TTL", DefaultGCArtifactTTL)
	if err != nil {
		return Config{}, err
	}
	gcMaxBytes, err := bytesFromEnv("MULTICA_GC_MAX_BYTES", DefaultGCMaxBytes)
	if err != nil {
		return Config{}, err
	}
	gcGoCacheMaxBytes, err := bytesFromEnv("MULTICA_GC_GO_CACHE_MAX_BYTES", DefaultGCGoCacheMaxBytes)
	if err != nil {
		return Config{}, err
	}
	gcDiskLowWatermark, err := bytesFromEnv("MULTICA_GC_DISK_LOW_WATERMARK", DefaultGCDiskLowWatermark)
	if err != nil {
		return Config{}, err
	}
	gcDiskCriticalWatermark, err := bytesFromEnv("MULTICA_GC_DISK_CRITICAL_WATERMARK", DefaultGCDiskCriticalWatermark)
	if err != nil {
		return Config{}, err
	}
	gcCodexSessionTTL, err := durationFromEnv("MULTICA_GC_CODEX_SESSION_TTL", DefaultGCCodexSessionTTL)
	if err != nil {
		return Config{}, err
	}
	gcClaudeSessionTTL, err := durationFromEnv("MULTICA_GC_CLAUDE_SESSION_TTL", DefaultGCClaudeSessionTTL)
	if err != nil {
		return Config{}, err
	}
	gcTaskTempLegacyTTL, err := durationFromEnv("MULTICA_GC_TASK_TEMP_LEGACY_TTL", DefaultGCTaskTempLegacyTTL)
	if err != nil {
		return Config{}, err
	}
	gcHermesMemoryTTL, err := durationFromEnv("MULTICA_GC_HERMES_MEMORY_TTL", DefaultGCHermesMemoryTTL)
	if err != nil {
		return Config{}, err
	}
	gcHermesSessionTTL, err := durationFromEnv("MULTICA_GC_HERMES_SESSION_TTL", DefaultGCHermesSessionTTL)
	if err != nil {
		return Config{}, err
	}
	gcRepoTTL, err := durationFromEnv("MULTICA_GC_REPO_TTL", DefaultGCRepoTTL)
	if err != nil {
		return Config{}, err
	}
	gcRepoMaintenanceEnabled := boolFromEnv("MULTICA_GC_REPO_MAINTENANCE_ENABLED", true)
	gcRepoMaintenancePruneAge, err := durationFromEnv("MULTICA_GC_REPO_PRUNE_AGE", DefaultGCRepoMaintenancePruneAge)
	if err != nil {
		return Config{}, err
	}
	if gcRepoMaintenancePruneAge <= 0 {
		gcRepoMaintenancePruneAge = DefaultGCRepoMaintenancePruneAge
	}
	repoCachePartialClone := boolFromEnv("MULTICA_REPO_PARTIAL_CLONE", DefaultRepoCachePartialClone)
	gcArtifactPatterns := patternsFromEnv("MULTICA_GC_ARTIFACT_PATTERNS", DefaultGCArtifactPatterns)

	// Auto-update config: default -> env override -> CLI override.
	//
	// Default is opt-in on Multica Cloud (api.multica.ai) and opt-out for
	// self-hosted instances. Self-host operators frequently run a fork with
	// their own patches, and silently upgrading their daemon to an upstream
	// GitHub release would clobber that work; they also commonly stay on an
	// older server build, which a fresh CLI may no longer talk to. Keeping
	// auto-update off by default for self-host avoids both footguns (MUL-2381).
	// Operators on either side can flip the default with MULTICA_DAEMON_AUTO_UPDATE.
	autoUpdateEnabled := boolFromEnv("MULTICA_DAEMON_AUTO_UPDATE", isOfficialCloudServer(serverBaseURL))
	if overrides.DisableAutoUpdate {
		autoUpdateEnabled = false
	}
	autoUpdateInterval, err := durationFromEnv("MULTICA_DAEMON_AUTO_UPDATE_INTERVAL", DefaultAutoUpdateCheckInterval)
	if err != nil {
		return Config{}, err
	}
	if overrides.AutoUpdateCheckInterval > 0 {
		autoUpdateInterval = overrides.AutoUpdateCheckInterval
	}

	// Auto-reload is deliberately NOT gated on autoUpdateEnabled. "Don't pull
	// new versions from GitHub" and "follow the binary I replaced myself" are
	// different concerns, and the self-host rationale for defaulting the former
	// off (don't clobber my fork) argues the opposite way for the latter: an
	// operator who installed a build by hand wants the daemon to run it.
	// Default on for every CLI-launched daemon; Desktop opts out at the loop.
	autoReloadEnabled := boolFromEnv("MULTICA_DAEMON_AUTO_RELOAD", true)
	if overrides.DisableAutoReload {
		autoReloadEnabled = false
	}

	envPublicHost, err := localenv.ParsePublicHost(os.Getenv("MULTICA_ENV_PUBLIC_HOST"))
	if err != nil {
		return Config{}, fmt.Errorf("MULTICA_ENV_PUBLIC_HOST: %w", err)
	}

	inheritHooks, hooksOverride := lookupBoolEnv("MULTICA_CODEX_INHERIT_USER_HOOKS")
	if !hooksOverride {
		inheritHooks = overrides.CodexInheritUserHooks
	}
	return Config{
		ServerBaseURL:                   serverBaseURL,
		DaemonID:                        daemonID,
		LegacyDaemonIDs:                 legacyDaemonIDs,
		DeviceName:                      deviceName,
		RuntimeName:                     runtimeName,
		Profile:                         profile,
		Agents:                          agents,
		WorkspacesRoot:                  workspacesRoot,
		GCEnabled:                       gcEnabled,
		GCInterval:                      gcInterval,
		GCTTL:                           gcTTL,
		GCCompletedTaskTTL:              gcCompletedTaskTTL,
		GCUnchangedCheckoutTTL:          gcUnchangedCheckoutTTL,
		GCIdleChatCheckoutTTL:           gcIdleChatCheckoutTTL,
		GCOrphanTTL:                     gcOrphanTTL,
		GCArtifactTTL:                   gcArtifactTTL,
		GCArtifactPatterns:              gcArtifactPatterns,
		GCMaxBytes:                      gcMaxBytes,
		GCGoCacheMaxBytes:               gcGoCacheMaxBytes,
		GCDiskLowWatermark:              gcDiskLowWatermark,
		GCDiskCriticalWatermark:         gcDiskCriticalWatermark,
		GCDiskCriticalWatermarkSet:      strings.TrimSpace(os.Getenv("MULTICA_GC_DISK_CRITICAL_WATERMARK")) != "",
		GCRepoTTL:                       gcRepoTTL,
		GCRepoMaintenanceEnabled:        gcRepoMaintenanceEnabled,
		GCRepoMaintenancePruneAge:       gcRepoMaintenancePruneAge,
		RepoCachePartialClone:           repoCachePartialClone,
		GCCodexSessionTTL:               gcCodexSessionTTL,
		GCClaudeSessionTTL:              gcClaudeSessionTTL,
		GCHermesMemoryTTL:               gcHermesMemoryTTL,
		GCHermesSessionTTL:              gcHermesSessionTTL,
		GCTaskTempLegacyTTL:             gcTaskTempLegacyTTL,
		AutoUpdateEnabled:               autoUpdateEnabled,
		AutoUpdateCheckInterval:         autoUpdateInterval,
		AutoReloadEnabled:               autoReloadEnabled,
		EnvPublicHost:                   envPublicHost,
		HealthPort:                      healthPort,
		MaxConcurrentTasks:              maxConcurrentTasks,
		CodexInheritUserHooks:           inheritHooks,
		CodexHooksEnvOverride:           hooksOverride,
		PollInterval:                    pollInterval,
		WSClaimPollInterval:             wsClaimPollInterval,
		HeartbeatInterval:               heartbeatInterval,
		AgentTimeout:                    agentTimeout,
		CodexSemanticInactivityTimeout:  codexSemanticInactivityTimeout,
		CodexFirstTurnNoProgressTimeout: codexFirstTurnNoProgressTimeout,
		CodexHandshakeTimeout:           codexHandshakeTimeout,
		CodexTurnInterruptTimeout:       codexTurnInterruptTimeout,
		CodexResumeContextPercent:       codexResumeContextPercent,
		CodexThreadHandshakeTimeout:     codexThreadHandshakeTimeout,
		OpenCodeIdleWatchdog:            openCodeIdleWatchdog,
		AgentIdleWatchdog:               agentIdleWatchdog,
		AgentToolWatchdog:               agentToolWatchdog,
		ClaudeArgs:                      claudeArgs,
		CodexArgs:                       codexArgs,
		CodebuddyArgs:                   codebuddyArgs,
		QwenArgs:                        qwenArgs,
		DroidArgs:                       droidArgs,
		AmpArgs:                         ampArgs,
		QwenpawArgs:                     qwenpawArgs,
		ProfileCommandOverrides:         profileCommandOverrides,
	}, nil
}

// officialCloudHost is the hostname of Multica's hosted cloud. It's the only
// origin we treat as "official" for the auto-update default — staging,
// preview, and any future *.multica.ai subdomains are deliberately excluded
// so they inherit the safer self-host default until explicitly opted in.
const officialCloudHost = "api.multica.ai"

// officialCloudWebURL is the hosted cloud's website. It is not an API origin:
// it forwards API requests, but not WebSocket upgrades, so a daemon pointed at
// it stays on HTTP polling. Some machines were set up with it as their server
// URL; NormalizeServerBaseURL sends them to officialCloudHost instead.
const officialCloudWebURL = "https://multica.ai"

// isOfficialCloudWebHost reports whether host serves the hosted cloud's
// website. The match is exact: staging, preview and self-hosted deployments
// have their own API origins and must keep the URL they were given.
func isOfficialCloudWebHost(host string) bool {
	switch strings.ToLower(host) {
	case "multica.ai", "www.multica.ai", "app.multica.ai":
		return true
	}
	return false
}

// isOfficialCloudServer reports whether the resolved server base URL points
// at Multica's hosted cloud. Used to pick defaults that are safe on
// infrastructure we operate but not on someone else's: auto-update (cloud
// users run a server that publishes the matching CLI release, so opt-in
// self-update is safe, while self-host users may run a fork or pin to an
// older server). Matching is host-only and case-insensitive — port and path
// are ignored.
func isOfficialCloudServer(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	return strings.EqualFold(u.Hostname(), officialCloudHost)
}

// NormalizeServerBaseURL converts a WebSocket or HTTP URL to a base HTTP URL.
// The hosted cloud's website address becomes its API address.
func NormalizeServerBaseURL(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return "", fmt.Errorf("invalid MULTICA_SERVER_URL: %w", err)
	}
	switch u.Scheme {
	case "ws":
		u.Scheme = "http"
	case "wss":
		u.Scheme = "https"
	case "http", "https":
	default:
		return "", fmt.Errorf("MULTICA_SERVER_URL must use ws, wss, http, or https")
	}
	if u.Path == "/ws" {
		u.Path = ""
	}
	if isOfficialCloudWebHost(u.Hostname()) {
		u.Scheme, u.Host, u.Path = "https", officialCloudHost, ""
	}
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	return strings.TrimRight(u.String(), "/"), nil
}

// TaskWorkspacesRootEnv carries the workspaces root of the daemon that owns a
// managed task into that task's environment. Task-mode `daemon disk-usage`
// reads this and nothing else: ResolveWorkspacesRoot derives its default from
// $HOME and the --profile name, so a task hosted by a named-profile daemon
// would otherwise scan the default root and silently report the wrong tree.
const TaskWorkspacesRootEnv = "MULTICA_TASK_WORKSPACES_ROOT"

// ResolveWorkspacesRoot returns the absolute path that the daemon and CLI
// should treat as the workspaces root. Resolution order: explicit override >
// MULTICA_WORKSPACES_ROOT env > default ($HOME/multica_workspaces, or
// $HOME/multica_workspaces_<profile> for a named profile). Read-only callers
// (e.g. `multica daemon disk-usage`) use this directly so they pick the same
// directory the running daemon would have picked. Inside a managed task use
// TaskWorkspacesRootEnv instead — see resolveDiskUsageRoot.
func ResolveWorkspacesRoot(profile, override string) (string, error) {
	root := strings.TrimSpace(os.Getenv("MULTICA_WORKSPACES_ROOT"))
	if override != "" {
		root = override
	}
	if root == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("resolve home directory: %w (set MULTICA_WORKSPACES_ROOT to override)", err)
		}
		if profile != "" {
			root = filepath.Join(home, "multica_workspaces_"+profile)
		} else {
			root = filepath.Join(home, "multica_workspaces")
		}
	}
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", fmt.Errorf("resolve absolute workspaces root: %w", err)
	}
	return abs, nil
}

// ArtifactPatternsFromEnv returns the configured artifact patternSet — the
// same list the GC loop consults when it runs the artifact-only cleanup. The
// disk-usage CLI uses this to make sure the "artifact size" it reports
// matches what the GC would actually reclaim.
func ArtifactPatternsFromEnv() []string {
	return patternsFromEnv("MULTICA_GC_ARTIFACT_PATTERNS", DefaultGCArtifactPatterns)
}

// patternsFromEnv reads a comma-separated list from env. Patterns containing
// path separators are silently dropped — the GC artifact cleanup only matches
// directory basenames, never paths, so a pattern like "foo/bar" is meaningless
// and accepting it would just be a footgun.
func patternsFromEnv(name string, defaults []string) []string {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		out := make([]string, len(defaults))
		copy(out, defaults)
		return out
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || strings.ContainsAny(p, "/\\") {
			continue
		}
		out = append(out, p)
	}
	return out
}

func shellArgsFromEnv(name string) ([]string, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return nil, nil
	}
	args, err := shellwords.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid %s: %w", name, err)
	}
	return args, nil
}

// resolveAgentExecutablePath returns the executable entry point the daemon
// should keep for an agent command. Bare command names are pinned to the path
// resolved during startup so later PATH changes cannot redirect task launches.
// Ordinary executables are pinned to their concrete target; entrypoints owned
// by a name-dispatching shim keep the command name the manager needs to select
// the right package (see discoveredExecutablePath).
// On Windows this deliberately keeps the stable discovered junction path;
// resolveAgentEntryWithHeal follows it for each launch so installer upgrades
// that retarget a still-live junction take effect without a daemon restart.
// When ~/.multica/hooks shadows a real agent binary, skip that hooks directory:
// previously generated hook wrappers can execute the same command name and
// recurse forever if the daemon records or launches the wrapper.
func resolveAgentExecutablePath(cmd string) (string, error) {
	resolved, err := exec.LookPath(cmd)
	if err != nil {
		return "", err
	}
	if strings.ContainsAny(cmd, "/\\") {
		return canonicalConfiguredExecutablePath(resolved), nil
	}
	if isInMulticaHooksDir(resolved) {
		if unshadowed, err := lookPathExcludingMulticaHooks(cmd); err == nil {
			return unshadowed, nil
		}
	}
	return discoveredExecutablePath(resolved), nil
}

// agentExecutablePresent reports whether path currently resolves to a runnable
// executable, using the exact check the agent backends apply at launch
// (exec.LookPath). A pinned AgentEntry.Path that fails this has vanished from
// disk — typically because a version manager did an in-place upgrade and
// deleted the old versioned directory the path pointed into (MUL-4486).
func agentExecutablePresent(path string) bool {
	if path == "" {
		return false
	}
	_, err := exec.LookPath(path)
	return err == nil
}

// reresolveAgentCommand re-runs the startup resolution for a single agent
// command name, returning the freshly resolved absolute path. It mirrors the
// probe() order in LoadConfig: directories newly added to the Windows PATH are
// adopted, then exec.LookPath runs (with the ~/.multica/hooks
// exclusion preserved via resolveAgentExecutablePath), then the login
// shell fallback for a bare command name a GUI-launched daemon can't see on
// its own PATH. It is only called on the miss path — when a previously pinned
// path has disappeared — so the login-shell cost is paid rarely, never on a
// normal launch.
func reresolveAgentCommand(cmd string) (string, bool) {
	if cmd == "" {
		return "", false
	}
	adoptPersistedPath()
	if path, err := resolveAgentExecutablePath(cmd); err == nil {
		return path, true
	}
	// A bare command name the daemon's own PATH can't see: retry via the
	// user's login shell, exactly as the startup probe does for
	// fnm/nvm/native-installer prefixes. Absolute/relative overrides skip
	// this — an operator-pinned MULTICA_*_PATH that no longer exists should
	// stay a hard miss rather than silently resolve a different binary.
	if !strings.ContainsAny(cmd, "/\\") {
		if path, ok := resolveAgentsViaLoginShell([]string{cmd})[cmd]; ok {
			return path, true
		}
	}
	return "", false
}

func lookPathExcludingMulticaHooks(cmd string) (string, error) {
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" {
			dir = "."
		}
		if isMulticaHooksDir(dir) {
			continue
		}
		candidate := filepath.Join(dir, cmd)
		if isExecutableFile(candidate) {
			return discoveredExecutablePath(candidate), nil
		}
	}
	return "", exec.ErrNotFound
}

func isInMulticaHooksDir(path string) bool {
	if path == "" {
		return false
	}
	return isMulticaHooksDir(filepath.Dir(path))
}

func isMulticaHooksDir(dir string) bool {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return false
	}
	return samePathDir(dir, filepath.Join(home, ".multica", "hooks"))
}

func samePathDir(a, b string) bool {
	absA, err := filepath.Abs(a)
	if err != nil {
		return false
	}
	absB, err := filepath.Abs(b)
	if err != nil {
		return false
	}
	absA = filepath.Clean(absA)
	absB = filepath.Clean(absB)
	if realA, err := filepath.EvalSymlinks(absA); err == nil {
		absA = realA
	}
	if realB, err := filepath.EvalSymlinks(absB); err == nil {
		absB = realB
	}
	return absA == absB
}

func canonicalExecutablePath(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		slog.Debug("make agent executable path absolute failed; keeping configured path", "path", path, "error", err)
		return path
	}
	if real, err := canonicalPath(abs); err == nil {
		return real
	} else {
		slog.Debug("canonicalize agent executable path failed; keeping absolute path", "path", abs, "error", err)
	}
	return abs
}

func isNameDispatchingAgentShim(path string) bool {
	if runtime.GOOS == "windows" {
		// These managers use wrappers or trampolines on Windows.
		return false
	}
	base := strings.ToLower(filepath.Base(path))
	// Vite Plus's shared "vp" dispatcher also selects the package from argv[0].
	// Keep these exact matches limited to confirmed name-dispatching symlinks.
	return base == "volta-shim" || base == "vp" || base == "mise"
}

func isExecutableFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil || info.IsDir() {
		return false
	}
	return info.Mode()&0o111 != 0
}

// defaultAgentCommandNames lists the command names the agent probe loop tries
// before any MULTICA_*_PATH override is applied. Kept in sync with the
// `probe(...)` calls in LoadConfig — the shell-fallback resolver uses this
// list to pre-fetch canonical paths for every known agent in a single shell
// invocation, instead of paying the cost-per-miss.
//
// Built-in runtime identity commands (e.g. "omp") are appended from the
// descriptor registry (agent.BuiltinRuntimeCommands) so adding a new fork
// doesn't require editing this list by hand.
var defaultAgentCommandNames = append([]string{
	"claude", "codex", "opencode", "codearts", "deveco", "openclaw", "hermes",
	"pi", "cursor-agent", "copilot", "kimi", "reasonix", "dsh", "kiro-cli", "codebuddy", "agy", "qodercli", "qoderclicn", "traecli", "grok", "qwen", "qwenpaw", "droid", "amp", "mcode", "muse", "devin", "dim", "zeroclaw", "zcode",
}, agent.BuiltinRuntimeCommands()...)

// zcodeDesktopAppBundlePaths discovers the CLI in default Desktop installs.
var zcodeDesktopAppBundlePaths = func() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	return zcodeDesktopBundlePathsFor(runtime.GOOS, os.Getenv, home)
}

// zcodeDesktopBundlePathsFor builds the candidate list for one platform. Like
// codexDesktopBundlePathsFor, it takes goos/env/home so every layout is testable
// from any host. On Windows the candidate is the Electron executable, which the
// agent package runs headlessly against its bundled CLI: the per-user install
// first, then the all-users one.
func zcodeDesktopBundlePathsFor(goos string, env func(string) string, home string) []string {
	switch goos {
	case "linux":
		return []string{"/opt/ZCode/zcode"}
	case "darwin":
		const bundle = "ZCode.app/Contents/Resources/glm/zcode.cjs"
		paths := []string{filepath.Join("/Applications", bundle)}
		if home != "" {
			paths = append(paths, filepath.Join(home, "Applications", bundle))
		}
		return paths
	case "windows":
		var paths []string
		localAppData := env("LOCALAPPDATA")
		if localAppData == "" && home != "" {
			localAppData = filepath.Join(home, "AppData", "Local")
		}
		if localAppData != "" {
			paths = append(paths, filepath.Join(localAppData, "Programs", "ZCode", "ZCode.exe"))
		}
		for _, programFiles := range windowsProgramFilesDirs(env) {
			paths = append(paths, filepath.Join(programFiles, "ZCode", "ZCode.exe"))
		}
		return paths
	default:
		return nil
	}
}

// codexDesktopAppBundlePaths returns candidate locations for the Codex CLI
// that Codex Desktop (and, on macOS, ChatGPT Desktop) bundle instead of
// installing `codex` onto PATH.
//
// macOS candidates are the historical app-bundle paths: OpenAI relocated the
// Desktop app from Codex.app to ChatGPT.app (#5205), then nested the CLI under
// Resources/codex-cli/bin (#8941). Candidates are ordered by install location
// first (system /Applications before user ~/Applications). Within each
// location the current ChatGPT.app nested path is tried before the flat
// Resources/codex path, which is tried before the legacy Codex.app path, so
// the newest install wins while older installs still resolve.
//
// Windows candidates come from the Codex Desktop MSIX layout (#11467): a
// per-user copy under %LOCALAPPDATA%\OpenAI\Codex\bin\<id>\codex.exe, and
// the packaged executable under %ProgramFiles%\WindowsApps\OpenAI.Codex_*\app\resources\codex.exe.
// Upgrades can leave previous hash and package directories behind, so each
// source is ordered — newest directory mtime for the per-user copy, highest
// package version for the MSIX — rather than in whatever order the listing
// returned. PATH and an explicit MULTICA_CODEX_PATH still win: this list is
// only consulted for the default `codex` command after those miss.
var codexDesktopAppBundlePaths = func() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	return codexDesktopBundlePathsFor(runtime.GOOS, os.Getenv, home)
}

// codexDesktopBundlePathsFor builds the candidate list for one platform.
//
// Taking goos/env/home as arguments, rather than reading runtime.GOOS and
// os.Getenv inline, is what makes the Windows layout assertable from any host.
// The alternative leaves the Windows branch testable only on Windows, which in
// this package has meant untested.
func codexDesktopBundlePathsFor(goos string, env func(string) string, home string) []string {
	switch goos {
	case "darwin":
		return macosCodexDesktopBundlePaths(home)
	case "windows":
		return windowsCodexDesktopBundlePaths(env, home)
	default:
		return nil
	}
}

func macosCodexDesktopBundlePaths(home string) []string {
	paths := []string{
		"/Applications/ChatGPT.app/Contents/Resources/codex-cli/bin/codex",
		"/Applications/ChatGPT.app/Contents/Resources/codex",
		"/Applications/Codex.app/Contents/Resources/codex",
	}
	if home != "" {
		paths = append(paths,
			filepath.Join(home, "Applications", "ChatGPT.app", "Contents", "Resources", "codex-cli", "bin", "codex"),
			filepath.Join(home, "Applications", "ChatGPT.app", "Contents", "Resources", "codex"),
			filepath.Join(home, "Applications", "Codex.app", "Contents", "Resources", "codex"),
		)
	}
	return paths
}

func windowsCodexDesktopBundlePaths(env func(string) string, home string) []string {
	localAppData := ""
	if env != nil {
		localAppData = env("LOCALAPPDATA")
	}
	if localAppData == "" && home != "" {
		localAppData = filepath.Join(home, "AppData", "Local")
	}

	var paths []string
	if localAppData != "" {
		paths = append(paths, windowsCodexUserRuntimeExes(filepath.Join(localAppData, "OpenAI", "Codex", "bin"))...)
	}
	for _, programFiles := range windowsProgramFilesDirs(env) {
		paths = append(paths, windowsCodexMsixExes(filepath.Join(programFiles, "WindowsApps"))...)
	}
	return paths
}

func windowsProgramFilesDirs(env func(string) string) []string {
	if env == nil {
		return nil
	}
	var dirs []string
	seen := map[string]bool{}
	for _, key := range []string{"ProgramFiles", "PROGRAMFILES", "ProgramW6432"} {
		dir := env(key)
		if dir == "" || seen[dir] {
			continue
		}
		seen[dir] = true
		dirs = append(dirs, dir)
	}
	return dirs
}

type codexExeCandidate struct {
	path    string
	modTime time.Time
	version [4]int
	name    string
}

// windowsCodexUserRuntimeExes lists %LOCALAPPDATA%\OpenAI\Codex\bin\<id>\codex.exe
// newest first. The directory mtime is what we sort on: Desktop writes a new
// payload directory on upgrade and may copy the executable with a preserved
// timestamp, so sorting the file itself would keep an abandoned hash first.
func windowsCodexUserRuntimeExes(binRoot string) []string {
	entries, err := os.ReadDir(binRoot)
	if err != nil {
		return nil
	}
	var found []codexExeCandidate
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		exe := filepath.Join(binRoot, entry.Name(), "codex.exe")
		info, err := os.Stat(exe)
		if err != nil || info.IsDir() {
			continue
		}
		modTime := info.ModTime()
		if dirInfo, err := entry.Info(); err == nil {
			modTime = dirInfo.ModTime()
		}
		found = append(found, codexExeCandidate{path: exe, modTime: modTime, name: entry.Name()})
	}
	sort.SliceStable(found, func(i, j int) bool {
		if !found[i].modTime.Equal(found[j].modTime) {
			return found[i].modTime.After(found[j].modTime)
		}
		return found[i].name > found[j].name
	})
	paths := make([]string, len(found))
	for i, c := range found {
		paths[i] = c.path
	}
	return paths
}

// windowsCodexMsixExes lists packaged Codex Desktop executables under
// WindowsApps, highest package version first. Listing that directory often
// fails for a non-admin user; a permission error is a miss, not a crash,
// because the per-user copy above is the path that actually works in the
// reported install. Other publishers' packages are ignored.
func windowsCodexMsixExes(windowsApps string) []string {
	entries, err := os.ReadDir(windowsApps)
	if err != nil {
		return nil
	}
	var found []codexExeCandidate
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		version, ok := msixCodexPackageVersion(entry.Name())
		if !ok {
			continue
		}
		exe := filepath.Join(windowsApps, entry.Name(), "app", "resources", "codex.exe")
		info, err := os.Stat(exe)
		if err != nil || info.IsDir() {
			continue
		}
		found = append(found, codexExeCandidate{path: exe, version: version, name: entry.Name()})
	}
	sort.SliceStable(found, func(i, j int) bool {
		if c := compareVersion4(found[i].version, found[j].version); c != 0 {
			return c > 0
		}
		return found[i].name > found[j].name
	})
	paths := make([]string, len(found))
	for i, c := range found {
		paths[i] = c.path
	}
	return paths
}

// msixCodexPackageVersion parses the version from an MSIX folder name such as
// OpenAI.Codex_26.1120.5083.0_x64__2p2nqsd0c76g0. The resource id may be
// empty, which shows up as a double underscore; only the version field is
// used for ordering.
func msixCodexPackageVersion(dirName string) ([4]int, bool) {
	const prefix = "OpenAI.Codex_"
	if !strings.HasPrefix(dirName, prefix) {
		return [4]int{}, false
	}
	rest := dirName[len(prefix):]
	version := rest
	if i := strings.Index(rest, "_"); i >= 0 {
		version = rest[:i]
	}
	return parseDottedVersion4(version)
}

func parseDottedVersion4(s string) ([4]int, bool) {
	parts := strings.Split(s, ".")
	if len(parts) == 0 || len(parts) > 4 {
		return [4]int{}, false
	}
	var out [4]int
	for i, p := range parts {
		if p == "" {
			return [4]int{}, false
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 {
			return [4]int{}, false
		}
		out[i] = n
	}
	return out, true
}

func compareVersion4(a, b [4]int) int {
	for i := 0; i < 4; i++ {
		if a[i] != b[i] {
			if a[i] > b[i] {
				return 1
			}
			return -1
		}
	}
	return 0
}

// dshDesktopAppBundlePaths returns candidate locations for the DSH CLI that a
// desktop app manages: the community DSH Desktop, or the official DeepSeek
// Harness. The community app never installs `dsh` onto PATH and the official one
// only does when the user opts in, so a GUI-launched daemon misses it on
// exec.LookPath and the login-shell fallback cannot rescue it either — a user's
// rc files have no reason to know that path.
//
// Only DEFAULT locations are covered, and nothing here reads an install receipt
// or the registry, so an install put somewhere else still needs
// MULTICA_DSH_PATH. This is a convenience for the common case, never a contract
// — which is why a miss falls through to "dsh not found" rather than to a guess.
var dshDesktopAppBundlePaths = func() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		home = ""
	}
	return dshDesktopBundlePathsFor(runtime.GOOS, os.Getenv, home)
}

// dshDesktopBundlePathsFor builds the candidate list for one platform.
//
// Taking goos/env/home as arguments, rather than reading runtime.GOOS and
// os.Getenv inline, is what makes the Windows layout assertable from any host.
// The alternative leaves the Windows branch testable only on Windows, which in
// this package has meant untested.
//
// Generated shims come first on BOTH platforms, and that order is the point: a
// shim runs the Desktop app's own Electron binary as node, by absolute path, so
// it needs nothing on PATH. The macOS app-bundle script below is the same CLI
// entered through `#!/usr/bin/env node`, so it only works on a machine that
// happens to have node installed.
//
// The official app's launcher comes after every community candidate, so
// installing it next to a working community app does not switch the CLI under an
// existing `multica` profile whose bridge may not support the other DSH version.
// MULTICA_DSH_PATH selects the official launcher explicitly.
func dshDesktopBundlePathsFor(goos string, env func(string) string, home string) []string {
	paths := dshDesktopShimCandidates(dshDesktopAppDataDir(goos, env, home), dshDesktopShimNames(goos))
	if goos == "darwin" {
		// The CLI entry points inside the app bundles. System-wide
		// /Applications before the per-user ~/Applications, matching
		// codexDesktopAppBundlePaths.
		for _, bundle := range []string{
			"DSH Desktop.app/Contents/Resources/app.asar.unpacked/node_modules/@deepseek-ai/dsh/lib/bin.js",
			"DeepSeek Harness.app/Contents/Resources/runtime/cli/bin/dsh",
		} {
			paths = append(paths, filepath.Join("/Applications", bundle))
			if home != "" {
				paths = append(paths, filepath.Join(home, "Applications", bundle))
			}
		}
	}
	return paths
}

// dshDesktopAppDataDir returns the per-user directory DSH Desktop keeps its
// state in, which is also where it generates the CLI shims.
//
// Roaming application data on Windows, NOT the install directory: the app
// installs to Program Files or %LOCALAPPDATA%\Programs, but the CLI it drives
// lives beside its other per-user state. That also makes one lookup cover both
// install modes, since a per-machine install still generates these shims into
// each user's own roaming directory.
//
// %APPDATA% is preferred over composing from home because it is redirected on
// managed and roaming-profile machines; the home-relative form is the last
// resort for a daemon started with a stripped environment.
func dshDesktopAppDataDir(goos string, env func(string) string, home string) string {
	const app = "DSH Desktop"
	switch goos {
	case "darwin":
		if home == "" {
			return ""
		}
		return filepath.Join(home, "Library", "Application Support", app)
	case "windows":
		if appData := strings.TrimSpace(env("APPDATA")); appData != "" {
			return filepath.Join(appData, app)
		}
		if home != "" {
			return filepath.Join(home, "AppData", "Roaming", app)
		}
	}
	return ""
}

// dshDesktopShimNames are the launchable file names a generated shim directory
// can hold, most likely first.
//
// The macOS app-bundle entry point — lib/bin.js — deliberately has no Windows
// counterpart. It is a Node script macOS starts through its shebang; Windows
// has no shebang, exec.LookPath rejects a .js unless PATHEXT says otherwise,
// and CreateProcess cannot start one either. Listing it there would register a
// runtime that fails on every spawn, which is the failure executableCandidate
// exists to prevent.
func dshDesktopShimNames(goos string) []string {
	if goos == "windows" {
		return []string{"dsh.exe", "dsh.cmd", "dsh.bat"}
	}
	return []string{"dsh"}
}

// dshDesktopShimTiers are the directories under the app-data root whose
// subdirectories are generated CLI payloads, in preference order.
//
// host-commands wins because that is the layout whose shim was confirmed to
// run: it sets DSH_HOME and invokes the Desktop executable by absolute path.
// The cli payload is the other shape, kept as a fallback for a Desktop version
// that does not generate host-commands — on at least one Windows install its
// shim exits 9009 (cmd.exe's "command not found") because what it forwards to
// is not there. Ranking it second is what stops a broken-but-present shim being
// chosen over a working one; nothing here executes a candidate, so order is the
// only lever available.
//
// profiled marks the tier that keys its payloads by DSH profile
// (host-commands/<profile>/generations). The profile set is the user's, so that
// level is enumerated rather than assumed.
var dshDesktopShimTiers = []struct {
	dir      string
	profiled bool
}{
	{dir: "host-commands", profiled: true},
	{dir: "cli"},
}

// dshBinDir is one generated command directory plus the keys that order it.
type dshBinDir struct {
	path    string
	name    string
	modTime time.Time
}

// dshDesktopBinDirsIn collects the bin directories under root, unsorted.
//
// DSH Desktop lays its generated command directories out in two shapes, and a
// host can be on either depending on which version generated them:
//
//	<root>/bin            — flat
//	<root>/<id>/bin       — one payload directory per generation
//
// The payload id is a content hash, sometimes with a generation uuid appended,
// so it is enumerated rather than composed. Only directories holding a bin are
// accepted, so a stray file or a half-extracted download is skipped rather than
// turned into a candidate.
//
// The flat directory carries a zero timestamp, which sorts it last: a host that
// has both shapes is one where the generational layout is the newer of the two.
func dshDesktopBinDirsIn(root string) []dshBinDir {
	if root == "" {
		return nil
	}
	var dirs []dshBinDir
	if entries, err := os.ReadDir(root); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() || entry.Name() == "bin" {
				continue
			}
			binDir := filepath.Join(root, entry.Name(), "bin")
			if !isExistingDir(binDir) {
				continue
			}
			info, err := entry.Info()
			if err != nil {
				continue
			}
			dirs = append(dirs, dshBinDir{path: binDir, name: entry.Name(), modTime: info.ModTime()})
		}
	}
	if flat := filepath.Join(root, "bin"); isExistingDir(flat) {
		dirs = append(dirs, dshBinDir{path: flat, name: ""})
	}
	return dirs
}

// sortDshBinDirs orders generated directories newest first.
//
// This is what protects a host mid-upgrade: a new payload is written and the
// previous one can be left in place, and the newest is the one the app is
// actually driving. The name breaks ties, because two payloads written in the
// same filesystem timestamp tick must still produce one stable answer rather
// than whatever ReadDir returned — and because the answer feeds PATH and
// process launches, an order that changes between rounds is a daemon that picks
// a different CLI each time.
func sortDshBinDirs(dirs []dshBinDir) {
	sort.SliceStable(dirs, func(i, j int) bool {
		if !dirs[i].modTime.Equal(dirs[j].modTime) {
			return dirs[i].modTime.After(dirs[j].modTime)
		}
		return dirs[i].name > dirs[j].name
	})
}

// dshDesktopBinDirs returns the bin directories under root, newest first.
func dshDesktopBinDirs(root string) []string {
	dirs := dshDesktopBinDirsIn(root)
	sortDshBinDirs(dirs)
	paths := make([]string, 0, len(dirs))
	for _, dir := range dirs {
		paths = append(paths, dir.path)
	}
	return paths
}

// isExistingDir reports whether path is a directory that exists.
func isExistingDir(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// dshDesktopShimCandidates expands the generated CLI payloads under appData
// into launchable candidate paths.
//
// Tier order is applied first and payload age second, so a working shim in the
// preferred tier always outranks a newer one in the fallback tier. Within a
// tier every root is pooled before sorting, so the newest generation wins even
// when it belongs to a different DSH profile than the one ReadDir happened to
// return first.
func dshDesktopShimCandidates(appData string, names []string) []string {
	if appData == "" || len(names) == 0 {
		return nil
	}
	var paths []string
	for _, spec := range dshDesktopShimTiers {
		var tierDirs []dshBinDir
		for _, root := range dshDesktopPayloadRoots(filepath.Join(appData, spec.dir), spec.profiled) {
			tierDirs = append(tierDirs, dshDesktopBinDirsIn(root)...)
		}
		sortDshBinDirs(tierDirs)
		for _, dir := range tierDirs {
			for _, name := range names {
				paths = append(paths, filepath.Join(dir.path, name))
			}
		}
	}
	return paths
}

// dshDesktopPayloadRoots resolves one tier to the directories whose contents
// dshDesktopBinDirsIn enumerates.
//
// A profiled tier keys its payloads by DSH profile and puts them under a
// `generations` directory (host-commands/<profile>/generations). The profile
// names belong to the user, so that level is enumerated; an unprofiled tier
// holds its payloads directly.
func dshDesktopPayloadRoots(dir string, profiled bool) []string {
	if !profiled {
		return []string{dir}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var roots []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		generations := filepath.Join(dir, entry.Name(), "generations")
		if isExistingDir(generations) {
			roots = append(roots, generations)
		}
	}
	return roots
}

// loginShellResolveTimeout caps how long the daemon will wait for the user's
// login shell to print canonical agent paths. A broken rc file should not
// block startup — if the shell takes longer than this, we proceed without
// shell-resolved fallbacks and the daemon falls back to the same behaviour
// it had before this code was added.
const loginShellResolveTimeout = 3 * time.Second

// loginShellResolveWaitDelay is the hard cap that runs *after*
// loginShellResolveTimeout has elapsed and `CommandContext` has signalled the
// shell to exit. The context kills the shell process itself, but rc files in
// the wild routinely background things that inherit stdout (`nvm` shims,
// `direnv hook`, `eval $(starship init)`, plain `&`). Those survivors keep
// the stdout pipe open and `cmd.Output()` will block on EOF for as long as
// they live. Cmd.WaitDelay (Go 1.20+) forcibly closes the pipes and returns
// once this delay elapses, so the total daemon-startup penalty caused by a
// pathological rc file is bounded by `timeout + waitDelay`, not by however
// long the user's background processes happen to run.
//
// A var so tests can prove the ceiling holds without waiting it out.
var loginShellResolveWaitDelay = 2 * time.Second

// supportedLoginShells limits which interpreters we will invoke via
// `<shell> -ilc <script>`. Sticking to POSIX-compatible shells means the
// resolver script below works unchanged. Notably absent: fish (uses
// `command -s` and a different syntax for command substitution).
var supportedLoginShells = map[string]struct{}{
	"bash": {},
	"zsh":  {},
	"sh":   {},
	"dash": {},
	"ksh":  {},
}

// resolveAgentsViaLoginShell asks the user's login shell to print an absolute,
// invocation-safe path to each name in `names`. It returns a map
// of name → path for whatever the shell could find, and an empty map if the
// shell is unavailable / unsupported / times out / produces no usable output.
//
// Why we need this:
//
// Daemon-style processes on macOS/Linux do not inherit the user's interactive
// PATH. `claude --version` working in Terminal.app is no guarantee that
// exec.LookPath("claude") will work from a binary spawned by Launchpad, the
// Electron app, or `launchctl`. The most common offenders are fnm/nvm/volta
// "multishell" prefix dirs (per-shell, ephemeral) and the Anthropic native
// installer (`~/.claude/local/`) — both leave their binaries on a path that
// only `.zshrc` knows about.
//
// Implementation notes:
//
//   - We invoke `$SHELL -ilc <script>` with both -i (interactive) and -l
//     (login) so we pick up PATH set in either ~/.zshrc / ~/.bashrc OR
//     ~/.zprofile / ~/.bash_profile. Real users put it in both places.
//   - The script resolves symlinks via `cd "$dirname" && pwd -P` while the
//     spawned shell is still alive. fnm/nvm "multishell" directories vanish
//     on shell exit, so the canonical path must be captured before stdout is
//     returned to Go — by then the original path is already gone.
//   - We only trust outputs that look like an absolute path AND still pass a
//     fresh exec.LookPath check from the daemon's vantage point. That filters
//     out aliases (`command -v` prints the alias definition for those, not a
//     path) and per-shell paths the shell happened not to fully canonicalise.
//   - Agent names are restricted to the bare set in defaultAgentCommandNames
//     (`[A-Za-z0-9._-]` only); we inline them into the script unquoted to
//     keep the script readable. Custom MULTICA_*_PATH values never reach this
//     resolver — those go through exec.LookPath directly.
//
// A var so tests can stub the fork without a real login shell.
var resolveAgentsViaLoginShell = func(names []string) map[string]string {
	out := map[string]string{}
	if len(names) == 0 {
		return out
	}
	shell := strings.TrimSpace(os.Getenv("SHELL"))
	if shell == "" {
		return out
	}
	if _, ok := supportedLoginShells[filepath.Base(shell)]; !ok {
		return out
	}

	safe := make([]string, 0, len(names))
	for _, n := range names {
		if isSafeAgentName(n) {
			safe = append(safe, n)
		}
	}
	if len(safe) == 0 {
		return out
	}

	ctx, cancel := context.WithTimeout(context.Background(), loginShellResolveTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, shell, "-ilc", buildLoginShellResolveScript(safe))
	cmd.WaitDelay = loginShellResolveWaitDelay
	raw, err := cmd.Output()
	if err != nil {
		return out
	}

	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		parts := strings.SplitN(line, "\t", 2)
		if len(parts) != 2 {
			continue
		}
		name, path := parts[0], strings.TrimSpace(parts[1])
		if !filepath.IsAbs(path) {
			continue
		}
		// Final reality check: the path the shell gave us must still be
		// executable from the daemon's perspective right now. fnm
		// multishells are the motivating example — pwd -P inside the
		// helper shell can fail to break out of the per-session bin dir,
		// and we'd rather report "not found" than hand back a path that
		// vanishes between detection and execution.
		if _, err := exec.LookPath(path); err != nil {
			continue
		}
		out[name] = path
	}
	return out
}

// buildLoginShellResolveScript returns the shell script that resolveAgentsViaLoginShell
// runs inside `$SHELL -ilc`. The script:
//
//  1. iterates the provided command names,
//  2. strips any locally-defined alias and shell function with that name so
//     `command -v` reaches through to a real binary on PATH (see below),
//  3. uses POSIX `command -v` to find each one on the interactive PATH,
//  4. rejects results that are not absolute paths (defence in depth — if the
//     unalias/unset -f pair somehow didn't take effect, `command -v` would
//     still print the alias/function definition, and we'd rather drop it
//     than hand back garbage),
//  5. canonicalises the directory via `cd ... && pwd -P` so symlinked prefix
//     dirs (fnm/nvm/volta) collapse to stable paths while the invoked command
//     name is kept,
//  6. if the resolved path lives in ~/.multica/hooks, searches the same
//     shell-expanded PATH for the first executable outside that hooks dir,
//  7. prints `<name>\t<canonical_path>` one entry per line for the caller.
//
// Why steps 2 is important — and why this PR's first revision missed #2512:
// the motivating case has `alias claude=...` in ~/.zshrc *and* fnm's real
// claude binary further down on PATH. With `-i` set, the alias loads, and
// `command -v claude` returns `claude: aliased to ...` (zsh) or `alias
// claude='...'` (bash) — neither starts with `/`, so step 4 drops them, and
// the loop never looks at PATH again. Unaliasing inside the same shell makes
// `command -v` fall back to the PATH search the daemon actually wants.
// Shell functions exhibit the same shadowing in bash/zsh, hence `unset -f`.
// Both calls are wrapped in `2>/dev/null` so the harmless "no such alias"
// error never reaches stderr.
//
// All input names are vetted by isSafeAgentName before they reach this
// function, so inlining them unquoted into the for-loop word list is safe.
func buildLoginShellResolveScript(names []string) string {
	var b strings.Builder
	b.WriteString("for n in")
	for _, n := range names {
		b.WriteByte(' ')
		b.WriteString(n)
	}
	b.WriteString("; do\n")
	b.WriteString("  unalias \"$n\" 2>/dev/null\n")
	b.WriteString("  unset -f \"$n\" 2>/dev/null\n")
	b.WriteString("  p=$(command -v \"$n\" 2>/dev/null) || continue\n")
	b.WriteString("  [ -n \"$p\" ] || continue\n")
	b.WriteString("  case \"$p\" in /*) ;; *) continue ;; esac\n")
	b.WriteString("  d=$(dirname \"$p\") && f=$(basename \"$p\") && c=$(cd \"$d\" 2>/dev/null && pwd -P) || continue\n")
	b.WriteString("  hc=\"\"\n")
	b.WriteString("  if [ -n \"${HOME:-}\" ]; then hd=\"$HOME/.multica/hooks\"; hc=$(cd \"$hd\" 2>/dev/null && pwd -P) || hc=\"\"; fi\n")
	b.WriteString("  if [ -n \"$hc\" ] && [ \"$c\" = \"$hc\" ]; then\n")
	b.WriteString("    oldIFS=$IFS; IFS=:\n")
	b.WriteString("    for d2 in $PATH; do\n")
	b.WriteString("      [ -n \"$d2\" ] || d2=.\n")
	b.WriteString("      c2=$(cd \"$d2\" 2>/dev/null && pwd -P) || continue\n")
	b.WriteString("      [ \"$c2\" = \"$hc\" ] && continue\n")
	b.WriteString("      if [ -f \"$c2/$n\" ] && [ -x \"$c2/$n\" ]; then c=\"$c2\"; f=\"$n\"; break; fi\n")
	b.WriteString("    done\n")
	b.WriteString("    IFS=$oldIFS\n")
	b.WriteString("  fi\n")
	b.WriteString("  printf '%s\\t%s\\n' \"$n\" \"$c/$f\"\n")
	b.WriteString("done\n")
	return b.String()
}

// isSafeAgentName checks that `s` is a bare command name composed only of
// characters that are safe to inline into a shell script (ASCII letters,
// digits, dot, dash, underscore). The agent names this daemon ships with all
// satisfy the predicate; it exists to guard against future drift, not to
// constrain operator-supplied paths (those never reach the shell resolver).
func isSafeAgentName(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '-' || r == '_' || r == '.':
		default:
			return false
		}
	}
	return true
}

// openclawOverrideFrom returns the OpenClaw override block from a loaded
// CLIConfig, or nil when no override is configured. Centralized here so
// the LoadConfig path and tests share one navigation predicate over the
// nullable-pointer chain.
func openclawOverrideFrom(cfg cli.CLIConfig) *cli.OpenClawOverride {
	if cfg.Backends == nil {
		return nil
	}
	return cfg.Backends.OpenClaw
}

// applyOpenclawOverride translates the config-file overrides into process
// env vars, which the existing probe() / buildEnv code paths already honor.
// Env-set-by-user wins over config-set-by-file: we only Setenv when the var
// is not already present, preserving the back-compat contract documented
// on cli.OpenClawOverride.
//
// Side-effecting on os.Setenv is intentional and scoped:
//
//   - The three vars touched (MULTICA_OPENCLAW_PATH, OPENCLAW_STATE_DIR,
//     MULTICA_OPENCLAW_CLI_TIMEOUT) are
//     OpenClaw-specific. Other backends do not read them; setting them in the
//     daemon process has no observable effect on, e.g., Claude Code or Codex
//     spawn behavior.
//   - LoadConfig runs once during daemon startup, before any backend Execute.
//     Concurrent reads of os.Environ() in spawned children see a stable view.
//   - We deliberately do not unset on later reload: the daemon's lifecycle is
//     "exit and respawn" (cmd_daemon.go), not in-process reconfigure.
func applyOpenclawOverride(oc *cli.OpenClawOverride) {
	if oc == nil {
		return
	}
	if oc.BinaryPath != "" {
		if _, set := os.LookupEnv("MULTICA_OPENCLAW_PATH"); !set {
			_ = os.Setenv("MULTICA_OPENCLAW_PATH", oc.BinaryPath)
		}
	}
	if oc.StateDir != "" {
		if _, set := os.LookupEnv("OPENCLAW_STATE_DIR"); !set {
			_ = os.Setenv("OPENCLAW_STATE_DIR", oc.StateDir)
		}
	}
	if oc.CLITimeout != "" {
		if _, set := os.LookupEnv(execenv.OpenclawCLITimeoutEnv); !set {
			_ = os.Setenv(execenv.OpenclawCLITimeoutEnv, oc.CLITimeout)
		}
	}
}
