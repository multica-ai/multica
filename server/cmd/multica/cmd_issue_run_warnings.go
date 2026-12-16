package main

import (
	"fmt"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// RunWarningSummary renders a completed run's
// warnings (result.warnings) for the `issue runs` table, or "" when it has
// none. JSON output returns the full result unchanged.
func runWarningSummary(run map[string]any) string {
	result, ok := run["result"].(map[string]any)
	if !ok {
		return ""
	}
	warnings, ok := result["warnings"].([]any)
	if !ok {
		return ""
	}
	for _, item := range warnings {
		w, ok := item.(map[string]any)
		if !ok {
			continue
		}
		code, _ := w["code"].(string)
		switch code {
		case "":
			continue
		case protocol.RunWarningSafeguardsInterrupted:
			// Short enough that the table's 50-character column keeps a
			// typical category (frontier_llm, cyber) whole.
			if category, _ := w["category"].(string); category != "" {
				return fmt.Sprintf("warning: safety classifier (%s)", category)
			}
			return "warning: safety classifier"
		default:
			return "warning: " + code
		}
	}
	return ""
}
