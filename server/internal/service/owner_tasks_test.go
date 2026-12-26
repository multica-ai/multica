package service

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
)

// TestSweepTasksForOwner_FailsClosedWhenTasksKeepArriving pins the behaviour that
// makes the sweep fail closed: if tasks keep appearing for an owner that has
// already been swept, the delete refuses to commit instead of leaving rows
// behind.
//
// The page function stands in for a broken fence — it keeps producing a task the
// sweep cannot get rid of.
func TestSweepTasksForOwner_FailsClosedWhenTasksKeepArriving(t *testing.T) {
	ctx := context.Background()
	owner := util.MustParseUUID("11111111-2222-3333-4444-555555555555")
	stubTask := util.MustParseUUID("66666666-7777-8888-9999-aaaaaaaaaaaa")

	// Faithful model of a broken fence: each pass finds one page of tasks and
	// then reports the owner clean, so the next pass starts from the beginning
	// and finds another one. Honours the page query's `id > cursor` contract, so
	// the only thing that can stop this is the pass cap.
	pages := 0
	firstPage := func(_ context.Context, _ pgtype.UUID, _ int32) ([]pgtype.UUID, error) {
		pages++
		if pages > 100 {
			t.Fatal("sweep did not stop; the pass cap is not working")
		}
		return []pgtype.UUID{stubTask}, nil
	}
	nextPage := func(context.Context, pgtype.UUID, pgtype.UUID, int32) ([]pgtype.UUID, error) {
		return nil, nil
	}
	noop := func(context.Context, []pgtype.UUID) error { return nil }

	err := sweepTasksForOwner(ctx, "agent", owner, firstPage, nextPage, noop, noop)
	if err == nil {
		t.Fatal("sweep succeeded while tasks kept arriving; teardown would commit a partial cleanup")
	}
	if !strings.Contains(err.Error(), "refusing to commit a partial delete") {
		t.Errorf("error = %v, want a fail-closed partial-delete error", err)
	}
}
