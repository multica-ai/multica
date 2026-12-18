package issueworkflow

import (
	"fmt"
	"regexp"
	"strings"
)

// stepRefPattern matches a step reference in a step's instructions: the
// editor stores a status picked with "#" as {{status:<key>}}, so the label
// follows a rename and the brief can name the status by key (MUL-11131).
var stepRefPattern = regexp.MustCompile(`\{\{status:([a-z0-9][a-z0-9_]{0,31})\}\}`)

// StepRefs lists the status keys text references, in order.
func StepRefs(text string) []string {
	matches := stepRefPattern.FindAllStringSubmatch(text, -1)
	keys := make([]string, len(matches))
	for i, m := range matches {
		keys[i] = m[1]
	}
	return keys
}

// resolveStepRefs writes each step reference in text as the agent reads a
// status elsewhere in the brief: its key, then its name when it has one. A
// status the workflow no longer lists is marked as one the issue cannot move
// to.
func (in BriefInput) resolveStepRefs(text string) string {
	return stepRefPattern.ReplaceAllStringFunc(text, func(ref string) string {
		key := stepRefPattern.FindStringSubmatch(ref)[1]
		var notes []string
		if name := in.statusName(key); name != key {
			notes = append(notes, name)
		}
		if !in.Workflow.Has(key) {
			notes = append(notes, "not in this workflow, unavailable")
		}
		if len(notes) == 0 {
			return fmt.Sprintf("`%s`", key)
		}
		return fmt.Sprintf("`%s` (%s)", key, strings.Join(notes, "; "))
	})
}
