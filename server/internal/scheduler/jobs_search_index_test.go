package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestSearchIndexChangePruneJobRemovesExpiredRowsAndRaisesMark(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()

	var previousMark *string
	_ = pool.QueryRow(ctx, `SELECT pruned_through_xid::text FROM search_index_prune_mark`).Scan(&previousMark)
	t.Cleanup(func() {
		if previousMark == nil {
			pool.Exec(context.Background(), `DELETE FROM search_index_prune_mark`)
			return
		}
		pool.Exec(context.Background(), `UPDATE search_index_prune_mark SET pruned_through_xid = $1::xid8`, *previousMark)
	})

	workspaceID := uuid.New()
	expiredID, freshID := uuid.New(), uuid.New()
	t.Cleanup(func() {
		pool.Exec(context.Background(), `DELETE FROM search_index_change WHERE workspace_id = $1`, workspaceID)
	})
	planTime := time.Now().UTC().Truncate(time.Hour)
	var expiredXid string
	if err := pool.QueryRow(ctx, `
		INSERT INTO search_index_change (entity_type, entity_id, workspace_id, change_xid, changed_at)
		VALUES ('comment', $1, $2, pg_current_xact_id(), $3)
		RETURNING change_xid::text
	`, expiredID, workspaceID, planTime.Add(-SearchIndexChangeRetention-time.Hour)).Scan(&expiredXid); err != nil {
		t.Fatalf("insert expired change: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO search_index_change (entity_type, entity_id, workspace_id, change_xid, changed_at)
		VALUES ('comment', $1, $2, pg_current_xact_id(), $3)
	`, freshID, workspaceID, planTime.Add(-time.Hour)); err != nil {
		t.Fatalf("insert fresh change: %v", err)
	}

	job := SearchIndexChangePruneJob(db.New(pool))
	result, err := job.Handler(ctx, HandlerInput{Job: &job, Scope: ScopeGlobal, PlanTime: planTime})
	if err != nil {
		t.Fatalf("prune: %v", err)
	}
	if result.RowsAffected < 1 {
		t.Fatalf("prune removed %d rows, want at least the expired one", result.RowsAffected)
	}

	var remaining []uuid.UUID
	rows, err := pool.Query(ctx, `SELECT entity_id FROM search_index_change WHERE workspace_id = $1`, workspaceID)
	if err != nil {
		t.Fatalf("list remaining: %v", err)
	}
	for rows.Next() {
		var id uuid.UUID
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan remaining: %v", err)
		}
		remaining = append(remaining, id)
	}
	if len(remaining) != 1 || remaining[0] != freshID {
		t.Fatalf("remaining = %v, want only the fresh row %s", remaining, freshID)
	}

	var covered bool
	if err := pool.QueryRow(ctx, `
		SELECT pruned_through_xid >= $1::xid8 FROM search_index_prune_mark WHERE singleton
	`, expiredXid).Scan(&covered); err != nil {
		t.Fatalf("read prune mark: %v", err)
	}
	if !covered {
		t.Fatalf("prune mark must cover the pruned xid %s", expiredXid)
	}
}

// After a logical dump is restored into a database with fewer xids used, the
// prune mark and the expired change rows it carried are above every snapshot
// the new database issues. The job resets the mark, and pruning those rows
// leaves it alone, so cursors the new database issues are not expired forever.
func TestSearchIndexChangePruneJobResetsMarkAheadOfDatabase(t *testing.T) {
	pool := integrationPool(t)
	ctx := context.Background()
	// The mark is shared by every package's tests: change it only inside a
	// transaction that is rolled back.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback(context.Background())

	var ahead string
	if err := tx.QueryRow(ctx, `
		SELECT (pg_snapshot_xmax(pg_current_snapshot())::text::numeric + 1000000000)::text
	`).Scan(&ahead); err != nil {
		t.Fatalf("read xmax: %v", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO search_index_prune_mark (singleton, pruned_through_xid)
		VALUES (TRUE, $1::text::xid8)
		ON CONFLICT (singleton) DO UPDATE SET pruned_through_xid = EXCLUDED.pruned_through_xid
	`, ahead); err != nil {
		t.Fatalf("set mark ahead: %v", err)
	}
	planTime := time.Now().UTC().Truncate(time.Hour)
	restoredID := uuid.New()
	if _, err := tx.Exec(ctx, `
		INSERT INTO search_index_change (entity_type, entity_id, workspace_id, change_xid, changed_at)
		VALUES ('comment', $1, $2, ($3::text::numeric + 5)::text::xid8, $4)
	`, restoredID, uuid.New(), ahead, planTime.Add(-SearchIndexChangeRetention-time.Hour)); err != nil {
		t.Fatalf("insert restored change: %v", err)
	}

	job := SearchIndexChangePruneJob(db.New(tx))
	if _, err := job.Handler(ctx, HandlerInput{Job: &job, Scope: ScopeGlobal, PlanTime: planTime}); err != nil {
		t.Fatalf("prune: %v", err)
	}

	var restoredLeft bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM search_index_change WHERE entity_id = $1)`, restoredID).Scan(&restoredLeft); err != nil {
		t.Fatalf("read restored change: %v", err)
	}
	if restoredLeft {
		t.Fatalf("the expired restored change was not pruned")
	}
	// Reset below the oldest running transaction, and not raised again by the
	// restored row: a cursor issued now is not expired by it.
	var mark, xmin string
	var reset bool
	if err := tx.QueryRow(ctx, `
		SELECT pruned_through_xid::text, pg_snapshot_xmin(pg_current_snapshot())::text,
		       pruned_through_xid < pg_snapshot_xmin(pg_current_snapshot())
		FROM search_index_prune_mark WHERE singleton
	`).Scan(&mark, &xmin, &reset); err != nil {
		t.Fatalf("read prune mark: %v", err)
	}
	if !reset {
		t.Fatalf("prune mark = %s, want it reset below the current xmin %s (was %s)", mark, xmin, ahead)
	}
}
