package main

import (
	"math/rand/v2"
	"strings"
	"testing"
)

func TestTaskCommentDeliveryRollbackRequiresDrain(t *testing.T) {
	ctx := t.Context()
	schema := createScratchSchema(t, ctx, openTestPool(t), "task_comment_delivery_")
	pool := openTestPoolWithSearchPath(t, schema)
	exec := func(sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE TABLE agent_task_queue (id uuid, issue_id uuid, transcript_purged_at timestamptz);
		CREATE TABLE comment (id uuid, issue_id uuid, workspace_id uuid, deleted_at timestamptz);
		CREATE TABLE issue_pending_report (workspace_id uuid, issue_id uuid, comment_id uuid,
			owed_by_task_id uuid, reply_posted boolean, created_at timestamptz)`)
	lock := int64(rand.Uint64()&0x7fffffffffffffff) | 1
	migrate := func(direction string) error {
		return runMigrations(ctx, pool, runOptions{
			Direction:             direction,
			Files:                 realMigrationFiles(t, []string{"1087_task_comment_delivery"}, direction),
			SchemaMigrationsTable: schema + ".schema_migrations",
			AdvisoryLockKey:       lock,
			Hooks:                 hooksForDirection(direction),
		})
	}
	if err := migrate("up"); err != nil {
		t.Fatal(err)
	}
	wantBlocked := func() {
		t.Helper()
		if err := migrate("down"); err == nil || !strings.Contains(err.Error(), "drain task comment") {
			t.Fatalf("rollback with work in flight: %v", err)
		}
		var triggers int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM pg_trigger
			WHERE tgrelid IN ('comment'::regclass, 'agent_task_queue'::regclass)
			  AND tgname='withdraw_task_comment_drafts'`).Scan(&triggers); err != nil || triggers != 2 {
			t.Fatalf("cleanup triggers after blocked rollback = %d, err = %v", triggers, err)
		}
	}
	exec(`INSERT INTO task_comment_delivery (workspace_id, issue_id, comment_id, task_id, draft)
		VALUES (gen_random_uuid(), gen_random_uuid(), gen_random_uuid(), gen_random_uuid(), 'review')`)
	wantBlocked()
	// Even after the agent handoff, a writer may still owe the live notices.
	exec(`INSERT INTO issue_pending_report
		SELECT workspace_id, issue_id, comment_id, task_id, TRUE, 'infinity' FROM task_comment_delivery`)
	exec("DELETE FROM task_comment_delivery")
	wantBlocked()
	// Ordinary reports are understood by the previous version.
	exec("UPDATE issue_pending_report SET created_at=now()")
	if err := migrate("down"); err != nil {
		t.Fatal(err)
	}
}
