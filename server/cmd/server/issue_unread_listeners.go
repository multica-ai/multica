package main

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// registerIssueUnreadListeners marks an issue unread for its subscribed members
// when autonomous work on it ends in failure (MUL-10815), and tells each of them
// so their sidebar refetches. Retry-pending and delegated-recovery failures stay
// quiet. Completed runs are marked by settleCompletedTask, which shares one
// active-work check with turn settlement (MUL-10967).
func registerIssueUnreadListeners(bus *events.Bus, queries *db.Queries) {
	ctx := context.Background()

	bus.Subscribe(protocol.EventTaskFailed, func(e events.Event) {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			return
		}
		if retryPending, _ := payload["retry_pending"].(bool); retryPending {
			return
		}
		issueID, _ := payload["issue_id"].(string)
		issueUUID, err := util.ParseUUID(issueID)
		if err != nil {
			return
		}
		agentID, _ := payload["agent_id"].(string)
		taskID, _ := payload["task_id"].(string)
		taskUUID := optionalUUID(taskID)
		if taskUUID.Valid {
			if hasRecovery, err := queries.TaskHasActiveDelegatedRecovery(ctx, taskUUID); err != nil {
				slog.Warn("issue unread: check delegated recovery failed; marking",
					"issue_id", issueID, "task_id", taskID, "error", err)
			} else if hasRecovery {
				return
			}
		}
		publishIssueUnread(ctx, bus, queries, issueUUID, issueID, "failed", optionalUUID(agentID), agentID, taskUUID)
	})
}

// markIssueUnreadForCompletedRun marks the issue unread once a completed run
// leaves no active work behind. The caller has already skipped wakeup
// check-ins and issues that still have active work.
func markIssueUnreadForCompletedRun(ctx context.Context, bus *events.Bus, queries *db.Queries, e events.Event, issueUUID pgtype.UUID, completedTask *db.AgentTaskQueue, taskUUID pgtype.UUID) {
	payload, _ := e.Payload.(map[string]any)
	agentID, _ := payload["agent_id"].(string)
	// When a squad leader finishes quietly with no_action on a worker's
	// report, attribute the unread dot to the worker's run so opening the
	// issue from the sidebar jumps straight to that report.
	if completedTask != nil && completedTask.IsLeaderTask && completedTask.TriggerCommentID.Valid {
		if noAction, err := service.HasSquadLeaderNoActionEvaluationForTask(ctx, queries, *completedTask); err == nil && noAction {
			if wsUUID, parseErr := util.ParseUUID(e.WorkspaceID); parseErr == nil {
				if trigger, err := queries.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
					ID:          completedTask.TriggerCommentID,
					WorkspaceID: wsUUID,
				}); err == nil && !trigger.DeletedAt.Valid && trigger.AuthorType == "agent" && trigger.AuthorID != completedTask.AgentID {
					agentID = util.UUIDToString(trigger.AuthorID)
					if trigger.SourceTaskID.Valid {
						taskUUID = trigger.SourceTaskID
					}
				}
			}
		}
	}

	publishIssueUnread(ctx, bus, queries, issueUUID, util.UUIDToString(issueUUID), "completed", optionalUUID(agentID), agentID, taskUUID)
}

func markIssueUnreadForComment(ctx context.Context, bus *events.Bus, queries *db.Queries, issueUUID pgtype.UUID, comment db.Comment) {
	agentID := util.UUIDToString(comment.AuthorID)
	publishIssueUnread(ctx, bus, queries, issueUUID, util.UUIDToString(issueUUID), "completed", comment.AuthorID, agentID, comment.SourceTaskID)
}

func publishIssueUnread(ctx context.Context, bus *events.Bus, queries *db.Queries, issueUUID pgtype.UUID, issueID, outcome string, agentUUID pgtype.UUID, agentID string, taskUUID pgtype.UUID) {
	rows, err := queries.MarkIssueUnreadForSubscribers(ctx, db.MarkIssueUnreadForSubscribersParams{
		Outcome: outcome,
		AgentID: agentUUID,
		TaskID:  taskUUID,
		IssueID: issueUUID,
	})
	if err != nil {
		slog.Error("issue unread: failed to mark subscribers", "issue_id", issueID, "error", err)
		return
	}
	for _, row := range rows {
		workspaceID := util.UUIDToString(row.WorkspaceID)
		bus.Publish(events.Event{
			Type:        protocol.EventIssueUnreadChanged,
			WorkspaceID: workspaceID,
			ActorType:   "agent",
			ActorID:     agentID,
			Payload: map[string]any{
				"workspace_id": workspaceID,
				"recipient_id": util.UUIDToString(row.UserID),
				"issue_id":     issueID,
				"unread":       true,
			},
		})
	}
}
