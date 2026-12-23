package main

import (
	"context"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

// MUL-11992: three Qoder session cleanup statements read rows of every
// workspace to reach a few of their own. Workspace deletion scanned the whole
// outbox, saving a connection read every workspace's pending rows, and the
// supervisor read every live task on the platform for each session it checked.
// The test explains the statements with the values bound and as the generic
// plan a cached prepared statement reuses, so a predicate drift between a
// query and its index fails.
func TestQoderSessionCleanupLookupIndexesMigrationAndPlans(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	schema := createScratchSchema(t, ctx, adminPool, "migrate_qoder_cleanup_lookup_")
	pool := openTestPoolWithSearchPath(t, schema)

	for _, statement := range []string{
		// The two tables with the columns the statements read and the indexes
		// the planner could pick instead of the new ones.
		`CREATE TABLE qoder_session_cleanup (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(), workspace_id UUID NOT NULL,
			session_id TEXT NOT NULL, status TEXT NOT NULL, attempts INTEGER NOT NULL DEFAULT 0,
			next_attempt_at TIMESTAMPTZ NOT NULL DEFAULT now(), last_error_code TEXT NOT NULL DEFAULT '',
			updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`,
		`CREATE UNIQUE INDEX uq_qoder_session_cleanup_session ON qoder_session_cleanup (workspace_id, session_id)
			WHERE status IN ('pending', 'in_progress', 'done')`,
		`CREATE INDEX idx_qoder_session_cleanup_due ON qoder_session_cleanup (status, next_attempt_at)`,
		`CREATE TABLE agent_task_queue (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(), agent_id UUID NOT NULL,
			status TEXT NOT NULL, session_id TEXT
		)`,
		`CREATE INDEX idx_agent_task_queue_agent ON agent_task_queue (agent_id, status)`,
		// 100 workspaces with 300 rows each: mostly archived, a tenth failed or
		// skipped, and 20 pending, half of them waiting for credentials.
		`INSERT INTO qoder_session_cleanup (workspace_id, session_id, status, last_error_code)
		SELECT md5('ws-' || w)::uuid, 'sess-' || w || '-' || r,
		       CASE WHEN r <= 20 THEN 'pending' WHEN r <= 35 THEN 'failed' WHEN r <= 50 THEN 'skipped' ELSE 'done' END,
		       CASE WHEN r <= 5 THEN 'needs_reauth' WHEN r <= 10 THEN 'connection_missing'
		            WHEN r <= 20 THEN 'rate_limited' ELSE '' END
		FROM generate_series(1, 100) AS w, generate_series(1, 300) AS r`,
		// 40,000 tasks, one in ten live. Queued tasks have no session yet.
		`INSERT INTO agent_task_queue (agent_id, status, session_id)
		SELECT md5('agent-' || i % 200)::uuid,
		       CASE WHEN i % 10 <> 0 THEN 'completed'
		            ELSE (ARRAY['queued', 'dispatched', 'running', 'waiting_local_directory', 'deferred'])[i / 10 % 5 + 1] END,
		       CASE WHEN i % 50 <> 0 THEN 'sess-' || i END
		FROM generate_series(1, 40000) AS i`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v\n%s", err, statement)
		}
	}

	versions := []string{
		"989_qoder_session_cleanup_workspace_idx",
		"990_agent_task_queue_active_session_idx",
	}
	const workspaceIndex = "idx_qoder_session_cleanup_workspace"
	const sessionIndex = "idx_agent_task_queue_active_session"
	indexes := []string{workspaceIndex, sessionIndex}
	options := runOptions{
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
	}
	migrate := func(direction string, versions []string) {
		t.Helper()
		options.Direction = direction
		options.Files = realMigrationFiles(t, versions, direction)
		options.Hooks = hooksForDirection(direction)
		if err := runMigrations(ctx, pool, options); err != nil {
			t.Fatalf("migrate %s Qoder cleanup lookup indexes: %v", direction, err)
		}
	}
	migrate("up", versions)
	for _, index := range indexes {
		assertIndexValidity(t, pool, schema, index, true)
	}
	if _, err := pool.Exec(ctx, `ANALYZE qoder_session_cleanup, agent_task_queue`); err != nil {
		t.Fatal(err)
	}

	// Workspace deletion runs this statement inline (deleteWorkspaceDataTimed).
	const deleteQuery = `DELETE FROM qoder_session_cleanup WHERE workspace_id=$1`
	resumeQuery := readNamedQuery(t, "qoder_session_cleanup.sql", "ResumeQoderSessionCleanup :exec")
	activeQuery := readNamedQuery(t, "qoder_session_cleanup.sql", "QoderSessionHasActiveTask :one")
	for _, statement := range []struct{ name, query, value, index, cond string }{
		{"workspace delete", deleteQuery, "md5('ws-7')::uuid", workspaceIndex, "Index Cond: (workspace_id = "},
		{"connection save", resumeQuery, "md5('ws-7')::uuid", workspaceIndex, "(last_error_code = ANY ("},
		{"active session check", activeQuery, "'sess-20'", sessionIndex, "Index Cond: (session_id = "},
	} {
		for kind, plan := range map[string]string{
			"bound":   explainPlan(t, ctx, pool, strings.ReplaceAll(statement.query, "$1", statement.value)),
			"generic": explainGeneric(t, ctx, pool, statement.query),
		} {
			// The key must be an index condition: a filter would still read
			// the other workspaces' rows.
			if !strings.Contains(plan, statement.index) || !strings.Contains(plan, statement.cond) ||
				strings.Contains(plan, "Filter:") || strings.Contains(plan, "Seq Scan") {
				t.Errorf("%s (%s plan) must reach its rows through %s:\n%s", statement.name, kind, statement.index, plan)
			}
		}
	}

	migrate("down", reversed(versions))
	for i, index := range indexes {
		assertIndexExists(t, pool, schema, index, false)
		assertMigrationVersionRecorded(t, ctx, pool, schema, versions[i], false)
	}
	migrate("up", versions)
	for _, index := range indexes {
		assertIndexValidity(t, pool, schema, index, true)
	}
}
