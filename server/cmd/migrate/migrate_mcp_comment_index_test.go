package main

import (
	"math/rand/v2"
	"strings"
	"testing"
)

func TestMCPCommentLogIndex(t *testing.T) {
	ctx := t.Context()
	schema := createScratchSchema(t, ctx, openTestPool(t), "migrate_mcp_comment_")
	pool := openTestPoolWithSearchPath(t, schema)
	key := int64(rand.Uint64()&0x7fffffffffffffff) | 1
	migrate := func(direction string, versions ...string) {
		t.Helper()
		if err := runMigrations(ctx, pool, runOptions{
			Direction:             direction,
			Files:                 realMigrationFiles(t, versions, direction),
			SchemaMigrationsTable: schema + ".schema_migrations",
			AdvisoryLockKey:       key,
			Hooks:                 hooksForDirection(direction),
		}); err != nil {
			t.Fatal(err)
		}
	}
	migrate("up", "804_mcp_call_log", "805_mcp_call_log_ws_user_created_idx", "807_mcp_call_log_ws_created_idx")
	for _, stmt := range []string{
		`CREATE TABLE "user" (id uuid PRIMARY KEY, name text)`,
		`INSERT INTO mcp_call_log (id, workspace_id, user_id, tool_name, action_kind, status, target_type, target_id, created_at)
		 SELECT gen_random_uuid(), md5('ws')::uuid, md5('owner')::uuid,
		        CASE WHEN i % 10 = 0 THEN 'add_comment' ELSE 'get_issue' END,
		        CASE WHEN i % 10 = 0 THEN 'write' ELSE 'read' END, 'ok',
		        CASE WHEN i % 10 = 0 THEN 'comment' ELSE 'issue' END,
		        md5(i::text)::uuid::text, now() - (20001 - i) * interval '1 second'
		 FROM generate_series(1, 20000) i`,
		`ANALYZE mcp_call_log`,
	} {
		if _, err := pool.Exec(ctx, stmt); err != nil {
			t.Fatal(err)
		}
	}

	const version = "843_mcp_call_log_ws_comment_idx"
	const index = "idx_mcp_call_log_ws_comment"
	migrate("up", version)
	assertIndexValidity(t, pool, schema, index, true)
	assertMigrationIndexShape(t, pool, schema, index, "(workspace_id, target_id, created_at DESC, id DESC)", "target_type='comment'::text")

	// Bind the focused log request with an old comment in both visibility scopes.
	query := readNamedQuery(t, "mcp_call_log.sql", "ListMCPCallLogsForUserInWorkspace :many")
	for _, user := range []string{"md5('owner')::uuid", "NULL"} {
		bound := strings.NewReplacer(
			"sqlc.arg(workspace_id)", "md5('ws')::uuid", "sqlc.narg(user_id)", user,
			"sqlc.arg(action_kind)", "''", "sqlc.arg(status_filter)", "''", "sqlc.arg(client_filter)", "''",
			"sqlc.arg(comment_id)", "md5('10')::uuid::text", "sqlc.arg(has_cursor)", "false",
			"sqlc.arg(before_at)", "NULL", "sqlc.arg(before_id)", "NULL", "sqlc.arg(row_limit)", "51",
		).Replace(query)
		assertPlanUsesIndex(t, pool, bound, index)
	}

	migrate("down", version)
	assertIndexExists(t, pool, schema, index, false)
	assertIndexValidity(t, pool, schema, "idx_mcp_call_log_ws_created", true)
	assertIndexValidity(t, pool, schema, "idx_mcp_call_log_ws_user_created", true)
}
