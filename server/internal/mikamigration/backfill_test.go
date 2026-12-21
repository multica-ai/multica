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

func setupIsolatedFixture(t *testing.T) (*pgxpool.Pool, HookOptions, string, string, string) {
	t.Helper()

	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		t.Skip("DATABASE_URL not set")
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect db: %v", err)
	}
	// Register pool.Close FIRST so LIFO t.Cleanup drops the schema while the
	// pool is still open, then closes the pool.
	t.Cleanup(pool.Close)

	schema := fmt.Sprintf("mika_grad_test_%d_%d", time.Now().UnixNano(), rand.Uint32())
	schemaIdent := pgx.Identifier{schema}.Sanitize()
	if _, err := pool.Exec(ctx, "CREATE SCHEMA "+schemaIdent); err != nil {
		t.Fatalf("create schema: %v", err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), "DROP SCHEMA IF EXISTS "+schemaIdent+" CASCADE"); err != nil {
			t.Errorf("drop schema %s: %v", schema, err)
		}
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
		CREATE INDEX idx_test_legacy_mika ON %s (id) WHERE kind = 'user' AND system_key = 'mika';
		CREATE INDEX idx_test_legacy_onboarding ON %s (id) WHERE message_kind IN ('onboarding_kickoff', 'onboarding_opening');
	`, agentTable, sessionTable, messageTable, agentTable, messageTable)
	if _, err := pool.Exec(ctx, ddl); err != nil {
		t.Fatalf("create fixture tables: %v", err)
	}

	opts := HookOptions{
		BatchSize:    2, // force multiple pages
		AgentTable:   agentTable,
		SessionTable: sessionTable,
		MessageTable: messageTable,
	}
	return pool, opts, agentTable, sessionTable, messageTable
}

func TestHookGraduatesMikaAndCleansMessages(t *testing.T) {
	ctx := context.Background()
	pool, opts, agentTable, sessionTable, messageTable := setupIsolatedFixture(t)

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
	if res2.AgentsGraduated != 0 || res2.KickoffsDeleted != 0 || res2.OpeningsConverted != 0 || res2.Pages != 0 || res2.MessagePages != 0 {
		t.Fatalf("expected idempotent no-op on second run, got %+v", res2)
	}
}

// TestHookDrainsLateCommittedMessagesAndNewLegacyMika verifies both rolling
// upgrade interleavings:
//  1. An old transaction started before Hook commits onboarding_kickoff and
//     onboarding_opening AFTER the agent's system_key was already cleared;
//     Pass 2 drains them independently by message_kind.
//  2. An old pod creates a brand-new Mika agent (kind='user', system_key='mika')
//     plus onboarding messages AFTER Hook already ran; a subsequent drain pass
//     graduates the new Mika and cleans its messages.
func TestHookDrainsLateCommittedMessagesAndNewLegacyMika(t *testing.T) {
	ctx := context.Background()
	pool, opts, agentTable, sessionTable, messageTable := setupIsolatedFixture(t)

	existingMikaID := uuid.New()
	existingSessionID := uuid.New()
	if _, err := pool.Exec(ctx, fmt.Sprintf(
		`INSERT INTO %s (id, name, instructions, kind, system_key) VALUES ($1, 'Mika', '', 'user', 'mika')`,
		agentTable,
	), existingMikaID); err != nil {
		t.Fatalf("seed existing mika: %v", err)
	}
	if _, err := pool.Exec(ctx, fmt.Sprintf(
		`INSERT INTO %s (id, agent_id) VALUES ($1, $2)`,
		sessionTable,
	), existingSessionID, existingMikaID); err != nil {
		t.Fatalf("seed existing session: %v", err)
	}

	// Start an old onboarding transaction BEFORE Hook runs, hold it open across
	// Hook's graduation of existingMikaID, then commit after system_key is NULL.
	lateTx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin late tx: %v", err)
	}
	defer lateTx.Rollback(ctx)

	lateKickoffID := uuid.New()
	lateOpeningID := uuid.New()
	if _, err := lateTx.Exec(ctx, fmt.Sprintf(
		`INSERT INTO %s (id, chat_session_id, role, content, message_kind) VALUES ($1,$2,'user','late hidden kickoff','onboarding_kickoff')`,
		messageTable,
	), lateKickoffID, existingSessionID); err != nil {
		t.Fatalf("insert late kickoff: %v", err)
	}
	if _, err := lateTx.Exec(ctx, fmt.Sprintf(
		`INSERT INTO %s (id, chat_session_id, role, content, message_kind) VALUES ($1,$2,'assistant','Late welcome','onboarding_opening')`,
		messageTable,
	), lateOpeningID, existingSessionID); err != nil {
		t.Fatalf("insert late opening: %v", err)
	}

	// First Hook run graduates existingMikaID (system_key -> NULL), unable to see
	// the uncommitted lateTx rows yet.
	res1, err := Hook(ctx, pool, opts)
	if err != nil {
		t.Fatalf("Hook initial run: %v", err)
	}
	if res1.AgentsGraduated != 1 || res1.KickoffsDeleted != 0 || res1.OpeningsConverted != 0 {
		t.Fatalf("unexpected initial run result: %+v", res1)
	}

	// Late transaction commits AFTER existingMikaID already has system_key=NULL.
	if err := lateTx.Commit(ctx); err != nil {
		t.Fatalf("commit late tx: %v", err)
	}

	// Independent message-kind pass must drain both rows even though 0 agents
	// still have system_key='mika'.
	res2, err := Hook(ctx, pool, opts)
	if err != nil {
		t.Fatalf("Hook late-commit drain: %v", err)
	}
	if res2.AgentsGraduated != 0 || res2.KickoffsDeleted != 1 || res2.OpeningsConverted != 1 || res2.MessagePages != 1 {
		t.Fatalf("expected independent message drain (0 agents, 1 kickoff, 1 opening), got %+v", res2)
	}

	var remainingKickoffs int
	if err := pool.QueryRow(ctx, fmt.Sprintf(`SELECT count(*) FROM %s WHERE id = $1`, messageTable), lateKickoffID).Scan(&remainingKickoffs); err != nil {
		t.Fatal(err)
	}
	if remainingKickoffs != 0 {
		t.Fatalf("late kickoff survived drain: count=%d", remainingKickoffs)
	}
	var convertedKind string
	if err := pool.QueryRow(ctx, fmt.Sprintf(`SELECT message_kind FROM %s WHERE id = $1`, messageTable), lateOpeningID).Scan(&convertedKind); err != nil {
		t.Fatal(err)
	}
	if convertedKind != "message" {
		t.Fatalf("late opening kind = %q, want message", convertedKind)
	}

	// Now simulate an old server pod creating a brand-new Mika + onboarding
	// messages AFTER initial migration already finished.
	newOldPodMikaID := uuid.New()
	newOldPodSessionID := uuid.New()
	newOldPodKickoffID := uuid.New()
	newOldPodOpeningID := uuid.New()
	if _, err := pool.Exec(ctx, fmt.Sprintf(
		`INSERT INTO %s (id, name, instructions, kind, system_key) VALUES ($1, 'Mika', '', 'user', 'mika')`,
		agentTable,
	), newOldPodMikaID); err != nil {
		t.Fatalf("insert old-pod mika: %v", err)
	}
	if _, err := pool.Exec(ctx, fmt.Sprintf(
		`INSERT INTO %s (id, agent_id) VALUES ($1, $2)`,
		sessionTable,
	), newOldPodSessionID, newOldPodMikaID); err != nil {
		t.Fatalf("insert old-pod session: %v", err)
	}
	if _, err := pool.Exec(ctx, fmt.Sprintf(
		`INSERT INTO %s (id, chat_session_id, role, content, message_kind) VALUES
		 ($1,$2,'user','old pod hidden kickoff','onboarding_kickoff'),
		 ($3,$2,'assistant','Old pod welcome','onboarding_opening')`,
		messageTable,
	), newOldPodKickoffID, newOldPodSessionID, newOldPodOpeningID); err != nil {
		t.Fatalf("insert old-pod messages: %v", err)
	}

	res3, err := Hook(ctx, pool, opts)
	if err != nil {
		t.Fatalf("Hook old-pod drain: %v", err)
	}
	if res3.AgentsGraduated != 1 || res3.KickoffsDeleted != 1 || res3.OpeningsConverted != 1 {
		t.Fatalf("expected old-pod mika + messages drained, got %+v", res3)
	}

	var inst string
	var sysKey *string
	if err := pool.QueryRow(ctx, fmt.Sprintf(`SELECT instructions, system_key FROM %s WHERE id = $1`, agentTable), newOldPodMikaID).Scan(&inst, &sysKey); err != nil {
		t.Fatal(err)
	}
	if sysKey != nil || inst != ComposeGraduatedInstructions("Mika", "") {
		t.Fatalf("old-pod mika not graduated properly: sysKey=%v inst=%q", sysKey, inst)
	}

	// Final steady-state check is a complete no-op.
	res4, err := Hook(ctx, pool, opts)
	if err != nil {
		t.Fatalf("Hook steady-state run: %v", err)
	}
	if res4.AgentsGraduated != 0 || res4.KickoffsDeleted != 0 || res4.OpeningsConverted != 0 {
		t.Fatalf("expected zero steady-state changes, got %+v", res4)
	}
}

func ptr[T any](v T) *T { return &v }
