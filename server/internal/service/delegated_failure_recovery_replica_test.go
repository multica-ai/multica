package service

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/dbreader"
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

// A lagging replica can still list a signal that primary has covered since.
// Dispatch re-checks coverage on primary, so the stale row does not enqueue a
// second recovery task.
func TestDelegatedFailureDispatchSkipsSignalCoveredSinceReplicaScan(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	failedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)
	target, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, failedID)
	if err != nil || target == nil || !created {
		t.Fatalf("seed recovery signal: created=%v err=%v", created, err)
	}
	stale := target.comment

	sweepDelegatedFailureRecoveries(t, svc)
	if n := f.recoveryTasks(t, failedID); n != 1 {
		t.Fatalf("recovery tasks after sweep = %d, want 1", n)
	}

	outcome, err := svc.dispatchDelegatedFailureRecoveryComment(ctx, stale, pgtype.UUID{})
	if err != nil || outcome != delegatedFailureRecoveryCovered {
		t.Fatalf("dispatch stale signal = %v, %v; want covered", outcome, err)
	}
	if n := f.recoveryTasks(t, failedID); n != 1 {
		t.Fatalf("recovery tasks after stale dispatch = %d, want 1", n)
	}
}
