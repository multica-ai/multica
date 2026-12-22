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
//
// When turn settlement just delivered a final squad_result comment (`settled`),
// every active member subscriber is marked unread attributed to that settled
// comment. Otherwise, when the completed run only produced a recipient-scoped
// boundary comment (directed @member without @all, an addressed agent_question,
// or an explicit @agent/@squad handoff), only the named recipients and verbose
// squad_handoffs="all" subscribers are marked unread so quiet bystanders do not
// see a phantom completion dot (MUL-11687).
func markIssueUnreadForCompletedRun(
	ctx context.Context,
	bus *events.Bus,
	queries *db.Queries,
	e events.Event,
	issueUUID pgtype.UUID,
	completedTask *db.AgentTaskQueue,
	taskUUID pgtype.UUID,
	settled *db.Comment,
	settleFailed bool,
) {
	if settled != nil {
		attrTask := settled.SourceTaskID
		if !attrTask.Valid {
			attrTask = taskUUID
		}
		publishIssueUnread(ctx, bus, queries, issueUUID, util.UUIDToString(issueUUID), "completed", settled.AuthorID, util.UUIDToString(settled.AuthorID), attrTask)
		return
	}

	payload, _ := e.Payload.(map[string]any)
	agentID, _ := payload["agent_id"].(string)
	var scopedComment *db.Comment

	if wsUUID, parseErr := util.ParseUUID(e.WorkspaceID); parseErr == nil {
		if completedTask != nil && completedTask.ID.Valid {
			if latest, err := queries.LatestLiveAgentCommentForTask(ctx, db.LatestLiveAgentCommentForTaskParams{
				IssueID:     issueUUID,
				WorkspaceID: wsUUID,
				TaskID:      completedTask.ID,
			}); err == nil {
				scopedComment = &latest
			}
		}

		// When a squad leader finishes quietly with no_action on a worker's
		// report, attribute the unread dot to the worker's run so opening the
		// issue from the sidebar jumps straight to that report.
		if scopedComment == nil && completedTask != nil && completedTask.IsLeaderTask && completedTask.TriggerCommentID.Valid {
			if noAction, err := service.HasSquadLeaderNoActionEvaluationForTask(ctx, queries, *completedTask); err == nil && noAction {
				if trigger, err := queries.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
					ID:          completedTask.TriggerCommentID,
					WorkspaceID: wsUUID,
				}); err == nil && !trigger.DeletedAt.Valid && trigger.AuthorType == "agent" && trigger.AuthorID != completedTask.AgentID {
					scopedComment = &trigger
					agentID = util.UUIDToString(trigger.AuthorID)
					if trigger.SourceTaskID.Valid {
						taskUUID = trigger.SourceTaskID
					}
				}
			}
		}
	}

	if !settleFailed && scopedComment != nil {
		if targetIDs, scoped := unreadRecipientScope(ctx, queries, e.WorkspaceID, util.UUIDToString(issueUUID), *scopedComment); scoped {
			publishIssueUnreadForSelected(ctx, bus, queries, issueUUID, util.UUIDToString(issueUUID), "completed", optionalUUID(agentID), agentID, taskUUID, targetIDs)
			return
		}
	}

	publishIssueUnread(ctx, bus, queries, issueUUID, util.UUIDToString(issueUUID), "completed", optionalUUID(agentID), agentID, taskUUID)
}

func unreadRecipientScope(ctx context.Context, queries *db.Queries, workspaceID, issueID string, comment db.Comment) ([]pgtype.UUID, bool) {
	mentions := parseMentions(comment.Content)
	if hasAllMention(mentions) {
		return nil, false
	}
	targeted := targetedMemberIDs(mentions, util.UUIDToString(comment.AuthorID))
	agentHandoff := hasAgentMention(mentions)
	isQuestion := isAgentQuestionPayload(comment.Question)
	var questionRecipient string
	if isQuestion {
		var parentID, sourceTaskID string
		if comment.ParentID.Valid {
			parentID = util.UUIDToString(comment.ParentID)
		}
		if comment.SourceTaskID.Valid {
			sourceTaskID = util.UUIDToString(comment.SourceTaskID)
		}
		questionRecipient = agentQuestionRecipient(ctx, queries, workspaceID, issueID, parentID, sourceTaskID)
	}

	if len(targeted) == 0 && questionRecipient == "" && !agentHandoff {
		return nil, false
	}

	targetSet := make(map[string]struct{}, len(targeted)+1)
	for id := range targeted {
		targetSet[id] = struct{}{}
	}
	if questionRecipient != "" {
		targetSet[questionRecipient] = struct{}{}
	}
	targetIDs := make([]pgtype.UUID, 0, len(targetSet))
	for id := range targetSet {
		if parsed, err := util.ParseUUID(id); err == nil {
			targetIDs = append(targetIDs, parsed)
		}
	}
	return targetIDs, true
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
		emitIssueUnreadChanged(bus, util.UUIDToString(row.WorkspaceID), util.UUIDToString(row.UserID), issueID, agentID)
	}
}

func publishIssueUnreadForSelected(ctx context.Context, bus *events.Bus, queries *db.Queries, issueUUID pgtype.UUID, issueID, outcome string, agentUUID pgtype.UUID, agentID string, taskUUID pgtype.UUID, targetIDs []pgtype.UUID) {
	if targetIDs == nil {
		targetIDs = []pgtype.UUID{}
	}
	rows, err := queries.MarkIssueUnreadForSelectedSubscribers(ctx, db.MarkIssueUnreadForSelectedSubscribersParams{
		Outcome:       outcome,
		AgentID:       agentUUID,
		TaskID:        taskUUID,
		IssueID:       issueUUID,
		TargetUserIds: targetIDs,
	})
	if err != nil {
		slog.Error("issue unread: failed to mark selected subscribers", "issue_id", issueID, "error", err)
		return
	}
	for _, row := range rows {
		emitIssueUnreadChanged(bus, util.UUIDToString(row.WorkspaceID), util.UUIDToString(row.UserID), issueID, agentID)
	}
}

func emitIssueUnreadChanged(bus *events.Bus, workspaceID, recipientID, issueID, agentID string) {
	bus.Publish(events.Event{
		Type:        protocol.EventIssueUnreadChanged,
		WorkspaceID: workspaceID,
		ActorType:   "agent",
		ActorID:     agentID,
		Payload: map[string]any{
			"workspace_id": workspaceID,
			"recipient_id": recipientID,
			"issue_id":     issueID,
			"unread":       true,
		},
	})
}
