package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/attribution"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/featureflag"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// IsProjectLeadClearedTask reports whether task was explicitly cancelled by
// clearing a Project's Lead Agent (lead_agent_id: null). That decision is
// sticky on the cancelled turn: a late cancel-ack or supplement rejection
// arriving after the owner later re-binds a Lead Agent must only restore
// undelivered guidance to draft and never auto-enqueue stale instructions.
func IsProjectLeadClearedTask(task db.AgentTaskQueue) bool {
	if len(task.Context) == 0 {
		return false
	}
	var payload struct {
		ProjectLeadCleared bool `json:"project_lead_cleared"`
	}
	if err := json.Unmarshal(task.Context, &payload); err != nil {
		return false
	}
	return payload.ProjectLeadCleared
}

// RestoredChatDraft identifies a durable chat_draft_restore row created inside
// a transaction so callers can broadcast chat:cancel_finalized after commit.
type RestoredChatDraft struct {
	ChatSessionID   pgtype.UUID
	TaskID          pgtype.UUID
	MessageID       pgtype.UUID
	InitiatorUserID pgtype.UUID
}

// ChatSupplementSettlement holds post-commit side effects produced while
// settling undelivered chat supplements: queued follow-up turns to broadcast
// and/or restored draft rows to announce via chat:cancel_finalized. A completed
// issue run adds the comments it handed off to the agent's next run.
type ChatSupplementSettlement struct {
	QueuedTasks    []db.AgentTaskQueue
	RestoredDrafts []RestoredChatDraft
	MissedSteers   []db.HandOffMissedSteersRow
}

func (c *ChatSupplementSettlement) append(other ChatSupplementSettlement) {
	c.QueuedTasks = append(c.QueuedTasks, other.QueuedTasks...)
	c.RestoredDrafts = append(c.RestoredDrafts, other.RestoredDrafts...)
	c.MissedSteers = append(c.MissedSteers, other.MissedSteers...)
}

// CreateReauthorizedChatSupplementTaskTx creates a freshly authorized queued
// chat turn on newAgentID/newRuntimeID for an undelivered chat supplement and
// moves the supplement's user message onto the new task.
func CreateReauthorizedChatSupplementTaskTx(
	ctx context.Context,
	q *db.Queries,
	sessionID, newAgentID, newRuntimeID, authorID, messageID pgtype.UUID,
	prepared PreparedChatTaskEnqueue,
) (db.AgentTaskQueue, error) {
	return createReauthorizedChatSupplementTaskTx(ctx, q, sessionID, newAgentID, newRuntimeID, authorID, messageID, prepared, false)
}

func createReauthorizedChatSupplementTaskTx(
	ctx context.Context,
	q *db.Queries,
	sessionID, newAgentID, newRuntimeID, authorID, messageID pgtype.UUID,
	prepared PreparedChatTaskEnqueue,
	fromWithdrawn bool,
) (db.AgentTaskQueue, error) {
	next, err := q.CreateChatTask(ctx, db.CreateChatTaskParams{
		Context:              []byte(`{"chat_input_actor_type":"member"}`),
		ID:                   dbid.NewV7(),
		AgentID:              newAgentID,
		RuntimeID:            newRuntimeID,
		Priority:             3,
		ChatSessionID:        sessionID,
		InitiatorUserID:      authorID,
		OriginatorUserID:     authorID,
		AccountableUserID:    prepared.accountableUser,
		OriginatorSource:     prepared.attrSource,
		TriggerEvidenceKind:  prepared.attrEvidenceKind,
		TriggerEvidenceRefID: sessionID,
		ForceFreshSession:    pgtype.Bool{Bool: false, Valid: true},
		RuntimeMcpOverlay:    prepared.runtimeOverlay.Overlay,
		RuntimeConnectedApps: prepared.runtimeOverlay.ConnectedApps,
	})
	if err != nil {
		return db.AgentTaskQueue{}, fmt.Errorf("requeue chat supplement for target agent: %w", err)
	}
	next, err = q.SetChatTaskInputOwnerSelf(ctx, next.ID)
	if err != nil {
		return db.AgentTaskQueue{}, err
	}
	if fromWithdrawn {
		if err := q.RequeueRetainedChatTaskSupplement(ctx, db.RequeueRetainedChatTaskSupplementParams{
			MessageID:  messageID,
			NextTaskID: next.ID,
		}); err != nil {
			return db.AgentTaskQueue{}, err
		}
	} else {
		if err := q.RequeueChatTaskSupplement(ctx, db.RequeueChatTaskSupplementParams{
			MessageID:  messageID,
			NextTaskID: next.ID,
		}); err != nil {
			return db.AgentTaskQueue{}, err
		}
	}
	return next, nil
}

// RestoreUndeliveredChatSupplementToDraftTx withdraws an undelivered chat
// supplement, detaches only its own message attachments (leaving the parent
// running turn untouched), persists a chat_draft_restore row, and deletes the
// unexecuted user message row.
func RestoreUndeliveredChatSupplementToDraftTx(
	ctx context.Context,
	q *db.Queries,
	sessionID, taskID, messageID, authorID pgtype.UUID,
) (*RestoredChatDraft, error) {
	if err := q.WithdrawChatTaskSupplement(ctx, messageID); err != nil {
		return nil, fmt.Errorf("withdraw undelivered chat supplement: %w", err)
	}
	msg, err := q.GetChatMessage(ctx, messageID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("load chat supplement message for draft restore: %w", err)
	}
	detached, err := q.DetachAttachmentsFromChatMessage(ctx, msg.ID)
	if err != nil {
		return nil, fmt.Errorf("detach attachments from chat supplement: %w", err)
	}
	attIDs := make([]pgtype.UUID, 0, len(detached))
	for _, a := range detached {
		attIDs = append(attIDs, a.ID)
	}
	if _, err := q.CreateChatDraftRestore(ctx, db.CreateChatDraftRestoreParams{
		ID:              msg.ID,
		ChatSessionID:   sessionID,
		TaskID:          taskID,
		Content:         msg.Content,
		AttachmentIds:   attIDs,
		CreatedAt:       msg.CreatedAt,
		QuotedMessageID: msg.QuotedMessageID,
	}); err != nil {
		return nil, fmt.Errorf("persist chat supplement draft restore: %w", err)
	}
	if err := q.DeleteChatMessagesByID(ctx, []pgtype.UUID{msg.ID}); err != nil {
		return nil, fmt.Errorf("delete restored chat supplement message: %w", err)
	}
	return &RestoredChatDraft{
		ChatSessionID:   sessionID,
		TaskID:          taskID,
		MessageID:       msg.ID,
		InitiatorUserID: authorID,
	}, nil
}

// RequeueChatTaskSupplements runs under the original turn's row lock, in the
// same transaction as completion or a failed delivery. Moving the existing
// message preserves its history while giving it a new immutable input owner.
// onlyMessage restricts a provider rejection to the message it rejected.
func RequeueChatTaskSupplements(ctx context.Context, q *db.Queries, task db.AgentTaskQueue, onlyMessage pgtype.UUID) ([]db.AgentTaskQueue, error) {
	res, err := requeueChatTaskSupplementsWithService(ctx, nil, q, task, onlyMessage, task.Status == "cancelled" && !onlyMessage.Valid)
	return res.QueuedTasks, err
}

// RequeueChatTaskSupplementsTx is the TaskService-aware entry point used by
// daemon acknowledgement and terminal task paths so undelivered supplements
// after a Project Lead swap can be re-authorized for the active Lead or
// safely returned to chat_draft_restore instead of stranding on the old Lead.
func (s *TaskService) RequeueChatTaskSupplementsTx(ctx context.Context, q *db.Queries, task db.AgentTaskQueue, onlyMessage pgtype.UUID) (ChatSupplementSettlement, error) {
	return requeueChatTaskSupplementsWithService(ctx, s, q, task, onlyMessage, task.Status == "cancelled" && !onlyMessage.Valid)
}

func (s *TaskService) requeueChatTaskSupplements(ctx context.Context, q *db.Queries, task db.AgentTaskQueue, onlyMessage pgtype.UUID, waitForDelivery bool) (ChatSupplementSettlement, error) {
	return requeueChatTaskSupplementsWithService(ctx, s, q, task, onlyMessage, waitForDelivery)
}

func requeueChatTaskSupplementsWithService(
	ctx context.Context,
	s *TaskService,
	q *db.Queries,
	task db.AgentTaskQueue,
	onlyMessage pgtype.UUID,
	waitForDelivery bool,
) (ChatSupplementSettlement, error) {
	var out ChatSupplementSettlement
	rows, err := q.LockUndeliveredChatTaskSupplements(ctx, task.ID)
	if err != nil {
		return out, fmt.Errorf("lock undelivered chat supplements: %w", err)
	}
	if len(rows) == 0 {
		return out, nil
	}
	if waitForDelivery {
		for _, row := range rows {
			if row.Status == "delivering" {
				// The daemon joins injection and acknowledgement before cancel-ack.
				// Keep later guidance here too, so it cannot overtake this message.
				_, err := q.MarkChatFinalizeDeferred(ctx, task.ID)
				return out, err
			}
		}
	}

	matching := make([]db.ChatTaskSupplement, 0, len(rows))
	for _, row := range rows {
		if onlyMessage.Valid && row.MessageID != onlyMessage {
			continue
		}
		matching = append(matching, row)
	}
	if len(matching) == 0 {
		return out, nil
	}

	session, err := q.GetChatSession(ctx, task.ChatSessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		for _, row := range matching {
			_ = q.WithdrawChatTaskSupplement(ctx, row.MessageID)
		}
		return out, nil
	}
	if err != nil {
		return out, fmt.Errorf("load chat session for supplement settlement: %w", err)
	}

	if session.IsProjectChannel {
		// Supplements are channel posts. Leave their messages in place.
		return out, nil
	}

	// Clearing Lead Agent is a sticky cancellation decision for that turn:
	// even if the owner later re-binds Lead A or Lead B before the daemon's
	// cancel-ack or rejection arrives, undelivered supplements must ONLY
	// restore to draft and never auto-start stale work on the newly bound Lead.
	if IsProjectLeadClearedTask(task) {
		for _, row := range matching {
			dr, restoreErr := RestoreUndeliveredChatSupplementToDraftTx(
				ctx, q, session.ID, task.ID, row.MessageID, row.AuthorID,
			)
			if restoreErr != nil {
				return out, restoreErr
			}
			if dr != nil {
				out.RestoredDrafts = append(out.RestoredDrafts, *dr)
			}
		}
		return out, nil
	}

	sessionActive, proj, hasProj := checkActiveChatSessionForSupplement(ctx, s, q, session)

	// Fast path: session is still active and owned by the same agent that ran
	// the original turn — preserve the exact existing requeue behavior.
	if sessionActive && session.AgentID == task.AgentID {
		for _, row := range matching {
			attr := attribution.DirectHumanRun(row.AuthorID, attribution.EvidenceChat, row.ChatSessionID)
			source, _, evidenceKind, evidenceRef := attributionCreateParams(attr)
			next, err := q.CreateChatTask(ctx, db.CreateChatTaskParams{
				// Only members create supplements; the requeued turn keeps the
				// verified member stamp an explicit skill selection requires.
				Context: []byte(`{"chat_input_actor_type":"member"}`), ID: dbid.NewV7(), AgentID: task.AgentID, RuntimeID: task.RuntimeID,
				Priority: 3, ChatSessionID: task.ChatSessionID, InitiatorUserID: row.AuthorID,
				OriginatorUserID: row.AuthorID, AccountableUserID: row.AuthorID,
				OriginatorSource: source, TriggerEvidenceKind: evidenceKind,
				TriggerEvidenceRefID: evidenceRef,
				ForceFreshSession:    pgtype.Bool{Bool: false, Valid: true},
				RuntimeMcpOverlay:    task.RuntimeMcpOverlay, RuntimeConnectedApps: task.RuntimeConnectedApps,
			})
			if err != nil {
				return out, fmt.Errorf("requeue chat supplement: %w", err)
			}
			next, err = q.SetChatTaskInputOwnerSelf(ctx, next.ID)
			if err != nil {
				return out, err
			}
			if err := q.RequeueChatTaskSupplement(ctx, db.RequeueChatTaskSupplementParams{MessageID: row.MessageID, NextTaskID: next.ID}); err != nil {
				return out, err
			}
			out.QueuedTasks = append(out.QueuedTasks, next)
		}
		return out, nil
	}

	return handoffOrRestoreChatSupplementsTx(ctx, s, q, task, session, sessionActive, proj, hasProj, matching, false)
}

// settleRetainedSupplementsWithoutRetryTx closes the cross-transaction race
// where a sweeper timeout retained supplements for an expected retry, then a
// Lead swap or archive landed before MaybeRetryFailedTask ran and caused the
// retry on the outgoing Lead to be skipped.
func (s *TaskService) settleRetainedSupplementsWithoutRetryTx(
	ctx context.Context,
	q *db.Queries,
	task db.AgentTaskQueue,
) (ChatSupplementSettlement, error) {
	var out ChatSupplementSettlement
	rows, err := q.LockRetainedChatTaskSupplementsForTask(ctx, task.ID)
	if err != nil {
		return out, fmt.Errorf("lock retained chat supplements: %w", err)
	}
	if len(rows) == 0 {
		return out, nil
	}
	session, err := q.GetChatSession(ctx, task.ChatSessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, nil
	}
	if err != nil {
		return out, fmt.Errorf("load chat session for retained supplements: %w", err)
	}
	if session.IsProjectChannel {
		return out, nil
	}
	if IsProjectLeadClearedTask(task) {
		for _, row := range rows {
			dr, restoreErr := RestoreUndeliveredChatSupplementToDraftTx(
				ctx, q, session.ID, task.ID, row.MessageID, row.AuthorID,
			)
			if restoreErr != nil {
				return out, restoreErr
			}
			if dr != nil {
				out.RestoredDrafts = append(out.RestoredDrafts, *dr)
			}
		}
		return out, nil
	}
	sessionActive, proj, hasProj := checkActiveChatSessionForSupplement(ctx, s, q, session)
	return handoffOrRestoreChatSupplementsTx(ctx, s, q, task, session, sessionActive, proj, hasProj, rows, true)
}

func checkActiveChatSessionForSupplement(
	ctx context.Context,
	s *TaskService,
	q *db.Queries,
	session db.ChatSession,
) (bool, db.Project, bool) {
	if session.IsProjectChannel || session.Status != "active" {
		return false, db.Project{}, false
	}
	if !session.IsProjectMain {
		return true, db.Project{}, false
	}
	if s != nil {
		wsCtx := featureflag.WithEvalContext(ctx, featureflag.EvalContext{
			WorkspaceID: util.UUIDToString(session.WorkspaceID),
		})
		if !featureflags.ProjectWorkbenchEnabled(wsCtx, s.FeatureFlags) {
			return false, db.Project{}, false
		}
	}
	loadedProj, pErr := q.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{
		ID:          session.ProjectID,
		WorkspaceID: session.WorkspaceID,
	})
	if pErr != nil {
		return false, db.Project{}, false
	}
	chat, pErr := ProjectChatForSession(ctx, q, loadedProj, session.ID)
	if pErr != nil {
		return false, db.Project{}, false
	}
	loadedProj = chat.Project
	if loadedProj.ChatSessionID != session.ID || loadedProj.ArchivedAt.Valid || !loadedProj.LeadAgentID.Valid || loadedProj.LeadAgentID != session.AgentID {
		return false, db.Project{}, false
	}
	return true, loadedProj, true
}

func handoffOrRestoreChatSupplementsTx(
	ctx context.Context,
	s *TaskService,
	q *db.Queries,
	task db.AgentTaskQueue,
	session db.ChatSession,
	sessionActive bool,
	proj db.Project,
	hasProj bool,
	rows []db.ChatTaskSupplement,
	fromWithdrawn bool,
) (ChatSupplementSettlement, error) {
	var out ChatSupplementSettlement
	var targetAgent db.Agent
	canHandOffToNewLead := false
	if sessionActive && session.AgentID != task.AgentID && s != nil {
		loadedAgent, aErr := q.GetAgent(ctx, session.AgentID)
		if aErr == nil && !loadedAgent.ArchivedAt.Valid && loadedAgent.RuntimeID.Valid {
			targetAgent = loadedAgent
			canHandOffToNewLead = true
		}
	}

	for _, row := range rows {
		handedOff := false
		if canHandOffToNewLead {
			allowed, invErr := s.MemberMayInvokeAgent(ctx, targetAgent.ID, row.AuthorID)
			if invErr == nil && allowed {
				projectAllowed := true
				if hasProj && proj.Visibility == projectaccess.VisibilityPrivate {
					principals := []pgtype.UUID{row.AuthorID}
					if targetAgent.OwnerID.Valid {
						principals = append(principals, targetAgent.OwnerID)
					}
					hidden, hErr := projectaccess.ForPrincipals(ctx, q, session.WorkspaceID, principals...)
					if hErr != nil || !hidden.CanSeeProject(proj.ID) {
						projectAllowed = false
					}
				}
				if projectAllowed {
					prepCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
					prepared, prepErr := s.PrepareChatTaskEnqueue(prepCtx, targetAgent.ID, row.AuthorID)
					cancel()
					if prepErr == nil {
						next, createErr := createReauthorizedChatSupplementTaskTx(
							ctx, q, session.ID, targetAgent.ID, targetAgent.RuntimeID,
							row.AuthorID, row.MessageID, prepared, fromWithdrawn,
						)
						if createErr != nil {
							return out, createErr
						}
						out.QueuedTasks = append(out.QueuedTasks, next)
						handedOff = true
					}
				}
			}
		}
		if handedOff {
			continue
		}
		dr, restoreErr := RestoreUndeliveredChatSupplementToDraftTx(
			ctx, q, session.ID, task.ID, row.MessageID, row.AuthorID,
		)
		if restoreErr != nil {
			return out, restoreErr
		}
		if dr != nil {
			out.RestoredDrafts = append(out.RestoredDrafts, *dr)
		}
	}
	return out, nil
}

func (s *TaskService) PublishChatSupplementSettlement(ctx context.Context, settlement ChatSupplementSettlement) {
	// Before the run's own terminal event: a client that still holds the
	// receipt offers to resend the comment as soon as it sees the run end.
	if s.PublishCommentReceipts != nil {
		for _, missed := range settlement.MissedSteers {
			s.PublishCommentReceipts(ctx, missed.WorkspaceID, missed.CommentID)
		}
	}
	s.publishRequeuedChatTasks(ctx, settlement.QueuedTasks)
	for _, dr := range settlement.RestoredDrafts {
		s.broadcastRestoredChatDraft(ctx, dr)
	}
}

func (s *TaskService) publishRequeuedChatTasks(ctx context.Context, tasks []db.AgentTaskQueue) {
	for _, task := range tasks {
		s.BroadcastTaskQueued(ctx, task)
		s.NotifyTaskEnqueued(ctx, task)
	}
}

func (s *TaskService) broadcastRestoredChatDraft(ctx context.Context, dr RestoredChatDraft) {
	if s == nil || s.Bus == nil || !dr.ChatSessionID.Valid {
		return
	}
	sess, err := s.Queries.GetChatSession(ctx, dr.ChatSessionID)
	if err != nil {
		slog.Warn("broadcast restored chat draft: failed to load session",
			"chat_session_id", util.UUIDToString(dr.ChatSessionID),
			"error", err,
		)
		return
	}
	ownerID := privateChatOwner(sess)
	if ownerID == "" {
		return
	}
	initiatorID := util.UUIDToString(dr.InitiatorUserID)
	if initiatorID == "" {
		initiatorID = ownerID
	}
	sessionID := util.UUIDToString(dr.ChatSessionID)
	s.Bus.Publish(events.Event{
		Type:               protocol.EventChatCancelFinalized,
		WorkspaceID:        util.UUIDToString(sess.WorkspaceID),
		ActorType:          "system",
		ActorID:            "",
		ChatSessionID:      sessionID,
		ChatSessionOwnerID: ownerID,
		Payload: protocol.ChatCancelFinalizedPayload{
			Outcome:         protocol.ChatCancelOutcomeRestored,
			ChatSessionID:   sessionID,
			TaskID:          util.UUIDToString(dr.TaskID),
			InitiatorUserID: initiatorID,
			MessageID:       util.UUIDToString(dr.MessageID),
		},
	})
}
