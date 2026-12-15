package handler

import (
	"encoding/json"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Run warnings arrive from the daemon on the complete
// callback and are stored in agent_task_queue.result. They are advisory: the
// field is decoded on its own, leniently, so a malformed value is dropped
// instead of failing the completion (a 4xx here is a permanent rejection for
// the daemon's terminal-report queue). Codes and categories that are not plain
// identifiers are dropped too, because the fallback comment quotes them.
func sanitizeRunWarnings(raw json.RawMessage) json.RawMessage {
	warnings := protocol.ParseRunWarnings(raw)
	if len(warnings) == 0 {
		return nil
	}
	out, err := json.Marshal(warnings)
	if err != nil {
		return nil
	}
	return out
}

// keepTimelineRunWarnings carries a run's warnings into the slim timeline
// projection of its result, which the issue execution log renders.
func keepTimelineRunWarnings(task *AgentTaskResponse, result map[string]any) {
	warnings, ok := result["warnings"].([]any)
	if !ok || len(warnings) == 0 {
		return
	}
	slim, _ := task.Result.(map[string]any)
	if slim == nil {
		slim = map[string]any{}
	}
	slim["warnings"] = warnings
	task.Result = slim
}
