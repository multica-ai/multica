package daemon

import "testing"

// The header names who wrote the triggering comment. It must not stress the
// comment in capitals: "Focus on THIS comment" made Azure OpenAI's
// prompt-attack filter reject every comment-triggered run (GH #11978).
func TestTriggerCommentHeaders(t *testing.T) {
	t.Parallel()
	comment := Task{IssueID: "issue-1", TriggerCommentID: "comment-1", TriggerCommentContent: "OK"}
	with := func(mutate func(*Task)) string {
		task := comment
		mutate(&task)
		return buildCommentPrompt(task, "codex")
	}
	for name, tc := range map[string]struct{ prompt, header string }{
		"member":    {with(func(task *Task) { task.TriggerAuthorType = "member" }), "[NEW COMMENT] A user "},
		"agent":     {with(func(task *Task) { task.TriggerAuthorType, task.TriggerAuthorName = "agent", "Reviewer" }), "[NEW COMMENT] Another agent (Reviewer) "},
		"platform":  {with(func(task *Task) { task.TriggerAuthorType = "system" }), "[NEW COMMENT] The platform "},
		"coalesced": {with(func(task *Task) { task.CoalescedCommentIDs = []string{"comment-0"} }), "[NEW COMMENT] A user "},
		"edited": {with(func(task *Task) {
			task.PriorSessionID, task.TriggerCommentEditedAt = "session-1", "2026-12-03T04:00:00Z"
		}), "[EDITED COMMENT] A user "},
		"doc discussion": {buildDocCommentPrompt(Task{DocID: "doc-1", DocThreadID: "thread-1", DocCommentAuthorName: "Ada", DocCommentContent: "OK"}), "[NEW COMMENT] Ada "},
	} {
		t.Run(name, func(t *testing.T) {
			assertPrompt(t, tc.prompt, []string{tc.header}, []string{"THIS comment"})
		})
	}
}
