package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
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
		"Do NOT run `multica issue get` or `multica issue comment list` for this issue unless new activity arrives; start directly at step 3 with the normal status, work and delivery rules.",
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

func TestQuickCreateDraftStaging(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	text := "Investigate timeout in worker queue.\nKeep logs intact."
	name := stageQuickCreateRequest(dir, Task{QuickCreatePrompt: text})
	if name == "" {
		t.Fatal("expected staged draft filename")
	}
	got, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil || string(got) != text {
		t.Fatalf("staged draft = %q (%v), want %q", got, err, text)
	}
	prompt := BuildPrompt(Task{QuickCreatePrompt: text}, "codex", func(o *promptOpts) { o.requestDraft = name })
	if !strings.Contains(prompt, "--description-file ./"+name) {
		t.Fatalf("quick-create prompt missing staged draft hint:\n%s", prompt)
	}

	for label, task := range map[string]Task{
		"mention":   {QuickCreatePrompt: "Check why [@Deploy-Boy](mention://agent/1) failed"},
		"sub-issue": {QuickCreatePrompt: text, ParentIssueID: "parent-1"},
	} {
		staged := stageQuickCreateRequest(dir, task)
		if staged == "" {
			t.Errorf("%s: expected staged draft filename, got empty", label)
		}
	}

	for label, task := range map[string]Task{
		"empty":          {QuickCreatePrompt: ""},
		"whitespace":     {QuickCreatePrompt: "   \n\t  "},
		"source-context": {QuickCreatePrompt: text, QuickCreateSourceContext: json.RawMessage(`{"x":1}`)},
	} {
		if got := stageQuickCreateRequest(dir, task); got != "" {
			t.Errorf("%s: staged %q, want empty", label, got)
		}
	}
}

func TestFreshOpeningGuidanceGating(t *testing.T) {
	t.Parallel()
	repos := []RepoData{{URL: "https://github.com/org/repo"}}
	const (
		repoHint = "For repository work, use the listed checkout command directly with --ref"
		agHint   = "Group related, independent file reads and searches in one bounded foreground run_command"
	)

	// Eligible fresh turns receive repo & Antigravity batching guidance even
	// when FirstTurnIssue is absent (e.g., non-empty comment fresh issues or chat).
	for name, task := range map[string]Task{
		"fresh issue with first-turn record": {IssueID: "i1", FirstTurnIssue: json.RawMessage(`{"id":"i1"}`), Repos: repos},
		"fresh issue without record":         {IssueID: "i1", Repos: repos},
		"fresh chat":                         {ChatSessionID: "c1", ChatMessage: "hi", Repos: repos},
	} {
		out := BuildPrompt(task, "antigravity")
		if !strings.Contains(out, repoHint) || !strings.Contains(out, agHint) {
			t.Errorf("%s: expected fresh opening guidance in prompt:\n%s", name, out)
		}
	}

	// Non-fresh or non-isolated turns must never receive fresh-opening guidance,
	// including cross-runtime continuations that only pass PriorWorkDir.
	excluded := []struct {
		name string
		task Task
		opts []PromptOption
	}{
		{"prior session", Task{IssueID: "i1", PriorSessionID: "s1", Repos: repos}, nil},
		{"resume unavailable", Task{IssueID: "i1", PriorSessionResumeUnavailable: true, Repos: repos}, nil},
		{"prior workdir cross-runtime chat", Task{ChatSessionID: "c1", PriorWorkDir: "/tmp/old-wd", ChatMessage: "follow up", Repos: repos}, nil},
		{"prior workdir cross-runtime issue", Task{IssueID: "i1", PriorWorkDir: "/tmp/old-wd", Repos: repos}, nil},
		{"wakeup", Task{IssueID: "i1", WakeupID: "w1", Repos: repos}, nil},
		{"trigger comment", Task{IssueID: "i1", TriggerCommentID: "tc1", TriggerCommentContent: "hi", Repos: repos}, nil},
		{"shared local dir", Task{ChatSessionID: "c1", ChatMessage: "hi", Repos: repos}, []PromptOption{WithSharedLocalDirectory()}},
		{"in-place local dir issue", Task{IssueID: "i1", Repos: repos}, []PromptOption{WithInPlaceLocalDirectory()}},
		{"local worktree", Task{IssueID: "i1", Repos: repos}, []PromptOption{WithWorktreeBranch("feat/x", "abc123")}},
		{"quick create", Task{QuickCreatePrompt: "create issue", Repos: repos}, nil},
		{"doc", Task{DocID: "d1", Repos: repos}, nil},
		{"autopilot", Task{AutopilotRunID: "a1", Repos: repos}, nil},
	}
	for _, tc := range excluded {
		out := BuildPrompt(tc.task, "antigravity", tc.opts...)
		if strings.Contains(out, repoHint) || strings.Contains(out, agHint) {
			t.Errorf("%s: unexpected fresh opening guidance in prompt:\n%s", tc.name, out)
		}
	}

	// Verify WithInPlaceLocalDirectory suppresses checkout guidance without
	// injecting the shared-directory lock-exemption warning meant only for
	// lock-exempt chat turns (positive and negative check against exact heading).
	const sharedHeading = "## Shared working directory"
	sharedChat := BuildPrompt(Task{ChatSessionID: "c1", ChatMessage: "hi", Repos: repos}, "antigravity", WithSharedLocalDirectory())
	if !strings.Contains(sharedChat, sharedHeading) {
		t.Errorf("WithSharedLocalDirectory missing %q:\n%s", sharedHeading, sharedChat)
	}
	inPlaceIssue := BuildPrompt(Task{IssueID: "i1", Repos: repos}, "antigravity", WithInPlaceLocalDirectory())
	if strings.Contains(inPlaceIssue, sharedHeading) {
		t.Errorf("WithInPlaceLocalDirectory unexpectedly injected %q:\n%s", sharedHeading, inPlaceIssue)
	}
}
