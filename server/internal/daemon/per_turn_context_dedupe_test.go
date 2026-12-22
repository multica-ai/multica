package daemon

import (
	"strings"
	"testing"
)

func testPromptOpts(options ...PromptOption) promptOpts {
	var opts promptOpts
	for _, apply := range options {
		apply(&opts)
	}
	return opts
}

// Workflow, parent, worktree and shared-directory blocks are all unchanged
// across a resumed turn: they should add zero bytes, and disappear with an
// explicit clear notice when the server stops sending them.
func TestResumedTurnDeduplicatesWorkflowParentAndWorktreeBlocks(t *testing.T) {
	t.Parallel()

	options := []PromptOption{
		WithSharedLocalDirectory(),
		WithWorktreeReplayConflicts([]string{"a.txt"}),
		WithWorktreeBranch("agent/branch", "abc123"),
	}
	opts := testPromptOpts(options...)
	base := Task{
		IssueID:         "issue-1",
		ParentIssue:     &ParentIssueData{ID: "parent-1", Identifier: "MUL-1", Title: "Parent", Status: "in_progress"},
		ProjectWorkflow: &ProjectWorkflowData{Brief: "You are handling the implement step."},
	}
	snap1 := buildSessionContextSnapshotWithOpts(base, opts)

	p1 := BuildPrompt(base, "claude", options...)
	for _, want := range []string{"[Project workflow]", "[Parent issue]", "## Shared working directory", "## Unresolved merge in your working tree", "## Your task branch"} {
		if !strings.Contains(p1, want) {
			t.Fatalf("fresh prompt missing %q\n---\n%s", want, p1)
		}
	}

	turn2 := base
	turn2.PriorSessionID = "sess-1"
	turn2.TriggerCommentID = "c-2"
	turn2.TriggerCommentContent = "continue"
	options2 := append([]PromptOption{WithPriorContextSnapshot(&snap1)}, options...)
	p2 := BuildPrompt(turn2, "claude", options2...)
	for _, omitted := range []string{"[Project workflow]", "## Shared working directory", "## Unresolved merge in your working tree", "## Your task branch"} {
		if strings.Contains(p2, omitted) {
			t.Errorf("unchanged resumed turn must omit %q\n---\n%s", omitted, p2)
		}
	}
	// The parent block switches from first-turn guidance to the resumed form on
	// the first resumed turn, so it is emitted once and then settled.
	if !strings.Contains(p2, "[Parent issue]") || !strings.Contains(p2, "Reuse context only if you've read this parent") {
		t.Errorf("first resumed turn should emit the resumed parent block\n---\n%s", p2)
	}

	snap2 := buildSessionContextSnapshotWithOpts(turn2, opts)
	turn3 := turn2
	turn3.TriggerCommentID = "c-3"
	options3 := append([]PromptOption{WithPriorContextSnapshot(&snap2)}, options...)
	p3 := BuildPrompt(turn3, "claude", options3...)
	for _, omitted := range []string{"[Project workflow]", "[Parent issue]", "## Shared working directory", "## Unresolved merge in your working tree", "## Your task branch"} {
		if strings.Contains(p3, omitted) {
			t.Errorf("settled resumed turn must omit %q\n---\n%s", omitted, p3)
		}
	}

	turn4 := turn3
	turn4.ProjectWorkflow = &ProjectWorkflowData{Brief: "You are handling the review step."}
	p4 := BuildPrompt(turn4, "claude", options3...)
	if !strings.Contains(p4, "You are handling the review step.") {
		t.Errorf("changed workflow block must be re-emitted\n---\n%s", p4)
	}
	if strings.Contains(p4, "[Parent issue]") || strings.Contains(p4, "## Your task branch") {
		t.Errorf("unchanged blocks must stay omitted\n---\n%s", p4)
	}

	turn5 := turn3
	turn5.ProjectWorkflow = nil
	turn5.ParentIssue = nil
	p5 := BuildPrompt(turn5, "claude", options3...)
	for _, want := range []string{
		"This run has no project workflow contract",
		"This run has no parent issue context",
	} {
		if !strings.Contains(p5, want) {
			t.Errorf("removed context missing clear notice %q\n---\n%s", want, p5)
		}
	}

	// Changing worktree facts re-emits only the changed block.
	changedOpts := []PromptOption{
		WithSharedLocalDirectory(),
		WithWorktreeReplayConflicts([]string{"b.txt"}),
		WithWorktreeBranch("agent/branch-2", "def456"),
	}
	p6 := BuildPrompt(turn3, "claude", append([]PromptOption{WithPriorContextSnapshot(&snap2)}, changedOpts...)...)
	for _, want := range []string{"## Your task branch", "agent/branch-2", "## Unresolved merge in your working tree", "b.txt"} {
		if !strings.Contains(p6, want) {
			t.Errorf("changed worktree context missing %q\n---\n%s", want, p6)
		}
	}
	if strings.Contains(p6, "## Shared working directory") {
		t.Errorf("unchanged shared-directory block must be omitted\n---\n%s", p6)
	}
}
