package mikamigration

import (
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestComposeGraduatedInstructions(t *testing.T) {
	t.Run("default name with empty notes", func(t *testing.T) {
		got := ComposeGraduatedInstructions("Mika", "")
		if !strings.HasPrefix(got, "You are Mika, the Chief of Staff for a Multica workspace.") {
			t.Fatalf("unexpected header: %q", got[:min(len(got), 80)])
		}
		if strings.Contains(got, "{{AGENT_NAME}}") {
			t.Fatal("placeholder was not substituted")
		}
		if strings.Contains(got, "multica-onboarding") {
			t.Fatal("graduated instructions must not reference removed multica-onboarding skill")
		}
		if strings.Contains(got, "built-in system agent") {
			t.Fatal("graduated instructions must not claim built-in system agent identity")
		}
		if strings.Contains(got, "## Workspace notes") {
			t.Fatal("empty notes must not emit Workspace notes section")
		}
	})

	t.Run("blank display name falls back to Mika", func(t *testing.T) {
		got := ComposeGraduatedInstructions("   ", "")
		if !strings.HasPrefix(got, "You are Mika, the Chief of Staff for a Multica workspace.") {
			t.Fatalf("unexpected fallback header: %q", got[:min(len(got), 80)])
		}
	})

	t.Run("renamed agent preserves workspace notes", func(t *testing.T) {
		got := ComposeGraduatedInstructions("Atlas", "  Prefer Go and keep PRs small.  ")
		if !strings.HasPrefix(got, "You are Atlas, the Chief of Staff for a Multica workspace.") {
			t.Fatalf("unexpected renamed header: %q", got[:min(len(got), 80)])
		}
		if !strings.Contains(got, "## Workspace notes") {
			t.Fatal("expected Workspace notes section")
		}
		if !strings.HasSuffix(got, "Prefer Go and keep PRs small.") {
			t.Fatalf("notes were not preserved at end: %q", got[max(0, len(got)-60):])
		}
	})
}

func TestHookGraduatesMikaAndCleansMessages(t *testing.T) {
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set")
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	defer pool.Close()

	schema := fmt.Sprintf("mika_grad_test_%d_%d", time.Now().UnixNano(), rand.Uint32())
	schemaIdent := pgx.Identifier{schema}.Sanitize()
	if _, err := pool.Exec(ctx, "CREATE SCHEMA "+schemaIdent); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schemaIdent+" CASCADE")
	})

	agentTable := pgx.Identifier{schema, "agent"}.Sanitize()
	sessionTable := pgx.Identifier{schema, "chat_session"}.Sanitize()
	messageTable := pgx.Identifier{schema, "chat_message"}.Sanitize()

	ddl := fmt.Sprintf(`
		CREATE TABLE %s (
			id UUID PRIMARY KEY,
			name TEXT NOT NULL,
			instructions TEXT NOT NULL DEFAULT '',
			kind TEXT NOT NULL DEFAULT 'user',
			system_key TEXT,
			archived_at TIMESTAMPTZ,
			updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
		);
		CREATE TABLE %s (
			id UUID PRIMARY KEY,
			agent_id UUID NOT NULL
		);
		CREATE TABLE %s (
			id UUID PRIMARY KEY,
			chat_session_id UUID NOT NULL,
			role TEXT NOT NULL,
			content TEXT NOT NULL,
			message_kind TEXT NOT NULL DEFAULT 'message',
			task_id UUID
		);
	`, agentTable, sessionTable, messageTable)
	if _, err := pool.Exec(ctx, ddl); err != nil {
		t.Fatalf("create fixture tables: %v", err)
	}

	mikaEmptyID := uuid.New()
	mikaNotesID := uuid.New()
	mikaArchivedID := uuid.New()
	builderCarrierID := uuid.New()
	ordinaryID := uuid.New()

	insertAgent := fmt.Sprintf(`INSERT INTO %s (id, name, instructions, kind, system_key, archived_at) VALUES ($1,$2,$3,$4,$5,$6)`, agentTable)
	for _, row := range []struct {
		id           uuid.UUID
		name         string
		instructions string
		kind         string
		systemKey    *string
		archivedAt   *time.Time
	}{
		{mikaEmptyID, "Mika", "", "user", ptr("mika"), nil},
		{mikaNotesID, "Nova", "Always reply in Japanese.", "user", ptr("mika"), nil},
		{mikaArchivedID, "Mika", "Old note", "user", ptr("mika"), ptr(time.Now().Add(-time.Hour))},
		{builderCarrierID, "Builder", "", "system", ptr("agent_builder:flow-1"), nil},
		{ordinaryID, "Ordinary", "Custom prompt", "user", nil, nil},
	} {
		if _, err := pool.Exec(ctx, insertAgent, row.id, row.name, row.instructions, row.kind, row.systemKey, row.archivedAt); err != nil {
			t.Fatalf("seed agent %s: %v", row.name, err)
		}
	}

	sessMikaEmpty := uuid.New()
	sessMikaNotes := uuid.New()
	sessOrdinary := uuid.New()
	insertSess := fmt.Sprintf(`INSERT INTO %s (id, agent_id) VALUES ($1, $2)`, sessionTable)
	for _, s := range []struct {
		id, agentID uuid.UUID
	}{
		{sessMikaEmpty, mikaEmptyID},
		{sessMikaNotes, mikaNotesID},
		{sessOrdinary, ordinaryID},
	} {
		if _, err := pool.Exec(ctx, insertSess, s.id, s.agentID); err != nil {
			t.Fatalf("seed session: %v", err)
		}
	}

	msgKickoffOrphan := uuid.New()
	msgKickoffAdopted := uuid.New()
	msgOpening := uuid.New()
	msgUserReal := uuid.New()
	msgOrdinary := uuid.New()
	adoptedTaskID := uuid.New()
	insertMsg := fmt.Sprintf(`INSERT INTO %s (id, chat_session_id, role, content, message_kind, task_id) VALUES ($1,$2,$3,$4,$5,$6)`, messageTable)
	for _, m := range []struct {
		id, sessID  uuid.UUID
		role        string
		content     string
		messageKind string
		taskID      *uuid.UUID
	}{
		{msgKickoffOrphan, sessMikaEmpty, "user", "hidden kickoff", "onboarding_kickoff", nil},
		{msgOpening, sessMikaEmpty, "assistant", "Welcome!", "onboarding_opening", nil},
		{msgKickoffAdopted, sessMikaNotes, "user", "hidden adopted kickoff", "onboarding_kickoff", &adoptedTaskID},
		{msgUserReal, sessMikaNotes, "user", "Help me plan", "message", &adoptedTaskID},
		{msgOrdinary, sessOrdinary, "assistant", "Regular reply", "message", nil},
	} {
		if _, err := pool.Exec(ctx, insertMsg, m.id, m.sessID, m.role, m.content, m.messageKind, m.taskID); err != nil {
			t.Fatalf("seed message: %v", err)
		}
	}

	opts := HookOptions{
		BatchSize:    2, // force multiple pages across 3 Mika rows
		AgentTable:   agentTable,
		SessionTable: sessionTable,
		MessageTable: messageTable,
	}

	res, err := Hook(ctx, pool, opts)
	if err != nil {
		t.Fatalf("Hook first run: %v", err)
	}
	if res.AgentsGraduated != 3 || res.KickoffsDeleted != 2 || res.OpeningsConverted != 1 || res.Pages != 2 {
		t.Fatalf("unexpected first-run result: %+v", res)
	}

	// Verify each agent row.
	var inst string
	var sysKey *string
	var archivedAt *time.Time

	if err := pool.QueryRow(ctx, fmt.Sprintf("SELECT instructions, system_key, archived_at FROM %s WHERE id=$1", agentTable), mikaEmptyID).Scan(&inst, &sysKey, &archivedAt); err != nil {
		t.Fatal(err)
	}
	if sysKey != nil || archivedAt != nil || inst != ComposeGraduatedInstructions("Mika", "") {
		t.Fatalf("mikaEmpty mismatch: sysKey=%v archived=%v inst=%q", sysKey, archivedAt, inst)
	}

	if err := pool.QueryRow(ctx, fmt.Sprintf("SELECT instructions, system_key FROM %s WHERE id=$1", agentTable), mikaNotesID).Scan(&inst, &sysKey); err != nil {
		t.Fatal(err)
	}
	if sysKey != nil || inst != ComposeGraduatedInstructions("Nova", "Always reply in Japanese.") {
		t.Fatalf("mikaNotes mismatch: sysKey=%v inst=%q", sysKey, inst)
	}

	if err := pool.QueryRow(ctx, fmt.Sprintf("SELECT instructions, system_key, archived_at FROM %s WHERE id=$1", agentTable), mikaArchivedID).Scan(&inst, &sysKey, &archivedAt); err != nil {
		t.Fatal(err)
	}
	if sysKey != nil || archivedAt == nil || inst != ComposeGraduatedInstructions("Mika", "Old note") {
		t.Fatalf("mikaArchived mismatch: sysKey=%v archived=%v", sysKey, archivedAt)
	}

	// Builder carrier and ordinary agent must remain untouched.
	if err := pool.QueryRow(ctx, fmt.Sprintf("SELECT instructions, system_key FROM %s WHERE id=$1", agentTable), builderCarrierID).Scan(&inst, &sysKey); err != nil {
		t.Fatal(err)
	}
	if sysKey == nil || *sysKey != "agent_builder:flow-1" || inst != "" {
		t.Fatalf("builder carrier was altered: sysKey=%v inst=%q", sysKey, inst)
	}

	if err := pool.QueryRow(ctx, fmt.Sprintf("SELECT instructions, system_key FROM %s WHERE id=$1", agentTable), ordinaryID).Scan(&inst, &sysKey); err != nil {
		t.Fatal(err)
	}
	if sysKey != nil || inst != "Custom prompt" {
		t.Fatalf("ordinary agent was altered: sysKey=%v inst=%q", sysKey, inst)
	}

	// Verify chat messages: kickoffs deleted, opening converted to message, others untouched.
	var count int
	if err := pool.QueryRow(ctx, fmt.Sprintf("SELECT count(*) FROM %s WHERE message_kind IN ('onboarding_kickoff', 'onboarding_opening')", messageTable)).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected 0 remaining onboarding messages, got %d", count)
	}

	var openingKind, openingContent string
	if err := pool.QueryRow(ctx, fmt.Sprintf("SELECT message_kind, content FROM %s WHERE id=$1", messageTable), msgOpening).Scan(&openingKind, &openingContent); err != nil {
		t.Fatal(err)
	}
	if openingKind != "message" || openingContent != "Welcome!" {
		t.Fatalf("opening message mismatch: kind=%q content=%q", openingKind, openingContent)
	}

	if err := pool.QueryRow(ctx, fmt.Sprintf("SELECT count(*) FROM %s WHERE id = ANY($1::uuid[])", messageTable), []uuid.UUID{msgUserReal, msgOrdinary}).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 2 {
		t.Fatalf("expected ordinary messages preserved, got %d", count)
	}

	// Second run must be a complete no-op (idempotent).
	res2, err := Hook(ctx, pool, opts)
	if err != nil {
		t.Fatalf("Hook second run: %v", err)
	}
	if res2.AgentsGraduated != 0 || res2.KickoffsDeleted != 0 || res2.OpeningsConverted != 0 || res2.Pages != 0 {
		t.Fatalf("expected idempotent no-op on second run, got %+v", res2)
	}
}

func ptr[T any](v T) *T { return &v }
