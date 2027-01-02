package agent

import (
	"encoding/json"
	"math"
	"strings"
)

// Qoder CN reports the turn's charge in the terminal prompt response. The
// standard ACP counters (including any notifications) still belong to the
// whole turn and must not be copied into every model's credit row.
func qoderUsage(usage TokenUsage, model string, result json.RawMessage) map[string]TokenUsage {
	if model == "" {
		model = "unknown"
	}
	var prompt struct {
		Meta struct {
			Quota struct {
				Total   json.RawMessage `json:"total_credits"`
				ByModel json.RawMessage `json:"credits_by_model"`
				Models  json.RawMessage `json:"model_usage"`
			} `json:"quota"`
		} `json:"_meta"`
	}
	if len(result) > 0 && json.Unmarshal(result, &prompt) == nil {
		quota := prompt.Meta.Quota
		if model == "unknown" || model == "auto" || model == "qoder:auto" {
			if actual := qoderSingleModel(quota.Models); actual != "" {
				model = actual
			}
		}
		total := qoderCreditsMicros(quota.Total)
		if rows := qoderCreditRows(quota.ByModel, model, total); len(rows) > 0 {
			if acpUsagePresent(usage) {
				if len(rows) == 1 {
					for name := range rows {
						model = name
					}
				}
				usage.CreditsMicros = rows[model].CreditsMicros
				rows[model] = usage
			}
			return rows
		}
		usage.CreditsMicros = total
	}
	if !acpUsagePresent(usage) && usage.CreditsMicros == 0 {
		return nil
	}
	return map[string]TokenUsage{model: usage}
}

// The total is a fallback, never an extra charge. If the breakdown is
// incomplete, use the total without guessing how to split it.
func qoderCreditRows(raw json.RawMessage, model string, total int64) map[string]TokenUsage {
	var amounts map[string]json.RawMessage
	if json.Unmarshal(raw, &amounts) != nil {
		return nil
	}
	rows := make(map[string]TokenUsage, len(amounts))
	var sum int64
	var largest string
	for name, value := range amounts {
		name = strings.TrimSpace(name)
		micros := qoderCreditsMicros(value)
		if name == "" || micros == 0 {
			continue
		}
		if micros > math.MaxInt64-sum {
			return nil
		}
		if name == "auto" || name == "qoder:auto" {
			name = model
		}
		row := rows[name]
		row.CreditsMicros += micros
		rows[name] = row
		sum += micros
		if current := rows[largest].CreditsMicros; row.CreditsMicros > current || (row.CreditsMicros == current && name < largest) {
			largest = name
		}
	}
	if total > 0 && total != sum {
		// Rounding each model and rounding their sum can differ by up to
		// half a microcredit per model. Reconcile that residue deterministically.
		delta := total - sum
		limit := int64(len(rows) / 2)
		row := rows[largest]
		if delta < -limit || delta > limit || row.CreditsMicros+delta <= 0 {
			return nil
		}
		row.CreditsMicros += delta
		rows[largest] = row
	}
	return rows
}

func qoderSingleModel(raw json.RawMessage) string {
	var models []struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(raw, &models) != nil {
		return ""
	}
	var single string
	for _, entry := range models {
		name := strings.TrimSpace(entry.Model)
		if name == "" || name == "auto" || name == "qoder:auto" {
			continue
		}
		if single != "" && name != single {
			return ""
		}
		single = name
	}
	return single
}

func qoderCreditsMicros(raw json.RawMessage) int64 {
	var n float64
	if json.Unmarshal(raw, &n) != nil || n <= 0 {
		return 0
	}
	micros := math.Round(n * 1e6)
	if micros >= 1<<63 {
		return 0
	}
	return int64(micros)
}
