package service

import (
	"context"
	"strings"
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

// A wake run is accounted even when it carries only the rule in its context,
// which is the shape rows written before the evidence stamp carry. Counting the
// stamp alone would hand a pair that already spent its allowance a fresh one.
func TestWakeupRateCeilingCountsRunsCarryingOnlyTheRuleInContext(t *testing.T) {
	f, s, issue, agent := conditionFixture(t)
	var runtime string
	f.QueryRow(t, "SELECT runtime_id::text FROM agent WHERE id=$1", agent).Scan(&runtime)
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "event", Mode: "continuous",
		EventTypes: []string{"comment.created"}, Instruction: "Answer new comments"})
	for range wakeupHourlyRunLimit {
		f.Task(t, agent, testutil.Cols{"issue_id": issue, "status": "completed",
			"context": `{"wakeup_id":"` + util.UUIDToString(w.ID) + `"}`, "runtime_id": runtime})
	}
	f.Comment(t, util.UUIDToString(issue), "one more")
	got := wakeTick(t, f, s, w.ID)
	if got.Enabled || got.PausedReason.String != wakeupPausedRate {
		t.Fatalf("runs carrying only the rule in context were not counted: enabled=%t reason=%q", got.Enabled, got.PausedReason.String)
	}
}

// A firing's inputs are one batch, and a batch can mix a fact the agent already
// answered with a fresh one. The answered half closes as a replay; the fresh
// fact still reaches the agent, instead of being consumed with the replay.
func TestWakeupMixedBatchKeepsTheFreshFact(t *testing.T) {
	f, s, issue, owner := conditionFixture(t)
	var runtime string
	f.QueryRow(t, "SELECT runtime_id::text FROM agent WHERE id=$1", owner).Scan(&runtime)
	reviewer := f.Agent(t, "Reviewer", runtime)
	wakeSetStatus(t, f, issue, "in_review")
	forward := wakeCreate(t, f, s, issue, WakeupInput{AgentID: reviewer, Kind: "event", Mode: "continuous",
		EventTypes: []string{"task.completed"}, FilterAgentID: owner, Instruction: "Review the finished run"})
	recheck := wakeCreate(t, f, s, issue, WakeupInput{AgentID: reviewer, Kind: "event", Mode: "continuous",
		EventTypes: []string{"task.completed"}, FilterAgentID: owner, Instruction: "Re-check the review"})

	first := f.Task(t, owner, testutil.Cols{"issue_id": issue, "status": "running", "runtime_id": runtime})
	f.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1", first)
	wakeTick(t, f, s, forward.ID)
	if n := pairRuns(t, f, issue, reviewer); n != 1 {
		t.Fatalf("the first review started %d runs, want 1", n)
	}
	f.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE issue_id=$1 AND agent_id=$2 AND status='queued'", issue, reviewer)

	// The second rule still holds the first fact. A second run of the owner
	// arrives while it waits, so the next firing carries one answered fact and
	// one fresh one.
	second := f.Task(t, owner, testutil.Cols{"issue_id": issue, "status": "running", "runtime_id": runtime})
	f.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1", second)
	wakeTick(t, f, s, recheck.ID)
	if n := pairRuns(t, f, issue, reviewer); n != 2 {
		t.Fatalf("a firing that mixed one answered fact with one fresh one started %d runs, want 2", n)
	}
	if n := f.Count(t, "SELECT count(*) FROM issue_wakeup_receipt WHERE wakeup_id=$1 AND processed_at IS NULL", recheck.ID); n != 0 {
		t.Fatalf("the mixed firing left %d inputs pending", n)
	}
	var note string
	f.QueryRow(t, "SELECT handoff_note FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND trigger_evidence_kind='issue_wakeup' ORDER BY created_at DESC LIMIT 1", issue, reviewer).Scan(&note)
	if !strings.Contains(note, second) {
		t.Fatalf("the fresh fact did not reach the run: %q", note)
	}
	if strings.Contains(note, first) {
		t.Fatalf("the answered fact was handed to the run a second time: %q", note)
	}
}

// The end of a reviewer's own run closes the review round it just delivered.
// While the card stays In Review with the review unresolved, that fact starts
// no second run of the same agent: the card is waiting on the review, not on
// another round of it. What the review is waiting for is a run of the owner
// ending, and that handoff stays a run.
func TestWakeupReviewerRunEndingStartsNoSecondReview(t *testing.T) {
	f, s, issue, owner := conditionFixture(t)
	var runtime string
	f.QueryRow(t, "SELECT runtime_id::text FROM agent WHERE id=$1", owner).Scan(&runtime)
	reviewer := f.Agent(t, "Reviewer", runtime)
	wakeSetStatus(t, f, issue, "in_review")
	forward := wakeCreate(t, f, s, issue, WakeupInput{AgentID: reviewer, Kind: "event", Mode: "continuous",
		EventTypes: []string{"task.completed"}, FilterAgentID: owner, Instruction: "Review the finished run"})
	cont := wakeCreate(t, f, s, issue, WakeupInput{AgentID: reviewer, Kind: "event", Mode: "continuous",
		EventTypes: []string{"task.completed"}, FilterAgentID: reviewer, Instruction: "Continue the review while it is unresolved"})

	ownerRun := f.Task(t, owner, testutil.Cols{"issue_id": issue, "status": "running", "runtime_id": runtime})
	f.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1", ownerRun)
	wakeTick(t, f, s, forward.ID)
	if n := pairRuns(t, f, issue, reviewer); n != 1 {
		t.Fatalf("the owner's finished run woke the reviewer %d times, want 1", n)
	}

	var review string
	f.QueryRow(t, "SELECT id::text FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND status='queued'", issue, reviewer).Scan(&review)
	f.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1", review)
	wakeTick(t, f, s, cont.ID)
	if n := pairRuns(t, f, issue, reviewer); n != 1 {
		t.Fatalf("the reviewer's own finished review (%s) started another review run on a card still In Review: %d runs, want 1", review, n)
	}
	if n := f.Count(t, "SELECT count(*) FROM issue_wakeup_receipt WHERE wakeup_id=$1 AND processed_at IS NULL", cont.ID); n != 0 {
		t.Fatalf("the settled review round left %d inputs pending", n)
	}
	if n := f.Count(t, "SELECT count(*) FROM issue_wakeup WHERE id=$1 AND enabled", cont.ID); n != 1 {
		t.Fatalf("the settled review round retired the rule that still owes the card a review")
	}

	// Settled for that agent, not for the card: a fresh run of the owner ending
	// is a distinct actionable fact and still hands the review on.
	fix := f.Task(t, owner, testutil.Cols{"issue_id": issue, "status": "running", "runtime_id": runtime})
	f.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1", fix)
	wakeTick(t, f, s, forward.ID)
	if n := pairRuns(t, f, issue, reviewer); n != 2 {
		t.Fatalf("a new run of the owner did not wake the review: %d runs, want 2", n)
	}
}
