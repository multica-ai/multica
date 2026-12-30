package daemon

import (
	"encoding/json"
	"log/slog"
)

// runtimeBriefMinimal is the `runtime_brief` value that selects the minimal
// runtime brief and per-turn message for an agent's issue runs (see
// execenv/runtime_config_minimal.go and prompt_minimal.go).
const runtimeBriefMinimal = "minimal"

// minimalBriefFromRuntimeConfig reports whether an agent's runtime_config asks
// for the minimal brief:
//
//	{"runtime_brief": "minimal"}
//
// The key is read for every provider; the provider-specific keys that share
// the payload (openclaw's `mode` and `gateway`) are left alone. Absence, a
// malformed payload and an unrecognized value all keep the full brief, so a
// bad save never changes what an agent is told. The server forwards the key
// only while its minimal_runtime_brief feature flag is on.
func minimalBriefFromRuntimeConfig(raw json.RawMessage, logger *slog.Logger) bool {
	if len(raw) == 0 {
		return false
	}
	var cfg struct {
		RuntimeBrief string `json:"runtime_brief"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		logger.Debug("runtime_config: runtime_brief not readable; using the full brief", "error", err)
		return false
	}
	switch cfg.RuntimeBrief {
	case runtimeBriefMinimal:
		return true
	case "":
		return false
	default:
		logger.Warn("runtime_config: unrecognized runtime_brief; using the full brief", "runtime_brief", cfg.RuntimeBrief)
		return false
	}
}

// minimalBriefCoversTask reports whether a task is on the surface the minimal
// brief replaces: an issue run. Chat, doc discussion, autopilot run-only and
// quick-create runs keep the full brief, as classifyTask in execenv decides
// for the brief itself.
func minimalBriefCoversTask(task Task) bool {
	return task.IssueID != "" && task.ChatSessionID == "" && task.DocID == "" &&
		task.AutopilotRunID == "" && task.QuickCreatePrompt == ""
}
