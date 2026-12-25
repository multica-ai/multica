package daemon

import (
	"strings"
	"testing"
)

// MUL-8218 / GH #9492: a resumed session may quote the pre-edit text of the
// trigger comment. The prompt must say which version is current without
// claiming the earlier run's work was undone.
func TestBuildCommentPromptEditedTrigger(t *testing.T) {
	base := Task{
		IssueID:                "issue-1",
		TriggerCommentID:       "comment-1",
		TriggerCommentContent:  "Now it connects over TLS",
		PriorSessionID:         "session-1",
		TriggerCommentEditedAt: "2026-10-26T02:20:00Z",
		TriggerCommentRevision: 3,
	}

	t.Run("edited on a resumed session", func(t *testing.T) {
		out := buildCommentPrompt(base, "claude")
		for _, want := range []string{
			"[EDITED COMMENT] A user edited a comment after your previous run in this session started.",
			"> Now it connects over TLS",
			"This comment (comment-1, revision 3) was edited at 2026-10-26T02:20:00Z. Your session history may still contain an earlier version of it. " + editedCommentGuidance,
			"The text quoted in this prompt is the current version and the only one to act on",
			"still happened and was not rolled back",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("prompt missing %q:\n%s", want, out)
			}
		}
		if got := strings.Count(out, editedCommentGuidance); got != 1 {
			t.Errorf("editedCommentGuidance count = %d, want 1:\n%s", got, out)
		}
		if strings.Contains(out, "For every edit, including the trigger, apply the rule below.") {
			t.Error("single-sided trigger edit must not emit the combined-edit lead-in")
		}
		if strings.Contains(out, "[NEW COMMENT]") {
			t.Error("edited trigger must not be announced as a new comment")
		}
	})

	t.Run("edited trigger with unedited coalesced comment", func(t *testing.T) {
		task := base
		task.CoalescedComments = []CoalescedCommentData{
			{ID: "comment-0", ThreadID: "thread-1", Content: "unchanged earlier ask"},
		}
		out := buildCommentPrompt(task, "claude")
		if got := strings.Count(out, editedCommentGuidance); got != 1 {
			t.Errorf("editedCommentGuidance count = %d, want 1:\n%s", got, out)
		}
		if strings.Contains(out, "For every edit, including the trigger, apply the rule below.") {
			t.Error("trigger-only edit with unedited coalesced comments must not use combined-edit wording")
		}
		if !strings.Contains(out, "This comment (comment-1, revision 3) was edited at 2026-10-26T02:20:00Z. Your session history may still contain an earlier version of it. "+editedCommentGuidance) {
			t.Errorf("trigger-only edit lost inline guidance:\n%s", out)
		}
	})

	t.Run("not edited", func(t *testing.T) {
		task := base
		task.TriggerCommentEditedAt = ""
		task.TriggerCommentRevision = 0
		out := buildCommentPrompt(task, "claude")
		if !strings.Contains(out, "[NEW COMMENT] A user just left a new comment.") {
			t.Errorf("unedited trigger must keep the new-comment header:\n%s", out)
		}
		if strings.Contains(out, "[EDITED COMMENT]") || strings.Contains(out, "was edited at") {
			t.Error("unedited trigger must not carry the edit note")
		}
		if got := strings.Count(out, editedCommentGuidance); got != 0 {
			t.Errorf("editedCommentGuidance count = %d, want 0:\n%s", got, out)
		}
	})

	// Without a resumed session there is no earlier version in history to
	// warn about; the daemon clears PriorSessionID when it drops the session.
	for name, mutate := range map[string]func(*Task){
		"cold start":         func(t *Task) { t.PriorSessionID = "" },
		"resume unavailable": func(t *Task) { t.PriorSessionResumeUnavailable = true },
	} {
		t.Run(name, func(t *testing.T) {
			task := base
			mutate(&task)
			out := buildCommentPrompt(task, "claude")
			if strings.Contains(out, "[EDITED COMMENT]") || strings.Contains(out, "was edited at") {
				t.Errorf("%s: edit note must only render on a resumed session:\n%s", name, out)
			}
			if got := strings.Count(out, editedCommentGuidance); got != 0 {
				t.Errorf("%s: editedCommentGuidance count = %d, want 0:\n%s", name, got, out)
			}
		})
	}
}

// An edited comment folded behind a newer, unchanged trigger must still be
// marked as the current version (review of PR #9526).
func TestBuildCommentPromptEditedCoalescedComment(t *testing.T) {
	base := Task{
		IssueID:               "issue-1",
		TriggerCommentID:      "comment-2",
		TriggerCommentContent: "Please continue",
		PriorSessionID:        "session-1",
		CoalescedComments: []CoalescedCommentData{
			{ID: "comment-1", ThreadID: "thread-1", Content: "edited instruction Y", EditedAt: "2026-10-26T02:20:00Z", Revision: 2},
			{ID: "comment-0", ThreadID: "thread-1", Content: "unchanged instruction"},
		},
	}

	out := buildCommentPrompt(base, "claude")
	for _, want := range []string{
		"[NEW COMMENT] A user just left a new comment.",
		"- comment comment-1 (A user) [thread thread-1] [EDITED at 2026-10-26T02:20:00Z, revision 2 — current version]:",
		"- comment comment-0 (A user) [thread thread-1]:",
		"1 comment(s) above marked EDITED changed after your previous run in this session started. Your session history may still contain earlier versions of them. " + editedCommentGuidance,
		"still happened and was not rolled back",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("prompt missing %q:\n%s", want, out)
		}
	}
	if got := strings.Count(out, editedCommentGuidance); got != 1 {
		t.Errorf("editedCommentGuidance count = %d, want 1:\n%s", got, out)
	}
	if strings.Contains(out, "For every edit, including the trigger, apply the rule below.") {
		t.Error("coalesced-only edit must not emit the combined-edit lead-in")
	}
	if strings.Contains(out, "[EDITED COMMENT]") {
		t.Error("an unchanged trigger must keep the new-comment header")
	}

	for name, mutate := range map[string]func(*Task){
		"cold start":         func(t *Task) { t.PriorSessionID = "" },
		"resume unavailable": func(t *Task) { t.PriorSessionResumeUnavailable = true },
	} {
		t.Run(name, func(t *testing.T) {
			task := base
			mutate(&task)
			out := buildCommentPrompt(task, "claude")
			if strings.Contains(out, "EDITED") {
				t.Errorf("%s must not mark edits:\n%s", name, out)
			}
			if got := strings.Count(out, editedCommentGuidance); got != 0 {
				t.Errorf("%s: editedCommentGuidance count = %d, want 0:\n%s", name, got, out)
			}
		})
	}
}

// MUL-11244: when both the triggering comment and one or more coalesced
// comments were edited after the resumed run started, emit editedCommentGuidance
// once at the end instead of repeating it in both blocks.
func TestBuildCommentPromptBothTriggerAndCoalescedEdited(t *testing.T) {
	base := Task{
		IssueID:                "issue-1",
		TriggerCommentID:       "comment-2",
		TriggerCommentContent:  "Now use TLS 1.3",
		TriggerCommentEditedAt: "2026-10-26T02:25:00Z",
		TriggerCommentRevision: 3,
		PriorSessionID:         "session-1",
		CoalescedComments: []CoalescedCommentData{
			{ID: "comment-1", ThreadID: "thread-1", Content: "edited instruction Y", EditedAt: "2026-10-26T02:20:00Z", Revision: 2},
			{ID: "comment-0", ThreadID: "thread-1", Content: "unchanged instruction"},
		},
	}

	t.Run("both edited on a resumed session", func(t *testing.T) {
		out := buildCommentPrompt(base, "claude")
		for _, want := range []string{
			"[EDITED COMMENT] A user edited a comment after your previous run in this session started.",
			"> Now use TLS 1.3",
			"This comment (comment-2, revision 3) was edited at 2026-10-26T02:25:00Z. Your session history may still contain an earlier version of it.\n\n",
			"- comment comment-1 (A user) [thread thread-1] [EDITED at 2026-10-26T02:20:00Z, revision 2 — current version]:",
			"  > edited instruction Y",
			"- comment comment-0 (A user) [thread thread-1]:",
			"1 comment(s) above marked EDITED changed after your previous run in this session started. Your session history may still contain earlier versions of them. For every edit, including the trigger, apply the rule below. " + editedCommentGuidance,
			"treat any earlier wording, and plans that depended on it, as withdrawn",
			"still happened and was not rolled back",
			"re-evaluate what remains against the current text",
		} {
			if !strings.Contains(out, want) {
				t.Errorf("prompt missing %q:\n%s", want, out)
			}
		}
		if got := strings.Count(out, editedCommentGuidance); got != 1 {
			t.Errorf("editedCommentGuidance count = %d, want 1:\n%s", got, out)
		}
		if strings.Contains(out, "Your session history may still contain an earlier version of it. "+editedCommentGuidance) {
			t.Errorf("trigger edit note must not repeat editedCommentGuidance when coalesced edits follow:\n%s", out)
		}
	})

	t.Run("neither edited", func(t *testing.T) {
		task := base
		task.TriggerCommentEditedAt = ""
		task.TriggerCommentRevision = 0
		task.CoalescedComments = []CoalescedCommentData{
			{ID: "comment-1", ThreadID: "thread-1", Content: "instruction Y"},
			{ID: "comment-0", ThreadID: "thread-1", Content: "unchanged instruction"},
		}
		out := buildCommentPrompt(task, "claude")
		if strings.Contains(out, "EDITED") || strings.Contains(out, "For every edit") {
			t.Errorf("unedited comments must not carry edit notices:\n%s", out)
		}
		if got := strings.Count(out, editedCommentGuidance); got != 0 {
			t.Errorf("editedCommentGuidance count = %d, want 0:\n%s", got, out)
		}
	})

	for name, mutate := range map[string]func(*Task){
		"cold start":         func(t *Task) { t.PriorSessionID = "" },
		"resume unavailable": func(t *Task) { t.PriorSessionResumeUnavailable = true },
	} {
		t.Run(name, func(t *testing.T) {
			task := base
			mutate(&task)
			out := buildCommentPrompt(task, "claude")
			if strings.Contains(out, "EDITED") || strings.Contains(out, "was edited at") || strings.Contains(out, "For every edit") {
				t.Errorf("%s must not render edit notices:\n%s", name, out)
			}
			if got := strings.Count(out, editedCommentGuidance); got != 0 {
				t.Errorf("%s: editedCommentGuidance count = %d, want 0:\n%s", name, got, out)
			}
		})
	}
}
