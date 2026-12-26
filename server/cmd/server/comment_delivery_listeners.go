package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// registerCommentDeliveryWakeups makes accepted comment input that waits on an
// agent's task due as soon as one of that agent's tasks on the issue ends. The
// obligation drainer then settles or replays it on its next tick, while input
// whose task is still active stays parked on its backoff (MUL-11590). Terminal
// task events are published after their transaction commits.
func registerCommentDeliveryWakeups(bus *events.Bus, queries *db.Queries) {
	wake := func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		issueID, _ := payload["issue_id"].(string)
		agentID, _ := payload["agent_id"].(string)
		issueUUID, err := util.ParseUUID(issueID)
		if err != nil {
			return // not an issue task
		}
		agentUUID, err := util.ParseUUID(agentID)
		if err != nil {
			return
		}
		// Best effort: the backoff still bounds a lost wakeup.
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := queries.WakeCommentDeliveryObligations(ctx, db.WakeCommentDeliveryObligationsParams{
			IssueID: issueUUID, AgentID: agentUUID,
		}); err != nil {
			slog.Warn("wake comment delivery obligations failed", "issue_id", issueID, "agent_id", agentID, "error", err)
		}
	}
	bus.Subscribe(protocol.EventTaskCompleted, wake)
	bus.Subscribe(protocol.EventTaskFailed, wake)
	bus.Subscribe(protocol.EventTaskCancelled, wake)
}
