package main

import (
	"fmt"
	"io"
	"strings"
)

// A refused mention does not undo the saved comment. Keep this on stderr so
// JSON callers retain the original response and do not retry a successful post.
func reportCommentTriggerFailures(w io.Writer, result map[string]any, reportedSteerAgents map[string]bool) {
	outcomes, _ := result["trigger_outcomes"].([]any)
	for _, raw := range outcomes {
		outcome, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		status := strVal(outcome, "status")
		if status != "blocked" && status != "failed" {
			continue
		}
		kind, id := strVal(outcome, "target_type"), strVal(outcome, "target_id")
		if kind == "agent" && reportedSteerAgents[id] {
			continue
		}
		target := "mention"
		if kind == "agent" || kind == "squad" {
			target = kind + " mention"
		}
		target = strings.TrimSpace(target + " " + id)
		reason := strVal(outcome, "reason_code")
		if reason == "" {
			reason = status
		}
		fmt.Fprintf(w, "Warning: %s was not triggered (%s).\n", target, reason)
	}
}
