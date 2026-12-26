package main

import (
	"context"
	"math/rand/v2"
	"strings"
	"testing"
	"time"
)

// MUL-11566: migrations 901–903 drop three agent_task_queue indexes that no
// query enters through. The two lookups that filter on their columns must stay
// on an index, and rollback must rebuild each one valid with its original
// definition.
func TestAgentTaskQueueUnusedIndexRetirement(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	schema := createScratchSchema(t, ctx, adminPool, "migrate_atq_unused_idx_")
	pool := openTestPoolWithSearchPath(t, schema)

	for _, statement := range []string{
		`CREATE TABLE agent_task_queue (
			id UUID PRIMARY KEY,
			agent_id UUID NOT NULL,
			issue_id UUID,
			status TEXT NOT NULL,
			context JSONB,
			originator_user_id UUID,
			escalation_for_task_id UUID,
			created_at TIMESTAMPTZ NOT NULL
		)`,
		`CREATE INDEX idx_agent_task_queue_agent ON agent_task_queue (agent_id, status)`,
		`CREATE INDEX agent_task_wakeup_lookup_idx ON agent_task_queue ((context->>'wakeup_id'), created_at DESC)
			WHERE context->>'wakeup_id' IS NOT NULL`,
		`CREATE INDEX agent_task_queue_originator_user_id_idx ON agent_task_queue (originator_user_id)
			WHERE originator_user_id IS NOT NULL`,
		`CREATE INDEX idx_agent_task_queue_escalation_for ON agent_task_queue (escalation_for_task_id)
			WHERE escalation_for_task_id IS NOT NULL`,
		`CREATE INDEX agent_task_wakeup_terminal_idx ON agent_task_queue ((context->>'wakeup_id'), created_at DESC, id DESC)
			WHERE context->>'wakeup_id' IS NOT NULL
			  AND status NOT IN ('queued','deferred','dispatched','running','waiting_local_directory')`,
		// Every fourth task belongs to one of 400 wakeup rules, each rule
		// on its own issue; most tasks are finished, a few are still live.
		`INSERT INTO agent_task_queue (id, agent_id, issue_id, status, context, originator_user_id, escalation_for_task_id, created_at)
		SELECT md5('task-' || i)::uuid,
			md5('agent-' || (i % 200))::uuid,
			md5('issue-' || CASE WHEN i % 4 = 0 THEN (i / 4) % 400 ELSE 1000 + i % 3000 END)::uuid,
			CASE WHEN i % 50 = 0 THEN 'queued' WHEN i % 50 = 1 THEN 'running' ELSE 'completed' END,
			CASE WHEN i % 4 = 0 THEN jsonb_build_object('wakeup_id', md5('wakeup-' || (i / 4) % 400)::uuid::text) ELSE '{}'::jsonb END,
			CASE WHEN i % 2 = 0 THEN md5('user-' || (i % 50))::uuid END,
			CASE WHEN i % 100 = 3 THEN md5('task-' || (i - 1))::uuid END,
			now() - (i || ' seconds')::interval
		FROM generate_series(1, 40000) AS i`,
		`ANALYZE agent_task_queue`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v", err)
		}
	}

	versions := []string{
		"901_drop_agent_task_queue_originator_user_id_index",
		"902_drop_agent_task_queue_escalation_for_index",
		"903_drop_agent_task_wakeup_terminal_index",
	}
	indexes := []string{
		"agent_task_queue_originator_user_id_idx",
		"idx_agent_task_queue_escalation_for",
		"agent_task_wakeup_terminal_idx",
	}
	options := runOptions{
		Direction:             "up",
		Files:                 realMigrationFiles(t, versions, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("drop unused agent_task_queue indexes: %v", err)
	}
	for _, index := range indexes {
		assertIndexExists(t, pool, schema, index, false)
	}

	// ListWorkspaceWakeups: the latest finished run of a rule.
	assertPlanUsesIndex(t, pool,
		`SELECT t.id FROM agent_task_queue t
		 WHERE t.context->>'wakeup_id' = md5('wakeup-7')::uuid::text
		   AND t.issue_id = md5('issue-7')::uuid
		   AND t.status NOT IN ('queued','deferred','dispatched','running','waiting_local_directory')
		 ORDER BY t.created_at DESC, t.id DESC LIMIT 1`,
		"agent_task_wakeup_lookup_idx",
	)
	// ListAgentsWithActiveTasksForOriginator.
	assertPlanUsesIndex(t, pool,
		`SELECT DISTINCT agent_id FROM agent_task_queue
		 WHERE agent_id = ANY(ARRAY[md5('agent-2')::uuid, md5('agent-4')::uuid])
		   AND originator_user_id = md5('user-2')::uuid
		   AND status IN ('queued', 'dispatched', 'running')`,
		"idx_agent_task_queue_agent",
	)

	reversed := []string{versions[2], versions[1], versions[0]}
	options.Direction = "down"
	options.Files = realMigrationFiles(t, reversed, "down")
	options.Hooks = hooksForDirection("down")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("roll back unused agent_task_queue index drops: %v", err)
	}
	for _, index := range indexes {
		assertIndexValidity(t, pool, schema, index, true)
	}
	for _, version := range versions {
		assertMigrationVersionRecorded(t, ctx, pool, schema, version, false)
	}

	var terminalDefinition string
	if err := pool.QueryRow(ctx,
		`SELECT pg_get_indexdef(to_regclass('agent_task_wakeup_terminal_idx'))`,
	).Scan(&terminalDefinition); err != nil {
		t.Fatalf("read restored terminal index definition: %v", err)
	}
	for _, want := range []string{"created_at DESC, id DESC", "IS NOT NULL", "<> ALL"} {
		if !strings.Contains(terminalDefinition, want) {
			t.Fatalf("restored terminal index lost %q: %s", want, terminalDefinition)
		}
	}
}
