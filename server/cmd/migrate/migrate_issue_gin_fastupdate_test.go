package main

import (
	"context"
	"errors"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
)

// MUL-11408: with GIN fast update on, issue writes append to each GIN index's
// pending list, and the write that fills the list merges it into the index
// while holding its row lock. Migrations 841-845 turn fast update off so
// writes stop accumulating pending entries. The test checks that, that a
// missing pg_bigm index is skipped, that a queued index lock makes the
// migration give up instead of waiting, and that the rollback restores the
// default.
func TestIssueGinFastUpdateMigrations(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	createTestExtension(t, ctx, adminPool, "pg_trgm")
	hasBigm := installExtensionIfAvailable(t, ctx, adminPool, "pg_bigm")
	schema := createScratchSchema(t, ctx, adminPool, "migrate_issue_gin_fastupdate_")
	pool := openTestPoolWithSearchPath(t, schema)

	statements := []string{
		`CREATE TABLE issue (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			title TEXT NOT NULL,
			metadata JSONB NOT NULL DEFAULT '{}',
			properties JSONB NOT NULL DEFAULT '{}'
		)`,
		`CREATE INDEX idx_issue_title_trgm ON issue USING gin (LOWER(title) public.gin_trgm_ops)`,
		`CREATE INDEX idx_issue_metadata_gin ON issue USING gin (metadata jsonb_path_ops)`,
		`CREATE INDEX idx_issue_properties_gin ON issue USING gin (properties jsonb_path_ops)`,
	}
	indexes := []string{"idx_issue_title_trgm", "idx_issue_metadata_gin", "idx_issue_properties_gin"}
	if hasBigm {
		statements = append(statements,
			`CREATE INDEX idx_issue_title_bigm ON issue USING gin (LOWER(title) public.gin_bigm_ops)`,
			`CREATE INDEX idx_issue_properties_bigm ON issue USING gin (LOWER(properties::text) public.gin_bigm_ops)`,
		)
		indexes = append(indexes, "idx_issue_title_bigm", "idx_issue_properties_bigm")
	}
	for _, statement := range statements {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v\n%s", err, statement)
		}
	}

	// writeIssues inserts issues and rewrites their metadata, the non-HOT
	// update SetIssueMetadataKey makes, then reports how many pending-list
	// pages each index collected by merging them.
	writeIssues := func() map[string]int {
		t.Helper()
		for _, statement := range []string{
			`INSERT INTO issue (title, metadata, properties)
			 SELECT 'Fix the flaky login test ' || i, jsonb_build_object('pr', i), jsonb_build_object('area', 'web ' || i)
			 FROM generate_series(1, 50) i`,
			`UPDATE issue SET metadata = jsonb_set(metadata, '{pipeline_status}', '"running"')`,
		} {
			if _, err := pool.Exec(ctx, statement); err != nil {
				t.Fatalf("write issues: %v", err)
			}
		}
		pending := map[string]int{}
		for _, index := range indexes {
			var pages int
			if err := pool.QueryRow(ctx, `SELECT gin_clean_pending_list($1::regclass)`, index).Scan(&pages); err != nil {
				t.Fatalf("merge %s pending list: %v", index, err)
			}
			pending[index] = pages
		}
		return pending
	}
	assertFastUpdate := func(want string) {
		t.Helper()
		for _, index := range indexes {
			var options string
			if err := pool.QueryRow(ctx,
				`SELECT COALESCE(array_to_string(reloptions, ','), '') FROM pg_class WHERE oid = $1::regclass`, index,
			).Scan(&options); err != nil {
				t.Fatalf("read %s options: %v", index, err)
			}
			if options != want {
				t.Errorf("%s reloptions = %q, want %q", index, options, want)
			}
		}
		if t.Failed() {
			t.FailNow()
		}
	}

	// The default accumulates pending entries, so the fixture reproduces the
	// behavior the migrations remove.
	for index, pages := range writeIssues() {
		if pages == 0 {
			t.Fatalf("%s collected no pending-list pages with fast update on", index)
		}
	}

	versions := []string{
		"841_issue_title_trgm_gin_fastupdate_off",
		"842_issue_title_bigm_gin_fastupdate_off",
		"843_issue_properties_bigm_gin_fastupdate_off",
		"844_issue_metadata_gin_fastupdate_off",
		"845_issue_properties_gin_fastupdate_off",
	}
	options := runOptions{
		Direction:             "up",
		Files:                 realMigrationFiles(t, versions, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
	}

	// A transaction that has planned a query on issue holds a lock on every
	// issue index. The migration must give up after its lock_timeout and leave
	// its version unrecorded so the next run retries, not wait behind it.
	blocker, err := pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := blocker.Exec(ctx, `SELECT count(*) FROM issue WHERE LOWER(title) LIKE '%login%'`); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	err = runMigrations(ctx, pool, options)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "55P03" {
		t.Fatalf("migration behind a held index lock: err = %v, want lock_not_available", err)
	}
	if waited := time.Since(started); waited > 10*time.Second {
		t.Fatalf("migration waited %s for the index lock", waited)
	}
	if err := blocker.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	assertMigrationVersionRecorded(t, ctx, pool, schema, versions[0], false)
	assertFastUpdate("")

	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("apply issue GIN fast update migrations: %v", err)
	}
	for _, version := range versions {
		assertMigrationVersionRecorded(t, ctx, pool, schema, version, true)
	}
	assertFastUpdate("fastupdate=off")
	for index, pages := range writeIssues() {
		if pages != 0 {
			t.Errorf("%s collected %d pending-list pages with fast update off", index, pages)
		}
	}
	if t.Failed() {
		t.FailNow()
	}

	options.Direction = "down"
	options.Files = realMigrationFiles(t, reversed(versions), "down")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("roll back issue GIN fast update migrations: %v", err)
	}
	assertFastUpdate("")
	for index, pages := range writeIssues() {
		if pages == 0 {
			t.Errorf("%s collected no pending-list pages after rollback", index)
		}
	}
	if t.Failed() {
		t.FailNow()
	}

	options.Direction = "up"
	options.Files = realMigrationFiles(t, versions, "up")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("reapply issue GIN fast update migrations: %v", err)
	}
	assertFastUpdate("fastupdate=off")
}
