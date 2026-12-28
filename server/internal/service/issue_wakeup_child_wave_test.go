package service

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
)

// childWave drives a parent's sub-issue rules one pass at a time. Its writes go
// straight to the database, so a recorded change waits until pass hands it over.
type childWave struct {
	principalFixture
	s     *IssueWakeupService
	issue pgtype.UUID
	agent string
}

func newChildWave(t *testing.T) childWave {
	t.Helper()
	f, s, issue, agent := conditionFixture(t)
	f.Exec(t, "UPDATE issue SET status='in_progress',assignee_type='agent',assignee_id=$2 WHERE id=$1", issue, agent)
	f.Cleanup(t, "DELETE FROM issue_child_event WHERE parent_id=$1", issue)
	return childWave{f, s, issue, agent}
}

// child adds a sub-issue; stage 0 means none.
func (c childWave) child(t *testing.T, status string, stage int) string {
	t.Helper()
	cols := testutil.Cols{"parent_issue_id": c.issue, "status": status}
	if stage > 0 {
		cols["stage"] = stage
	}
	return c.Issue(t, "child", cols)
}

func (c childWave) set(t *testing.T, id, status string) {
	t.Helper()
	c.Exec(t, "UPDATE issue SET status=$2 WHERE id=$1", id, status)
}

// pass hands over the recorded changes and evaluates the rules, as a write does.
func (c childWave) pass(t *testing.T) {
	t.Helper()
	if err := c.s.ProcessChildEvents(context.Background(), c.issue); err != nil {
		t.Fatal(err)
	}
}

// tick is a scheduler pass; it does not hand over recorded changes.
func (c childWave) tick(t *testing.T) {
	t.Helper()
	if err := c.s.TickWorkspaces(context.Background(), parseTestUUID(t, c.WorkspaceID)); err != nil {
		t.Fatal(err)
	}
}

// deferred runs fn while the child_done rule is locked, so its immediate pass
// leaves the hint to the scheduler.
func (c childWave) deferred(t *testing.T, fn func()) {
	t.Helper()
	ctx := context.Background()
	lock, err := c.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback(ctx)
	if _, err = lock.Exec(ctx, "SELECT 1 FROM issue_wakeup WHERE issue_id=$1 AND system_rule='child_done' FOR UPDATE", c.issue); err != nil {
		t.Fatal(err)
	}
	fn()
}

// woke asserts how many runs the child_done rule has started so far, and ends
// them so the next wake starts its own.
func (c childWave) woke(t *testing.T, step string, want int) {
	t.Helper()
	if n := c.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND context->>'wakeup_system'='child_done'", c.issue); n != want {
		t.Fatalf("%s: child_done started %d runs, want %d", step, n, want)
	}
	c.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE issue_id=$1", c.issue)
}

// A sub-issue added or reopened and closed again before the rule looks is a new
// wave, although the sub-issues read the same as after the last one (#13389).
func TestChildDoneWakesForAWaveSeenInOnePass(t *testing.T) {
	c := newChildWave(t)
	first := c.child(t, "in_progress", 0)
	c.pass(t)
	c.set(t, first, "done")
	c.pass(t)
	c.woke(t, "first wave", 1)

	second := c.child(t, "in_progress", 0)
	c.set(t, second, "done")
	c.pass(t)
	c.woke(t, "added and closed", 2)

	c.set(t, second, "in_progress")
	c.set(t, second, "done")
	c.pass(t)
	c.woke(t, "reopened and closed", 3)

	c.tick(t)
	c.pass(t)
	c.woke(t, "nothing changed", 3)
}

// The same within stages: the closes of a pass count for the stage they are in.
func TestChildDoneWaveInOnePassRespectsStages(t *testing.T) {
	c := newChildWave(t)
	first := c.child(t, "in_progress", 1)
	c.child(t, "backlog", 2)
	c.pass(t)
	c.set(t, first, "done")
	c.pass(t)
	c.woke(t, "stage 1 closed", 1)

	c.set(t, c.child(t, "in_progress", 2), "done")
	c.pass(t)
	c.woke(t, "part of stage 2 added and closed", 1)

	c.set(t, c.child(t, "in_progress", 1), "done")
	c.pass(t)
	c.woke(t, "stage 1 grew and closed again", 2)
}

// A next stage that is added and partly closed in one pass is still open: the
// assignee hears about it when its last sub-issue closes, once.
func TestChildDoneAddedStagePartlyClosedDoesNotWake(t *testing.T) {
	c := newChildWave(t)
	first := c.child(t, "in_progress", 1)
	c.pass(t)
	c.set(t, first, "done")
	c.pass(t)
	c.woke(t, "stage 1 closed", 1)

	c.deferred(t, func() {
		waiting := c.child(t, "backlog", 2)
		c.set(t, c.child(t, "in_progress", 2), "done")
		c.pass(t)
		first = waiting
	})
	c.tick(t)
	c.woke(t, "stage 2 added and partly closed", 1)

	c.set(t, first, "done")
	c.pass(t)
	c.woke(t, "stage 2 closed", 2)
	c.tick(t)
	c.woke(t, "nothing changed", 2)
}

// A pass that runs late can already read a close it was not handed. That close
// wakes the assignee in its own pass, and only there.
func TestChildDoneLateCloseWakesOnce(t *testing.T) {
	c := newChildWave(t)
	first, last := c.child(t, "in_progress", 0), c.child(t, "in_progress", 0)
	c.pass(t)
	c.deferred(t, func() {
		c.set(t, first, "done")
		c.pass(t)
	})
	c.set(t, last, "done")
	c.tick(t)
	c.woke(t, "the first close's late pass", 0)
	c.pass(t)
	c.woke(t, "the last close's pass", 1)
	c.tick(t)
	c.pass(t)
	c.woke(t, "nothing changed", 1)
}

// Turning the rule on takes what closed before as seen, also when that change
// was recorded but not processed yet. The parent's other rules still get it.
func TestChildDoneTurnedOnSkipsEarlierCloses(t *testing.T) {
	ctx := context.Background()
	for _, scope := range []string{"issue", "workspace"} {
		t.Run(scope, func(t *testing.T) {
			c := newChildWave(t)
			turn := func(on bool) {
				t.Helper()
				var err error
				if scope == "issue" {
					_, err = c.s.UpdateChildDoneRule(ctx, c.issue, parseTestUUID(t, c.UserID), SystemWakeupInput{Enabled: &on})
				} else {
					_, err = c.s.SetChildDoneDefault(ctx, parseTestUUID(t, c.WorkspaceID), SystemWakeupInput{Enabled: &on})
				}
				if err != nil {
					t.Fatal(err)
				}
			}
			child := c.child(t, "in_progress", 0)
			c.pass(t)
			// Another agent, so its run does not take the system rule's facts along.
			own := wakeCreate(t, c.principalFixture, c.s, c.issue, WakeupInput{AgentID: c.privateAgentOwnedBy(t, c.UserID, "wake-own"), Kind: "event", Instruction: "Collect the results",
				Condition: condition(t, map[string]any{"type": "children_done"})})
			turn(false)
			c.set(t, child, "done")
			// A handoff racing with the switch-off can leave its hint behind.
			c.Exec(t, `INSERT INTO issue_wakeup_receipt(id,wakeup_id,revision,event_key,event_type,payload)
				SELECT gen_random_uuid(),id,revision,'children:raced','children.changed',jsonb_build_object('changes',ARRAY['closed'],'closed_child_ids',ARRAY[$2::text])
				FROM issue_wakeup WHERE issue_id=$1 AND system_rule='child_done'`, c.issue, child)
			turn(true)
			c.pass(t)
			c.tick(t)
			c.woke(t, "closed while the rule was off", 0)
			if n := wakeRuns(t, c.principalFixture, own.ID); n != 1 {
				t.Fatalf("the member's own rule started %d runs, want 1", n)
			}

			c.set(t, c.child(t, "in_progress", 0), "done")
			c.pass(t)
			c.woke(t, "next wave", 1)
		})
	}
}

// A wave that opens and closes while the parent is parked wakes the assignee
// once the parent leaves backlog, like the first one would.
func TestChildDoneWaveWhileParentParked(t *testing.T) {
	c := newChildWave(t)
	parent := util.UUIDToString(c.issue)
	first := c.child(t, "in_progress", 0)
	c.pass(t)
	c.set(t, first, "done")
	c.pass(t)
	c.woke(t, "first wave", 1)

	c.set(t, parent, "backlog")
	c.tick(t)
	c.set(t, c.child(t, "in_progress", 0), "done")
	c.pass(t)
	c.woke(t, "parked", 1)

	c.set(t, parent, "in_progress")
	c.tick(t)
	c.woke(t, "left backlog", 2)
	c.set(t, parent, "backlog")
	c.tick(t)
	c.set(t, parent, "in_progress")
	c.tick(t)
	c.woke(t, "parked again", 2)
}

// Stages work the same while the parent is parked. A next stage that is only
// added there closes nothing, so leaving backlog does not repeat the wake for
// the stage before it; one that also closes there wakes once.
func TestChildDoneStageAddedWhileParentParked(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status string
		closes bool
		want   int
	}{
		{"parked stage stays open", "backlog", false, 1},
		{"unassigned stage stays open", "todo", false, 1},
		{"parked stage closes", "backlog", true, 2},
		{"unassigned stage closes", "todo", true, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := newChildWave(t)
			parent := util.UUIDToString(c.issue)
			first := c.child(t, "in_progress", 1)
			c.pass(t)
			c.set(t, first, "done")
			c.pass(t)
			c.woke(t, "stage 1 closed", 1)

			c.set(t, parent, "backlog")
			c.tick(t)
			next := c.child(t, tc.status, 2)
			c.pass(t)
			if tc.closes {
				c.set(t, next, "done")
				c.pass(t)
			}
			c.woke(t, "parked", 1)

			c.set(t, parent, "in_progress")
			c.tick(t)
			c.woke(t, "left backlog", tc.want)

			if !tc.closes {
				c.set(t, next, "done")
				c.pass(t)
				c.woke(t, "stage 2 closed afterwards", 2)
			}
		})
	}
}

// A change of the parent's own status that reaches the rule together with an
// added stage does not make the addition a boundary either.
func TestChildDoneStageAddedRightAfterParentStatusChange(t *testing.T) {
	for _, tc := range []struct{ name, status string }{{"active", "todo"}, {"parked", "backlog"}} {
		t.Run(tc.name, func(t *testing.T) {
			c := newChildWave(t)
			parent := util.UUIDToString(c.issue)
			first := c.child(t, "in_progress", 1)
			c.pass(t)
			c.set(t, first, "done")
			c.pass(t)
			c.woke(t, "stage 1 closed", 1)

			c.set(t, parent, tc.status)
			next := c.child(t, "backlog", 2)
			c.pass(t)
			c.woke(t, "stage 2 added", 1)
			c.set(t, parent, "in_progress")
			c.tick(t)
			c.woke(t, "parent in progress", 1)

			c.set(t, next, "done")
			c.pass(t)
			c.woke(t, "stage 2 closed", 2)
		})
	}
}

// A close the parked parent still owes a wake for is not lost to a stage added
// after it.
func TestChildDoneParkedCloseSurvivesAnAddedStage(t *testing.T) {
	c := newChildWave(t)
	parent := util.UUIDToString(c.issue)
	first := c.child(t, "in_progress", 1)
	c.pass(t)
	c.set(t, parent, "backlog")
	c.tick(t)
	c.set(t, first, "done")
	c.pass(t)
	c.child(t, "backlog", 2)
	c.pass(t)
	c.woke(t, "parked", 0)
	c.set(t, parent, "in_progress")
	c.child(t, "backlog", 3)
	c.pass(t)
	c.woke(t, "left backlog and added another stage", 1)
}

// A hint recorded by a server that does not name the closed sub-issues yet is
// judged by what the sub-issues read, as that server would.
func TestChildDoneReadsHintsWithoutClosedSubIssues(t *testing.T) {
	c := newChildWave(t)
	child := c.child(t, "in_progress", 0)
	c.pass(t)
	c.set(t, child, "done")
	c.Exec(t, "UPDATE issue_child_event SET processed_at=now() WHERE parent_id=$1", c.issue)
	c.Exec(t, `INSERT INTO issue_wakeup_receipt(id,wakeup_id,revision,event_key,event_type,payload)
		SELECT gen_random_uuid(),id,revision,'children:older-server','children.changed','{"changes":["attached","closed"]}'
		FROM issue_wakeup WHERE issue_id=$1 AND system_rule='child_done'`, c.issue)
	c.tick(t)
	c.woke(t, "closed", 1)
}

// A member's repeating sub-issue rule is also checked on a schedule. A check
// that runs before the last close is handed over leaves it to the close's own
// pass, and a wave seen in one pass counts for it too.
func TestWakeupConditionSubIssueCloseWakesOnce(t *testing.T) {
	c := newChildWave(t)
	child := c.child(t, "in_progress", 0)
	c.pass(t)
	w := wakeCreate(t, c.principalFixture, c.s, c.issue, WakeupInput{AgentID: c.agent, Kind: "event", Mode: "continuous", Instruction: "Collect the results",
		Condition: condition(t, map[string]any{"type": "children_done"})})
	expect := func(step string, want int) {
		t.Helper()
		if n := wakeRuns(t, c.principalFixture, w.ID); n != want {
			t.Fatalf("%s: the rule started %d runs, want %d", step, n, want)
		}
		c.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE issue_id=$1", c.issue)
	}
	c.set(t, child, "done")
	wakeTick(t, c.principalFixture, c.s, w.ID)
	expect("checked before the close is handed over", 0)
	c.pass(t)
	expect("the close's pass", 1)
	wakeTick(t, c.principalFixture, c.s, w.ID)
	expect("checked again", 1)

	c.set(t, child, "in_progress")
	c.set(t, child, "done")
	c.pass(t)
	expect("reopened and closed", 2)
}
