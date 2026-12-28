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

func TestTaskMessagePageIndexMigrationAndPlans(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	schema := createScratchSchema(t, ctx, adminPool, "migrate_task_message_page_")
	pool := openTestPoolWithSearchPath(t, schema)
	for _, statement := range []string{
		`CREATE TABLE task_message (
			id UUID PRIMARY KEY,
			task_id UUID NOT NULL,
			seq INTEGER NOT NULL,
			type TEXT NOT NULL,
			tool TEXT,
			content TEXT,
			input JSONB,
			output TEXT,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			output_truncated BOOLEAN,
			call_id TEXT
		)`,
		`CREATE INDEX idx_task_message_task_id_seq ON task_message (task_id, seq)`,
		`INSERT INTO task_message (id, task_id, seq, type, output)
		SELECT md5('message-' || n)::uuid, md5('task')::uuid, n, 'tool_result', repeat('x', 128)
		FROM generate_series(1, 2000) AS n`,
		`ANALYZE task_message`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v", err)
		}
	}

	source, err := os.ReadFile(filepath.Join("..", "..", "pkg", "db", "queries", "task_message.sql"))
	if err != nil {
		t.Fatal(err)
	}
	readQuery := func(name string) string {
		t.Helper()
		_, query, ok := strings.Cut(string(source), "-- name: "+name+" :many\n")
		if !ok {
			t.Fatalf("%s query missing", name)
		}
		var lines []string
		for _, line := range strings.Split(query, "\n") {
			if strings.HasPrefix(line, "--") {
				continue
			}
			lines = append(lines, line)
			if strings.HasSuffix(strings.TrimSpace(line), ";") {
				break
			}
		}
		query = strings.Join(lines, "\n")
		if !strings.HasSuffix(strings.TrimSpace(query), ";") {
			t.Fatalf("%s query terminator missing", name)
		}
		return strings.TrimSuffix(strings.TrimSpace(query), ";")
	}
	pageQuery := readQuery("ListTaskMessagesPage")
	afterQuery := readQuery("ListTaskMessagesPageAfter")

	const version = "1061_task_message_task_id_seq_id_idx"
	const indexName = "idx_task_message_task_id_seq_id"
	options := runOptions{
		Direction:             "up",
		Files:                 realMigrationFiles(t, []string{version}, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("apply task message page index migration: %v", err)
	}
	assertIndexValidity(t, pool, schema, indexName, true)

	for _, tc := range []struct {
		name  string
		query string
	}{
		{
			name: "newest",
			query: strings.NewReplacer(
				"@task_id", "md5('task')::uuid",
				"sqlc.narg('before_seq')", "NULL",
				"sqlc.narg('before_id')", "NULL",
				"@page_limit", "50",
			).Replace(pageQuery),
		},
		{
			name: "before",
			query: strings.NewReplacer(
				"@task_id", "md5('task')::uuid",
				"sqlc.narg('before_seq')", "1500",
				"sqlc.narg('before_id')", "md5('message-1500')::uuid",
				"@page_limit", "50",
			).Replace(pageQuery),
		},
		{
			name: "after",
			query: strings.NewReplacer(
				"@task_id", "md5('task')::uuid",
				"@after_seq", "1500",
				"@after_id", "md5('message-1500')::uuid",
				"@page_limit", "50",
			).Replace(afterQuery),
		},
	} {
		plan := explainAnalyze(t, ctx, pool, tc.query)
		if !strings.Contains(plan, indexName) || strings.Contains(plan, "Sort") {
			t.Fatalf("%s page must use %s without sorting:\n%s", tc.name, indexName, plan)
		}
		t.Logf("%s page:\n%s", tc.name, plan)
	}

	options.Direction = "down"
	options.Files = realMigrationFiles(t, []string{version}, "down")
	options.Hooks = hooksForDirection("down")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatal(err)
	}
	assertIndexExists(t, pool, schema, indexName, false)
	assertMigrationVersionRecorded(t, ctx, pool, schema, version, false)
	options.Direction = "up"
	options.Files = realMigrationFiles(t, []string{version}, "up")
	options.Hooks = hooksForDirection("up")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatal(err)
	}
	assertIndexValidity(t, pool, schema, indexName, true)
}
