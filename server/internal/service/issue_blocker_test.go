package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func blockerRule(t *testing.T, f principalFixture, issue pgtype.UUID) db.IssueWakeup {
	t.Helper()
	w, err := f.q.GetSystemWakeup(context.Background(), db.GetSystemWakeupParams{IssueID: issue, SystemRule: systemRuleText(SystemRuleBlockersDone)})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestIssueBlockerGateAndWake(t *testing.T) {
	f, s, issue, agent := wakeFixture(t)
	ctx := context.Background()
	f.Exec(t, "UPDATE issue SET assignee_type='agent',assignee_id=$2,status='todo' WHERE id=$1", issue, agent)
	a, b := f.Issue(t, "first blocker"), f.Issue(t, "second blocker")
	for _, id := range []string{a, b} {
		if err := AddIssueBlocker(ctx, f.q, parseTestUUID(t, f.WorkspaceID), issue, parseTestUUID(t, id), "member", parseTestUUID(t, f.UserID)); err != nil {
			t.Fatal(err)
		}
	}
	f.Cleanup(t, "DELETE FROM issue_blocker WHERE issue_id=$1", issue)
	if err := guardIssueNotInTriage(ctx, f.q, issue, OriginDerived); !errors.Is(err, ErrIssueHasBlockers) {
		t.Fatalf("derived enqueue = %v", err)
	}
	if err := guardIssueNotInTriage(ctx, f.q, issue, OriginNamed); err != nil {
		t.Fatalf("named enqueue = %v", err)
	}
	if err := guardIssueNotInTriage(ctx, f.q, issue, OriginCommentAssignee); err != nil {
		t.Fatalf("comment assignee enqueue = %v", err)
	}
	dispatch := func() {
		t.Helper()
		if err := s.TickWorkspaces(ctx, parseTestUUID(t, f.WorkspaceID)); err != nil {
			t.Fatal(err)
		}
	}
	w := blockerRule(t, f, issue)
	f.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", a)
	dispatch()
	if n := wakeRuns(t, f, w.ID); n != 0 {
		t.Fatalf("first blocker queued %d runs", n)
	}
	f.Exec(t, "UPDATE issue SET status='cancelled' WHERE id=$1", b)
	dispatch()
	dispatch()
	if n := wakeRuns(t, f, w.ID); n != 1 {
		t.Fatalf("all blockers queued %d runs", n)
	}
	got := blockerRule(t, f, issue)
	task, err := f.q.GetAgentTask(ctx, got.LastTaskID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(task.HandoffNote.String, "cancelled") || !strings.Contains(task.HandoffNote.String, "first blocker") {
		t.Fatalf("missing blocker facts: %s", task.HandoffNote.String)
	}
	current, err := f.q.GetIssue(ctx, issue)
	if err != nil || current.Status != "todo" {
		t.Fatalf("platform changed status: %+v %v", current, err)
	}
	f.Exec(t, "UPDATE agent_task_queue SET status='completed',completed_at=now() WHERE issue_id=$1", issue)
	// A reopen/close between scheduler passes must rearm the rule.
	f.Exec(t, "UPDATE issue SET status='todo' WHERE id=$1", a)
	f.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", a)
	dispatch()
	if n := wakeRuns(t, f, w.ID); n != 2 {
		t.Fatalf("reopened blocker left %d runs", n)
	}
	// Reopen/close while an assignment (non-comment) run is already running
	// acknowledges the release without queuing a duplicate assignment run.
	second := blockerRule(t, f, issue)
	f.Exec(t, "UPDATE agent_task_queue SET status='running',started_at=now(),completed_at=NULL WHERE id=$1", second.LastTaskID)
	f.Exec(t, "UPDATE issue SET status='todo' WHERE id=$1", a)
	f.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", a)
	dispatch()
	if n := wakeRuns(t, f, w.ID); n != 2 {
		t.Fatalf("active assignment run queued duplicate blockers_done runs: got %d, want 2", n)
	}
	if n := f.Count(t, "SELECT count(*) FROM issue_wakeup_receipt WHERE wakeup_id=$1 AND processed_at IS NULL", w.ID); n != 0 {
		t.Fatalf("active assignment run left %d unprocessed receipts, want 0", n)
	}
}

func TestIssueBlockerBacklogAndMember(t *testing.T) {
	f, s, issue, _ := wakeFixture(t)
	ctx := context.Background()
	blocker := f.Issue(t, "member prerequisite")
	f.Exec(t, "UPDATE issue SET status='backlog',assignee_type='member',assignee_id=$2 WHERE id=$1", issue, f.UserID)
	if err := AddIssueBlocker(ctx, f.q, parseTestUUID(t, f.WorkspaceID), issue, parseTestUUID(t, blocker), "member", parseTestUUID(t, f.UserID)); err != nil {
		t.Fatal(err)
	}
	f.Cleanup(t, "DELETE FROM issue_blocker WHERE issue_id=$1", issue)
	f.Cleanup(t, "DELETE FROM inbox_item WHERE issue_id=$1", issue)
	f.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", blocker)
	dispatch := func() {
		t.Helper()
		if err := s.TickWorkspaces(ctx, parseTestUUID(t, f.WorkspaceID)); err != nil {
			t.Fatal(err)
		}
	}
	dispatch()
	if n := f.Count(t, "SELECT count(*) FROM inbox_item WHERE issue_id=$1 AND type='blockers_done'", issue); n != 0 {
		t.Fatalf("backlog notified %d times", n)
	}
	f.Exec(t, "UPDATE issue SET status='blocked' WHERE id=$1", issue)
	dispatch()
	dispatch()
	if n := f.Count(t, "SELECT count(*) FROM inbox_item WHERE issue_id=$1 AND type='blockers_done'", issue); n != 1 {
		t.Fatalf("member notified %d times", n)
	}
}

func TestIssueBlockerRulesSleepUntilChanged(t *testing.T) {
	for _, status := range []string{"todo", "backlog", "done", "cancelled"} {
		t.Run(status, func(t *testing.T) {
			f, s, parent, agent := wakeFixture(t)
			ctx := context.Background()
			first := f.Issue(t, "unfinished predecessor", testutil.Cols{"parent_issue_id": parent, "stage": 1})
			later := f.Issue(t, "waiting successor", testutil.Cols{"parent_issue_id": parent, "stage": 2, "status": status, "assignee_type": "agent", "assignee_id": agent})
			issue := parseTestUUID(t, later)
			f.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", issue)
			f.Cleanup(t, testutil.DeleteTasksWhere("issue_id=$1"), issue)
			f.Cleanup(t, "DELETE FROM issue_wakeup_receipt WHERE wakeup_id IN(SELECT id FROM issue_wakeup WHERE issue_id=$1)", issue)
			rule := blockerRule(t, f, issue)
			if err := s.TickWorkspaces(ctx, parseTestUUID(t, f.WorkspaceID)); err != nil {
				t.Fatal(err)
			}
			if got := blockerRule(t, f, issue); got.NextFireAt.Valid {
				t.Fatalf("waiting %s rule still scheduled at %v", status, got.NextFireAt.Time)
			}
			for i := 0; i < 3; i++ {
				err := s.tickWith(ctx, []pgtype.UUID{parseTestUUID(t, f.WorkspaceID)}, tickLimits{beforeDispatch: func(w db.IssueWakeup) {
					if w.ID == rule.ID {
						t.Error("unchanged waiting rule occupied another scheduler pass")
					}
				}})
				if err != nil {
					t.Fatal(err)
				}
			}
			f.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", first)
			if !blockerRule(t, f, issue).NextFireAt.Valid {
				t.Fatal("predecessor completion did not rearm the rule")
			}
			if err := s.TickWorkspaces(ctx, parseTestUUID(t, f.WorkspaceID)); err != nil {
				t.Fatal(err)
			}
			if status != "todo" {
				if n := wakeRuns(t, f, rule.ID); n != 0 {
					t.Fatalf("parked or closed issue started %d runs", n)
				}
				if blockerRule(t, f, issue).NextFireAt.Valid {
					t.Fatal("parked or closed issue stayed scheduled after release")
				}
				f.Exec(t, "UPDATE issue SET status='todo' WHERE id=$1", issue)
			}
			if err := s.TickWorkspaces(ctx, parseTestUUID(t, f.WorkspaceID)); err != nil {
				t.Fatal(err)
			}
			if n := wakeRuns(t, f, rule.ID); n != 1 {
				t.Fatalf("released issue started %d runs, want one", n)
			}
		})
	}
}

func TestIssueBlockerHoldsChildDoneWithoutRetryingQueue(t *testing.T) {
	f, s, parent, agent := wakeFixture(t)
	ctx := context.Background()
	f.Exec(t, "UPDATE issue SET status='todo',assignee_type='agent',assignee_id=$2 WHERE id=$1", parent, agent)
	child := f.Issue(t, "child work", testutil.Cols{"parent_issue_id": parent})
	if err := s.ProcessChildEvents(ctx, parent); err != nil {
		t.Fatal(err)
	}
	prerequisite := f.Issue(t, "parent prerequisite")
	if err := AddIssueBlocker(ctx, f.q, parseTestUUID(t, f.WorkspaceID), parent, parseTestUUID(t, prerequisite), "member", parseTestUUID(t, f.UserID)); err != nil {
		t.Fatal(err)
	}
	f.Cleanup(t, "DELETE FROM issue_blocker WHERE issue_id=$1", parent)
	f.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", child)
	if err := s.ProcessChildEvents(ctx, parent); err != nil {
		t.Fatalf("blocked parent's child completion retried the queue: %v", err)
	}
	for i := 0; i < 3; i++ {
		if err := s.TickWorkspaces(ctx, parseTestUUID(t, f.WorkspaceID)); err != nil {
			t.Fatal(err)
		}
	}
	if n := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", parent); n != 0 {
		t.Fatalf("blocked parent started %d runs", n)
	}
	if n := f.Count(t, "SELECT count(*) FROM issue_wakeup_receipt r JOIN issue_wakeup w ON w.id=r.wakeup_id WHERE w.issue_id=$1 AND r.processed_at IS NULL", parent); n != 0 {
		t.Fatalf("blocked parent retained %d retry inputs", n)
	}
	f.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", prerequisite)
	if err := s.TickWorkspaces(ctx, parseTestUUID(t, f.WorkspaceID)); err != nil {
		t.Fatal(err)
	}
	if n := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", parent); n != 1 {
		t.Fatalf("released parent started %d runs, want one", n)
	}
}

func TestIssueStageBlockersAreLiveAndRejectCycles(t *testing.T) {
	f, s, parent, agent := wakeFixture(t)
	ctx := context.Background()
	a := f.Issue(t, "stage one", testutil.Cols{"parent_issue_id": parent, "stage": 1})
	b := f.Issue(t, "stage three", testutil.Cols{"parent_issue_id": parent, "stage": 3, "assignee_type": "agent", "assignee_id": agent})
	issue := parseTestUUID(t, b)
	f.Cleanup(t, "DELETE FROM issue_wakeup_receipt WHERE wakeup_id IN(SELECT id FROM issue_wakeup WHERE issue_id=$1)", issue)
	f.Cleanup(t, testutil.DeleteTasksWhere("issue_id=$1"), issue)
	f.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", issue)
	if err := guardIssueNotInTriage(ctx, f.q, issue, OriginDerived); !errors.Is(err, ErrIssueHasBlockers) {
		t.Fatalf("stage gate = %v", err)
	}
	err := AddIssueBlocker(ctx, f.q, parseTestUUID(t, f.WorkspaceID), parseTestUUID(t, a), issue, "member", parseTestUUID(t, f.UserID))
	if err == nil {
		t.Fatal("manual edge formed a cycle through a stage")
	}
	// Moving the sibling away removes its implied edge without any sync writes.
	f.Exec(t, "UPDATE issue SET parent_issue_id=NULL,stage=NULL WHERE id=$1", a)
	if err := s.TickWorkspaces(ctx, parseTestUUID(t, f.WorkspaceID)); err != nil {
		t.Fatal(err)
	}
	if n := wakeRuns(t, f, blockerRule(t, f, issue).ID); n != 1 {
		t.Fatalf("detaching predecessor queued %d runs", n)
	}
	if err := guardIssueNotInTriage(ctx, f.q, issue, OriginDerived); err != nil {
		t.Fatal(err)
	}
}

func TestIssueBlockerReparentChecksMovedDescendants(t *testing.T) {
	for _, tc := range []struct {
		name    string
		reverse bool
	}{{"descendant_waits", false}, {"ancestor_waits", true}} {
		t.Run(tc.name, func(t *testing.T) {
			f, _, ancestor, _ := wakeFixture(t)
			ctx := context.Background()
			branch := f.Issue(t, "separate branch")
			leaf := f.Issue(t, "nested work", testutil.Cols{"parent_issue_id": branch})
			issue, blocker := parseTestUUID(t, leaf), ancestor
			if tc.reverse {
				issue, blocker = blocker, issue
			}
			if err := AddIssueBlocker(ctx, f.q, parseTestUUID(t, f.WorkspaceID), issue, blocker, "member", parseTestUUID(t, f.UserID)); err != nil {
				t.Fatal(err)
			}
			f.Cleanup(t, "DELETE FROM issue_blocker WHERE issue_id=$1", issue)
			// Neither manual edge endpoint is the issue being moved.
			if _, err := f.Pool.Exec(ctx, "UPDATE issue SET parent_issue_id=$2 WHERE id=$1", branch, ancestor); err == nil || !strings.Contains(err.Error(), "Parent and child issues") {
				t.Fatalf("reparenting should reject an ancestor dependency: %v", err)
			}
			unrelated := f.Issue(t, "valid new parent")
			if _, err := f.Pool.Exec(ctx, "UPDATE issue SET parent_issue_id=$2 WHERE id=$1", branch, unrelated); err != nil {
				t.Fatalf("unrelated reparent rejected: %v", err)
			}
		})
	}
}

func TestStageProgressAutomaticStagesSkipParentCheckpoint(t *testing.T) {
	children := []subIssue{
		{Stage: pgtype.Int4{Int32: 1, Valid: true}, Closed: true, HasAssignee: true},
		{Stage: pgtype.Int4{Int32: 2, Valid: true}, HasAssignee: true},
	}
	if met, _, _ := stageProgress(children); met {
		t.Fatal("assigned non-parked todo stage woke the parent")
	}
	children[1].Parked = true
	if met, _, _ := stageProgress(children); !met {
		t.Fatal("parked stage lost the parent checkpoint")
	}
	// In workspaces with no parked status, an unassigned later stage acts as the
	// parent checkpoint so the parent can review and assign it (MUL-11419).
	children[1].Parked = false
	children[1].HasAssignee = false
	if met, _, _ := stageProgress(children); !met {
		t.Fatal("unassigned stage lost the parent checkpoint")
	}
}

func TestIssueBlockerDeletionAndWorkspaceIsolation(t *testing.T) {
	f, s, parent, agent := wakeFixture(t)
	ctx := context.Background()
	earlier := f.Issue(t, "deleted earlier stage", testutil.Cols{"parent_issue_id": parent, "stage": 1})
	later := f.Issue(t, "waiting later stage", testutil.Cols{"parent_issue_id": parent, "stage": 3, "assignee_type": "agent", "assignee_id": agent})
	issue := parseTestUUID(t, later)
	f.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", issue)
	f.Cleanup(t, testutil.DeleteTasksWhere("issue_id=$1"), issue)
	f.Cleanup(t, "DELETE FROM issue_wakeup_receipt WHERE wakeup_id IN(SELECT id FROM issue_wakeup WHERE issue_id=$1)", issue)
	foreignWorkspace := f.Workspace(t, "foreign blockers", "foreign-blockers-"+later[:8])
	foreignIssue := f.Issue(t, "foreign issue", testutil.Cols{"workspace_id": foreignWorkspace})
	if err := AddIssueBlocker(ctx, f.q, parseTestUUID(t, f.WorkspaceID), issue, parseTestUUID(t, foreignIssue), "member", parseTestUUID(t, f.UserID)); !errors.Is(err, ErrIssueBlockerNotFound) {
		t.Fatalf("cross-workspace reference = %v", err)
	}
	// The database change is observed without a materialized stage edge.
	f.execAs(t, "member", f.UserID, "", testutil.DeleteIssueByID, earlier)
	if n := f.Count(t, "SELECT count(*) FROM issue_child_event WHERE parent_id=$1 AND child_id=$2 AND kind='detached'", parent, earlier); n != 1 {
		t.Fatalf("delete recorded %d detached events", n)
	}
	if err := s.TickWorkspaces(ctx, parseTestUUID(t, f.WorkspaceID)); err != nil {
		t.Fatal(err)
	}
	if n := wakeRuns(t, f, blockerRule(t, f, issue).ID); n != 1 {
		t.Fatalf("deleting last predecessor queued %d runs", n)
	}
}

// Toggling a parked status to auto-start must not retroactively fire manual
// blocker or staged sub-issue unblocks that completed before the toggle, even
// when the scheduler had not run before the toggle. Conversely, enabling
// auto-start first and completing the last blocker afterward must still start
// the now-unblocked issue normally.
func TestUnparkingStatusDoesNotRetroactivelyTriggerBlockersOrStages(t *testing.T) {
	cases := []struct {
		name                string
		staged              bool
		unblockBeforeToggle bool
		wantRuns            int
	}{
		{name: "manual/unblock_before_toggle", staged: false, unblockBeforeToggle: true, wantRuns: 0},
		{name: "manual/toggle_before_unblock", staged: false, unblockBeforeToggle: false, wantRuns: 1},
		{name: "staged/unblock_before_toggle", staged: true, unblockBeforeToggle: true, wantRuns: 0},
		{name: "staged/toggle_before_unblock", staged: true, unblockBeforeToggle: false, wantRuns: 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, s, parent, agent := wakeFixture(t)
			ctx := context.Background()
			wsID := parseTestUUID(t, f.WorkspaceID)
			if err := issuestatus.Ensure(ctx, f.q, wsID); err != nil {
				t.Fatalf("seed statuses: %v", err)
			}

			var targetID pgtype.UUID
			var blockerID string
			if tc.staged {
				blockerID = f.Issue(t, "stage 1 prerequisite", testutil.Cols{
					"parent_issue_id": parent,
					"stage":           1,
					"status":          "todo",
				})
				laterID := f.Issue(t, "stage 2 parked backlog", testutil.Cols{
					"parent_issue_id": parent,
					"stage":           2,
					"status":          "backlog",
					"assignee_type":   "agent",
					"assignee_id":     agent,
				})
				targetID = parseTestUUID(t, laterID)
			} else {
				targetID = parent
				blockerID = f.Issue(t, "manual prerequisite", testutil.Cols{"status": "todo"})
				f.Exec(t, "UPDATE issue SET status='backlog',assignee_type='agent',assignee_id=$2 WHERE id=$1", targetID, agent)
				if err := AddIssueBlocker(ctx, f.q, wsID, targetID, parseTestUUID(t, blockerID), "member", parseTestUUID(t, f.UserID)); err != nil {
					t.Fatal(err)
				}
				f.Cleanup(t, "DELETE FROM issue_blocker WHERE issue_id=$1", targetID)
			}
			f.Cleanup(t, testutil.DeleteTasksWhere("issue_id=$1"), targetID)
			f.Cleanup(t, "DELETE FROM issue_wakeup_receipt WHERE wakeup_id IN (SELECT id FROM issue_wakeup WHERE issue_id=$1)", targetID)
			f.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", targetID)

			rule := blockerRule(t, f, targetID)

			if tc.unblockBeforeToggle {
				// Last blocker finishes BEFORE admin unparks backlog (without a scheduler pass in between).
				f.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", blockerID)
				f.Exec(t, "UPDATE issue_status SET parks_agent=FALSE WHERE workspace_id=$1 AND key='backlog'", wsID)
			} else {
				// Admin unparks backlog FIRST, then the last blocker finishes.
				f.Exec(t, "UPDATE issue_status SET parks_agent=FALSE WHERE workspace_id=$1 AND key='backlog'", wsID)
				f.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", blockerID)
			}

			for i := 0; i < 2; i++ {
				if err := s.TickWorkspaces(ctx, wsID); err != nil {
					t.Fatalf("tick %d: %v", i+1, err)
				}
			}

			if got := wakeRuns(t, f, rule.ID); got != tc.wantRuns {
				t.Fatalf("wake runs = %d, want %d", got, tc.wantRuns)
			}
		})
	}
}
