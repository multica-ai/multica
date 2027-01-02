package agent

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

type cursorACPConfigChoice struct {
	Value string `json:"value"`
	Name  string `json:"name"`
}

type cursorACPConfigOption struct {
	ID                string                  `json:"id"`
	Name              string                  `json:"name"`
	Category          string                  `json:"category"`
	CurrentValue      string                  `json:"currentValue"`
	CurrentValueSnake string                  `json:"current_value"`
	Options           []cursorACPConfigChoice `json:"options"`
}

func (o cursorACPConfigOption) currentValue() string {
	if v := strings.TrimSpace(o.CurrentValue); v != "" {
		return v
	}
	return strings.TrimSpace(o.CurrentValueSnake)
}

func parseCursorACPConfigOptions(raw json.RawMessage) []cursorACPConfigOption {
	var resp struct {
		ConfigOptions      []cursorACPConfigOption `json:"configOptions"`
		ConfigOptionsSnake []cursorACPConfigOption `json:"config_options"`
	}
	if len(raw) == 0 || json.Unmarshal(raw, &resp) != nil {
		return nil
	}
	if len(resp.ConfigOptions) > 0 {
		return resp.ConfigOptions
	}
	return resp.ConfigOptionsSnake
}

func findCursorACPConfigOption(options []cursorACPConfigOption, id string) (cursorACPConfigOption, bool) {
	for _, opt := range options {
		if strings.EqualFold(strings.TrimSpace(opt.ID), id) {
			return opt, true
		}
	}
	return cursorACPConfigOption{}, false
}

func isCursorACPBooleanToggle(opt cursorACPConfigOption) bool {
	if strings.EqualFold(strings.TrimSpace(opt.ID), "thinking") {
		return true
	}
	if len(opt.Options) == 0 || len(opt.Options) > 2 {
		return false
	}
	allBool := true
	for _, choice := range opt.Options {
		switch strings.ToLower(strings.TrimSpace(choice.Value)) {
		case "true", "false", "on", "off":
		default:
			allBool = false
		}
	}
	return allBool
}

func findCursorACPThinkingToggleOption(options []cursorACPConfigOption) (cursorACPConfigOption, bool) {
	opt, ok := findCursorACPConfigOption(options, "thinking")
	if !ok {
		return cursorACPConfigOption{}, false
	}
	var hasTrue, hasFalse bool
	for _, choice := range opt.Options {
		switch strings.TrimSpace(choice.Value) {
		case "true":
			hasTrue = true
		case "false":
			hasFalse = true
		}
	}
	if !hasTrue || !hasFalse {
		return cursorACPConfigOption{}, false
	}
	return opt, true
}

// findCursorACPEffortOption locates the reasoning-effort selector among
// Cursor's parameterized configOptions.
//
// Models with a separate thinking toggle (such as claude-opus-5) emit BOTH
// `id:"thinking"` (`[false,true]`) and `id:"effort"` (`[low..max]`) under
// `category:"thought_level"`. Boolean toggles are skipped so the effort dial is
// always selected.
func findCursorACPEffortOption(options []cursorACPConfigOption) (cursorACPConfigOption, bool) {
	for _, opt := range options {
		if strings.TrimSpace(opt.ID) == "" || isCursorACPBooleanToggle(opt) {
			continue
		}
		if strings.EqualFold(strings.TrimSpace(opt.Category), "thought_level") {
			return opt, true
		}
		switch strings.ToLower(strings.TrimSpace(opt.ID)) {
		case "reasoning", "effort", "reasoning_effort", "thought_level":
			return opt, true
		}
	}
	return cursorACPConfigOption{}, false
}

func isCursorACPReservedSessionOptionID(id string) bool {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "model", "mode":
		return true
	default:
		return false
	}
}

func isCursorACPModelParameterOption(opt cursorACPConfigOption) bool {
	if isCursorACPReservedSessionOptionID(opt.ID) {
		return false
	}
	cat := strings.ToLower(strings.TrimSpace(opt.Category))
	if cat == "model" || cat == "mode" {
		return false
	}
	if cat != "" && cat != "model_config" && cat != "thought_level" {
		return false
	}
	return true
}

func matchCursorACPOptionValue(opt cursorACPConfigOption, value string, isEffort bool) (string, bool) {
	target := strings.TrimSpace(value)
	if target == "" {
		return "", false
	}
	hasValue := func(candidate string) (string, bool) {
		for _, choice := range opt.Options {
			trimmed := strings.TrimSpace(choice.Value)
			if trimmed == candidate {
				return trimmed, true
			}
		}
		return "", false
	}
	if matched, ok := hasValue(target); ok {
		return matched, true
	}
	if isEffort {
		switch target {
		case "xhigh":
			return hasValue("extra-high")
		case "extra-high":
			return hasValue("xhigh")
		}
	}
	return "", false
}

// cursorACPSupportsParameterized reports whether a Cursor ACP session/new or
// session/load response was produced in parameterized model picker mode rather
// than legacy exploded-variant mode or a bare models-only mock.
func cursorACPSupportsParameterized(sessionResult json.RawMessage) bool {
	modelOpt, ok := findCursorACPConfigOption(parseCursorACPConfigOptions(sessionResult), "model")
	if !ok || len(modelOpt.Options) == 0 {
		return false
	}
	for _, choice := range modelOpt.Options {
		v := strings.TrimSpace(choice.Value)
		if strings.Contains(v, "[") && strings.HasSuffix(v, "]") {
			return false
		}
	}
	return true
}

type cursorACPSelectionKind int

const (
	cursorSelectionBaseModel cursorACPSelectionKind = iota
	cursorSelectionFlatVariant
	cursorSelectionBracket
)

type cursorACPParamUpdate struct {
	ConfigID string
	Value    string
}

type cursorACPModelPlan struct {
	Kind              cursorACPSelectionKind
	BaseModelID       string
	HasFast           bool
	HasThinking       bool
	Effort            string
	AllowImplicitHigh bool
	ExplicitParams    []cursorACPParamUpdate
}

var cursorLegacyClaudeSlugRe = regexp.MustCompile(`^claude-(\d+(?:\.\d+)?)-(opus|sonnet|haiku)(.*)$`)

var cursorKnownEffortTokens = map[string]bool{
	"none":       true,
	"minimal":    true,
	"low":        true,
	"medium":     true,
	"high":       true,
	"xhigh":      true,
	"extra-high": true,
	"max":        true,
}

func resolveCursorBaseModelAlias(baseRaw string, available map[string]bool) (string, bool) {
	if available[baseRaw] {
		return baseRaw, true
	}
	if baseRaw == "auto" && available["default"] {
		return "default", true
	}
	if baseRaw == "composer-2" && available["composer-2.5"] {
		return "composer-2.5", true
	}
	if strings.HasPrefix(baseRaw, "cursor-") {
		trimmed := strings.TrimPrefix(baseRaw, "cursor-")
		if available[trimmed] {
			return trimmed, true
		}
	}
	if m := cursorLegacyClaudeSlugRe.FindStringSubmatch(baseRaw); len(m) == 4 && m[3] == "" {
		rewritten := "claude-" + m[2] + "-" + strings.ReplaceAll(m[1], ".", "-")
		if available[rewritten] {
			return rewritten, true
		}
	}
	return "", false
}

func parseCursorFlatModelSuffix(suffix string) (hasFast, hasThinking bool, effort string, ok bool) {
	if suffix == "" {
		return false, false, "", false
	}
	if suffix == "fast" {
		return true, false, "", true
	}
	remaining := suffix
	if strings.HasSuffix(remaining, "-fast") {
		hasFast = true
		remaining = strings.TrimSuffix(remaining, "-fast")
	}
	if remaining == "" {
		return false, false, "", false
	}
	rawParts := strings.Split(remaining, "-")
	tokens := make([]string, 0, len(rawParts))
	for i := 0; i < len(rawParts); i++ {
		if rawParts[i] == "" {
			return false, false, "", false
		}
		if i+1 < len(rawParts) && rawParts[i] == "extra" && rawParts[i+1] == "high" {
			tokens = append(tokens, "extra-high")
			i++
			continue
		}
		tokens = append(tokens, rawParts[i])
	}
	for _, tok := range tokens {
		switch {
		case tok == "thinking":
			if hasThinking {
				return false, false, "", false
			}
			hasThinking = true
		case cursorKnownEffortTokens[tok]:
			if effort != "" {
				return false, false, "", false
			}
			effort = tok
		default:
			return false, false, "", false
		}
	}
	return hasFast, hasThinking, effort, true
}

// resolveCursorACPParameterizedSelection maps a persisted Cursor model string
// (flat CLI slug, legacy alias, base model ID, or bracketed override) plus an
// optional thinkingLevel onto an ACP parameterized model switch plan.
func resolveCursorACPParameterizedSelection(sessionResult json.RawMessage, rawModel, thinkingLevel string) (cursorACPModelPlan, bool) {
	modelOpt, ok := findCursorACPConfigOption(parseCursorACPConfigOptions(sessionResult), "model")
	if !ok || len(modelOpt.Options) == 0 {
		return cursorACPModelPlan{}, false
	}
	available := make(map[string]bool, len(modelOpt.Options))
	availableIDs := make([]string, 0, len(modelOpt.Options))
	for _, choice := range modelOpt.Options {
		id := strings.TrimSpace(choice.Value)
		if id == "" || available[id] {
			continue
		}
		available[id] = true
		availableIDs = append(availableIDs, id)
	}
	// Prefer the longest matching base model ID when decomposing flat suffixes
	// (e.g. `claude-opus-5-5-low` over `claude-opus-5`).
	slices.SortFunc(availableIDs, func(a, b string) int {
		if len(a) != len(b) {
			return len(b) - len(a)
		}
		return strings.Compare(a, b)
	})

	rawModel = strings.TrimSpace(rawModel)
	thinkingLevel = strings.TrimSpace(thinkingLevel)
	if rawModel == "" {
		return cursorACPModelPlan{}, false
	}

	if idx := strings.Index(rawModel, "["); idx >= 0 {
		if idx == 0 || !strings.HasSuffix(rawModel, "]") {
			return cursorACPModelPlan{}, false
		}
		baseRaw := strings.TrimSpace(rawModel[:idx])
		baseID, ok := resolveCursorBaseModelAlias(baseRaw, available)
		if !ok {
			return cursorACPModelPlan{}, false
		}
		inner := strings.TrimSpace(rawModel[idx+1 : len(rawModel)-1])
		var params []cursorACPParamUpdate
		if inner != "" {
			seenKeys := make(map[string]bool)
			for _, part := range strings.Split(inner, ",") {
				k, v, hasEq := strings.Cut(part, "=")
				if !hasEq {
					return cursorACPModelPlan{}, false
				}
				k = strings.TrimSpace(k)
				v = strings.TrimSpace(v)
				if k == "" || v == "" {
					return cursorACPModelPlan{}, false
				}
				lowerK := strings.ToLower(k)
				if isCursorACPReservedSessionOptionID(lowerK) || seenKeys[lowerK] {
					return cursorACPModelPlan{}, false
				}
				seenKeys[lowerK] = true
				params = append(params, cursorACPParamUpdate{ConfigID: k, Value: v})
			}
		}
		return cursorACPModelPlan{
			Kind:           cursorSelectionBracket,
			BaseModelID:    baseID,
			ExplicitParams: params,
			Effort:         thinkingLevel,
		}, true
	}

	type candidate struct {
		slug           string
		aliasRewritten bool
	}
	candidates := []candidate{{slug: rawModel}}
	switch rawModel {
	case "auto":
		candidates = append(candidates, candidate{slug: "default"})
	case "composer-2":
		candidates = append(candidates, candidate{slug: "composer-2.5", aliasRewritten: true})
	case "composer-2-fast":
		candidates = append(candidates, candidate{slug: "composer-2.5-fast", aliasRewritten: true})
	}
	if strings.HasPrefix(rawModel, "cursor-") {
		candidates = append(candidates, candidate{
			slug:           strings.TrimPrefix(rawModel, "cursor-"),
			aliasRewritten: true,
		})
	}
	if m := cursorLegacyClaudeSlugRe.FindStringSubmatch(rawModel); len(m) == 4 {
		candidates = append(candidates, candidate{
			slug:           "claude-" + m[2] + "-" + strings.ReplaceAll(m[1], ".", "-") + m[3],
			aliasRewritten: true,
		})
	}

	for _, cand := range candidates {
		if available[cand.slug] {
			kind := cursorSelectionBaseModel
			if cand.aliasRewritten {
				kind = cursorSelectionFlatVariant
			}
			return cursorACPModelPlan{
				Kind:        kind,
				BaseModelID: cand.slug,
				Effort:      thinkingLevel,
			}, true
		}
		for _, baseID := range availableIDs {
			prefix := baseID + "-"
			if !strings.HasPrefix(cand.slug, prefix) {
				continue
			}
			suffix := strings.TrimPrefix(cand.slug, prefix)
			hasFast, hasThinking, effort, ok := parseCursorFlatModelSuffix(suffix)
			if !ok {
				continue
			}
			if effort == "" && thinkingLevel != "" {
				effort = thinkingLevel
			}
			return cursorACPModelPlan{
				Kind:              cursorSelectionFlatVariant,
				BaseModelID:       baseID,
				HasFast:           hasFast,
				HasThinking:       hasThinking,
				Effort:            effort,
				AllowImplicitHigh: rawModel == "claude-4.5-opus-high" || rawModel == "claude-4.5-opus-high-thinking",
			}, true
		}
	}

	return cursorACPModelPlan{}, false
}

// resolveParameterUpdates validates the plan against the configOptions returned
// after switching to BaseModelID and produces the ordered parameter updates.
func (p cursorACPModelPlan) resolveParameterUpdates(switched json.RawMessage) ([]cursorACPParamUpdate, error) {
	options := parseCursorACPConfigOptions(switched)
	if len(options) == 0 {
		return nil, fmt.Errorf("cursor ACP returned no configOptions after switching to %q", p.BaseModelID)
	}
	cur, ok := acpConfigOptionCurrentValue(switched, "model")
	if !ok || cur != p.BaseModelID {
		return nil, fmt.Errorf("cursor ACP did not confirm session model %q (got %q)", p.BaseModelID, cur)
	}

	var updates []cursorACPParamUpdate
	switch p.Kind {
	case cursorSelectionBracket:
		explicitIDs := make(map[string]bool, len(p.ExplicitParams))
		for _, ep := range p.ExplicitParams {
			opt, ok := findCursorACPConfigOption(options, ep.ConfigID)
			if !ok {
				return nil, fmt.Errorf("parameter %q is not supported by %q", ep.ConfigID, p.BaseModelID)
			}
			if !isCursorACPModelParameterOption(opt) {
				return nil, fmt.Errorf("option %q is not a model parameter for %q", ep.ConfigID, p.BaseModelID)
			}
			isEffort := strings.EqualFold(strings.TrimSpace(opt.Category), "thought_level") && !isCursorACPBooleanToggle(opt)
			matched, ok := matchCursorACPOptionValue(opt, ep.Value, isEffort)
			if !ok {
				return nil, fmt.Errorf("value %q is not supported for %q on %q", ep.Value, opt.ID, p.BaseModelID)
			}
			updates = append(updates, cursorACPParamUpdate{ConfigID: opt.ID, Value: matched})
			explicitIDs[strings.ToLower(strings.TrimSpace(opt.ID))] = true
		}
		if p.Effort != "" {
			effortOpt, hasEffortOpt := findCursorACPEffortOption(options)
			if !hasEffortOpt {
				return nil, fmt.Errorf("reasoning level %q is not supported by %q", p.Effort, p.BaseModelID)
			}
			if !explicitIDs[strings.ToLower(strings.TrimSpace(effortOpt.ID))] {
				matched, ok := matchCursorACPOptionValue(effortOpt, p.Effort, true)
				if !ok {
					return nil, fmt.Errorf("reasoning level %q is not supported by %q", p.Effort, p.BaseModelID)
				}
				updates = append(updates, cursorACPParamUpdate{ConfigID: effortOpt.ID, Value: matched})
			}
		}

	case cursorSelectionFlatVariant:
		thinkingOpt, hasThinkingOpt := findCursorACPThinkingToggleOption(options)
		if p.HasThinking {
			if !hasThinkingOpt {
				return nil, fmt.Errorf("thinking mode is not supported by %q", p.BaseModelID)
			}
			updates = append(updates, cursorACPParamUpdate{ConfigID: thinkingOpt.ID, Value: "true"})
		} else if hasThinkingOpt {
			updates = append(updates, cursorACPParamUpdate{ConfigID: thinkingOpt.ID, Value: "false"})
		}

		effortOpt, hasEffortOpt := findCursorACPEffortOption(options)
		if p.Effort != "" {
			if hasEffortOpt {
				matched, ok := matchCursorACPOptionValue(effortOpt, p.Effort, true)
				if !ok {
					return nil, fmt.Errorf("reasoning level %q is not supported by %q", p.Effort, p.BaseModelID)
				}
				updates = append(updates, cursorACPParamUpdate{ConfigID: effortOpt.ID, Value: matched})
			} else if !(p.AllowImplicitHigh && p.Effort == "high") {
				return nil, fmt.Errorf("reasoning level %q is not supported by %q", p.Effort, p.BaseModelID)
			}
		}

		fastOpt, hasFastOpt := findCursorACPConfigOption(options, "fast")
		if p.HasFast {
			if !hasFastOpt {
				return nil, fmt.Errorf("fast mode is not supported by %q", p.BaseModelID)
			}
			updates = append(updates, cursorACPParamUpdate{ConfigID: fastOpt.ID, Value: "true"})
		} else if hasFastOpt {
			updates = append(updates, cursorACPParamUpdate{ConfigID: fastOpt.ID, Value: "false"})
		}

	case cursorSelectionBaseModel:
		if p.BaseModelID != "default" {
			if fastOpt, hasFastOpt := findCursorACPConfigOption(options, "fast"); hasFastOpt {
				updates = append(updates, cursorACPParamUpdate{ConfigID: fastOpt.ID, Value: "false"})
			}
		}
		if p.Effort != "" {
			effortOpt, hasEffortOpt := findCursorACPEffortOption(options)
			if !hasEffortOpt {
				return nil, fmt.Errorf("reasoning level %q is not supported by %q", p.Effort, p.BaseModelID)
			}
			matched, ok := matchCursorACPOptionValue(effortOpt, p.Effort, true)
			if !ok {
				return nil, fmt.Errorf("reasoning level %q is not supported by %q", p.Effort, p.BaseModelID)
			}
			updates = append(updates, cursorACPParamUpdate{ConfigID: effortOpt.ID, Value: matched})
		}
	}

	return updates, nil
}

// verifyCursorACPFinalConfig verifies that the latest ACP configOptions
// snapshot confirms both the target model (when non-empty) and every target
// parameter, catching missing current values and cross-parameter drift.
func verifyCursorACPFinalConfig(finalOptions json.RawMessage, expectedModel string, expectedParams []cursorACPParamUpdate) error {
	if expectedModel != "" {
		curModel, ok := acpConfigOptionCurrentValue(finalOptions, "model")
		if !ok || curModel != expectedModel {
			return fmt.Errorf("cursor ACP final config did not confirm model=%q (got %q)", expectedModel, curModel)
		}
	}
	for _, want := range expectedParams {
		curVal, ok := acpConfigOptionCurrentValue(finalOptions, want.ConfigID)
		if !ok || curVal != want.Value {
			return fmt.Errorf("cursor ACP final config did not confirm %s=%q (got %q)", want.ConfigID, want.Value, curVal)
		}
	}
	return nil
}
