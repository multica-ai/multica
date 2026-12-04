package service

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/dbreader"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// queryCountingPool stands in for a replica on the test database and counts
// the row queries run on it.
type queryCountingPool struct {
	*pgxpool.Pool
	queries atomic.Int32
}

func (p *queryCountingPool) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	p.queries.Add(1)
	return p.Pool.Query(ctx, sql, args...)
}

func TestPendingDelegatedFailureSweepScansConfiguredReplica(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	replica := &queryCountingPool{Pool: f.pool}
	svc.ReadSelector = dbreader.New(svc.Queries, replica, nil)
	failedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)
	if target, created, err := svc.ensureDelegatedFailureRecoveryComment(context.Background(), failedID); err != nil || target == nil || !created {
		t.Fatalf("seed recovery signal: created=%v err=%v", created, err)
	}

	sweepDelegatedFailureRecoveries(t, svc)
	if n := f.recoveryTasks(t, failedID); n != 1 {
		t.Fatalf("recovery tasks = %d, want 1", n)
	}
	// Only the scan runs on the replica; dispatch reads and writes primary.
	if n := replica.queries.Load(); n != 1 {
		t.Fatalf("replica queries = %d, want the one outbox scan", n)
	}
}

// laggingReplica freezes a snapshot in which commentID is still a pending
// signal, standing in for a replica that has not replayed what happens next.
func laggingReplica(t *testing.T, f *delegatedFailureFixture, commentID pgtype.UUID) pgx.Tx {
	t.Helper()
	ctx := context.Background()
	snapshot, err := f.pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatalf("begin replica snapshot: %v", err)
	}
	t.Cleanup(func() { _ = snapshot.Rollback(context.Background()) })
	// The first statement fixes the snapshot.
	pending, err := db.New(snapshot).ListPendingDelegatedFailureRecoveries(ctx, 1000)
	if err != nil {
		t.Fatalf("scan replica snapshot: %v", err)
	}
	for _, comment := range pending {
		if comment.ID == commentID {
			return snapshot
		}
	}
	t.Fatal("replica snapshot does not list the signal as pending")
	return nil
}

func TestPendingDelegatedFailureSweepSkipsSignalCoveredSinceReplicaSnapshot(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	failedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)
	target, created, err := svc.ensureDelegatedFailureRecoveryComment(context.Background(), failedID)
	if err != nil || target == nil || !created {
		t.Fatalf("seed recovery signal: created=%v err=%v", created, err)
	}
	replica := laggingReplica(t, f, target.comment.ID)

	sweepDelegatedFailureRecoveries(t, svc)
	if n := f.recoveryTasks(t, failedID); n != 1 {
		t.Fatalf("recovery tasks after primary sweep = %d, want 1", n)
	}

	svc.ReadSelector = dbreader.New(svc.Queries, replica, nil)
	sweepDelegatedFailureRecoveries(t, svc)
	if n := f.recoveryTasks(t, failedID); n != 1 {
		t.Fatalf("recovery tasks after lagging-replica sweep = %d, want 1", n)
	}
}

func TestPendingDelegatedFailureSweepSkipsSignalWithdrawnSinceReplicaSnapshot(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	failedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)
	target, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, failedID)
	if err != nil || target == nil || !created {
		t.Fatalf("seed recovery signal: created=%v err=%v", created, err)
	}
	replica := laggingReplica(t, f, target.comment.ID)
	if _, err := f.pool.Exec(ctx, `UPDATE comment SET deleted_at = now() WHERE id = $1`, target.comment.ID); err != nil {
		t.Fatalf("withdraw signal: %v", err)
	}

	svc.ReadSelector = dbreader.New(svc.Queries, replica, nil)
	sweepDelegatedFailureRecoveries(t, svc)
	if n := f.recoveryTasks(t, failedID); n != 0 {
		t.Fatalf("recovery tasks for a withdrawn signal = %d, want 0", n)
	}
}
