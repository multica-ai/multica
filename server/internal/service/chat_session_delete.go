package service

import (
	"context"
	"errors"
	"maps"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/events"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// ErrChatSessionAlreadyDeleted reports that the session was already deleted.
var ErrChatSessionAlreadyDeleted = errors.New("chat session already deleted")

// ChatDeleteStepError names the step of DeleteChatSessionRows that failed,
// as the message DeleteChatSession answers with.
type ChatDeleteStepError struct {
	Msg string
	Err error
}

func (e ChatDeleteStepError) Error() string { return e.Msg + ": " + e.Err.Error() }
func (e ChatDeleteStepError) Unwrap() error { return e.Err }

// ChatSessionDeletion is what a chat session delete cancelled and removed, for
// the broadcasts and stored-object cleanup that follow the commit.
type ChatSessionDeletion struct {
	Cancelled            []db.AgentTaskQueue
	ReactionTargets      map[string]*events.ChannelReactionTarget
	CancelledAppRequests []db.AppActionRequest
	// AttachmentURLs are the storage URLs of the session's deleted files.
	AttachmentURLs []string
}

func (d *ChatSessionDeletion) add(other ChatSessionDeletion) {
	d.Cancelled = append(d.Cancelled, other.Cancelled...)
	if len(other.ReactionTargets) > 0 {
		if d.ReactionTargets == nil {
			d.ReactionTargets = make(map[string]*events.ChannelReactionTarget, len(other.ReactionTargets))
		}
		maps.Copy(d.ReactionTargets, other.ReactionTargets)
	}
	d.CancelledAppRequests = append(d.CancelledAppRequests, other.CancelledAppRequests...)
	d.AttachmentURLs = append(d.AttachmentURLs, other.AttachmentURLs...)
}

// DeleteChatSessionByUser refuses to interrupt a pending fork. Account and
// agent teardown must still be able to cancel it and remove both sessions.
func DeleteChatSessionByUser(ctx context.Context, qtx *db.Queries, session db.ChatSession) (ChatSessionDeletion, error) {
	return deleteChatSession(ctx, qtx, session, deleteByUser)
}

// DeleteChatSessionRows removes a departed account's chat and any hidden
// Builder carrier agent in the caller's transaction.
func DeleteChatSessionRows(ctx context.Context, qtx *db.Queries, session db.ChatSession) (ChatSessionDeletion, error) {
	return deleteChatSession(ctx, qtx, session, deleteWithAccount)
}

type chatDeleteMode int

const (
	deleteByUser chatDeleteMode = iota
	deleteWithAccount
	deleteWithAgent
)

func deleteChatSession(ctx context.Context, qtx *db.Queries, session db.ChatSession, mode chatDeleteMode) (ChatSessionDeletion, error) {
	var out ChatSessionDeletion
	// FOR UPDATE on the chat_session row blocks every concurrent write that
	// names the session: each takes FOR KEY SHARE on it (see
	// LockChatSessionForDelete). After we commit the delete, a blocked write
	// finds the session gone and writes nothing, so it can't land an orphan.
	if _, err := qtx.LockChatSessionForDelete(ctx, session.ID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return out, ErrChatSessionAlreadyDeleted
		}
		return out, ChatDeleteStepError{"failed to lock chat session", err}
	}

	if mode == deleteByUser {
		// A fork may have reserved the session since the ownership check.
		current, err := qtx.GetChatSession(ctx, session.ID)
		if err != nil {
			return out, ChatDeleteStepError{"failed to load locked chat session", err}
		}
		if current.ForkSnapshotTaskID.Valid || current.ForkInitializationTaskID.Valid {
			return out, ErrChatSessionForkPending
		}
		session = current
	}

	// Claim, clear, prioritize, and direct send all lock the agent before task
	// rows. Keep delete on the same agent -> task suffix after its session lock,
	// otherwise a builder-agent delete can deadlock with a concurrent claim.
	if _, err := qtx.GetAgentForClaimUpdate(ctx, session.AgentID); err != nil {
		return out, ChatDeleteStepError{"failed to lock chat agent", err}
	}

	if err := qtx.DeleteProjectMemberChatBySession(ctx, db.DeleteProjectMemberChatBySessionParams{
		ChatSessionID: session.ID, WorkspaceID: session.WorkspaceID,
	}); err != nil {
		return out, ChatDeleteStepError{"failed to delete project chat binding", err}
	}
	if err := qtx.DeleteChatTaskSupplementsBySession(ctx, session.ID); err != nil {
		return out, ChatDeleteStepError{"failed to delete chat supplements", err}
	}
	if err := qtx.DeleteChatSupplementCapabilitiesBySession(ctx, session.ID); err != nil {
		return out, ChatDeleteStepError{"failed to delete chat supplement capabilities", err}
	}
	cancelled, err := qtx.CancelAgentTasksByChatSession(ctx, session.ID)
	out.Cancelled = cancelled
	if err != nil {
		return out, ChatDeleteStepError{"failed to cancel chat session tasks", err}
	}
	if err := SettleTerminalTaskStateDeferredAutopilot(ctx, qtx, cancelled...); err != nil {
		return out, ChatDeleteStepError{"failed to settle terminal task state", err}
	}

	out.ReactionTargets, err = CaptureChannelReactionTargets(ctx, qtx, cancelled)
	if err != nil {
		return out, ChatDeleteStepError{"failed to capture channel reaction targets", err}
	}

	// chat_session_id is cleared when the tasks detach below, so the run rows
	// cannot be traced back to this chat afterwards. Queue every session the
	// chat ever used (not only the active runs cancelled above) while the link
	// still exists.
	qoderSessions, err := qtx.ListQoderSessionIDsByChatSession(ctx, session.ID)
	if err != nil {
		return out, ChatDeleteStepError{"failed to list Qoder sessions", err}
	}
	if err := EnqueueQoderSessionCleanup(ctx, qtx, session.WorkspaceID, "chat_delete", qoderSessions); err != nil {
		return out, ChatDeleteStepError{"failed to queue Qoder session cleanup", err}
	}

	// The session's runs outlive it with chat_session_id cleared, and that
	// column is what keeps a private chat's result and error out of everyone
	// else's task lists. Clear their content and logs while it still links;
	// the logs in a second statement, after the run rows are locked.
	if err := purgeChatSessionTaskContent(ctx, qtx, session); err != nil {
		return out, err
	}

	// channel_chat_session_binding used to carry a chat_session FK with
	// ON DELETE CASCADE; MUL-3515 §4 dropped every channel_* foreign key, so
	// prune the binding here in the same tx that deletes its chat_session.
	if err := qtx.DeleteChannelChatSessionBindingBySession(ctx, session.ID); err != nil {
		return out, ChatDeleteStepError{"failed to delete chat session binding", err}
	}
	// channel_outbound_card_message is also keyed by chat_session_id with no FK
	// and no reaper, so prune it in the same tx or a deleted chat session leaves
	// permanent orphan card rows (#4810 follow-up).
	if err := qtx.DeleteChannelOutboundCardMessagesBySession(ctx, session.ID); err != nil {
		return out, ChatDeleteStepError{"failed to delete chat session outbound cards", err}
	}
	// chat_draft_restore is keyed by chat_session_id with no FK either, so its
	// pending restores are pruned here rather than by a DB cascade (#5219). The
	// LockChatSessionForDelete above doubles as the deleter half of the
	// draft-restore protocol: FinalizeDeferredCancelledChat takes the same
	// chat_session lock before inserting a restore, so it cannot slip one past
	// this sweep (see LockChatSessionForTask in chat.sql).
	if err := qtx.DeleteChatSubmissionReceiptsBySession(ctx, session.ID); err != nil {
		return out, ChatDeleteStepError{"failed to delete chat submission receipts", err}
	}
	if err := qtx.DeleteChatDraftRestoresBySession(ctx, session.ID); err != nil {
		return out, ChatDeleteStepError{"failed to delete chat session draft restores", err}
	}
	if err := qtx.DeleteChatWakeupsBySession(ctx, session.ID); err != nil {
		return out, ChatDeleteStepError{"failed to delete chat session wakeups", err}
	}
	if err := qtx.DeleteChatSessionAgentStatesBySession(ctx, session.ID); err != nil {
		return out, ChatDeleteStepError{"failed to delete chat session agent states", err}
	}

	// Same no-FK chore, for the agent configuration a builder conversation was
	// editing. A no-op for ordinary chats, which never have one.
	if err := qtx.DeleteAgentBuilderDraft(ctx, session.ID); err != nil {
		return out, ChatDeleteStepError{"failed to delete agent builder draft", err}
	}
	// An app request outlives the run that made it, but not its chat:
	// approving it later would run the call for a conversation that is gone.
	cancelledAppRequests, err := qtx.CancelPendingAppActionRequestsForChatSession(ctx, db.CancelPendingAppActionRequestsForChatSessionParams{
		WorkspaceID: session.WorkspaceID, ChatSessionID: session.ID,
	})
	if err != nil {
		return out, ChatDeleteStepError{"failed to cancel chat session app requests", err}
	}
	out.CancelledAppRequests = cancelledAppRequests

	// No foreign key cleans up after the session (MUL-11572, dropped in
	// migrations 966-971). Lock the messages, delete the files, then the
	// messages: the lock waits for a writer binding a file to a message, so the
	// file delete sees what that writer committed.
	messageIDs, err := qtx.LockChatMessagesBySession(ctx, session.ID)
	if err != nil {
		return out, ChatDeleteStepError{"failed to lock chat messages", err}
	}
	out.AttachmentURLs, err = qtx.DeleteChatSessionAttachments(ctx, db.DeleteChatSessionAttachmentsParams{
		ChatSessionID:  session.ID,
		ChatMessageIds: messageIDs,
	})
	if err != nil {
		return out, ChatDeleteStepError{"failed to delete chat attachments", err}
	}
	if err := qtx.DeleteChatMessagesBySession(ctx, session.ID); err != nil {
		return out, ChatDeleteStepError{"failed to delete chat messages", err}
	}
	if err := qtx.DetachTasksFromChatSession(ctx, session.ID); err != nil {
		return out, ChatDeleteStepError{"failed to detach chat session tasks", err}
	}
	if err := qtx.DeleteLegacyLarkChatSessionRows(ctx, session.ID); err != nil {
		return out, ChatDeleteStepError{"failed to delete chat session binding", err}
	}

	if err := qtx.DeleteChatSession(ctx, db.DeleteChatSessionParams{
		ID:          session.ID,
		WorkspaceID: session.WorkspaceID,
	}); err != nil {
		return out, ChatDeleteStepError{"failed to delete chat session", err}
	}
	// Only a builder session's own carrier agent goes with the session; a
	// shared agent keeps its labels.
	if err := qtx.DeleteBuilderAgentLabelAssignments(ctx, session.AgentID); err != nil {
		return out, ChatDeleteStepError{"failed to remove chat session agent label assignments", err}
	}
	if err := SettleAutopilotRunsForTerminalTasks(ctx, qtx, cancelled...); err != nil {
		return out, ChatDeleteStepError{"failed to settle terminal autopilot runs", err}
	}
	if mode != deleteWithAgent {
		if err := deleteAgentBuilderCarrier(ctx, qtx, session.AgentID, &out); err != nil {
			return out, ChatDeleteStepError{"failed to clean up chat session agent", err}
		}
	}
	return out, nil
}

func purgeChatSessionTaskContent(ctx context.Context, qtx *db.Queries, session db.ChatSession) error {
	// The session's runs outlive it with chat_session_id cleared, and that
	// column is what keeps a private chat's result and error out of everyone
	// else's task lists. Clear their content and logs while it still links;
	// the logs in a second statement, after the run rows are locked.
	purgedRuns, err := qtx.PurgeChatSessionTaskContent(ctx, db.PurgeChatSessionTaskContentParams{
		ChatSessionID: session.ID,
		PurgedBy:      session.CreatorID,
	})
	if err != nil {
		return ChatDeleteStepError{"failed to clear chat run content", err}
	}
	if len(purgedRuns) > 0 {
		if err := qtx.DeleteTaskMessagesByTasks(ctx, purgedRuns); err != nil {
			return ChatDeleteStepError{"failed to clear chat run content", err}
		}
	}
	return nil
}
