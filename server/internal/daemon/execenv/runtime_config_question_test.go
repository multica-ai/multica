package execenv

import (
	"strings"
	"testing"
)

const askQuestionSectionHeading = "### Asking for a decision"

func TestBriefTeachesAgentQuestionsOnlyWhenServerTakesThem(t *testing.T) {
	t.Parallel()
	issue := TaskContextForEnv{IssueID: "11111111-2222-3333-4444-555555555555", AgentID: "agent-1", AgentName: "Eve"}

	for _, provider := range []string{"claude", "codex"} {
		off := buildMetaSkillContent(provider, issue)
		if strings.Contains(off, "multica issue question ask") || strings.Contains(off, askQuestionSectionHeading) {
			t.Fatalf("%s: brief mentions questions although the server did not offer them", provider)
		}

		on := issue
		on.AgentQuestionsEnabled = true
		brief := buildMetaSkillContent(provider, on)
		for _, want := range []string{
			askQuestionCommandLine,
			askQuestionSectionHeading,
			"A posted question IS your reply for that thread",
			"it replaces the `blocked` route",
		} {
			if !strings.Contains(brief, want) {
				t.Errorf("%s: brief missing %q", provider, want)
			}
		}
		// The section follows the issue workflow it amends.
		if strings.Index(brief, "\n"+askQuestionSectionHeading+"\n") < strings.Index(brief, "4. **Post your final results as a comment") {
			t.Errorf("%s: question guidance must come after workflow step 4", provider)
		}
	}
}

func TestBriefKeepsAgentQuestionsToIssueTasks(t *testing.T) {
	t.Parallel()
	chat := TaskContextForEnv{ChatSessionID: "chat-1", AgentID: "agent-1", AgentName: "Eve", AgentQuestionsEnabled: true}
	if brief := buildMetaSkillContent("claude", chat); strings.Contains(brief, "multica issue question ask") {
		t.Fatal("chat brief must not teach issue questions")
	}
}

// The flag is server-wide, so a session's runs share it; with it on, the
// brief must still be byte-identical across the per-run trigger fields.
func TestBriefWithAgentQuestionsByteIdenticalAcrossTriggers(t *testing.T) {
	t.Parallel()
	base := TaskContextForEnv{
		IssueID:               "11111111-2222-3333-4444-555555555555",
		AgentID:               "agent-1",
		AgentName:             "Eve",
		AgentQuestionsEnabled: true,
	}
	want := buildMetaSkillContent("claude", base)
	commented := base
	commented.TriggerCommentID = "comment-1"
	commented.TriggerThreadID = "thread-1"
	if got := buildMetaSkillContent("claude", commented); got != want {
		t.Fatal("brief changed with the trigger comment")
	}
}
