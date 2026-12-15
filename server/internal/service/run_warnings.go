package service

import (
	"fmt"
	"strings"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// runWarningFallbackNotice returns the platform note that opens the
// completion-fallback comment of a run that carries a safeguards warning, or
// "" when there is none.
//
// The fallback comment is the only report such a run leaves, so the note is
// how a reader learns that the agent was stopped by the model's safety
// classifier rather than finishing, and that the work may need an agent on a
// different runtime.
func runWarningFallbackNotice(result []byte) string {
	// RunWarningsFromResult drops any code or category that is not a plain
	// identifier, so a stored value cannot change the note's Markdown.
	for _, w := range protocol.RunWarningsFromResult(result) {
		if w.Code != protocol.RunWarningSafeguardsInterrupted {
			continue
		}
		var b strings.Builder
		b.WriteString("> **Multica:** the model's safety classifier stopped a response during this run")
		if w.Category != "" {
			fmt.Fprintf(&b, " (category: `%s`)", w.Category)
		}
		b.WriteString(".")
		switch {
		case w.ToolCallsNotRun > 0 && w.ToolCallsInterrupted > 0:
			fmt.Fprintf(&b, " %d tool call(s) in it did not run and %d were interrupted while running.", w.ToolCallsNotRun, w.ToolCallsInterrupted)
		case w.ToolCallsNotRun > 0:
			fmt.Fprintf(&b, " %d tool call(s) in it did not run.", w.ToolCallsNotRun)
		case w.ToolCallsInterrupted > 0:
			fmt.Fprintf(&b, " %d tool call(s) in it were interrupted while running.", w.ToolCallsInterrupted)
		}
		b.WriteString(" The report below may be incomplete; a different runtime may be needed for this work.\n\n")
		return b.String()
	}
	return ""
}
