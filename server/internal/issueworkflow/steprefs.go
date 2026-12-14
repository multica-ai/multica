package issueworkflow

import (
	"fmt"
	"regexp"
)

// stepRefPattern matches a step reference in a step's instructions: the
// editor stores a status picked with "#" as {{status:<key>}}, so the label
// follows a rename and the brief can name the status by key (MUL-11131).
var stepRefPattern = regexp.MustCompile(`\{\{status:([a-z0-9][a-z0-9_]{0,31})\}\}`)

// resolveStepRefs writes each step reference in text as the agent reads a
// status elsewhere in the brief: its key, then its name when it has one.
func (in BriefInput) resolveStepRefs(text string) string {
	return stepRefPattern.ReplaceAllStringFunc(text, func(ref string) string {
		key := stepRefPattern.FindStringSubmatch(ref)[1]
		if name := in.statusName(key); name != key {
			return fmt.Sprintf("`%s` (%s)", key, name)
		}
		return fmt.Sprintf("`%s`", key)
	})
}
