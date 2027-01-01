// Package agent provides a unified interface for executing prompts via
// coding agents (Claude Code, CodeBuddy, Codex, Copilot, OpenCode, DevEco Code,
// OpenClaw, Hermes, Pi, Oh-My-Pi, Cursor, Kimi, Reasonix, Kiro, Antigravity, Qoder,
// Trae, Grok, Qwen Code, QwenPaw, MiniMax Code, Meta Muse Code). It
// mirrors the happy-cli AgentBackend pattern, translated to idiomatic Go.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
)

// Backend is the unified interface for executing prompts via coding agents.
type Backend interface {
	// Execute runs a prompt and returns a Session for streaming results.
	// The caller should read from Session.Messages (optional) and wait on
	// Session.Result for the final outcome.
	Execute(ctx context.Context, prompt string, opts ExecOptions) (*Session, error)
}

// SessionMCPBinding holds the process-bound local MCP config and cleanup hooks
// returned by ExecOptions.PrepareSessionMCP for one provider process launch.
type SessionMCPBinding struct {
	McpConfig json.RawMessage
	Unbind    func()
	Finish    func(parked bool, sessionID string)
}

// ExecOptions configures a single execution.
type ExecOptions struct {
	// SkillInvocation is set only for validated member-authored skill selections.
	SkillInvocation *SkillInvocation
	// EnableTaskSupplement installs provider hooks only for runs whose daemon/server
	// capability handshake enabled additional messages.
	EnableTaskSupplement bool
	Cwd                  string
	Model                string
	// PiSkillPaths contains only the SKILL.md files written for this task by
	// the daemon. Pi loads them explicitly without trusting other project files.
	PiSkillPaths []string
	// SystemPrompt carries the Multica runtime brief for the few providers
	// that cannot pick it up from disk. The daemon leaves it empty for every
	// other provider (see daemon.providerNeedsInlineSystemPrompt), because the
	// brief is already delivered as a per-task context file in the workdir —
	// CLAUDE.md, AGENTS.md, CODEBUDDY.md or QWEN.md depending on the runtime.
	//
	// A backend must therefore NOT assume this is populated, and adding a new
	// backend that only reads SystemPrompt will silently receive nothing.
	SystemPrompt              string
	ThreadName                string
	MaxTurns                  int
	Timeout                   time.Duration
	SemanticInactivityTimeout time.Duration
	// FirstTurnNoProgressTimeout optionally overrides the Codex first-turn
	// no-progress ceiling — the window a turn may go without model progress
	// after the app-server accepts turn/start before the watchdog fails it. Zero
	// keeps the provider default, which gives a silent turn several windows and
	// which SemanticInactivityTimeout can only shrink; a positive value sets a
	// fixed ceiling, upward included. This answers a different question than
	// SemanticInactivityTimeout ("did the process ever start producing?" vs "has
	// a running turn gone quiet?"), so the two move independently. Currently
	// honoured by the codex backend (GH #3262).
	FirstTurnNoProgressTimeout time.Duration
	// IdleWatchdogTimeout optionally narrows the daemon's generic no-message
	// watchdog for this execution. Zero keeps the daemon-wide window, and a
	// value above that window cannot extend the global safety bound. The
	// daemon-wide zero still disables the watchdog entirely, and an in-flight
	// tool continues to use the separate tool watchdog budget.
	IdleWatchdogTimeout time.Duration
	// HandshakeTimeout bounds startup RPCs for providers with a long-lived
	// protocol transport, including Codex app-server and Claude SDK hooks;
	// zero uses the provider default rather than disabling the bound.
	HandshakeTimeout time.Duration
	// TurnInterruptTimeout bounds how long the Codex backend waits for the
	// app-server to acknowledge turn/interrupt and emit turn/completed after a
	// task is cancelled. Zero uses the provider default. A positive override is
	// useful on slower hosts without coupling cancellation cleanup to the much
	// longer execution or handshake budgets.
	TurnInterruptTimeout time.Duration
	// ThreadHandshakeTimeout optionally gives Codex's heavier thread/start and
	// thread/resume RPCs a wider budget than initialize and turn/start. Zero
	// preserves the legacy behavior for callers that explicitly set
	// HandshakeTimeout; when both are zero Codex uses separate built-in defaults.
	ThreadHandshakeTimeout time.Duration
	ResumeSessionID        string // if non-empty, resume a previous agent session
	// ConversationKey is the same for every run that may resume one
	// conversation, including its first, and different for any other
	// conversation, agent or daemon profile. Empty when nothing will resume the
	// run. Currently used by the antigravity backend.
	ConversationKey string
	// RelocatePiSessionCwd retargets a managed native Pi transcript to the
	// prepared local worktree before resuming. Other runtimes ignore it.
	RelocatePiSessionCwd bool
	// ResumeExpected records that this task intended to continue a prior
	// conversation, independent of ResumeSessionID (which a fallback retry may
	// clear). When it is true but the backend ends up on a fresh thread — the
	// live resume RPC was rejected, or a transport failure forced a fresh retry —
	// the backend surfaces a continuity notice instead of silently
	// restarting. Honoured by Codex and Hermes.
	ResumeExpected bool
	// ResumeContinuityNotice is the text to prepend to the first turn when
	// ResumeExpected holds but the backend lands on a fresh thread anyway. The
	// caller owns the wording because only it knows what the surface lost — an
	// issue's comments and a Slack channel's history survive and can be re-read,
	// a web chat's and a Feishu channel's cannot — and that difference decides
	// whether the agent should tell the user anything at all (MUL-5722).
	//
	// Empty means say nothing, and the caller MUST leave it empty when its own
	// prompt already carries the notice. That is what keeps a turn from paying
	// for the same paragraph twice: the daemon injects it whenever it already
	// knows the resume is gone, and the backend covers only the case the daemon
	// cannot see — a live resume RPC rejected mid-run.
	ResumeContinuityNotice string
	// FreshFallbackPrompt renders the complete first-turn input for a brand-new
	// session: the full user request, every per-turn context baseline, and the
	// skill selection that matches them. The primary prompt may omit whatever the
	// expected session already holds, so Codex and Hermes call this once their
	// handshake shows the resume did not land (MUL-11662, MUL-11498). It is lazy
	// so a successful resume never renders it. The backend still applies
	// ResumeContinuityNotice and native skills.
	FreshFallbackPrompt func() (string, *SkillInvocation)
	// SessionMCPBinding tracks one process launch's daemon session MCP proxy
	// binding. PrepareSessionMCP invokes it only once a backend has confirmed
	// whether it is reusing a checked-out parked warm process (warmHit=true) or
	// spawning a brand-new process (warmHit=false, including internal startup
	// retries such as Codex initialize/model-catalog retries).
	//
	// Lifecycle invariant:
	//   1. Unbind revokes active turn credentials (strictly BEFORE WarmPool.Park).
	//   2. Finish(true, sessionID) attaches the idle slot to the parked process
	//      (called right before WarmPool.Park); if Park returns false or the
	//      process closes without parking, Finish(false, "") destroys the slot.
	PrepareSessionMCP func(warmHit bool) (*SessionMCPBinding, error)
	// TaskToken is the task-scoped Multica API credential (mat_...) the server
	// mints at claim time. CLI backends receive it as MULTICA_TOKEN in the
	// subprocess environment. Backends that delegate remotely (museapp) forward
	// it in their wire request so the remote worker can call the Multica API
	// with the same scoped identity. Empty when the server did not provide one.
	TaskToken string
	// MulticaServerURL is the Multica API base URL (e.g.
	// https://multica.example.com). Remote backends forward it so the worker
	// knows where to call; CLI backends get it as MULTICA_SERVER_URL.
	MulticaServerURL string
	// MulticaWorkspaceID is the workspace UUID for this task. Remote backends
	// forward it so the worker can pass it as a query param; CLI backends get
	// it as MULTICA_WORKSPACE_ID.
	MulticaWorkspaceID string
	// ExtraArgs is honoured only by backends that opt in by reading it; the
	// rest ignore it. Deliberately not enumerated here — the previous list
	// went stale as backends were added, which is how MULTICA_QWENPAW_ARGS
	// shipped plumbed but dropped. Grep for ExtraArgs to see today's set.
	ExtraArgs        []string        // daemon-wide default CLI arguments appended before CustomArgs
	CustomArgs       []string        // per-agent CLI arguments appended after ExtraArgs
	QwenpawWorkspace string          // per-task QwenPaw workspace directory (passed as --workspace to qwenpaw acp); empty when not applicable
	McpConfig        json.RawMessage // if non-nil, MCP server config to pass via --mcp-config
	// InjectedMcpServers names the servers in McpConfig that Multica added to
	// the run itself (Connected Apps, plugins) rather than the user. They act
	// with the run's own account, so a backend whose CLI may start a same-name
	// entry of its own must refuse the run instead. Only antigravity needs it.
	InjectedMcpServers []string
	// ThinkingLevel is the runtime-native reasoning/effort value (e.g.
	// Claude's "low|medium|high|xhigh|max", Codex's "none|minimal|low|
	// medium|high|xhigh", OpenCode's model variant names). Empty means
	// "use the runtime/model default" —
	// every backend that consumes this skips its --effort / reasoning_effort
	// injection so the upstream CLI's own default applies. Currently honoured
	// by the claude, codex, opencode, codebuddy, dsh, and grok (ACP
	// `--effort` on `grok agent`) backends; other backends ignore
	// the field rather than fail (so MUL-2339 can grow runtime support
	// incrementally without breaking unrelated agents).
	ThinkingLevel string
	// ServiceTier is a runtime-native Codex execution tier (for example
	// "priority", displayed as Fast). "default" explicitly selects standard
	// routing; empty means inherit local Codex config.
	// Other providers ignore this field.
	ServiceTier string
	// OpenclawMode chooses between local (embedded) and gateway routing for
	// the openclaw backend. "" or "local" keeps the historical behaviour —
	// the daemon spawns `openclaw agent --local …` and the agent loop runs
	// in-process on the daemon host. "gateway" instructs the daemon to drop
	// the --local flag and let openclaw route the turn through a Gateway (the
	// user's globally-configured one, or an endpoint pinned in the per-task
	// config wrapper that the daemon writes from execenv.OpenclawGatewayPin —
	// see server/internal/daemon/execenv/openclaw_config.go). Other backends
	// ignore this field, mirroring ThinkingLevel's renderer-side fall-through
	// pattern. See issue #3260.
	OpenclawMode string
	// OpenclawModelOverride is the claim-time snapshot of the agent's persistent
	// underlying-model override. The setting applies to all newly claimed runs
	// until changed or cleared. OpenClaw receives it as `--model <id>` alongside
	// `--agent <id>`, preserving the identity, workspace, sessions, and memory
	// selected by Model. Other backends ignore this field.
	OpenclawModelOverride string
	// ClaudeSettingsPath is a daemon-owned, task-local settings file passed
	// through Claude Code's --settings flag. It currently carries restrictive
	// runtime-skill overrides only; other providers ignore it.
	ClaudeSettingsPath string
	// ClaudeMcpOverlayOnly means McpConfig adds Connected Apps to an
	// otherwise unmanaged run. Claude should still load its native sources.
	ClaudeMcpOverlayOnly bool
	// SupplementHookCommand is the argv of the provider's multica hook relay
	// (the daemon's own binary followed by CursorHookHelperArg or
	// AntigravityHookHelperArg). The cursor and antigravity backends need it,
	// with EnableTaskSupplement, to accept additional messages; other
	// providers ignore it.
	SupplementHookCommand []string
	// ExpectTextReply marks a run whose reader is a person waiting for a
	// visible reply, such as a direct chat turn; other runs may end silent.
	// With EnableTaskSupplement the antigravity backend uses it to ask agy for
	// one more reply when a turn ends on whitespace-only output.
	ExpectTextReply bool
	// TraecliHookCommand is the argv of the hook that keeps TRAE subagents in
	// the foreground (the daemon's own binary followed by
	// TraecliHookHelperArg). Empty disables them; other providers ignore it.
	TraecliHookCommand []string
	// OnUsage optionally receives the backend's cumulative usage snapshot while
	// the run is still live, keyed exactly like Result.Usage so a mid-run flush
	// and the terminal report upsert the same (task, provider, model) rows
	// instead of adding a second row the rollup would charge twice. Backends
	// that cannot meter mid-run never call it.
	//
	// The callback runs on the backend's protocol reader goroutine and MUST NOT
	// block: a daemon that reports from here holds the agent's stdout open and
	// can trip its idle watchdog. Take the snapshot and report on your own
	// goroutine.
	OnUsage func(map[string]TokenUsage)
	// OnRateLimits optionally receives the account's subscription rate-limit
	// snapshot each time the agent CLI reports a change (Claude Code's
	// rate_limit_event, Codex's account/rateLimits/updated). Every call carries
	// the full merged view, so the latest call supersedes earlier ones.
	// Backends whose CLI reports no rate limits never call it.
	//
	// Like OnUsage it runs on the backend's protocol reader goroutine and MUST
	// NOT block.
	OnRateLimits func(RateLimitSnapshot)
	// McpLoginNotice optionally renders the transcript notice for an MCP server
	// whose tools are missing from the run because it needs an OAuth login.
	// Returning "" posts nothing. Backends whose CLI does not report a missing
	// login (all but Codex) never call it.
	//
	// Like OnUsage it runs on the backend's protocol reader goroutine and MUST
	// NOT block. A relaunch within the run may ask for the same server again;
	// the same text is posted once.
	McpLoginNotice func(server string) string
	// WarmPoolBriefHash optionally fingerprints the workdir runtime brief
	// (AGENTS.md / CLAUDE.md) for warm session pool invalidation. When the brief
	// changes between turns (e.g. edited persona, skills, or workspace context),
	// the pool evicts the stale warm process and spawns fresh so the provider
	// loads the updated instructions.
	WarmPoolBriefHash string
	// piMcpExtensionPath is set by piBackend.Execute after it writes the
	// temporary MCP extension. The daemon does not fill it.
	piMcpExtensionPath string
	// antigravityMcpDir is set by antigravityBackend.Execute after it writes
	// the run's MCP directory. The daemon does not fill it.
	antigravityMcpDir string
}

// Select the matching skill invocation before the provider renders it. A
// resumed invocation can itself carry the shortened user message.
func (o *ExecOptions) promptForSession(prompt string, resumed bool) (string, *SkillInvocation) {
	if o.ResumeExpected && !resumed && o.FreshFallbackPrompt != nil {
		return o.FreshFallbackPrompt()
	}
	return prompt, o.SkillInvocation
}

// Include the notice once in the same text block as the rendered prompt.
// The daemon leaves it empty if it already disclosed a continuity gap.
func (o *ExecOptions) turnText(prompt string, resumed bool) string {
	if o.ResumeExpected && !resumed {
		return o.ResumeContinuityNotice + prompt
	}
	return prompt
}

// runContext derives the execution context for an agent subprocess from the
// configured per-run timeout. A positive timeout imposes a hard wall-clock
// deadline; a zero (or negative) timeout imposes NO deadline, leaving liveness
// entirely to the daemon's inactivity watchdog so a session that keeps emitting
// events is never killed merely for running long (MUL-3064). The caller owns
// the returned CancelFunc and must call it to release resources.
func runContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout > 0 {
		return context.WithTimeout(ctx, timeout)
	}
	return context.WithCancel(ctx)
}

// ErrSupplementTurnMissed means the adapter can prove the turn finished
// without consuming the input. A missing acknowledgement is not proof:
// the server may schedule another run on the strength of this error.
var ErrSupplementTurnMissed = errors.New("turn finished without consuming the message")

// ErrSupplementTurnEnded is returned (wrapped) by a Session.Supplement whose
// target turn finished before the provider accepted the message. The daemon
// reports it as turn_ended rather than as a provider rejection.
var ErrSupplementTurnEnded = errors.New("turn ended before the message was accepted")

// Session represents a running agent execution.
type Session struct {
	// CleanupRequired means Result is also the acknowledgement that the
	// backend's bounded process cleanup finished. A missing acknowledgement
	// must prevent automatic continuation, even after upstream cancellation.
	CleanupRequired bool
	// Supplement delivers an additional human instruction to the currently
	// active provider turn. Nil means the backend cannot safely do so.
	// Adapters bound their own transport calls; a hook-based adapter may wait
	// for the next provider boundary until ctx or the execution is cancelled.
	Supplement func(context.Context, string) error
	// SupplementReady reports whether Supplement currently targets a live,
	// provider-confirmed turn. The daemon must not claim durable input before
	// this becomes true: claiming during provider initialization would convert
	// a transient startup window into a user-visible delivery failure. Nil is
	// fail-closed and means no run-scoped input may be claimed.
	SupplementReady func() bool
	// ToolActivity optionally reports backend-owned tool accounting and its last
	// transition time, independent of the best-effort transcript. Nil uses the
	// daemon's message-based accounting. The timestamp gives completed tools a
	// fresh idle budget even when their transcript message has not drained yet.
	// The timestamp is an awakeclock reading (see package awakeclock), the same
	// clock the idle watchdog measures, so host sleep never counts as silence.
	ToolActivity func() (int32, time.Duration)
	// SleepActivity reports explicit backend sleep in awakeclock units.
	// The last transition remains visible even after an early wake.
	SleepActivity func() (changed, deadline time.Duration, active bool)
	// InterruptBackgroundTools stops owned background tools at the daemon's
	// tool watchdog boundary without cancelling the agent. True means at least
	// one tool completed/was stopped and released from accounting; the watchdog
	// gives the agent a fresh budget to report its authoritative result.
	// Implementations must be concurrency-safe and return false after cleanup.
	//
	// This is reached only at the tool budget, so a zero tool budget never calls
	// it: work that is genuinely in flight is what that setting declines to
	// force-stop. The daemon's AgentToolWatchdog documentation states the
	// operator-facing consequence.
	InterruptBackgroundTools func() bool
	// TerminalObserved reports whether the backend has already read its
	// authoritative terminal result. Once true the run's outcome is decided and
	// no liveness policy may reclassify it, however long the backend then takes
	// to finish cleaning up. Backends must publish this before any cleanup that
	// can block or fail, otherwise a completed run can still be re-tagged as a
	// hang. Nil means the backend offers no such boundary.
	//
	// It must also be published before the backend sends on Result. The daemon
	// reads it only after a result is in hand, so that ordering is what makes
	// the read reliable instead of a race: delivering the result establishes
	// the happens-before, and no flag read has to win a timing window.
	TerminalObserved func() bool
	// Messages streams events as the agent works. The channel is closed
	// when the agent finishes (before Result is sent).
	Messages <-chan Message
	// Result receives exactly one value — the final outcome — then closes.
	Result <-chan Result
}

// MessageType identifies the kind of Message.
type MessageType string

const (
	MessageText       MessageType = "text"
	MessageThinking   MessageType = "thinking"
	MessageToolUse    MessageType = "tool-use"
	MessageToolResult MessageType = "tool-result"
	MessageStatus     MessageType = "status"
	MessageError      MessageType = "error"
	MessageLog        MessageType = "log"
	MessageNotice     MessageType = "notice" // Transcript guidance, never model output.
)

// Message is a unified event emitted by an agent during execution.
type Message struct {
	Type      MessageType
	Content   string         // text content (Text, Error, Log)
	Tool      string         // tool name (ToolUse, ToolResult)
	CallID    string         // tool call ID (ToolUse, ToolResult)
	Input     map[string]any // tool input (ToolUse)
	Output    string         // tool output (ToolResult)
	Status    string         // agent status string (Status)
	Level     string         // log level (Log)
	SessionID string         // backend session id (Status), for early resume-pointer pinning
}

// TokenUsage tracks token consumption for a single model.
// Its four token counts are mutually exclusive: InputTokens excludes cache
// reads and writes, and OutputTokens includes reasoning/thinking.
// Breakdowns already included in a total must not be added to that total again.
// Zero counters alone do not establish that the provider reported complete usage.
type TokenUsage struct {
	InputTokens      int64
	OutputTokens     int64
	CacheReadTokens  int64
	CacheWriteTokens int64
	// CostUSDTicks is the provider's own statement of what this usage cost,
	// in ticks of 1e-10 USD. Zero means "not reported" — only a few agents
	// return it (xAI Grok Build does, via `_meta.usage.costUsdTicks`).
	//
	// It matters because a token-times-rate estimate cannot reproduce
	// request-level pricing rules. xAI bills a request at 2x once its prompt
	// reaches 200K tokens, and a usage record aggregates every model call in
	// a turn — so the stored token counts cannot say which tier any single
	// request hit. The provider's own figure already has that priced in.
	CostUSDTicks int64
}

// CostUSDTicksPerUSD is the scale of the provider-reported cost unit: xAI
// reports whole ticks of 1e-10 USD, which keeps sub-cent turn costs exact in
// int64 all the way to the database instead of drifting through float64.
const CostUSDTicksPerUSD = 10_000_000_000

// Result is the final outcome after an agent session completes.
type Result struct {
	Status     string // "completed", "failed", "aborted", "timeout", "cancelled"
	Output     string // final user-facing output selected by the backend
	Error      string // error message if failed
	DurationMs int64
	SessionID  string
	Usage      map[string]TokenUsage // keyed by model name
	// NoToolCallsStarted is set only for a failed prompt whose complete native
	// turn history was observed without a tool call. Missing evidence is false.
	NoToolCallsStarted bool
	// ResidualProcesses accompanies Status "cleanup_unconfirmed" only when
	// discovery was complete and the listed processes outlived forced cleanup.
	// Their verified exit later proves the run left no process behind.
	ResidualProcesses []ProcessIdentity

	// QuotaRefusedModel identifies the model when the provider refused the
	// first request before any model work. Empty leaves usage undetermined.
	QuotaRefusedModel string
	// ResumeRejected is positive evidence that this run's requested resume
	// was permanently refused — the transcript is gone, the session belongs to
	// another provider account, OR the session still exists but its history
	// can no longer be replayed to the provider (e.g. GH #5975: a stored
	// image now exceeds the provider's max dimensions, so every resumed
	// session/prompt is rejected before the turn runs). What unites these is
	// that the resume CANNOT continue and only starting over can cure it, so
	// it is what the daemon's fresh-session fallback looks for first. Note the
	// last case keeps a non-empty SessionID (the id is real, only its history
	// is unusable) — the daemon gates on this boolean, not an empty id.
	//
	// false is NOT evidence of the opposite. For a backend listed in
	// ResumeRejectionUndetectable it means "could not tell"; for every other
	// backend it means "checked, and this was not a rejection". The daemon
	// needs the provider name to tell those apart — see
	// shouldRetryWithFreshSession in internal/daemon.
	//
	// Backends must NOT set it for failures a new session cannot cure:
	// network drops, rate limits, quota, provider 5xx, or auth errors. Those
	// keep the session pointer so the platform's own retry can resume the
	// truncated conversation (see retryableReasons in internal/service/task.go).
	//
	// The auth exclusion above stands even for the one auth error a fresh
	// session DOES cure — a resumed session whose persisted provider identity
	// can no longer resolve its credentials (GH #6777). An adapter cannot tell
	// that apart from a genuinely bad credential by looking at the error, so
	// the judgement is made once, provider-agnostically, in
	// shouldRetryWithFreshSession, where "was this run a resume?" is already
	// known. Do not encode it here.
	ResumeRejected bool
	// ResumeRejectedTransient is positive evidence that this run's requested
	// resume cannot proceed right now, but the session itself remains healthy.
	// The daemon may use a fresh session for this turn, but must not retire the
	// requested session from future lookups. Backends must not set this together
	// with ResumeRejected; the latter means the session is permanently unusable.
	ResumeRejectedTransient bool
	// Parked reports that this turn's provider process was parked alive in the
	// WarmSessionPool under SessionID for reuse by a matching resumed turn.
	Parked bool
	// ContextCompacted reports that the provider compacted conversation history
	// during this turn (e.g. Codex thread/compacted, Claude compact_boundary),
	// signalling the daemon to re-deliver per-turn baseline context on the next
	// resumed turn rather than assuming earlier turns remain verbatim.
	ContextCompacted bool
	// codexInitializeRetrySafe is provider-internal evidence that an
	// initialize timeout happened before semantic activity and after the
	// process tree was reaped. It is intentionally not part of the public
	// result contract.
	codexInitializeRetrySafe bool
	// codexStartupRefreshRetrySafe is provider-internal evidence that the
	// first turn produced no semantic progress because Codex could not load
	// its model catalog, and that the process tree was reaped afterwards.
	// Like codexInitializeRetrySafe it is not part of the public contract.
	codexStartupRefreshRetrySafe bool
}

// Config configures a Backend instance.
type Config struct {
	ExecutablePath string            // path to CLI binary (claude, codebuddy, codex, copilot, opencode, codearts, openclaw, hermes, pi, cursor, kimi, reasonix, dsh, kiro-cli, agy, qodercli, qoderclicn, traecli, grok, qwen, qwenpaw, mcode, muse, dim, zeroclaw)
	CLIVersion     string            // detected version paired with ExecutablePath; vendor-specific usage semantics also require BuiltinRuntime
	Env            map[string]string // extra environment variables
	Logger         *slog.Logger
	TaskID         string
	RuntimeID      string
	DaemonVersion  string
	CodexVersion   string
	// CodexInheritUserHooks requests diagnostics for daemon-managed user hooks.
	CodexInheritUserHooks bool
	// BuiltinRuntime reports that ExecutablePath is the provider's own
	// discovered binary rather than a custom runtime profile's command. A
	// custom profile keeps its protocol family as the provider, so the
	// provider name cannot distinguish the two: `protocol_family: hermes`
	// with `command_name: jcode` arrives as "hermes" while being an
	// unrelated implementation. Backends use this to scope
	// compatibility exceptions that were verified against a specific
	// vendor's binary; it defaults to false so an unset caller fails
	// closed onto standard behavior.
	BuiltinRuntime bool
	// provider is the runtime/provider identity used in safe launch logs. New
	// fills it from the protocol family; NewRuntime preserves the concrete
	// built-in runtime identity instead (for example omp rather than pi).
	provider string
	// LaunchPrefix is the argv prefix that belongs to ExecutablePath itself —
	// a custom runtime profile's fixed_args. It is spliced in directly after
	// the executable, ahead of every argument a backend builds, because a
	// wrapper's subcommand has to be consumed before the wrapped CLI's own
	// flags mean anything (`ccms start q36` then `-p …`, GH #7046).
	//
	// Unlike ExtraArgs this is not opt-in: New filters it once and the
	// Command boundary applies it to every process the package spawns, task
	// launches and CLI probes alike. Backends never read it directly.
	LaunchPrefix []string
	// WarmPool optionally enables warm provider process reuse across turns of
	// the same conversation for supported backends (Codex, Claude Code). Nil
	// disables pooling and preserves one-process-per-turn behavior.
	WarmPool *WarmSessionPool
}

// New creates a Backend for the given agent type.
// Supported types: "claude", "codebuddy", "codex", "copilot", "opencode", "codearts", "deveco", "openclaw", "hermes", "pi", "cursor", "kimi", "reasonix", "dsh", "kiro", "antigravity", "qoder", "qoderclicn", "traecli", "grok", "qwen", "qwenpaw", "mcode", "muse".
//
// SupportedTypes is the canonical whitelist of agent types eligible to back a
// custom runtime profile. It MUST stay in lockstep with the
// runtime_profile.protocol_family CHECK constraint (migration 120, widened by
// migration 134 to add qoder, migration 136 to add traecli, migration 175 to
// add deveco, migration 179 to add grok, migration 202 to add qwen,
// migration 242 to add qoderclicn, migration 253 to add qwenpaw,
// migration 254 to add reasonix, migration 313 to add dsh, migration 342 to
// add mcode, migration 370 to add dim, migration 403 to add zeroclaw, and
// migration 441 to add codearts): a custom runtime profile may
// only be based on a backend Multica officially supports.
// qoder and qoderclicn share the same ACP backend; keeping both provider keys
// lets the daemon auto-detect and register the international and China-region
// binaries independently. traecli (Trae) has a New backend, launch
// header and provider branding but was previously missing from this whitelist,
// so the family picker rejected it (#4945). grok is the xAI Grok Build CLI
// ACP backend (`grok agent --always-approve stdio`). qwen is Qwen Code's
// native `qwen -p <prompt> --output-format stream-json` backend.
var SupportedTypes = []string{
	"claude",
	"codebuddy",
	"codex",
	"copilot",
	"opencode",
	"codearts",
	"deveco",
	"openclaw",
	"hermes",
	"pi",
	"cursor",
	"kimi",
	"reasonix",
	"dsh",
	"kiro",
	"antigravity",
	"qoder",
	"qoderclicn",
	"traecli",
	"grok",
	"qwen",
	"qwenpaw",
	"droid",
	"amp",
	"mcode",
	"muse",
	"dim",
	"devin",
	"zeroclaw",
	"museapp",
	"zcode",
}

// IsSupportedType reports whether agentType is in the SupportedTypes whitelist.
// Used to validate a custom runtime profile's protocol_family before it is
// persisted or registered.
func IsSupportedType(agentType string) bool {
	for _, t := range SupportedTypes {
		if t == agentType {
			return true
		}
	}
	return false
}

// IsCloudRuntimeFamily reports whether the protocol family is executed only by
// a server-side bridge and therefore has no locally launched CLI backend.
//
// Cloud-only families are valid runtime_profile.protocol_family values (the
// runtime_profile CHECK constraint lists them; "substrate" added by migration 791)
// but they have no backend in New(): a daemon must never try to launch them.
// Their runs are claimed over the daemon HTTP boundary by a bridge that
// registers itself with runtime_mode "cloud" — the registration seam for
// profiles lives in internal/handler (upsertRuntimeWithProfile) and the
// daemon-side skip in internal/daemon (appendProfileRuntimes).
//
// The managed qoder-runtime bridge is the closest precedent, but "qoder" is
// deliberately NOT cloud-only here: the qoder CLI also runs locally
// (qoderBackend), so a qoder protocol_family profile behaves like any other
// local-capable profile. Only families with no local CLI belong here.
func IsCloudRuntimeFamily(family string) bool {
	return family == "substrate"
}

// resumeRejectionUndetectable lists the backends that cannot produce
// Result.ResumeRejected at all. They scrape SessionID out of stream output and
// have no rejection detection: no phrase match, no structured error code, no
// internal restart. copilot's own comment documents the hole (a session.error
// arriving before session.start leaves SessionID empty), and antigravity's
// conversation-id reader returns "" whenever the CLI exits before dispatching.
//
// Membership is deliberately opt-in. A backend absent from this map is treated
// as capable, so a new backend fails closed — it reports no rejection and gets
// no fallback — rather than silently inheriting a guess-based retry. Remove an
// entry as soon as its backend learns to report rejections.
var resumeRejectionUndetectable = map[string]bool{
	// antigravity sets ResumeRejected when the resumed conversation is gone.
	// Every other startup failure still has no rejection signal.
	"antigravity": true,
	"copilot":     true,
	"cursor":      true,
	"deveco":      true,
	"opencode":    true,
	"codearts":    true,
	"droid":       true,
	"amp":         true,
}

// ResumeRejectionUndetectable reports whether agentType is a backend that
// cannot tell a refused resume from any other startup failure. Callers use it
// to read a false Result.ResumeRejected correctly: "could not tell" for these,
// "checked, not a rejection" for everything else.
func ResumeRejectionUndetectable(agentType string) bool {
	return resumeRejectionUndetectable[agentType]
}

func New(agentType string, cfg Config) (Backend, error) {
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	if cfg.provider == "" {
		cfg.provider = agentType
	}
	// Filter the launch prefix here, at the one point that knows both the
	// prefix and the protocol family. Doing it per-backend would be the same
	// opt-in arrangement that let ExtraArgs rot: a family that forgot the call
	// would accept a fixed_args `--output-format text` and break its own
	// stream-json channel.
	cfg.LaunchPrefix = filterLaunchPrefix(cfg.LaunchPrefix, agentType, cfg.Logger)

	switch agentType {
	case "claude":
		return &claudeBackend{cfg: cfg}, nil
	case "codebuddy":
		return &codebuddyBackend{cfg: cfg}, nil
	case "codex":
		return &codexBackend{cfg: cfg}, nil
	case "copilot":
		return &copilotBackend{cfg: cfg}, nil
	case "opencode":
		return &opencodeBackend{cfg: cfg}, nil
	case "codearts":
		return newCodeArtsBackend(cfg)
	case "deveco":
		return &devecoBackend{cfg: cfg}, nil
	case "openclaw":
		return &openclawBackend{cfg: cfg}, nil
	case "hermes":
		return &hermesBackend{cfg: cfg}, nil
	case "pi":
		return &piBackend{cfg: cfg}, nil
	case "cursor":
		return &cursorBackend{cfg: cfg}, nil
	case "kimi":
		return &kimiBackend{cfg: cfg}, nil
	case "reasonix":
		return &reasonixBackend{cfg: cfg}, nil
	case "dsh":
		return &dshBackend{cfg: cfg}, nil
	case "dim":
		return &dimBackend{cfg: cfg}, nil
	case "kiro":
		return &kiroBackend{cfg: cfg}, nil
	case "antigravity":
		return &antigravityBackend{cfg: cfg}, nil
	case "qoder", "qoderclicn":
		return &qoderBackend{cfg: cfg, defaultExecutable: qoderDefaultBinary(agentType)}, nil
	case "traecli":
		return &traecliBackend{cfg: cfg}, nil
	case "grok":
		return &grokBackend{cfg: cfg}, nil
	case "qwen":
		return &qwenBackend{cfg: cfg}, nil
	case "qwenpaw":
		return &qwenpawBackend{cfg: cfg}, nil
	case "droid":
		return &droidBackend{cfg: cfg}, nil
	case "amp":
		return &ampBackend{cfg: cfg}, nil
	case "mcode":
		return &mcodeBackend{cfg: cfg}, nil
	case "devin":
		return &devinBackend{cfg: cfg}, nil
	case "muse":
		return &museBackend{cfg: cfg}, nil
	case "zeroclaw":
		return &zeroclawBackend{cfg: cfg}, nil
	case "museapp":
		return &museappBackend{cfg: cfg}, nil
	case "zcode":
		return &zcodeBackend{cfg: cfg}, nil
	case "substrate":
		// substrate is a cloud-only family — a server-side bridge
		// claims its runs over the daemon HTTP boundary. Fail closed here so a
		// misrouted local launch names the actual cause instead of surfacing the
		// generic "unknown agent type" error.
		return nil, fmt.Errorf("agent type %q has no local backend: substrate runs are claimed by a server-side bridge (cloud runtime mode), not launched locally", "substrate")
	default:
		return nil, fmt.Errorf("unknown agent type: %q (supported: %s)", agentType, strings.Join(SupportedTypes, ", "))
	}
}

// DetectVersion runs the agent CLI with --version and returns the output.
//
// cmd carries the runtime's launch prefix, so a custom profile is probed the
// way it is launched: `ccms start q36 --version` reports the version of the
// CLI the wrapper actually execs, where a bare `ccms --version` would report
// the wrapper's own and pin the runtime to the wrong compatibility policy.
func DetectVersion(ctx context.Context, cmd Command) (string, error) {
	return detectCLIVersion(ctx, cmd)
}

// launchHeaders maps each supported agent type to the user-visible skeleton
// that the daemon spawns before any custom_args are appended. This is
// intentionally minimal — only the command + subcommand (or a short mode
// label when there is no subcommand). Internal flags, transport values, and
// environment variables are deliberately omitted so the string is a hint
// about *what* users are extending, not a dump of the full command line.
var launchHeaders = map[string]string{
	"antigravity": "agy (stream-json)",
	"claude":      "claude (stream-json)",
	"codebuddy":   "codebuddy (stream-json)",
	"codex":       "codex app-server",
	"copilot":     "copilot (json)",
	"cursor":      "cursor-agent (stream-json)",
	"codearts":    "codearts run (json)",
	"deveco":      "deveco run (json)",
	"hermes":      "hermes acp",
	"kimi":        "kimi acp",
	"reasonix":    "reasonix acp",
	"dsh":         "dsh --profile multica (stdio)",
	"kiro":        "kiro-cli acp",
	"openclaw":    "openclaw agent (json)",
	"opencode":    "opencode run (json)",
	"pi":          "pi (json mode)",
	"qoder":       "qodercli --acp",
	"qoderclicn":  "qoderclicn --acp",
	"traecli":     "traecli acp serve",
	"grok":        "grok agent stdio",
	"qwen":        "qwen -p (stream-json)",
	"qwenpaw":     "qwenpaw acp",
	"droid":       "droid exec (stream-json)",
	"amp":         "amp --execute (stream-json)",
	"dim":         "dim acp",
	"devin":       "devin acp",
	"mcode":       "mcode acp",
	"muse":        "muse serve (msp)",
	"zeroclaw":    "zeroclaw acp",
	"museapp":     "museapp (remote receptionist)",
	"zcode":       "zcode app-server",
}

// LaunchHeader returns the user-visible launch skeleton for agentType, or an
// empty string if the type is unknown. Callers render this as a preview so
// users understand which command their custom_args get appended to.
func LaunchHeader(agentType string) string {
	if h := launchHeaders[agentType]; h != "" {
		return h
	}
	// Built-in runtime identities derive their launch header from the
	// descriptor, not the protocol-family map.
	if desc, ok := BuiltinRuntimeByID(agentType); ok {
		return desc.LaunchHeader
	}
	return ""
}
