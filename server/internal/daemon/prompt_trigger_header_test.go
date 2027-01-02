package daemon

import "testing"

// The header names who wrote the triggering comment. It must not stress the
// comment in capitals: "Focus on THIS comment" made Azure OpenAI's
// prompt-attack filter reject every comment-triggered run (GH #11978). When
// the run also covers earlier comments, they are requests to answer, and the
// header must not call them context (MUL-10754).
func TestTriggerCommentHeaders(t *testing.T) {
	t.Parallel()
	comment := Task{IssueID: "issue-1", TriggerCommentID: "comment-1", TriggerCommentContent: "OK"}
	with := func(mutate func(*Task)) string {
		task := comment
		mutate(&task)
		return buildCommentPrompt(task, "codex")
	}
	edit := func(task *Task) {
		task.PriorSessionID, task.TriggerCommentEditedAt = "session-1", "2026-12-03T04:00:00Z"
	}
	cover := func(task *Task) {
		task.CoalescedComments = []CoalescedCommentData{{ID: "comment-0", ThreadID: "comment-0", Content: "First ask"}}
	}
	for name, tc := range map[string]struct {
		prompt, header string
		covers         bool // earlier comments are part of the work
	}{
		"member":               {with(func(task *Task) { task.TriggerAuthorType = "member" }), "[NEW COMMENT] A user ", false},
		"agent":                {with(func(task *Task) { task.TriggerAuthorType, task.TriggerAuthorName = "agent", "Reviewer" }), "[NEW COMMENT] Another agent (Reviewer) ", false},
		"platform":             {with(func(task *Task) { task.TriggerAuthorType = "system" }), "[NEW COMMENT] The platform ", false},
		"edited":               {with(edit), "[EDITED COMMENT] A user ", false},
		"coalesced":            {with(cover), "[NEW COMMENT] A user ", true},
		"coalesced, ids only":  {with(func(task *Task) { task.CoalescedCommentIDs = []string{"comment-0"} }), "[NEW COMMENT] A user ", true},
		"coalesced and edited": {with(func(task *Task) { edit(task); cover(task) }), "[EDITED COMMENT] A user ", true},
		"doc discussion":       {buildDocCommentPrompt(Task{DocID: "doc-1", DocThreadID: "thread-1", DocCommentAuthorName: "Ada", DocCommentContent: "OK"}), "[NEW COMMENT] Ada ", false},
	} {
		t.Run(name, func(t *testing.T) {
			want, deny := []string{tc.header}, []string{"THIS comment"}
			covered := []string{"and the earlier comments this run also covers", "must read and address"}
			if tc.covers {
				want, deny = append(want, covered...), append(deny, "earlier comments are context")
			} else {
				deny = append(deny, covered...)
			}
			assertPrompt(t, tc.prompt, want, deny)
		})
	}
}
