package main

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// MUL-11360: ListTaskUsageByIDs and ListIssueTaskUsage read every matching
// task_usage row from the heap and sorted by model on top of the task_id
// index. Migration 838 adds a covering (task_id, model) index so both become
// index-only scans in their ORDER BY order. The fixture keeps the task_id
// index, as production has it when 838 lands, so the planner must prefer the
// new index over it. The test explains the real query text, bound and as the
// generic plan a cached prepared statement reuses, so a column added to either
// select list without extending the INCLUDE list fails here.
func TestTaskUsageCoveringIndexMigrationAndPlans(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	schema := createScratchSchema(t, ctx, adminPool, "migrate_task_usage_covering_")
	pool := openTestPoolWithSearchPath(t, schema)

	for _, statement := range []string{
		`CREATE TABLE agent_task_queue (id UUID PRIMARY KEY, issue_id UUID)`,
		`CREATE INDEX idx_agent_task_queue_issue_id ON agent_task_queue (issue_id)`,
		`CREATE TABLE task_usage (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			task_id UUID NOT NULL,
			provider TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL,
			input_tokens BIGINT NOT NULL DEFAULT 0,
			output_tokens BIGINT NOT NULL DEFAULT 0,
			cache_read_tokens BIGINT NOT NULL DEFAULT 0,
			cache_write_tokens BIGINT NOT NULL DEFAULT 0,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			updated_at TIMESTAMPTZ DEFAULT now(),
			cost_usd_ticks BIGINT,
			credits_micros BIGINT,
			UNIQUE (task_id, provider, model)
		)`,
		`CREATE INDEX idx_task_usage_task_id ON task_usage (task_id)`,
		// 20,000 tasks on 1,000 issues, three models per task. Rows land in
		// report order, so one issue's runs are spread over the heap.
		`INSERT INTO agent_task_queue (id, issue_id)
		SELECT md5('task-' || i)::uuid, md5('issue-' || i % 1000)::uuid
		FROM generate_series(1, 20000) AS i`,
		`INSERT INTO task_usage (task_id, provider, model, input_tokens, output_tokens,
		                         cache_read_tokens, cache_write_tokens, cost_usd_ticks, credits_micros)
		SELECT md5('task-' || i)::uuid, 'provider-' || m % 2, 'model-' || (3 - m),
		       i * 10 + m, i + m, i, m, CASE WHEN m = 1 THEN i END, NULL
		FROM generate_series(1, 20000) AS i, generate_series(0, 2) AS m
		ORDER BY i, m`,
		`VACUUM ANALYZE agent_task_queue`,
		`VACUUM ANALYZE task_usage`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v", err)
		}
	}

	source, err := os.ReadFile(filepath.Join("..", "..", "pkg", "db", "queries", "task_usage.sql"))
	if err != nil {
		t.Fatal(err)
	}
	readQuery := func(name string) string {
		t.Helper()
		_, query, ok := strings.Cut(string(source), "-- name: "+name+" :many\n")
		if !ok {
			t.Fatalf("%s query missing", name)
		}
		// The doc comment above the statement may itself contain ';'.
		var statement []string
		for _, line := range strings.Split(query, "\n") {
			if !strings.HasPrefix(line, "--") {
				statement = append(statement, line)
			}
		}
		query, _, ok = strings.Cut(strings.Join(statement, "\n"), ";")
		if !ok {
			t.Fatalf("%s query terminator missing", name)
		}
		return query
	}
	byIDs := readQuery("ListTaskUsageByIDs")
	byIssue := readQuery("ListIssueTaskUsage")

	// One page of run history: 50 tasks taken across the whole table.
	var taskIDs string
	if err := pool.QueryRow(ctx,
		`SELECT array_agg(md5('task-' || i)::uuid)::text FROM generate_series(400, 20000, 400) AS i`,
	).Scan(&taskIDs); err != nil {
		t.Fatal(err)
	}
	queries := []struct {
		name     string
		bound    string
		generic  string
		wantRows int
	}{
		{
			name:     "ListTaskUsageByIDs",
			bound:    strings.ReplaceAll(byIDs, "sqlc.arg(task_ids)", "'"+taskIDs+"'"),
			generic:  strings.ReplaceAll(byIDs, "sqlc.arg(task_ids)", "$1"),
			wantRows: 50 * 3,
		},
		{
			name:     "ListIssueTaskUsage",
			bound:    strings.ReplaceAll(byIssue, "$1", "md5('issue-7')::uuid"),
			generic:  byIssue,
			wantRows: 20 * 3,
		},
	}
	before := make([][]string, len(queries))
	for i, q := range queries {
		before[i] = queryRowsAsText(t, ctx, pool, q.bound)
		if len(before[i]) != q.wantRows {
			t.Fatalf("%s rows before migration = %d, want %d", q.name, len(before[i]), q.wantRows)
		}
	}

	const version = "838_task_usage_task_covering_idx"
	const coveringIndex = "idx_task_usage_task_covering"
	options := runOptions{
		Direction:             "up",
		Files:                 realMigrationFiles(t, []string{version}, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("apply task_usage covering index migration: %v", err)
	}
	assertIndexValidity(t, pool, schema, coveringIndex, true)
	if _, err := pool.Exec(ctx, "ANALYZE task_usage"); err != nil {
		t.Fatal(err)
	}
	waitAllVisible(t, ctx, pool, "task_usage")

	for i, q := range queries {
		if got := queryRowsAsText(t, ctx, pool, q.bound); !slices.Equal(got, before[i]) {
			t.Fatalf("%s rows changed after migration:\nbefore %v\nafter  %v", q.name, before[i], got)
		}
		plan := explainAnalyze(t, ctx, pool, q.bound)
		if !strings.Contains(plan, "Index Only Scan using "+coveringIndex) || !strings.Contains(plan, "Heap Fetches: 0") {
			t.Fatalf("%s must read task_usage index-only through %s:\n%s", q.name, coveringIndex, plan)
		}
		genericPlan := explainGeneric(t, ctx, pool, q.generic)
		if !strings.Contains(genericPlan, "Index Only Scan using "+coveringIndex) {
			t.Fatalf("%s generic plan must read task_usage index-only through %s:\n%s", q.name, coveringIndex, genericPlan)
		}
		// ListTaskUsageByIDs reads one table, so the index order is its
		// ORDER BY and no sort is left.
		if q.name == "ListTaskUsageByIDs" && (strings.Contains(plan, "Sort") || strings.Contains(genericPlan, "Sort")) {
			t.Fatalf("%s must not sort:\n%s\n\ngeneric:\n%s", q.name, plan, genericPlan)
		}
	}

	options.Direction = "down"
	options.Files = realMigrationFiles(t, []string{version}, "down")
	options.Hooks = hooksForDirection("down")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("roll back task_usage covering index migration: %v", err)
	}
	assertIndexExists(t, pool, schema, coveringIndex, false)
	assertMigrationVersionRecorded(t, ctx, pool, schema, version, false)
}

func queryRowsAsText(t *testing.T, ctx context.Context, pool *pgxpool.Pool, query string) []string {
	t.Helper()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	rows, err := pool.Query(ctx, query)
	if err != nil {
		t.Fatalf("run query: %v", err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		values, err := rows.Values()
		if err != nil {
			t.Fatalf("read row: %v", err)
		}
		out = append(out, fmt.Sprint(values...))
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read rows: %v", err)
	}
	return out
}

// waitAllVisible repeats VACUUM until every page of table is all-visible, which
// an index-only scan with no heap fetches needs. VACUUM cannot mark the rows
// visible while another session in the database holds an older snapshot, as a
// background job on a shared test server can, so the fixture's own VACUUM may
// leave them unmarked for a moment.
func waitAllVisible(t *testing.T, ctx context.Context, pool *pgxpool.Pool, table string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		if _, err := pool.Exec(ctx, "VACUUM "+table); err != nil {
			t.Fatal(err)
		}
		var pages, visible int64
		if err := pool.QueryRow(ctx,
			`SELECT relpages, relallvisible FROM pg_class WHERE oid = $1::regclass`, table,
		).Scan(&pages, &visible); err != nil {
			t.Fatal(err)
		}
		if visible >= pages {
			return
		}
		if time.Now().After(deadline) {
			rows, err := pool.Query(ctx, `SELECT pid, coalesce(application_name, ''), coalesce(state, ''),
				coalesce(backend_xmin::text, ''), left(coalesce(query, ''), 120)
				FROM pg_stat_activity WHERE backend_xmin IS NOT NULL AND pid <> pg_backend_pid()`)
			var holders []string
			if err == nil {
				for rows.Next() {
					var pid int64
					var app, state, xmin, query string
					if rows.Scan(&pid, &app, &state, &xmin, &query) == nil {
						holders = append(holders, fmt.Sprintf("pid=%d app=%q state=%q xmin=%s query=%q", pid, app, state, xmin, query))
					}
				}
				rows.Close()
			}
			t.Fatalf("%s: %d of %d pages all-visible after VACUUM; snapshot holders: %v", table, visible, pages, holders)
		}
		time.Sleep(200 * time.Millisecond)
	}
}
