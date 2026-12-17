package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// errChatSessionGone means a wakeup outlived its conversation.
var errChatSessionGone = errors.New("chat session no longer exists")

// enqueueChatWakeupTaskTx starts one turn in a wakeup's conversation, inside
// the caller's transaction. The turn's input is a hidden wakeup row the
// daemon reads like any other input batch.
//
// The reply goes where the request came from. A wakeup created by a turn that
// arrived from an IM channel copies that turn's delivery snapshot (room,
// thread, quoted message), so the report lands in the same place even after
// the person started a new topic with /new; its row is marked
// channel_ingested, which also makes an empty reply silent and a cancelled
// turn settle as "Stopped." A wakeup created from Web stays in Multica, like
// any Web turn, even when the conversation also has an IM route.
func (s *TaskService) enqueueChatWakeupTaskTx(
	ctx context.Context,
	qtx *db.Queries,
	w db.ChatWakeup,
	content string,
	prepared PreparedChatTaskEnqueue,
) (db.AgentTaskQueue, error) {
	session, err := qtx.LockChatSessionForEnqueue(ctx, w.ChatSessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return db.AgentTaskQueue{}, errChatSessionGone
	}
	if err != nil {
		return db.AgentTaskQueue{}, fmt.Errorf("lock chat session: %w", err)
	}
	if session.Status != "active" {
		return db.AgentTaskQueue{}, ErrChatSessionArchived
	}
	if session.AgentID != w.AgentID {
		return db.AgentTaskQueue{}, errChatWakeupForbidden
	}
	agent, err := qtx.GetAgentForClaimUpdate(ctx, session.AgentID)
	if err != nil {
		return db.AgentTaskQueue{}, fmt.Errorf("reload chat agent: %w", err)
	}
	if agent.ArchivedAt.Valid {
		return db.AgentTaskQueue{}, ErrChatTaskAgentArchived
	}
	if !agent.RuntimeID.Valid {
		return db.AgentTaskQueue{}, ErrChatTaskAgentNoRuntime
	}

	binding, bindingErr := qtx.LockChannelChatSessionBindingForContext(ctx, session.ID)
	if bindingErr != nil && !errors.Is(bindingErr, pgx.ErrNoRows) {
		return db.AgentTaskQueue{}, fmt.Errorf("lock channel chat binding: %w", bindingErr)
	}
	deliver := false
	if w.SourceTaskID.Valid {
		switch _, err := qtx.GetChannelTaskDelivery(ctx, w.SourceTaskID); {
		case err == nil:
			deliver = true
		case !errors.Is(err, pgx.ErrNoRows):
			return db.AgentTaskQueue{}, fmt.Errorf("load source channel delivery: %w", err)
		}
	}
	var contextRevision int64
	forceFresh := false
	if bindingErr == nil {
		contextRevision = binding.ContextRevision
		generation, err := qtx.LockChannelChatContextGenerationByRevision(ctx, db.LockChannelChatContextGenerationByRevisionParams{
			ChatSessionID: session.ID, Revision: contextRevision,
		})
		if err != nil {
			return db.AgentTaskQueue{}, fmt.Errorf("lock channel context generation: %w", err)
		}
		forceFresh = generation.PendingFresh
	}

	// A wakeup fires into its topic; a merge since it was set moved it to
	// the target, and a closed topic still receives it.
	topicID, err := chatWakeupTopic(ctx, qtx, w)
	if err != nil {
		return db.AgentTaskQueue{}, err
	}

	task, err := qtx.CreateChatTask(ctx, db.CreateChatTaskParams{
		ID:                   dbid.NewV7(),
		AgentID:              session.AgentID,
		RuntimeID:            agent.RuntimeID,
		Priority:             2,
		ChatSessionID:        session.ID,
		InitiatorUserID:      w.RequesterID,
		OriginatorUserID:     w.RequesterID,
		AccountableUserID:    prepared.accountableUser,
		ForceFreshSession:    pgtype.Bool{Bool: forceFresh, Valid: true},
		RuntimeMcpOverlay:    prepared.runtimeOverlay.Overlay,
		RuntimeConnectedApps: prepared.runtimeOverlay.ConnectedApps,
		OriginatorSource:     prepared.attrSource,
		TriggerEvidenceKind:  prepared.attrEvidenceKind,
		TriggerEvidenceRefID: session.ID,
		ChannelContextRevision: pgtype.Int8{
			Int64: contextRevision, Valid: contextRevision > 0,
		},
		ChatTopicID: topicID,
	})
	if err != nil {
		return db.AgentTaskQueue{}, fmt.Errorf("create chat wakeup task: %w", err)
	}
	if deliver {
		if err := qtx.CopyChannelTaskDelivery(ctx, db.CopyChannelTaskDeliveryParams{
			ChildTaskID: task.ID, ParentTaskID: w.SourceTaskID,
		}); err != nil {
			return db.AgentTaskQueue{}, fmt.Errorf("copy source channel delivery: %w", err)
		}
	}
	task, err = qtx.SetChatTaskInputOwnerSelf(ctx, task.ID)
	if err != nil {
		return db.AgentTaskQueue{}, fmt.Errorf("set chat wakeup input owner: %w", err)
	}
	if _, err := qtx.CreateChatMessage(ctx, db.CreateChatMessageParams{
		ID:                     dbid.NewV7(),
		ChatSessionID:          session.ID,
		Role:                   "user",
		Content:                content,
		TaskID:                 task.ID,
		MessageKind:            pgtype.Text{String: protocol.ChatMessageKindWakeup, Valid: true},
		ChannelIngested:        pgtype.Bool{Bool: deliver, Valid: true},
		ChannelContextRevision: pgtype.Int8{Int64: contextRevision, Valid: contextRevision > 0},
		WakeupID:               w.ID,
		TopicID:                topicID,
		TopicFiledBy:           pgtype.Text{String: ChatTopicFiledByWakeup, Valid: topicID.Valid},
	}); err != nil {
		return db.AgentTaskQueue{}, fmt.Errorf("create chat wakeup input: %w", err)
	}
	if forceFresh {
		if err := qtx.ClearChannelChatContextPendingFresh(ctx, db.ClearChannelChatContextPendingFreshParams{
			ChatSessionID: session.ID, Revision: contextRevision,
		}); err != nil {
			return db.AgentTaskQueue{}, fmt.Errorf("clear channel context pending fresh: %w", err)
		}
		if err := qtx.ClearChannelChatSessionPendingFreshForRevision(ctx, db.ClearChannelChatSessionPendingFreshForRevisionParams{
			ChatSessionID: session.ID, Revision: contextRevision,
		}); err != nil {
			return db.AgentTaskQueue{}, fmt.Errorf("clear channel pending fresh: %w", err)
		}
	}
	if err := qtx.TouchChatSession(ctx, session.ID); err != nil {
		return db.AgentTaskQueue{}, fmt.Errorf("touch chat session: %w", err)
	}
	return task, nil
}

// chatWakeupTopic is the live topic a wakeup fires into, or none for the
// general stream (or a topic that no longer exists).
func chatWakeupTopic(ctx context.Context, qtx *db.Queries, w db.ChatWakeup) (pgtype.UUID, error) {
	if !w.TopicID.Valid {
		return pgtype.UUID{}, nil
	}
	topic, err := qtx.GetChatTopic(ctx, w.TopicID)
	if errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}, nil
	}
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("load chat wakeup topic: %w", err)
	}
	live, err := liveChatTopic(ctx, qtx, topic)
	if errors.Is(err, ErrChatTopicNotFound) {
		return pgtype.UUID{}, nil
	}
	if err != nil {
		return pgtype.UUID{}, err
	}
	return live.ID, nil
}

// finalizeChatWakeupEnqueue performs the post-commit effects of a wakeup turn.
// It is not a human delegation, so it skips FinalizeChatTaskEnqueue's ledger.
func (s *TaskService) finalizeChatWakeupEnqueue(ctx context.Context, task db.AgentTaskQueue) {
	s.broadcastTaskEvent(ctx, protocol.EventTaskQueued, task)
	s.NotifyTaskEnqueued(ctx, task)
}

// AutomatedChatTurnParams configures a system-initiated chat turn (used by
// Project child-issue auto-flowback and Autopilot chat_turn mode). The prompt
// is persisted as a hidden message_kind='wakeup' row so the UI stays clean and
// the agent may exit silently via check-in when there is nothing actionable.
type AutomatedChatTurnParams struct {
	ChatSessionID     pgtype.UUID
	RequesterID       pgtype.UUID
	Content           string
	MessageKind       string
	TaskContext       []byte
	AutopilotRunID    pgtype.UUID
	Priority          int32
	ForceFreshSession bool
}

// EnqueueAutomatedChatTurnTx enqueues an automated turn into a chat session
// inside the caller's transaction, sharing the same lock/readiness/attribution
// guarantees as chat wakeups.
func (s *TaskService) EnqueueAutomatedChatTurnTx(
	ctx context.Context,
	qtx *db.Queries,
	params AutomatedChatTurnParams,
) (db.AgentTaskQueue, error) {
	session, err := qtx.LockChatSessionForEnqueue(ctx, params.ChatSessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return db.AgentTaskQueue{}, errChatSessionGone
	}
	if err != nil {
		return db.AgentTaskQueue{}, fmt.Errorf("lock chat session: %w", err)
	}
	if session.Status != "active" {
		return db.AgentTaskQueue{}, ErrChatSessionArchived
	}
	agent, err := qtx.GetAgentForClaimUpdate(ctx, session.AgentID)
	if err != nil {
		return db.AgentTaskQueue{}, fmt.Errorf("reload chat agent: %w", err)
	}
	requesterID := params.RequesterID
	if !requesterID.Valid {
		requesterID = session.CreatorID
	}
	// Other starters can hold every remaining pool connection while they wait
	// on our project lock. Use the locked agent and transaction for all reads.
	prepared, err := s.prepareChatTaskEnqueue(ctx, qtx, agent, requesterID)
	if err != nil {
		return db.AgentTaskQueue{}, err
	}

	priority := params.Priority
	if priority == 0 {
		priority = 1
	}

	task, err := qtx.CreateChatTask(ctx, db.CreateChatTaskParams{
		ID:                   dbid.NewV7(),
		AgentID:              session.AgentID,
		RuntimeID:            agent.RuntimeID,
		Priority:             priority,
		ChatSessionID:        session.ID,
		InitiatorUserID:      requesterID,
		OriginatorUserID:     requesterID,
		AccountableUserID:    prepared.accountableUser,
		ForceFreshSession:    pgtype.Bool{Bool: params.ForceFreshSession, Valid: params.ForceFreshSession},
		RuntimeMcpOverlay:    prepared.runtimeOverlay.Overlay,
		RuntimeConnectedApps: prepared.runtimeOverlay.ConnectedApps,
		OriginatorSource:     prepared.attrSource,
		TriggerEvidenceKind:  prepared.attrEvidenceKind,
		TriggerEvidenceRefID: session.ID,
		Context:              params.TaskContext,
		AutopilotRunID:       params.AutopilotRunID,
	})
	if err != nil {
		return db.AgentTaskQueue{}, fmt.Errorf("create automated chat task: %w", err)
	}
	task, err = qtx.SetChatTaskInputOwnerSelf(ctx, task.ID)
	if err != nil {
		return db.AgentTaskQueue{}, fmt.Errorf("set automated chat input owner: %w", err)
	}
	msgKind := params.MessageKind
	if msgKind == "" {
		msgKind = protocol.ChatMessageKindWakeup
	}
	if _, err := qtx.CreateChatMessage(ctx, db.CreateChatMessageParams{
		ID:            dbid.NewV7(),
		ChatSessionID: session.ID,
		Role:          "user",
		Content:       params.Content,
		TaskID:        task.ID,
		MessageKind:   pgtype.Text{String: msgKind, Valid: true},
	}); err != nil {
		return db.AgentTaskQueue{}, fmt.Errorf("create automated chat input: %w", err)
	}
	if err := qtx.TouchChatSession(ctx, session.ID); err != nil {
		return db.AgentTaskQueue{}, fmt.Errorf("touch chat session: %w", err)
	}
	return task, nil
}

// FinalizeAutomatedChatTurnEnqueue broadcasts task queued and nudges the daemon.
func (s *TaskService) FinalizeAutomatedChatTurnEnqueue(ctx context.Context, task db.AgentTaskQueue) {
	s.finalizeChatWakeupEnqueue(ctx, task)
}

// chatWakeupTurnInput reports the hidden wakeup row behind a chat turn, if the
// turn was started by a wakeup.
func chatWakeupTurnInput(ctx context.Context, qtx *db.Queries, task db.AgentTaskQueue) (db.ChatMessage, bool, error) {
	if !task.ChatSessionID.Valid {
		return db.ChatMessage{}, false, nil
	}
	row, err := qtx.GetChatWakeupInputForTask(ctx, chatInputOwnerID(task))
	if errors.Is(err, pgx.ErrNoRows) {
		return db.ChatMessage{}, false, nil
	}
	if err != nil {
		return db.ChatMessage{}, false, fmt.Errorf("load chat wakeup input: %w", err)
	}
	return row, true, nil
}

// chatWakeupTurnIsSilent reports whether a wakeup turn ends without a reply:
// a check that checked in, or one that wrote nothing. Its hidden row is
// removed, so the conversation shows no trace of a quiet check.
func chatWakeupTurnIsSilent(ctx context.Context, qtx *db.Queries, task db.AgentTaskQueue, empty bool) (bool, error) {
	row, ok, err := chatWakeupTurnInput(ctx, qtx, task)
	if err != nil || !ok {
		return false, err
	}
	silent := empty
	if !silent && row.WakeupID.Valid {
		w, err := qtx.GetChatWakeup(ctx, row.WakeupID)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return false, fmt.Errorf("load chat wakeup: %w", err)
		}
		// An automatic retry inherits the original check-in until Finish.
		// Its own check-in or silent dismissal always keeps the turn quiet.
		finished := w.Status == "fired" && w.EndReason.String == "finished"
		silentDismissed := w.Status == "fired" && w.EndReason.String == "silent_dismissed"
		silent = err == nil && w.LastCheckinTaskID.Valid &&
			(w.LastCheckinTaskID == task.ID ||
				(silentDismissed && w.LastCheckinTaskID == chatInputOwnerID(task)) ||
				(!finished && w.LastCheckinTaskID == chatInputOwnerID(task)))
	} else if row.MessageKind == protocol.ChatMessageKindProjectCheckin && !task.AutopilotRunID.Valid {
		isSilent, err := qtx.ShouldSilenceProjectCheckin(ctx, db.ShouldSilenceProjectCheckinParams{
			ChatSessionID: task.ChatSessionID,
			TaskID:        task.ID,
			InputTaskID:   chatInputOwnerID(task),
			EmptyReply:    empty,
		})
		if err != nil {
			return false, fmt.Errorf("check project silent checkin: %w", err)
		}
		silent = isSilent
	}
	if !silent {
		return false, nil
	}
	// A wakeup input is written by the platform and never has files bound to
	// it, so nothing locks it first; this only does the cleanup the dropped
	// foreign key's cascade did (MUL-11572), and there are no stored objects to
	// delete.
	if _, err := qtx.DeleteChatMessageAttachments(ctx, []pgtype.UUID{row.ID}); err != nil {
		return false, fmt.Errorf("delete silent chat wakeup input attachments: %w", err)
	}
	if err := qtx.DeleteChatWakeupInput(ctx, row.ID); err != nil {
		return false, fmt.Errorf("delete silent chat wakeup input: %w", err)
	}
	return true, nil
}
