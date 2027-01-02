package agent

import (
	"bytes"
	"encoding/json"
	"math"
	"sort"
	"strconv"
	"strings"
)

// qoderQuotaModelUsage holds one model entry from `result._meta.quota.model_usage`.
type qoderQuotaModelUsage struct {
	Model  string
	Tokens TokenUsage
}

// qoderQuotaUsage holds provider-specific quota metering parsed from a Qoder
// CLI (`qodercli` / `qoderclicn`) ACP `session/prompt` response under
// `result._meta.quota`.
type qoderQuotaUsage struct {
	TokenCount     TokenUsage
	ModelUsage     []qoderQuotaModelUsage
	TotalCredits   int64
	CreditsByModel map[string]int64
}

// parseQoderQuotaFromPromptResult extracts `_meta.quota` metering from a Qoder
// ACP `session/prompt` result payload. Malformed or negative values are ignored
// field-by-field so one bad entry cannot discard valid sibling data.
func parseQoderQuotaFromPromptResult(result json.RawMessage) qoderQuotaUsage {
	if len(result) == 0 || string(result) == "null" {
		return qoderQuotaUsage{}
	}
	var resp struct {
		Meta json.RawMessage `json:"_meta"`
	}
	if err := json.Unmarshal(result, &resp); err != nil || len(resp.Meta) == 0 || string(resp.Meta) == "null" {
		return qoderQuotaUsage{}
	}
	return parseQoderQuotaMeta(resp.Meta)
}

func parseQoderQuotaMeta(meta json.RawMessage) qoderQuotaUsage {
	var envelope struct {
		Quota json.RawMessage `json:"quota"`
	}
	if err := json.Unmarshal(meta, &envelope); err != nil || len(envelope.Quota) == 0 || string(envelope.Quota) == "null" {
		return qoderQuotaUsage{}
	}

	var raw struct {
		TokenCount     json.RawMessage            `json:"token_count"`
		ModelUsage     []json.RawMessage          `json:"model_usage"`
		TotalCredits   json.RawMessage            `json:"total_credits"`
		CreditsByModel map[string]json.RawMessage `json:"credits_by_model"`
	}
	if err := json.Unmarshal(envelope.Quota, &raw); err != nil {
		return qoderQuotaUsage{}
	}

	var out qoderQuotaUsage
	if len(raw.TokenCount) > 0 && string(raw.TokenCount) != "null" {
		out.TokenCount = parseACPTokenUsage(raw.TokenCount)
	}
	for _, item := range raw.ModelUsage {
		var entry struct {
			Model      string          `json:"model"`
			TokenCount json.RawMessage `json:"token_count"`
		}
		if err := json.Unmarshal(item, &entry); err != nil {
			continue
		}
		var tokens TokenUsage
		if len(entry.TokenCount) > 0 && string(entry.TokenCount) != "null" {
			tokens = parseACPTokenUsage(entry.TokenCount)
		}
		model := strings.TrimSpace(entry.Model)
		if model == "" && !acpTokenUsagePresent(tokens) {
			continue
		}
		out.ModelUsage = append(out.ModelUsage, qoderQuotaModelUsage{
			Model:  model,
			Tokens: tokens,
		})
	}
	out.TotalCredits = parseJSONCreditsMicros(raw.TotalCredits)
	for rawModel, rawCredits := range raw.CreditsByModel {
		micros := parseJSONCreditsMicros(rawCredits)
		if micros <= 0 {
			continue
		}
		if out.CreditsByModel == nil {
			out.CreditsByModel = make(map[string]int64, len(raw.CreditsByModel))
		}
		out.CreditsByModel[strings.TrimSpace(rawModel)] += micros
	}
	return out
}

func parseJSONCreditsMicros(raw json.RawMessage) int64 {
	if len(raw) == 0 || string(raw) == "null" {
		return 0
	}
	var n json.Number
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&n); err == nil {
		if value, err := n.Float64(); err == nil {
			return creditsToMicros(value)
		}
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		if value, err := strconv.ParseFloat(strings.TrimSpace(s), 64); err == nil {
			return creditsToMicros(value)
		}
	}
	return 0
}

func creditsToMicros(credits float64) int64 {
	if credits <= 0 || math.IsNaN(credits) || math.IsInf(credits, 0) {
		return 0
	}
	scaled := credits * CreditsMicrosPerCredit
	if scaled >= float64(math.MaxInt64) {
		return 0
	}
	return int64(math.Round(scaled))
}

func isPlaceholderQoderModel(model string) bool {
	m := strings.TrimSpace(model)
	return m == "" || strings.EqualFold(m, "auto") || strings.EqualFold(m, "unknown")
}

func resolveQoderFallbackModel(effectiveModel, promptMetaModel string, quota qoderQuotaUsage) string {
	effective := strings.TrimSpace(effectiveModel)
	if !isPlaceholderQoderModel(effective) {
		return effective
	}
	for _, entry := range quota.ModelUsage {
		if !isPlaceholderQoderModel(entry.Model) {
			return entry.Model
		}
	}
	if meta := strings.TrimSpace(promptMetaModel); !isPlaceholderQoderModel(meta) {
		return meta
	}
	if len(quota.CreditsByModel) > 0 {
		keys := make([]string, 0, len(quota.CreditsByModel))
		for k := range quota.CreditsByModel {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if !isPlaceholderQoderModel(k) {
				return k
			}
		}
	}
	if effective != "" {
		return effective
	}
	return "unknown"
}

func resolveQoderQuotaModelKey(model, fallbackModel string) string {
	m := strings.TrimSpace(model)
	if !isPlaceholderQoderModel(m) {
		return m
	}
	if !isPlaceholderQoderModel(fallbackModel) {
		return fallbackModel
	}
	if m != "" {
		return m
	}
	return fallbackModel
}

// buildQoderUsageMap reconciles standard ACP token usage with Qoder CLI's
// `_meta.quota` credits and actual executed model(s).
//
// When Qoder CN (`qoderclicn`) reports zero tokens and non-zero credits under
// `_meta.quota`, this produces per-model TokenUsage rows keyed by the actual
// model(s) from `credits_by_model` / `model_usage` (avoiding `"auto"` when the
// CLI tells us what ran) so the daemon records credits instead of skipping the
// run as unreported.
func buildQoderUsageMap(effectiveModel, promptMetaModel string, accumulated TokenUsage, quota qoderQuotaUsage) map[string]TokenUsage {
	fallbackModel := resolveQoderFallbackModel(effectiveModel, promptMetaModel, quota)
	byModel := make(map[string]TokenUsage)

	hasPerModelTokens := false
	for _, entry := range quota.ModelUsage {
		if !acpTokenUsagePresent(entry.Tokens) {
			continue
		}
		key := resolveQoderQuotaModelKey(entry.Model, fallbackModel)
		cur := byModel[key]
		cur.InputTokens += entry.Tokens.InputTokens
		cur.OutputTokens += entry.Tokens.OutputTokens
		cur.CacheReadTokens += entry.Tokens.CacheReadTokens
		cur.CacheWriteTokens += entry.Tokens.CacheWriteTokens
		byModel[key] = cur
		hasPerModelTokens = true
	}

	if len(quota.CreditsByModel) > 0 {
		for rawModel, micros := range quota.CreditsByModel {
			if micros <= 0 {
				continue
			}
			key := resolveQoderQuotaModelKey(rawModel, fallbackModel)
			cur := byModel[key]
			cur.CreditsMicros += micros
			byModel[key] = cur
		}
	} else if quota.TotalCredits > 0 {
		cur := byModel[fallbackModel]
		cur.CreditsMicros += quota.TotalCredits
		byModel[fallbackModel] = cur
	}

	agg := accumulated
	if !acpTokenUsagePresent(agg) && acpTokenUsagePresent(quota.TokenCount) {
		agg.InputTokens = quota.TokenCount.InputTokens
		agg.OutputTokens = quota.TokenCount.OutputTokens
		agg.CacheReadTokens = quota.TokenCount.CacheReadTokens
		agg.CacheWriteTokens = quota.TokenCount.CacheWriteTokens
	}

	if acpUsagePresent(agg) {
		target := fallbackModel
		if len(byModel) > 0 {
			if _, ok := byModel[fallbackModel]; !ok {
				keys := make([]string, 0, len(byModel))
				for k := range byModel {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				target = keys[0]
			}
		}
		cur := byModel[target]
		if !hasPerModelTokens {
			cur.InputTokens += agg.InputTokens
			cur.OutputTokens += agg.OutputTokens
			cur.CacheReadTokens += agg.CacheReadTokens
			cur.CacheWriteTokens += agg.CacheWriteTokens
		}
		if agg.CostUSDTicks > 0 {
			cur.CostUSDTicks += agg.CostUSDTicks
		}
		if cur.CreditsMicros == 0 && agg.CreditsMicros > 0 {
			cur.CreditsMicros = agg.CreditsMicros
		}
		byModel[target] = cur
	}

	for model, u := range byModel {
		if !acpUsagePresent(u) {
			delete(byModel, model)
		}
	}
	if len(byModel) == 0 {
		return nil
	}
	return byModel
}
