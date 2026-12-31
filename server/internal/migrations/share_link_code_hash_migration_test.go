package migrations

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

const shareLinkCodeHashTestSchema = "share_link_code_hash_migration_test"

func TestShareLinkCodeHashMigrationConvertsExistingLinks(t *testing.T) {
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		t.Skip("integration test requires Postgres at DATABASE_URL")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect to Postgres: %v", err)
	}
	defer pool.Close()
	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire Postgres connection: %v", err)
	}
	defer conn.Release()

	cleanup := func() {
		_, _ = pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+shareLinkCodeHashTestSchema+" CASCADE")
	}
	cleanup()
	t.Cleanup(cleanup)
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := conn.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec("CREATE SCHEMA " + shareLinkCodeHashTestSchema)
	exec(`SELECT set_config('search_path', $1, false)`, shareLinkCodeHashTestSchema)
	applyMigrationFile(t, ctx, conn.Conn(), "327_workspace_share_link.up.sql")

	now := time.Now()
	after := time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)
	insert := func(code string, createdAt time.Time, expiresAt, maxUses any, useCount int) {
		t.Helper()
		exec(`INSERT INTO workspace_share_link (workspace_id, code, created_by, created_at, expires_at, max_uses, use_count)
			VALUES (gen_random_uuid(), $1, gen_random_uuid(), $2, $3, $4, $5)`, code, createdAt, expiresAt, maxUses, useCount)
	}
	insert("old", after.Add(-time.Second), now.Add(24*time.Hour), nil, 0)
	insert("unlimited", after, nil, nil, 250)
	insert("short", after, now.Add(24*time.Hour), 5, 2)
	insert("long", after, now.Add(365*24*time.Hour), nil, 0)

	applyMigrationFile(t, ctx, conn.Conn(), "1069_share_link_code_hash.up.sql")
	applyMigrationFile(t, ctx, conn.Conn(), "1070_share_link_code_hash_uidx.up.sql")

	for _, want := range []struct {
		code    string
		active  bool
		expires time.Duration
		maxUses int32
	}{
		{code: "old"},
		{code: "unlimited", active: true, expires: 7 * 24 * time.Hour, maxUses: 350},
		{code: "short", active: true, expires: 24 * time.Hour, maxUses: 5},
		{code: "long", active: true, expires: 30 * 24 * time.Hour, maxUses: 100},
	} {
		var active, hashed bool
		var expiresAt *time.Time
		var maxUses *int32
		if err := conn.QueryRow(ctx, `
			SELECT is_active, code_hash IS NOT DISTINCT FROM encode(sha256(convert_to($1, 'UTF8')), 'hex'), expires_at, max_uses
			FROM workspace_share_link WHERE code = $1`, want.code).Scan(&active, &hashed, &expiresAt, &maxUses); err != nil {
			t.Fatalf("%s: %v", want.code, err)
		}
		if active != want.active {
			t.Errorf("%s: is_active = %v, want %v", want.code, active, want.active)
		}
		if !want.active {
			continue
		}
		if !hashed {
			t.Errorf("%s: code_hash is not the SHA-256 of the code", want.code)
		}
		if expiresAt == nil || (expiresAt.Sub(now)-want.expires).Abs() > 5*time.Minute {
			t.Errorf("%s: expires_at = %v, want about %s from now", want.code, expiresAt, want.expires)
		}
		if maxUses == nil || *maxUses != want.maxUses {
			t.Errorf("%s: max_uses = %v, want %d", want.code, maxUses, want.maxUses)
		}
	}

	// Rolling back would lose a sealed code, so it is refused until the code
	// is back in plaintext.
	down, err := os.ReadFile("../../migrations/1069_share_link_code_hash.down.sql")
	if err != nil {
		t.Fatal(err)
	}
	applyMigrationFile(t, ctx, conn.Conn(), "1070_share_link_code_hash_uidx.down.sql")
	exec(`UPDATE workspace_share_link SET code = NULL, code_sealed = '\x01' WHERE code = 'short'`)
	if _, err := conn.Exec(ctx, string(down)); err == nil {
		t.Fatal("rollback dropped a sealed code")
	}
	exec(`UPDATE workspace_share_link SET code = 'short', code_sealed = NULL WHERE code IS NULL`)
	applyMigrationFile(t, ctx, conn.Conn(), "1069_share_link_code_hash.down.sql")
}
