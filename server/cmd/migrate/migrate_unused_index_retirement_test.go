package main

import (
	"context"
	"math/rand/v2"
	"testing"
	"time"
)

// MUL-11568: migrations 897–900 drop four indexes built for reads that no
// longer exist or were never written. The reads that do touch these tables
// must keep planning on the index that already serves them, and rollback must
// rebuild valid copies.
func TestUnusedIndexRetirement(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	schema := createScratchSchema(t, ctx, adminPool, "migrate_unused_idx_")
	pool := openTestPoolWithSearchPath(t, schema)

	for _, statement := range []string{
		`CREATE TABLE task_usage_hourly (
			bucket_hour TIMESTAMPTZ NOT NULL,
			workspace_id UUID NOT NULL,
			runtime_id UUID NOT NULL,
			agent_id UUID NOT NULL,
			project_id UUID,
			squad_id UUID,
			provider TEXT NOT NULL,
			model TEXT NOT NULL,
			input_tokens BIGINT NOT NULL DEFAULT 0,
			task_count INT NOT NULL DEFAULT 0
		)`,
		`CREATE UNIQUE INDEX uq_task_usage_hourly_squad_key_idx
			ON task_usage_hourly (bucket_hour, workspace_id, runtime_id, agent_id, project_id, squad_id, provider, model)
			NULLS NOT DISTINCT`,
		`CREATE INDEX idx_task_usage_hourly_workspace_time
			ON task_usage_hourly (workspace_id, bucket_hour DESC)`,
		`CREATE INDEX idx_task_usage_hourly_workspace_agent_time
			ON task_usage_hourly (workspace_id, agent_id, bucket_hour DESC)`,
		`INSERT INTO task_usage_hourly (bucket_hour, workspace_id, runtime_id, agent_id, provider, model, input_tokens, task_count)
		SELECT date_trunc('hour', now()) - make_interval(hours => h),
		       md5('ws-' || w)::uuid, md5('rt-' || w)::uuid, md5('agent-' || w || '-' || a)::uuid,
		       'anthropic', 'model', h, 1
		FROM generate_series(1, 50) AS w, generate_series(1, 4) AS a, generate_series(0, 24 * 30 - 1) AS h`,
		`ANALYZE task_usage_hourly`,

		`CREATE TABLE issue (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID NOT NULL,
			first_executed_at TIMESTAMPTZ
		)`,
		`CREATE INDEX idx_issue_first_executed_at
			ON issue (workspace_id, first_executed_at)
			WHERE first_executed_at IS NOT NULL`,

		`CREATE TABLE autopilot_run (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			autopilot_id UUID NOT NULL,
			issue_id UUID,
			status TEXT NOT NULL
		)`,
		`CREATE INDEX idx_autopilot_run_issue ON autopilot_run (issue_id) WHERE issue_id IS NOT NULL`,
		`CREATE INDEX idx_autopilot_run_status
			ON autopilot_run (autopilot_id, status)
			WHERE status IN ('issue_created', 'running')`,
		`INSERT INTO autopilot_run (autopilot_id, issue_id, status)
		SELECT md5('autopilot-' || (i % 100))::uuid, md5('issue-' || i)::uuid,
		       CASE WHEN i % 10 = 0 THEN 'running' ELSE 'completed' END
		FROM generate_series(1, 20000) AS i`,
		`ANALYZE autopilot_run`,

		`CREATE TABLE sys_cron_executions (
			id BIGSERIAL PRIMARY KEY,
			job_name TEXT NOT NULL,
			scope_kind TEXT NOT NULL,
			scope_id TEXT NOT NULL,
			plan_time TIMESTAMPTZ NOT NULL,
			status TEXT NOT NULL,
			attempt INT NOT NULL DEFAULT 1,
			max_attempts INT NOT NULL DEFAULT 3,
			next_retry_at TIMESTAMPTZ,
			stale_after TIMESTAMPTZ,
			CONSTRAINT uq_sys_cron_execution UNIQUE (job_name, scope_kind, scope_id, plan_time)
		)`,
		`CREATE INDEX idx_sys_cron_exec_failed_recent
			ON sys_cron_executions (job_name, plan_time DESC)
			WHERE status = 'FAILED'`,
		`INSERT INTO sys_cron_executions (job_name, scope_kind, scope_id, plan_time, status)
		SELECT 'job-' || (i % 20), 'global', 'global', now() - make_interval(mins => i),
		       CASE WHEN i % 50 = 0 THEN 'FAILED' ELSE 'SUCCESS' END
		FROM generate_series(1, 20000) AS i`,
		`ANALYZE sys_cron_executions`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v", err)
		}
	}

	versions := []string{
		"897_drop_task_usage_hourly_workspace_agent_time_index",
		"898_drop_issue_first_executed_at_index",
		"899_drop_autopilot_run_status_index",
		"900_drop_sys_cron_exec_failed_recent_index",
	}
	indexes := []string{
		"idx_task_usage_hourly_workspace_agent_time",
		"idx_issue_first_executed_at",
		"idx_autopilot_run_status",
		"idx_sys_cron_exec_failed_recent",
	}
	options := runOptions{
		Direction:             "up",
		Files:                 realMigrationFiles(t, versions, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("drop unused indexes: %v", err)
	}
	for _, index := range indexes {
		assertIndexExists(t, pool, schema, index, false)
	}

	// ListDashboardUsageByAgent filters on (workspace_id, bucket_hour) and only
	// groups by agent_id.
	assertPlanUsesIndex(t, pool,
		`SELECT agent_id, LOWER(provider), model, SUM(input_tokens), SUM(task_count)
		 FROM task_usage_hourly
		 WHERE workspace_id = md5('ws-7')::uuid
		   AND bucket_hour >= now() - interval '7 days'
		 GROUP BY agent_id, LOWER(provider), model`,
		"idx_task_usage_hourly_workspace_time",
	)
	// GetAutopilotRunByIssue / FailAutopilotRunsByIssue.
	assertPlanUsesIndex(t, pool,
		`SELECT * FROM autopilot_run
		 WHERE issue_id = md5('issue-10')::uuid AND status IN ('issue_created', 'running')
		 LIMIT 1`,
		"idx_autopilot_run_issue",
	)
	// The scheduler's retry-after-FAILED claim in tryClaim.
	assertPlanUsesIndex(t, pool,
		`SELECT id FROM sys_cron_executions
		 WHERE job_name = 'job-3' AND scope_kind = 'global' AND scope_id = 'global'
		   AND plan_time = now() AND attempt < max_attempts
		   AND ((status = 'FAILED' AND COALESCE(next_retry_at, now()) <= now())
		        OR (status = 'RUNNING' AND stale_after < now()))`,
		"uq_sys_cron_execution",
	)

	reversed := make([]string, 0, len(versions))
	for i := len(versions) - 1; i >= 0; i-- {
		reversed = append(reversed, versions[i])
	}
	options.Direction = "down"
	options.Files = realMigrationFiles(t, reversed, "down")
	options.Hooks = hooksForDirection("down")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("roll back unused index drops: %v", err)
	}
	for _, index := range indexes {
		assertIndexValidity(t, pool, schema, index, true)
	}
	for _, version := range versions {
		assertMigrationVersionRecorded(t, ctx, pool, schema, version, false)
	}
}
