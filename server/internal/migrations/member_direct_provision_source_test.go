package migrations

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestMemberDirectProvisionSourceMigration(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("integration test requires Postgres at DATABASE_URL")
	}
	ctx := t.Context()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	execSQL := func(sql string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("execute migration fixture SQL: %v", err)
		}
	}
	execSQL(`CREATE TEMP TABLE member (id integer PRIMARY KEY, role text NOT NULL DEFAULT 'member')`)
	applyMigrationFile(t, ctx, conn.Conn(), "1073_member_join_source.up.sql")
	execSQL(`INSERT INTO member (id, join_source) VALUES (1, 'creator'), (2, 'email_invite'), (3, 'share_link'), (4, NULL)`)
	insertDirect := `INSERT INTO member (id, join_source) VALUES ($1, 'direct_provision')`
	assertInsertCheckViolation(t, ctx, conn.Conn(), insertDirect, 5)

	findMigration := func(direction string) string {
		t.Helper()
		matches, err := filepath.Glob(filepath.Join(realMigrationsDir(t), "*_member_direct_provision_source."+direction+".sql"))
		if err != nil || len(matches) != 1 {
			t.Fatalf("direct-provision %s migration: matches = %v, error = %v", direction, matches, err)
		}
		return filepath.Base(matches[0])
	}
	up, down := findMigration("up"), findMigration("down")
	applyMigrationFile(t, ctx, conn.Conn(), up)
	execSQL(insertDirect, 5)
	assertInsertCheckViolation(t, ctx, conn.Conn(), `INSERT INTO member (id, join_source) VALUES (6, 'invalid_source')`)
	applyMigrationFile(t, ctx, conn.Conn(), down)
	execSQL(`UPDATE member SET role = 'admin' WHERE id = 5`)
	assertInsertCheckViolation(t, ctx, conn.Conn(), insertDirect, 6)
	applyMigrationFile(t, ctx, conn.Conn(), up)
	execSQL(insertDirect, 6)
	var got string
	err = conn.QueryRow(ctx, `SELECT string_agg(COALESCE(join_source,'NULL') || ':' || role, ',' ORDER BY id) FROM member`).Scan(&got)
	const want = "creator:member,email_invite:member,share_link:member,NULL:member,NULL:admin,direct_provision:member"
	if err != nil || got != want {
		t.Fatalf("sources and roles after up/down/up = %q (%v), want %q", got, err, want)
	}
}
