package main

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type blockedRecoverySweepDB struct {
	db.DBTX
	finished chan<- error
}

func (d blockedRecoverySweepDB) Query(ctx context.Context, _ string, _ ...any) (pgx.Rows, error) {
	deadline, ok := ctx.Deadline()
	if !ok || !deadline.Before(time.Now().Add(delegatedFailureRecoverySweepInterval)) {
		err := errors.New("recovery scan did not receive a deadline within one sweep interval")
		d.finished <- err
		return nil, err
	}
	<-ctx.Done()
	err := ctx.Err()
	d.finished <- err
	return nil, err
}

func TestDelegatedFailureRecoverySweeperRetriesAfterTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		finished := make(chan error, 1)
		taskSvc := &service.TaskService{Queries: db.New(blockedRecoverySweepDB{finished: finished})}
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			runDelegatedFailureRecoverySweeper(ctx, taskSvc)
		}()

		for round := 1; round <= 2; round++ {
			select {
			case err := <-finished:
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("round %d: recovery query returned %v, want deadline exceeded", round, err)
				}
			case <-time.After(2 * delegatedFailureRecoverySweepInterval):
				t.Fatalf("round %d: recovery query did not return", round)
			}
		}
		cancel()
		<-stopped
	})
}
