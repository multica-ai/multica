package main

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The error Claude Code reported on a session whose transcript outgrew the
// model. Daemons older than the classifier rule store it as agent_error.unknown,
// which is on no resume blacklist, so only the text guard keeps the next
// follow-up from resuming the same session.
const inputTokenOverflowError = "API Error: 400 This request has ~1234567 input tokens, but claude-opus-5-5 supports up to 1000000 tokens."

// A per-minute quota worded with the same counts is a rate limit to wait out.
const inputTokenPerMinuteError = "This request has 1500000 input tokens, but your plan supports up to 1000000 tokens per minute"

func TestGetLastTaskSessionExcludesInputTokenOverflow(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}

	issueID, agentID, runtimeID := setupRerunTestFixture(t)
	t.Cleanup(func() { cleanupRerunFixture(t, issueID) })

	ctx := context.Background()
	if _, err := testPool.Exec(ctx, `
		INSERT INTO agent_task_queue (agent_id, runtime_id, issue_id, status, priority, started_at, completed_at, session_id, work_dir, failure_reason, error)
		VALUES ($1, $2, $3, 'failed', 0, now() - interval '1 minute', now() - interval '1 minute', 'OVERFULL-SESSION', '/tmp/overfull', 'agent_error.unknown', $4)
	`, agentID, runtimeID, issueID, inputTokenOverflowError); err != nil {
		t.Fatalf("insert overflowed task: %v", err)
	}

	prior, err := db.New(testPool).GetLastTaskSession(ctx, db.GetLastTaskSessionParams{
		AgentID: pgtype.UUID{Bytes: parseUUIDBytes(agentID), Valid: true},
		IssueID: pgtype.UUID{Bytes: parseUUIDBytes(issueID), Valid: true},
	})
	requireSessionExcluded(t, prior.SessionID, err)
}

func TestGetLastTaskSessionKeepsSessionOnPerMinuteTokenQuota(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}

	issueID, agentID, runtimeID := setupRerunTestFixture(t)
	t.Cleanup(func() { cleanupRerunFixture(t, issueID) })

	ctx := context.Background()
	if _, err := testPool.Exec(ctx, `
		INSERT INTO agent_task_queue (agent_id, runtime_id, issue_id, status, priority, started_at, completed_at, session_id, work_dir, failure_reason, error)
		VALUES ($1, $2, $3, 'failed', 0, now() - interval '1 minute', now() - interval '1 minute', 'HEALTHY-QUOTA', '/tmp/healthy', 'agent_error.unknown', $4)
	`, agentID, runtimeID, issueID, inputTokenPerMinuteError); err != nil {
		t.Fatalf("insert task: %v", err)
	}

	prior, err := db.New(testPool).GetLastTaskSession(ctx, db.GetLastTaskSessionParams{
		AgentID: pgtype.UUID{Bytes: parseUUIDBytes(agentID), Valid: true},
		IssueID: pgtype.UUID{Bytes: parseUUIDBytes(issueID), Valid: true},
	})
	if err != nil {
		t.Fatalf("GetLastTaskSession failed: %v", err)
	}
	if !prior.SessionID.Valid || prior.SessionID.String != "HEALTHY-QUOTA" {
		t.Fatalf("a per-minute quota must not retire the session, got %+v", prior.SessionID)
	}
}

func TestGetLastChatTaskSessionExcludesInputTokenOverflow(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}

	_, agentID, runtimeID := setupRerunTestFixture(t)
	chatSessionID := newPoisonTestChatSession(t, agentID, runtimeID, "poison-input-tokens")
	ctx := context.Background()

	if _, err := testPool.Exec(ctx, `
		INSERT INTO agent_task_queue (agent_id, runtime_id, chat_session_id, status, priority, started_at, completed_at, session_id, work_dir, failure_reason, error)
		VALUES ($1, $2, $3, 'failed', 0, now() - interval '1 minute', now() - interval '1 minute', 'OVERFULL-CHAT', '/tmp/chat', 'agent_error.unknown', $4)
	`, agentID, runtimeID, chatSessionID, inputTokenOverflowError); err != nil {
		t.Fatalf("insert overflowed task: %v", err)
	}

	prior, err := db.New(testPool).GetLastChatTaskSession(ctx, lastChatTaskSessionParams(chatSessionID))
	requireSessionExcluded(t, prior.SessionID, err)
}
