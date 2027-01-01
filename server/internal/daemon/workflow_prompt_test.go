package daemon

import (
	"strings"
	"testing"
)

// A handoff note is the caller's instruction and the workflow brief comes with
// the claim (MUL-7420), so a run carries whichever it was given. The workflow
// block goes last: the prompt ahead of it does not depend on the workflow. The
// runtime brief swaps its status rules on taskHasProjectWorkflow, so that must
// agree with the rendered block (MUL-8145).
func TestBuildPromptHandoffNoteAndProjectWorkflow(t *testing.T) {
	const (
		brief = "This project's workflow — Delivery\nYou are handling the \"Code review\" step of MUL-1.\n"
		block = "[Project workflow]\n" + brief
		note  = "First line.\nSecond line."
		quote = "> First line.\n> Second line.\n"
	)
	for name, tc := range map[string]struct {
		task        Task
		want, deny  []string
		hasWorkflow bool
	}{
		"neither":             {Task{}, nil, []string{"handoff note", "[Project workflow]"}, false},
		"handoff":             {Task{HandoffNote: note}, []string{"handoff note", quote}, []string{"[Project workflow]"}, false},
		"blank workflow":      {Task{ProjectWorkflow: &ProjectWorkflowData{Brief: "  \n"}}, nil, []string{"[Project workflow]"}, false},
		"workflow":            {Task{ProjectWorkflow: &ProjectWorkflowData{Brief: brief}}, []string{block}, []string{"handoff note"}, true},
		"handoff in workflow": {Task{HandoffNote: note, ProjectWorkflow: &ProjectWorkflowData{Brief: brief}}, []string{quote, block}, nil, true},
		"wakeup in workflow":  {Task{WakeupID: "w-1", HandoffNote: "check the PR", ProjectWorkflow: &ProjectWorkflowData{Brief: brief}}, []string{"check the PR", block}, nil, true},
	} {
		t.Run(name, func(t *testing.T) {
			tc.task.IssueID = "issue-1"
			out := BuildPrompt(tc.task, "claude")
			assertPrompt(t, out, append([]string{"multica issue get issue-1"}, tc.want...), tc.deny)
			if got := taskHasProjectWorkflow(tc.task); got != tc.hasWorkflow {
				t.Errorf("taskHasProjectWorkflow = %v, want %v", got, tc.hasWorkflow)
			}
			plain := tc.task
			plain.ProjectWorkflow = nil
			if !strings.HasPrefix(out, BuildPrompt(plain, "claude")) {
				t.Errorf("the workflow changed the prompt ahead of its block:\n%s", out)
			}
		})
	}
}
