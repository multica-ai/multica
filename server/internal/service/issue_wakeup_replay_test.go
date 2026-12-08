package service

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// pairRuns counts the runs one agent was started on one issue by a wakeup.
func pairRuns(t *testing.T, f principalFixture, issue pgtype.UUID, agentID string) int {
	t.Helper()
	return f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND trigger_evidence_kind='issue_wakeup'", issue, parseTestUUID(t, agentID))
}

// One fact answers a reviewer once. Two rules that both watch the same run
// ending on the same card receive the same fact at the same time, so the
// second firing is a replay of a fact the agent already answered.
func TestWakeupSameFactStartsOneRunPerAgentAcrossRules(t *testing.T) {
	f, s, issue, owner := conditionFixture(t)
	var runtime string
	f.QueryRow(t, "SELECT runtime_id::text FROM agent WHERE id=$1", owner).Scan(&runtime)
	reviewer := f.Agent(t, "Reviewer", runtime)
	wakeSetStatus(t, f, issue, "in_review")

	source := f.Task(t, owner, testutil.Cols{"issue_id": issue, "status": "running", "runtime_id": runtime})
	forward := wakeCreate(t, f, s, issue, WakeupInput{AgentID: reviewer, Kind: "event", Mode: "continuous",
		EventTypes: []string{"task.completed"}, FilterAgentID: owner, Instruction: "Review the finished run"})
	recheck := wakeCreate(t, f, s, issue, WakeupInput{AgentID: reviewer, Kind: "event", Mode: "continuous",
		EventTypes: []string{"task.completed"}, FilterAgentID: owner, Instruction: "Re-check the review"})

	f.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1", source)
	wakeTick(t, f, s, forward.ID)
	if n := pairRuns(t, f, issue, reviewer); n != 1 {
		t.Fatalf("the completed run woke the reviewer %d times, want 1", n)
	}
	// The review happened and ended, so the second rule has no waiting run it
	// could hand its inputs to: it would start a second review of one fact.
	f.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE issue_id=$1 AND agent_id=$2 AND status='queued'", issue, reviewer)
	wakeTick(t, f, s, recheck.ID)
	if n := pairRuns(t, f, issue, reviewer); n != 1 {
		t.Fatalf("the same completed run woke the reviewer again through a second rule: %d runs, want 1", n)
	}

	// A new fact still answers the reviewer.
	next := f.Task(t, owner, testutil.Cols{"issue_id": issue, "status": "running", "runtime_id": runtime})
	f.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1", next)
	wakeTick(t, f, s, forward.ID)
	if n := pairRuns(t, f, issue, reviewer); n != 2 {
		t.Fatalf("a new run of the owner did not wake the reviewer: %d runs, want 2", n)
	}
}

// A terminal card answers nothing further: both an event rule and a
// single-time rule stop, and a wake already queued for them goes away.
func TestWakeupOnTerminalIssueStartsNoRun(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	event := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", EventTypes: []string{"comment.created"}, Instruction: "Reply to the comment"})
	timed := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "at", AfterSeconds: 60, Instruction: "Check once"})
	f.Comment(t, util.UUIDToString(issue), "question")
	wakeTick(t, f, s, event.ID)
	if n := pairRuns(t, f, issue, agent); n != 1 {
		t.Fatalf("event rule started %d runs before the card went terminal, want 1", n)
	}
	wakeSetStatus(t, f, issue, "cancelled")
	wakeTick(t, f, s, timed.ID)
	if n := pairRuns(t, f, issue, agent); n != 1 {
		t.Fatalf("wake on a cancelled card started %d runs, want 1", n)
	}
	for _, id := range []pgtype.UUID{event.ID, timed.ID} {
		if n := f.Count(t, "SELECT count(*) FROM issue_wakeup WHERE id=$1 AND enabled", id); n != 0 {
			t.Fatalf("rule %s still enabled on a cancelled card", util.UUIDToString(id))
		}
	}
	if n := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND status='queued'", issue); n != 0 {
		t.Fatalf("cancelled card left %d queued wake runs", n)
	}
}

// A single-time rule is only bounded when it can carry a deadline, so a
// self-re-arming chain of them is unbounded by construction today.
func TestSingleTimeWakeTakesADeadline(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "at", AfterSeconds: 3600, ExpiresInSeconds: 7200, Instruction: "Re-check once, then stop"})
	if !w.ExpiresAt.Valid || w.ExpirySeconds.Int64 != 7200 {
		t.Fatalf("single-time rule took no deadline: expires_at=%v expiry_seconds=%v", w.ExpiresAt, w.ExpirySeconds)
	}
}

// Three generations of the same agent arming a wake for itself on the same
// card is a self-sustaining re-arm, not a review round. The first two are
// normal; the third is refused and the rule is paused as a loop.
func TestSelfArmedWakeChainIsBounded(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	ctx := context.Background()
	member := parseTestUUID(t, f.UserID)
	arm := func(source pgtype.UUID, instruction string) db.IssueWakeup {
		t.Helper()
		w, err := s.Create(ctx, issue, member, source, WakeupInput{AgentID: agent, Kind: "at", AfterSeconds: 60, Instruction: instruction})
		if err != nil {
			t.Fatal(err)
		}
		return w
	}
	latestRun := func(id pgtype.UUID) pgtype.UUID {
		t.Helper()
		var task pgtype.UUID
		f.QueryRow(t, "SELECT id FROM agent_task_queue WHERE context->>'wakeup_id'=$1", util.UUIDToString(id)).Scan(&task)
		return task
	}
	// finish ends the generation the way a real run ends it, so the next
	// generation is armed by a completed run rather than a waiting one.
	finish := func(task pgtype.UUID) {
		t.Helper()
		f.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1", task)
	}

	first := arm(pgtype.UUID{}, "Re-check the review")
	wakeTick(t, f, s, first.ID)
	finish(latestRun(first.ID))
	second := arm(latestRun(first.ID), "Re-check the review again")
	wakeTick(t, f, s, second.ID)
	if n := pairRuns(t, f, issue, agent); n != 2 {
		t.Fatalf("first two generations started %d runs, want 2", n)
	}
	finish(latestRun(second.ID))
	third := arm(latestRun(second.ID), "Re-check the review once more")
	got := wakeTick(t, f, s, third.ID)
	if n := pairRuns(t, f, issue, agent); n != 2 {
		t.Fatalf("a third self-armed generation started %d runs, want 2", n)
	}
	if got.PausedReason.String != wakeupPausedLoop {
		t.Fatalf("self-armed chain not bounded: reason=%q", got.PausedReason.String)
	}
}

// The hourly ceiling is one allowance per card per agent. Twelve one-shot
// rules for the same pair must not each get their own allowance.
func TestWakeupRateCeilingCountsTheIssueAndAgentPair(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	var runtime string
	f.QueryRow(t, "SELECT runtime_id::text FROM agent WHERE id=$1", agent).Scan(&runtime)
	first := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", Mode: "continuous",
		EventTypes: []string{"comment.created"}, Instruction: "Answer new comments"})
	for range wakeupHourlyRunLimit {
		f.Task(t, agent, testutil.Cols{"issue_id": issue, "status": "completed",
			"context": `{"wakeup_id":"` + util.UUIDToString(first.ID) + `"}`, "runtime_id": runtime,
			"trigger_evidence_kind": "issue_wakeup", "trigger_evidence_ref_id": util.UUIDToString(first.ID)})
	}
	second := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", Mode: "continuous",
		EventTypes: []string{"comment.created"}, Instruction: "Answer new comments"})
	f.Comment(t, util.UUIDToString(issue), "one more")
	got := wakeTick(t, f, s, second.ID)
	if got.Enabled || got.PausedReason.String != wakeupPausedRate {
		t.Fatalf("second rule used its own allowance: enabled=%t reason=%q", got.Enabled, got.PausedReason.String)
	}
	if n := wakeRuns(t, f, second.ID); n != 0 {
		t.Fatalf("a pair already at the ceiling started %d runs", n)
	}
}
