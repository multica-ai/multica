package service

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestPublishAgentStatusMarksStatusOnly(t *testing.T) {
	bus := events.New()
	var received []events.Event
	bus.Subscribe(protocol.EventAgentStatus, func(e events.Event) {
		received = append(received, e)
	})

	wsID := "11111111-1111-1111-1111-111111111111"
	agentID := "22222222-2222-2222-2222-222222222222"
	runtimeID := "33333333-3333-3333-3333-333333333333"
	updatedAt := time.Date(2026, 12, 18, 6, 0, 0, 0, time.UTC)

	svc := &TaskService{Bus: bus}
	svc.publishAgentStatus(db.Agent{
		ID:          util.MustParseUUID(agentID),
		WorkspaceID: util.MustParseUUID(wsID),
		RuntimeID:   util.MustParseUUID(runtimeID),
		Name:        "Worker",
		Status:      "working",
		UpdatedAt:   pgtype.Timestamptz{Time: updatedAt, Valid: true},
	})

	if len(received) != 1 {
		t.Fatalf("expected 1 agent:status event, got %d", len(received))
	}
	event := received[0]
	if event.WorkspaceID != wsID {
		t.Fatalf("workspace_id = %q, want %q", event.WorkspaceID, wsID)
	}
	payload, ok := event.Payload.(map[string]any)
	if !ok {
		t.Fatalf("expected map payload, got %T", event.Payload)
	}
	if statusOnly, _ := payload["status_only"].(bool); !statusOnly {
		t.Fatalf("expected status_only=true in payload, got %v", payload["status_only"])
	}
	agentMap, ok := payload["agent"].(map[string]any)
	if !ok {
		t.Fatalf("expected agent map in payload, got %T", payload["agent"])
	}
	if agentMap["id"] != agentID {
		t.Fatalf("agent.id = %v, want %q", agentMap["id"], agentID)
	}
	if agentMap["status"] != "working" {
		t.Fatalf("agent.status = %v, want %q", agentMap["status"], "working")
	}
	if agentMap["updated_at"] != util.TimestampToString(pgtype.Timestamptz{Time: updatedAt, Valid: true}) {
		t.Fatalf("agent.updated_at = %v, want %q", agentMap["updated_at"], util.TimestampToString(pgtype.Timestamptz{Time: updatedAt, Valid: true}))
	}
}
