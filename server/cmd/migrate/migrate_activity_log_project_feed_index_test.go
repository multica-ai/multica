package main

import (
	"context"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// MUL-11444: the project activity feed read every activity row of every issue
// in the project from the heap, filtered it by action and sorted it all before
// the page limit. The test explains the real ListProjectActivity text, with
// the values bound and as the generic plan a cached prepared statement reuses,
// so a drift between the query's action list and the partial index's
// predicate, or a query shape that stops picking the page from the index,
// fails.
func TestActivityLogProjectFeedIndexMigrationAndPlans(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	schema := createScratchSchema(t, ctx, adminPool, "migrate_activity_project_feed_")
	pool := openTestPoolWithSearchPath(t, schema)

	for _, statement := range []string{
		`CREATE TABLE issue (
			id UUID PRIMARY KEY, workspace_id UUID NOT NULL, project_id UUID,
			number INTEGER NOT NULL, title TEXT NOT NULL, status TEXT NOT NULL
		)`,
		`CREATE INDEX idx_issue_project_status ON issue (project_id, workspace_id, status)`,
		`CREATE TABLE activity_log (
			id UUID PRIMARY KEY, workspace_id UUID NOT NULL, issue_id UUID,
			actor_type TEXT, actor_id UUID, action TEXT NOT NULL,
			details JSONB NOT NULL DEFAULT '{}', created_at TIMESTAMPTZ NOT NULL
		)`,
		`CREATE INDEX idx_activity_log_issue_keyset ON activity_log (issue_id, created_at DESC, id DESC)`,
		// 300 project issues and 1,000 issues in other projects, 100 activity
		// rows each, every 5th a feed action. Rows land in time order, like the
		// real log, and issues share timestamps.
		`INSERT INTO issue (id, workspace_id, project_id, number, title, status)
		SELECT md5('issue-' || i)::uuid, md5('ws')::uuid,
		       CASE WHEN i <= 300 THEN md5('project')::uuid ELSE md5('project-' || i % 40)::uuid END,
		       i, 'issue ' || i, 'todo'
		FROM generate_series(1, 1300) AS i`,
		`INSERT INTO activity_log (id, workspace_id, issue_id, actor_type, action, details, created_at)
		SELECT md5('row-' || i || '-' || r)::uuid, md5('ws')::uuid, md5('issue-' || i)::uuid, 'member',
		       CASE WHEN r = 1 THEN 'created'
		            WHEN r % 5 = 0 THEN 'status_changed'
		            WHEN r % 2 = 0 THEN 'task_completed' ELSE 'description_updated' END,
		       jsonb_build_object('note', repeat('x', 80)),
		       timestamptz '2026-01-01 00:00+00' + r * interval '1 day' + (i % 7) * interval '1 second'
		FROM generate_series(1, 1300) AS i, generate_series(1, 100) AS r
		ORDER BY 7`,
		`ANALYZE issue`,
		`ANALYZE activity_log`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v", err)
		}
	}

	source, err := os.ReadFile(filepath.Join("..", "..", "pkg", "db", "queries", "project.sql"))
	if err != nil {
		t.Fatal(err)
	}
	_, query, ok := strings.Cut(string(source), "-- name: ListProjectActivity :many\n")
	if !ok {
		t.Fatal("ListProjectActivity query missing")
	}
	query, _, ok = strings.Cut(query, ";")
	if !ok {
		t.Fatal("ListProjectActivity query terminator missing")
	}
	firstPage := strings.NewReplacer(
		"sqlc.arg('before_at')", "'infinity'",
		"sqlc.arg('before_id')", "md5('project')",
		"sqlc.arg('row_limit')", "31",
		"sqlc.arg('workspace_id')", "md5('ws')",
		"sqlc.arg('project_id')", "md5('project')",
	).Replace(query)
	// About twenty pages in, on a timestamp some forty project issues share.
	deepPage := strings.NewReplacer(
		"sqlc.arg('before_at')", "'2026-04-01 00:00:03+00'",
		"sqlc.arg('before_id')", "md5('row-3-90')",
		"sqlc.arg('row_limit')", "31",
		"sqlc.arg('workspace_id')", "md5('ws')",
		"sqlc.arg('project_id')", "md5('project')",
	).Replace(query)
	generic := strings.NewReplacer(
		"sqlc.arg('before_at')", "$1",
		"sqlc.arg('before_id')", "$2",
		"sqlc.arg('row_limit')", "$3",
		"sqlc.arg('workspace_id')", "$4",
		"sqlc.arg('project_id')", "$5",
	).Replace(query)

	// The same page, read the obvious way: every feed row of the project's
	// issues, sorted.
	reference := func(beforeAt, beforeID string) string {
		return `SELECT a.id FROM activity_log a JOIN issue i ON i.id = a.issue_id
			WHERE i.workspace_id = md5('ws')::uuid AND i.project_id = md5('project')::uuid
			  AND a.action IN ('created', 'status_changed', 'assignee_changed', 'priority_changed',
			                   'start_date_changed', 'due_date_changed', 'title_changed', 'duplicate_marked')
			  AND (a.created_at, a.id) < (` + beforeAt + `::timestamptz, ` + beforeID + `::uuid)
			ORDER BY a.created_at DESC, a.id DESC LIMIT 31`
	}
	ids := func(q string) []string {
		t.Helper()
		rows, err := pool.Query(ctx, "SELECT id::text FROM ("+q+") AS q")
		if err != nil {
			t.Fatalf("run query: %v", err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				t.Fatal(err)
			}
			out = append(out, id)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	wantFirst := ids(reference("'infinity'", "md5('project')"))
	wantDeep := ids(reference("'2026-04-01 00:00:03+00'", "md5('row-3-90')"))
	if len(wantFirst) != 31 || len(wantDeep) != 31 || wantFirst[0] == wantDeep[0] {
		t.Fatalf("reference pages = %d and %d rows, want two different full pages", len(wantFirst), len(wantDeep))
	}
	assertPages := func(when string) {
		t.Helper()
		if got := ids(firstPage); strings.Join(got, ",") != strings.Join(wantFirst, ",") {
			t.Fatalf("first page %s = %v, want %v", when, got, wantFirst)
		}
		if got := ids(deepPage); strings.Join(got, ",") != strings.Join(wantDeep, ",") {
			t.Fatalf("deep page %s = %v, want %v", when, got, wantDeep)
		}
	}
	assertPages("before the index")

	const version = "983_activity_log_project_feed_idx"
	const indexName = "idx_activity_log_project_feed"
	options := runOptions{
		Direction:             "up",
		Files:                 realMigrationFiles(t, []string{version}, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("apply project feed index migration: %v", err)
	}
	assertIndexValidity(t, pool, schema, indexName, true)
	// Index-only scans need the visibility map, as autovacuum keeps it on
	// the append-mostly activity log.
	if _, err := pool.Exec(ctx, "VACUUM ANALYZE activity_log"); err != nil {
		t.Fatal(err)
	}
	assertPages("after the index")

	for name, plan := range map[string]string{
		"first page":   explainAnalyze(t, ctx, pool, firstPage),
		"deep page":    explainAnalyze(t, ctx, pool, deepPage),
		"generic plan": explainGeneric(t, ctx, pool, generic),
	} {
		if !strings.Contains(plan, "Index Only Scan using "+indexName) {
			t.Errorf("%s must pick the page from %s alone:\n%s", name, indexName, plan)
		}
		if strings.Contains(plan, "idx_activity_log_issue_keyset") {
			t.Errorf("%s must not read the project's activity through the keyset index:\n%s", name, plan)
		}
	}

	options.Direction = "down"
	options.Files = realMigrationFiles(t, []string{version}, "down")
	options.Hooks = hooksForDirection("down")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("roll back project feed index migration: %v", err)
	}
	assertIndexExists(t, pool, schema, indexName, false)
	assertMigrationVersionRecorded(t, ctx, pool, schema, version, false)

	options.Direction = "up"
	options.Files = realMigrationFiles(t, []string{version}, "up")
	options.Hooks = hooksForDirection("up")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("reapply project feed index migration: %v", err)
	}
	assertIndexValidity(t, pool, schema, indexName, true)
}
