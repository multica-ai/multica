package main

import (
	"context"
	"math/rand/v2"
	"testing"
	"time"
)

// MUL-11360: idx_task_usage_task_id is a strict prefix of the task_usage unique
// key. Migration 862 drops it; task_id lookups must keep an index through the
// unique key, and rollback must rebuild a valid copy.
func TestTaskUsageTaskIDIndexRetirement(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	schema := createScratchSchema(t, ctx, adminPool, "migrate_task_usage_task_id_")
	pool := openTestPoolWithSearchPath(t, schema)

	for _, statement := range []string{
		`CREATE TABLE task_usage (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			task_id UUID NOT NULL,
			provider TEXT NOT NULL DEFAULT '',
			model TEXT NOT NULL,
			input_tokens BIGINT NOT NULL DEFAULT 0,
			UNIQUE (task_id, provider, model)
		)`,
		`CREATE INDEX idx_task_usage_task_id ON task_usage (task_id)`,
		`INSERT INTO task_usage (task_id, provider, model, input_tokens)
		SELECT md5('task-' || i)::uuid, 'provider', 'model-' || m, i
		FROM generate_series(1, 20000) AS i, generate_series(1, 2) AS m`,
		`ANALYZE task_usage`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v", err)
		}
	}

	const version = "862_drop_redundant_task_usage_task_id_index"
	const index = "idx_task_usage_task_id"
	options := runOptions{
		Direction:             "up",
		Files:                 realMigrationFiles(t, []string{version}, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("drop task_usage task_id index: %v", err)
	}
	assertIndexExists(t, pool, schema, index, false)
	assertIndexValidity(t, pool, schema, "task_usage_task_id_provider_model_key", true)
	assertPlanUsesIndex(t, pool,
		`SELECT * FROM task_usage WHERE task_id = md5('task-42')::uuid ORDER BY model`,
		"task_usage_task_id_provider_model_key",
	)
	assertPlanUsesIndex(t, pool,
		`SELECT task_id, model FROM task_usage
		 WHERE task_id = ANY(ARRAY[md5('task-1')::uuid, md5('task-2')::uuid])`,
		"task_usage_task_id_provider_model_key",
	)

	options.Direction = "down"
	options.Files = realMigrationFiles(t, []string{version}, "down")
	options.Hooks = hooksForDirection("down")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("roll back task_usage task_id index drop: %v", err)
	}
	assertIndexValidity(t, pool, schema, index, true)
	assertMigrationVersionRecorded(t, ctx, pool, schema, version, false)
}
