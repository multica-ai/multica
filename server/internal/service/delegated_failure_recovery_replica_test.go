package service

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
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

// The outbox scan is cheap only on primary's warm cache, so a configured
// replica must not serve it (MUL-11238).
func TestPendingDelegatedFailureSweepScansPrimaryWithReplicaConfigured(t *testing.T) {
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
	if n := replica.queries.Load(); n != 0 {
		t.Fatalf("replica queries = %d, want 0", n)
	}
}
