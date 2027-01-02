package daemon

import (
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"
)

// TestMinimalPromptCommentTurn pins the minimal comment turn byte for byte:
// the member's comment, delimited but not quoted, and the command that reads the issue.
func TestMinimalPromptCommentTurn(t *testing.T) {
	t.Parallel()
	task := Task{
		IssueID:               "issue-1",
		IssueIdentifier:       "MUL-1",
		TriggerCommentID:      "comment-1",
		TriggerAuthorType:     "member",
		TriggerCommentContent: "Fix the login page.\n\nKeep the old route working.",
	}
	want := "A user commented on Multica issue MUL-1:\n\n" +
		"<user-comment>\nFix the login page.\n\nKeep the old route working.\n</user-comment>\n\n" +
		"Read the issue with `multica issue get issue-1 --compact --output json`.\n"
	if got := BuildPrompt(task, "codex", WithMinimalBrief()); got != want {
		t.Errorf("minimal comment turn:\n got: %q\nwant: %q", got, want)
	}
}

// TestMinimalPromptCarriesEveryCoveredComment: comments folded into the run
// are part of the task, so each is reproduced with its author.
func TestMinimalPromptCarriesEveryCoveredComment(t *testing.T) {
	t.Parallel()
	task := Task{
		IssueID:               "issue-1",
		TriggerCommentID:      "comment-2",
		TriggerAuthorType:     "agent",
		TriggerAuthorName:     "Reviewer",
		TriggerCommentContent: "Also update the docs.",
		CoalescedComments: []CoalescedCommentData{
			{ID: "comment-1", AuthorType: "member", AuthorName: "Sam", Content: "Rename the flag."},
		},
	}
	want := "Another agent (Reviewer) commented on Multica issue issue-1:\n\n" +
		"> Also update the docs.\n\n" +
		"Earlier comments this run also covers, oldest first:\n\n" +
		"A user:\n\n" +
		"<user-comment>\nRename the flag.\n</user-comment>\n\n" +
		"Read the issue with `multica issue get issue-1 --compact --output json`.\n"
	if got := BuildPrompt(task, "codex", WithMinimalBrief()); got != want {
		t.Errorf("minimal comment turn:\n got: %q\nwant: %q", got, want)
	}
}

// TestMinimalPromptAssignmentTurn: a cold assignment carries the issue record
// the server already read; without one it carries the read command.
func TestMinimalPromptAssignmentTurn(t *testing.T) {
	t.Parallel()
	const record = `{"id":"issue-1","identifier":"MUL-1","title":"Fix the login page"}`
	task := Task{IssueID: "issue-1", IssueIdentifier: "MUL-1", FirstTurnIssue: json.RawMessage(record)}
	want := "You are assigned Multica issue MUL-1.\n\n" +
		"The issue, as `multica issue get` prints it:\n\n```json\n" + record + "\n```\n"
	if got := BuildPrompt(task, "codex", WithMinimalBrief()); got != want {
		t.Errorf("minimal assignment turn with a record:\n got: %q\nwant: %q", got, want)
	}

	task.FirstTurnIssue = nil
	task.HandoffNote = "Only the backend part."
	want = "You are assigned Multica issue MUL-1.\n\n" +
		"Handoff note from the assigner:\n\n> Only the backend part.\n\n" +
		"Read the issue with `multica issue get issue-1 --compact --output json`.\n"
	if got := BuildPrompt(task, "codex", WithMinimalBrief()); got != want {
		t.Errorf("minimal assignment turn without a record:\n got: %q\nwant: %q", got, want)
	}
}

// TestMinimalPromptKeepsWorktreeDeliveryContract: the daemon rejects a
// worktree delivery that left its branch, so that block survives.
func TestMinimalPromptKeepsWorktreeDeliveryContract(t *testing.T) {
	t.Parallel()
	task := Task{IssueID: "issue-1", TriggerCommentID: "comment-1", TriggerCommentContent: "Fix it."}
	branch := buildWorktreeBranchBlock("agent/task", "abc123", false)
	if branch == "" {
		t.Fatal("worktree branch block is empty")
	}
	got := BuildPrompt(task, "codex", WithMinimalBrief(), WithWorktreeBranch("agent/task", "abc123"))
	if !strings.HasSuffix(got, "\n\n"+branch) {
		t.Errorf("minimal turn lost the worktree branch block:\n%s", got)
	}
}

// TestMinimalPromptLeavesOtherTurnsAlone: the option changes nothing for a
// turn the minimal message does not cover or cannot carry faithfully.
func TestMinimalPromptLeavesOtherTurnsAlone(t *testing.T) {
	t.Parallel()
	skillRefs := func(o *promptOpts) { o.chatSkillRefs = []SlashSkillRef{{Label: "review", ID: "skill-1"}} }
	cases := map[string]struct {
		task    Task
		options []PromptOption
	}{
		"chat":                    {task: Task{ChatSessionID: "chat-1", ChatMessage: "hello"}},
		"doc discussion":          {task: Task{DocID: "doc-1"}},
		"autopilot run-only":      {task: Task{AutopilotRunID: "run-1", AutopilotTitle: "Nightly"}},
		"quick-create":            {task: Task{QuickCreatePrompt: "file a bug"}},
		"wakeup":                  {task: Task{IssueID: "issue-1", WakeupID: "wakeup-1", HandoffNote: "check CI"}},
		"comment body missing":    {task: Task{IssueID: "issue-1", TriggerCommentID: "comment-1"}},
		"folded comments by id":   {task: Task{IssueID: "issue-1", TriggerCommentID: "comment-2", TriggerCommentContent: "x", CoalescedCommentIDs: []string{"comment-1"}}},
		"explicit skill selected": {task: Task{IssueID: "issue-1", TriggerCommentID: "comment-1", TriggerCommentContent: "x"}, options: []PromptOption{skillRefs}},
	}
	for name, tc := range cases {
		standard := BuildPrompt(tc.task, "codex", tc.options...)
		if got := BuildPrompt(tc.task, "codex", append([]PromptOption{WithMinimalBrief()}, tc.options...)...); got != standard {
			t.Errorf("%s: WithMinimalBrief changed the prompt:\n got: %q\nwant: %q", name, got, standard)
		}
	}
}

// TestMinimalPromptIsOffByDefault: without the option an issue turn is the
// standard prompt, reads and reply instructions included.
func TestMinimalPromptIsOffByDefault(t *testing.T) {
	t.Parallel()
	task := Task{IssueID: "issue-1", TriggerCommentID: "comment-1", TriggerCommentContent: "Fix it."}
	got := BuildPrompt(task, "codex")
	for _, want := range []string{"Your assigned issue ID is: issue-1", "multica issue comment add issue-1"} {
		if !strings.Contains(got, want) {
			t.Errorf("standard prompt lacks %q:\n%s", want, got)
		}
	}
}

func TestMinimalBriefFromRuntimeConfig(t *testing.T) {
	t.Parallel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for raw, want := range map[string]bool{
		``:                            false,
		`null`:                        false,
		`{}`:                          false,
		`{"runtime_brief":"minimal"}`: true,
		`{"runtime_brief":"full"}`:    false,
		`{"runtime_brief":"Minimal"}`: false,
		`{"runtime_brief":true}`:      false,
		`["runtime_brief","minimal"]`: false,
		`{"mode":"gateway","runtime_brief":"minimal","gateway":{"host":"h"}}`: true,
	} {
		if got := minimalBriefFromRuntimeConfig(json.RawMessage(raw), logger); got != want {
			t.Errorf("minimalBriefFromRuntimeConfig(%s) = %v, want %v", raw, got, want)
		}
	}
}

func TestMinimalBriefCoversTask(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		task Task
		want bool
	}{
		"issue assignment":   {Task{IssueID: "issue-1"}, true},
		"issue comment":      {Task{IssueID: "issue-1", TriggerCommentID: "comment-1"}, true},
		"issue wakeup":       {Task{IssueID: "issue-1", WakeupID: "wakeup-1"}, true},
		"chat":               {Task{ChatSessionID: "chat-1"}, false},
		"doc discussion":     {Task{DocID: "doc-1"}, false},
		"autopilot run-only": {Task{AutopilotRunID: "run-1"}, false},
		"quick-create":       {Task{QuickCreatePrompt: "file a bug"}, false},
	} {
		if got := minimalBriefCoversTask(tc.task); got != tc.want {
			t.Errorf("%s: minimalBriefCoversTask = %v, want %v", name, got, tc.want)
		}
	}
}
