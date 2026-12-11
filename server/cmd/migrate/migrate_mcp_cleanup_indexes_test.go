package main

import (
	"context"
	"fmt"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// MUL-10994: workspace and account deletion clean up PATs, MCP OAuth rows, and
// MCP call logs by workspace_id or user_id. Migrations 808–813 add the indexes
// those deletes need; without them each delete scans the whole table.
func TestMCPCleanupIndexMigrationsServeDeletesAndRollback(t *testing.T) {
	adminPool := openTestPool(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	suffix := fmt.Sprintf("%d_%d", time.Now().UnixNano(), rand.Uint32())
	schema := "migrate_mcp_cleanup_idx_" + suffix
	schemaIdent := pgx.Identifier{schema}.Sanitize()
	if _, err := adminPool.Exec(ctx, "CREATE SCHEMA "+schemaIdent); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		if _, err := adminPool.Exec(cleanupCtx, "DROP SCHEMA IF EXISTS "+schemaIdent+" CASCADE"); err != nil {
			t.Logf("drop schema %s: %v", schema, err)
		}
	})

	// Fixture ids: user n is 00000000-0000-0000-0000-<n>, workspace n is
	// 00000000-0000-0000-0001-<n>. 20,000 rows per table over 2,000 users and
	// 2,000 workspaces keeps every lookup selective enough for an index.
	pool := openTestPoolWithSearchPath(t, schema)
	for _, statement := range []string{
		`CREATE TABLE schema_migrations (
			version TEXT PRIMARY KEY,
			applied_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`,
		`CREATE TABLE personal_access_token (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			user_id UUID NOT NULL,
			token_hash TEXT NOT NULL,
			revoked BOOLEAN NOT NULL DEFAULT false,
			workspace_id UUID
		)`,
		`CREATE INDEX idx_pat_user ON personal_access_token (user_id, revoked)`,
		`INSERT INTO personal_access_token (user_id, token_hash, workspace_id)
			SELECT
				('00000000-0000-0000-0000-' || lpad((n % 2000)::text, 12, '0'))::uuid,
				'hash-' || n,
				CASE WHEN n % 2 = 0
					THEN ('00000000-0000-0000-0001-' || lpad((n % 2000)::text, 12, '0'))::uuid
				END
			FROM generate_series(1, 20000) AS n`,
		`CREATE TABLE mcp_oauth_auth_code (
			code_hash TEXT PRIMARY KEY,
			user_id UUID NOT NULL,
			workspace_id UUID NOT NULL,
			expires_at TIMESTAMPTZ NOT NULL
		)`,
		`CREATE INDEX idx_mcp_oauth_auth_code_expires ON mcp_oauth_auth_code (expires_at)`,
		`INSERT INTO mcp_oauth_auth_code (code_hash, user_id, workspace_id, expires_at)
			SELECT
				'code-' || n,
				('00000000-0000-0000-0000-' || lpad((n % 2000)::text, 12, '0'))::uuid,
				('00000000-0000-0000-0001-' || lpad(((n * 7) % 2000)::text, 12, '0'))::uuid,
				TIMESTAMPTZ '2026-01-01 00:00:00+00' + make_interval(secs => n)
			FROM generate_series(1, 20000) AS n`,
		`CREATE TABLE mcp_oauth_grant (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			user_id UUID NOT NULL,
			workspace_id UUID NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
			revoked_at TIMESTAMPTZ
		)`,
		`CREATE INDEX idx_mcp_oauth_grant_user ON mcp_oauth_grant (user_id, created_at DESC) WHERE revoked_at IS NULL`,
		`CREATE INDEX idx_mcp_oauth_grant_workspace ON mcp_oauth_grant (workspace_id)`,
		`INSERT INTO mcp_oauth_grant (user_id, workspace_id, revoked_at)
			SELECT
				('00000000-0000-0000-0000-' || lpad((n % 2000)::text, 12, '0'))::uuid,
				('00000000-0000-0000-0001-' || lpad(((n * 7) % 2000)::text, 12, '0'))::uuid,
				CASE WHEN n % 3 = 0 THEN TIMESTAMPTZ '2026-01-02 00:00:00+00' END
			FROM generate_series(1, 20000) AS n`,
		`CREATE TABLE mcp_oauth_token (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			grant_id UUID NOT NULL,
			user_id UUID NOT NULL,
			workspace_id UUID NOT NULL,
			token_hash TEXT NOT NULL
		)`,
		`CREATE INDEX idx_mcp_oauth_token_workspace ON mcp_oauth_token (workspace_id)`,
		`INSERT INTO mcp_oauth_token (grant_id, user_id, workspace_id, token_hash)
			SELECT
				gen_random_uuid(),
				('00000000-0000-0000-0000-' || lpad((n % 2000)::text, 12, '0'))::uuid,
				('00000000-0000-0000-0001-' || lpad(((n * 7) % 2000)::text, 12, '0'))::uuid,
				'token-' || n
			FROM generate_series(1, 20000) AS n`,
		`CREATE TABLE mcp_call_log (
			id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
			workspace_id UUID,
			user_id UUID NOT NULL,
			created_at TIMESTAMPTZ NOT NULL DEFAULT now()
		)`,
		`CREATE INDEX idx_mcp_call_log_ws_user_created ON mcp_call_log (workspace_id, user_id, created_at DESC, id DESC)`,
		`CREATE INDEX idx_mcp_call_log_ws_created ON mcp_call_log (workspace_id, created_at DESC, id DESC)`,
		`INSERT INTO mcp_call_log (workspace_id, user_id, created_at)
			SELECT
				('00000000-0000-0000-0001-' || lpad(((n * 7) % 2000)::text, 12, '0'))::uuid,
				('00000000-0000-0000-0000-' || lpad((n % 2000)::text, 12, '0'))::uuid,
				TIMESTAMPTZ '2026-01-01 00:00:00+00' + make_interval(secs => n)
			FROM generate_series(1, 20000) AS n`,
	} {
		if _, err := pool.Exec(ctx, statement); err != nil {
			t.Fatalf("apply fixture statement %q: %v", statement, err)
		}
	}

	versions := []string{
		"808_personal_access_token_workspace_idx",
		"809_mcp_oauth_auth_code_workspace_idx",
		"810_mcp_oauth_auth_code_user_idx",
		"811_mcp_oauth_token_user_idx",
		"812_mcp_oauth_grant_user_id_idx",
		"813_mcp_call_log_user_idx",
	}
	if err := runMigrations(ctx, pool, runOptions{
		Direction:             "up",
		Files:                 realMigrationFiles(t, versions, "up"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
		Hooks:                 hooksForDirection("up"),
	}); err != nil {
		t.Fatalf("apply MCP cleanup index migrations: %v", err)
	}
	for _, table := range []string{
		"personal_access_token", "mcp_oauth_auth_code", "mcp_oauth_grant", "mcp_oauth_token", "mcp_call_log",
	} {
		if _, err := pool.Exec(ctx, "ANALYZE "+table); err != nil {
			t.Fatalf("analyze %s: %v", table, err)
		}
	}

	indexes := []struct {
		name      string
		keys      string
		predicate string
	}{
		{"idx_personal_access_token_workspace", "USING btree (workspace_id)", "workspace_idISNOTNULL"},
		{"idx_mcp_oauth_auth_code_workspace", "USING btree (workspace_id)", ""},
		{"idx_mcp_oauth_auth_code_user", "USING btree (user_id)", ""},
		{"idx_mcp_oauth_token_user", "USING btree (user_id)", ""},
		{"idx_mcp_oauth_grant_user_id", "USING btree (user_id)", ""},
		{"idx_mcp_call_log_user", "USING btree (user_id)", ""},
	}
	for _, index := range indexes {
		assertIndexValidity(t, pool, schema, index.name, true)
		assertMigrationIndexShape(t, pool, schema, index.name, index.keys, index.predicate)
	}

	const workspaceID = "'00000000-0000-0000-0001-000000000042'"
	const userID = "'00000000-0000-0000-0000-000000000042'"
	// The statements below mirror the cleanup queries in
	// server/pkg/db/queries/workspace_delete.sql and account_deletion.sql.
	// EXPLAIN without ANALYZE only plans the DELETE; no rows are removed.
	plans := []struct {
		query string
		index string
	}{
		// DeleteWorkspacePersonalAccessTokens
		{"DELETE FROM personal_access_token WHERE workspace_id = " + workspaceID + " RETURNING token_hash", "idx_personal_access_token_workspace"},
		// DeleteWorkspaceMCPOAuthData
		{"DELETE FROM mcp_oauth_auth_code WHERE mcp_oauth_auth_code.workspace_id = " + workspaceID, "idx_mcp_oauth_auth_code_workspace"},
		// DeleteMCPOAuthDataByUser
		{"DELETE FROM mcp_oauth_auth_code WHERE mcp_oauth_auth_code.user_id = " + userID, "idx_mcp_oauth_auth_code_user"},
		{"DELETE FROM mcp_oauth_token WHERE mcp_oauth_token.user_id = " + userID, "idx_mcp_oauth_token_user"},
		// Revoked grants must go too, which the partial idx_mcp_oauth_grant_user
		// from migration 799 cannot cover.
		{"DELETE FROM mcp_oauth_grant WHERE mcp_oauth_grant.user_id = " + userID, "idx_mcp_oauth_grant_user_id"},
		// DeleteMCPCallLogsByUser
		{"DELETE FROM mcp_call_log WHERE user_id = " + userID, "idx_mcp_call_log_user"},
	}
	for _, plan := range plans {
		assertPlanUsesIndex(t, pool, plan.query, plan.index)
	}

	reversed := make([]string, 0, len(versions))
	for i := len(versions) - 1; i >= 0; i-- {
		reversed = append(reversed, versions[i])
	}
	if err := runMigrations(ctx, pool, runOptions{
		Direction:             "down",
		Files:                 realMigrationFiles(t, reversed, "down"),
		SchemaMigrationsTable: schema + ".schema_migrations",
		AdvisoryLockKey:       int64(rand.Uint64()&0x7fffffffffffffff) | 1,
		Hooks:                 hooksForDirection("down"),
	}); err != nil {
		t.Fatalf("roll back MCP cleanup index migrations: %v", err)
	}
	for _, index := range indexes {
		assertIndexExists(t, pool, schema, index.name, false)
	}
	// Indexes that existed before these migrations stay in place.
	assertIndexValidity(t, pool, schema, "idx_mcp_oauth_grant_user", true)
	assertIndexValidity(t, pool, schema, "idx_mcp_call_log_ws_user_created", true)
}
