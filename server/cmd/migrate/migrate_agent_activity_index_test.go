package main

import (
	"math/rand/v2"
	"strings"
	"testing"
)

// MUL-11445: the Agents list reads 30 days of task history per workspace
// (GetWorkspaceAgentActivity30d, GetWorkspaceAgentRunCounts), but both
// queries went through idx_agent_task_queue_agent (agent_id, status) and
// filtered the window on the heap, reading every agent's entire history.
// The test runs the real query text, bound and as the generic plan a cached
// prepared statement reuses, against a workspace whose history is mostly
// older than the window, and checks that both read the window from an index
// alone and that the activity buckets do not change.
func TestAgentActivityWindowIndexes(t *testing.T) {
	ctx := t.Context()
	schema := createScratchSchema(t, ctx, openTestPool(t), "migrate_agent_activity_")
	pool := openTestPoolWithSearchPath(t, schema)

	// The per-agent indexes these queries could pick before this change, with
	// their production definitions. 20 agents with 2,000 tasks each over 540
	// days, a wide payload, and a few in-flight rows without completed_at.
	for _, stmt := range []string{
		`CREATE TABLE agent (id uuid PRIMARY KEY, workspace_id uuid NOT NULL)`,
		`CREATE INDEX idx_agent_workspace_id_keyset ON agent (workspace_id, id)`,
		`CREATE TABLE agent_task_queue (
			id uuid PRIMARY KEY DEFAULT gen_random_uuid(), agent_id uuid NOT NULL, status text NOT NULL,
			created_at timestamptz NOT NULL, started_at timestamptz, completed_at timestamptz,
			escalation_for_task_id uuid, result text)`,
		`CREATE INDEX idx_agent_task_queue_agent ON agent_task_queue (agent_id, status)`,
		`CREATE INDEX idx_agent_task_queue_agent_terminal_latest
			ON agent_task_queue (agent_id, completed_at DESC NULLS LAST, created_at DESC, id DESC)
			WHERE status IN ('completed', 'failed')`,
		`CREATE INDEX idx_agent_task_queue_history_page ON agent_task_queue (agent_id, created_at DESC, id DESC)
			WHERE NOT (escalation_for_task_id IS NOT NULL AND started_at IS NULL AND status IN ('deferred', 'cancelled'))`,
		`INSERT INTO agent SELECT md5('agent-' || a)::uuid, md5('workspace')::uuid FROM generate_series(1, 20) a`,
		`INSERT INTO agent SELECT md5('other-' || a)::uuid, md5('other')::uuid FROM generate_series(1, 20) a`,
		`INSERT INTO agent_task_queue (agent_id, status, created_at, started_at, completed_at, result)
		 SELECT md5(w || '-' || (1 + i % 20))::uuid, s, c, c + interval '5 seconds',
		        CASE WHEN s <> 'running' THEN c + interval '5 minutes' END, repeat('x', 400)
		 FROM generate_series(1, 40000) i, (VALUES ('agent'), ('other')) ws(w),
		      LATERAL (SELECT now() - (i * interval '1 day' * 540 / 40000) AS c,
		                      CASE WHEN i <= 10 THEN 'running' ELSE (ARRAY['completed', 'failed', 'cancelled'])[1 + i % 3] END AS s) t`,
		`VACUUM (ANALYZE) agent`,
		`VACUUM (ANALYZE) agent_task_queue`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatalf("fixture: %v\n%s", err, stmt)
		}
	}
	waitAllVisible(t, ctx, pool, "agent_task_queue")

	activity := readNamedQuery(t, "agent.sql", "GetWorkspaceAgentActivity30d :many")
	runCounts := readNamedQuery(t, "agent.sql", "GetWorkspaceAgentRunCounts :many")
	bind := func(query string) string { return strings.ReplaceAll(query, "$1", "md5('workspace')::uuid") }
	fingerprint := func(query string) string {
		t.Helper()
		var rows int
		var digest string
		if err := pool.QueryRow(ctx, `SELECT count(*), md5(coalesce(string_agg(r::text, ',' ORDER BY r::text), ''))
			FROM (`+bind(query)+`) r`).Scan(&rows, &digest); err != nil {
			t.Fatal(err)
		}
		if rows == 0 {
			t.Fatalf("query returned no rows:\n%s", query)
		}
		return digest
	}
	before := fingerprint(activity)

	// The run count must already be an index-only count of the window: its
	// visibility predicate is what lets the history index apply.
	for _, plan := range []string{explainAnalyze(t, ctx, pool, bind(runCounts)), explainGeneric(t, ctx, pool, runCounts)} {
		if !strings.Contains(plan, "Index Only Scan using idx_agent_task_queue_history_page") ||
			!strings.Contains(plan, "created_at > (now() - '30 days'::interval)") {
			t.Fatalf("run counts must count the window from the history index:\n%s", plan)
		}
	}

	const version = "982_agent_task_queue_agent_completed_activity_idx"
	const index = "idx_agent_task_queue_agent_completed_activity"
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
	}
	migrate("up")
	assertIndexValidity(t, pool, schema, index, true)
	if _, err := pool.Exec(ctx, `VACUUM (ANALYZE) agent_task_queue`); err != nil {
		t.Fatal(err)
	}
	for _, plan := range []string{explainAnalyze(t, ctx, pool, bind(activity)), explainGeneric(t, ctx, pool, activity)} {
		if !strings.Contains(plan, "Index Only Scan using "+index) ||
			!strings.Contains(plan, "completed_at > (now() - '30 days'::interval)") ||
			strings.Contains(plan, "Rows Removed by Filter") {
			t.Fatalf("activity must read only the window from the covering index:\n%s", plan)
		}
	}
	if after := fingerprint(activity); after != before {
		t.Fatalf("activity buckets changed with the index: %s, want %s", after, before)
	}

	migrate("down")
	assertIndexExists(t, pool, schema, index, false)
}
