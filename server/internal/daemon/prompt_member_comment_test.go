package daemon

import (
	"strings"
	"testing"
)

// Claude Code treats text in a Markdown block quote as quoted material rather
// than something the user typed, and then refuses skills that only a user may
// invoke (disable-model-invocation). A member's own comment is the user
// speaking, so it must not be quoted; every other comment is quoted.
func TestPromptQuotesOnlyCommentsNotWrittenByAMember(t *testing.T) {
	t.Parallel()
	const command = "/plugin:skill"
	issue := func(author string) Task {
		return Task{IssueID: "issue-1", TriggerCommentID: "c2", TriggerAuthorType: author, TriggerCommentContent: command}
	}
	folded := func(author string) Task {
		task := issue("system")
		task.TriggerCommentContent = "trigger"
		task.CoalescedComments = []CoalescedCommentData{{ID: "c1", ThreadID: "t1", AuthorType: author, Content: command}}
		return task
	}
	doc := func(author string) Task {
		return Task{DocID: "doc-1", DocThreadID: "t1", DocCommentID: "c1", DocCommentAuthorType: author, DocCommentContent: command}
	}
	surfaces := []struct {
		name string
		task func(author string) Task
		opts []PromptOption
	}{
		{"trigger", issue, nil},
		{"folded", folded, nil},
		{"minimal trigger", issue, []PromptOption{WithMinimalBrief()}},
		{"minimal folded", folded, []PromptOption{WithMinimalBrief()}},
		{"doc", doc, nil},
	}
	for _, surface := range surfaces {
		// An empty author type is an older server that did not send one.
		for _, author := range []string{"member", "agent", "system", ""} {
			t.Run(surface.name+"/"+author, func(t *testing.T) {
				t.Parallel()
				prompt := BuildPrompt(surface.task(author), "claude", surface.opts...)
				plain, quoted := false, false
				for _, line := range strings.Split(prompt, "\n") {
					plain = plain || line == command
					quoted = quoted || strings.TrimSpace(line) == "> "+command
				}
				if wantPlain := author == "member"; plain != wantPlain || quoted == wantPlain {
					t.Fatalf("plain=%v quoted=%v for author %q:\n%s", plain, quoted, author, prompt)
				}
			})
		}
	}
}

// A question card answer is quoted context: every line of it is quoted from
// the first column.
func TestPromptQuotesEveryLineOfAQuestionAnswer(t *testing.T) {
	t.Parallel()
	const answer = "first line\n\nsecond line\nthird line"
	const quoted = "> first line\n>\n> second line\n> third line\n"
	trigger := Task{IssueID: "issue-1", TriggerCommentID: "c2", TriggerAuthorType: "member", TriggerCommentContent: answer, TriggerIsQuestionAnswer: true}
	folded := Task{IssueID: "issue-1", TriggerCommentID: "c2", TriggerAuthorType: "member", TriggerCommentContent: "typed by the member",
		CoalescedComments: []CoalescedCommentData{{ID: "c1", ThreadID: "t1", AuthorType: "member", Content: answer, IsQuestionAnswer: true}}}
	for name, prompt := range map[string]string{
		"trigger":         BuildPrompt(trigger, "claude"),
		"folded":          BuildPrompt(folded, "claude"),
		"minimal trigger": BuildPrompt(trigger, "claude", WithMinimalBrief()),
		"minimal folded":  BuildPrompt(folded, "claude", WithMinimalBrief()),
	} {
		if !strings.Contains(prompt, "\n"+quoted) || strings.Contains(prompt, "\nsecond line") {
			t.Errorf("%s: the answer must be quoted on every line:\n%s", name, prompt)
		}
	}
}

// When another comment in the run selects a skill, only typed member comments
// move into the arguments of Claude's native command.
func TestQuestionAnswerStaysOutOfTheNativeSkillCommand(t *testing.T) {
	const answer = "first line\n\nsecond line"
	task := issueSkillTask("[/review](slash://skill/one) review this")
	task.CoalescedComments = []CoalescedCommentData{{ID: "c1", ThreadID: "t1", AuthorType: "member", Content: answer, IsQuestionAnswer: true}}
	_, inv := buildRuntimePrompt(task, "claude", issueSkillDirs(t))
	if inv == nil || inv.UserMessage != "review this" {
		t.Fatalf("only the typed ask may ride in the command: %+v", inv)
	}
	if !strings.Contains(inv.PlatformPrompt, "\n> first line\n>\n> second line\n") {
		t.Fatalf("the answer must stay quoted in the prompt: %s", inv.PlatformPrompt)
	}
}
