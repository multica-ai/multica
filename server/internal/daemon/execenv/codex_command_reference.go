package execenv

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

const codexCommandReference = "references/runtime-commands.md"

// WithCodexCommandReference adds an on-demand reference to the task copy of
// the built-in platform skill. Both Prepare and Reuse materialize that copy
// in the task's CODEX_HOME. No extra file is written in the user's checkout.
func WithCodexCommandReference(task TaskContextForEnv) TaskContextForEnv {
	if task.IssueID == "" || classifyTask(task) != kindIssue {
		return task
	}
	for i, skill := range task.AgentSkills {
		if skill.BuiltinName != platformSkillName || skill.Ephemeral || !skillModelInvocationVisible(skill) {
			continue
		}
		// A future server may ship its own reference at the same path.
		// Never overwrite it or assume its contents match this daemon.
		for _, file := range skill.Files {
			path := strings.ToLower(filepath.ToSlash(filepath.Clean(file.Path)))
			if path == "references" || path == codexCommandReference || strings.HasPrefix(path, codexCommandReference+"/") {
				return task
			}
		}
		var ref strings.Builder
		writeIssueChangeCommands(&ref)
		writeIssueFollowupCommands(&ref, task)
		skill.Files = append(slices.Clip(skill.Files), SkillFileContextForEnv{
			Path: codexCommandReference, Content: ref.String(),
		})
		skill.hasCommandReference = true
		task.AgentSkills = slices.Clone(task.AgentSkills)
		task.AgentSkills[i] = skill
		break
	}
	return task
}

// Keep the read/status/reply loop self-contained. In particular, an agent
// deciding whether to wait needs to know about wakeups before looking up flags.
func writeCodexCommandPointer(b *strings.Builder, slug string, ctx TaskContextForEnv) {
	topics := "issue creation, edits, assignment, child lists, wakeups"
	if ctx.DocsEnabled {
		topics += ", docs"
	}
	fmt.Fprintf(b, "- Read `%s` in the `%s` skill before these operations: %s. Use workdir files for long descriptions and protect concurrent edits with base revisions. Assigning an agent can start a run. For waits, use one `--until-*` condition when possible, then end the run. Wakeups do not notify people; ask anyone who must act.\n", codexCommandReference, slug, topics)
}
