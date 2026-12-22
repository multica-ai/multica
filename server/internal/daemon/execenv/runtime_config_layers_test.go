package execenv

import (
	"strings"
	"testing"
)

// The brief is a prompt-cache prefix, so sections are ordered by how broadly
// they stay the same: global platform rules, then agent identity, then
// workspace context, then project and skill context (MUL-5377).
func TestBriefLayersStableRulesBeforeContext(t *testing.T) {
	t.Parallel()

	out := buildMetaSkillContent("claude", TaskContextForEnv{
		IssueID:                          "issue-1",
		AgentName:                        "Eve",
		AgentID:                          "agent-1",
		AgentInstructions:                "Review carefully.",
		RequestingUserName:               "Jiayuan",
		RequestingUserProfileDescription: "Backend engineer.",
		WorkspaceContext:                 "Workspace conventions.",
		Repos:                            []RepoContextForEnv{{URL: "https://github.com/acme/repo"}},
		ProjectID:                        "project-1",
		ProjectTitle:                     "Delivery",
		ProjectDescription:               "Durable project context.",
		AgentSkills: []SkillContextForEnv{
			{ID: "skill-1", Name: "Review", Description: "Review changes."},
			{ID: "builtin:multica-platform", Name: "multica-platform", BuiltinName: "multica-platform", Description: "Platform contracts."},
		},
	})

	order := []string{
		"## Available Commands",
		"### Workflow",
		"## Output",
		"## Agent Identity",
		"## Requesting User",
		"## Workspace Context",
		"## Repositories",
		"## Project Context",
		"## Skills",
	}
	last := -1
	for _, heading := range order {
		at := strings.Index(out, heading)
		if at < 0 {
			t.Fatalf("brief missing %q\n---\n%s", heading, out)
		}
		if at < last {
			t.Fatalf("brief sections out of stability order at %q (offset %d < %d)\n---\n%s", heading, at, last, out)
		}
		last = at
	}
}
