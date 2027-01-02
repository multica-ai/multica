package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/sync/singleflight"

	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// Model describes a single LLM model exposed by an agent provider.
// The dropdown groups by Provider when the ID uses the
// `provider/model` form (e.g. "openai/gpt-4o" from opencode).
// Default is a *display* hint: the UI badges the entry the
// runtime advertises as its preferred pick (e.g. Claude Code's
// shipped default, or hermes' currentModelId). It has no effect
// at execution time — when agent.model is empty the daemon passes
// "" to the backend so each provider's own CLI resolves its own
// default, which is always closer to what the user's account /
// environment actually supports than a static guess here.
type Model struct {
	ID                                  string             `json:"id"`
	Label                               string             `json:"label"`
	Provider                            string             `json:"provider,omitempty"`
	Default                             bool               `json:"default,omitempty"`
	ServiceTiers                        []ModelServiceTier `json:"service_tiers,omitempty"`
	SupportsExplicitStandardServiceTier bool               `json:"supports_explicit_standard_service_tier,omitempty"`
	// Thinking advertises the runtime's reasoning/effort catalog for this
	// model. nil means the runtime/model has no thinking-level control
	// (or the daemon couldn't discover one); the UI hides its picker. The
	// catalog is per-model because Codex's `codex debug models` is itself
	// per-model and Claude's `--effort` superset has known per-model gaps
	// (`xhigh` is Opus-only, `max` is session-only). See MUL-2339.
	Thinking *ModelThinking `json:"thinking,omitempty"`
}

// UnavailableModel is a model the runtime named but will not run on this host —
// today only Claude Code, reporting one that needs a newer CLI than the
// installed one. Reason is the runtime's own remedy ("Update to 2.1.255+ to use
// Fable 5.1"), forwarded verbatim so the copy stays right without Multica
// tracking upstream version floors.
//
// It is a distinct type, and travels in a distinct list, precisely so it can
// never be mistaken for something selectable. Marking such a row with a flag
// inside the models list was the first attempt and it was wrong twice over:
// every consumer that did not learn the flag (the inspector picker, the agent
// builder) kept offering it, and — the part a flag cannot fix — an already
// installed desktop client does not know the field at all, so it would render
// the row as an ordinary model and persist a model id the CLI rejects. Keeping
// the two lists separate makes old clients correct by construction, since they
// only ever read `models` (MUL-6961).
type UnavailableModel struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Reason is display copy, not a machine contract: it comes from the
	// runtime and may be empty when it offered none.
	Reason string `json:"reason,omitempty"`
}

// ModelServiceTier is one runtime-native execution tier advertised for a
// model. ID is sent back to the provider protocol unchanged; Name and
// Description are display copy owned by the runtime catalog.
type ModelServiceTier struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

// ModelThinking carries the per-model reasoning/effort catalog
// surfaced by an agent runtime. Values are runtime-native — Codex can emit
// "none|minimal|low|medium|high|xhigh|max|ultra"; Claude emits
// "low|medium|high|xhigh|max"; Pi emits
// "off|minimal|low|medium|high|xhigh|max". The frontend renders
// SupportedLevels as-is so what users see matches each CLI's own UI.
type ModelThinking struct {
	SupportedLevels []ThinkingLevel `json:"supported_levels"`
	// DefaultLevel is the value the runtime picks when no override is
	// provided. Empty means "the runtime picks, we don't know" — the
	// UI shows "Default" as a generic option.
	DefaultLevel string `json:"default_level,omitempty"`
}

// ThinkingLevel is one entry in a ModelThinking.SupportedLevels list.
// Value is the literal token passed to the CLI (Claude `--effort <value>`
// or Codex `model_reasoning_effort=<value>`); Label is a display string;
// Description is optional helper copy lifted from the upstream catalog
// when available (Codex's `description` field).
type ThinkingLevel struct {
	Value       string `json:"value"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
}

// Catalog is the outcome of one model-discovery round: the models to show,
// plus whether they were actually discovered.
type Catalog struct {
	Models []Model
	// Unavailable carries models the runtime named but will not run here. It is
	// deliberately NOT part of Models: every capability lookup in this package
	// walks Models, so keeping these out is what makes an unrunnable model fail
	// closed everywhere without each lookup having to remember a flag.
	Unavailable []UnavailableModel
	// Fallback reports that discovery is incomplete. Models may be a static
	// stand-in or a live catalog whose capability probes did not finish.
	//
	// Several providers (codebuddy, copilot, cursor, grok) answer a failed
	// discovery with a baked-in list so the picker still has something to
	// show. That is a reasonable UI affordance and a terrible thing to
	// persist: it is not what the runtime actually supports, and for
	// codebuddy the static IDs and the real ones do not overlap at all, so
	// every pick is an ID the CLI rejects. Callers must therefore never
	// treat a fallback catalog as authoritative — in particular it must not
	// enter the server's day-scale model-catalog cache, which would pin one
	// transient failure as the answer for 24h (MUL-5549).
	Fallback bool
	// EffortDiscoveryIncomplete distinguishes live ACP models with partial
	// effort metadata from a static fallback. Fallback remains true for older servers.
	EffortDiscoveryIncomplete bool
	// CLIThinkingLevels is the effort vocabulary the installed binary itself
	// accepts, read from the binary (claude's `--help`, codex's version)
	// rather than from any model list. nil means it is unknown or left to the
	// binary to enforce per model; a non-nil empty slice means the
	// binary has no effort flag at all.
	//
	// It is the one capability an unverified catalog still enforces: it
	// describes the executable, not a guess about models, so it holds whether
	// or not discovery succeeded (MUL-7691).
	CLIThinkingLevels []string
}

// Verified reports whether the catalog is the runtime's own answer, and so may
// be used to reject, rewrite, or drop a saved model, thinking level, or
// service tier.
//
// Static stand-ins, incomplete capability probes, and empty catalogs mean
// "unknown", not "unsupported": the saved value goes to the CLI as-is and
// the CLI is the judge (MUL-7691).
func (c Catalog) Verified() bool {
	return !c.Fallback && len(c.Models) > 0
}

// discovered adapts a plain `([]Model, error)` discovery function to Catalog
// for providers that have no static fallback — for them a failure is already
// reported as an empty list or an error, which downstream guards handle.
//
// An empty list deliberately stays unflagged. The server treats a completed
// empty report as fresh truth and drops its cached catalog, while a fallback
// report leaves the cache alone; flagging it here would change that. The
// capability checks read emptiness themselves (Catalog.Verified).
func discovered(models []Model, err error) (Catalog, error) {
	if errors.Is(err, errACPEffortDiscoveryIncomplete) {
		// The model IDs are real, but missing effort metadata must not be used
		// to reject saved settings or cached as a complete discovery.
		return Catalog{Models: models, Fallback: true, EffortDiscoveryIncomplete: true}, nil
	}
	return Catalog{Models: models}, err
}

var errACPEffortDiscoveryIncomplete = errors.New("ACP per-model effort discovery incomplete")

// modelCache memoizes dynamic discovery calls so repeated UI loads and
// pre-launch task validations don't re-shell the agent CLI.
//
// Fresh entries are served immediately until freshUntil (modelCacheTTL).
// Between freshUntil and staleUntil (modelCacheStaleTTL), cachedDiscovery
// serves the last verified catalog immediately (stale-while-revalidate) and
// kicks off at most one background refresh per cache key so task startup
// latency never stalls on a cold discovery subprocess.
type modelCacheEntry struct {
	models            []Model
	unavailable       []UnavailableModel
	cliThinkingLevels []string
	freshUntil        time.Time
	staleUntil        time.Time
	// started orders discovery runs: a run may replace the entry only when it
	// started after the run that wrote it, whichever finished first.
	started uint64
}

var (
	modelCacheMu       sync.Mutex
	modelCache         = map[string]modelCacheEntry{}
	modelCacheInflight = map[string]bool{}
	modelDiscoverySeq  uint64
	// liveModelDiscovery lets concurrent live requests for one cache key share
	// a CLI run. Background refreshes stay out of it: one may have started
	// before the change a live request needs to see.
	liveModelDiscovery singleflight.Group
	modelCacheTTL      = 15 * time.Minute
	modelCacheStaleTTL = 30 * time.Minute
	modelCacheNow      = time.Now
)

const modelCacheRefreshTimeout = 30 * time.Second

// ListModels returns the models supported by the given agent provider.
// For providers with a known static catalog it returns the baked-in
// list; for providers with a CLI discovery mechanism (claude, codex,
// opencode, pi, openclaw) it shells out with caching and falls back where the
// provider has a safe static catalog.
//
// For claude, codex, opencode, pi, and kimi, the catalog carries per-model
// thinking-level options taken from the local CLI. Claude and Codex discovery
// failures fall back to a model + thinking snapshot; providers without a safe
// fallback leave Thinking nil, which makes the UI hide the thinking picker.
//
// runtimeCmd lets the caller point at a non-default binary; pass the zero
// Command to use the provider's default name on PATH. Its launch prefix — a
// custom runtime profile's fixed_args — is carried into every discovery
// subprocess, so a wrapper that only reaches the real CLI through a
// subcommand (`ccms start q36`) is enumerated as the CLI it actually runs
// rather than as the wrapper (GH #7046).
func ListModels(ctx context.Context, providerType string, runtimeCmd Command) (Catalog, error) {
	// Built-in runtime identities (e.g. "omp") declare their model discovery
	// strategy in the descriptor. Resolve generically before the protocol-
	// family switch so no runtime-specific case is needed below. When the
	// descriptor has no ModelDiscovery strategy, return an empty catalog
	// (not the family's default) — running a semantically incompatible
	// discovery command (e.g. omp rejecting --list-models) is worse than
	// degrading to manual entry.
	if desc, ok := BuiltinRuntimeByID(providerType); ok {
		if desc.ModelDiscovery != nil {
			return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
				return discovered(desc.ModelDiscovery(callCtx, runtimeCmd))
			})
		}
		return Catalog{Models: []Model{}}, nil
	}
	switch providerType {
	case "claude":
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discoverClaudeCatalog(callCtx, runtimeCmd), nil
		})
	case "codex":
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discoverCodexCatalog(callCtx, runtimeCmd), nil
		})
	case "antigravity":
		// agy 1.0.6 added a `--model` flag plus an `agy models` catalog
		// command (MUL-3125); agy 1.2.11+ also exposes `--effort`. Enumerate
		// both on demand like the other dynamic-discovery backends.
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discoverAntigravityCatalog(callCtx, runtimeCmd)
		})
	case "traecli":
		// Official TRAE CLI is ACP-native: it returns its model catalog from
		// session/new. Enumerate it on demand like the other ACP backends
		// (requires a logged-in traecli; falls back to manual entry on error).
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discovered(discoverTraecliModels(callCtx, runtimeCmd))
		})
	case "cursor":
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discoverCursorModels(callCtx, runtimeCmd)
		})
	case "copilot":
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discoverCopilotModels(callCtx, runtimeCmd)
		})
	case "hermes":
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discovered(discoverHermesModels(callCtx, runtimeCmd))
		})
	case "kimi":
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discovered(discoverKimiModels(callCtx, runtimeCmd))
		})
	case "reasonix":
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discovered(discoverReasonixModels(callCtx, runtimeCmd))
		})
	case "dsh":
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discovered(discoverDshModels(callCtx, runtimeCmd))
		})
	case "kiro":
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discovered(discoverKiroModels(callCtx, runtimeCmd))
		})
	case "qoder", "qoderclicn":
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discovered(discoverQoderModels(callCtx, runtimeCmd, qoderDefaultBinary(providerType)))
		})
	case "opencode":
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discoverOpenCodeModels(callCtx, runtimeCmd)
		})
	case "codearts":
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discovered(discoverCodeArtsModels(callCtx, runtimeCmd))
		})
	case "deveco":
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discovered(discoverDevecoModels(callCtx, runtimeCmd))
		})
	case "pi":
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discovered(discoverPiModels(callCtx, runtimeCmd))
		})
	case "openclaw":
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discovered(discoverOpenclawAgents(callCtx, runtimeCmd))
		})
	case "codebuddy":
		// discoverCodebuddyModels owns the thinking annotation too, so the one
		// `--help` capture feeds both catalogs. Annotating out here would run
		// the command a second time (MUL-5549).
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discoverCodebuddyModels(callCtx, runtimeCmd)
		})
	case "amp":
		// Amp selects its own models; manual IDs select native modes.
		return Catalog{Models: []Model{}}, nil
	case "qwen", "droid":
		// Qwen Code and Droid use runtime defaults or manual model IDs. An
		// empty list keeps the runtime default and manual model entry available
		// without advertising a Token-Plan-specific model to other accounts.
		return Catalog{Models: []Model{}}, nil
	case "qwenpaw":
		// QwenPaw's model selection is unsupported (session/set_model
		// persists to agent scope, not session scope), so there is no
		// consumer for a discovered catalog. Return an empty list to
		// avoid spawning an ACP subprocess that has no effect. If upstream
		// makes model selection session-scoped, restore a discovery helper
		// here modelled on discoverTraecliModels.
		return Catalog{Models: []Model{}}, nil
	case "devin":
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discovered(discoverDevinModels(callCtx, runtimeCmd))
		})
	case "mcode":
		// MCode advertises its catalog as the `model` config option in
		// session/new, which the shared ACP parser reads. A runtime that
		// advertises none degrades to the empty catalog and manual entry.
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discovered(discoverMcodeModels(callCtx, runtimeCmd))
		})
	case "muse":
		// Meta Muse Code advertises its catalog over MSP model/list, a
		// session-free query, and applies the pick through session/start
		// modelId (or session/setModel on a resumed session).
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discoverMuseModels(callCtx, runtimeCmd)
		})
	case "grok":
		// xAI Grok Build is ACP-native (`grok agent stdio`); model catalog
		// comes from session/new. Falls back to a small static list so the
		// UI picker stays usable offline / unauthenticated.
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discoverGrokModels(callCtx, runtimeCmd)
		})
	case "dim":
		// Dim (dimcode) is ACP-native (`dim acp`); its model catalog is
		// advertised by session/new under models.availableModels. Enumeration
		// requires a logged-in dim (OAuth); on any failure fall back to an
		// empty catalog so the UI keeps manual entry available.
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discoverDimModels(callCtx, runtimeCmd)
		})
	case "zeroclaw":
		// ZeroClaw's ACP server advertises no catalog: session/new answers
		// exactly {sessionId, workspaceDir} (verified against 0.8.4), and it
		// has no session-scoped model selection to consume one anyway — see
		// ModelSelectionSupported. Return an empty list rather than spawning
		// an ACP subprocess that can only ever come back empty.
		return Catalog{Models: []Model{}}, nil
	case "museapp":
		// museapp (muse.ai) is a single personal agent behind a remote receptionist, not a
		// model family: there is no catalog to discover and no session-scoped
		// model selection to consume one. An empty list keeps manual entry
		// available without spawning anything.
		return Catalog{Models: []Model{}}, nil
	case "zcode":
		// ZCode has no model-catalog command or RPC — the catalog lives only
		// inside a running session's snapshot (settings.model.available,
		// assembled from the logged-in account's provider registry). Discovery
		// spawns a throwaway app-server, creates a deferred draft session and
		// reads the snapshot (discoverZcodeModels, modelled on
		// discoverTraecliModels); any failure degrades to the empty catalog so
		// the UI keeps manual entry in the composite `providerId/modelId`
		// format (see splitZcodeModelSelection).
		return cachedDiscoveryWithContext(ctx, discoveryCacheKey(providerType, runtimeCmd), func(callCtx context.Context) (Catalog, error) {
			return discoverZcodeModels(callCtx, runtimeCmd)
		})
	default:
		return Catalog{}, fmt.Errorf("unknown agent type: %q", providerType)
	}
}

// ModelSelectorMustBeProviderQualified reports whether a runtime's CLI
// refuses a model id that does not carry its `<provider>/` prefix.
//
// This is an execution contract, not a statement about catalog shape. It
// decides one thing: whether the daemon has to read the runtime catalog before
// launching a task that pins a model. That read costs a CLI subprocess with a
// 15-30s ceiling which cachedDiscovery deliberately does not memoize when it
// comes back empty or as a fallback (#3729, MUL-5549), so a logged-out runtime
// pays the ceiling on every read — worth spending only where the launch
// genuinely fails without it (MUL-6471 review).
//
// opencode's `run --model` and the DevEco fork of it resolve strictly through
// `provider/model` and reject anything else — verified against opencode
// 1.18.14, which answers a bare id with `UnknownError` before any provider
// call. pi is deliberately absent: its resolver accepts a canonical selector,
// a bare id, AND an id containing a slash (see buildPiArgs), so a pi task
// launches correctly without the daemon qualifying anything first.
//
// Built-in runtime identities resolve through their protocol family, so a fork
// inherits the contract from its descriptor entry rather than a name here.
func ModelSelectorMustBeProviderQualified(providerType string) bool {
	if desc, ok := BuiltinRuntimeByID(providerType); ok {
		providerType = desc.ProtocolFamily
	}
	switch providerType {
	case "opencode", "deveco":
		return true
	default:
		return false
	}
}

// QualifyModelID resolves a persisted model string to the canonical ID the
// runtime's own catalog advertises, and reports whether it rewrote anything.
// catalog is the runtime's discovered catalog; callers already holding one
// (the daemon reads it for the thinking-level and service-tier checks) pay
// nothing extra.
//
// Runtimes that namespace their catalog (opencode's `provider/model`, pi's
// `provider/id` selector) want the qualified form, but `agent.model` holds
// whatever was persisted — and for gateway-style providers the bare model id
// is itself slash-shaped (`claude/claude-opus-5` under provider
// `multica-anthropic`). The slash is therefore not a provider boundary and
// cannot be guessed at: the catalog is the only thing that knows which
// provider owns an id. Callers get the qualified id when exactly one provider
// claims the value, and the input untouched otherwise.
//
// Untouched is the deliberate answer for every uncertain case — the catalog is
// a static fallback rather than the runtime's real list, the value already
// matches a catalog ID, or two providers expose the same bare id. Manual model
// entry is supported everywhere, so a value this function cannot confidently
// place must still reach the CLI verbatim; the CLI's own resolver is a better
// judge than a guess here would be.
func QualifyModelID(catalog Catalog, model string) (string, bool) {
	model = strings.TrimSpace(model)
	// A fallback catalog is a static stand-in, not what the runtime actually
	// supports (see Catalog.Verified) — qualifying against it would rewrite a
	// working id into one the CLI never advertised.
	if model == "" || !catalog.Verified() {
		return model, false
	}
	for _, m := range catalog.Models {
		if m.ID == model {
			return model, false
		}
	}
	qualified := ""
	for _, m := range catalog.Models {
		if m.Provider == "" || m.ID != m.Provider+"/"+model {
			continue
		}
		if qualified != "" && qualified != m.ID {
			// Two providers expose this same bare id. Picking one would be a
			// coin flip that silently routes the task to the wrong gateway.
			return model, false
		}
		qualified = m.ID
	}
	if qualified == "" {
		return model, false
	}
	return qualified, true
}

// ModelSelectionSupported reports whether setting `agent.model` has
// any effect for the given provider. Every built-in provider now honours
// `opts.Model` end-to-end — Hermes routes it through the ACP
// `session/set_model` RPC before each prompt; Claude / Codex / Cursor /
// Gemini / Copilot / Kimi / Reasonix / Kiro / OpenCode / OpenClaw / Pi / Antigravity
// pass it via flag or session config (Antigravity gained `--model` in agy
// 1.0.6 — MUL-3125).
//
// The hook is retained — rather than inlining `true` at the call sites — so
// a model-less runtime can opt out in one place, which makes the UI
// render a disabled "Managed by runtime" picker instead of an empty
// dropdown plus a silently-ignored manual-entry field.
//
// zcode deliberately stays out of the false list: it supports model selection
// end-to-end, but its selection string is the composite `providerId/modelId`
// (the runtime's own picker format, model-selection.ts), split by the backend
// in splitZcodeModelSelection.
func ModelSelectionSupported(providerType string) bool {
	switch providerType {
	case "qwenpaw", "zeroclaw", "museapp":
		// QwenPaw's `session/set_model` persists to agent.json at the agent
		// scope, not the session scope. Calling it would mutate the user's
		// shared, persistent agent config. Model override is therefore
		// unsupported — the runtime uses whatever model is configured in
		// the agent profile. If QwenPaw makes model selection session-scoped
		// upstream, this can be reverted to `true`.
		// ZeroClaw goes further: `session/set_model` is not in
		// its ACP dispatch table at all (0.8.4 answers -32601) and no handler
		// reads a model param, so the model comes from the ZeroClaw agent
		// profile (`agents.<alias>.model_provider`) and nothing Multica sends
		// can change it. museapp is a single personal agent behind a remote
		// receptionist: the wire protocol has no model parameter, so the
		// receptionist's own configuration is the source of truth.
		return false
	default:
		return true
	}
}

// ModelKnownIncompatibleWithProvider reports whether a saved model is a known
// mismatch for a target runtime provider. Only Claude and Codex are judged, and
// only by model-family prefix: they gain same-family model IDs through live
// discovery without a Multica release, so no static list could be an
// allow-list here. Unknown/custom model strings still return false because the
// UI and CLI allow manual entries and the server should not erase values it
// cannot confidently classify.
func ModelKnownIncompatibleWithProvider(providerType, model string) bool {
	model = strings.TrimSpace(model)
	if model == "" {
		return false
	}

	lookupID := modelIDForCapabilityLookup(providerType, model)
	switch providerType {
	case "claude":
		if strings.HasPrefix(lookupID, "claude-") && !strings.ContainsAny(lookupID, "[]") {
			return false
		}
	case "codex":
		if strings.HasPrefix(lookupID, "gpt-") || isOpenAIReasoningSeriesID(lookupID) {
			return false
		}
	default:
		return false
	}
	return isRuntimeSpecificModelID(model)
}

// claudeContextWindowTagRe recognises Claude Code's trailing context-window
// model modifier (for example, claude-opus-5[1m]). Keep this narrower than a
// generic bracket suffix: capability lookup may inherit the base model's
// effort catalog only when the modifier is syntactically a context size.
var claudeContextWindowTagRe = regexp.MustCompile(`\[[1-9][0-9]*[km]\]$`)

// matchAntigravityCatalogModel matches an Antigravity model selector against a
// discovered catalog. Exact catalog IDs win first (base models, single-variant
// models, and legacy ungrouped catalogs); otherwise a legacy effort-suffixed
// selector matches only when it equals `<base.ID>-<level.Value>` for an effort
// level explicitly advertised on that catalog entry.
func matchAntigravityCatalogModel(model string, catalog []Model) (matched Model, suffix string, ok bool) {
	if model == "" || len(catalog) == 0 {
		return Model{}, "", false
	}
	for _, m := range catalog {
		if m.ID == model {
			return m, "", true
		}
	}
	for _, m := range catalog {
		if m.Thinking == nil {
			continue
		}
		for _, lvl := range m.Thinking.SupportedLevels {
			if m.ID+"-"+lvl.Value == model {
				return m, lvl.Value, true
			}
		}
	}
	return Model{}, "", false
}

// modelIDForCapabilityLookup returns the catalog identity for a runtime-native
// model string. It never changes the value persisted on the agent or passed to
// the provider CLI. Claude context-window variants share their base model's
// capabilities; every other provider and malformed/unknown modifier retains
// exact-match behavior. (Antigravity legacy effort-suffixed slugs use a
// stricter exact-first + supported-level-checked lookup in
// findCatalogModelForThinking so invalid slugs stay fail-closed.)
func modelIDForCapabilityLookup(providerType, model string) string {
	if providerType == "claude" {
		return claudeContextWindowTagRe.ReplaceAllString(model, "")
	}
	return model
}

func isRuntimeSpecificModelID(model string) bool {
	if strings.Contains(model, "/") {
		return true
	}
	return modelHasKnownPrefix(model)
}

func modelHasKnownPrefix(model string) bool {
	return strings.HasPrefix(model, "claude-") ||
		strings.HasPrefix(model, "gpt-") ||
		strings.HasPrefix(model, "gemini-") ||
		strings.HasPrefix(model, "auto-gemini-") ||
		isOpenAIReasoningSeriesID(model)
}

// cachedDiscovery preserves the context-free helper signature used by tests
// while sharing the stale-while-revalidate implementation below.
func cachedDiscovery(key string, fn func() (Catalog, error)) (Catalog, error) {
	return cachedDiscoveryWithContext(context.Background(), key, func(context.Context) (Catalog, error) {
		return fn()
	})
}

// cachedDiscoveryWithContext invokes fn and caches verified catalogs for
// modelCacheTTL, serving stale entries up to modelCacheStaleTTL while
// refreshing at most once in the background. Callers build the key with
// discoveryCacheKey so two runtimes of the same protocol family never share
// one memo entry when they enumerate different binaries.
func cachedDiscoveryWithContext(ctx context.Context, key string, fn func(context.Context) (Catalog, error)) (Catalog, error) {
	if live, _ := ctx.Value(liveModelDiscoveryKey{}).(bool); live {
		return liveDiscovery(ctx, key, fn)
	}
	modelCacheMu.Lock()
	now := modelCacheNow()
	if entry, ok := modelCache[key]; ok {
		if now.Before(entry.freshUntil) {
			out, unavailable, cliLevels := entry.models, entry.unavailable, slices.Clone(entry.cliThinkingLevels)
			modelCacheMu.Unlock()
			return Catalog{Models: out, Unavailable: unavailable, CLIThinkingLevels: cliLevels}, nil
		}
		if now.Before(entry.staleUntil) {
			out, unavailable, cliLevels := entry.models, entry.unavailable, slices.Clone(entry.cliThinkingLevels)
			modelCacheMu.Unlock()
			refreshExpiredModelCache(ctx, key, fn)
			return Catalog{Models: out, Unavailable: unavailable, CLIThinkingLevels: cliLevels}, nil
		}
	}
	started := nextModelDiscoveryLocked()
	modelCacheMu.Unlock()

	catalog, err := fn(ctx)
	if err != nil {
		return Catalog{}, err
	}

	// Don't cache an empty result. Zero models is almost always a transient
	// failure (discovery CLI timeout, not-logged-in, network blip) rather than
	// a runtime that genuinely has no models; caching it would keep the picker
	// blank for the full TTL even after the cause clears. Skipping the cache
	// lets the next request retry immediately. See #3729.
	//
	// A fallback catalog is the same situation wearing a disguise: non-empty,
	// but only because discovery failed and the provider substituted a static
	// list. Caching it would hold the stand-in for the full TTL and stop the
	// next request from retrying, which is exactly the recovery path we want
	// to keep open (MUL-5549).
	if len(catalog.Models) == 0 || catalog.Fallback {
		return catalog, nil
	}

	storeModelCacheEntry(key, started, catalog)
	return catalog, nil
}

// liveDiscovery runs fn without reading the memo, sharing one run among
// concurrent live callers for key, and memoizes a verified result.
func liveDiscovery(ctx context.Context, key string, fn func(context.Context) (Catalog, error)) (Catalog, error) {
	v, err, _ := liveModelDiscovery.Do(key, func() (any, error) {
		modelCacheMu.Lock()
		started := nextModelDiscoveryLocked()
		modelCacheMu.Unlock()
		catalog, err := fn(ctx)
		if err == nil && len(catalog.Models) > 0 && !catalog.Fallback {
			storeModelCacheEntry(key, started, catalog)
		}
		return catalog, err
	})
	if err != nil {
		return Catalog{}, err
	}
	return v.(Catalog), nil
}

func nextModelDiscoveryLocked() uint64 {
	modelDiscoverySeq++
	return modelDiscoverySeq
}

// refreshExpiredModelCache re-runs fn in the background when key's catalog is
// past freshUntil, at most once at a time per key. It is a no-op while the
// catalog is fresh or when nothing was ever discovered. The refresh outlives
// ctx but stops with the daemon (WithModelDiscoveryLifecycle), and a failed
// one leaves the previous catalog in place.
func refreshExpiredModelCache(ctx context.Context, key string, fn func(context.Context) (Catalog, error)) {
	modelCacheMu.Lock()
	entry, ok := modelCache[key]
	if !ok || modelCacheNow().Before(entry.freshUntil) || modelCacheInflight[key] {
		modelCacheMu.Unlock()
		return
	}
	modelCacheInflight[key] = true
	started := nextModelDiscoveryLocked()
	modelCacheMu.Unlock()
	go func() {
		defer func() {
			modelCacheMu.Lock()
			delete(modelCacheInflight, key)
			modelCacheMu.Unlock()
		}()
		refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), modelCacheRefreshTimeout)
		defer cancel()
		lifecycle, _ := ctx.Value(modelDiscoveryLifecycleKey{}).(context.Context)
		if lifecycle != nil {
			stop := context.AfterFunc(lifecycle, cancel)
			defer stop()
		}
		// AfterFunc runs asynchronously. Check the lifecycle itself
		// before starting discovery and accepting its result.
		stopped := func() bool {
			return refreshCtx.Err() != nil || (lifecycle != nil && lifecycle.Err() != nil)
		}
		if stopped() {
			return
		}
		catalog, err := fn(refreshCtx)
		if stopped() || err != nil || len(catalog.Models) == 0 || catalog.Fallback {
			return
		}
		storeModelCacheEntry(key, started, catalog)
	}()
}

// lastDiscoveredCatalog returns the last verified catalog stored under key,
// however old it is, without starting discovery or scheduling a background
// refresh.
func lastDiscoveredCatalog(key string) (Catalog, bool) {
	modelCacheMu.Lock()
	defer modelCacheMu.Unlock()
	entry, ok := modelCache[key]
	if !ok || len(entry.models) == 0 {
		return Catalog{}, false
	}
	return Catalog{
		Models:            entry.models,
		Unavailable:       entry.unavailable,
		CLIThinkingLevels: slices.Clone(entry.cliThinkingLevels),
	}, true
}

// lastDiscoveredModels returns the last verified catalog stored under key,
// however old it is, without starting discovery.
func lastDiscoveredModels(key string) []Model {
	cat, _ := lastDiscoveredCatalog(key)
	return cat.Models
}

// LastDiscoveredAntigravityCatalog returns the last verified Antigravity
// catalog without spawning `agy models` or `agy --help` (and without
// triggering a stale-while-revalidate background refresh) whenever that
// catalog already recognises model. This preserves the #8051 invariant that
// launching a known Antigravity model never starts a pre-launch `agy` probe,
// even after the 15m/30m cache windows elapse.
func LastDiscoveredAntigravityCatalog(runtimeCmd Command, model string) (Catalog, bool) {
	if model == "" {
		return Catalog{}, false
	}
	cat, ok := lastDiscoveredCatalog(discoveryCacheKey("antigravity", runtimeCmd))
	if !ok || antigravityModelError(model, cat.Models) != nil {
		return Catalog{}, false
	}
	return cat, true
}

// SetModelCacheNowForTest overrides the clock used by the model discovery
// cache and returns a restore function. For tests only.
func SetModelCacheNowForTest(fn func() time.Time) func() {
	modelCacheMu.Lock()
	prev := modelCacheNow
	modelCacheNow = fn
	modelCacheMu.Unlock()
	return func() {
		modelCacheMu.Lock()
		modelCacheNow = prev
		modelCacheMu.Unlock()
	}
}

// storeModelCacheEntry memoizes catalog unless the entry already holds the
// result of a run that started later.
func storeModelCacheEntry(key string, started uint64, catalog Catalog) {
	staleTTL := modelCacheStaleTTL
	if staleTTL < modelCacheTTL {
		staleTTL = modelCacheTTL
	}
	modelCacheMu.Lock()
	defer modelCacheMu.Unlock()
	now := modelCacheNow()
	if entry, ok := modelCache[key]; ok && entry.started > started {
		return
	}
	modelCache[key] = modelCacheEntry{
		models:            catalog.Models,
		unavailable:       catalog.Unavailable,
		cliThinkingLevels: slices.Clone(catalog.CLIThinkingLevels),
		freshUntil:        now.Add(modelCacheTTL),
		staleUntil:        now.Add(staleTTL),
		started:           started,
	}
}

// discoveryCacheKey scopes a discovery memo to the binary it enumerated.
// A custom runtime profile (MUL-3284) runs a different executable under a
// built-in protocol family, so a provider-only key would let a built-in
// runtime and a same-family profile runtime on one host serve each other's
// catalog for the TTL — the same mismatch the daemon's path resolution
// fixes, reintroduced at the cache layer (MUL-5789). An empty path keeps
// the bare provider key, which is what a built-in on PATH resolves to.
//
// The key spans the launch prefix too, not just the path: two profiles can
// wrap one binary with different fixed_args — `ccms start q36` and `ccms
// start opus` — and enumerate genuinely different catalogs out of it.
func discoveryCacheKey(providerType string, runtimeCmd Command) string {
	if runtimeCmd.Path == "" && len(runtimeCmd.Prefix) == 0 {
		return providerType
	}
	return providerType + ":" + runtimeCmd.cacheKey()
}

// ── Static catalogs ──

// claudeStaticModels reflects the Claude Code CLI's accepted --model
// values. It only fills the picker when live discovery fails and is never
// validated against (Catalog.Verified), so listing a current model is cheap:
// a CLI too old to know it reports that itself at launch. Add new models
// here; drop entries only once the CLI stops accepting them. Default = Sonnet
// because it's the everyday workhorse (Opus is reserved for advisor-style
// flows).
func claudeStaticModels() []Model {
	return []Model{
		{ID: "claude-opus-5-5", Label: "Claude Opus 5.5", Provider: "anthropic"},
		{ID: "claude-sonnet-5", Label: "Claude Sonnet 5", Provider: "anthropic"},
		{ID: "claude-sonnet-4-6", Label: "Claude Sonnet 4.6", Provider: "anthropic", Default: true},
		{ID: "claude-fable-5-1", Label: "Claude Fable 5.1", Provider: "anthropic"},
		{ID: "claude-fable-5", Label: "Claude Fable 5", Provider: "anthropic"},
		{ID: "claude-opus-5", Label: "Claude Opus 5", Provider: "anthropic"},
		{ID: "claude-opus-4-8", Label: "Claude Opus 4.8", Provider: "anthropic"},
		{ID: "claude-opus-4-7", Label: "Claude Opus 4.7", Provider: "anthropic"},
		{ID: "claude-haiku-4-5-20251001", Label: "Claude Haiku 4.5", Provider: "anthropic"},
		{ID: "claude-opus-4-6", Label: "Claude Opus 4.6", Provider: "anthropic"},
		{ID: "claude-sonnet-4-5", Label: "Claude Sonnet 4.5", Provider: "anthropic"},
	}
}

// codexStaticModels is the fallback for Codex versions older than 0.122.0
// and for failed/malformed live and bundled discovery calls. It lists the
// visible entries of the newest locally verified live catalog — which can run
// ahead of the bundled one (gpt-6.1-sol was live-only on codex-cli 0.159.0,
// gpt-6.1-terra on 0.164.0-alpha.11.1) — plus still-common models from older
// Codex releases.
// Each entry carries its own reasoning catalog so old/offline CLIs retain the
// same model + thinking picker contract as dynamic discovery. Service tiers are
// intentionally NOT guessed here: they are runtime/version/account-sensitive,
// so a discovery failure hides the speed picker. None of this is validated
// against — a saved model, effort, or tier reaches the CLI as-is while this
// list stands in (Catalog.Verified, MUL-7691).
func codexStaticModels() []Model {
	// `Default` here is NOT a user-facing "default model" badge — the picker
	// stopped rendering that (Multica follows the CLI config when the model is
	// unset). It only marks the current flagship (multica#2009). It is
	// deliberately NOT used to validate effort for an empty (follow-CLI-config)
	// model: that config can resolve to any model, so ValidateThinkingLevel
	// fails an empty codex model closed rather than borrowing this entry's
	// catalog (Astra/Sol/Terra advertise `ultra`; Luna does not) — see
	// ValidateThinkingLevel and MUL-4347. Keep exactly one entry flagged.
	standardThinking := func(defaultLevel string, includeMax, includeUltra bool) *ModelThinking {
		levels := []ThinkingLevel{
			{Value: "low", Label: "Low", Description: "Fast responses with lighter reasoning"},
			{Value: "medium", Label: "Medium", Description: "Balances speed and reasoning depth for everyday tasks"},
			{Value: "high", Label: "High", Description: "Greater reasoning depth for complex problems"},
			{Value: "xhigh", Label: "Extra high", Description: "Extra high reasoning depth for complex problems"},
		}
		if includeMax {
			levels = append(levels, ThinkingLevel{Value: "max", Label: "Max", Description: "Maximum reasoning depth for the hardest problems"})
		}
		if includeUltra {
			levels = append(levels, ThinkingLevel{Value: "ultra", Label: "Ultra", Description: "Maximum reasoning with automatic task delegation"})
		}
		return &ModelThinking{DefaultLevel: defaultLevel, SupportedLevels: levels}
	}
	gpt52Thinking := func() *ModelThinking {
		return &ModelThinking{
			DefaultLevel: "medium",
			SupportedLevels: []ThinkingLevel{
				{Value: "low", Label: "Low", Description: "Balances speed with some reasoning; useful for straightforward queries and short explanations"},
				{Value: "medium", Label: "Medium", Description: "Provides a solid balance of reasoning depth and latency for general-purpose tasks"},
				{Value: "high", Label: "High", Description: "Maximizes reasoning depth for complex or ambiguous problems"},
				{Value: "xhigh", Label: "Extra high", Description: "Extra high reasoning for complex problems"},
			},
		}
	}
	return []Model{
		{ID: "gpt-6-astra", Label: "GPT-6 Astra", Provider: "openai", Default: true, Thinking: standardThinking("low", true, true)},
		{ID: "gpt-6.1-sol", Label: "GPT-6.1 Sol", Provider: "openai", Thinking: standardThinking("low", true, true)},
		{ID: "gpt-6.1-terra", Label: "GPT-6.1 Terra", Provider: "openai", Thinking: standardThinking("low", true, true)},
		{ID: "gpt-6-sol", Label: "GPT-6 Sol", Provider: "openai", Thinking: standardThinking("medium", true, true)},
		{ID: "gpt-6-luna", Label: "GPT-6 Luna", Provider: "openai", Thinking: standardThinking("medium", true, false)},
		{ID: "gpt-5.6-sol", Label: "GPT-5.6 Sol", Provider: "openai", Thinking: standardThinking("low", true, true)},
		{ID: "gpt-5.6-terra", Label: "GPT-5.6 Terra", Provider: "openai", Thinking: standardThinking("medium", true, true)},
		{ID: "gpt-5.6-luna", Label: "GPT-5.6 Luna", Provider: "openai", Thinking: standardThinking("medium", true, false)},
		{ID: "gpt-5.5", Label: "GPT-5.5", Provider: "openai", Thinking: standardThinking("medium", false, false)},
		{ID: "gpt-5.4", Label: "GPT-5.4", Provider: "openai", Thinking: standardThinking("medium", false, false)},
		{ID: "gpt-5.4-mini", Label: "GPT-5.4-Mini", Provider: "openai", Thinking: standardThinking("medium", false, false)},
		{ID: "gpt-5.3-codex", Label: "GPT-5.3-Codex", Provider: "openai", Thinking: standardThinking("medium", false, false)},
		{ID: "gpt-5.2", Label: "GPT-5.2", Provider: "openai", Thinking: gpt52Thinking()},
	}
}

// discoverTraecliModels spins up a throwaway `traecli acp serve --yolo` process
// and parses the model catalog traecli returns from session/new (same shape as
// Kiro/Qoder). The official TRAE CLI must be logged in for the catalog to be
// non-empty; on any failure the caller falls back to the manual-entry field.
func discoverTraecliModels(ctx context.Context, runtimeCmd Command) ([]Model, error) {
	return discoverACPModels(ctx, runtimeCmd, acpDiscoveryProvider{
		defaultBin:   "traecli",
		clientName:   "multica-model-discovery",
		tmpdirPrefix: "multica-traecli-discovery-",
		acpArgs:      []string{"acp", "serve", "--yolo"},
	})
}

// discoverMcodeModels spins up a throwaway `mcode acp` process and reads the
// catalog MCode advertises as the `model` config option in session/new. MCode
// dispatches no session/set_model, so the shared probe switches models through
// that config option, and a variant MCode refuses is left out of the catalog.
func discoverMcodeModels(ctx context.Context, runtimeCmd Command) ([]Model, error) {
	models, err := discoverACPModels(ctx, runtimeCmd, acpDiscoveryProvider{
		defaultBin:          "mcode",
		clientName:          "multica-model-discovery",
		tmpdirPrefix:        "multica-mcode-discovery-",
		annotate:            annotateACPThinkingForSessionModel,
		probeModelEffort:    true,
		pruneRejectedModels: true,
		waitForSessionStart: mcodeWaitForSessionStartup,
	})
	// MCode ids are composite (`m:<provider>:<model>:v:<variant>`), so the
	// shared parser's `provider:` prefix read would group every entry under
	// "m". Leave them ungrouped.
	for i := range models {
		models[i].Provider = ""
	}
	return models, err
}

// cursorStaticModels is a minimal fallback used when
// `cursor-agent --list-models` isn't available (binary missing,
// offline, etc). The real catalog is fetched dynamically because
// Cursor's model IDs shift (e.g. `composer-2-fast`,
// `claude-4.6-sonnet-medium`, `gemini-3.1-pro`) and any static
// list we ship goes stale fast.
func cursorStaticModels() []Model {
	return []Model{
		{ID: "auto", Label: "Auto", Provider: "cursor", Default: true},
	}
}

// copilotStaticModels — fallback used when GitHub Copilot CLI is
// missing on PATH or the user hasn't logged in. Normal operation
// goes through discoverCopilotModels(), which speaks ACP to the
// CLI and gets the live catalog (including which IDs the user's
// account actually has access to). This list is just a safety net
// so the UI dropdown still has reasonable options when the live
// query fails.
//
// Source: https://docs.github.com/en/copilot/reference/ai-models/supported-models
// IDs use the dotted form `copilot --model <id>` actually accepts.
func copilotStaticModels() []Model {
	return []Model{
		// OpenAI
		{ID: "gpt-5.5", Label: "GPT-5.5", Provider: "openai"},
		{ID: "gpt-5.4", Label: "GPT-5.4", Provider: "openai"},
		{ID: "gpt-5.4-mini", Label: "GPT-5.4 mini", Provider: "openai"},
		{ID: "gpt-5.3-codex", Label: "GPT-5.3-Codex", Provider: "openai"},
		{ID: "gpt-5.2-codex", Label: "GPT-5.2-Codex", Provider: "openai"},
		{ID: "gpt-5.2", Label: "GPT-5.2", Provider: "openai"},
		{ID: "gpt-5-mini", Label: "GPT-5 mini", Provider: "openai"},
		{ID: "gpt-4.1", Label: "GPT-4.1", Provider: "openai"},
		// Anthropic
		{ID: "claude-opus-4.7", Label: "Claude Opus 4.7", Provider: "anthropic"},
		{ID: "claude-sonnet-4.6", Label: "Claude Sonnet 4.6", Provider: "anthropic"},
		{ID: "claude-sonnet-4.5", Label: "Claude Sonnet 4.5", Provider: "anthropic"},
		{ID: "claude-haiku-4.5", Label: "Claude Haiku 4.5", Provider: "anthropic"},
	}
}

// inferCopilotProvider tags Copilot model IDs with a vendor name so
// the UI can group them. The Copilot CLI's ACP `availableModels`
// payload exposes only `modelId`/`name`; the vendor is implicit in
// the prefix. Returning "" leaves the entry ungrouped, which
// matches what other ACP discovery paths (hermes/kimi) do for
// non-prefixed IDs.
//
// The OpenAI reasoning series (`o1`, `o3`, `o3-mini`, `o4-mini`,
// future `o5`/`o6`/…) is matched by the generic `o<digit>…`
// pattern so we don't have to chase every new generation.
func inferCopilotProvider(modelID string) string {
	switch {
	case strings.HasPrefix(modelID, "gpt-") || isOpenAIReasoningSeriesID(modelID):
		return "openai"
	case strings.HasPrefix(modelID, "claude-"):
		return "anthropic"
	case strings.HasPrefix(modelID, "gemini-"):
		return "google"
	case strings.HasPrefix(modelID, "grok-"):
		return "xai"
	default:
		return ""
	}
}

// isOpenAIReasoningSeriesID matches IDs in OpenAI's `o`-prefixed
// reasoning family: lowercase `o` followed by at least one digit
// and then either end-of-string or a `-` separator (e.g. `o3`,
// `o3-mini`, `o4-mini-high`). Avoids false positives like
// `opus-…` or random IDs that happen to start with `o`.
func isOpenAIReasoningSeriesID(id string) bool {
	if len(id) < 2 || id[0] != 'o' {
		return false
	}
	i := 1
	for i < len(id) && id[i] >= '0' && id[i] <= '9' {
		i++
	}
	if i == 1 {
		return false
	}
	return i == len(id) || id[i] == '-'
}

// ── Dynamic discovery ──

// discoverOpenCodeModels reads model metadata using the installed CLI's contract:
// the model API on 2.x, and verbose model rows on 1.x. Plain IDs remain a
// fallback when metadata discovery fails; no reasoning levels are invented.
func discoverOpenCodeModels(ctx context.Context, runtimeCmd Command) (Catalog, error) {
	// Newer opencode (1.15+) syncs its hosted free-model catalog over the
	// network on `opencode models`, which can take ~6s; the previous 5s cap
	// timed out and returned an empty list, so the runtime showed online but
	// the model picker was empty. See multica-ai/multica#3627.
	return discoverOpenCodeModelsWithin(ctx, runtimeCmd, 15*time.Second)
}

func discoverOpenCodeModelsWithin(ctx context.Context, runtimeCmd Command, attemptTimeout time.Duration) (Catalog, error) {
	if runtimeCmd.Path == "" {
		runtimeCmd.Path = "opencode"
	}
	if _, err := exec.LookPath(runtimeCmd.Path); err != nil {
		return Catalog{Models: []Model{}}, nil
	}
	metadataCtx, cancelMetadata := context.WithTimeout(ctx, attemptTimeout)
	version, _ := detectCLIVersion(metadataCtx, runtimeCmd)
	parsed, versionErr := parseSemver(version)
	usesV2 := versionErr == nil && parsed.Major >= 2
	var models []Model
	var metadataIncomplete bool
	if usesV2 {
		models, metadataIncomplete = discoverOpenCodeV2Models(metadataCtx, runtimeCmd)
	} else {
		cmd := runtimeCmd.exec(metadataCtx, "models", "--verbose")
		hideAgentWindow(cmd)
		// A stale config can produce a non-zero exit with a usable catalog.
		out, _ := outputOwned(cmd, runtimeCmd.logger)
		models = parseOpenCodeModels(string(out))
	}
	metadataTimedOut := metadataCtx.Err() == context.DeadlineExceeded
	cancelMetadata()
	if len(models) > 0 {
		return Catalog{Models: models, Fallback: metadataIncomplete}, nil
	}

	// A timed-out metadata probe must not expire the plain listing.
	fallbackCtx, cancelFallback := context.WithTimeout(ctx, attemptTimeout)
	defer cancelFallback()
	args := []string{"models"}
	if usesV2 && !parsed.lessThan(openCodeColdCatalogVersion) {
		server, standalone := opencodeConnectionFromArgs(runtimeCmd.Prefix)
		if server == "" && !standalone {
			args = append(args, "--standalone")
		}
	}
	cmd := runtimeCmd.exec(fallbackCtx, args...)
	hideAgentWindow(cmd)
	out, err := outputOwned(cmd, runtimeCmd.logger)
	models = parseOpenCodeModels(string(out))
	if len(models) == 0 {
		// A failed or timed-out listing knows nothing about the catalog. Report
		// it as a failure so callers keep the last list instead of clearing it.
		if err != nil {
			return Catalog{}, fmt.Errorf("opencode %s: %w", strings.Join(args, " "), err)
		}
		return Catalog{Models: []Model{}, Fallback: metadataIncomplete}, nil
	}
	// V2's plain listing contains IDs only. It can't validate saved variants
	// or replace an existing complete catalog, even if the API failed quickly.
	return Catalog{Models: models, Fallback: usesV2 || metadataTimedOut}, nil
}

// OpenCode 2.x GET /api/model returns Location.response(Model.Info[]): an
// envelope, with variants represented as an array of {id, settings, body, ...}.
// Unlike 1.x, there is no reasoning boolean or advertised default variant.
func parseOpenCodeV2Models(output []byte) []Model {
	var response struct {
		Data []struct {
			ID         string `json:"id"`
			ProviderID string `json:"providerID"`
			Variants   []struct {
				ID string `json:"id"`
			} `json:"variants"`
		} `json:"data"`
	}
	if err := json.Unmarshal(output, &response); err != nil || response.Data == nil {
		return nil
	}
	models := make([]Model, 0, len(response.Data))
	seen := make(map[string]bool)
	for _, entry := range response.Data {
		if entry.ID == "" || entry.ProviderID == "" {
			continue
		}
		id := entry.ProviderID + "/" + entry.ID
		if seen[id] {
			continue
		}
		seen[id] = true
		model := Model{ID: id, Label: id, Provider: entry.ProviderID}
		variants := make(map[string]opencodeModelVariant, len(entry.Variants))
		for _, variant := range entry.Variants {
			variants[variant.ID] = opencodeModelVariant{}
		}
		if levels := openCodeThinkingLevelsFromVariants(variants); len(levels) > 0 {
			model.Thinking = &ModelThinking{SupportedLevels: levels}
		}
		models = append(models, model)
	}
	return models
}

// parseOpenCodeModels accepts the `opencode models` text output and
// extracts IDs. Non-verbose output is one `provider/model` row per line.
// Verbose output appends a pretty-printed JSON object after each ID; when
// that object contains `variants`, each enabled variant becomes a thinking
// level that the backend later passes through `opencode run --variant`.
func parseOpenCodeModels(output string) []Model {
	lines := strings.Split(output, "\n")
	var models []Model
	indexByID := map[string]int{}
	for i := 0; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if line == "" {
			continue
		}
		id := parseOpenCodeModelIDLine(line)
		if id == "" {
			continue
		}
		idx, seen := indexByID[id]
		if !seen {
			provider := ""
			if slash := strings.Index(id, "/"); slash > 0 {
				provider = id[:slash]
			}
			idx = len(models)
			indexByID[id] = idx
			models = append(models, Model{ID: id, Label: id, Provider: provider})
		}

		next := i + 1
		for next < len(lines) && strings.TrimSpace(lines[next]) == "" {
			next++
		}
		if next >= len(lines) || !strings.HasPrefix(strings.TrimSpace(lines[next]), "{") {
			continue
		}
		raw, resumeAt := collectOpenCodeModelJSON(lines, next)
		if json.Valid(raw) {
			annotateOpenCodeModelMetadata(&models[idx], raw)
		}
		i = resumeAt - 1
	}
	return models
}

func parseOpenCodeModelIDLine(line string) string {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return ""
	}
	id := fields[0]
	if strings.HasPrefix(id, `"`) || strings.HasPrefix(id, "{") || strings.HasPrefix(id, "[") {
		return ""
	}
	if !strings.Contains(id, "/") {
		return ""
	}
	// Skip header rows such as PROVIDER/MODEL.
	if id == strings.ToUpper(id) {
		return ""
	}
	return id
}

func collectOpenCodeModelJSON(lines []string, start int) ([]byte, int) {
	var b strings.Builder
	for i := start; i < len(lines); i++ {
		line := strings.TrimSpace(lines[i])
		if i > start && parseOpenCodeModelIDLine(line) != "" {
			return []byte(b.String()), i
		}
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(lines[i])
		if json.Valid([]byte(b.String())) {
			return []byte(b.String()), i + 1
		}
	}
	return []byte(b.String()), len(lines)
}

type opencodeModelMetadata struct {
	Reasoning bool                            `json:"reasoning"`
	Variants  map[string]opencodeModelVariant `json:"variants"`
}

type opencodeModelVariant struct {
	Disabled        bool            `json:"disabled"`
	ReasoningEffort string          `json:"reasoningEffort"`
	Thinking        json.RawMessage `json:"thinking"`
}

var opencodeVariantLabel = map[string]string{
	"none":    "None",
	"minimal": "Minimal",
	"low":     "Low",
	"medium":  "Medium",
	"high":    "High",
	"xhigh":   "Extra high",
	"max":     "Max",
}

var opencodeVariantOrder = map[string]int{
	"none":    0,
	"minimal": 1,
	"low":     2,
	"medium":  3,
	"high":    4,
	"xhigh":   5,
	"max":     6,
}

func annotateOpenCodeModelMetadata(model *Model, raw []byte) {
	var meta opencodeModelMetadata
	if err := json.Unmarshal(raw, &meta); err != nil {
		return
	}
	if !meta.Reasoning && !openCodeVariantsLookReasoning(meta.Variants) {
		return
	}
	levels := openCodeThinkingLevelsFromVariants(meta.Variants)
	if len(levels) == 0 {
		return
	}
	model.Thinking = &ModelThinking{SupportedLevels: levels}
}

func openCodeVariantsLookReasoning(variants map[string]opencodeModelVariant) bool {
	for name, variant := range variants {
		if _, known := opencodeVariantOrder[name]; known {
			return true
		}
		if variant.ReasoningEffort != "" || len(variant.Thinking) > 0 {
			return true
		}
	}
	return false
}

func openCodeThinkingLevelsFromVariants(variants map[string]opencodeModelVariant) []ThinkingLevel {
	if len(variants) == 0 {
		return nil
	}
	values := make([]string, 0, len(variants))
	for value, variant := range variants {
		if value == "" || variant.Disabled {
			continue
		}
		values = append(values, value)
	}
	sort.Slice(values, func(i, j int) bool {
		left, leftKnown := opencodeVariantOrder[values[i]]
		right, rightKnown := opencodeVariantOrder[values[j]]
		if leftKnown && rightKnown {
			return left < right
		}
		if leftKnown != rightKnown {
			return leftKnown
		}
		return values[i] < values[j]
	})
	levels := make([]ThinkingLevel, 0, len(values))
	for _, value := range values {
		label, ok := opencodeVariantLabel[value]
		if !ok {
			label = strings.Title(strings.ReplaceAll(value, "-", " ")) //nolint:staticcheck
		}
		levels = append(levels, ThinkingLevel{Value: value, Label: label})
	}
	return levels
}

var piThinkingLevelLabels = map[string]string{
	"off":     "Off",
	"minimal": "Minimal",
	"low":     "Low",
	"medium":  "Medium",
	"high":    "High",
	"xhigh":   "Extra high",
	"max":     "Max",
}

var piThinkingLevelOrder = []string{"off", "minimal", "low", "medium", "high", "xhigh", "max"}

// Keep Pi discovery within the established 15-second window while reserving a
// real opportunity for the compatibility fallback when RPC hangs.
const (
	piRPCDiscoveryTimeout   = 7 * time.Second
	piTableDiscoveryTimeout = 8 * time.Second
)

type piRPCModel struct {
	ID               string             `json:"id"`
	Name             string             `json:"name"`
	Provider         string             `json:"provider"`
	Reasoning        bool               `json:"reasoning"`
	ThinkingLevelMap map[string]*string `json:"thinkingLevelMap"`
}

type piRPCState struct {
	Model         *piRPCModel `json:"model"`
	ThinkingLevel string      `json:"thinkingLevel"`
}

type piRPCResponse struct {
	ID      string          `json:"id"`
	Type    string          `json:"type"`
	Command string          `json:"command"`
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
}

// discoverPiModels asks Pi's RPC API for its machine-readable model catalog.
// The RPC model objects carry the exact per-model reasoning metadata that the
// human-readable `--list-models` table reduces to a yes/no column. Older Pi
// versions and pi-family forks may not implement RPC, so discovery falls back
// to the existing table parser without advertising a guessed thinking catalog.
func discoverPiModels(ctx context.Context, runtimeCmd Command) ([]Model, error) {
	return discoverPiModelsWithin(ctx, runtimeCmd, piRPCDiscoveryTimeout, piTableDiscoveryTimeout)
}

func discoverPiModelsWithin(ctx context.Context, runtimeCmd Command, rpcTimeout, tableTimeout time.Duration) ([]Model, error) {
	if runtimeCmd.Path == "" {
		runtimeCmd.Path = "pi"
	}
	lookedUp, err := exec.LookPath(runtimeCmd.Path)
	if err != nil {
		return nil, fmt.Errorf("pi model discovery: %w", err)
	}
	// Split the established 15-second discovery budget so an RPC surface that
	// accepts the mode but never answers cannot starve the compatibility table
	// fallback. Both phase contexts still inherit caller cancellation.
	rpcCtx, rpcCancel := context.WithTimeout(ctx, rpcTimeout)
	models, ok := discoverPiModelsRPC(rpcCtx, runtimeCmd, lookedUp)
	rpcCancel()
	if ok {
		return models, nil
	}

	tableCtx, tableCancel := context.WithTimeout(ctx, tableTimeout)
	defer tableCancel()
	return discoverPiModelsTable(tableCtx, runtimeCmd)
}

// discoverPiModelsRPC starts a short-lived Pi RPC session and requests both
// the available models and current state. The state identifies the model Pi
// will choose when Multica omits --model; its thinking level is the runtime's
// effective default for that selected model.
func discoverPiModelsRPC(ctx context.Context, runtimeCmd Command, lookedUp string) ([]Model, bool) {
	runtimeCmd.Path = lookedUp
	probeCmd, cleanup, err := runtimeCmd.withProbeDirectory()
	if err != nil {
		return nil, false
	}
	defer cleanup()
	runtimeCmd = probeCmd
	args := []string{
		"--mode", "rpc",
		"--no-session",
		// Extensions stay enabled because Pi extensions can register providers
		// and models; disabling them would make RPC discovery disagree with the
		// catalog used by real task execution.
		"--no-skills",
		"--no-prompt-templates",
		"--no-context-files",
	}
	cmd, _, _ := runtimeCmd.execVia(ctx, choosePiInvocation, runtimeCmd.Path, args, slog.Default())
	hideAgentWindow(cmd)
	cmd.WaitDelay = time.Second
	cmd.Stderr = io.Discard

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, false
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, false
	}
	if err := startOwnedProcessTree(cmd, runtimeCmd.logger); err != nil {
		_ = stdin.Close()
		return nil, false
	}
	defer releaseProcessGroup(cmd)

	encoder := json.NewEncoder(stdin)
	requests := []map[string]string{
		{"id": "multica-state", "type": "get_state"},
		{"id": "multica-models", "type": "get_available_models"},
	}
	for _, request := range requests {
		if err := encoder.Encode(request); err != nil {
			_ = stdin.Close()
			_ = waitOwnedProcessLeader(cmd)
			return nil, false
		}
	}

	var (
		rawModels  []piRPCModel
		state      piRPCState
		modelsDone bool
		stateDone  bool
	)
	scanner := newAgentStreamScanner(stdout)
	for scanner.Scan() {
		var response piRPCResponse
		if err := json.Unmarshal(scanner.Bytes(), &response); err != nil || response.Type != "response" {
			continue
		}
		switch {
		case response.ID == "multica-state" || response.Command == "get_state":
			stateDone = true
			if response.Success {
				_ = json.Unmarshal(response.Data, &state)
			}
		case response.ID == "multica-models" || response.Command == "get_available_models":
			modelsDone = true
			if response.Success {
				var payload struct {
					Models []piRPCModel `json:"models"`
				}
				if err := json.Unmarshal(response.Data, &payload); err == nil {
					rawModels = payload.Models
				}
			}
		}
		if modelsDone && stateDone {
			break
		}
	}

	// Pi's RPC loop waits for more commands while stdin remains open. EOF ends
	// the throwaway session cleanly; the context remains a safety net for an
	// older/forked CLI that ignores EOF or never completes both responses.
	_ = stdin.Close()
	_, _ = io.Copy(io.Discard, stdout)
	if err := waitOwnedProcessLeader(cmd); err != nil && ctx.Err() == nil {
		return nil, false
	}
	if !modelsDone || len(rawModels) == 0 {
		return nil, false
	}
	return piModelsFromRPC(rawModels, state), true
}

func piModelsFromRPC(rawModels []piRPCModel, state piRPCState) []Model {
	defaultID := ""
	if state.Model != nil && state.Model.Provider != "" && state.Model.ID != "" {
		defaultID = state.Model.Provider + "/" + state.Model.ID
	}

	models := make([]Model, 0, len(rawModels))
	seen := make(map[string]bool, len(rawModels))
	for _, raw := range rawModels {
		provider := strings.TrimSpace(raw.Provider)
		modelID := strings.TrimSpace(raw.ID)
		if provider == "" || modelID == "" {
			continue
		}
		id := provider + "/" + modelID
		if seen[id] {
			continue
		}
		seen[id] = true

		model := Model{
			ID:       id,
			Label:    id,
			Provider: provider,
			Default:  id == defaultID,
			Thinking: piThinkingFromRPCModel(raw),
		}
		if model.Default && model.Thinking != nil && piThinkingSupports(model.Thinking, state.ThinkingLevel) {
			model.Thinking.DefaultLevel = state.ThinkingLevel
		}
		models = append(models, model)
	}
	return models
}

// piThinkingFromRPCModel follows Pi's getSupportedThinkingLevels(model) for
// reasoning-capable models: off..high are available unless explicitly mapped
// to null; xhigh/max require an explicit non-null mapping. Pi reports only
// "off" for reasoning=false; Multica intentionally hides that no-op picker.
func piThinkingFromRPCModel(model piRPCModel) *ModelThinking {
	if !model.Reasoning {
		return nil
	}
	levels := make([]ThinkingLevel, 0, len(piThinkingLevelOrder))
	for _, value := range piThinkingLevelOrder {
		mapped, present := model.ThinkingLevelMap[value]
		if present && mapped == nil {
			continue
		}
		if (value == "xhigh" || value == "max") && !present {
			continue
		}
		levels = append(levels, ThinkingLevel{Value: value, Label: piThinkingLevelLabels[value]})
	}
	if len(levels) == 0 {
		return nil
	}
	return &ModelThinking{SupportedLevels: levels}
}

func piThinkingSupports(thinking *ModelThinking, value string) bool {
	if thinking == nil || value == "" {
		return false
	}
	for _, level := range thinking.SupportedLevels {
		if level.Value == value {
			return true
		}
	}
	return false
}

// discoverPiModelsTable runs the legacy human-readable catalog command.
// Older pi versions print the list to stderr; newer versions use stdout. We
// capture both and parse whichever is non-empty. The fallback intentionally
// leaves Thinking nil because the table exposes only a yes/no capability bit.
func discoverPiModelsTable(ctx context.Context, runtimeCmd Command) ([]Model, error) {
	probeCmd, cleanup, err := runtimeCmd.withProbeDirectory()
	if err != nil {
		return nil, fmt.Errorf("pi model discovery: %w", err)
	}
	defer cleanup()
	runtimeCmd = probeCmd
	// Newer pi fetches its catalog from each configured provider over the
	// network, so discovery time scales with provider count — a multi-provider
	// setup measured ~4.6-4.8s, right at the old 5s cap. When jitter pushed it
	// over, the daemon killed the command before it printed anything and the
	// model picker came back empty while the runtime stayed online. 15s matches
	// the opencode discovery cap (see #3729, same class as #3627).
	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := runtimeCmd.exec(runCtx, "--list-models")
	hideAgentWindow(cmd)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdout, err := outputOwned(cmd, runtimeCmd.logger)

	text := string(stdout)
	if strings.TrimSpace(text) == "" {
		text = stderr.String()
	}
	models := parsePiModels(text)
	if len(models) == 0 && err != nil {
		return nil, fmt.Errorf("pi model discovery: RPC probe failed; --list-models: %w: %s", err, strings.TrimSpace(text))
	}
	return models, nil
}

// parsePiModels accepts the `pi --list-models` output. Pi historically
// emitted `provider:model` per line and now emits a multi-column table
// (`provider  model  context …`); both shapes are normalized to
// `provider/model` to match opencode/UI conventions. The case-insensitive
// `provider` token in column 0 is treated as the table header and skipped.
func parsePiModels(output string) []Model {
	scanner := bufio.NewScanner(strings.NewReader(output))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var models []Model
	seen := map[string]bool{}
	tableColumns := 0
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		// pi interleaves human-readable diagnostics with the catalog when an
		// agent config references stale patterns — e.g.
		//   Warning: No models match pattern "opencode-go/mimo-v2-omni"
		// Skip them before field-splitting; otherwise prose tokens are coined
		// into bogus models like `No/models` or `Warning/`. See #3729.
		if isPiDiscoveryNoise(line) {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		first := fields[0]
		if len(fields) >= 3 && strings.EqualFold(first, "provider") && strings.EqualFold(fields[1], "model") {
			tableColumns = len(fields)
			continue
		}
		var id string
		if len(fields) == 1 && strings.ContainsAny(first, ":/") {
			// The first delimiter separates the provider. Legacy model IDs
			// can contain slashes (provider:org/model), while later colons in
			// provider/model:version belong to the model and stay unchanged.
			id = first
			colon, slash := strings.IndexByte(first, ':'), strings.IndexByte(first, '/')
			if colon >= 0 && (slash < 0 || colon < slash) {
				id = strings.Replace(first, ":", "/", 1)
			}
		} else if tableColumns >= 3 && len(fields) == tableColumns && piModelContextPattern.MatchString(fields[2]) {
			id = first + "/" + fields[1]
		} else {
			continue
		}
		// A real id has a non-empty provider and model on both sides of the
		// slash. Drop anything that doesn't (e.g. a stray `something:` token),
		// a cheap structural backstop on top of the diagnostic filter above.
		if slash := strings.Index(id, "/"); slash <= 0 || slash == len(id)-1 {
			continue
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		provider := ""
		if i := strings.Index(id, "/"); i > 0 {
			provider = id[:i]
		}
		models = append(models, Model{ID: id, Label: id, Provider: provider})
	}
	return models
}

// The table's context window is numeric, optionally abbreviated (128K, 1M).
// Requiring its structure as well as the header keeps wrapper prose out even
// when it appears between real catalog rows. Custom provider IDs stay valid.
var piModelContextPattern = regexp.MustCompile(`(?i)^\d+(?:\.\d+)?[kmg]?$`)

// isPiDiscoveryNoise reports whether a `pi --list-models` line is a diagnostic
// message rather than a catalog row. pi prints these alongside the table when
// an agent config references stale provider/model patterns, e.g.
//
//	Warning: No models match pattern "opencode-go/mimo-v2-omni"
//
// The `Warning:` prefix is not guaranteed across versions, so the unmatched-
// pattern message is also matched on its own. These are prose, not
// `provider model` rows; without skipping them the field splitter coins bogus
// models like `No/models`. See #3729.
//
// A pi-family custom runtime profile (MUL-3284) can point at a fork that has
// no `--list-models` at all. Those exit non-zero printing usage text —
//
//	Error: unknown flag: --list-models
//	Run `omp --help` for available flags.
//
// — and the second line has no diagnostic prefix, so it used to be coined into
// a `Run/`omp` model. Usage hints are matched on their own markers (backtick-
// quoted commands, `--help`, `usage:`, unknown flag/command) so the picker
// comes back empty and the UI falls back to manual entry instead of offering
// garbage IDs. Deliberately narrow: catalog rows are `provider/model` or
// `provider model …` tokens, none of which carry these markers. The parse-on-
// non-zero-exit behaviour from #3729 is untouched — older pi really does print
// its catalog to stderr while exiting non-zero. See #4482.
func isPiDiscoveryNoise(line string) bool {
	lower := strings.ToLower(line)
	if strings.Contains(lower, "no models match pattern") {
		return true
	}
	if strings.HasPrefix(lower, "warning:") ||
		strings.HasPrefix(lower, "error:") ||
		strings.HasPrefix(lower, "info:") {
		return true
	}
	return strings.Contains(line, "`") ||
		strings.Contains(lower, "--help") ||
		strings.Contains(lower, "usage:") ||
		strings.Contains(lower, "unknown flag") ||
		strings.Contains(lower, "unknown command")
}

// discoverOmpModels runs `omp models --json` and parses the JSON catalog.
// omp (oh-my-pi) rejects `--list-models` — a pi flag it never adopted, and it
// exits non-zero on it — so its native discovery is `omp models --json`, which
// prints a `{"models":[...]}` object; parseOmpModels documents the entry shape.
// An empty catalog (an omp with no provider credentials configured prints
// `{"models":[]}`) or a non-zero exit (binary missing, omp too old) falls back
// to an empty list so the UI degrades to manual entry instead of erroring.
func discoverOmpModels(ctx context.Context, runtimeCmd Command) ([]Model, error) {
	if runtimeCmd.Path == "" {
		runtimeCmd.Path = "omp"
	}
	if _, err := exec.LookPath(runtimeCmd.Path); err != nil {
		return nil, fmt.Errorf("omp model discovery: %w", err)
	}
	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := runtimeCmd.exec(runCtx, "models", "--json")
	hideAgentWindow(cmd)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	stdout, err := outputOwned(cmd, runtimeCmd.logger)
	if err != nil {
		return nil, fmt.Errorf("omp models --json: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return parseOmpModels(stdout)
}

// parseOmpModels parses the JSON output from `omp models --json`. omp emits
// an object wrapper with a `models` array — NOT a bare top-level array:
//
//	{"models":[{"provider":"anthropic","id":"claude-sonnet-5","selector":"anthropic/claude-sonnet-5","name":"Claude Sonnet 5",...}]}
//
// The persistable Model.ID is the selector (provider/id), matching the
// convention parsePiModels uses: buildPiArgs hands Model.ID to --model whole.
// Using the bare id would let omp's internal provider priority ranking pick a
// different backend for the same model id. Provider is kept for UI grouping.
// The dedup key is the selector when present, falling back to provider/id.
// Model.Thinking comes from the entry's `reasoning`/`thinking` fields — see
// ompThinkingFromCatalogEntry for omp's own rules about what those mean.
func parseOmpModels(data []byte) ([]Model, error) {
	var wrapper struct {
		Models []struct {
			ID        string          `json:"id"`
			Provider  string          `json:"provider"`
			Selector  string          `json:"selector"`
			Name      string          `json:"name"`
			Reasoning bool            `json:"reasoning"`
			Thinking  json.RawMessage `json:"thinking"`
		} `json:"models"`
	}
	if err := json.Unmarshal(data, &wrapper); err != nil {
		return []Model{}, nil
	}
	var models []Model
	seen := map[string]bool{}
	for _, e := range wrapper.Models {
		bareID := strings.TrimSpace(e.ID)
		if bareID == "" {
			continue
		}
		provider := strings.TrimSpace(e.Provider)
		// Model.ID is the qualified selector (provider/id) so buildPiArgs
		// forwards a selector omp can resolve unambiguously. When selector is
		// absent, fall back to provider/id; when provider is also absent, the
		// bare id is the only form available.
		selector := strings.TrimSpace(e.Selector)
		if selector == "" {
			if provider != "" {
				selector = provider + "/" + bareID
			} else {
				selector = bareID
			}
		}
		if seen[selector] {
			continue
		}
		seen[selector] = true
		label := strings.TrimSpace(e.Name)
		if label == "" {
			label = selector
		}
		models = append(models, Model{
			ID:       selector,
			Label:    label,
			Provider: provider,
			Thinking: ompThinkingFromCatalogEntry(e.Reasoning, e.Thinking),
		})
	}
	return models, nil
}

// ompThinkingFromCatalogEntry maps one `omp models --json` entry's reasoning
// metadata onto Multica's per-model effort catalog.
//
// The rules are omp's own, verified against can1357/oh-my-pi v18.2.0:
//
//   - `models --json` emits `thinking` as a concrete effort array or `null`,
//     never an object — see ModelJson/toModelJson in cli/models-cli.ts.
//   - omp's Effort vocabulary is minimal|low|medium|high|xhigh|max. `off` is
//     NOT an effort and so never appears in that array (catalog/src/effort.ts).
//   - `reasoning: true` with `thinking: null` means "reasons, but exposes no
//     controllable effort dial": getSupportedEfforts documents that exact case.
//     Inferring efforts there would offer levels omp then clamps away, which is
//     the silent mismatch MUL-7412 exists to remove.
//   - `off` is honoured for any model whatever its effort array, because
//     resolveThinkingLevelForModel returns it before clamping runs
//     (coding-agent/src/thinking.ts).
//
// So a reasoning model gets `off` plus exactly the efforts the catalog
// advertised, and nothing inferred. A non-reasoning model gets no picker at
// all, matching how Multica hides pi's inert `off`-only control.
//
// `auto` is deliberately excluded: omp keeps AUTO_THINKING as a session-level
// sentinel that is explicitly never an Effort or ThinkingLevel and is resolved
// per turn, so it is not a per-model capability, and providerThinkingEnums
// rejects it (MUL-7412).
func ompThinkingFromCatalogEntry(reasoning bool, raw json.RawMessage) *ModelThinking {
	if !reasoning {
		return nil
	}
	// `off` is always available; the catalog only ever adds efforts on top.
	advertised := map[string]bool{"off": true}
	for _, effort := range parseOmpEfforts(raw) {
		advertised[strings.TrimSpace(effort)] = true
	}
	levels := make([]ThinkingLevel, 0, len(piThinkingLevelOrder))
	for _, value := range piThinkingLevelOrder {
		if advertised[value] {
			levels = append(levels, ThinkingLevel{Value: value, Label: piThinkingLevelLabels[value]})
		}
	}
	return &ModelThinking{SupportedLevels: levels}
}

// parseOmpEfforts reads the effort array out of a catalog entry's `thinking`
// field. An absent field, `null`, and any shape that is not an array of strings
// all yield no efforts: a payload we cannot read is not evidence that the model
// supports anything.
func parseOmpEfforts(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var efforts []string
	if err := json.Unmarshal(raw, &efforts); err != nil {
		return nil
	}
	return efforts
}

// discoverHermesModels spins up a throwaway `hermes acp` process,
// drives just enough of the protocol to receive the model list
// advertised in the `session/new` response, and shuts it down. The
// list and the `current` flag both come from hermes' own
// `_build_model_state` so whatever ~/.hermes/config.yaml resolves
// to at runtime is exactly what the UI shows.
//
// Failures propagate. Hermes has no static catalog to degrade to, so the
// empty-list behaviour the other legacy providers keep would report a
// successful discovery that found nothing — and the picker renders that as an
// authoritative empty dropdown with no error and no hint, which is the one
// outcome packages/core/runtimes/models.ts explicitly refuses to produce
// (MUL-6606). An error instead puts the picker in its discovery-failed state,
// which still offers the creatable manual-entry input, and carries the reason
// Hermes gave for why it found nothing.
//
// Contrast grok (strictErrors with a static fallback) and codebuddy: those
// substitute a baked-in list and only slog.Debug the reason, because a
// stand-in catalog is better than nothing there. Here there is no stand-in.
func discoverHermesModels(ctx context.Context, runtimeCmd Command) ([]Model, error) {
	models, err := discoverACPModels(ctx, runtimeCmd, acpDiscoveryProvider{
		defaultBin:   "hermes",
		clientName:   "multica-model-discovery",
		extraEnv:     []string{"HERMES_YOLO_MODE=1"},
		tmpdirPrefix: "multica-hermes-discovery-",
		strictErrors: true,
		timeout:      hermesDiscoveryTimeout,
		// Session options describe only the current model; probe other models
		// individually rather than sharing an effort catalog across providers.
		annotate:         annotateACPThinkingForSessionModel,
		probeModelEffort: true,
	})
	if err != nil {
		return models, annotateHermesDiscoveryUnconfigured(err)
	}
	return models, nil
}

// hermesDiscoveryUnconfiguredHint explains a "no LLM provider configured"
// failure raised by MODEL DISCOVERY, which is a different story from the same
// message raised by a task.
//
// Hermes' own remedy ("run `hermes model`") assumes the shell the user is
// standing in. Discovery does not run there: it is a `hermes acp` child of the
// daemon, and the daemon is frequently GUI-launched, in which case its
// environment never saw the user's shell rc. agents_probe.go's login-shell
// fallback does not close that gap — it resolves the binary's PATH and nothing
// else — so a provider whose credentials live in an exported variable or in
// gcloud/ADC state (GH: Vertex AI) resolves for the user and not for the
// daemon.
//
// Deliberately NOT the task path's hint (annotateHermesProviderUnconfigured in
// the daemon): that one is about a per-task HERMES_HOME overlay, and discovery
// builds no overlay. Sending someone to set HERMES_HOME in an agent's
// custom_env would be actively wrong here — discovery is per-runtime and never
// reads any agent's custom_env, so that edit cannot put a single model in this
// picker.
//
// Fixed prose, no interpolation, for the same reason the task hint is: this
// text is error copy, and nothing user-controlled belongs in a string other
// code may match on.
const hermesDiscoveryUnconfiguredHint = " [multica] this is what hermes reported to the daemon, " +
	"which runs `hermes acp` with its OWN environment — not your login shell. " +
	"Credentials exported only from a shell rc file are invisible to it. " +
	"Reproduce with `env -i HOME=\"$HOME\" PATH=\"$PATH\" hermes model`: if that fails while a plain " +
	"`hermes model` succeeds, restart the daemon from a shell that already has those variables. " +
	"Setting HERMES_HOME or custom_env on an agent will not populate this picker — " +
	"model discovery is per-runtime and reads neither."

// annotateHermesDiscoveryUnconfigured appends the hint above when, and only
// when, the discovery failure is Hermes resolving no provider at all. Every
// other failure (binary missing, handshake timeout, a rejected credential)
// passes through untouched — the environment story would misdirect there, and
// a rejected credential in particular means the config WAS found.
func annotateHermesDiscoveryUnconfigured(err error) error {
	if err == nil || !taskfailure.ProviderUnconfigured(err.Error()) {
		return err
	}
	return fmt.Errorf("%w%s", err, hermesDiscoveryUnconfiguredHint)
}

// discoverKimiModels combines Kimi's ACP model catalog with the structured
// per-model effort data from `kimi provider list --json`. The provider catalog
// is the only authoritative source for per-model supportEfforts/defaultEffort,
// because a session/new response only ever describes the single model that
// session was created with.
//
// Reading the effort catalog out of the session instead does not work, even
// though Kimi (0.33.0) does refresh the thinking option after
// session/set_model. The refreshed option arrives as a `session/update`
// notification (`sessionUpdate: "config_option_update"`), and the requestACP
// helper this file shares matches responses by id and drops notifications.
// Consuming that notification would not be enough either: the option list Kimi
// sends after switching to a low/high/max model still carries the previous
// model's currentValue as a trailing entry (`[low, high, max, on]`), so using
// it as a catalog would render a phantom level. supportEfforts has no such
// residue.
//
// The ACP side is unchanged: Kimi ≤0.28 returns a `models` block
// (`availableModels`/`currentModelId`) and 0.29 moved the same catalog into
// `configOptions` (MUL-5239); the shared parser still accepts both, so the
// discovery path stays identical. See parseACPConfigOptionModels.
//
// Effort selection is gated on the CLI build, because provider-list alone
// cannot tell whether the runtime can act on what it advertises. Verified
// against real binaries: 0.28.1 reports supportEfforts [low high max] for K3
// exactly like 0.33.0 does, but its ACP only implements the on/off toggle, so
// set_config_option("max") returns success while confirming "on". Gating on the
// session's `thinking` config id cannot separate the two — 0.28.1 advertises
// that id too. The version is the only honest signal, and the initialize
// response already carries it, so this costs no extra process.
//
// Above that, support is decided per model and nothing else: a model that
// provider-list does not list, or lists without efforts, keeps Thinking nil,
// which hides the control for that model alone.
//
// Failure modes (kimi missing, not logged in, config error) return an empty
// list so the UI falls back to manual entry.
func discoverKimiModels(ctx context.Context, runtimeCmd Command) ([]Model, error) {
	var acpVersion string
	models, err := discoverACPModels(ctx, runtimeCmd, acpDiscoveryProvider{
		defaultBin:   "kimi",
		clientName:   "multica-model-discovery",
		tmpdirPrefix: "multica-kimi-discovery-",
		inspectInit: func(initResult json.RawMessage) {
			acpVersion = acpAgentInfoVersion(initResult)
		},
	})
	if err != nil || len(models) == 0 {
		return models, err
	}
	if !kimiSupportsThinkingEfforts(acpVersion) {
		// Not an error and not worth a Warn: an older CLI still lists models and
		// runs tasks, it just cannot be told which effort to use. Model discovery
		// re-runs on every cache miss, so a Warn here would repeat forever.
		slog.Debug("kimi CLI predates ACP effort selection; hiding thinking controls",
			"detected_version", acpVersion,
			"required_version", kimiMinThinkingEffortVersion,
		)
		return models, nil
	}

	perModel, err := discoverKimiProviderThinking(ctx, runtimeCmd)
	if err != nil {
		// Do not include err or command output here: provider JSON can contain
		// credentials. The fixed reason explains why thinking controls are hidden
		// without leaking host or account data. Debug, not Warn: model discovery
		// re-runs on every cache miss, so an older CLI would log this forever.
		slog.Debug("kimi per-model thinking discovery unavailable; hiding thinking controls",
			"reason", "provider_list_unavailable",
		)
		return models, nil
	}
	for i := range models {
		if thinking, ok := perModel[models[i].ID]; ok {
			models[i].Thinking = thinking
		}
	}
	return models, nil
}

// kimiMinThinkingEffortVersion is the first Kimi Code CLI whose ACP surface
// applies an effort level instead of a plain on/off toggle (upstream 0.29.0,
// released 2026-07-22). Below it, `session/set_config_option` accepts
// "low"/"high"/"max" without error and leaves the session on "on", so
// advertising those levels would promise something the runtime cannot deliver.
const kimiMinThinkingEffortVersion = "0.29.0"

// kimiSupportsThinkingEfforts reports whether an ACP-reported Kimi version can
// act on an effort level. An empty or unparsable version answers no: a build we
// cannot identify (a fork, a wrapper, a future format) is not one we can
// promise effort selection for, and hiding the picker only costs that build a
// control it may not honour anyway. Tasks still run either way.
func kimiSupportsThinkingEfforts(version string) bool {
	detected, err := parseSemver(strings.TrimSpace(version))
	if err != nil {
		return false
	}
	minimum, err := parseSemver(kimiMinThinkingEffortVersion)
	if err != nil {
		return false
	}
	return !detected.lessThan(minimum)
}

// acpAgentInfoVersion pulls `agentInfo.version` out of an ACP initialize
// result. ACP agents report their own build here (Kimi sends
// {"name":"Kimi Code CLI","version":"0.33.0"}); an agent that omits it yields
// "", which every caller must treat as "unknown", never as "new enough".
func acpAgentInfoVersion(raw json.RawMessage) string {
	var response struct {
		AgentInfo struct {
			Version string `json:"version"`
		} `json:"agentInfo"`
		AgentInfoSnake struct {
			Version string `json:"version"`
		} `json:"agent_info"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return ""
	}
	if version := strings.TrimSpace(response.AgentInfo.Version); version != "" {
		return version
	}
	return strings.TrimSpace(response.AgentInfoSnake.Version)
}

func discoverKimiProviderThinking(ctx context.Context, runtimeCmd Command) (map[string]*ModelThinking, error) {
	if runtimeCmd.Path == "" {
		runtimeCmd.Path = "kimi"
	}
	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	cmd := runtimeCmd.exec(runCtx, "provider", "list", "--json")
	hideAgentWindow(cmd)
	cmd.Stderr = io.Discard
	raw, err := outputOwned(cmd, runtimeCmd.logger)
	if err != nil {
		return nil, fmt.Errorf("kimi provider list: %w", err)
	}
	return parseKimiProviderThinking(raw)
}

type kimiProviderModel struct {
	SupportEfforts      []string `json:"supportEfforts"`
	SupportEffortsSnake []string `json:"support_efforts"`
	DefaultEffort       string   `json:"defaultEffort"`
	DefaultEffortSnake  string   `json:"default_effort"`
}

func parseKimiProviderThinking(raw []byte) (map[string]*ModelThinking, error) {
	var response struct {
		Models map[string]kimiProviderModel `json:"models"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return nil, fmt.Errorf("parse kimi provider catalog: %w", err)
	}
	if len(response.Models) == 0 {
		return nil, fmt.Errorf("kimi provider catalog contained no models")
	}

	result := make(map[string]*ModelThinking, len(response.Models))
	for modelID, model := range response.Models {
		modelID = strings.TrimSpace(modelID)
		if modelID == "" {
			continue
		}
		efforts := model.SupportEfforts
		if len(efforts) == 0 {
			efforts = model.SupportEffortsSnake
		}
		seen := make(map[string]bool, len(efforts))
		levels := make([]ThinkingLevel, 0, len(efforts))
		for _, rawEffort := range efforts {
			effort := strings.TrimSpace(rawEffort)
			if effort == "" || seen[effort] || !isValidDynamicThinkingValue(effort) {
				continue
			}
			seen[effort] = true
			levels = append(levels, ThinkingLevel{
				Value: effort,
				Label: kimiThinkingLabel(effort),
			})
		}
		if len(levels) == 0 {
			continue
		}

		defaultEffort := strings.TrimSpace(model.DefaultEffort)
		if defaultEffort == "" {
			defaultEffort = strings.TrimSpace(model.DefaultEffortSnake)
		}
		if !seen[defaultEffort] {
			defaultEffort = ""
		}
		result[modelID] = &ModelThinking{
			SupportedLevels: levels,
			DefaultLevel:    defaultEffort,
		}
	}
	return result, nil
}

func kimiThinkingLabel(value string) string {
	switch value {
	case "low":
		return "Low"
	case "medium":
		return "Medium"
	case "high":
		return "High"
	case "max":
		return "Max"
	default:
		return strings.Title(value) //nolint:staticcheck
	}
}

type acpConfigOptionState struct {
	ID                string `json:"id"`
	CurrentValue      string `json:"currentValue"`
	CurrentValueSnake string `json:"current_value"`
}

// findACPConfigOption returns one exact config-id match from an ACP response.
// Config ids are protocol identifiers, not display labels: category-only or
// case-insensitive matches would advertise a control that execution cannot set.
// Both camelCase and snake_case field spellings are accepted because ACP agents
// in the wild emit both.
func findACPConfigOption(raw json.RawMessage, configID string) (acpConfigOptionState, bool) {
	var response struct {
		ConfigOptions      []acpConfigOptionState `json:"configOptions"`
		ConfigOptionsSnake []acpConfigOptionState `json:"config_options"`
	}
	if err := json.Unmarshal(raw, &response); err != nil {
		return acpConfigOptionState{}, false
	}
	options := append(response.ConfigOptions, response.ConfigOptionsSnake...)
	for _, option := range options {
		if option.ID == configID {
			return option, true
		}
	}
	return acpConfigOptionState{}, false
}

func acpConfigOptionCurrentValue(raw json.RawMessage, configID string) (string, bool) {
	option, ok := findACPConfigOption(raw, configID)
	if !ok {
		return "", false
	}
	value := strings.TrimSpace(option.CurrentValue)
	if value == "" {
		value = strings.TrimSpace(option.CurrentValueSnake)
	}
	return value, value != ""
}

// discoverReasonixModels drives a short Reasonix ACP session and parses the
// model configOptions advertised by session/new. Authentication and provider
// configuration remain owned by `reasonix setup`; discovery failure therefore
// falls back to manual model entry like the other ACP runtimes.
//
// The same handshake carries the effort selector, so annotate picks it up for
// free — no second process and no reasonix-specific parser.
//
// Only the session's current model gets a catalog: reasonix derives the effort
// vocabulary from the current model's provider entry, so the advertised list
// describes that model alone. Every other model keeps a nil Thinking and shows
// no picker until reasonix opts into probeModelEffort. See
// annotateACPThinkingForSessionModel.
func discoverReasonixModels(ctx context.Context, runtimeCmd Command) ([]Model, error) {
	return discoverACPModels(ctx, runtimeCmd, acpDiscoveryProvider{
		defaultBin:       "reasonix",
		clientName:       "multica-model-discovery",
		acpArgs:          reasonixACPLaunchArgs(),
		tmpdirPrefix:     "multica-reasonix-discovery-",
		isolatedStateEnv: "REASONIX_STATE_HOME",
		annotate:         annotateACPThinkingForSessionModel,
	})
}

// discoverKiroModels spins up a throwaway `kiro-cli acp` process and parses
// the models block Kiro returns from session/new.
func discoverKiroModels(ctx context.Context, runtimeCmd Command) ([]Model, error) {
	return discoverACPModels(ctx, runtimeCmd, acpDiscoveryProvider{
		defaultBin:   "kiro-cli",
		clientName:   "multica-model-discovery",
		tmpdirPrefix: "multica-kiro-discovery-",
		enrich:       enrichKiroModelThinking,
	})
}

// discoverCopilotModels spins up `copilot --acp` and reads the
// `availableModels` block from session/new. The catalog is keyed
// off the user's GitHub account, so this is the only way to know
// which IDs they actually have access to (Pro vs Pro+ vs
// Enterprise vs evaluation models).
//
// Falls back to copilotStaticModels() when the binary is missing
// or when the ACP handshake fails (auth missing, network down,
// etc.) so the UI dropdown always has something to show.
//
// We also tag each entry with a vendor in the Provider field —
// the Copilot ACP payload doesn't include one, but the UI groups
// by Provider, so deriving it from the ID prefix keeps OpenAI /
// Anthropic / Gemini sections distinct.
//
// No extra env or permission flags are needed: discovery only
// drives `initialize` + `session/new`, neither of which triggers
// a tool-permission prompt — the model catalog is part of the
// session/new response itself.
func discoverCopilotModels(ctx context.Context, runtimeCmd Command) (Catalog, error) {
	models, err := discoverACPModels(ctx, runtimeCmd, acpDiscoveryProvider{
		defaultBin:   "copilot",
		clientName:   "multica-model-discovery",
		tmpdirPrefix: "multica-copilot-discovery-",
		acpArgs:      []string{"--acp"},
	})
	if err != nil || len(models) == 0 {
		return Catalog{Models: copilotStaticModels(), Fallback: true}, nil
	}
	for i := range models {
		if models[i].Provider == "" {
			models[i].Provider = inferCopilotProvider(models[i].ID)
		}
	}
	return Catalog{Models: models}, nil
}

// discoverQoderModels spins up a Qoder CLI binary with `--yolo --acp` and
// parses models from session/new.
func discoverQoderModels(ctx context.Context, runtimeCmd Command, defaultBin string) ([]Model, error) {
	return discoverACPModels(ctx, runtimeCmd, acpDiscoveryProvider{
		defaultBin:   defaultBin,
		clientName:   "multica-model-discovery",
		acpArgs:      []string{"--yolo", "--acp"},
		tmpdirPrefix: "multica-qoder-discovery-",
	})
}

// acpDiscoveryDefaultTimeout bounds an ACP discovery handshake unless the
// provider overrides it. Discovery is a foreground UI request, so the ceiling
// is what a user will wait for a picker to populate, not what a CLI might
// eventually manage.
const acpDiscoveryDefaultTimeout = 15 * time.Second

// hermesDiscoveryTimeout is sized to hermes' failure path, not its success
// path. See acpDiscoveryProvider.timeout: a configured hermes returns its
// catalog in ~2s, but one that cannot resolve its provider — the case that
// actually needs to be reported — spends ~25s getting there. At the default 15s
// the user would be told "context deadline exceeded" instead of the exact
// command hermes wants them to run.
//
// Kept well below the server's 60s modelListRunningTimeout so discovery leaves
// time for report delivery and retry backoffs before the request closes.
const hermesDiscoveryTimeout = 40 * time.Second

// acpDiscoveryProvider configures how discoverACPModels launches an
// ACP-speaking agent CLI. The shared helper drives every CLI in
// the same way (initialize → optional authenticate → session/new → parse
// models block) — the
// per-provider differences are which binary to spawn, which env
// vars suppress interactive prompts during init, what argv puts
// the binary into ACP server mode (most use `acp`, Copilot uses
// `--acp`), and what to label temporary work directories so they're
// easy to identify in logs.
type acpDiscoveryProvider struct {
	defaultBin       string
	clientName       string
	extraEnv         []string
	tmpdirPrefix     string
	isolatedStateEnv string
	// acpArgs is the argv passed to the binary to start it in ACP
	// server mode. Defaults to []string{"acp"} when nil/empty.
	acpArgs []string
	// selectAuthMethod inspects the initialize response and child environment
	// after initialize succeeds. An empty method id skips authentication; an
	// error aborts discovery before any session operation.
	selectAuthMethod func(json.RawMessage, []string) (string, error)
	// parseModels overrides the shared catalog parser for providers whose
	// execution contract gives a different session field precedence.
	parseModels func(json.RawMessage) ([]Model, error)
	// strictErrors surfaces stage-specific handshake errors to the caller.
	// Legacy discovery providers keep their empty-list behavior; Grok enables
	// this so it can log the actual fallback reason.
	strictErrors bool
	// annotate receives the parsed catalog plus the raw session/new result so a
	// provider can enrich models from parts of the response the shared parser
	// ignores. CodeBuddy uses it to read its effort catalog out of the same
	// handshake, which is why it needs no separate discovery call at all.
	annotate func([]Model, json.RawMessage)
	// enrich reads provider-specific metadata through the same discovery
	// session when session/new does not include model capabilities.
	enrich func(context.Context, acpRequestFn, []Model, json.RawMessage)
	// probeModelEffort switches the throwaway session onto each non-current
	// model to read that model's own effort catalog; see probeACPModelEffort.
	probeModelEffort bool
	// pruneRejectedModels drops the models the runtime refuses to switch to,
	// so a provider that advertises unusable variants offers only what it
	// accepts. Off by default: a refusal then only leaves that model's effort
	// catalog unknown, which is what the incomplete flag is for.
	pruneRejectedModels bool
	// waitForSessionStart runs after initialize and before session/new, for a
	// runtime that is not ready to open a session the moment it has answered
	// initialize (mcode, #7516).
	waitForSessionStart func(context.Context) error
	// timeout bounds the whole handshake — spawn, initialize, session/new.
	// Zero means acpDiscoveryDefaultTimeout.
	//
	// It is per-provider because a CLI's UNHAPPY path is what has to fit, and
	// that is the path with no shared shape: hermes answers a healthy
	// session/new in ~2s but takes ~25s to conclude it cannot resolve a
	// provider, because it re-probes before giving up (measured against hermes
	// 0.20.0 — MUL-6606). A budget sized for the happy path turns every such
	// diagnosis into "context deadline exceeded", which is the one failure text
	// that tells the user nothing.
	timeout time.Duration
	// inspectInit receives the raw initialize result before any session is
	// created. It is for reading capability facts the handshake already
	// carries — Kimi reads `agentInfo.version` to gate a feature on the CLI
	// build — so a provider does not have to spend a second process asking the
	// binary what it is. It cannot fail discovery: a provider that learns
	// nothing useful here must degrade, not abort.
	inspectInit func(json.RawMessage)
}

// discoverACPModels runs the ACP handshake for any agent CLI that
// implements the standard `initialize` + `session/new` flow and
// advertises its model catalog in the response under
// `models.availableModels` / `models.currentModelId`, or under the
// newer `configOptions` list. Provider-specific `launchArgs` select
// ACP mode (e.g. `acp` vs `--acp`).
func discoverACPModels(ctx context.Context, runtimeCmd Command, p acpDiscoveryProvider) ([]Model, error) {
	fail := func(stage string, err error) ([]Model, error) {
		if p.strictErrors {
			return nil, fmt.Errorf("ACP model discovery %s failed: %w", stage, err)
		}
		return []Model{}, nil
	}
	if runtimeCmd.Path == "" {
		runtimeCmd.Path = p.defaultBin
	}
	if _, err := exec.LookPath(runtimeCmd.Path); err != nil {
		return fail("executable lookup", err)
	}
	timeout := p.timeout
	if timeout <= 0 {
		timeout = acpDiscoveryDefaultTimeout
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var isolatedStateDir string
	if p.isolatedStateEnv != "" {
		var err error
		isolatedStateDir, err = os.MkdirTemp("", p.tmpdirPrefix+"state-")
		if err != nil {
			return fail("temporary state", err)
		}
		defer os.RemoveAll(isolatedStateDir)
	}

	cmdArgs := p.acpArgs
	if len(cmdArgs) == 0 {
		cmdArgs = []string{"acp"}
	}
	cmd := runtimeCmd.exec(runCtx, cmdArgs...)
	hideAgentWindow(cmd)
	childEnv := append(os.Environ(), p.extraEnv...)
	if isolatedStateDir != "" {
		childEnv = replaceEnvValue(childEnv, p.isolatedStateEnv, isolatedStateDir)
	}
	cmd.Env = childEnv
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fail("stdin setup", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		stdin.Close()
		return fail("stdout setup", err)
	}
	// Discard stderr; noisy logs here don't help us and we don't
	// want them bleeding into the daemon log every 60s.
	cmd.Stderr = io.Discard
	if err := startOwnedProcessTree(cmd, runtimeCmd.logger); err != nil {
		return fail("process start", err)
	}
	// Ensure the child process and everything it spawned are always reaped.
	// This probe runs on a discovery schedule, so a leaked ACP server here
	// accumulates rather than showing up once.
	defer func() {
		_ = stdin.Close()
		killOwnedProcessTree(cmd)
	}()

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 1024*1024), 4*1024*1024)
	writeACP := func(msg any) error {
		data, err := json.Marshal(msg)
		if err != nil {
			return err
		}
		_, err = stdin.Write(append(data, '\n'))
		return err
	}
	nextID := 1
	requestACP := func(method string, params any) (json.RawMessage, error) {
		id := nextID
		nextID++
		msg := map[string]any{
			"jsonrpc": "2.0",
			"id":      id,
			"method":  method,
			"params":  params,
		}
		if err := writeACP(msg); err != nil {
			return nil, err
		}

		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" {
				continue
			}
			var env struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
				Params json.RawMessage `json:"params"`
				Result json.RawMessage `json:"result"`
				Error  json.RawMessage `json:"error"`
			}
			if err := json.Unmarshal([]byte(line), &env); err != nil {
				continue
			}
			// Agent requests have their own ID namespace. Answer before matching
			// responses, including when the agent's ID equals our pending ID.
			if env.Method != "" && len(env.ID) > 0 && string(env.ID) != "null" {
				if err := writeACP(rejectACPDiscoveryRequest(env.ID, env.Method, env.Params)); err != nil {
					return nil, err
				}
				continue
			}
			if string(env.ID) != fmt.Sprint(id) {
				continue
			}
			if len(env.Error) > 0 && string(env.Error) != "null" {
				var rpcErr struct {
					Code    int             `json:"code"`
					Message string          `json:"message"`
					Data    json.RawMessage `json:"data"`
				}
				_ = json.Unmarshal(env.Error, &rpcErr)
				return nil, &acpRPCError{Method: method, Code: rpcErr.Code, Message: rpcErr.Message, Data: acpErrorDataDetail(rpcErr.Data)}
			}
			if len(env.Result) == 0 {
				return nil, fmt.Errorf("response contained neither result nor error")
			}
			return env.Result, nil
		}
		if err := scanner.Err(); err != nil {
			return nil, err
		}
		if err := runCtx.Err(); err != nil {
			return nil, err
		}
		return nil, io.ErrUnexpectedEOF
	}

	// Each stage is response-driven. In particular, do not guess Grok's auth
	// method or enqueue session/new before initialize/authenticate succeeds.
	initResult, err := requestACP("initialize", map[string]any{
		"protocolVersion":    1,
		"clientInfo":         map[string]any{"name": p.clientName, "version": "0.1.0"},
		"clientCapabilities": map[string]any{},
	})
	if err != nil {
		return fail("initialize", err)
	}
	if p.inspectInit != nil {
		p.inspectInit(initResult)
	}

	// session/new requires a valid cwd — use a temp directory we
	// clean up afterwards, not the daemon's workdir (which might
	// be in the middle of another task's worktree).
	tmp, err := os.MkdirTemp("", p.tmpdirPrefix)
	if err != nil {
		return fail("temporary cwd", err)
	}
	defer os.RemoveAll(tmp)

	if p.selectAuthMethod != nil {
		methodID, err := p.selectAuthMethod(initResult, childEnv)
		if err != nil {
			return fail("auth method selection", err)
		}
		if methodID != "" {
			if _, err := requestACP("authenticate", map[string]any{
				"methodId": methodID,
				"_meta":    map[string]any{"headless": true},
			}); err != nil {
				return fail(fmt.Sprintf("authenticate (%s)", methodID), err)
			}
		}
	}

	if p.waitForSessionStart != nil {
		if err := p.waitForSessionStart(runCtx); err != nil {
			return fail("session startup wait", err)
		}
	}

	sessionResult, err := requestACP("session/new", map[string]any{
		"cwd":        tmp,
		"mcpServers": []any{},
	})
	if err != nil {
		return fail("session/new", err)
	}
	var models []Model
	if p.parseModels != nil {
		models, err = p.parseModels(sessionResult)
		if err != nil {
			return fail("session/new model parsing", err)
		}
	} else {
		models = parseACPSessionNewModels(sessionResult)
	}
	if len(models) == 0 {
		// session/new succeeded but carried no catalog we recognise. This
		// is what upstream schema drift looks like from here (MUL-5239:
		// kimi 0.29 moved the catalog from `models` to `configOptions`),
		// and without this line it is indistinguishable from "the CLI
		// really has no models". Log the top-level keys only — never the
		// response body, which carries session ids and account-shaped data.
		slog.Debug("ACP model discovery found no models in session/new response",
			"binary", runtimeCmd.Path,
			"result_keys", strings.Join(acpResultTopLevelKeys(sessionResult), ","),
		)
	}
	if models == nil {
		return fail("session/new model parsing", fmt.Errorf("response contained no model catalog"))
	}
	if err := runCtx.Err(); err != nil {
		return fail("completion", err)
	}
	if p.annotate != nil {
		p.annotate(models, sessionResult)
	}
	if p.enrich != nil {
		p.enrich(runCtx, func(_ context.Context, method string, params any) (json.RawMessage, error) {
			return requestACP(method, params)
		}, models, sessionResult)
	}
	if p.probeModelEffort {
		rejected, incomplete := probeACPModelEffort(runCtx, func(_ context.Context, method string, params any) (json.RawMessage, error) {
			return requestACP(method, params)
		}, sessionResult, models)
		if err := ctx.Err(); err != nil {
			return fail("per-model effort discovery", err)
		}
		if p.pruneRejectedModels && len(rejected) > 0 {
			drop := make(map[string]bool, len(rejected))
			for _, id := range rejected {
				drop[id] = true
			}
			kept := make([]Model, 0, len(models))
			for _, model := range models {
				if !drop[model.ID] {
					kept = append(kept, model)
				}
			}
			models = kept
		} else if len(rejected) > 0 {
			incomplete = true
		}
		// Effort metadata is optional: a rejected or slow model switch must
		// not discard the catalog or claim unknown capabilities are absent.
		// Unprobed models keep nil Thinking; confirmed metadata survives.
		if incomplete || runCtx.Err() != nil {
			return models, errACPEffortDiscoveryIncomplete
		}
	}
	return models, nil
}

// Discovery has no human to approve actions. Select an offered single-use
// rejection, or refuse the client method without granting any permission.
func rejectACPDiscoveryRequest(id json.RawMessage, method string, params json.RawMessage) map[string]any {
	if method == "session/request_permission" {
		var p struct {
			Options []acpPermissionOption `json:"options"`
		}
		if json.Unmarshal(params, &p) == nil {
			for _, option := range p.Options {
				if option.OptionID != "" && strings.EqualFold(strings.TrimSpace(option.Kind), acpKindRejectOnce) {
					return map[string]any{
						"jsonrpc": "2.0", "id": id,
						"result": map[string]any{"outcome": map[string]any{"outcome": "selected", "optionId": option.OptionID}},
					}
				}
			}
		}
	}
	return map[string]any{
		"jsonrpc": "2.0", "id": id,
		"error": map[string]any{"code": -32601, "message": "Client actions are unavailable during model discovery"},
	}
}

func replaceEnvValue(env []string, key, value string) []string {
	out := make([]string, 0, len(env)+1)
	for _, entry := range env {
		name, _, _ := strings.Cut(entry, "=")
		if strings.EqualFold(name, key) {
			continue
		}
		out = append(out, entry)
	}
	return append(out, key+"="+value)
}

// parseACPSessionNewModels extracts the model catalog from an ACP
// `session/new` response. Hermes and older Kimi (and any other ACP
// agent that follows that schema) emit:
//
//	{
//	  "sessionId": "...",
//	  "models": {
//	    "availableModels": [
//	      {"modelId": "...", "name": "...", "description": "..."}
//	    ],
//	    "currentModelId": "..."
//	  }
//	}
//
// Newer agents advertise the same catalog through the ACP
// `configOptions` list instead — see parseACPConfigOptionModels. Both
// shapes are accepted: the `models` block wins when present, and
// `configOptions` is consulted only when it yields nothing, so no
// existing provider changes behaviour.
//
// Returns nil (not an empty slice) when the payload is missing so
// the caller can distinguish "parsed with no models" (valid but
// empty catalog) from "couldn't find the structure at all".
func parseACPSessionNewModels(raw json.RawMessage) []Model {
	type acpModelInfo struct {
		ModelID      string `json:"modelId"`
		ModelIDSnake string `json:"model_id"`
		Name         string `json:"name"`
		Description  string `json:"description"`
	}
	var resp struct {
		Models struct {
			AvailableModels      []acpModelInfo `json:"availableModels"`
			AvailableModelsSnake []acpModelInfo `json:"available_models"`
			CurrentModelID       string         `json:"currentModelId"`
			CurrentModelIDSnake  string         `json:"current_model_id"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil
	}
	availableModels := resp.Models.AvailableModels
	if len(availableModels) == 0 && resp.Models.AvailableModelsSnake != nil {
		availableModels = resp.Models.AvailableModelsSnake
	}
	currentModelID := strings.TrimSpace(resp.Models.CurrentModelID)
	if currentModelID == "" {
		currentModelID = strings.TrimSpace(resp.Models.CurrentModelIDSnake)
	}
	models := make([]Model, 0, len(availableModels))
	seen := map[string]bool{}
	for _, m := range availableModels {
		modelID := strings.TrimSpace(m.ModelID)
		if modelID == "" {
			modelID = strings.TrimSpace(m.ModelIDSnake)
		}
		if modelID == "" || seen[modelID] {
			continue
		}
		seen[modelID] = true
		models = append(models, acpModelEntry(modelID, m.Name, currentModelID))
	}
	if len(models) > 0 {
		return models
	}
	if fromConfig := parseACPConfigOptionModels(raw); len(fromConfig) > 0 {
		return fromConfig
	}
	return models
}

// parseACPConfigOptionModels extracts the model catalog from the ACP
// `configOptions` list returned by `session/new`. Kimi Code 0.29 dropped
// the top-level `models` block in favour of this shape (MUL-5239):
//
//	{
//	  "sessionId": "...",
//	  "configOptions": [
//	    {
//	      "type": "select", "id": "model", "name": "Model", "category": "model",
//	      "currentValue": "kimi-code/k3",
//	      "options": [
//	        {"value": "kimi-code/k3", "name": "K3"},
//	        {"value": "kimi-code/kimi-for-coding", "name": "K2.7 Coding"}
//	      ]
//	    },
//	    {"id": "thinking", "category": "thought_level", ...}
//	  ]
//	}
//
// A config option counts as the model picker when its `id` or `category`
// is "model" (case-insensitive). Every other option — thinking level in
// particular — is deliberately ignored: those are separate product
// surfaces, and mapping them into the model dropdown would offer values
// `session/set_model` cannot honour. `currentValue` marks the default.
//
// Returns nil when no model option is present, so the caller can keep
// whatever the `models` block produced.
func parseACPConfigOptionModels(raw json.RawMessage) []Model {
	type acpConfigChoice struct {
		Value string `json:"value"`
		Name  string `json:"name"`
	}
	type acpConfigOption struct {
		ID                string            `json:"id"`
		Category          string            `json:"category"`
		CurrentValue      string            `json:"currentValue"`
		CurrentValueSnake string            `json:"current_value"`
		Options           []acpConfigChoice `json:"options"`
	}
	var resp struct {
		ConfigOptions      []acpConfigOption `json:"configOptions"`
		ConfigOptionsSnake []acpConfigOption `json:"config_options"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil
	}
	configOptions := resp.ConfigOptions
	if len(configOptions) == 0 {
		configOptions = resp.ConfigOptionsSnake
	}
	for _, opt := range configOptions {
		if !strings.EqualFold(strings.TrimSpace(opt.ID), "model") &&
			!strings.EqualFold(strings.TrimSpace(opt.Category), "model") {
			continue
		}
		currentValue := strings.TrimSpace(opt.CurrentValue)
		if currentValue == "" {
			currentValue = strings.TrimSpace(opt.CurrentValueSnake)
		}
		models := make([]Model, 0, len(opt.Options))
		seen := map[string]bool{}
		for _, choice := range opt.Options {
			modelID := strings.TrimSpace(choice.Value)
			if modelID == "" || seen[modelID] {
				continue
			}
			seen[modelID] = true
			models = append(models, acpModelEntry(modelID, choice.Name, currentValue))
		}
		if len(models) > 0 {
			return models
		}
	}
	return nil
}

// acpModelEntry builds one dropdown entry from an ACP-advertised model id
// and its display name. Provider is derived from the `provider:model` form
// only — ids like kimi's `kimi-code/k3` carry no colon and stay ungrouped,
// which matches how the UI renders a flat catalog.
func acpModelEntry(modelID, name, currentModelID string) Model {
	provider := ""
	if idx := strings.Index(modelID, ":"); idx > 0 {
		provider = modelID[:idx]
	}
	return Model{
		ID:       modelID,
		Label:    acpModelLabel(name, modelID),
		Provider: provider,
		Default:  modelID == currentModelID,
	}
}

// acpResultTopLevelKeys returns the sorted top-level object keys of an ACP
// result. Keys only, never values: enough to tell `configOptions` drift from
// a genuinely empty catalog in daemon.log without logging session ids or any
// other content from the upstream response.
func acpResultTopLevelKeys(raw json.RawMessage) []string {
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(raw, &obj); err != nil {
		return nil
	}
	keys := make([]string, 0, len(obj))
	for k := range obj {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func acpModelLabel(name, modelID string) string {
	label := strings.TrimSpace(name)
	if label == "" || strings.EqualFold(label, "unknown") {
		return modelID
	}
	return label
}

// discoverAntigravityModels runs `agy models` and returns the catalog the
// installed Antigravity CLI advertises (one model record per line).
//
// Unlike cursor / pi / opencode there is deliberately NO static fallback.
// agy's `--model` takes the exact identifier advertised by the installed CLI
// and silently no-ops on any value it doesn't recognise — empty output, exit
// 0 — so a guessed static list would risk
// offering a model the installed CLI can't honour, turning a typo into a
// "successful" empty run. On any discovery failure we return an empty
// catalog instead; agent.model stays unset and agy resolves its own
// default. cachedDiscovery never caches empty results, so this retries on
// the next request once the cause clears.
func discoverAntigravityModels(ctx context.Context, runtimeCmd Command) ([]Model, error) {
	catalog, err := discoverAntigravityCatalog(ctx, runtimeCmd)
	return catalog.Models, err
}

func discoverAntigravityCatalog(ctx context.Context, runtimeCmd Command) (Catalog, error) {
	cacheKey := discoveryCacheKey("antigravity", runtimeCmd)
	if runtimeCmd.Path == "" {
		runtimeCmd.Path = "agy"
	}
	if _, err := exec.LookPath(runtimeCmd.Path); err != nil {
		return Catalog{}, nil
	}
	raw, err := runAntigravityModelsCmd(ctx, runtimeCmd)
	if err != nil && len(raw) == 0 {
		return Catalog{}, nil
	}
	models := parseAntigravityModels(string(raw))
	if len(models) == 0 {
		return Catalog{}, nil
	}
	effortHelp := readAntigravityEffortHelp(ctx, runtimeCmd)
	if effortHelp.failed {
		// Preserve the last complete catalog when `agy --help` fails or times
		// out: returning an error keeps the prior cached entry in place without
		// reporting it as a successful live refresh if the server has no cached
		// catalog of its own.
		if _, ok := lastDiscoveredCatalog(cacheKey); ok {
			return Catalog{}, errors.New("antigravity `--help` probe failed; keeping previous model catalog")
		}
		// On a cold start with no prior daemon catalog, return the ungrouped
		// rows as a regular Fallback (leaving EffortDiscoveryIncomplete unset)
		// so the server substitutes its own cached catalog (labelled cached)
		// when present, or serves the ungrouped list without caching it.
		return Catalog{
			Models:   models,
			Fallback: true,
		}, nil
	}
	if effortHelp.supported {
		allowed := effortHelp.flag
		if len(allowed) == 0 {
			allowed = antigravityDefaultEffortLevels
		}
		models = groupAntigravityModels(models, allowed)
	}
	return Catalog{
		Models:            models,
		CLIThinkingLevels: effortHelp.flag,
	}, nil
}

func runAntigravityModelsCmd(ctx context.Context, runtimeCmd Command) ([]byte, error) {
	// `agy models` is a local enumeration (no network round-trip), so a
	// short cap is plenty; keep it generous enough to absorb cold starts.
	runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	cmd := runtimeCmd.exec(runCtx, "models")
	hideAgentWindow(cmd)
	// Discovery runs with the daemon's environment (no agent custom_env here),
	// so the auto-update guard has to be injected explicitly.
	cmd.Env = antigravityEnv(cmd.Environ())
	return outputOwned(cmd, runtimeCmd.logger)
}

var (
	antigravityEffortFlagRe        = regexp.MustCompile(`(?m)^\s*--effort(?:[ =\t]|$)`)
	antigravityEffortValuesRe      = regexp.MustCompile(`(?m)--effort\b[^\n(]*\(([^)\n]+)\)`)
	antigravityDefaultEffortLevels = []string{"none", "low", "medium", "high", "xhigh", "max"}
	antigravityEffortOrder         = map[string]int{
		"none":   0,
		"low":    1,
		"medium": 2,
		"high":   3,
		"xhigh":  4,
		"max":    5,
	}
	antigravityEffortLabel = map[string]string{
		"none":   "None",
		"low":    "Low",
		"medium": "Medium",
		"high":   "High",
		"xhigh":  "Extra high",
		"max":    "Max",
	}
)

type antigravityEffortHelp struct {
	// flag is the binary's own `--effort` vocabulary surfaced as
	// Catalog.CLIThinkingLevels: nil when unknown, empty non-nil slice when
	// the binary predates `--effort`.
	flag      []string
	supported bool
	failed    bool
}

func readAntigravityEffortHelp(ctx context.Context, runtimeCmd Command) antigravityEffortHelp {
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := runtimeCmd.exec(runCtx, "--help")
	hideAgentWindow(cmd)
	cmd.Env = antigravityEnv(cmd.Environ())
	// `agy --help` writes usage to stderr, so capture combined output.
	out, err := combinedOutputOwned(cmd, runtimeCmd.logger)
	if err != nil {
		// Some binaries exit non-zero on --help while still printing full
		// usage; only parse a failed run if it actually advertises --effort.
		if !antigravityEffortFlagRe.MatchString(string(out)) {
			return antigravityEffortHelp{failed: true}
		}
	}
	return parseAntigravityEffortHelp(string(out))
}

func parseAntigravityEffortHelp(helpText string) antigravityEffortHelp {
	if match := antigravityEffortValuesRe.FindStringSubmatch(helpText); len(match) >= 2 {
		parts := strings.FieldsFunc(match[1], func(r rune) bool {
			return r == '|' || r == ','
		})
		var values []string
		seen := map[string]bool{}
		for _, raw := range parts {
			tok := strings.ToLower(strings.TrimSpace(raw))
			if tok == "" || seen[tok] || !isValidDynamicThinkingValue(tok) {
				continue
			}
			seen[tok] = true
			values = append(values, tok)
		}
		if len(values) > 0 {
			return antigravityEffortHelp{flag: values, supported: true}
		}
	}
	if antigravityEffortFlagRe.MatchString(helpText) {
		return antigravityEffortHelp{supported: true}
	}
	return antigravityEffortHelp{flag: []string{}, supported: false}
}

func antigravityEffortMatchesLabel(level, labelSuffix string) bool {
	norm := strings.ToLower(strings.TrimSpace(labelSuffix))
	if norm == level {
		return true
	}
	if disp, ok := antigravityEffortLabel[level]; ok && strings.EqualFold(norm, disp) {
		return true
	}
	return false
}

func splitAntigravityEffortVariant(m Model, allowed map[string]bool) (baseID, baseLabel, level string, ok bool) {
	dash := strings.LastIndexByte(m.ID, '-')
	if dash <= 0 || dash == len(m.ID)-1 {
		return "", "", "", false
	}
	candBaseID := m.ID[:dash]
	candLevel := m.ID[dash+1:]
	if !allowed[candLevel] {
		return "", "", "", false
	}
	candBaseLabel := candBaseID
	if m.Label != m.ID {
		openParen := strings.LastIndex(m.Label, " (")
		if openParen <= 0 || !strings.HasSuffix(m.Label, ")") {
			return "", "", "", false
		}
		labelSuffix := m.Label[openParen+2 : len(m.Label)-1]
		if !antigravityEffortMatchesLabel(candLevel, labelSuffix) {
			return "", "", "", false
		}
		candBaseLabel = strings.TrimSpace(m.Label[:openParen])
		if candBaseLabel == "" {
			candBaseLabel = candBaseID
		}
	}
	return candBaseID, candBaseLabel, candLevel, true
}

func antigravityThinkingLevels(values []string) []ThinkingLevel {
	ordered := make([]string, len(values))
	copy(ordered, values)
	sort.SliceStable(ordered, func(i, j int) bool {
		oi, oki := antigravityEffortOrder[ordered[i]]
		oj, okj := antigravityEffortOrder[ordered[j]]
		switch {
		case oki && okj:
			return oi < oj
		case oki:
			return true
		case okj:
			return false
		default:
			return false
		}
	})
	out := make([]ThinkingLevel, 0, len(ordered))
	for _, value := range ordered {
		label, ok := antigravityEffortLabel[value]
		if !ok {
			label = strings.Title(value) //nolint:staticcheck
		}
		out = append(out, ThinkingLevel{Value: value, Label: label})
	}
	return out
}

// groupAntigravityModels collapses effort-suffixed `agy models` rows (for
// example `gemini-4-neon-high`, `gemini-4-neon-xhigh`, `gemini-4-neon-medium`,
// `gemini-4-neon-low`) into one base model entry carrying per-model
// Thinking.SupportedLevels. Only families with 2+ distinct effort variants are
// collapsed so single-variant and non-effort models (such as
// `claude-opus-4-6-thinking`) remain verbatim.
func groupAntigravityModels(models []Model, allowedLevels []string) []Model {
	if len(models) == 0 || len(allowedLevels) == 0 {
		return models
	}
	allowed := make(map[string]bool, len(allowedLevels))
	for _, l := range allowedLevels {
		allowed[l] = true
	}

	type family struct {
		baseID    string
		baseLabel string
		levels    []string
		seenLevel map[string]bool
	}
	families := map[string]*family{}
	rowFamily := make([]string, len(models))

	for i, m := range models {
		baseID, baseLabel, level, ok := splitAntigravityEffortVariant(m, allowed)
		if !ok {
			continue
		}
		f, exists := families[baseID]
		if !exists {
			f = &family{
				baseID:    baseID,
				baseLabel: baseLabel,
				seenLevel: map[string]bool{},
			}
			families[baseID] = f
		}
		if !f.seenLevel[level] {
			f.seenLevel[level] = true
			f.levels = append(f.levels, level)
		}
		rowFamily[i] = baseID
	}

	emitted := map[string]bool{}
	out := make([]Model, 0, len(models))
	for i, m := range models {
		baseID := rowFamily[i]
		if baseID == "" {
			if f, ok := families[m.ID]; ok && len(f.levels) >= 2 {
				baseID = m.ID
			}
		}
		if baseID != "" {
			f := families[baseID]
			if len(f.levels) >= 2 {
				if emitted[baseID] {
					continue
				}
				emitted[baseID] = true
				out = append(out, Model{
					ID:       f.baseID,
					Label:    f.baseLabel,
					Provider: "antigravity",
					Thinking: &ModelThinking{
						SupportedLevels: antigravityThinkingLevels(f.levels),
					},
				})
				continue
			}
		}
		out = append(out, m)
	}
	return out
}

// parseAntigravityModels turns `agy models` output into Model entries. agy
// 1.1.11 emits "id<TAB>display label" while older versions emit one value per
// line. For legacy output the value remains both ID and Label. Blank lines and
// duplicate IDs are skipped.
func parseAntigravityModels(output string) []Model {
	scanner := bufio.NewScanner(strings.NewReader(output))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var models []Model
	seen := map[string]bool{}
	for scanner.Scan() {
		raw := scanner.Text()
		id := strings.TrimSpace(raw)
		label := id
		if idField, remaining, ok := strings.Cut(raw, "\t"); ok {
			id = strings.TrimSpace(idField)
			labelField, _, _ := strings.Cut(remaining, "\t")
			label = strings.TrimSpace(labelField)
			if label == "" {
				label = id
			}
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		models = append(models, Model{
			ID:       id,
			Label:    label,
			Provider: "antigravity",
		})
	}
	return models
}

// discoverGrokModels spins up `grok agent --always-approve stdio` and parses
// the model catalog from session/new (same shape as Kiro/Qoder/Trae). Requires
// an authenticated Grok CLI; on any failure falls back to grokStaticModels.
func discoverGrokModels(ctx context.Context, runtimeCmd Command) (Catalog, error) {
	// Match the daemon's runtime launch: `--no-auto-update` (global) so a
	// background update check can't stall discovery. Auth is selected only
	// after initialize returns the methods this installed CLI actually offers.
	models, err := discoverACPModels(ctx, runtimeCmd, acpDiscoveryProvider{
		defaultBin:   "grok",
		clientName:   "multica-model-discovery",
		tmpdirPrefix: "multica-grok-discovery-",
		acpArgs:      []string{"--no-auto-update", "agent", "--always-approve", "stdio"},
		annotate:     annotateGrokThinkingFromACP,
		selectAuthMethod: func(initResult json.RawMessage, childEnv []string) (string, error) {
			return selectGrokAuthMethod(extractACPAuthMethods(initResult), envHasNonEmpty(childEnv, "XAI_API_KEY"))
		},
		strictErrors: true,
	})
	if err != nil || len(models) == 0 {
		if err != nil {
			slog.Debug("grok model discovery fell back to static catalog", "error", err)
		}
		return Catalog{Models: grokStaticModels(), Fallback: true}, nil
	}
	for i := range models {
		if models[i].Provider == "" {
			models[i].Provider = "xai"
		}
	}
	return Catalog{Models: models}, nil
}

// grokStaticModels is the offline fallback catalog for the Grok Build CLI.
// IDs match a typical signed-in `session/new` / `grok models` listing.
// Grok 4.6 is the current Grok Build default (xAI, 2026-08-12).
func grokStaticModels() []Model {
	models := []Model{
		{ID: "grok-4.6", Label: "Grok 4.6", Provider: "xai", Default: true},
		{ID: "grok-4.5", Label: "Grok 4.5", Provider: "xai"},
		{ID: "grok-composer-2.5-fast", Label: "Grok Composer 2.5 Fast", Provider: "xai"},
	}
	annotateGrokThinking(models)
	return models
}

// annotateGrokThinking attaches only capabilities confirmed by xAI's
// per-model reasoning documentation and Grok Build's `--effort` flag.
// Unknown and composer models deliberately keep Thinking nil instead of
// exposing values that may fail at runtime. Successful discovery replaces
// these fallback catalogs with the installed CLI's advertised values.
//
// grok-4.6 documents and accepts `xhigh` (docs.x.ai/developers/grok-4-6,
// grok 1.0.5 `--effort`). grok-4.5 does not, so the fallback picker does not
// offer it there. The daemon does not validate against this list: while it
// stands in, a saved level reaches the CLI as-is (Catalog.Verified).
func annotateGrokThinking(models []Model) {
	for i := range models {
		switch models[i].ID {
		case "grok-4.6":
			models[i].Thinking = grokThinkingCatalog(true)
		case "grok-4.5":
			models[i].Thinking = grokThinkingCatalog(false)
		}
	}
}

func grokThinkingCatalog(includeXHigh bool) *ModelThinking {
	levels := []ThinkingLevel{
		{Value: "low", Label: "Low"},
		{Value: "medium", Label: "Medium"},
		{Value: "high", Label: "High"},
	}
	if includeXHigh {
		levels = append(levels, ThinkingLevel{Value: "xhigh", Label: "Extra high"})
	}
	return &ModelThinking{SupportedLevels: levels}
}

// annotateGrokThinkingFromACP fills in each model's effort catalog from the
// xAI vendor `_meta` block on its `session/new` entry:
//
//	{"modelId": "grok-4.6", "_meta": {"supportsReasoningEffort": true,
//	  "reasoningEfforts": [{"value": "high", "label": "High Effort", "default": true}, ...]}}
//
// This extension is outside the core ACP schema, so the parse stays narrow:
// models whose entry does not advertise it keep Thinking nil, which hides the
// picker instead of offering levels the CLI may reject.
func annotateGrokThinkingFromACP(models []Model, sessionResult json.RawMessage) {
	var resp struct {
		Models struct {
			AvailableModels []struct {
				ModelID string `json:"modelId"`
				Meta    struct {
					SupportsReasoningEffort bool `json:"supportsReasoningEffort"`
					ReasoningEfforts        []struct {
						Value   string `json:"value"`
						Label   string `json:"label"`
						Default bool   `json:"default"`
					} `json:"reasoningEfforts"`
				} `json:"_meta"`
			} `json:"availableModels"`
		} `json:"models"`
	}
	if err := json.Unmarshal(sessionResult, &resp); err != nil {
		return
	}
	thinkingByModel := map[string]*ModelThinking{}
	for _, entry := range resp.Models.AvailableModels {
		if !entry.Meta.SupportsReasoningEffort {
			continue
		}
		thinking := &ModelThinking{}
		seen := map[string]bool{}
		for _, effort := range entry.Meta.ReasoningEfforts {
			value := strings.TrimSpace(effort.Value)
			if value == "" || seen[value] || !isValidDynamicThinkingValue(value) {
				continue
			}
			seen[value] = true
			label := strings.TrimSpace(effort.Label)
			if label == "" {
				label = value
			}
			thinking.SupportedLevels = append(thinking.SupportedLevels, ThinkingLevel{Value: value, Label: label})
			if effort.Default {
				thinking.DefaultLevel = value
			}
		}
		if len(thinking.SupportedLevels) > 0 {
			thinkingByModel[strings.TrimSpace(entry.ModelID)] = thinking
		}
	}
	for i := range models {
		models[i].Thinking = thinkingByModel[models[i].ID]
	}
}

// discoverCursorModels runs `cursor-agent --list-models` and parses
// the `id - Label` rows. Cursor's catalog changes often and ships
// many variants of the same base model (thinking / fast / max
// suffixes) — static baking would be obsolete within weeks. On any
// failure we fall back to the minimal static catalog so the UI
// stays usable when cursor-agent isn't installed on the daemon host.
func discoverCursorModels(ctx context.Context, runtimeCmd Command) (Catalog, error) {
	if runtimeCmd.Path == "" {
		runtimeCmd.Path = "cursor-agent"
	}
	if _, err := exec.LookPath(runtimeCmd.Path); err != nil {
		return Catalog{Models: cursorStaticModels(), Fallback: true}, nil
	}
	// 15s to match the other network-backed discovery paths (pi/opencode/ACP);
	// cursor-agent fetches its frequently-changing catalog, so a tight cap can
	// time out and fall back to the minimal static list. See #3729.
	runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	cmd := runtimeCmd.exec(runCtx, "--list-models")
	hideAgentWindow(cmd)
	out, err := outputOwned(cmd, runtimeCmd.logger)
	if err != nil && len(out) == 0 {
		return Catalog{Models: cursorStaticModels(), Fallback: true}, nil
	}
	models := parseCursorModels(string(out))
	if len(models) == 0 {
		return Catalog{Models: cursorStaticModels(), Fallback: true}, nil
	}
	return Catalog{Models: models}, nil
}

// parseCursorModels extracts model IDs from `cursor-agent --list-models`.
// Output format (as of cursor-agent 2026.04):
//
//	Available models
//	<blank>
//	auto - Auto
//	composer-2-fast - Composer 2 Fast (current, default)
//	composer-2 - Composer 2
//	…
//
// The model tagged `(default)` is surfaced as Default=true so the
// UI badge points at cursor's own recommendation rather than a
// hard-coded guess from our catalog.
func parseCursorModels(output string) []Model {
	scanner := bufio.NewScanner(strings.NewReader(output))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var models []Model
	seen := map[string]bool{}
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		// Row format: "<id> - <label>". Skip the "Available models" header.
		idx := strings.Index(line, " - ")
		if idx <= 0 {
			continue
		}
		id := strings.TrimSpace(line[:idx])
		label := strings.TrimSpace(line[idx+3:])
		if !isOpenclawIdentifier(id) {
			// Reuse the identifier guard — cursor IDs are in the
			// same character set (alnum + `-./_`), so anything
			// that fails it is either malformed or a header line.
			continue
		}
		if seen[id] {
			continue
		}
		seen[id] = true
		isDefault := strings.Contains(label, "default")
		// Strip the "(current, default)" suffix from the display
		// label since we surface that through the Default flag.
		if paren := strings.Index(label, "("); paren > 0 {
			label = strings.TrimSpace(label[:paren])
		}
		if label == "" {
			label = id
		}
		models = append(models, Model{
			ID:       id,
			Label:    label,
			Provider: "cursor",
			Default:  isDefault,
		})
	}
	return models
}

// discoverOpenclawAgents enumerates the pre-registered OpenClaw
// agents (which is where model selection actually lives in the
// OpenClaw world — each agent is bound to a model at `agents add`
// time). It tries structured JSON output first, falling back to a
// conservative text parser that rejects TUI decoration and section
// headers. On any ambiguity we return an empty list and let the
// creatable dropdown handle manual entry — a silently-wrong
// enumeration would be worse than none.
func discoverOpenclawAgents(ctx context.Context, runtimeCmd Command) ([]Model, error) {
	if runtimeCmd.Path == "" {
		runtimeCmd.Path = "openclaw"
	}
	if _, err := exec.LookPath(runtimeCmd.Path); err != nil {
		return []Model{}, nil
	}
	runCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	// Try JSON modes first. Different openclaw builds expose the
	// flag under different names; trying a couple is cheap.
	//
	// outputOwned, and this loop already has the salvage built in: a lingering
	// `openclaw-config` helper makes Wait report exec.ErrWaitDelay with the
	// catalog in the buffer, and `err != nil && len(out) == 0` lets a populated
	// buffer through to the parse. The parse is the real gate — a truncated list
	// does not unmarshal, so a short catalog cannot be mistaken for the real one.
	//
	// Not the collector in run_collect_quiet.go: it returns on the direct child's
	// exit, and a wrapper that exits before the real CLI has printed would have
	// its catalog killed mid-write. Pipe EOF is the signal that no more output is
	// coming. See detectCLIVersion.
	for _, jsonArgs := range [][]string{
		{"agents", "list", "--json"},
		{"agents", "list", "--output", "json"},
		{"agents", "list", "-o", "json"},
	} {
		cmd := runtimeCmd.exec(runCtx, jsonArgs...)
		hideAgentWindow(cmd)
		out, err := outputOwned(cmd, runtimeCmd.logger)
		if err != nil && len(out) == 0 {
			continue
		}
		if models, ok := parseOpenclawAgentsJSON(out); ok {
			return models, nil
		}
	}

	// Text fallback. Be strict — the default output is a decorated
	// banner with box-drawing and section headers, and picking up
	// the wrong tokens produces nonsense entries like "Identity:".
	cmd := runtimeCmd.exec(runCtx, "agents", "list")
	hideAgentWindow(cmd)
	out, err := outputOwned(cmd, runtimeCmd.logger)
	if err != nil && len(out) == 0 {
		return []Model{}, nil
	}
	return parseOpenclawAgents(string(out)), nil
}

// openclawAgentEntry is the shape parseOpenclawAgentsJSON expects
// from `openclaw agents list --json`. `id` is the routing key
// passed to `openclaw agent --agent <id>`; `name` is the human
// display label set via `openclaw agents set-identity --name` and
// is only used to enrich the dropdown label. The two are not
// interchangeable — see openclawEntriesToModels for the mapping.
// Older openclaw versions may emit only `name`; in that case we
// fall back to using it as the id for backward compatibility.
// `model` is optional and only used to enrich the dropdown label.
type openclawAgentEntry struct {
	Name  string `json:"name"`
	ID    string `json:"id"`
	Model string `json:"model"`
}

// parseOpenclawAgentsJSON accepts `openclaw agents list --json`-style
// output. It handles two common shapes: a top-level array, or an
// object with an `agents` key whose value is an array. Returns
// ok=false if the input isn't valid JSON in either shape.
func parseOpenclawAgentsJSON(raw []byte) ([]Model, bool) {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil, false
	}

	var flat []openclawAgentEntry
	if err := json.Unmarshal(raw, &flat); err == nil {
		return openclawEntriesToModels(flat), true
	}

	var wrapped struct {
		Agents []openclawAgentEntry `json:"agents"`
	}
	if err := json.Unmarshal(raw, &wrapped); err == nil && wrapped.Agents != nil {
		return openclawEntriesToModels(wrapped.Agents), true
	}

	return nil, false
}

func openclawEntriesToModels(entries []openclawAgentEntry) []Model {
	models := make([]Model, 0, len(entries))
	seen := map[string]bool{}
	for _, e := range entries {
		// Use ID as the model identifier because openclaw resolves
		// --agent by id, not by display name. Names may contain spaces
		// (e.g. "Sub2API OPS") which openclaw's normalizeAgentId would
		// mangle into a different string ("sub2api-ops"), causing a
		// lookup miss and "no parseable output" errors.
		id := e.ID
		if id == "" {
			id = e.Name
		}
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		displayName := e.Name
		if displayName == "" {
			displayName = id
		}
		label := displayName
		if e.Model != "" {
			label = displayName + " (" + e.Model + ")"
		}
		models = append(models, Model{ID: id, Label: label, Provider: "openclaw"})
	}
	return models
}

// parseOpenclawAgents extracts agent names from the text output of
// `openclaw agents list`. The default CLI output is a decorated
// banner — section headers ending in `:`, box-drawing characters,
// and single-character icons — so we only accept lines that look
// like a proper `<name> <model>` row: at least two whitespace-
// separated tokens, both made of safe identifier characters, and
// neither ending in `:`. Anything else is discarded to avoid
// surfacing "Identity:" or `◇` as selectable models.
func parseOpenclawAgents(output string) []Model {
	scanner := bufio.NewScanner(strings.NewReader(output))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	var models []Model
	seen := map[string]bool{}
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name, model := fields[0], fields[1]
		if !isOpenclawIdentifier(name) || !isOpenclawIdentifier(model) {
			continue
		}
		if seen[name] {
			continue
		}
		seen[name] = true
		models = append(models, Model{
			ID:       name,
			Label:    name + " (" + model + ")",
			Provider: "openclaw",
		})
	}
	return models
}

// isOpenclawIdentifier reports whether s looks like a valid
// agent-name or model-id token: starts with a letter, contains only
// identifier-safe characters, and isn't a section header
// (trailing colon). Rejects TUI decoration like `│`, `╭`, `◇`, `|`.
func isOpenclawIdentifier(s string) bool {
	if s == "" || strings.HasSuffix(s, ":") {
		return false
	}
	first := s[0]
	if !((first >= 'a' && first <= 'z') || (first >= 'A' && first <= 'Z')) {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '-' || r == '_' || r == '.' || r == '/':
		default:
			return false
		}
	}
	return true
}

// ── CodeBuddy model discovery ──

// discoverCodebuddyModels asks CodeBuddy for its catalog over ACP
// (`codebuddy --acp`), the same handshake Copilot / Kimi / Reasonix / Kiro / Qoder / Grok /
// TRAE already use. `session/new` answers with a structured catalog under
// `models.availableModels` plus a `currentModelId`, which is what the shared
// parseACPSessionNewModels reads.
//
// This replaces scraping the `--model` line out of `codebuddy --help` (MUL-5549).
// The help text carried IDs and nothing else, so labels had to be guessed from
// the ID and produced names CodeBuddy does not use ("Kimi K3 1" for what the CLI
// calls Kimi-K3, "Deepseek V3 2 Volc" for DeepSeek-V3.2), the default model was
// a "first entry wins" guess rather than the advertised currentModelId, and the
// effort catalog needed a second regex over the same output. Measured against
// CodeBuddy 2.130.0 the handshake is also markedly faster than --help — which
// matters because that command is slow enough to have been the prime suspect for
// the timeouts behind #6180.
//
// Falls back to the static catalog (marked Fallback, so it can never be cached
// as authoritative) when the handshake fails — including the not-logged-in case,
// where session/new may legitimately refuse.
func discoverCodebuddyModels(ctx context.Context, runtimeCmd Command) (Catalog, error) {
	models, err := discoverACPModels(ctx, runtimeCmd, acpDiscoveryProvider{
		defaultBin:   "codebuddy",
		clientName:   "multica-model-discovery",
		tmpdirPrefix: "multica-codebuddy-discovery-",
		acpArgs:      []string{"--acp"},
		strictErrors: true,
		annotate:     annotateCodebuddyThinkingFromACP,
	})
	if err != nil || len(models) == 0 {
		if err != nil {
			slog.Debug("codebuddy model discovery fell back to static catalog", "error", err)
		}
		return codebuddyFallbackCatalog(), nil
	}
	// Same post-pass Copilot runs: the ACP payload carries no vendor, and
	// acpModelEntry can only recover one from a `vendor:model` id. CodeBuddy's
	// ids are bare (`glm-5.2`, `kimi-k3-1`), so without this every model lands
	// in one unlabelled group instead of the Zhipu / Kimi / DeepSeek sections
	// the picker renders from Provider.
	for i := range models {
		if models[i].Provider == "" {
			models[i].Provider = codebuddyModelProvider(models[i].ID)
		}
	}
	return Catalog{Models: models}, nil
}

// codebuddyModelProvider infers a vendor from a CodeBuddy model ID prefix.
// CodeBuddy aggregates several vendors under its own account, and neither the
// ACP catalog nor the static fallback carries a vendor field, so the ID prefix
// is the only signal available for grouping the picker.
func codebuddyModelProvider(id string) string {
	switch {
	case strings.HasPrefix(id, "claude-"):
		return "anthropic"
	case strings.HasPrefix(id, "gemini-"):
		return "google"
	case strings.HasPrefix(id, "gpt-"):
		return "openai"
	case strings.HasPrefix(id, "glm-"):
		return "zhipu"
	case strings.HasPrefix(id, "minimax-"):
		return "minimax"
	case strings.HasPrefix(id, "kimi-"):
		return "kimi"
	case len(id) >= 3 && id[0] == 'h' && id[1] == 'y' && id[2] >= '0' && id[2] <= '9':
		return "hunyuan"
	case strings.HasPrefix(id, "deepseek-"):
		return "deepseek"
	default:
		return ""
	}
}

// codebuddyFallbackCatalog is the static stand-in for a failed discovery. It
// applies the static effort levels locally rather than probing again: whatever
// broke the ACP handshake (binary missing, CLI not logged in, timeout) would
// break a second attempt too.
func codebuddyFallbackCatalog() Catalog {
	models := codebuddyStaticModels()
	applyCodebuddyStaticThinking(models)
	return Catalog{Models: models, Fallback: true}
}

// codebuddyStaticModels is the fallback catalog when ACP discovery fails
// (binary missing, CLI not logged in, handshake timeout).
//
// These IDs do not overlap CodeBuddy's real catalog at all, so this list is a
// last-resort affordance to keep the picker usable, never an answer. It is
// always returned marked Fallback so it cannot be cached as authoritative
// (MUL-5549).
func codebuddyStaticModels() []Model {
	return []Model{
		{ID: "claude-sonnet-4.6", Label: "Claude Sonnet 4.6", Provider: "anthropic", Default: true},
		{ID: "claude-opus-4.7", Label: "Claude Opus 4.7", Provider: "anthropic"},
		{ID: "gemini-3.1-pro", Label: "Gemini 3.1 Pro", Provider: "google"},
		{ID: "gpt-5.5", Label: "GPT 5.5", Provider: "openai"},
		{ID: "deepseek-v3-2-volc-ioa", Label: "Deepseek V3 2 Volc IOA", Provider: "deepseek"},
	}
}

// discoverDimModels enumerates the model catalog from a Dim ACP session/new
// handshake. Dim (dimcode) advertises models.availableModels; enumeration
// requires a logged-in dim (OAuth). On any failure the caller falls back to
// the manual-entry field.
func discoverDimModels(ctx context.Context, runtimeCmd Command) (Catalog, error) {
	models, err := discoverACPModels(ctx, runtimeCmd, acpDiscoveryProvider{
		defaultBin:   "dim",
		clientName:   "multica-model-discovery",
		tmpdirPrefix: "multica-dim-discovery-",
		acpArgs:      []string{"acp"},
	})
	if err != nil || len(models) == 0 {
		if err != nil {
			slog.Debug("dim model discovery failed; falling back to manual entry", "error", err)
		}
		return Catalog{Models: []Model{}, Fallback: true}, nil
	}
	return Catalog{Models: models}, nil
}
