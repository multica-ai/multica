package service

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// End the round at the same source lookup each time while allowing all other
// reads and writes to use the real database.
type interruptRecoverySourceRead struct {
	db.DBTX
	source pgtype.UUID
	cancel context.CancelFunc
}

func (d *interruptRecoverySourceRead) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if strings.HasPrefix(sql, "-- name: GetAgentTask ") && args[0] == d.source && d.cancel != nil {
		d.cancel()
	}
	return d.DBTX.QueryRow(ctx, sql, args...)
}

func seedSweepRecovery(t *testing.T, f *delegatedFailureFixture, service *TaskService) (sourceID, commentID pgtype.UUID) {
	t.Helper()
	id := f.insertWorkerTask(t, "failed", "comment", 1, 2)
	target, created, err := service.ensureDelegatedFailureRecoveryComment(t.Context(), id)
	if err != nil || !created || target == nil {
		t.Fatalf("seed recovery: created=%v err=%v", created, err)
	}
	return id, target.comment.ID
}

func TestDelegatedFailureSweepMakesProgressBehindInterruptedRecovery(t *testing.T) {
	for _, tc := range []struct {
		name  string
		batch int32
	}{{"single_item_page", 1}, {"same_page", 100}} {
		t.Run(tc.name, func(t *testing.T) {
			checkInterruptedRecoveryProgress(t, tc.batch)
		})
	}
}

func checkInterruptedRecoveryProgress(t *testing.T, batch int32) {
	t.Helper()
	oldest, svc := seedDelegatedFailureFixture(t)
	newer, otherSvc := seedDelegatedFailureFixtureIn(t, oldest.pool)
	blockedID, _ := seedSweepRecovery(t, oldest, svc)
	readyID, _ := seedSweepRecovery(t, newer, otherSvc)
	control := &interruptRecoverySourceRead{DBTX: oldest.pool, source: blockedID}
	svc.Queries = db.New(control)
	worker := DelegatedFailureRecoverySweeper{Tasks: svc}
	for round := 1; round <= 2; round++ {
		ctx, cancel := context.WithCancel(t.Context())
		control.cancel = cancel
		_, err := worker.Run(ctx, batch)
		cancel()
		if round == 2 && batch == 1 {
			if err != nil {
				t.Fatalf("healthy page: %v", err)
			}
		} else if !errors.Is(err, context.Canceled) {
			t.Fatalf("round %d: want an interrupted source lookup, got %v", round, err)
		}
	}
	if n := newer.recoveryTasks(t, readyID); n != 1 {
		t.Fatalf("independent recovery tasks = %d after two rounds, want one", n)
	}
	if n := oldest.recoveryTasks(t, blockedID); n != 0 {
		t.Fatalf("interrupted recovery tasks = %d, want zero", n)
	}
	control.cancel = nil
	if _, err := worker.Run(t.Context(), batch); err != nil {
		t.Fatal(err)
	}
	if n := oldest.recoveryTasks(t, blockedID); n != 1 {
		t.Fatalf("previously interrupted recovery tasks = %d, want one after retry", n)
	}
	if n := newer.recoveryTasks(t, readyID); n != 1 {
		t.Fatalf("independent recovery tasks = %d after retry, want no duplicate", n)
	}
}

func TestDelegatedFailureSweepWrapsAfterMissingCursor(t *testing.T) {
	ctx := t.Context()
	first, svc := seedDelegatedFailureFixture(t)
	second, secondSvc := seedDelegatedFailureFixtureIn(t, first.pool)
	firstSource, firstComment := seedSweepRecovery(t, first, svc)
	secondSource, secondComment := seedSweepRecovery(t, second, secondSvc)
	if _, err := first.pool.Exec(ctx, "UPDATE comment SET created_at = now() - interval '1 day' WHERE id IN ($1, $2)", firstComment, secondComment); err != nil {
		t.Fatal(err)
	}
	if bytes.Compare(firstComment.Bytes[:], secondComment.Bytes[:]) > 0 {
		firstSource, secondSource = secondSource, firstSource
		firstComment = secondComment
		first, second = second, first
	}
	interrupt, cancel := context.WithCancel(ctx)
	control := &interruptRecoverySourceRead{DBTX: first.pool, source: firstSource, cancel: cancel}
	svc.Queries = db.New(control)
	worker := DelegatedFailureRecoverySweeper{Tasks: svc}
	_, err := worker.Run(interrupt, 1)
	cancel()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("first page: %v, want interrupted source", err)
	}
	if _, err := first.pool.Exec(ctx, "DELETE FROM comment WHERE id = $1", firstComment); err != nil {
		t.Fatal(err)
	}
	// A newly eligible row before the cursor must wait until the scan wraps.
	earlier, earlierSvc := seedDelegatedFailureFixtureIn(t, first.pool)
	earlierSource, earlierComment := seedSweepRecovery(t, earlier, earlierSvc)
	if _, err := first.pool.Exec(ctx, "UPDATE comment SET created_at = now() - interval '2 days' WHERE id = $1", earlierComment); err != nil {
		t.Fatal(err)
	}
	if _, err := worker.Run(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if second.recoveryTasks(t, secondSource) != 1 || earlier.recoveryTasks(t, earlierSource) != 0 {
		t.Fatal("expected the later UUID at the same timestamp on the next page")
	}
	if _, err := worker.Run(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if earlier.recoveryTasks(t, earlierSource) != 1 || second.recoveryTasks(t, secondSource) != 1 {
		t.Fatal("expected one task per recovery after wrapping to the head")
	}
}

func TestDelegatedFailureSweepRetriesDuringContinuousArrivals(t *testing.T) {
	ctx := t.Context()
	oldest, svc := seedDelegatedFailureFixture(t)
	blocked, _ := seedSweepRecovery(t, oldest, svc)
	next, nextSvc := seedDelegatedFailureFixtureIn(t, oldest.pool)
	seedSweepRecovery(t, next, nextSvc)

	interrupted, cancel := context.WithCancel(ctx)
	control := &interruptRecoverySourceRead{DBTX: oldest.pool, source: blocked, cancel: cancel}
	svc.Queries = db.New(control)
	worker := DelegatedFailureRecoverySweeper{Tasks: svc}
	_, err := worker.Run(interrupted, 1)
	cancel()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("first page: %v, want an interrupted source", err)
	}
	control.cancel = nil
	// Every tick receives exactly as much new work as it can consume. The
	// interrupted row should still be retried once the finite scan wraps.
	for tick := 0; tick < 4; tick++ {
		arrival, arrivalSvc := seedDelegatedFailureFixtureIn(t, oldest.pool)
		seedSweepRecovery(t, arrival, arrivalSvc)
		if _, err := worker.Run(ctx, 1); err != nil {
			t.Fatal(err)
		}
	}
	if n := oldest.recoveryTasks(t, blocked); n != 1 {
		t.Fatalf("formerly interrupted recovery tasks = %d during steady arrivals, want one", n)
	}
}

func TestDelegatedFailureSweepReportsDeadlineBeforeWrappedPage(t *testing.T) {
	ctx := t.Context()
	oldest, svc := seedDelegatedFailureFixture(t)
	blocked, _ := seedSweepRecovery(t, oldest, svc)
	next, nextSvc := seedDelegatedFailureFixtureIn(t, oldest.pool)
	ready, _ := seedSweepRecovery(t, next, nextSvc)

	first, cancel := context.WithCancel(ctx)
	svc.Queries = db.New(&interruptRecoverySourceRead{DBTX: oldest.pool, source: blocked, cancel: cancel})
	worker := DelegatedFailureRecoverySweeper{Tasks: svc}
	_, err := worker.Run(first, 1)
	cancel()
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("first page: %v, want interrupted source", err)
	}

	tail, cancel := context.WithCancel(ctx)
	svc.Queries = db.New(cancelAfterWriteDB{DBTX: oldest.pool, query: "CreateAgentTask", cancel: cancel})
	result, err := worker.Run(tail, 2)
	cancel()
	if result.Replayed != 1 || !errors.Is(err, context.Canceled) {
		t.Fatalf("tail result = %+v, %v; want one committed recovery and an interrupted wrap", result, err)
	}
	svc.Queries = db.New(oldest.pool)
	if _, err := worker.Run(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if oldest.recoveryTasks(t, blocked) != 1 || next.recoveryTasks(t, ready) != 1 {
		t.Fatal("want one task per recovery after resuming the interrupted wrap")
	}
}
