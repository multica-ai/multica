package execenv

import (
	"fmt"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/agentquestion"
)

// TestBriefServerCapabilities: question cards and reply actions reach a brief
// only when the server takes them and the run has an issue to post them on.
func TestBriefServerCapabilities(t *testing.T) {
	t.Parallel()
	questions := []string{
		askQuestionCommandLine,
		"\n### Asking for a decision\n",
		fmt.Sprintf("Go up to %d only", agentquestion.MaxQuestions),
		// An unanswered question is never an approval (MUL-12056).
		"that is not approval",
	}
	actions := []string{
		commentAddCommandLineWithActions,
		"\n### Built-in reply actions\n",
		"`status=<key>`", "`duplicate=<issue-id>`", "`assign=<name|id|none>`", "`resolve`",
	}
	for name, ctx := range briefSurfaces() {
		for _, on := range []bool{false, true} {
			ctx.AgentQuestionsEnabled, ctx.ReplyActionsEnabled = on, on
			brief := buildMetaSkillContent("claude", ctx)
			if on && ctx.IssueID != "" {
				assertBrief(t, brief, append(questions, actions...), nil)
			} else {
				assertBrief(t, brief, nil, []string{"multica issue question ask", questions[1], "--action <spec>", actions[1]})
			}
			if t.Failed() {
				t.Fatalf("surface %s, capabilities on=%v", name, on)
			}
		}
	}
}

// TestBriefOffersTheCardAsTheReply: workflow step 4 and the file rule in
// Output both decide how a reply is posted, so both must name the card.
// Otherwise the agent posts a comment first and splits the proposal from its
// card (MUL-12055).
func TestBriefOffersTheCardAsTheReply(t *testing.T) {
	t.Parallel()
	for _, leader := range []bool{false, true} {
		for _, on := range []bool{false, true} {
			brief := buildMetaSkillContent("claude", TaskContextForEnv{IssueID: "issue-1", IsSquadLeader: leader, AgentQuestionsEnabled: on})
			_, step4, _ := strings.Cut(brief, "\n4. ")
			step4, _, _ = strings.Cut(step4, "\n5. ")
			_, files, _ := strings.Cut(briefSection(t, brief, "## Output"), "**Delivering files here:**")
			files, _, _ = strings.Cut(files, "\n")

			if got := strings.Contains(step4+"\n", askQuestionStep4Line); got != on {
				t.Errorf("leader=%v questions=%v: step 4 offers a card = %v", leader, on, got)
			}
			if got := strings.Contains(files, "`multica issue question ask`"); got != on {
				t.Errorf("leader=%v questions=%v: file rule names the card = %v", leader, on, got)
			}
			assertBrief(t, files, []string{"`--attachment <path>`", "`multica issue comment add`"}, nil)
		}
	}
}
