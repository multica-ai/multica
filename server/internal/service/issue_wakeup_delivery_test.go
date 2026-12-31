package service

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
)

// deliveryWave is childWave for a rule that waits for delivery: runs start and
// end the way a daemon reports them.
type deliveryWave struct{ childWave }

func newDeliveryWave(t *testing.T) deliveryWave {
	t.Helper()
	c := newChildWave(t)
	c.Exec(t, `UPDATE workspace SET settings='{"system_wakeup_child_done_timing":"delivered"}' WHERE id=$1`, c.WorkspaceID)
	return deliveryWave{c}
}

func (c deliveryWave) text(t *testing.T, sql string, args ...any) (out string) {
	t.Helper()
	c.QueryRow(t, sql, args...).Scan(&out)
	return out
}

// worker adds a sub-issue assigned to the fixture's agent, with a run going.
func (c deliveryWave) worker(t *testing.T, stage int) (issue, run string) {
	t.Helper()
	issue = c.child(t, "in_progress", stage)
	c.Exec(t, "UPDATE issue SET assignee_type='agent',assignee_id=$2 WHERE id=$1", issue, c.agent)
	return issue, c.run(t, issue)
}

func (c deliveryWave) run(t *testing.T, issue string) string {
	t.Helper()
	return c.start(t, issue, "running")
}

func (c deliveryWave) start(t *testing.T, issue, status string) string {
	t.Helper()
	cols := testutil.Cols{"issue_id": issue, "status": status, "originator_user_id": c.UserID, "accountable_user_id": c.UserID,
		"runtime_id": c.text(t, "SELECT runtime_id::text FROM agent WHERE id=$1", c.agent)}
	if status == "running" {
		cols["started_at"] = testutil.Raw("now()")
	}
	return c.Task(t, c.agent, cols)
}

func (c deliveryWave) end(t *testing.T, run, status string) {
	t.Helper()
	c.Exec(t, "UPDATE agent_task_queue SET status=$2,completed_at=clock_timestamp() WHERE id=$1", run, status)
	task, err := c.q.GetAgentTask(context.Background(), parseTestUUID(t, run))
	if err != nil {
		t.Fatal(err)
	}
	c.s.Tasks.NotifyTaskFinished(task)
}

// byRun writes the way an agent does from inside this run.
func (c deliveryWave) byRun(t *testing.T, run, sql string, args ...any) {
	t.Helper()
	tx, err := c.Pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err = tx.Exec(t.Context(), "SELECT set_config('multica.source_task_id',$1,true)", run); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(t.Context(), sql, args...); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// woken asserts the runs the rule has started so far. Unlike woke it leaves the
// newest one going, so a test can end it like a run.
func (c deliveryWave) woken(t *testing.T, step string, want int) {
	t.Helper()
	if n := c.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND context->>'wakeup_system'='child_done'", c.issue); n != want {
		t.Fatalf("%s: child_done started %d runs, want %d", step, n, want)
	}
}

// finishParent ends every run the rule started on the parent.
func (c deliveryWave) finishParent(t *testing.T) {
	t.Helper()
	c.Exec(t, "UPDATE agent_task_queue SET status='completed',started_at=now(),completed_at=now() WHERE issue_id=$1 AND status='queued'", c.issue)
}

// outcomes reads the sub-issue list of the newest wake as "outcome" or
// "outcome*" when it changed since the previous one.
func (c deliveryWave) outcomes(t *testing.T) map[string]string {
	t.Helper()
	raw := c.text(t, `SELECT payload->'observed' FROM issue_wakeup_receipt r JOIN issue_wakeup w ON w.id=r.wakeup_id
		WHERE w.issue_id=$1 AND r.event_type='condition.met' ORDER BY r.created_at DESC LIMIT 1`, c.issue)
	var observed struct {
		SubIssues []subIssueFact `json:"sub_issues"`
	}
	if err := json.Unmarshal([]byte(raw), &observed); err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, fact := range observed.SubIssues {
		id := c.text(t, "SELECT i.id::text FROM issue i JOIN workspace w ON w.id=i.workspace_id WHERE i.workspace_id=$1 AND w.issue_prefix||'-'||i.number=$2", c.WorkspaceID, fact.Issue)
		if out[id] = fact.Outcome; fact.Changed {
			out[id] += "*"
		}
	}
	return out
}

func wantOutcomes(t *testing.T, step string, got, want map[string]string) {
	t.Helper()
	for id, outcome := range want {
		if got[id] != outcome {
			t.Errorf("%s: outcome %q, want %q (all: %v)", step, got[id], outcome, got)
		}
	}
	if len(got) != len(want) {
		t.Errorf("%s: %d sub-issues listed, want %d", step, len(got), len(want))
	}
}

// One wake per round: when the last sub-issue stops, whatever each one's
// outcome. Rework is another round although no status changes, and accepting
// what the assignee already heard about is not.
func TestDeliveryWakesOncePerRound(t *testing.T) {
	c := newDeliveryWave(t)
	first, firstRun := c.worker(t, 0)
	second, secondRun := c.worker(t, 0)
	third, thirdRun := c.worker(t, 0)
	parked := c.child(t, "backlog", 0)
	c.pass(t)

	c.set(t, first, "in_review")
	c.pass(t)
	c.woken(t, "delivered, run still going", 0)
	c.end(t, firstRun, "completed")
	c.set(t, second, "blocked")
	c.pass(t)
	c.end(t, secondRun, "completed")
	c.woken(t, "one delivered, one blocked, one running", 0)
	c.end(t, thirdRun, "failed")
	c.woken(t, "the last run failed", 1)
	wantOutcomes(t, "first round", c.outcomes(t), map[string]string{first: "delivered*", second: "blocked*", third: "run_failed*", parked: "not_started"})
	c.finishParent(t)
	c.tick(t)
	c.pass(t)
	c.woken(t, "nothing changed", 1)

	// Rework: the sub-issue stays in review while its agent runs again.
	c.end(t, c.run(t, first), "completed")
	c.woken(t, "reworked", 2)
	wantOutcomes(t, "second round", c.outcomes(t), map[string]string{first: "delivered*", second: "blocked", third: "run_failed", parked: "not_started"})
	c.finishParent(t)

	c.set(t, first, "done")
	c.pass(t)
	c.set(t, third, "done")
	c.pass(t)
	c.woken(t, "accepting what stopped before", 2)
	c.set(t, parked, "cancelled")
	c.pass(t)
	c.woken(t, "calling off work that never started", 2)
	c.set(t, second, "done")
	c.pass(t)
	c.woken(t, "the blocked one got finished", 3)
}

// A sub-issue somebody still works on holds the round, in every way the
// platform knows somebody is on it.
func TestDeliveryWaitsForEveryoneAtWork(t *testing.T) {
	c := newDeliveryWave(t)
	_, run := c.worker(t, 0)
	member := c.child(t, "todo", 0)
	c.Exec(t, "UPDATE issue SET assignee_type='member',assignee_id=$2 WHERE id=$1", member, c.UserID)
	c.pass(t)
	c.end(t, run, "completed")
	c.woken(t, "a member has not delivered", 0)
	c.set(t, member, "in_review")
	c.pass(t)
	c.woken(t, "the member delivered", 1)
	c.finishParent(t)

	// The agent stopped, but set itself a wakeup.
	waiting, run := c.worker(t, 0)
	c.pass(t)
	wakeup := wakeCreate(t, c.principalFixture, c.s, parseTestUUID(t, waiting), WakeupInput{AgentID: c.agent, Kind: "at", Mode: "once", Instruction: "Check the deploy", AfterSeconds: 3600})
	c.Cleanup(t, "DELETE FROM issue_wakeup WHERE id=$1", wakeup.ID)
	c.end(t, run, "completed")
	c.woken(t, "waits for its own wakeup", 1)

	// Nothing announces that the wakeup went away; the rule checks again.
	c.Exec(t, "UPDATE issue_wakeup SET enabled=false WHERE id=$1", wakeup.ID)
	c.Exec(t, "UPDATE issue_wakeup SET next_fire_at=now()-interval '1 second' WHERE issue_id=$1 AND next_fire_at IS NOT NULL", c.issue)
	c.tick(t)
	c.woken(t, "the wakeup is off", 2)
	c.finishParent(t)

	// A run that never started delivers nothing.
	idle := c.child(t, "todo", 0)
	c.Exec(t, "UPDATE issue SET assignee_type='agent',assignee_id=$2 WHERE id=$1", idle, c.agent)
	queued := c.start(t, idle, "queued")
	c.pass(t)
	c.end(t, queued, "cancelled")
	c.woken(t, "cancelled before it started", 2)
}

// An agent may close its sub-issue, and with it a stage, while its run goes on.
// The round ends with the run, and the closed stage belongs to the same wake.
func TestDeliveryWaitsForTheRunOfAClosedSubIssue(t *testing.T) {
	c := newDeliveryWave(t)
	first, firstRun := c.worker(t, 0)
	second, secondRun := c.worker(t, 0)
	c.pass(t)
	c.set(t, first, "in_review")
	c.end(t, firstRun, "completed")
	c.set(t, second, "done")
	c.pass(t)
	c.woken(t, "closed, its run still going", 0)
	c.end(t, secondRun, "completed")
	c.woken(t, "its run ended", 1)
	c.finishParent(t)

	staged, run := c.worker(t, 1)
	c.child(t, "backlog", 2)
	c.set(t, first, "done")
	c.pass(t)
	c.set(t, staged, "done")
	c.pass(t)
	c.tick(t)
	c.woken(t, "stage 1 closed, its run still going", 1)
	if n := c.Count(t, "SELECT count(*) FROM issue_wakeup WHERE issue_id=$1 AND next_fire_at IS NOT NULL", c.issue); n != 1 {
		t.Fatal("the rule owes the closed stage but does not check again")
	}
	c.end(t, run, "completed")
	c.woken(t, "that run ended too", 2)
	c.finishParent(t)
	c.pass(t)
	c.tick(t)
	c.woken(t, "nothing changed", 2)

	// Done by someone else while its run waits in the queue.
	queued := c.child(t, "todo", 0)
	c.Exec(t, "UPDATE issue SET assignee_type='agent',assignee_id=$2 WHERE id=$1", queued, c.agent)
	run = c.start(t, queued, "queued")
	c.set(t, queued, "done")
	c.pass(t)
	c.woken(t, "closed, its run may still start", 2)
	c.end(t, run, "cancelled")
	c.woken(t, "closed, its run was called off", 3)
}

// A status from the round before says nothing about rework that failed. One
// written during the failed run, or after it, does.
func TestDeliveryReportsFailedRework(t *testing.T) {
	c := newDeliveryWave(t)
	a, run := c.worker(t, 0)
	c.pass(t)
	c.set(t, a, "in_review")
	c.end(t, run, "completed")
	c.woken(t, "delivered", 1)
	c.finishParent(t)

	c.end(t, c.run(t, a), "failed")
	c.woken(t, "rework failed", 2)
	wantOutcomes(t, "rework failed", c.outcomes(t), map[string]string{a: "run_failed*"})
	c.finishParent(t)
	c.end(t, c.run(t, a), "cancelled")
	c.woken(t, "rework stopped by someone", 3)
	wantOutcomes(t, "rework stopped", c.outcomes(t), map[string]string{a: "run_cancelled*"})
	c.finishParent(t)

	c.set(t, a, "in_progress")
	run = c.run(t, a)
	c.set(t, a, "in_review")
	c.end(t, run, "failed")
	c.woken(t, "delivered, then its run failed", 4)
	wantOutcomes(t, "delivered in the failed run", c.outcomes(t), map[string]string{a: "delivered*"})
	c.finishParent(t)

	c.end(t, c.run(t, a), "failed")
	c.woken(t, "rework failed again", 5)
	c.finishParent(t)
	c.set(t, a, "done")
	c.pass(t)
	c.woken(t, "accepted as it is", 5)
	children, err := ReadSubIssueDelivery(t.Context(), c.Pool, c.q, parseTestUUID(t, c.WorkspaceID), c.issue)
	if err != nil || len(children) != 1 || children[0].Undelivered() {
		t.Fatalf("closed after the failure = %+v (%v)", children, err)
	}
}

// A rule that is off records nothing that only delivery needs, on the issue and
// as the workspace default a parent without a rule would follow.
func TestDeliveryRecordsNothingWhileOff(t *testing.T) {
	c := newDeliveryWave(t)
	ctx := context.Background()
	recorded := func() int {
		return c.Count(t, "SELECT count(*) FROM issue_child_event WHERE workspace_id=$1 AND kind IN ('changed','ran')", c.WorkspaceID)
	}
	deliver := func() {
		t.Helper()
		a, run := c.worker(t, 0)
		c.set(t, a, "in_review")
		c.end(t, run, "completed")
	}
	c.child(t, "backlog", 0)
	c.pass(t)
	off, on := false, true
	if _, err := c.s.UpdateChildDoneRule(ctx, c.issue, parseTestUUID(t, c.UserID), SystemWakeupInput{Enabled: &off}); err != nil {
		t.Fatal(err)
	}
	deliver()
	if n := recorded(); n != 0 {
		t.Fatalf("a rule that is off recorded %d changes", n)
	}
	if _, err := c.s.UpdateChildDoneRule(ctx, c.issue, parseTestUUID(t, c.UserID), SystemWakeupInput{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	c.woken(t, "delivered while the rule was off", 0)
	deliver()
	c.woken(t, "delivered after it was turned on", 1)

	reads := func(settings string) (out bool) {
		t.Helper()
		c.Exec(t, "UPDATE workspace SET settings=$2 WHERE id=$1", c.WorkspaceID, settings)
		c.QueryRow(t, "SELECT child_rule_reads_delivery($1,gen_random_uuid())", c.WorkspaceID).Scan(&out)
		return out
	}
	for settings, want := range map[string]bool{
		`{}`: false,
		`{"system_wakeup_child_done_timing":"closed"}`:                                     false,
		`{"system_wakeup_child_done_timing":"delivered"}`:                                  true,
		`{"system_wakeup_child_done_timing":"delivered","system_wakeup_child_done":true}`:  true,
		`{"system_wakeup_child_done_timing":"delivered","system_wakeup_child_done":false}`: false,
	} {
		if got := reads(settings); got != want {
			t.Errorf("without a rule, %s reads delivery = %v, want %v", settings, got, want)
		}
	}
}

// A sub-issue whose agent handed out sub-issues of its own is not finished.
func TestDeliveryFollowsNestedSubIssues(t *testing.T) {
	c := newDeliveryWave(t)
	middle, run := c.worker(t, 0)
	c.pass(t)
	leaf := c.Issue(t, "leaf", testutil.Cols{"parent_issue_id": middle, "status": "in_progress", "assignee_type": "agent", "assignee_id": c.agent})
	c.Cleanup(t, "DELETE FROM issue_child_event WHERE parent_id=$1", middle)
	c.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", middle)
	c.Cleanup(t, testutil.DeleteTasksWhere("issue_id=$1"), middle)
	leafRun := c.run(t, leaf)
	if err := c.s.ProcessChildEvents(context.Background(), parseTestUUID(t, middle)); err != nil {
		t.Fatal(err)
	}
	c.end(t, run, "completed")
	c.woken(t, "its own sub-issue is running", 0)

	c.end(t, leafRun, "completed")
	c.woken(t, "its agent is about to be woken", 0)
	next := c.text(t, "SELECT id::text FROM agent_task_queue WHERE issue_id=$1 AND context->>'wakeup_system'='child_done'", middle)
	c.Exec(t, "UPDATE agent_task_queue SET status='running',started_at=now() WHERE id=$1", next)
	c.set(t, middle, "in_review")
	c.pass(t)
	c.end(t, next, "completed")
	c.woken(t, "its agent wrapped up", 1)
}

// While the parent's agent works on the parent it may still hand out work, and
// what it does there itself is no news to it.
func TestDeliveryHoldsWhileTheParentRuns(t *testing.T) {
	c := newDeliveryWave(t)
	parentRun := c.run(t, util.UUIDToString(c.issue))
	_, run := c.worker(t, 0)
	c.pass(t)
	c.end(t, run, "completed")
	c.woken(t, "the parent's agent is still handing out work", 0)
	c.end(t, parentRun, "completed")
	c.woken(t, "its run ended", 1)
	c.finishParent(t)

	parentRun = c.run(t, util.UUIDToString(c.issue))
	own := c.child(t, "todo", 0)
	c.byRun(t, parentRun, "UPDATE issue SET status='done' WHERE id=$1", own)
	c.pass(t)
	c.end(t, parentRun, "completed")
	c.woken(t, "it finished the sub-issue itself", 1)

	// Accepting a delivery it did not hear about through a wake settles that one
	// alone; what happens to the sub-issue later is news again.
	parentRun = c.run(t, util.UUIDToString(c.issue))
	accepted, run := c.worker(t, 0)
	open, openRun := c.worker(t, 0)
	c.pass(t)
	c.set(t, accepted, "in_review")
	c.end(t, run, "completed")
	c.byRun(t, parentRun, "UPDATE issue SET status='done' WHERE id=$1", accepted)
	c.pass(t)
	c.end(t, parentRun, "completed")
	c.set(t, open, "in_review")
	c.end(t, openRun, "completed")
	c.woken(t, "the other one delivered", 2)
	if got := c.outcomes(t); got[accepted] != "delivered" || got[open] != "delivered*" {
		t.Fatalf("outcomes = %v, want only %s changed", got, open)
	}
	c.finishParent(t)

	parentRun = c.run(t, util.UUIDToString(c.issue))
	again := c.run(t, accepted)
	c.end(t, again, "completed")
	c.byRun(t, parentRun, "UPDATE issue SET status='in_progress' WHERE id=$1", accepted)
	c.byRun(t, parentRun, "UPDATE issue SET status='done' WHERE id=$1", accepted)
	c.pass(t)
	c.end(t, parentRun, "completed")
	c.tick(t)
	c.woken(t, "it accepted everything itself", 2)
	c.end(t, c.run(t, accepted), "failed")
	c.woken(t, "it ran once more", 3)
}

// Delivery does not advance stages: the assignee hears about the delivery, and
// again when closing the stage leaves the next one to promote. A next stage the
// platform starts by itself belongs to the next round.
func TestDeliveryAndStages(t *testing.T) {
	c := newDeliveryWave(t)
	first, run := c.worker(t, 1)
	second := c.child(t, "backlog", 2)
	c.pass(t)
	c.set(t, first, "in_review")
	c.end(t, run, "completed")
	c.woken(t, "stage 1 delivered", 1)
	c.finishParent(t)
	c.set(t, first, "done")
	c.pass(t)
	c.woken(t, "stage 1 closed, stage 2 is parked", 2)
	c.finishParent(t)

	c.Exec(t, "UPDATE issue SET assignee_type='agent',assignee_id=$2,status='todo' WHERE id=$1", second, c.agent)
	third := c.child(t, "todo", 3)
	c.Exec(t, "UPDATE issue SET assignee_type='agent',assignee_id=$2 WHERE id=$1", third, c.agent)
	run = c.run(t, second)
	c.pass(t)
	c.set(t, second, "done")
	c.pass(t)
	c.end(t, run, "completed")
	c.woken(t, "stage 2 closed, stage 3 is about to start", 2)
	c.Exec(t, "UPDATE issue_wakeup SET condition_state='ready',next_fire_at=NULL WHERE issue_id=$1 AND system_rule='blockers_done'", third)
	c.end(t, c.run(t, third), "completed")
	c.woken(t, "stage 3 stopped", 3)
}

// A stage that closes while the parent's agent works on the parent is part of
// the wake after that run, together with what was delivered, and nothing is
// reported twice.
func TestDeliveryStageWakeWaitsForTheParentRun(t *testing.T) {
	t.Run("one wake for the closed stage and the ended run", func(t *testing.T) {
		c := newDeliveryWave(t)
		parentRun := c.run(t, util.UUIDToString(c.issue))
		first, run := c.worker(t, 1)
		c.child(t, "backlog", 2)
		c.pass(t)
		c.set(t, first, "done")
		c.pass(t)
		c.end(t, run, "completed")
		c.tick(t)
		c.woken(t, "the parent's agent is still working", 0)

		// The daemon can claim whatever is queued before the end of the run is
		// announced, so nothing may be waiting there.
		c.end(t, parentRun, "completed")
		c.woken(t, "its run ended", 1)
		wake := c.text(t, "SELECT id::text FROM agent_task_queue WHERE issue_id=$1 AND status='queued'", c.issue)
		c.Exec(t, "UPDATE agent_task_queue SET status='running',started_at=clock_timestamp() WHERE id=$1", wake)
		c.end(t, wake, "completed")
		c.tick(t)
		c.woken(t, "the wake ended", 1)
	})

	t.Run("still owed after the agent adds a sub-issue", func(t *testing.T) {
		c := newDeliveryWave(t)
		first, run := c.worker(t, 1)
		second := c.child(t, "backlog", 2)
		c.pass(t)
		c.set(t, first, "in_review")
		c.end(t, run, "completed")
		c.woken(t, "stage 1 delivered", 1)
		c.finishParent(t)

		parentRun := c.run(t, util.UUIDToString(c.issue))
		c.set(t, first, "done")
		c.pass(t)
		third := c.child(t, "backlog", 3)
		c.pass(t)
		c.woken(t, "the parent's agent is still working", 1)
		c.end(t, parentRun, "completed")
		c.woken(t, "stage 2 is still parked", 2)
		wantOutcomes(t, "stage wake", c.outcomes(t), map[string]string{first: "delivered", second: "not_started", third: "not_started"})
	})

	t.Run("no longer owed once the agent promoted the next stage", func(t *testing.T) {
		c := newDeliveryWave(t)
		first, run := c.worker(t, 1)
		second := c.child(t, "backlog", 2)
		c.pass(t)
		c.set(t, first, "in_review")
		c.end(t, run, "completed")
		c.finishParent(t)

		parentRun := c.run(t, util.UUIDToString(c.issue))
		c.set(t, first, "done")
		c.pass(t)
		c.byRun(t, parentRun, "UPDATE issue SET status='todo',assignee_type='agent',assignee_id=$2 WHERE id=$1", second, c.agent)
		c.pass(t)
		c.end(t, parentRun, "completed")
		c.tick(t)
		c.woken(t, "stage 2 is on its way", 1)
	})

	t.Run("not for a stage the agent closed itself", func(t *testing.T) {
		c := newDeliveryWave(t)
		first, run := c.worker(t, 1)
		c.child(t, "backlog", 2)
		c.pass(t)
		c.set(t, first, "in_review")
		c.end(t, run, "completed")
		c.finishParent(t)

		parentRun := c.run(t, util.UUIDToString(c.issue))
		c.byRun(t, parentRun, "UPDATE issue SET status='done' WHERE id=$1", first)
		c.pass(t)
		c.end(t, parentRun, "completed")
		c.tick(t)
		c.woken(t, "it knows the stage is closed", 1)
	})

	// Stage 1 was closed by somebody else while the agent works, so it is owed a
	// wake about stage 2. What happens to stage 2 then decides.
	for _, tc := range []struct {
		name     string
		doneToo  bool // stage 2 also holds a finished sub-issue
		external bool
		sql      string
		want     int
	}{
		{"the agent closes what stage 2 held", false, false, "UPDATE issue SET status='cancelled' WHERE id=$1", 1},
		{"the agent moves it on", false, false, "UPDATE issue SET stage=3 WHERE id=$1", 1},
		{"the agent moves the last open one on", true, false, "UPDATE issue SET stage=3 WHERE id=$1", 1},
		{"the agent takes it out of its stage", false, false, "UPDATE issue SET stage=NULL WHERE id=$1", 1},
		{"somebody else closes what stage 2 held", false, true, "UPDATE issue SET status='cancelled' WHERE id=$1", 2},
		{"somebody else moves it on", false, true, "UPDATE issue SET stage=3 WHERE id=$1", 2},
		{"somebody else moves the last open one on", true, true, "UPDATE issue SET stage=3 WHERE id=$1", 2},
		{"the agent only renames it", false, false, "UPDATE issue SET title='Renamed' WHERE id=$1", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newDeliveryWave(t)
			first, run := c.worker(t, 1)
			if tc.doneToo {
				c.child(t, "done", 2)
			}
			second := c.child(t, "backlog", 2)
			c.child(t, "backlog", 3)
			c.pass(t)
			c.set(t, first, "in_review")
			c.end(t, run, "completed")
			c.finishParent(t)

			parentRun := c.run(t, util.UUIDToString(c.issue))
			c.set(t, first, "done")
			c.pass(t)
			if tc.external {
				c.Exec(t, tc.sql, second)
			} else {
				c.byRun(t, parentRun, tc.sql, second)
			}
			c.pass(t)
			c.woken(t, "the parent's agent is still working", 1)
			c.end(t, parentRun, "completed")
			c.tick(t)
			c.woken(t, "its run ended", tc.want)
		})
	}

	// Stages 1 and 2 delivered and the agent heard; somebody closed them while
	// it works. It never learns about that if the wake about stage 3 is lost.
	twoStages := func(t *testing.T) (c deliveryWave, parentRun, first, second, third string) {
		t.Helper()
		c = newDeliveryWave(t)
		first, run := c.worker(t, 1)
		second, run2 := c.worker(t, 2)
		third = c.child(t, "backlog", 3)
		c.child(t, "backlog", 4)
		c.pass(t)
		c.set(t, first, "in_review")
		c.end(t, run, "completed")
		c.set(t, second, "in_review")
		c.end(t, run2, "completed")
		c.woken(t, "first round", 1)
		c.finishParent(t)
		return c, c.run(t, util.UUIDToString(c.issue)), first, second, third
	}

	t.Run("still owed after the agent moves work to an earlier stage and back", func(t *testing.T) {
		c, parentRun, first, second, third := twoStages(t)
		other := c.child(t, "backlog", 3)
		c.set(t, first, "done")
		c.set(t, second, "done")
		c.pass(t)
		for _, stage := range []int{2, 3} {
			c.byRun(t, parentRun, "UPDATE issue SET stage=$2 WHERE id=$1", other, stage)
			c.pass(t)
		}
		c.end(t, parentRun, "completed")
		c.woken(t, "stage 3 still waits", 2)
		wantOutcomes(t, "stage wake", c.outcomes(t), map[string]string{first: "delivered", second: "delivered", third: "not_started", other: "not_started",
			c.text(t, "SELECT id::text FROM issue WHERE parent_issue_id=$1 AND stage=4", c.issue): "not_started"})
	})

	t.Run("still owed after the parent was parked", func(t *testing.T) {
		c, parentRun, first, second, _ := twoStages(t)
		c.set(t, first, "done")
		c.set(t, second, "done")
		c.pass(t)
		c.set(t, util.UUIDToString(c.issue), "backlog")
		c.tick(t)
		c.set(t, c.text(t, "SELECT id::text FROM issue WHERE parent_issue_id=$1 AND stage=3", c.issue), "cancelled")
		c.pass(t)
		c.byRun(t, parentRun, "UPDATE issue SET status='in_progress' WHERE id=$1", c.issue)
		c.tick(t)
		c.woken(t, "the parent's agent is still working", 1)
		c.end(t, parentRun, "completed")
		c.woken(t, "stage 4 waits, by somebody else's doing", 2)
	})

	t.Run("parking the next stage's work closes nothing", func(t *testing.T) {
		c := newDeliveryWave(t)
		first, run := c.worker(t, 1)
		second := c.child(t, "blocked", 2)
		c.Exec(t, "UPDATE issue SET assignee_type='agent',assignee_id=$2 WHERE id=$1", second, c.agent)
		c.pass(t)
		c.set(t, first, "done")
		c.end(t, run, "completed")
		c.woken(t, "first round", 1)
		c.finishParent(t)
		c.set(t, second, "backlog")
		c.pass(t)
		c.tick(t)
		c.woken(t, "somebody parked stage 2", 1)

		third := c.child(t, "backlog", 3)
		c.set(t, second, "done")
		c.pass(t)
		c.woken(t, "stage 2 closed, stage 3 is parked", 2)
		wantOutcomes(t, "stage wake", c.outcomes(t), map[string]string{first: "delivered", second: "delivered*", third: "not_started"})
	})

	t.Run("a sub-issue still at work is left for the next wake", func(t *testing.T) {
		c := newDeliveryWave(t)
		first, run := c.worker(t, 1)
		second := c.child(t, "backlog", 2)
		other, otherRun := c.worker(t, 0)
		c.pass(t)
		c.set(t, first, "in_review")
		c.end(t, run, "completed")
		c.set(t, other, "in_review")
		c.end(t, otherRun, "completed")
		c.woken(t, "first round", 1)
		c.finishParent(t)

		// Its rework failed, but the comment that asked for it is not settled.
		comment := c.Comment(t, other, "Please rework this")
		c.Cleanup(t, "DELETE FROM comment_delivery_obligation WHERE issue_id=$1", other)
		c.Exec(t, `INSERT INTO comment_delivery_obligation(workspace_id,issue_id,comment_id,agent_id,comment_revision,comment_content,input_updated_at,actor_type)
			VALUES($1,$2,$3,$4,1,'Please rework this',now(),'member')`, c.WorkspaceID, other, comment, c.agent)
		c.end(t, c.run(t, other), "failed")
		c.woken(t, "it may still run again", 1)
		c.set(t, first, "done")
		c.pass(t)
		c.woken(t, "stage 1 closed", 2)
		wantOutcomes(t, "stage wake", c.outcomes(t), map[string]string{first: "delivered", second: "not_started", other: "waiting"})
		c.finishParent(t)

		c.Exec(t, "DELETE FROM comment_delivery_obligation WHERE issue_id=$1", other)
		c.s.Tasks.NotifySubIssueInputSettled(t.Context(), parseTestUUID(t, other))
		c.woken(t, "nothing is left to run", 3)
		wantOutcomes(t, "round wake", c.outcomes(t), map[string]string{first: "delivered", second: "not_started", other: "run_failed*"})
	})

	t.Run("a stage wake reports a delivery only once", func(t *testing.T) {
		c := newDeliveryWave(t)
		first, run := c.worker(t, 1)
		second := c.child(t, "backlog", 2)
		other, otherRun := c.worker(t, 0)
		c.pass(t)
		c.set(t, first, "done")
		c.pass(t)
		c.end(t, run, "completed")
		c.woken(t, "stage 1 closed, another sub-issue is running", 1)
		wantOutcomes(t, "stage wake", c.outcomes(t), map[string]string{first: "delivered*", second: "not_started", other: "waiting"})
		c.finishParent(t)

		c.set(t, other, "in_review")
		c.pass(t)
		c.end(t, otherRun, "completed")
		c.woken(t, "the other one delivered", 2)
		wantOutcomes(t, "round wake", c.outcomes(t), map[string]string{first: "delivered", second: "not_started", other: "delivered*"})
	})
}

// Whether a status is newer than a failed run does not depend on recorded
// changes: they are cleaned up, and not written while the rule waits for closing.
func TestDeliveryDatesTheStatusWithoutRecordedChanges(t *testing.T) {
	next := func(c deliveryWave, t *testing.T) string {
		t.Helper()
		issue, run := c.worker(t, 0)
		c.set(t, issue, "in_review")
		c.end(t, run, "completed")
		return issue
	}

	t.Run("recorded changes were cleaned up", func(t *testing.T) {
		c := newDeliveryWave(t)
		accepted, run := c.worker(t, 0)
		c.pass(t)
		c.end(t, run, "failed")
		c.finishParent(t)
		c.set(t, accepted, "done")
		c.pass(t)
		reworked, run := c.worker(t, 0)
		c.set(t, reworked, "in_review")
		c.end(t, run, "completed")
		c.finishParent(t)
		c.end(t, c.run(t, reworked), "failed")
		c.finishParent(t)

		c.Exec(t, "UPDATE issue_child_event SET processed_at=now()-interval '8 days' WHERE parent_id=$1 AND processed_at IS NOT NULL", c.issue)
		if err := c.s.SweepChildEvents(t.Context()); err != nil {
			t.Fatal(err)
		}
		if n := c.Count(t, "SELECT count(*) FROM issue_child_event WHERE parent_id=$1", c.issue); n != 0 {
			t.Fatalf("%d recorded changes left after the cleanup", n)
		}
		last := next(c, t)
		wantOutcomes(t, "after the cleanup", c.outcomes(t), map[string]string{accepted: "delivered", reworked: "run_failed", last: "delivered*"})
	})

	t.Run("the rule waited for closing until now", func(t *testing.T) {
		c := deliveryWave{newChildWave(t)}
		reviewed, run := c.worker(t, 0)
		c.pass(t)
		c.end(t, run, "failed")
		c.set(t, reviewed, "in_review")
		c.pass(t)
		timing := ChildDoneTimingDelivered
		if _, err := c.s.UpdateChildDoneRule(t.Context(), c.issue, parseTestUUID(t, c.UserID), SystemWakeupInput{Timing: &timing}); err != nil {
			t.Fatal(err)
		}
		last := next(c, t)
		wantOutcomes(t, "after the switch", c.outcomes(t), map[string]string{reviewed: "delivered", last: "delivered*"})
	})
}

// A parked parent keeps what was delivered and hears about it on leaving.
func TestDeliveryWhileParentParked(t *testing.T) {
	c := newDeliveryWave(t)
	_, run := c.worker(t, 0)
	c.pass(t)
	c.Exec(t, "UPDATE issue SET status='backlog' WHERE id=$1", c.issue)
	c.end(t, run, "completed")
	c.tick(t)
	c.woken(t, "the parent is parked", 0)
	ctx := context.Background()
	tx, err := c.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, "SELECT set_config('multica.actor_type','member',true),set_config('multica.actor_id',$1,true)", c.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(ctx, "UPDATE issue SET status='in_progress' WHERE id=$1", c.issue); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	c.tick(t)
	c.woken(t, "it left the backlog", 1)
}

// Changing the timing starts from what holds now, and only a rule that waits
// for delivery records what only delivery needs.
func TestDeliveryTimingSwitch(t *testing.T) {
	c := deliveryWave{newChildWave(t)}
	ctx := context.Background()
	member := parseTestUUID(t, c.UserID)
	delivered, closed := ChildDoneTimingDelivered, ChildDoneTimingClosed
	first, run := c.worker(t, 0)
	second, _ := c.worker(t, 0)
	c.pass(t)
	c.set(t, first, "in_review")
	c.end(t, run, "completed")
	if n := c.Count(t, "SELECT count(*) FROM issue_child_event WHERE parent_id=$1 AND kind IN ('changed','ran')", c.issue); n != 0 {
		t.Fatalf("a rule that waits for closing recorded %d delivery changes", n)
	}
	rule, err := c.s.UpdateChildDoneRule(ctx, c.issue, member, SystemWakeupInput{Timing: &delivered})
	if err != nil {
		t.Fatal(err)
	}
	if !rule.Enabled || !readsDelivery(rule) || !rule.CustomizedAt.Valid {
		t.Fatalf("rule after switching = %+v", rule)
	}
	c.set(t, first, "done")
	c.pass(t)
	c.tick(t)
	c.woken(t, "delivered before the switch", 0)
	c.end(t, c.run(t, second), "completed")
	c.woken(t, "another run of the second is still going", 0)
	c.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE issue_id=$1 AND status='running'", second)
	c.pass(t)
	c.woken(t, "delivered after the switch", 1)
	c.finishParent(t)

	if _, err = c.s.UpdateChildDoneRule(ctx, c.issue, member, SystemWakeupInput{Timing: &closed}); err != nil {
		t.Fatal(err)
	}
	c.set(t, second, "done")
	c.pass(t)
	c.woken(t, "closed after switching back", 2)

	bad := "sometimes"
	if _, err = c.s.UpdateChildDoneRule(ctx, c.issue, member, SystemWakeupInput{Timing: &bad}); err == nil {
		t.Fatal("an unknown timing was accepted")
	}
}

// The workspace default reaches rules nobody changed, and leaves the others.
func TestDeliveryWorkspaceDefault(t *testing.T) {
	c := deliveryWave{newChildWave(t)}
	ctx := context.Background()
	workspace := parseTestUUID(t, c.WorkspaceID)
	delivered := ChildDoneTimingDelivered
	_, run := c.worker(t, 0)
	c.pass(t)
	other := c.Issue(t, "customized parent", testutil.Cols{"status": "in_progress"})
	c.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", other)
	c.Cleanup(t, "DELETE FROM activity_log WHERE issue_id=$1", other)
	on := true
	if _, err := c.s.UpdateChildDoneRule(ctx, parseTestUUID(t, other), parseTestUUID(t, c.UserID), SystemWakeupInput{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	changed, err := c.s.SetChildDoneDefault(ctx, workspace, SystemWakeupInput{Timing: &delivered})
	if err != nil {
		t.Fatal(err)
	}
	if changed != 1 {
		t.Fatalf("changed %d rules, want 1", changed)
	}
	if n := c.Count(t, "SELECT count(*) FROM issue_wakeup WHERE issue_id=$1 AND condition ? 'timing'", other); n != 0 {
		t.Fatal("a rule set on its issue followed the workspace")
	}
	c.end(t, run, "completed")
	c.woken(t, "delivered under the new default", 1)
}

// A failed run the platform already handed back to the parent's agent is not
// reported twice.
func TestDeliverySkipsAFailureAlreadyHandedBack(t *testing.T) {
	c := newDeliveryWave(t)
	worker := c.privateAgentOwnedBy(t, c.UserID, "worker")
	parentRun := c.run(t, util.UUIDToString(c.issue))
	child := c.child(t, "in_progress", 0)
	c.Exec(t, "UPDATE issue SET assignee_type='agent',assignee_id=$2 WHERE id=$1", child, worker)
	run := c.Task(t, worker, testutil.Cols{"issue_id": child, "status": "running", "started_at": testutil.Raw("now()"), "originator_user_id": c.UserID, "accountable_user_id": c.UserID,
		"delegated_from_task_id": parentRun, "runtime_id": c.text(t, "SELECT runtime_id::text FROM agent WHERE id=$1", worker)})
	c.pass(t)
	c.end(t, parentRun, "completed")
	c.Comment(t, util.UUIDToString(c.issue), "The run failed", testutil.Cols{"author_type": "system", "author_id": "00000000-0000-0000-0000-000000000000", "type": delegatedFailureRecoveryCommentType, "source_task_id": run})
	c.end(t, run, "failed")
	c.woken(t, "its agent was told when the run failed", 0)
}

func TestSubIssueDeliveryRead(t *testing.T) {
	agent := subIssueFacts{Status: "in_progress", AssigneeType: "agent"}
	with := func(f subIssueFacts, change func(*subIssueFacts)) subIssueFacts { change(&f); return f }
	for name, tc := range map[string]struct {
		facts         subIssueFacts
		state, reason string
	}{
		"running":                     {with(agent, func(f *subIssueFacts) { f.ActiveRun = "running" }), SubIssueWaiting, "running"},
		"running while in review":     {with(agent, func(f *subIssueFacts) { f.ActiveRun, f.Status = "running", "in_review" }), SubIssueWaiting, "running"},
		"retry waiting":               {with(agent, func(f *subIssueFacts) { f.ActiveRun, f.LastRun = "deferred", "failed" }), SubIssueWaiting, "queued"},
		"closed while still running":  {with(agent, func(f *subIssueFacts) { f.ActiveRun, f.Closed = "running", true }), SubIssueWaiting, "running"},
		"closed, input on its way":    {with(agent, func(f *subIssueFacts) { f.FollowUp, f.Closed = true, true }), SubIssueWaiting, "queued"},
		"rework failed":               {with(agent, func(f *subIssueFacts) { f.Status, f.LastRun, f.Outdated = "in_review", "failed", true }), SubIssueSettled, "run_failed"},
		"unblocking it failed":        {with(agent, func(f *subIssueFacts) { f.Status, f.LastRun, f.Outdated = "blocked", "failed", true }), SubIssueSettled, "run_failed"},
		"called off, its run stopped": {with(agent, func(f *subIssueFacts) { f.Closed, f.Cancelled, f.LastRun, f.Outdated = true, true, "cancelled", true }), SubIssueSettled, "cancelled"},
		"input still on its way":      {with(agent, func(f *subIssueFacts) { f.LastRun, f.FollowUp = "completed", true }), SubIssueWaiting, "queued"},
		"ended without a result":      {with(agent, func(f *subIssueFacts) { f.LastRun = "completed" }), SubIssueSettled, "run_ended"},
		"stopped by someone":          {with(agent, func(f *subIssueFacts) { f.LastRun = "cancelled" }), SubIssueSettled, "run_cancelled"},
		"never started":               {agent, SubIssueNotStarted, ""},
		"unassigned":                  {subIssueFacts{Status: "todo"}, SubIssueNotStarted, ""},
		"waits for an earlier stage":  {with(agent, func(f *subIssueFacts) { f.Blocked, f.Starting = true, true }), SubIssueNotStarted, ""},
		"about to start":              {with(agent, func(f *subIssueFacts) { f.Starting = true }), SubIssueWaiting, "queued"},
		"blocked with a wakeup":       {with(agent, func(f *subIssueFacts) { f.Status, f.OwnWakeup = "blocked", true }), SubIssueSettled, "blocked"},
		"a member's":                  {subIssueFacts{Status: "todo", AssigneeType: "member"}, SubIssueWaiting, "member"},
		"a member's, parked":          {subIssueFacts{Status: "backlog", AssigneeType: "member", Parked: true}, SubIssueNotStarted, ""},
		"changed after the rule read": {with(agent, func(f *subIssueFacts) { f.Closed, f.Pending = true, true }), SubIssueWaiting, "queued"},
	} {
		if state, reason := tc.facts.read(); state != tc.state || reason != tc.reason {
			t.Errorf("%s = %s/%s, want %s/%s", name, state, reason, tc.state, tc.reason)
		}
	}
}

func TestSubIssueDeliveryNews(t *testing.T) {
	member := subIssueFacts{Status: "in_review", AssigneeType: "member"}
	finished := subIssueFacts{Status: "in_review", AssigneeType: "agent", LastRun: "completed"}
	fresh := subIssueFacts{Status: "done", AssigneeType: "agent", Closed: true}
	cancelled := subIssueFacts{Status: "cancelled", AssigneeType: "member", Closed: true, Cancelled: true}
	for name, tc := range map[string]struct {
		event     childEvent
		now       subIssueFacts
		wasParked bool
		want      bool
	}{
		"a run ended":                         {childEvent{Kind: "ran"}, finished, false, true},
		"a member delivered":                  {childEvent{Kind: "changed", PreviousStatus: "in_progress"}, member, false, true},
		"someone moved a finished run's work": {childEvent{Kind: "changed", PreviousStatus: "in_progress"}, finished, false, false},
		"unblocked":                           {childEvent{Kind: "changed", PreviousStatus: "blocked"}, finished, false, true},
		"sent back":                           {childEvent{Kind: "changed", PreviousStatus: "in_review"}, subIssueFacts{Status: "in_progress", AssigneeType: "member"}, false, false},
		"accepted":                            {childEvent{Kind: "closed", PreviousStatus: "in_review"}, fresh, false, false},
		"done without a run":                  {childEvent{Kind: "closed", PreviousStatus: "todo"}, fresh, false, true},
		"a member called off their work":      {childEvent{Kind: "closed", PreviousStatus: "in_progress"}, cancelled, false, true},
		"parked work called off":              {childEvent{Kind: "closed", PreviousStatus: "backlog"}, cancelled, true, false},
		"reopened":                            {childEvent{Kind: "reopened", PreviousStatus: "done"}, member, false, false},
		"added":                               {childEvent{Kind: "attached"}, member, false, false},
	} {
		if got := tc.event.news(tc.now, tc.wasParked); got != tc.want {
			t.Errorf("%s: news = %v, want %v", name, got, tc.want)
		}
	}
	if issuestatus.InReview != "in_review" || issuestatus.Blocked != "blocked" {
		t.Fatal("delivery reads these built-in keys")
	}
}

func TestChildDoneStateRoundTrip(t *testing.T) {
	id := pgtype.UUID{Bytes: [16]byte{1}, Valid: true}
	for _, state := range []childDoneState{{}, {Stage: "stage:2"}, {Changed: []pgtype.UUID{id}}, {Stage: "stage:1", Changed: []pgtype.UUID{id, id}}, {Owed: 2}, {Owed: 3, Changed: []pgtype.UUID{id}}} {
		if got := parseChildDoneState(state.String()); got.Stage != state.Stage || got.Owed != state.Owed || len(got.Changed) != len(state.Changed) {
			t.Errorf("%q reads back as %+v", state.String(), got)
		}
	}
}

// The list in a wake's facts stays bounded, changed sub-issues first, and a
// sub-issue in a private project the parent is not in stays unnamed.
func TestDeliveryFactsAreBounded(t *testing.T) {
	var r deliveryReading
	for i := range 200 {
		r.children = append(r.children, SubIssueDelivery{ID: pgtype.UUID{Bytes: [16]byte{byte(i)}, Valid: true}, Number: int32(i), Title: strings.Repeat("长", 200), Status: "in_review", State: SubIssueSettled, Reason: "delivered"})
	}
	r.children[199].Restricted = true
	r.changed = []pgtype.UUID{r.children[199].ID}
	observed := map[string]any{}
	r.observe(observed, "MUL", true)
	list := observed["sub_issues"].([]subIssueFact)
	if len(list) == 0 || len(list)+observed["sub_issues_omitted"].(int) != 200 {
		t.Fatalf("listed %d, omitted %v", len(list), observed["sub_issues_omitted"])
	}
	if !strings.Contains(ChildDoneDeliveredInstruction, "`sub_issues_omitted`") {
		t.Fatal("the instruction does not say the list can be cut")
	}
	if raw, _ := json.Marshal(list); len(raw) > maxSubIssueFacts+len(list)+2 {
		t.Fatalf("list takes %d bytes", len(raw))
	}
	if first := list[0]; !first.Changed || !first.Private || first.Issue != "" || first.Title != "" || first.Status != "" {
		t.Fatalf("first = %+v", first)
	}
	if got := observed["delivery"].(deliveryCount); got.Delivered != 200 || got.Undelivered != 0 {
		t.Fatalf("delivery = %+v", got)
	}
}
