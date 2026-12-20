package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func registerProjectFlowbackListeners(ctx context.Context, bus *events.Bus, svc *service.ProjectFlowbackService) {
	if bus == nil || svc == nil {
		return
	}

	bus.Subscribe(protocol.EventIssueUpdated, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		statusChanged, _ := payload["status_changed"].(bool)
		if !statusChanged {
			return
		}
		issueID, newStatus, ok := autopilotIssueIDAndStatus(payload["issue"])
		if !ok {
			return
		}
		prevStatus, _ := payload["prev_status"].(string)
		sourceTaskStr, _ := payload["source_task_id"].(string)

		go func() {
			runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			issue, err := svc.Queries.GetIssue(runCtx, parseUUID(issueID))
			if err != nil {
				return
			}
			var actorUUID pgtype.UUID
			if e.ActorID != "" {
				actorUUID = parseUUID(e.ActorID)
			}
			var srcTaskUUID pgtype.UUID
			if sourceTaskStr != "" {
				srcTaskUUID = parseUUID(sourceTaskStr)
			}
			if err := svc.HandleIssueStatusChanged(runCtx, issue, prevStatus, newStatus, e.ActorType, actorUUID, srcTaskUUID); err != nil {
				slog.Warn("project flowback handle issue status failed", "issue_id", issueID, "error", err)
			}
		}()
	})

	// When a Project main chat turn settles, drain any flowback events that
	// were coalesced while it was running.
	drainOnSettle := func(e events.Event) {
		if e.ChatSessionID == "" || e.WorkspaceID == "" {
			return
		}
		go func() {
			runCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			wsUUID := parseUUID(e.WorkspaceID)
			proj, err := svc.Queries.GetProjectByChatSessionID(runCtx, db.GetProjectByChatSessionIDParams{
				WorkspaceID:   wsUUID,
				ChatSessionID: parseUUID(e.ChatSessionID),
			})
			if err != nil {
				return
			}
			if err := svc.ProcessProjectFlowback(runCtx, proj.ID, proj.WorkspaceID); err != nil {
				slog.Warn("project flowback drain on settle failed", "project_id", proj.ID, "error", err)
			}
		}()
	}
	bus.Subscribe(protocol.EventTaskCompleted, drainOnSettle)
	bus.Subscribe(protocol.EventTaskFailed, drainOnSettle)
	bus.Subscribe(protocol.EventTaskCancelled, drainOnSettle)

	// 30s fallback sweeper for any coalesced flowbacks.
	go func() {
		ticker := time.NewTicker(30 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				sweepCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
				svc.SweepPending(sweepCtx)
				cancel()
			}
		}
	}()
}
