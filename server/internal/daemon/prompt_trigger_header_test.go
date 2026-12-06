package daemon

import (
	"strings"
	"testing"
)

// GH #11978: Azure OpenAI's prompt-attack filter rejected every
// comment-triggered run because the trigger header read "Focus on THIS comment
// — do not confuse it with previous ones". Changing only the capitalization
// decided whether the request was blocked. Each header that introduces the
// triggering comment keeps pointing at it without capitalized emphasis.
func TestTriggerCommentHeadersAvoidCapitalizedEmphasis(t *testing.T) {
	t.Parallel()
	comment := Task{
		IssueID:               "issue-1",
		TriggerCommentID:      "comment-1",
		TriggerCommentContent: "OK",
	}
	edited := comment
	edited.PriorSessionID = "session-1"
	edited.TriggerCommentEditedAt = "2026-12-03T04:00:00Z"
	edited.TriggerCommentRevision = 2

	for name, tc := range map[string]struct {
		prompt string
		header string
	}{
		"new comment":    {buildCommentPrompt(comment, "codex"), "[NEW COMMENT] A user just left a new comment. Focus on the comment below; earlier comments are context:"},
		"edited comment": {buildCommentPrompt(edited, "codex"), "[EDITED COMMENT] A user edited a comment after your previous run in this session started. Focus on the comment below; earlier comments are context:"},
		"doc discussion": {buildDocCommentPrompt(Task{DocID: "doc-1", DocThreadID: "thread-1", DocCommentAuthorName: "Ada", DocCommentContent: "OK"}), "[NEW COMMENT] Ada just wrote this in the discussion. Focus on the comment below; earlier ones are context:"},
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(tc.prompt, tc.header) {
				t.Errorf("prompt missing header %q:\n%s", tc.header, tc.prompt)
			}
			if strings.Contains(tc.prompt, "THIS comment") {
				t.Errorf("prompt still emphasizes the trigger with capitals:\n%s", tc.prompt)
			}
		})
	}
}
