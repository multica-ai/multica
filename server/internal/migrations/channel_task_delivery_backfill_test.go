package migrations

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/chatoriginbackfill"
)

func TestChatOriginHookBackfillsOnlyFirstPartySessionsInShortPages(t *testing.T) {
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

	schema := "channel_route_generation_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	quotedSchema := pgx.Identifier{schema}.Sanitize()
	if _, err := pool.Exec(ctx, "CREATE SCHEMA "+quotedSchema); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DROP SCHEMA "+quotedSchema+" CASCADE")
	})

	conn, err := pool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire connection: %v", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `SELECT set_config('search_path', $1, false)`, schema); err != nil {
		t.Fatalf("set search path: %v", err)
	}
	if _, err := conn.Exec(ctx, `
		CREATE TABLE chat_session (
			id UUID PRIMARY KEY,
			created_at TIMESTAMPTZ NOT NULL
		);
		CREATE TABLE chat_message (
			chat_session_id UUID NOT NULL,
			channel_ingested BOOLEAN NOT NULL
		);
		CREATE TABLE channel_chat_session_binding (
			id UUID PRIMARY KEY,
			chat_session_id UUID NOT NULL,
			installation_id UUID NOT NULL,
			channel_chat_id TEXT NOT NULL,
			chat_type TEXT NOT NULL
		);

		INSERT INTO chat_session (id, created_at) VALUES
			('11111111-1111-1111-1111-111111111111', '2026-08-01T00:00:00Z'),
			('22222222-2222-2222-2222-222222222222', '2026-08-02T00:00:00Z'),
			('33333333-3333-3333-3333-333333333333', '2026-08-03T00:00:00Z');
		INSERT INTO channel_chat_session_binding (
			id, chat_session_id, installation_id, channel_chat_id, chat_type
		) VALUES (
			'44444444-4444-4444-4444-444444444444',
			'22222222-2222-2222-2222-222222222222',
			'55555555-5555-5555-5555-555555555555',
			'channel-1', 'group'
		);
		INSERT INTO chat_message (chat_session_id, channel_ingested)
		VALUES ('33333333-3333-3333-3333-333333333333', TRUE);
	`); err != nil {
		t.Fatalf("create legacy fixture: %v", err)
	}

	if _, err := conn.Exec(ctx, readMigrationFile(t, "420_channel_chat_route_generation.up.sql")); err != nil {
		t.Fatalf("apply migration: %v", err)
	}
	var preHookCount int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM chat_session WHERE explicitly_created_at IS NOT NULL`).Scan(&preHookCount); err != nil {
		t.Fatalf("count pre-hook sessions: %v", err)
	}
	if preHookCount != 0 {
		t.Fatalf("migration 420 rewrote %d chat sessions; backfill must stay in the paged hook", preHookCount)
	}

	result, err := chatoriginbackfill.Hook(ctx, pool, chatoriginbackfill.HookOptions{
		BatchSize:    1,
		SessionTable: pgx.Identifier{schema, "chat_session"}.Sanitize(),
		BindingTable: pgx.Identifier{schema, "channel_chat_session_binding"}.Sanitize(),
		MessageTable: pgx.Identifier{schema, "chat_message"}.Sanitize(),
	})
	if err != nil {
		t.Fatalf("run Chat origin hook: %v", err)
	}
	if result.RowsVisited != 3 || result.RowsBackfilled != 1 || result.Pages != 3 {
		t.Fatalf("unexpected hook result: %+v", result)
	}
	retry, err := chatoriginbackfill.Hook(ctx, pool, chatoriginbackfill.HookOptions{
		BatchSize:    1,
		SessionTable: pgx.Identifier{schema, "chat_session"}.Sanitize(),
		BindingTable: pgx.Identifier{schema, "channel_chat_session_binding"}.Sanitize(),
		MessageTable: pgx.Identifier{schema, "chat_message"}.Sanitize(),
	})
	if err != nil {
		t.Fatalf("retry Chat origin hook: %v", err)
	}
	if retry.RowsBackfilled != 0 {
		t.Fatalf("idempotent retry backfilled %d rows", retry.RowsBackfilled)
	}

	rows, err := conn.Query(ctx, `
		SELECT id, explicitly_created_at IS NOT NULL
		FROM chat_session
		ORDER BY id
	`)
	if err != nil {
		t.Fatalf("query migrated sessions: %v", err)
	}
	defer rows.Close()

	want := []bool{true, false, false}
	i := 0
	for rows.Next() {
		var id uuid.UUID
		var explicit bool
		if err := rows.Scan(&id, &explicit); err != nil {
			t.Fatalf("scan migrated session: %v", err)
		}
		if i >= len(want) {
			t.Fatalf("unexpected migrated session %s", id)
		}
		if explicit != want[i] {
			t.Fatalf("session %s explicit = %t, want %t", id, explicit, want[i])
		}
		i++
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate migrated sessions: %v", err)
	}
	if i != len(want) {
		t.Fatalf("migrated session rows = %d, want %d", i, len(want))
	}
}
