package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/attribution"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

var (
	// ErrReassignSameAgent rejects switching a queued task to its current agent.
	ErrReassignSameAgent = errors.New("task is already queued for this agent")
	// ErrReassignUnsupportedTask rejects non-issue, quick-create, or triage tasks.
	ErrReassignUnsupportedTask = errors.New("only queued issue tasks can be reassigned")
	// ErrReassignTargetUnavailable rejects archived or unbound target agents.
	ErrReassignTargetUnavailable = errors.New("target agent is unavailable")
	// ErrReassignTargetPendingSlotTaken reports that the target agent already
	// has a dispatched/non-mergeable pending task for the same issue thread.
	ErrReassignTargetPendingSlotTaken = errors.New("target agent already has a pending run for this thread")
)

// ReassignQueuedTaskResult describes the outcome of switching a queued issue
// task to another agent.
type ReassignQueuedTaskResult struct {
	CancelledTask   db.AgentTaskQueue
	Task            db.AgentTaskQueue
	Coalesced       bool
	AssigneeUpdated bool
	PrevIssue       *db.Issue
	UpdatedIssue    *db.Issue
}

func taskHasWakeupID(rawContext []byte) bool {
	if len(rawContext) == 0 {
		return false
	}
	var ctx struct {
		WakeupID string `json:"wakeup_id"`
	}
	return json.Unmarshal(rawContext, &ctx) == nil && ctx.WakeupID != ""
}

func isDirectAssignQueuedTask(source db.AgentTaskQueue, issue db.Issue) bool {
	if source.TriggerCommentID.Valid || len(source.CoalescedCommentIds) > 0 || taskHasWakeupID(source.Context) {
		return false
	}
	if issue.AssigneeType.String == "agent" && issue.AssigneeID.Valid && issue.AssigneeID == source.AgentID {
		return true
	}
	if issue.AssigneeType.String == "squad" && issue.AssigneeID.Valid && source.SquadID.Valid && issue.AssigneeID == source.SquadID {
		return true
	}
	return false
}

// ReassignQueuedIssueTask atomically cancels a still-queued issue task and
// hands its work to targetAgentID in a single transaction.
//
// Invariants:
//   - Only tasks still in `queued` state can be switched; a task claimed by a
//     daemon before the lock returns ErrTaskNoLongerQueued without cancelling it.
//   - Squad provenance (squad_id / is_leader_task) is stripped when handing off
//     to an independent agent so the replacement never masquerades as a squad run.
//   - Comment-triggered runs keep the original comment plan untouched and leave
//     the issue assignee unchanged; direct-assign runs update the issue assignee
//     to targetAgentID in the same transaction.
//   - If targetAgentID already holds a queued task on the same issue thread, the
//     comment plan folds into it instead of violating the unique pending-slot index.
func (s *TaskService) ReassignQueuedIssueTask(
	ctx context.Context,
	issue db.Issue,
	sourceTaskID pgtype.UUID,
	targetAgentID pgtype.UUID,
	actorUserID pgtype.UUID,
	cancelledBy TaskCancellationActor,
	canInvoke func(agent db.Agent) bool,
) (*ReassignQueuedTaskResult, error) {
	source, err := s.Queries.GetAgentTask(ctx, sourceTaskID)
	if err != nil {
		return nil, fmt.Errorf("load source task: %w", err)
	}
	if !source.IssueID.Valid || source.IssueID != issue.ID {
		return nil, ErrReassignUnsupportedTask
	}
	if source.ChatSessionID.Valid || source.AutopilotRunID.Valid || source.DocID.Valid || IsTriageTask(source) || taskHasWakeupID(source.Context) {
		return nil, ErrReassignUnsupportedTask
	}
	if source.Status != "queued" {
		return nil, ErrTaskNoLongerQueued
	}
	if source.AgentID == targetAgentID {
		return nil, ErrReassignSameAgent
	}

	targetAgent, err := s.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{
		ID:          targetAgentID,
		WorkspaceID: issue.WorkspaceID,
	})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrReassignTargetUnavailable
		}
		return nil, fmt.Errorf("load target agent: %w", err)
	}
	if targetAgent.ArchivedAt.Valid || !targetAgent.RuntimeID.Valid {
		return nil, ErrReassignTargetUnavailable
	}
	if canInvoke != nil && !canInvoke(targetAgent) {
		return nil, ErrRerunInvokeNotAllowed
	}

	// Repair the planned comment list if the original trigger comment was deleted
	// while queued — same repair semantics as RerunIssue.
	var (
		triggerCommentID    pgtype.UUID
		coalescedCommentIDs []pgtype.UUID
	)
	if source.TriggerCommentID.Valid || len(source.CoalescedCommentIds) > 0 {
		coalescedCommentIDs = append([]pgtype.UUID{}, source.CoalescedCommentIds...)
		sourceTriggerLive := source.TriggerCommentID.Valid
		if sourceTriggerLive {
			trigger, err := s.Queries.GetComment(ctx, source.TriggerCommentID)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				return nil, fmt.Errorf("load source trigger comment: %w", err)
			}
			sourceTriggerLive = err == nil && !trigger.DeletedAt.Valid
		}
		if sourceTriggerLive {
			triggerCommentID = source.TriggerCommentID
		} else if len(coalescedCommentIDs) > 0 {
			triggerCommentID, coalescedCommentIDs, err = s.promoteNewestSurvivingComment(ctx, coalescedCommentIDs)
			if err != nil {
				return nil, fmt.Errorf("repair source comment plan: %w", err)
			}
		}
	}

	origin := OriginDerived
	if triggerCommentID.Valid {
		origin = OriginNamed
	}
	if err := guardIssueNotInTriage(ctx, s.Queries, issue.ID, origin); err != nil {
		return nil, err
	}

	// Attribute the reassigned run to the human performing the switch (or the
	// surviving comment's author when applicable), then gate project access and
	// compute the target runtime's MCP overlay before opening the write tx.
	attr := s.attributionForIssueTask(ctx, issue, triggerCommentID, attribution.SourceDelegation, actorUserID)
	attr, err = s.applyAttributionFallback(ctx, attr, targetAgent)
	if err != nil {
		return nil, err
	}
	if err := s.guardRunProjectAccess(ctx, issue, targetAgent, attr.UserID, attr.AccountableUserID); err != nil {
		return nil, err
	}
	runtimeMCPOverlay, err := s.buildRuntimeMCPOverlay(ctx, attr.UserID, targetAgent)
	if err != nil {
		return nil, err
	}
	attrSource, attrDelegatedFrom, attrEvidenceKind, attrEvidenceRef := attributionCreateParams(attr)
	triggerSummary := s.buildCommentTriggerSummary(ctx, issue.WorkspaceID, triggerCommentID)
	if !triggerSummary.Valid && source.TriggerSummary.Valid && !triggerCommentID.Valid {
		triggerSummary = source.TriggerSummary
	}
	headSHA := headShaText(s.ResolveIssueReviewSHA(ctx, issue.ID))
	cancelledBy.Name = util.SanitizeTextForPostgres(cancelledBy.Name)
	verification := s.MergeVerification(ctx, attr, targetAgent.RuntimeID)

	var result ReassignQueuedTaskResult
	err = s.runInTx(ctx, func(qtx *db.Queries) error {
		lockedSource, err := qtx.LockQueuedIssueTaskForReassign(ctx, db.LockQueuedIssueTaskForReassignParams{
			ID:      sourceTaskID,
			IssueID: issue.ID,
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrTaskNoLongerQueued
			}
			return fmt.Errorf("lock source task: %w", err)
		}
		if lockedSource.Status != "queued" {
			return ErrTaskNoLongerQueued
		}
		if taskHasWakeupID(lockedSource.Context) {
			return ErrReassignUnsupportedTask
		}
		if lockedSource.AgentID == targetAgentID {
			return ErrReassignSameAgent
		}

		// Re-union any comments that may have coalesced into the source task
		// between our pre-tx read and acquiring FOR UPDATE so none are lost.
		effectiveTrigger := triggerCommentID
		effectiveCoalesced := append([]pgtype.UUID{}, coalescedCommentIDs...)
		if lockedSource.TriggerCommentID.Valid && lockedSource.TriggerCommentID != source.TriggerCommentID {
			if effectiveTrigger.Valid {
				effectiveCoalesced = append(effectiveCoalesced, effectiveTrigger)
			}
			effectiveTrigger = lockedSource.TriggerCommentID
		}
		if len(lockedSource.CoalescedCommentIds) > 0 {
			seen := make(map[string]struct{}, len(effectiveCoalesced)+1)
			if effectiveTrigger.Valid {
				seen[util.UUIDToString(effectiveTrigger)] = struct{}{}
			}
			for _, id := range effectiveCoalesced {
				if id.Valid {
					seen[util.UUIDToString(id)] = struct{}{}
				}
			}
			for _, id := range lockedSource.CoalescedCommentIds {
				if !id.Valid {
					continue
				}
				key := util.UUIDToString(id)
				if _, ok := seen[key]; !ok {
					seen[key] = struct{}{}
					effectiveCoalesced = append(effectiveCoalesced, id)
				}
			}
		}

		// Try coalescing into an existing queued task for the target agent on the
		// same (issue, thread) first so we never trip the unique pending-slot index.
		merged, mergeErr := qtx.MergeReassignedCommentsIntoQueuedTask(ctx, db.MergeReassignedCommentsIntoQueuedTaskParams{
			IssueID:                 issue.ID,
			AgentID:                 targetAgentID,
			NewTriggerCommentID:     effectiveTrigger,
			ExtraCommentIds:         effectiveCoalesced,
			NewTriggerSummary:       triggerSummary,
			NewOriginatorUserID:     attr.UserID,
			NewAccountableUserID:    attr.AccountableUserID,
			NewOriginatorSource:     attrSource,
			NewDelegatedFromTaskID:  attrDelegatedFrom,
			NewRuleVersionID:        attr.RuleVersionID,
			NewTriggerEvidenceKind:  attrEvidenceKind,
			NewTriggerEvidenceRefID: attrEvidenceRef,
			NewRuntimeMcpOverlay:    runtimeMCPOverlay.Overlay,
			NewRuntimeConnectedApps: runtimeMCPOverlay.ConnectedApps,
			HeadSha:                 headSHA,
			Verification:            verification,
		})
		var targetTask db.AgentTaskQueue
		switch {
		case mergeErr == nil:
			targetTask = merged
			result.Coalesced = true
		case errors.Is(mergeErr, pgx.ErrNoRows):
			created, createErr := qtx.CreateAgentTask(ctx, db.CreateAgentTaskParams{
				ID:                   dbid.NewV7(),
				AgentID:              targetAgentID,
				RuntimeID:            targetAgent.RuntimeID,
				IssueID:              issue.ID,
				Priority:             priorityToInt(issue.Priority),
				TriggerCommentID:     effectiveTrigger,
				CoalescedCommentIds:  effectiveCoalesced,
				TriggerSummary:       triggerSummary,
				ForceFreshSession:    pgtype.Bool{Bool: false, Valid: true},
				IsLeaderTask:         pgtype.Bool{Bool: false, Valid: true},
				HandoffNote:          lockedSource.HandoffNote,
				SquadID:              pgtype.UUID{},
				UsageSquadID:         pgtype.UUID{},
				OriginatorUserID:     attr.UserID,
				AccountableUserID:    attr.AccountableUserID,
				RuleVersionID:        attr.RuleVersionID,
				RuntimeMcpOverlay:    runtimeMCPOverlay.Overlay,
				RuntimeConnectedApps: runtimeMCPOverlay.ConnectedApps,
				OriginatorSource:     attrSource,
				DelegatedFromTaskID:  attrDelegatedFrom,
				TriggerEvidenceKind:  attrEvidenceKind,
				TriggerEvidenceRefID: attrEvidenceRef,
				HeadSha:              headSHA,
			})
			if createErr != nil {
				if isDuplicatePendingTaskErr(createErr) {
					return ErrReassignTargetPendingSlotTaken
				}
				return fmt.Errorf("create replacement task: %w", createErr)
			}
			if origin != OriginNamed {
				if err := qtx.AcknowledgeIssueBlockerRelease(ctx, created.ID); err != nil {
					return fmt.Errorf("acknowledge blocker release: %w", err)
				}
			}
			targetTask = created
		default:
			return fmt.Errorf("merge into target queued task: %w", mergeErr)
		}

		cancelled, err := qtx.CancelQueuedIssueTaskForReassign(ctx, db.CancelQueuedIssueTaskForReassignParams{
			ID:                  lockedSource.ID,
			CancelledByType:     pgtype.Text{String: cancelledBy.Type, Valid: cancelledBy.Type != ""},
			CancelledByID:       cancelledBy.ID,
			CancelledByName:     pgtype.Text{String: cancelledBy.Name, Valid: cancelledBy.Name != ""},
			ReassignedToTaskID:  util.UUIDToString(targetTask.ID),
			ReassignedToAgentID: util.UUIDToString(targetAgentID),
		})
		if err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrTaskNoLongerQueued
			}
			return fmt.Errorf("cancel source queued task: %w", err)
		}
		if err := SettleTerminalTaskState(ctx, qtx, cancelled); err != nil {
			return fmt.Errorf("settle reassigned task state: %w", err)
		}

		// Only direct-assign queued tasks (no triggering comments, no wakeup)
		// update issue ownership — and only if the live locked issue is still
		// assigned to the source task's agent or squad, so a concurrent manual
		// reassignment is never overwritten.
		if !lockedSource.TriggerCommentID.Valid && len(lockedSource.CoalescedCommentIds) == 0 && !taskHasWakeupID(lockedSource.Context) {
			liveIssue, err := qtx.LockIssueForAssigneeReassign(ctx, db.LockIssueForAssigneeReassignParams{
				ID:          issue.ID,
				WorkspaceID: issue.WorkspaceID,
			})
			if err != nil {
				return fmt.Errorf("lock issue for assignee update: %w", err)
			}
			if isDirectAssignQueuedTask(lockedSource, liveIssue) {
				updated, err := qtx.UpdateIssueAssigneeToAgent(ctx, db.UpdateIssueAssigneeToAgentParams{
					ID:          issue.ID,
					AgentID:     targetAgentID,
					WorkspaceID: issue.WorkspaceID,
				})
				if err != nil {
					return fmt.Errorf("update issue assignee: %w", err)
				}
				// Switching a queued run moves the card, and a card's reviewer pair
				// moves with its assignee: this is an assign write like any other, so it
				// arms in the same transaction and a pair that cannot be armed fails the
				// switch instead of leaving the card watched for the agent it left.
				if _, err := (&IssueWakeupService{Tasks: s}).ArmContinuationReview(ctx, qtx, ContinuationReviewArmInput{
					Issue: updated, PrevAssigneeID: liveIssue.AssigneeID,
				}); err != nil {
					return fmt.Errorf("arm continuation review: %w", err)
				}
				prev := liveIssue
				result.AssigneeUpdated = true
				result.PrevIssue = &prev
				result.UpdatedIssue = &updated
			}
		}

		result.CancelledTask = cancelled
		result.Task = targetTask
		return nil
	})
	if err != nil {
		return nil, err
	}

	slog.Info("queued issue task reassigned",
		"cancelled_task_id", util.UUIDToString(result.CancelledTask.ID),
		"new_task_id", util.UUIDToString(result.Task.ID),
		"issue_id", util.UUIDToString(issue.ID),
		"from_agent_id", util.UUIDToString(result.CancelledTask.AgentID),
		"to_agent_id", util.UUIDToString(targetAgentID),
		"coalesced", result.Coalesced,
		"assignee_updated", result.AssigneeUpdated,
	)

	s.captureTaskCancelled(ctx, result.CancelledTask)
	s.ReconcileAgentStatus(ctx, result.CancelledTask.AgentID)
	s.broadcastTaskEvent(ctx, protocol.EventTaskCancelled, result.CancelledTask)
	s.NotifyTaskFinished(result.CancelledTask)

	if result.Coalesced {
		s.BroadcastTaskCoalesced(ctx, result.Task)
	} else {
		s.RecordHumanDelegation(ctx, attr)
		s.releaseOwnRun(ctx, attr, result.Task)
		s.broadcastTaskEvent(ctx, protocol.EventTaskQueued, result.Task)
	}
	s.NotifyTaskEnqueued(ctx, result.Task)

	return &result, nil
}
