//go:build personal

package database

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"testing"
)

func TestSQLiteDurabilityAndRollback(t *testing.T) {
	ctx := context.Background()
	filename := filepath.Join(t.TempDir(), "local 数据 #1?.sqlite")
	db, err := OpenSQLite(ctx, filename)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })

	_, err = db.ExecContext(ctx, `CREATE TABLE issue (
		id TEXT PRIMARY KEY, title TEXT NOT NULL, description TEXT, payload BLOB
	) STRICT`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.ExecContext(ctx, `INSERT INTO issue VALUES (?, ?, ?, ?)`,
		"issue-1", "中文 'quoted' title", nil, []byte{0, 1, 255})
	if err != nil {
		t.Fatal(err)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	_, err = tx.ExecContext(ctx, `UPDATE issue SET title = ? WHERE id = ?`,
		"must not persist", "issue-1")
	if err != nil {
		t.Fatal(err)
	}
	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	db, err = OpenSQLite(ctx, filename)
	if err != nil {
		t.Fatal(err)
	}
	var title string
	var description sql.NullString
	var payload []byte
	err = db.QueryRowContext(ctx, `SELECT title, description, payload FROM issue WHERE id = ?`,
		"issue-1").Scan(&title, &description, &payload)
	if err != nil {
		t.Fatal(err)
	}
	if title != "中文 'quoted' title" || description.Valid || !bytes.Equal(payload, []byte{0, 1, 255}) {
		t.Fatalf("persisted record changed: title=%q description=%v payload=%v", title, description, payload)
	}
	var integrity string
	if err := db.QueryRowContext(ctx, "PRAGMA integrity_check").Scan(&integrity); err != nil {
		t.Fatal(err)
	}
	if integrity != "ok" {
		t.Fatalf("integrity_check = %q", integrity)
	}
	info, err := os.Stat(filename)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("database permissions = %v", info.Mode().Perm())
	}
}

func TestSQLiteClaimIsExclusiveAcrossConnections(t *testing.T) {
	ctx := context.Background()
	filename := filepath.Join(t.TempDir(), "queue.sqlite")
	first, err := OpenSQLite(ctx, filename)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { first.Close() })
	second, err := OpenSQLite(ctx, filename)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { second.Close() })

	_, err = first.ExecContext(ctx, `CREATE TABLE task (
		id TEXT PRIMARY KEY, state TEXT NOT NULL, owner TEXT
	) STRICT; INSERT INTO task VALUES ('task-1', 'pending', NULL)`)
	if err != nil {
		t.Fatal(err)
	}
	tx, err := first.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tx.Rollback() })
	var state string
	if err := tx.QueryRowContext(ctx,
		"SELECT state FROM task WHERE id = 'task-1'").Scan(&state); err != nil {
		t.Fatal(err)
	}
	if state != "pending" {
		t.Fatalf("task state = %q", state)
	}
	_, err = tx.ExecContext(ctx,
		"UPDATE task SET state = 'running', owner = 'first' WHERE id = 'task-1'")
	if err != nil {
		t.Fatal(err)
	}

	type claimResult struct {
		count int64
		err   error
	}
	started := make(chan struct{})
	done := make(chan claimResult, 1)
	go func() {
		close(started)
		other, err := second.BeginTx(ctx, nil)
		if err != nil {
			done <- claimResult{err: err}
			return
		}
		defer other.Rollback()
		result, err := other.ExecContext(ctx, `UPDATE task
			SET state = 'running', owner = 'second'
			WHERE id = 'task-1' AND state = 'pending'`)
		if err != nil {
			done <- claimResult{err: err}
			return
		}
		count, err := result.RowsAffected()
		if err == nil {
			err = other.Commit()
		}
		done <- claimResult{count, err}
	}()
	<-started
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	claimed := <-done
	if claimed.err != nil {
		t.Fatal(claimed.err)
	}
	if claimed.count != 0 {
		t.Fatalf("second worker claimed %d tasks", claimed.count)
	}
	var owner string
	if err := first.QueryRowContext(ctx,
		"SELECT owner FROM task WHERE id = 'task-1'").Scan(&owner); err != nil {
		t.Fatal(err)
	}
	if owner != "first" {
		t.Fatalf("task owner = %q", owner)
	}
}

func TestSQLiteRejectsNonPersistentTargets(t *testing.T) {
	for _, filename := range []string{"", ":memory:", t.TempDir()} {
		db, err := OpenSQLite(context.Background(), filename)
		if err == nil || db != nil {
			t.Fatalf("OpenSQLite(%q) = (%v, %v), want an error", filename, db, err)
		}
	}
}
