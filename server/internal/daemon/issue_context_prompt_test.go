package daemon

import (
	"strings"
	"testing"
)

// Issue-level status/workflow/squad state travels in the per-turn context, not
// in the cached brief, so a resumed session can reuse its prefix while each
// turn still carries the issue's real contract (MUL-5377).
func TestPerTurnContextCarriesIssueStatusAndSquadBlocks(t *testing.T) {
	t.Parallel()

	task := Task{
		IssueID:            "issue-1",
		ProjectWorkflow:    &ProjectWorkflowData{Brief: "You are handling the implement step."},
		Agent:              &AgentData{Name: "Eve"},
		SquadBriefing:      "## Squad Operating Protocol\n\nDelegate.",
		IsLeaderTask:       true,
		LeaderRoleResolved: true,
		SquadID:            "squad-1",
	}
	out := BuildPrompt(task, "claude")
	for _, want := range []string{
		"## Issue Status",
		"**Issue status — this issue follows its project workflow**",
		"replaces the built-in `in_progress` / `in_review` / `blocked` rules in the runtime brief: ignore them for this issue",
		"## Squad Operating Protocol",
		"### Squad maintenance",
		"multica squad member set-role <squad-id>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("per-turn prompt missing %q\n---\n%s", want, out)
		}
	}
}

func TestPerTurnStatusBlockCarriesCustomCatalog(t *testing.T) {
	t.Parallel()

	task := Task{
		IssueID: "issue-1",
		IssueStatuses: []IssueStatusData{
			{Key: "human_review", Name: "Human Review", Category: "started", Description: "Awaiting a person"},
		},
		IssueStatusesOmitted: 2,
		ParkedStatusKeys:     func() *[]string { k := []string{"backlog"}; return &k }(),
	}
	out := BuildPrompt(task, "claude")
	for _, want := range []string{
		"## Issue Status",
		"Available statuses by lifecycle category:",
		"`human_review` (Human Review — Awaiting a person)",
		"…and 2 more custom statuses not listed",
		"parked statuses (`backlog`) hold a child for parent review",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("per-turn status block missing %q\n---\n%s", want, out)
		}
	}
}

// A resumed turn that carries the same issue-status contract and squad
// briefing omits both; either changing re-emits the new block so a stale rule
// never survives in the session history.
func TestResumedTurnDeduplicatesStatusAndSquadBlocks(t *testing.T) {
	t.Parallel()

	base := Task{
		IssueID:            "issue-1",
		LeaderRoleResolved: true,
		IsLeaderTask:       true,
		SquadID:            "squad-1",
		SquadBriefing:      "## Squad Operating Protocol\n\nDelegate.",
	}
	base.PriorSessionID = "sess-1"
	base.TriggerCommentID = "c-1"
	base.TriggerCommentContent = "continue"

	turn1 := base
	turn1.PriorSessionID = ""
	snap := buildSessionContextSnapshot(turn1)

	same := BuildPrompt(base, "claude", WithPriorContextSnapshot(&snap))
	for _, omitted := range []string{"## Issue Status", "## Squad Operating Protocol", "### Squad maintenance"} {
		if strings.Contains(same, omitted) {
			t.Errorf("unchanged resumed turn must omit %q\n---\n%s", omitted, same)
		}
	}

	// A changed status contract re-emits only the status block.
	statusOnly := base
	statusOnly.ProjectWorkflow = &ProjectWorkflowData{Brief: "You are handling the review step."}
	p2 := BuildPrompt(statusOnly, "claude", WithPriorContextSnapshot(&snap))
	if !strings.Contains(p2, "**Issue status — this issue follows its project workflow**") {
		t.Errorf("changed status contract missing its per-turn block\n---\n%s", p2)
	}
	if strings.Contains(p2, "## Squad Operating Protocol") || strings.Contains(p2, "### Squad maintenance") {
		t.Errorf("unchanged squad block must stay omitted\n---\n%s", p2)
	}

	// A changed briefing re-emits the briefing block.
	briefingOnly := base
	briefingOnly.SquadBriefing = "## Squad Operating Protocol\n\nDelegate carefully."
	p3 := BuildPrompt(briefingOnly, "claude", WithPriorContextSnapshot(&snap))
	for _, want := range []string{"## Squad Operating Protocol", "Delegate carefully."} {
		if !strings.Contains(p3, want) {
			t.Errorf("changed squad briefing missing %q\n---\n%s", want, p3)
		}
	}
	if strings.Contains(p3, "## Issue Status") {
		t.Errorf("unchanged status block must stay omitted\n---\n%s", p3)
	}
}
