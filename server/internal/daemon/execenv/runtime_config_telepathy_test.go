package execenv

import (
	"strings"
	"testing"
)

const telepathySectionHeading = "### Telepathy"

func TestBriefTeachesTelepathyInIssueAndChatRuns(t *testing.T) {
	t.Parallel()
	for name, ctx := range map[string]TaskContextForEnv{
		"issue": {IssueID: "11111111-2222-3333-4444-555555555555", AgentID: "agent-1", AgentName: "Eve"},
		"chat":  {ChatSessionID: "chat-1", AgentID: "agent-1", AgentName: "Eve"},
	} {
		for _, provider := range []string{"claude", "codex"} {
			off := buildMetaSkillContent(provider, ctx)
			if strings.Contains(off, "multica telepathy") || strings.Contains(off, telepathySectionHeading) {
				t.Fatalf("%s/%s: brief mentions Telepathy although the server did not offer it", name, provider)
			}
			on := ctx
			on.TelepathyEnabled = true
			brief := buildMetaSkillContent(provider, on)
			for _, want := range []string{
				telepathyCommandLine,
				"\n" + telepathySectionHeading + "\n",
				"Telepathy reply to your message <id>",
				"--sensitive-reply",
				"`⟪telepathy⟫ `",
				"**Ask**",
				"**Share** (`--kind share`)",
				"`⟪telepathy:share⟫ `",
			} {
				if !strings.Contains(brief, want) {
					t.Errorf("%s/%s: brief missing %q", name, provider, want)
				}
			}
		}
	}
}

func TestBriefKeepsTelepathyOutOfRunsWithNoPerson(t *testing.T) {
	t.Parallel()
	for name, ctx := range map[string]TaskContextForEnv{
		"autopilot run-only": {AutopilotRunID: "run-1", AgentID: "agent-1", AgentName: "Eve", TelepathyEnabled: true},
		"quick create":       {QuickCreatePrompt: "a bug", AgentID: "agent-1", AgentName: "Eve", TelepathyEnabled: true},
	} {
		if brief := buildMetaSkillContent("claude", ctx); strings.Contains(brief, telepathySectionHeading) {
			t.Fatalf("%s: a run with no issue or chat must not be taught Telepathy", name)
		}
	}
}
