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
	// MUL-10754: comments folded into the run are work to address, not
	// context, so the header names them when they exist.
	coalesced := comment
	coalesced.CoalescedComments = []CoalescedCommentData{{ID: "comment-0", ThreadID: "thread-0", AuthorType: "member", Content: "earlier ask"}}
	coalescedIDs := comment
	coalescedIDs.CoalescedCommentIDs = []string{"comment-0"}
	editedCoalesced := edited
	editedCoalesced.CoalescedComments = coalesced.CoalescedComments
	const coalescedFocus = "Focus on the comment below and the earlier comments this run also covers (listed after it); other comments are context:"

	for name, tc := range map[string]struct {
		prompt string
		header string
	}{
		"new comment":               {buildCommentPrompt(comment, "codex"), "[NEW COMMENT] A user just left a new comment. Focus on the comment below; earlier comments are context:"},
		"edited comment":            {buildCommentPrompt(edited, "codex"), "[EDITED COMMENT] A user edited a comment after your previous run in this session started. Focus on the comment below; earlier comments are context:"},
		"new comment, coalesced":    {buildCommentPrompt(coalesced, "codex"), "[NEW COMMENT] A user just left a new comment. " + coalescedFocus},
		"new comment, ids only":     {buildCommentPrompt(coalescedIDs, "codex"), "[NEW COMMENT] A user just left a new comment. " + coalescedFocus},
		"edited comment, coalesced": {buildCommentPrompt(editedCoalesced, "codex"), "[EDITED COMMENT] A user edited a comment after your previous run in this session started. " + coalescedFocus},
		"doc discussion":            {buildDocCommentPrompt(Task{DocID: "doc-1", DocThreadID: "thread-1", DocCommentAuthorName: "Ada", DocCommentContent: "OK"}), "[NEW COMMENT] Ada just wrote this in the discussion. Focus on the comment below; earlier ones are context:"},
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
