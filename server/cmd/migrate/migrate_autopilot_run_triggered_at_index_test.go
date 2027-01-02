package main

import (
	"math/rand/v2"
	"strings"
	"testing"
)

func TestAutopilotLatestRunIndex(t *testing.T) {
	ctx := t.Context()
	schema := createScratchSchema(t, ctx, openTestPool(t), "migrate_autopilot_latest_")
	pool := openTestPoolWithSearchPath(t, schema)

	// Keep the existing history index. The newest trigger deliberately has
	// the oldest creation time, and the last autopilot has never run.
	for _, stmt := range []string{
		`CREATE TABLE autopilot (id int PRIMARY KEY, workspace_id uuid, status text, created_at timestamptz, parent_issue_id uuid)`,
		`CREATE TABLE issue (id uuid PRIMARY KEY, workspace_id uuid, project_id uuid)`,
		`CREATE TABLE autopilot_trigger (autopilot_id int, enabled boolean, kind text, next_run_at timestamptz)`,
		`CREATE TABLE autopilot_run (autopilot_id int, status text, triggered_at timestamptz, created_at timestamptz)`,
		`CREATE INDEX idx_autopilot_run_autopilot ON autopilot_run (autopilot_id, created_at DESC)`,
		`INSERT INTO autopilot (id, workspace_id, status, created_at)
		 SELECT i, md5('workspace')::uuid, 'active', now() - i * interval '1 day'
		 FROM generate_series(1, 21) i`,
		`INSERT INTO autopilot_run
		 SELECT a, CASE WHEN i = 1 THEN 'failed' ELSE 'completed' END,
		        now() - i * interval '1 minute', now() - (1001 - i) * interval '1 minute'
		 FROM generate_series(1, 1000) i CROSS JOIN generate_series(1, 20) a`,
		`ANALYZE autopilot_run`,
		`ANALYZE autopilot`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	query := readNamedQuery(t, "autopilot.sql", "ListAutopilots :many")
	// Keep the production subqueries and replace only the sqlc directives.
	generic := strings.NewReplacer("sqlc.embed(a)", "a.id", "sqlc.narg('status')", "$2").Replace(query)
	bound := strings.NewReplacer("$1", "md5('workspace')::uuid", "$2", "NULL").Replace(generic)
	checkResults := func() {
		t.Helper()
		var failed, empty int
		if err := pool.QueryRow(ctx, `
			SELECT count(*) FILTER (WHERE id <= 20 AND last_run_status = 'failed'),
			       count(*) FILTER (WHERE id = 21 AND last_run_status = '')
			FROM (`+bound+`) AS listed`).Scan(&failed, &empty); err != nil {
			t.Fatal(err)
		}
		if failed != 20 || empty != 1 {
			t.Fatalf("got %d failed, %d never run, want 20 and 1", failed, empty)
		}
	}
	checkResults()

	const version = "847_autopilot_run_triggered_at_idx"
	const index = "idx_autopilot_run_triggered_at"
	key := int64(rand.Uint64()&0x7fffffffffffffff) | 1
	migrate := func(direction string) {
		t.Helper()
		if err := runMigrations(ctx, pool, runOptions{
			Direction:             direction,
			Files:                 realMigrationFiles(t, []string{version}, direction),
			SchemaMigrationsTable: schema + ".schema_migrations",
			AdvisoryLockKey:       key,
			Hooks:                 hooksForDirection(direction),
		}); err != nil {
			t.Fatal(err)
		}
		checkResults()
	}
	migrate("up")
	assertIndexValidity(t, pool, schema, index, true)
	for _, plan := range []string{explainAnalyze(t, ctx, pool, bound), explainGeneric(t, ctx, pool, generic)} {
		if !strings.Contains(plan, "Index Scan using "+index) || !strings.Contains(plan, "Index Cond: (autopilot_id = a.id)") {
			t.Fatalf("expected a latest-run index lookup per autopilot:\n%s", plan)
		}
	}

	migrate("down")
	assertIndexExists(t, pool, schema, index, false)
	assertIndexExists(t, pool, schema, "idx_autopilot_run_autopilot", true)
}
