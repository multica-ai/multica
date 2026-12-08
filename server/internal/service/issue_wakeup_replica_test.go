package service

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// dueEveryWakeup creates an hourly rule whose next firing is already due.
func dueEveryWakeup(t *testing.T) (principalFixture, *IssueWakeupService, db.IssueWakeup) {
	t.Helper()
	f, s, issue, agent := wakeFixture(t)
	w := wakeCreate(t, f, s, issue, WakeupInput{AgentID: agent, Kind: "every", IntervalSeconds: 3600, Instruction: "check CI"})
	f.Exec(t, "UPDATE issue_wakeup SET next_fire_at=now()-interval '1 minute' WHERE id=$1", w.ID)
	return f, s, w
}

func wakeupRuns(t *testing.T, f principalFixture, w db.IssueWakeup) int {
	t.Helper()
	return f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE context->>'wakeup_id'=$1", util.UUIDToString(w.ID))
}

// The due scan reads the replica when one is configured, and the pass still
// dispatches from primary when the replica is unreachable.
func TestIssueWakeupDueScanReadsConfiguredReplica(t *testing.T) {
	unreachable, err := pgxpool.New(context.Background(), "postgres://multica:multica@127.0.0.1:1/multica?sslmode=disable&connect_timeout=1")
	if err != nil {
		t.Fatalf("create unreachable pool: %v", err)
	}
	t.Cleanup(unreachable.Close)

	for _, tc := range []struct {
		name    string
		replica func(*pgxpool.Pool) dbreader.ReplicaPool
		// Due scans expected on the counting replica.
		replicaScans int32
	}{
		{name: "replica", replica: func(p *pgxpool.Pool) dbreader.ReplicaPool { return &queryCountingPool{Pool: p} }, replicaScans: 1},
		{name: "unreachable replica", replica: func(*pgxpool.Pool) dbreader.ReplicaPool { return unreachable }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, s, w := dueEveryWakeup(t)
			replica := tc.replica(f.Pool)
			s.Tasks.ReadSelector = dbreader.New(s.Tasks.Queries, replica, nil)

			if err := s.TickWorkspaces(context.Background(), w.WorkspaceID); err != nil {
				t.Fatalf("tick: %v", err)
			}
			if n := wakeupRuns(t, f, w); n != 1 {
				t.Fatalf("runs for the due rule = %d, want 1", n)
			}
			// Only the due scan runs on the replica; inputs, dispatch and the
			// scan-order touch stay on primary.
			if counting, ok := replica.(*queryCountingPool); ok {
				if n := counting.queries.Load(); n != tc.replicaScans {
					t.Fatalf("replica queries = %d, want %d", n, tc.replicaScans)
				}
			}
		})
	}
}

// laggingDueScanReplica freezes a snapshot in which w is still due, standing in
// for a replica that has not replayed what happens next.
func laggingDueScanReplica(t *testing.T, f principalFixture, w db.IssueWakeup) pgx.Tx {
	t.Helper()
	ctx := context.Background()
	snapshot, err := f.Pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatalf("begin replica snapshot: %v", err)
	}
	t.Cleanup(func() { _ = snapshot.Rollback(context.Background()) })
	// The first statement fixes the snapshot.
	due, err := db.New(snapshot).ListDueWakeups(ctx, db.ListDueWakeupsParams{
		WorkspaceIds: []pgtype.UUID{w.WorkspaceID}, SkipIds: []pgtype.UUID{}, RowLimit: 100,
	})
	if err != nil {
		t.Fatalf("scan replica snapshot: %v", err)
	}
	for _, row := range due {
		if row.ID == w.ID {
			return snapshot
		}
	}
	t.Fatal("replica snapshot does not list the rule as due")
	return nil
}

// A replica that has not replayed a rule's firing still nominates it as due.
// Dispatch works from the rule locked on primary, where it is no longer due, so
// the stale nomination does not start a second run.
func TestIssueWakeupDueScanFromLaggingReplicaDoesNotFireAgain(t *testing.T) {
	f, s, w := dueEveryWakeup(t)
	ctx := context.Background()
	replica := laggingDueScanReplica(t, f, w)

	if err := s.TickWorkspaces(ctx, w.WorkspaceID); err != nil {
		t.Fatalf("primary tick: %v", err)
	}
	if n := wakeupRuns(t, f, w); n != 1 {
		t.Fatalf("runs after the primary pass = %d, want 1", n)
	}
	var nextFireAt, touchedBefore time.Time
	f.QueryRow(t, "SELECT next_fire_at, updated_at FROM issue_wakeup WHERE id=$1", w.ID).Scan(&nextFireAt, &touchedBefore)
	if !nextFireAt.After(time.Now()) {
		t.Fatalf("next_fire_at = %v after firing, want a future time", nextFireAt)
	}
	// With no pending input, only the due scan can nominate the rule again.
	if n := f.Count(t, "SELECT count(*) FROM issue_wakeup_receipt WHERE wakeup_id=$1 AND processed_at IS NULL", w.ID); n != 0 {
		t.Fatalf("pending inputs after firing = %d, want 0", n)
	}

	s.Tasks.ReadSelector = dbreader.New(s.Tasks.Queries, replica, nil)
	if err := s.TickWorkspaces(ctx, w.WorkspaceID); err != nil {
		t.Fatalf("lagging-replica tick: %v", err)
	}
	// The scan-order touch runs after dispatch, so a newer updated_at shows the
	// stale nomination reached dispatch.
	var touchedAfter time.Time
	f.QueryRow(t, "SELECT updated_at FROM issue_wakeup WHERE id=$1", w.ID).Scan(&touchedAfter)
	if !touchedAfter.After(touchedBefore) {
		t.Fatalf("updated_at = %v, want later than %v: the lagging replica did not nominate the rule", touchedAfter, touchedBefore)
	}
	if n := wakeupRuns(t, f, w); n != 1 {
		t.Fatalf("runs after the lagging-replica pass = %d, want 1", n)
	}
}
