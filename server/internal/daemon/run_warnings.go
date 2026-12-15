package daemon

import (
	"encoding/json"
	"log/slog"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// StampRunWarnings attaches the backend's run
// warnings to a completed task result. Other outcomes drop them: a failed or
// blocked run already explains itself, and only the complete callback carries
// warnings to the server.
func stampRunWarnings(result *TaskResult, warnings []protocol.TaskRunWarning, taskLog *slog.Logger) {
	if result == nil || result.Status != "completed" {
		return
	}
	warnings = safeRunWarnings(warnings)
	if len(warnings) == 0 {
		return
	}
	result.Warnings = warnings
	if taskLog != nil {
		for _, w := range warnings {
			taskLog.Warn("run completed with a warning",
				"code", w.Code,
				"category", w.Category,
				"stops", w.Stops,
				"tool_calls_not_run", w.ToolCallsNotRun,
				"tool_calls_interrupted", w.ToolCallsInterrupted,
			)
		}
	}
}

// encodeRunWarnings renders warnings as the JSON string terminalTaskReport
// carries; "" when there are none.
func encodeRunWarnings(warnings []protocol.TaskRunWarning) string {
	if len(warnings) == 0 {
		return ""
	}
	b, err := json.Marshal(warnings)
	if err != nil {
		return ""
	}
	return string(b)
}

// decodeRunWarnings is the inverse of encodeRunWarnings. An unreadable value
// yields no warnings: they are advisory and must never block a completion.
func decodeRunWarnings(encoded string) []protocol.TaskRunWarning {
	if encoded == "" {
		return nil
	}
	var warnings []protocol.TaskRunWarning
	if err := json.Unmarshal([]byte(encoded), &warnings); err != nil {
		return nil
	}
	return warnings
}

// mergeRunWarnings combines the warnings of two turns of one run, such as the
// original turn and its worktree-repair turn. Warnings with the same code are
// folded into one: counts add up and the first known category is kept.
func mergeRunWarnings(a, b []protocol.TaskRunWarning) []protocol.TaskRunWarning {
	if len(b) == 0 {
		return a
	}
	if len(a) == 0 {
		return b
	}
	out := append([]protocol.TaskRunWarning(nil), a...)
	for _, w := range b {
		merged := false
		for i := range out {
			if out[i].Code != w.Code {
				continue
			}
			if out[i].Category == "" {
				out[i].Category = w.Category
			}
			out[i].Stops += w.Stops
			out[i].ToolCallsNotRun += w.ToolCallsNotRun
			out[i].ToolCallsInterrupted += w.ToolCallsInterrupted
			merged = true
			break
		}
		if !merged {
			out = append(out, w)
		}
	}
	return out
}

// safeRunWarnings re-checks warnings before the daemon logs or persists them:
// an entry whose code is not a plain identifier is dropped, and a category
// that is not one (including anything the secret redactor would rewrite) is
// omitted. Counts are kept.
func safeRunWarnings(in []protocol.TaskRunWarning) []protocol.TaskRunWarning {
	var out []protocol.TaskRunWarning
	for _, w := range in {
		if !protocol.IsRunWarningIdentifier(w.Code) {
			continue
		}
		if !protocol.IsRunWarningIdentifier(w.Category) {
			w.Category = ""
		}
		out = append(out, w)
	}
	return out
}
