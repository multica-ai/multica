package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
)

// acp_effort.go holds the provider-neutral half of ACP reasoning-effort
// support: locating the effort selector a backend advertises in its
// `session/new` response, turning it into a model catalog, and pushing a
// persisted level back onto a live session.
//
// ACP gives us two generic primitives — `configOptions` on the session/new
// result and `session/set_config_option` — so discovery and application are
// the same shape for every backend. What the protocol does NOT standardise is
// the part that still needs convention here:
//
//   - Semantics. There is no "this option is reasoning effort" marker, so the
//     selector is matched by id/category against acpEffortOptionIDs.
//   - Vocabulary. reasonix advertises auto|disabled|low|high|max, Codex
//     none|minimal|…|ultra. We pass tokens through verbatim (MUL-2339) rather
//     than flattening them onto a shared enum.
//   - Whether setting it does anything. The protocol says a client MAY set an
//     option; it does not say the agent must act on it. Kimi ≤0.28.1 and
//     Hermes v0.18.2 both accept a level and leave the session unchanged
//     (see discoverKimiModels and ThinkingControlSupported). That is why
//     applyACPEffortOption reads the value back instead of assuming success,
//     and why a runtime only reaches this path once its Execute opts in.

// acpEffortOptionIDs are the option id / category tokens that mark a
// reasoning-effort selector. reasonix advertises id `effort` under category
// `thought_level`; CodeBuddy and jcode advertise `thought_level`. Matching
// either field keeps both shapes working without a per-runtime table.
var acpEffortOptionIDs = map[string]bool{
	"effort":        true,
	"thought_level": true,
}

// acpEffortOption is the effort selector one backend advertised.
type acpEffortOption struct {
	// ConfigID is what session/set_config_option must be given. It is NOT
	// interchangeable across backends — reasonix uses `effort`, CodeBuddy
	// `thought_level`, Kimi `thinking` — so it is read from the session rather
	// than hard-coded per runtime.
	ConfigID string
	// CurrentValue is the level the session starts on; "" when the backend
	// does not report one.
	CurrentValue string
	// Choices are the advertised levels in advertised order. Labels come from
	// the backend's own `name` field so the picker reads the way that CLI's
	// own UI does.
	Choices []ThinkingLevel
}

// supports reports whether value is one of the advertised choices.
func (o acpEffortOption) supports(value string) bool {
	for _, choice := range o.Choices {
		if choice.Value == value {
			return true
		}
	}
	return false
}

// values returns the advertised tokens, order preserved.
func (o acpEffortOption) values() []string {
	out := make([]string, 0, len(o.Choices))
	for _, choice := range o.Choices {
		out = append(out, choice.Value)
	}
	return out
}

// parseACPEffortOption extracts the effort selector from an ACP session/new (or
// session/resume) result. Reports false when the response carries no
// recognisable option, which every caller treats as "this runtime has no
// effort dial" rather than as an error.
//
// Values are taken verbatim: the CLI owns its vocabulary, and a whitelist here
// would silently drop levels a backend genuinely accepts. Callers that must
// narrow the set — CodeBuddy, whose `--effort` flag rejects a session-only
// choice the ACP surface still advertises — apply their own overlay on top.
func parseACPEffortOption(raw json.RawMessage) (acpEffortOption, bool) {
	type acpChoice struct {
		Value string `json:"value"`
		Name  string `json:"name"`
	}
	type acpOption struct {
		ID                string      `json:"id"`
		Category          string      `json:"category"`
		CurrentValue      string      `json:"currentValue"`
		CurrentValueSnake string      `json:"current_value"`
		Options           []acpChoice `json:"options"`
	}
	var resp struct {
		ConfigOptions      []acpOption `json:"configOptions"`
		ConfigOptionsSnake []acpOption `json:"config_options"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		return acpEffortOption{}, false
	}
	options := resp.ConfigOptions
	if len(options) == 0 {
		options = resp.ConfigOptionsSnake
	}

	for _, opt := range options {
		id := strings.TrimSpace(opt.ID)
		if !acpEffortOptionIDs[strings.ToLower(id)] &&
			!acpEffortOptionIDs[strings.ToLower(strings.TrimSpace(opt.Category))] {
			continue
		}
		// An option we can read but not address is useless: without an id
		// there is nothing to send back to session/set_config_option.
		if id == "" {
			continue
		}
		result := acpEffortOption{ConfigID: id}
		seen := map[string]bool{}
		for _, choice := range opt.Options {
			value := strings.TrimSpace(choice.Value)
			if value == "" || seen[value] {
				continue
			}
			seen[value] = true
			label := strings.TrimSpace(choice.Name)
			if label == "" {
				label = strings.Title(value) //nolint:staticcheck
			}
			result.Choices = append(result.Choices, ThinkingLevel{Value: value, Label: label})
		}
		current := strings.TrimSpace(opt.CurrentValue)
		if current == "" {
			current = strings.TrimSpace(opt.CurrentValueSnake)
		}
		// Only echo a default we also advertise. A currentValue outside the
		// choice list (CodeBuddy's `enabled`) becomes an empty DefaultLevel,
		// which the UI renders as a generic "Default" instead of a level the
		// picker cannot offer.
		if result.supports(current) {
			result.CurrentValue = current
		}
		return result, true
	}
	return acpEffortOption{}, false
}

// annotateACPThinkingForSessionModel fills in the effort catalog for the model
// the session is currently on, from the SAME session/new response the models
// came from, so the catalog costs no extra process.
//
// ONLY that model is annotated, and this is the load-bearing part. A session's
// configOptions describe the session's *current* configuration, and the ACP
// session-config RFD lets options depend on each other: change the model and
// the effort option can change vocabulary or disappear. reasonix v1.21.5 does
// exactly that — `SessionConfigState` resolves the provider entry for the
// current model and derives the catalog with `EffortCapabilityForEntry`, so
// `deepseek-v4-flash` advertises `low` while `deepseek-v4-pro` does not, GLM /
// OpenAI / MiniMax / Ollama Cloud each carry their own vocabulary, and a model
// whose protocol resolves to none gets no effort option at all.
//
// Copying one model's catalog onto its siblings therefore invents levels the
// runtime will refuse: the picker would offer `low` on pro, ValidateThinkingLevel
// would wave it through, and the task would silently run at the default — the
// exact fake switch this whole path exists to prevent.
//
// Other models stay nil unless discovery explicitly probes them after switching.
func annotateACPThinkingForSessionModel(models []Model, sessionResult json.RawMessage) {
	thinking := acpModelThinking(sessionResult)
	for i := range models {
		// Default is set from the session's advertised currentModelId, so it
		// marks the one model this catalog actually describes. If nothing is
		// marked, annotate nothing rather than guessing.
		if models[i].Default {
			models[i].Thinking = thinking
		}
	}
}

// acpModelThinking is the effort catalog one ACP session state advertises, or
// nil when it advertises none.
func acpModelThinking(raw json.RawMessage) *ModelThinking {
	option, ok := parseACPEffortOption(raw)
	if !ok || len(option.Choices) == 0 {
		return nil
	}
	return &ModelThinking{SupportedLevels: option.Choices, DefaultLevel: option.CurrentValue}
}

func hasACPConfigOptions(raw json.RawMessage) bool {
	var result map[string]json.RawMessage
	if json.Unmarshal(raw, &result) != nil {
		return false
	}
	_, camel := result["configOptions"]
	_, snake := result["config_options"]
	return camel || snake
}

// acpOptionsAfterModelSwitch returns the session's configOptions as they
// stand once session/set_model has run, or nil when the runtime exposed none
// and the caller's pre-switch view is therefore stale.
//
// Two correlated sources, in order: the set_model response when it carries
// configOptions, otherwise a re-read through the advertised `model` selector,
// since session/set_config_option echoes the full configuration. The
// config_option_update notification some runtimes publish instead is never
// used: it is uncorrelated, may land after the response, and can still
// describe the previous model.
func acpOptionsAfterModelSwitch(ctx context.Context, request acpRequestFn, sessionID, modelID string, session, switched json.RawMessage) (json.RawMessage, error) {
	if hasACPConfigOptions(switched) {
		return switched, nil
	}
	if _, ok := findACPConfigOption(session, "model"); !ok {
		return nil, nil
	}
	refreshed, err := request(ctx, "session/set_config_option", map[string]any{
		"sessionId": sessionID, "configId": "model", "value": modelID,
	})
	if err != nil || !hasACPConfigOptions(refreshed) {
		return nil, err
	}
	return refreshed, nil
}

// isACPRPCError reports whether err is a JSON-RPC error frame — the runtime
// answered with a definite refusal — rather than a transport failure or a
// timeout, which say nothing about what was asked.
func isACPRPCError(err error) bool {
	var rpcErr *acpRPCError
	return errors.As(err, &rpcErr)
}

// isACPMethodNotFound reports whether err is the -32601 a runtime answers for
// a method it does not dispatch.
func isACPMethodNotFound(err error) bool {
	var rpcErr *acpRPCError
	return errors.As(err, &rpcErr) && rpcErr.Code == -32601
}

// probeACPModelEffort fills in the effort catalog for every model other than
// the session's current one by switching the throwaway discovery session onto
// each and reading the options it advertises there — the per-model read that
// annotateACPThinkingForSessionModel cannot do from a single response. A model
// whose switch yields no options keeps a nil Thinking rather than borrowing a
// sibling's levels. A session with no configOptions at all is
// skipped outright: switching models there cannot surface a catalog.
//
// A runtime without session/set_model is switched through the `model` config
// option it advertises instead, so both call shapes share this one budget and
// this one result handling.
//
// It returns the model ids the runtime refused outright (a JSON-RPC error) and
// whether any switch failed for a reason that leaves the catalog unknown.
func probeACPModelEffort(ctx context.Context, request acpRequestFn, sessionResult json.RawMessage, models []Model) (rejected []string, incomplete bool) {
	sessionID := extractACPSessionID(sessionResult)
	if sessionID == "" || !hasACPConfigOptions(sessionResult) {
		return nil, false
	}
	_, hasModelOption := findACPConfigOption(sessionResult, "model")
	for i := range models {
		if models[i].Default {
			continue
		}
		if ctx.Err() != nil {
			return rejected, incomplete
		}
		switched, err := request(ctx, "session/set_model", map[string]any{
			"sessionId": sessionID, "modelId": models[i].ID,
		})
		if err != nil && hasModelOption && isACPMethodNotFound(err) {
			switched, err = request(ctx, "session/set_config_option", map[string]any{
				"sessionId": sessionID, "configId": "model", "value": models[i].ID,
			})
		}
		if err != nil {
			if isACPRPCError(err) {
				rejected = append(rejected, models[i].ID)
			} else {
				incomplete = true
			}
			continue
		}
		options, err := acpOptionsAfterModelSwitch(ctx, request, sessionID, models[i].ID, sessionResult, switched)
		if err != nil {
			incomplete = true
			continue
		}
		models[i].Thinking = acpModelThinking(options)
	}
	return rejected, incomplete
}

// acpRequestFn is the ACP JSON-RPC call each backend's client already exposes.
// Taking it as a function keeps this helper independent of which client struct
// a given backend spawned.
type acpRequestFn func(ctx context.Context, method string, params any) (json.RawMessage, error)

// applyACPEffortOption pushes a persisted thinking level onto a live ACP
// session using the selector that session advertised. It returns a reason
// for the transcript only when the level was skipped, rejected or confirmed
// at a different value. A missing read-back alone is inconclusive.
//
// A configuration failure never blocks the prompt. On a request error the
// session keeps the CLI default or, on resume, the previous turn's level.
//
// The read-back is worth doing but it is NOT proof the level took effect. It
// confirms one thing only: that the session's own configOptions now report the
// value we asked for. It catches a runtime that accepts the call and leaves the
// setting where it was — Kimi ≤0.28.1 confirms "on" after being set to "max" —
// but a runtime could equally echo the new value and still not thread it into
// the provider request. Nothing observable on this wire distinguishes that.
// Knowing a runtime actually honours the setting comes from checking its source
// or a real run, which is what admission to acpCatalogThinkingProviders means;
// the read-back is runtime confirmation and diagnostics on top of that.
//
// stateIsCurrent says whether sessionResult still describes the session as it
// is right now. It does not after a model switch: ACP options may depend on
// each other, so the effort vocabulary advertised for the model the session
// opened on can differ from the one it is on after session/set_model — and
// reasonix returns an empty result from set_model, publishing the refreshed
// options only through a config_option_update notification that the shared
// client drops. When the state is stale we skip the local vocabulary check
// rather than test the level against the wrong model's list, send the request,
// and let the runtime's own answer decide.
func applyACPEffortOption(
	ctx context.Context,
	request acpRequestFn,
	backend string,
	logger *slog.Logger,
	sessionID string,
	sessionResult json.RawMessage,
	level string,
	stateIsCurrent bool,
) string {
	if level == "" {
		return ""
	}
	if logger == nil {
		logger = slog.Default()
	}

	option, ok := parseACPEffortOption(sessionResult)
	if !ok || len(option.Choices) == 0 {
		// The agent carries a level the server accepted against a previously
		// discovered catalog, but this session advertises none. A CLI
		// downgrade, a different account, or a model without the dial all land
		// here. Without an option id there is nothing to address, so there is
		// no request to send even speculatively.
		logger.Warn("session advertises no reasoning-effort option; sending the prompt without it",
			"backend", backend,
			"requested_level", level,
		)
		return "the session does not advertise thinking-level control"
	}
	if stateIsCurrent && !option.supports(level) {
		// Sending an unadvertised token invites a hard error from the backend
		// on a call whose failure we deliberately swallow. Skipping keeps the
		// session on a level it actually understands. Only trustworthy while
		// the advertised list still describes the live session — see
		// stateIsCurrent.
		logger.Warn("session does not advertise the requested reasoning effort; sending the prompt without it",
			"backend", backend,
			"config_id", option.ConfigID,
			"requested_level", level,
			"advertised_levels", strings.Join(option.values(), ","),
		)
		return "the selected model does not support this thinking level"
	}

	result, err := request(ctx, "session/set_config_option", map[string]any{
		"sessionId": sessionID,
		"configId":  option.ConfigID,
		"value":     level,
	})
	if err != nil {
		logger.Warn("runtime rejected the reasoning effort request; sending the prompt anyway",
			"backend", backend,
			"config_id", option.ConfigID,
			"requested_level", level,
			"effective_level", "unchanged",
			"error", err,
		)
		return "the runtime rejected the thinking level"
	}

	effectiveLevel, confirmed := acpConfigOptionCurrentValue(result, option.ConfigID)
	if !confirmed || effectiveLevel != level {
		if !confirmed {
			effectiveLevel = "unknown"
		}
		logger.Warn("runtime did not confirm the requested reasoning effort; sending the prompt anyway",
			"backend", backend,
			"config_id", option.ConfigID,
			"requested_level", level,
			"effective_level", effectiveLevel,
		)
		if confirmed {
			return fmt.Sprintf("the runtime confirmed %q instead", effectiveLevel)
		}
		return ""
	}
	logger.Info("session reasoning effort confirmed",
		"backend", backend,
		"config_id", option.ConfigID,
		"level", effectiveLevel,
	)
	return ""
}
