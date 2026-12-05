package service

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// A status write outside the HTTP handlers still records the child's change
// in its own transaction; the sweep turns it into the parent's wake exactly once.
func TestChildDoneRecordedByAnyWriterAndSweptOnce(t *testing.T) {
	// The sweep scans every workspace, so other packages' sweeps and stale
	// parents must not consume this test's events or fill its bounded batch.
	pool := testutil.IsolatedDB(t, sharedTestPool(t).Config().ConnString())
	ctx := context.Background()
	q := db.New(pool)
	fx := testutil.New(pool, "", "")
	fx.UserID = fx.User(t, "Child sweep owner", "child-sweep@example.com")
	fx.WorkspaceID = fx.Workspace(t, "Child sweep", "child-sweep")
	fx.Member(t, fx.WorkspaceID, fx.UserID, "owner")
	if err := q.SeedIssueStatusEntries(ctx, parseTestUUID(t, fx.WorkspaceID)); err != nil {
		t.Fatal(err)
	}
	parentID := fx.Issue(t, "Parent", testutil.Cols{"status": "in_progress"})
	childID := fx.Issue(t, "Child", testutil.Cols{"status": "in_progress", "parent_issue_id": parentID})
	svc := &IssueWakeupService{Tasks: NewTaskService(q, pool, nil, events.New())}
	// Match child creation's immediate processing before testing a raw status write.
	if err := svc.ProcessChildEvents(ctx, parseTestUUID(t, parentID)); err != nil {
		t.Fatal(err)
	}
	entries := func() int {
		t.Helper()
		return fx.Count(t, `SELECT count(*) FROM activity_log
   WHERE issue_id=$1 AND action='wakeup_triggered' AND details->>'rule'='child_done'`, parentID)
	}
	sweep := func() {
		t.Helper()
		if err := svc.SweepChildEvents(ctx); err != nil {
			t.Fatal(err)
		}
	}
	fx.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", childID)
	if n := fx.Count(t, "SELECT count(*) FROM issue_child_event WHERE parent_id=$1 AND child_id=$2 AND kind='closed' AND processed_at IS NULL", parentID, childID); n != 1 {
		t.Fatalf("recorded closings = %d, want 1", n)
	}
	// Moving between closed statuses is not a change the rule cares about.
	fx.Exec(t, "UPDATE issue SET status='cancelled' WHERE id=$1", childID)
	if n := fx.Count(t, "SELECT count(*) FROM issue_child_event WHERE parent_id=$1 AND kind IN ('closed','reopened')", parentID); n != 1 {
		t.Fatalf("closed-to-closed recorded %d changes, want 1", n)
	}
	// Fresh rows belong to the request that wrote them; the sweep waits.
	sweep()
	if got := entries(); got != 0 {
		t.Fatalf("sweep took a fresh change: %d entries", got)
	}
	fx.Exec(t, "UPDATE issue_child_event SET created_at=created_at-interval '1 minute' WHERE parent_id=$1", parentID)
	sweep()
	sweep()
	if got := entries(); got != 1 {
		t.Fatalf("swept change fired %d entries, want 1", got)
	}
	if n := fx.Count(t, "SELECT count(*) FROM issue_child_event WHERE parent_id=$1 AND processed_at IS NULL", parentID); n != 0 {
		t.Fatalf("%d changes left pending", n)
	}
}
