package main

import (
	"context"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// MUL-11271: project progress reads the status changes of every issue in a
// project since the history window start. The keyset index has no action
// column, so the whole activity of each issue in the window was fetched and
// filtered. The test explains the real query text, both with the values bound
// and as the generic plan a cached prepared statement reuses, so a predicate
// drift between the query and the partial index fails.
func TestActivityLogStatusChangedIndexMigrationAndPlans(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	schema := createScratchSchema(t, ctx, adminPool, "migrate_activity_status_changed_")
	pool := openTestPoolWithSearchPath(t, schema)

	for _, statement := range []string{
		`CREATE TABLE activity_log (
			id UUID PRIMARY KEY, workspace_id UUID NOT NULL, issue_id UUID,
			actor_type TEXT, actor_id UUID, action TEXT NOT NULL,
			details JSONB NOT NULL DEFAULT '{}', created_at TIMESTAMPTZ NOT NULL
		)`,
		`CREATE INDEX idx_activity_log_issue_keyset ON activity_log (issue_id, created_at DESC, id DESC)`,
		// 300 project issues with 100 activity rows each, two days apart; every
		// 20th row is a status change. Plus 1,000 issues in other workspaces
		// with the same shape. Rows land in time order, like the real log.
		`INSERT INTO activity_log (id, workspace_id, issue_id, actor_type, action, details, created_at)
		SELECT md5('row-' || i || '-' || r)::uuid,
		       CASE WHEN i <= 300 THEN md5('project-ws')::uuid ELSE md5('ws-' || i % 50)::uuid END,
		       md5('issue-' || i)::uuid, 'member',
		       CASE WHEN r % 20 = 0 THEN 'status_changed'
		            WHEN r % 2 = 0 THEN 'task_completed' ELSE 'comment_added' END,
		       CASE WHEN r % 20 = 0 THEN jsonb_build_object('from', 'todo', 'to', 'done')
		            ELSE jsonb_build_object('note', repeat('x', 80)) END,
		       timestamptz '2026-01-01 00:00+00' + r * interval '2 days' + i * interval '1 second'
		FROM generate_series(1, 1300) AS i, generate_series(1, 100) AS r
		ORDER BY 7`,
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
	_, query, ok := strings.Cut(string(source), "-- name: ListIssueStatusChangesSince :many\n")
	if !ok {
		t.Fatal("ListIssueStatusChangesSince query missing")
	}
	query, _, ok = strings.Cut(query, ";")
	if !ok {
		t.Fatal("ListIssueStatusChangesSince query terminator missing")
	}
	// Bind the project's ids as a literal array, the way the handler sends
	// them, so the planner sees their number and values.
	var issueIDs string
	if err := pool.QueryRow(ctx,
		`SELECT array_agg(md5('issue-' || i)::uuid)::text FROM generate_series(1, 300) AS i`,
	).Scan(&issueIDs); err != nil {
		t.Fatal(err)
	}
	// The window starts 100 days in, so rows 50..100 of each project issue
	// are inside it: status changes at rows 60, 80 and 100.
	bound := strings.NewReplacer(
		"sqlc.arg('workspace_id')", "md5('project-ws')",
		"sqlc.arg('issue_ids')", "'"+issueIDs+"'",
		"sqlc.arg('since')", "'2026-04-11 00:00+00'",
	).Replace(query)
	generic := strings.NewReplacer(
		"sqlc.arg('workspace_id')", "$1",
		"sqlc.arg('issue_ids')", "$2",
		"sqlc.arg('since')", "$3",
	).Replace(query)
	const wantRows = 300 * 3

	countRows := func() int {
		var n int
		if err := pool.QueryRow(ctx, "SELECT count(*) FROM ("+bound+") AS q").Scan(&n); err != nil {
			t.Fatalf("run query: %v", err)
		}
		return n
	}
	if got := countRows(); got != wantRows {
		t.Fatalf("rows before index = %d, want %d", got, wantRows)
	}

	const version = "832_activity_log_status_changed_idx"
	const indexName = "idx_activity_log_status_changed"
	options := runOptions{
		Direction:             "up",
		Files:                 realMigrationFiles(t, []string{version}, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("apply status change index migration: %v", err)
	}
	assertIndexValidity(t, pool, schema, indexName, true)
	if _, err := pool.Exec(ctx, "ANALYZE activity_log"); err != nil {
		t.Fatal(err)
	}
	if got := countRows(); got != wantRows {
		t.Fatalf("rows after index = %d, want %d", got, wantRows)
	}
	plan := explainAnalyze(t, ctx, pool, bound)
	if !strings.Contains(plan, indexName) {
		t.Fatalf("query must read status changes through %s:\n%s", indexName, plan)
	}
	genericPlan := explainGeneric(t, ctx, pool, generic)
	if !strings.Contains(genericPlan, indexName) {
		t.Fatalf("generic plan must read status changes through %s:\n%s", indexName, genericPlan)
	}

	options.Direction = "down"
	options.Files = realMigrationFiles(t, []string{version}, "down")
	options.Hooks = hooksForDirection("down")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("roll back status change index migration: %v", err)
	}
	assertIndexExists(t, pool, schema, indexName, false)
	assertMigrationVersionRecorded(t, ctx, pool, schema, version, false)

	options.Direction = "up"
	options.Files = realMigrationFiles(t, []string{version}, "up")
	options.Hooks = hooksForDirection("up")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("reapply status change index migration: %v", err)
	}
	assertIndexValidity(t, pool, schema, indexName, true)
}

// explainGeneric sends the statement over the simple protocol: the $n
// placeholders stay unbound, as EXPLAIN (GENERIC_PLAN) expects.
func explainGeneric(t *testing.T, ctx context.Context, pool *pgxpool.Pool, query string) string {
	t.Helper()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	results, err := conn.Conn().PgConn().Exec(ctx, "EXPLAIN (GENERIC_PLAN, COSTS OFF) "+query).ReadAll()
	if err != nil {
		t.Fatalf("explain generic plan: %v", err)
	}
	var lines []string
	for _, row := range results[0].Rows {
		lines = append(lines, string(row[0]))
	}
	return strings.Join(lines, "\n")
}
