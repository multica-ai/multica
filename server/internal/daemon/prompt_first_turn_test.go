package daemon

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestBuildPromptFirstTurnIssueAnswersOpeningReads pins MUL-11514: a claim
// carrying first_turn_issue gets that record in place of the two opening read
// commands, while a claim without it keeps them byte for byte.
func TestBuildPromptFirstTurnIssueAnswersOpeningReads(t *testing.T) {
	t.Parallel()
	const record = `{"id":"issue-1","identifier":"MUL-1","title":"Fix the login page","status":"todo","description":"Use the ` + "```" + ` fence"}`
	var task Task
	if err := json.Unmarshal([]byte(`{"issue_id":"issue-1","first_turn_issue":`+record+`}`), &task); err != nil {
		t.Fatal(err)
	}

	out := BuildPrompt(task, "claude")
	for _, want := range []string{
		"which answers workflow steps 1 and 2: the issue has no comments yet, and this is its record as `multica issue get issue-1 --compact --output json` prints it:",
		"```json\n" + record + "\n```\n",
		"Work from this record without reading the issue or its comments again, then complete the task.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("prompt lacks %q:\n%s", want, out)
		}
	}
	for _, stale := range []string{"multica issue get issue-1 --compact --output json` and scan", "multica issue comment list issue-1"} {
		if strings.Contains(out, stale) {
			t.Errorf("prompt still hands over an opening read (%q):\n%s", stale, out)
		}
	}

	task.FirstTurnIssue = nil
	if out := BuildPrompt(task, "claude"); !strings.Contains(out, "Read the issue with `multica issue get issue-1 --compact --output json` and scan comment threads with `multica issue comment list issue-1 --roots-only --summary --compact --output json` in the same turn (workflow step 2), then complete the task.") {
		t.Errorf("prompt without a first-turn record lost the opening reads:\n%s", out)
	}
}

// TestBuildPromptFirstTurnIssueOnlyReplacesAssignmentOpening: every other run
// has its own opening and ignores the record, and a sub-issue still reads its
// parent — the record answers this issue's reads, not the parent's.
func TestBuildPromptFirstTurnIssueOnlyReplacesAssignmentOpening(t *testing.T) {
	t.Parallel()
	record := json.RawMessage(`{"id":"issue-1","title":"T"}`)
	for name, task := range map[string]Task{
		"comment": {IssueID: "issue-1", TriggerCommentID: "c1", TriggerCommentContent: "please look", FirstTurnIssue: record},
		"wakeup":  {IssueID: "issue-1", WakeupID: "w1", HandoffNote: "check CI", FirstTurnIssue: record},
	} {
		if out := BuildPrompt(task, "claude"); strings.Contains(out, string(record)) {
			t.Errorf("%s prompt rendered the first-turn record:\n%s", name, out)
		}
	}

	out := BuildPrompt(Task{
		IssueID:        "issue-1",
		FirstTurnIssue: record,
		ParentIssue:    &ParentIssueData{ID: "parent-uuid", Identifier: "MUL-9", Title: "Parent", Status: "in_progress"},
	}, "claude")
	if !strings.Contains(out, "Read the parent in your first turn: `multica issue get parent-uuid --compact --output json`") {
		t.Errorf("sub-issue prompt with a first-turn record lost the parent reads:\n%s", out)
	}
	if strings.Contains(out, "the reads above") {
		t.Errorf("sub-issue prompt points at opening reads the record replaced:\n%s", out)
	}
}

// A first-turn record must not push a turn past the Windows command-line limit
// for runtimes that take the turn, and possibly the runtime brief, as an
// argument. The daemon drops the record when this reports false.
func TestFirstTurnIssueFitsCommandLine(t *testing.T) {
	t.Parallel()
	text := func(n int) string { return strings.Repeat("a", n) }
	for _, tc := range []struct {
		name, goos, provider, brief, prompt string
		want                                bool
	}{
		{"other platforms take long arguments", "linux", "openclaw", text(40 << 10), text(20 << 10), true},
		{"a turn within the budget", "windows", "openclaw", text(10 << 10), text(6 << 10), true},
		{"the inline brief counts", "windows", "openclaw", text(20 << 10), text(6 << 10), false},
		{"a brief kept on disk does not", "windows", "claude", text(20 << 10), text(6 << 10), true},
		{"quoting counts", "windows", "claude", "", strings.Repeat(`"`, 13<<10), false},
	} {
		if got := firstTurnIssueFitsCommandLine(tc.goos, tc.provider, tc.brief, tc.prompt); got != tc.want {
			t.Errorf("%s: fits = %v, want %v", tc.name, got, tc.want)
		}
	}
}
