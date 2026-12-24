package execenv

import (
	"fmt"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/agentquestion"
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
			askQuestionStep4Line,
			"belongs on a card",
			"A posted question IS your reply for that thread",
			// A multi-thread run must not end at the first card (MUL-11802).
			"in a run that answers several threads, once every thread has its reply in the listed order",
			"it replaces the `blocked` route",
			// The proposal and its card stay one comment (MUL-12055).
			"via `--attachment`, never in a separate comment before it",
			// An unanswered question is the agent's call, never an approval (MUL-12056).
			"People may leave questions unanswered",
			"that is not approval",
			// The card limit is a ceiling, not the usual size (MUL-12155).
			"usually 1–4 questions",
			fmt.Sprintf("Go up to %d only when they asked", agentquestion.MaxQuestions),
			"Leave a question that depends on another answer for the next card",
		} {
			if !strings.Contains(brief, want) {
				t.Errorf("%s: brief missing %q", provider, want)
			}
		}
		// The section follows the issue workflow it amends.
		if strings.Index(brief, "\n"+askQuestionSectionHeading+"\n") < strings.Index(brief, "4. **Post your final results as a comment") {
			t.Errorf("%s: question guidance must come after workflow step 4", provider)
		}
		// Step 4 points at the card before the agent settles on a plain comment.
		step4 := strings.Index(brief, "4. **Post your final results as a comment")
		hook := strings.Index(brief, askQuestionStep4Line)
		step5 := step4 + strings.Index(brief[step4:], "\n5. ")
		if !(step4 < hook && hook < step5) {
			t.Errorf("%s: step 4 question pointer must sit between steps 4 and 5", provider)
		}
		// Being able to decide or undo a choice must not talk the agent out of asking.
		for _, gone := range []string{"safe and reversible default", "a question interrupts someone", "use it only as"} {
			if strings.Contains(brief, gone) {
				t.Errorf("%s: brief still discourages questions with %q", provider, gone)
			}
		}
	}
}

// `## Output` closes the brief, so a file rule there that names only the
// comment command overrides the question section and splits the proposal from
// its card again (MUL-12055). Read the assembled brief, not the section alone.
func TestBriefOutputDeliversFilesOnTheCardToo(t *testing.T) {
	t.Parallel()
	const commentOnly = "pass `--attachment <path>` to `multica issue comment add`"
	fileLine := func(brief string) string {
		_, output, _ := strings.Cut(brief, "\n## Output\n")
		_, line, _ := strings.Cut(output, "**Delivering files here:**")
		line, _, _ = strings.Cut(line, "\n")
		return line
	}
	for _, provider := range []string{"claude", "codex"} {
		for _, leader := range []bool{false, true} {
			ctx := TaskContextForEnv{IssueID: "11111111-2222-3333-4444-555555555555", AgentID: "agent-1", AgentName: "Eve", IsSquadLeader: leader}
			if line := fileLine(buildMetaSkillContent(provider, ctx)); !strings.Contains(line, commentOnly) {
				t.Errorf("%s leader=%v: without questions, Output must send files with the comment, got %q", provider, leader, line)
			}

			ctx.AgentQuestionsEnabled = true
			brief := buildMetaSkillContent(provider, ctx)
			line := fileLine(brief)
			for _, want := range []string{"`--attachment <path>`", "`multica issue comment add` for a comment", "`multica issue question ask` for a question card"} {
				if !strings.Contains(line, want) {
					t.Errorf("%s leader=%v: Output file line missing %q, got %q", provider, leader, want, line)
				}
			}
			if strings.Contains(brief, commentOnly) {
				t.Errorf("%s leader=%v: brief still limits files to the comment command", provider, leader)
			}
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
