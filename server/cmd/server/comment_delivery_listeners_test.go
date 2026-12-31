package main

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestCommentDeliveryWakeupOnTerminalTask(t *testing.T) {
	bus := events.New()
	registerCommentDeliveryWakeups(bus, db.New(testPool))
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM comment_delivery_obligation WHERE issue_id = $1`, issueID)
		cleanupTestIssue(t, issueID)
	})
	const (
		agentID = "00000000-0000-4000-8000-00000000c1a1"
		otherID = "00000000-0000-4000-8000-00000000c1a2"
	)
	park := func() {
		t.Helper()
		if _, err := testPool.Exec(context.Background(), `
			INSERT INTO comment_delivery_obligation (workspace_id, issue_id, comment_id, agent_id, comment_revision, comment_content, input_updated_at, actor_type, next_attempt_at)
			SELECT $1, $2, gen_random_uuid(), a, 1, 'input', now(), 'member', now() + interval '5 minutes'
			FROM unnest(ARRAY[$3::uuid, $4::uuid]) a
			ON CONFLICT DO NOTHING`, testWorkspaceID, issueID, agentID, otherID); err != nil {
			t.Fatalf("park obligations: %v", err)
		}
		if _, err := testPool.Exec(context.Background(), `UPDATE comment_delivery_obligation SET next_attempt_at = now() + interval '5 minutes' WHERE issue_id = $1`, issueID); err != nil {
			t.Fatalf("park obligations: %v", err)
		}
	}
	due := func(agent string) bool {
		t.Helper()
		var due bool
		if err := testPool.QueryRow(context.Background(),
			`SELECT bool_and(next_attempt_at <= now()) FROM comment_delivery_obligation WHERE issue_id = $1 AND agent_id = $2`, issueID, agent).Scan(&due); err != nil {
			t.Fatalf("read obligation: %v", err)
		}
		return due
	}

	for _, eventType := range []string{protocol.EventTaskCompleted, protocol.EventTaskFailed, protocol.EventTaskCancelled} {
		park()
		// A chat task carries no issue and wakes nothing.
		bus.Publish(events.Event{Type: eventType, WorkspaceID: testWorkspaceID, Payload: map[string]any{
			"task_id": "00000000-0000-4000-8000-00000000c1b0", "agent_id": agentID, "issue_id": "",
		}})
		if due(agentID) {
			t.Fatalf("%s without an issue woke input", eventType)
		}
		bus.Publish(events.Event{Type: eventType, WorkspaceID: testWorkspaceID, Payload: map[string]any{
			"task_id": "00000000-0000-4000-8000-00000000c1b1", "agent_id": agentID, "issue_id": issueID,
		}})
		if !due(agentID) {
			t.Fatalf("%s did not wake the agent's waiting input", eventType)
		}
		if due(otherID) {
			t.Fatalf("%s woke another agent's input on the issue", eventType)
		}
	}
}
