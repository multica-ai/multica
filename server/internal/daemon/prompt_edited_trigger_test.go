package daemon

import (
	"strings"
	"testing"
)

// MUL-8218 / GH #9492: a resumed session may quote the pre-edit text of a
// comment. The prompt marks the current version of each edited comment and
// gives the guidance once, however many were edited. Without a resumed session
// there is no earlier version to warn about.
func TestBuildCommentPromptMarksEditedComments(t *testing.T) {
	const (
		newHeader     = "[NEW COMMENT]"
		editedHeader  = "[EDITED COMMENT]"
		triggerNote   = "(comment-2, revision 3) was edited at 2026-10-26T02:25:00Z"
		coalescedNote = "- comment comment-1 (A user) [thread thread-1] [EDITED at 2026-10-26T02:20:00Z, revision 2"
	)
	for name, tc := range map[string]struct {
		triggerEdited, coalescedEdited bool
		mutate                         func(*Task)
		want, deny                     []string
		guidance                       int
	}{
		"neither edited":     {want: []string{newHeader}, deny: []string{"EDITED", "was edited at"}},
		"trigger edited":     {triggerEdited: true, want: []string{editedHeader, triggerNote}, deny: []string{newHeader, coalescedNote}, guidance: 1},
		"coalesced edited":   {coalescedEdited: true, want: []string{newHeader, coalescedNote}, deny: []string{editedHeader, "was edited at"}, guidance: 1},
		"both edited":        {triggerEdited: true, coalescedEdited: true, want: []string{editedHeader, triggerNote, coalescedNote}, deny: []string{newHeader}, guidance: 1},
		"cold start":         {triggerEdited: true, coalescedEdited: true, mutate: func(task *Task) { task.PriorSessionID = "" }, want: []string{newHeader}, deny: []string{"EDITED", "was edited at"}},
		"resume unavailable": {triggerEdited: true, coalescedEdited: true, mutate: func(task *Task) { task.PriorSessionResumeUnavailable = true }, want: []string{newHeader}, deny: []string{"EDITED", "was edited at"}},
	} {
		t.Run(name, func(t *testing.T) {
			task := Task{
				IssueID: "issue-1", PriorSessionID: "session-1",
				TriggerCommentID: "comment-2", TriggerCommentContent: "Now use TLS 1.3",
				CoalescedComments: []CoalescedCommentData{
					{ID: "comment-1", ThreadID: "thread-1", Content: "instruction Y"},
					{ID: "comment-0", ThreadID: "thread-1", Content: "unchanged instruction"},
				},
			}
			if tc.triggerEdited {
				task.TriggerCommentEditedAt, task.TriggerCommentRevision = "2026-10-26T02:25:00Z", 3
			}
			if tc.coalescedEdited {
				task.CoalescedComments[0].EditedAt, task.CoalescedComments[0].Revision = "2026-10-26T02:20:00Z", 2
			}
			if tc.mutate != nil {
				tc.mutate(&task)
			}
			out := buildCommentPrompt(task, "claude")
			unedited := "- comment comment-0 (A user) [thread thread-1]:"
			assertPrompt(t, out, append([]string{"> Now use TLS 1.3", "> instruction Y", unedited}, tc.want...), tc.deny)
			if got := strings.Count(out, editedCommentGuidance); got != tc.guidance {
				t.Errorf("edit guidance rendered %d times, want %d:\n%s", got, tc.guidance, out)
			}
		})
	}
}
