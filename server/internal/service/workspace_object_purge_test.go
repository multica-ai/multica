package service

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/storage"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// failingPrefixStorage lists like the wrapped store but fails every delete,
// standing in for an object store that is down.
type failingPrefixStorage struct{ storage.PrefixStorage }

func (failingPrefixStorage) DeleteObjects(context.Context, []string) error {
	return errors.New("object store unavailable")
}

type purgeFixture struct {
	t           *testing.T
	queries     *db.Queries
	store       *storage.LocalStorage
	dir         string
	workspaceID pgtype.UUID
	keys        []string
}

func newPurgeFixture(t *testing.T) *purgeFixture {
	t.Helper()
	pool := sharedTestPool(t)
	dir := t.TempDir()
	t.Setenv("LOCAL_UPLOAD_DIR", dir)
	store := storage.NewLocalStorageFromEnv()
	f := &purgeFixture{t: t, queries: db.New(pool), store: store, dir: dir, workspaceID: dbid.NewV7()}
	prefix := storage.WorkspacePrefix(util.UUIDToString(f.workspaceID))
	f.keys = []string{prefix + "a.png", prefix + "a.png.thumb", prefix + "source-context/b.txt"}
	for _, key := range f.keys {
		if _, err := store.Upload(context.Background(), key, []byte("x"), "", ""); err != nil {
			t.Fatalf("upload %s: %v", key, err)
		}
	}
	if err := f.queries.RecordWorkspaceObjectPurge(context.Background(), f.workspaceID); err != nil {
		t.Fatalf("record purge: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM workspace_object_purge WHERE workspace_id = $1`, f.workspaceID)
	})
	return f
}

func (f *purgeFixture) purger(store storage.PrefixStorage) *WorkspaceObjectPurger {
	return &WorkspaceObjectPurger{Queries: f.queries, Storage: store}
}

type purgeRow struct {
	passesDone   int16
	attempts     int32
	leased       bool
	lastError    pgtype.Text
	dueInMinutes float64
}

// row reads the fixture's ledger row; ok is false once it is gone.
func (f *purgeFixture) row() (purgeRow, bool) {
	f.t.Helper()
	var r purgeRow
	err := sharedTestPool(f.t).QueryRow(context.Background(), `
SELECT passes_done, attempts, lease_token IS NOT NULL, last_error,
       EXTRACT(EPOCH FROM next_attempt_at - now()) / 60
FROM workspace_object_purge WHERE workspace_id = $1`, f.workspaceID).
		Scan(&r.passesDone, &r.attempts, &r.leased, &r.lastError, &r.dueInMinutes)
	if errors.Is(err, pgx.ErrNoRows) {
		return r, false
	}
	if err != nil {
		f.t.Fatalf("read purge row: %v", err)
	}
	return r, true
}

func (f *purgeFixture) makeDue() {
	f.t.Helper()
	if _, err := sharedTestPool(f.t).Exec(context.Background(),
		`UPDATE workspace_object_purge SET next_attempt_at = now() WHERE workspace_id = $1`, f.workspaceID); err != nil {
		f.t.Fatal(err)
	}
}

func (f *purgeFixture) objectsLeft() int {
	f.t.Helper()
	left := 0
	for _, key := range f.keys {
		if _, err := os.Stat(filepath.Join(f.dir, key)); err == nil {
			left++
		}
	}
	return left
}

// runUntilSettled runs worker rounds until the fixture's row moves past
// passesDone or disappears. Rounds may also pick up rows other tests left
// behind, so the loop is bounded by rounds, not by one call.
func (f *purgeFixture) runUntilSettled(p *WorkspaceObjectPurger, passesDone int16) {
	f.t.Helper()
	for i := 0; i < 20; i++ {
		p.RunOnce(context.Background())
		r, ok := f.row()
		if !ok || r.passesDone > passesDone {
			return
		}
	}
	f.t.Fatalf("worker never settled the fixture's purge")
}

func TestWorkspaceObjectPurgeDeletesPrefixAndRedeletesOnce(t *testing.T) {
	f := newPurgeFixture(t)
	p := f.purger(f.store)

	if !p.PurgeNow(context.Background(), f.workspaceID) {
		t.Fatal("PurgeNow did not run the first pass")
	}
	if left := f.objectsLeft(); left != 0 {
		t.Fatalf("%d objects left after the first pass", left)
	}
	r, ok := f.row()
	if !ok || r.passesDone != 1 || r.leased || r.dueInMinutes < 55 {
		t.Fatalf("after first pass row = %+v (present=%v), want pass 1 due in ~1h", r, ok)
	}
	// Not due yet: the immediate path must not run the second pass early.
	if p.PurgeNow(context.Background(), f.workspaceID) {
		t.Fatal("PurgeNow ran a pass that was not due")
	}

	// An upload that was in flight during the delete lands after pass one.
	if _, err := f.store.Upload(context.Background(), f.keys[0], []byte("late"), "", ""); err != nil {
		t.Fatal(err)
	}
	f.makeDue()
	f.runUntilSettled(p, 1)
	if _, ok := f.row(); ok {
		t.Fatal("purge row survived its final pass")
	}
	if left := f.objectsLeft(); left != 0 {
		t.Fatalf("late upload survived the second pass")
	}
}

func TestWorkspaceObjectPurgeRetriesAfterStorageFailure(t *testing.T) {
	f := newPurgeFixture(t)

	if f.purger(failingPrefixStorage{f.store}).PurgeNow(context.Background(), f.workspaceID) {
		t.Fatal("PurgeNow reported success against a failing store")
	}
	r, ok := f.row()
	if !ok || r.passesDone != 0 || r.leased || r.attempts != 1 || !r.lastError.Valid || r.dueInMinutes <= 0 {
		t.Fatalf("after failed pass row = %+v (present=%v), want released with backoff and error", r, ok)
	}
	if left := f.objectsLeft(); left != len(f.keys) {
		t.Fatalf("objects left = %d, want %d", left, len(f.keys))
	}

	f.makeDue()
	f.runUntilSettled(f.purger(f.store), 0)
	r, ok = f.row()
	if !ok || r.passesDone != 1 || r.attempts != 0 || r.lastError.Valid {
		t.Fatalf("after retry row = %+v (present=%v), want pass 1 with error cleared", r, ok)
	}
	if left := f.objectsLeft(); left != 0 {
		t.Fatalf("%d objects left after the retry", left)
	}
}

func TestWorkspaceObjectPurgeReclaimsExpiredLease(t *testing.T) {
	f := newPurgeFixture(t)
	// A worker claimed the purge and died before settling it.
	if _, err := sharedTestPool(t).Exec(context.Background(), `
UPDATE workspace_object_purge
SET lease_token = gen_random_uuid(), lease_expires_at = now() - interval '1 second', attempts = 1
WHERE workspace_id = $1`, f.workspaceID); err != nil {
		t.Fatal(err)
	}

	f.runUntilSettled(f.purger(f.store), 0)
	if r, ok := f.row(); !ok || r.passesDone != 1 {
		t.Fatalf("row = %+v (present=%v), want the expired lease reclaimed and pass 1 done", r, ok)
	}
	if left := f.objectsLeft(); left != 0 {
		t.Fatalf("%d objects left", left)
	}
}

func TestWorkspaceObjectPurgeSkipsLiveLease(t *testing.T) {
	f := newPurgeFixture(t)
	if _, err := sharedTestPool(t).Exec(context.Background(), `
UPDATE workspace_object_purge
SET lease_token = gen_random_uuid(), lease_expires_at = now() + interval '5 minutes'
WHERE workspace_id = $1`, f.workspaceID); err != nil {
		t.Fatal(err)
	}
	if f.purger(f.store).PurgeNow(context.Background(), f.workspaceID) {
		t.Fatal("PurgeNow took a purge another worker holds")
	}
	if left := f.objectsLeft(); left != len(f.keys) {
		t.Fatalf("objects left = %d, want %d untouched", left, len(f.keys))
	}
}

// A delete that ran while a usage rollup tick held some of the workspace's
// task_usage_hourly rows skips them, and a tick that overlapped it can write
// rows back after it commits. The final pass removes them; the first pass,
// which runs right after the commit while that tick may still be running,
// leaves them alone.
func TestWorkspaceObjectPurgeFinalPassDeletesUsageRollupLeftovers(t *testing.T) {
	f := newPurgeFixture(t)
	pool := sharedTestPool(t)
	ctx := context.Background()
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM task_usage_hourly WHERE workspace_id = $1`, f.workspaceID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM task_usage_hourly_dirty WHERE workspace_id = $1`, f.workspaceID)
	})
	// The dirty row's key differs from the hourly row's, so a rollup tick from
	// a parallel test binary that consumes it cannot delete the hourly row.
	if _, err := pool.Exec(ctx, `
INSERT INTO task_usage_hourly (bucket_hour, workspace_id, runtime_id, agent_id, provider, model)
VALUES (date_trunc('hour', now()), $1, gen_random_uuid(), gen_random_uuid(), 'test', 'written-back')
`, f.workspaceID); err != nil {
		t.Fatalf("seed task_usage_hourly: %v", err)
	}
	if _, err := pool.Exec(ctx, `
INSERT INTO task_usage_hourly_dirty (bucket_hour, workspace_id, runtime_id, agent_id, provider, model)
VALUES (date_trunc('hour', now()), $1, gen_random_uuid(), gen_random_uuid(), 'test', 'skipped')
`, f.workspaceID); err != nil {
		t.Fatalf("seed task_usage_hourly_dirty: %v", err)
	}
	hourlyLeft := func() int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM task_usage_hourly WHERE workspace_id = $1`, f.workspaceID).Scan(&n); err != nil {
			t.Fatalf("count task_usage_hourly: %v", err)
		}
		return n
	}

	p := f.purger(f.store)
	if !p.PurgeNow(ctx, f.workspaceID) {
		t.Fatal("PurgeNow did not run the first pass")
	}
	if n := hourlyLeft(); n != 1 {
		t.Fatalf("task_usage_hourly rows after the first pass = %d, want 1 (only the final pass cleans usage)", n)
	}

	f.makeDue()
	f.runUntilSettled(p, 1)
	if _, ok := f.row(); ok {
		t.Fatal("purge row survived its final pass")
	}
	if n := hourlyLeft(); n != 0 {
		t.Fatalf("task_usage_hourly rows after the final pass = %d, want 0", n)
	}
	var dirtyLeft int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM task_usage_hourly_dirty WHERE workspace_id = $1`, f.workspaceID).Scan(&dirtyLeft); err != nil {
		t.Fatalf("count task_usage_hourly_dirty: %v", err)
	}
	if dirtyLeft != 0 {
		t.Fatalf("task_usage_hourly_dirty rows after the final pass = %d, want 0", dirtyLeft)
	}
}
