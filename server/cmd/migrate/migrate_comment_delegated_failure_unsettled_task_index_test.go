package main

import (
	"context"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// MUL-11403: TaskHasActiveDelegatedRecovery looks unsettled recovery comments
// up by source_task_id, but the only index with that predicate is keyed on
// (created_at, id), so every lookup walked the whole unsettled set and checked
// source_task_id against the heap. Migration 840 adds the same partial index
// keyed on source_task_id. The fixture keeps the (created_at, id) index, as
// production has it, so the planner must prefer the new one for the lookup
// while the sweeper's ordered scan stays on the old one. The test explains the
// real query text, bound and as the generic plan a cached prepared statement
// reuses.
func TestCommentDelegatedFailureUnsettledTaskIndexMigrationAndPlans(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	schema := createScratchSchema(t, ctx, adminPool, "migrate_comment_unsettled_task_")
	pool := openTestPoolWithSearchPath(t, schema)

	for _, statement := range []string{
		`CREATE TABLE comment (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			issue_id UUID NOT NULL,
			author_type TEXT NOT NULL,
			type TEXT NOT NULL,
			content TEXT NOT NULL,
			created_at TIMESTAMPTZ NOT NULL,
			source_task_id UUID,
			recovery_settled_at TIMESTAMPTZ,
			deleted_at TIMESTAMPTZ
		)`,
		`CREATE INDEX idx_comment_issue_keyset ON comment (issue_id, created_at DESC, id DESC)`,
		`CREATE INDEX idx_comment_delegated_failure_unsettled ON comment (created_at, id)
		WHERE author_type = 'system'
		  AND type = 'progress_update'
		  AND source_task_id IS NOT NULL
		  AND recovery_settled_at IS NULL`,
		// 100,000 comments. Every fourth is a recovery signal and one in ten
		// of those is still unsettled, spread through history; one in 97 of
		// the unsettled ones is deleted. Agent comments also carry a
		// source_task_id but are not recovery signals.
		`INSERT INTO comment (issue_id, author_type, type, content, created_at,
		                      source_task_id, recovery_settled_at, deleted_at)
		SELECT md5('issue-' || i % 5000)::uuid,
		       CASE i % 4 WHEN 0 THEN 'system' WHEN 1 THEN 'agent' ELSE 'member' END,
		       CASE i % 4 WHEN 0 THEN 'progress_update' ELSE 'comment' END,
		       repeat('x', 200),
		       timestamptz '2026-01-01' + make_interval(secs => i * 60),
		       CASE WHEN i % 4 IN (0, 1) THEN md5('task-' || i)::uuid END,
		       CASE WHEN i % 4 = 0 AND i % 40 <> 0 THEN timestamptz '2026-01-02' END,
		       CASE WHEN i % (40 * 97) = 0 THEN timestamptz '2026-01-03' END
		FROM generate_series(1, 100000) AS i`,
		`VACUUM ANALYZE comment`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v", err)
		}
	}

	source, err := os.ReadFile(filepath.Join("..", "..", "pkg", "db", "queries", "issue_notify_cursor.sql"))
	if err != nil {
		t.Fatal(err)
	}
	_, query, ok := strings.Cut(string(source), "-- name: TaskHasActiveDelegatedRecovery :one\n")
	if !ok {
		t.Fatal("TaskHasActiveDelegatedRecovery query missing")
	}
	var statement []string
	for _, line := range strings.Split(query, "\n") {
		if !strings.HasPrefix(line, "--") {
			statement = append(statement, line)
		}
	}
	query, _, ok = strings.Cut(strings.Join(statement, "\n"), ";")
	if !ok || !strings.Contains(query, "@task_id::uuid") {
		t.Fatalf("TaskHasActiveDelegatedRecovery query not recognised:\n%s", query)
	}
	bound := func(taskID string) string {
		return strings.ReplaceAll(query, "@task_id", "'"+taskID+"'")
	}
	generic := strings.ReplaceAll(query, "@task_id", "$1")

	// i = 40: unsettled signal. i = 4: settled signal. i = 1: agent comment.
	// i = 3880: unsettled but deleted. task-0: no comment at all.
	cases := []struct {
		task string
		want bool
	}{
		{task: "task-40", want: true},
		{task: "task-4", want: false},
		{task: "task-1", want: false},
		{task: "task-3880", want: false},
		{task: "task-0", want: false},
	}
	taskIDs := make([]string, len(cases))
	for i, c := range cases {
		if err := pool.QueryRow(ctx, `SELECT md5($1)::uuid::text`, c.task).Scan(&taskIDs[i]); err != nil {
			t.Fatal(err)
		}
	}
	assertResults := func(stage string) {
		t.Helper()
		for i, c := range cases {
			var got bool
			if err := pool.QueryRow(ctx, bound(taskIDs[i])).Scan(&got); err != nil {
				t.Fatalf("%s: run query for %s: %v", stage, c.task, err)
			}
			if got != c.want {
				t.Fatalf("%s: has_recovery for %s = %v, want %v", stage, c.task, got, c.want)
			}
		}
	}
	assertResults("before migration")

	const version = "840_comment_delegated_failure_unsettled_task_idx"
	const taskIndex = "idx_comment_delegated_failure_unsettled_task"
	options := runOptions{
		Direction:             "up",
		Files:                 realMigrationFiles(t, []string{version}, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
		Hooks:                 hooksForDirection("up"),
	}
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("apply unsettled recovery task index migration: %v", err)
	}
	assertIndexValidity(t, pool, schema, taskIndex, true)
	if _, err := pool.Exec(ctx, "ANALYZE comment"); err != nil {
		t.Fatal(err)
	}
	assertResults("after migration")

	sharedBuffers := regexp.MustCompile(`Buffers: shared hit=(\d+)(?: read=(\d+))?`)
	for i, c := range cases {
		plan := explainAnalyze(t, ctx, pool, bound(taskIDs[i]))
		if !strings.Contains(plan, "Index Scan using "+taskIndex) ||
			!strings.Contains(plan, "Index Cond: (source_task_id = ") ||
			strings.Contains(plan, "Filter: ((deleted_at IS NULL) AND (source_task_id") {
			t.Fatalf("%s lookup must seek %s on source_task_id:\n%s", c.task, taskIndex, plan)
		}
		// Before the migration a lookup read every unsettled entry (2,500
		// here); a seek reads a handful of pages.
		m := sharedBuffers.FindStringSubmatch(plan)
		if m == nil {
			t.Fatalf("%s plan has no buffer counts:\n%s", c.task, plan)
		}
		blocks, _ := strconv.Atoi(m[1])
		if m[2] != "" {
			read, _ := strconv.Atoi(m[2])
			blocks += read
		}
		if blocks > 10 {
			t.Fatalf("%s lookup read %d blocks, want at most 10:\n%s", c.task, blocks, plan)
		}
	}
	genericPlan := explainGeneric(t, ctx, pool, generic)
	if !strings.Contains(genericPlan, "Index Scan using "+taskIndex) ||
		!strings.Contains(genericPlan, "Index Cond: (source_task_id = $1)") {
		t.Fatalf("generic plan must seek %s on source_task_id:\n%s", taskIndex, genericPlan)
	}

	// ListPendingDelegatedFailureRecoveries walks unsettled signals in
	// (created_at, id) order; that scan must stay on the original index.
	assertPlanUsesIndex(t, pool, `
		SELECT id
		FROM comment
		WHERE author_type = 'system'
		  AND type = 'progress_update'
		  AND source_task_id IS NOT NULL
		  AND recovery_settled_at IS NULL
		  AND deleted_at IS NULL
		ORDER BY created_at, id
		LIMIT 100
	`, "Index Scan using idx_comment_delegated_failure_unsettled on comment")

	options.Direction = "down"
	options.Files = realMigrationFiles(t, []string{version}, "down")
	options.Hooks = hooksForDirection("down")
	if err := runMigrations(ctx, pool, options); err != nil {
		t.Fatalf("roll back unsettled recovery task index migration: %v", err)
	}
	assertIndexExists(t, pool, schema, taskIndex, false)
	assertMigrationVersionRecorded(t, ctx, pool, schema, version, false)
	assertResults("after rollback")
}
