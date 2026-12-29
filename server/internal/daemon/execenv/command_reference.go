package execenv

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

const commandReferencePath = "references/runtime-commands.md"

// WithCommandReference adds the catalog to the task copy of the built-in
// platform skill. Use only providers whose native skill installation and
// refresh paths deliver supporting files, not just the SKILL.md body.
func WithCommandReference(provider string, task TaskContextForEnv) TaskContextForEnv {
	switch provider {
	case "codex", "claude", "opencode", "copilot":
	default:
		return task
	}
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
			if path == "references" || path == commandReferencePath || strings.HasPrefix(path, commandReferencePath+"/") {
				return task
			}
		}
		var ref strings.Builder
		writeIssueChangeCommands(&ref)
		writeIssueFollowupCommands(&ref, task)
		skill.Files = append(slices.Clip(skill.Files), SkillFileContextForEnv{
			Path: commandReferencePath, Content: ref.String(),
		})
		skill.hasCommandReference = true
		task.AgentSkills = slices.Clone(task.AgentSkills)
		task.AgentSkills[i] = skill
		task.commandReferenceProvider = provider
		break
	}
	return task
}

// Keep the read/status/reply loop self-contained. In particular, an agent
// deciding whether to wait needs to know about wakeups before looking up flags.
func writeCommandPointer(b *strings.Builder, slug string, ctx TaskContextForEnv) {
	// Codex discovers skills in its private home. For project skills give the
	// exact relative path: a personal skill may have the same name. Do not
	// use an @ import, which would load the entire file at startup in Claude.
	where := fmt.Sprintf("`%s` in the `%s` skill", commandReferencePath, slug)
	if ctx.commandReferenceProvider != "codex" {
		path := filepath.Join(skillsDirPath("", ctx.commandReferenceProvider), slug, commandReferencePath)
		where = fmt.Sprintf("`%s` in the task's initial working directory", filepath.ToSlash(path))
	}

	topics := "issue creation, edits, assignment, child lists, wakeups"
	if ctx.DocsEnabled {
		topics += ", docs"
	}
	fmt.Fprintf(b, "- Read %s before these operations: %s. Use workdir files for long descriptions and protect concurrent edits with base revisions. Assigning an agent can start a run. For waits, use one `--until-*` condition when possible, then end the run. Wakeups do not notify people; ask anyone who must act.\n", where, topics)
}
