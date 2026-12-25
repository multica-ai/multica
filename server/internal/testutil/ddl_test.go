package testutil

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// A schema change that is waiting for its table lock must not hold up the
// other sessions that read the table. Run as a plain Exec, the ALTER below
// would sit in the lock queue until the holder finishes, and the read queued
// behind it would never complete, because the holder is waiting for the read.
func TestExecDDLDoesNotQueueOtherSessionsBehindIt(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	name := "testutil_ddl_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	table := pgx.Identifier{name}.Sanitize()
	if _, err := testPool.Exec(ctx, "CREATE TABLE "+table+" (id int)"); err != nil {
		t.Fatalf("create table: %v", err)
	}
	t.Cleanup(func() { _, _ = testPool.Exec(context.Background(), "DROP TABLE IF EXISTS "+table) })

	holder, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin holder: %v", err)
	}
	defer holder.Rollback(ctx)
	if _, err := holder.Exec(ctx, "SELECT count(*) FROM "+table); err != nil {
		t.Fatalf("holder read: %v", err)
	}

	ddl := make(chan error, 1)
	go func() { ddl <- ExecDDL(ctx, testPool, "ALTER TABLE "+table+" ADD COLUMN note text") }()
	waitForLockWait(t, "ALTER TABLE "+table)

	readCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var rows int
	if err := testPool.QueryRow(readCtx, "SELECT count(*) FROM "+table).Scan(&rows); err != nil {
		t.Fatalf("a plain read queued behind the pending schema change: %v", err)
	}

	if err := holder.Rollback(ctx); err != nil {
		t.Fatalf("release holder: %v", err)
	}
	select {
	case err := <-ddl:
		if err != nil {
			t.Fatalf("schema change after the holder released the table: %v", err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("schema change did not complete after the holder released the table")
	}
	var columns int
	if err := testPool.QueryRow(ctx, `SELECT count(*) FROM information_schema.columns
		WHERE table_name = $1 AND column_name = 'note'`, name).Scan(&columns); err != nil || columns != 1 {
		t.Fatalf("added column count = %d, err = %v; want the schema change applied", columns, err)
	}
}

// waitForLockWait blocks until a backend running a statement that starts with
// prefix is waiting for a lock, so the read above really races a queued DDL.
func waitForLockWait(t *testing.T, prefix string) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		var waiting bool
		if err := testPool.QueryRow(context.Background(), `
			SELECT EXISTS (SELECT 1 FROM pg_stat_activity
			WHERE datname = current_database() AND wait_event_type = 'Lock'
			  AND starts_with(query, $1))`, prefix).Scan(&waiting); err != nil {
			t.Fatalf("probe lock waits: %v", err)
		}
		if waiting {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("schema change never waited for the held table lock")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
