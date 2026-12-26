package migrations

import (
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestStageOrderUpDownUp(t *testing.T) {
	url := os.Getenv("DATABASE_URL")
	if url == "" {
		t.Skip("integration test requires Postgres at DATABASE_URL")
	}
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	exec := func(sql string) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`
		CREATE SCHEMA stage_order_test;
		SET LOCAL search_path TO stage_order_test;
		CREATE TABLE issue (id uuid PRIMARY KEY, parent_issue_id uuid, stage integer, position integer);
		INSERT INTO issue VALUES (gen_random_uuid(), gen_random_uuid(), 1, 42);
	`)
	const up = "1066_issue_stage_order.up.sql"
	applyMigrationFile(t, ctx, tx, up)
	exec("INSERT INTO issue_stage_order SELECT id, 2 FROM issue")
	applyMigrationFile(t, ctx, tx, "1066_issue_stage_order.down.sql")
	var intact bool
	if err := tx.QueryRow(ctx, `
		SELECT to_regclass('issue_stage_order') IS NULL
			AND to_regprocedure('forget_issue_stage_order()') IS NULL
			AND EXISTS (SELECT FROM issue WHERE stage=1 AND position=42)`).Scan(&intact); err != nil || !intact {
		t.Fatalf("rollback left order objects or changed the issue: %v", err)
	}
	applyMigrationFile(t, ctx, tx, up)
	exec("INSERT INTO issue_stage_order SELECT id, 2 FROM issue; UPDATE issue SET stage=NULL")
	var count int
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM issue_stage_order").Scan(&count); err != nil || count != 0 {
		t.Fatalf("reapplied trigger left %d stale slots: %v", count, err)
	}
}
