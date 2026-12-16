package protocol

import (
	"encoding/json"

	"github.com/multica-ai/multica/server/pkg/redact"
)

// Warnings a completed run carries.
//
// A warning does not change how the run ended. It records something the
// platform saw during an otherwise successful run that the reader should know
// before trusting its output. The daemon sends warnings on the complete
// callback; the server stores them with the rest of the completion payload in
// agent_task_queue.result, so they are returned wherever the run is (issue
// runs, task responses) without a schema change.

// RunWarningSafeguardsInterrupted means the model's safety classifier stopped
// at least one main-thread response during the run. Claude Code withholds the
// rest of that response and drops the tool calls in it that had not finished,
// then lets the model continue once. The run still ends normally, so the
// final output usually explains what was not done rather than doing it.
const RunWarningSafeguardsInterrupted = "safeguards_interrupted"

// MaxRunWarnings bounds how many warnings one completion may carry.
const MaxRunWarnings = 8

// TaskRunWarning is one warning on a completed run.
type TaskRunWarning struct {
	Code string `json:"code"`
	// Category is the provider's refusal category (stop_details.category),
	// when it reported one.
	Category string `json:"category,omitempty"`
	// Stops is how many responses the classifier stopped.
	Stops int `json:"stops,omitempty"`
	// ToolCallsNotRun counts tool calls dropped before they started.
	ToolCallsNotRun int `json:"tool_calls_not_run,omitempty"`
	// ToolCallsInterrupted counts tool calls that were already running when
	// the response was stopped; they may have partially or fully completed.
	ToolCallsInterrupted int `json:"tool_calls_interrupted,omitempty"`
}

// RunWarningsFromResult reads the warnings of a stored completion payload
// (agent_task_queue.result) leniently; see ParseRunWarnings.
func RunWarningsFromResult(result []byte) []TaskRunWarning {
	if len(result) == 0 {
		return nil
	}
	var payload struct {
		Warnings json.RawMessage `json:"warnings"`
	}
	if json.Unmarshal(result, &payload) != nil {
		return nil
	}
	return ParseRunWarnings(payload.Warnings)
}

// MaxRunWarningIdentifierLen bounds Code and Category.
const MaxRunWarningIdentifierLen = 64

// IsRunWarningIdentifier reports whether s is safe to store and render as a
// warning code or category: 1–64 ASCII letters, digits, '_', '-' or '.',
// starting with a letter or digit. Anything else (whitespace, newlines,
// Markdown punctuation such as backticks) is rejected, so a value cannot
// change the structure of platform-authored text that quotes it. A value the
// secret redactor would rewrite (a token that happens to be identifier-shaped)
// is rejected too, so a credential never reaches a log, the stored run result,
// an API response or a comment through a warning.
func IsRunWarningIdentifier(s string) bool {
	if s == "" || len(s) > MaxRunWarningIdentifierLen {
		return false
	}
	if redact.Text(s) != s {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9':
		case (c == '_' || c == '-' || c == '.') && i > 0:
		default:
			return false
		}
	}
	return true
}

// ParseRunWarnings reads warnings from untrusted JSON leniently: an entry
// that is not an object, or whose code is not a valid identifier, is
// skipped; a field of the wrong type is treated as absent; a category that is
// not a valid identifier is dropped; negative counts become zero. At most
// MaxRunWarnings entries are kept. It never fails, because warnings are
// advisory and must not reject the payload that carries them.
func ParseRunWarnings(raw json.RawMessage) []TaskRunWarning {
	if len(raw) == 0 {
		return nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil
	}
	var out []TaskRunWarning
	for _, item := range items {
		if len(out) == MaxRunWarnings {
			break
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(item, &fields); err != nil {
			continue
		}
		w := TaskRunWarning{
			Code:                 lenientString(fields["code"]),
			Category:             lenientString(fields["category"]),
			Stops:                lenientCount(fields["stops"]),
			ToolCallsNotRun:      lenientCount(fields["tool_calls_not_run"]),
			ToolCallsInterrupted: lenientCount(fields["tool_calls_interrupted"]),
		}
		if !IsRunWarningIdentifier(w.Code) {
			continue
		}
		if !IsRunWarningIdentifier(w.Category) {
			w.Category = ""
		}
		out = append(out, w)
	}
	return out
}

func lenientString(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

// maxRunWarningCount caps a count so a hostile value cannot overflow sums.
const maxRunWarningCount = 1 << 20

func lenientCount(raw json.RawMessage) int {
	var f float64
	if json.Unmarshal(raw, &f) != nil || f < 0 {
		return 0
	}
	if f > maxRunWarningCount {
		return maxRunWarningCount
	}
	return int(f)
}
