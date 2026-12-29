package service

import (
	"context"
	"fmt"
	"log/slog"
	"math"

	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// A chat turn's resume pointer lives on its topic when it has one, and on the
// chat otherwise. These helpers route every terminal-path write to the right
// row with the same race guards; callers hold the same locks as before. A chat
// turn's pointer is also kept per agent (chat_session_agent_state); a topic
// turn leaves both chat-wide records alone.

// TurnContextTokens is what a run measured of its model calls: the context
// size (input + cache read + cache write tokens) of its first and last
// main-conversation call. Zero means not measured.
type TurnContextTokens struct {
	FirstCall int64
	LastCall  int64
}

// Measured reports whether the run measured both calls.
func (c TurnContextTokens) Measured() bool {
	return c.FirstCall > 0 && c.LastCall > 0
}

func turnContextParam(tokens int64, measured bool) pgtype.Int4 {
	if !measured {
		return pgtype.Int4{}
	}
	return pgtype.Int4{Int32: int32(min(tokens, math.MaxInt32)), Valid: true}
}

// updateChatTurnResumePointer records the session a chat turn ran in. Empty
// values keep what is stored. For a topic turn it also records the topic
// session's measured size: the turn's last call, and its first call as the
// session's base when the session is new (freshSession: the turn abandoned
// the session it resumed). A turn that measured nothing (a backend without
// per-call usage, or an older daemon) leaves the stored figures alone: the
// restart decision is never made on an estimate, so such a topic simply does
// not restart until a measured turn reports again.
func updateChatTurnResumePointer(ctx context.Context, qtx *db.Queries, t db.AgentTaskQueue, sessionID, workDir string, runtimeID pgtype.UUID, turn TurnContextTokens, freshSession bool) error {
	session := pgtype.Text{String: sessionID, Valid: sessionID != ""}
	dir := pgtype.Text{String: workDir, Valid: workDir != ""}
	if t.ChatTopicID.Valid {
		measured := turn.Measured()
		if !measured {
			slog.DebugContext(ctx, "chat topic turn reported no call context; keeping the topic's measured size",
				"task_id", uuidString(t.ID), "topic_id", uuidString(t.ChatTopicID))
		}
		if err := qtx.UpdateChatTopicSession(ctx, db.UpdateChatTopicSessionParams{
			ID:                     t.ChatTopicID,
			SessionID:              session,
			WorkDir:                dir,
			RuntimeID:              runtimeID,
			FirstCallContextTokens: turnContextParam(turn.FirstCall, measured),
			LastCallContextTokens:  turnContextParam(turn.LastCall, measured),
			FreshSession:           freshSession,
		}); err != nil {
			return fmt.Errorf("update chat topic resume pointer: %w", err)
		}
		return nil
	}
	if err := qtx.UpdateChatSessionSession(ctx, db.UpdateChatSessionSessionParams{
		ID:        t.ChatSessionID,
		AgentID:   t.AgentID,
		SessionID: session,
		WorkDir:   dir,
		RuntimeID: runtimeID,
	}); err != nil {
		return fmt.Errorf("update chat session resume pointer: %w", err)
	}
	if sessionID == "" && workDir == "" {
		return nil
	}
	if err := qtx.UpsertChatSessionAgentStateCoalesce(ctx, db.UpsertChatSessionAgentStateCoalesceParams{
		ChatSessionID: t.ChatSessionID,
		AgentID:       t.AgentID,
		RuntimeID:     runtimeID,
		SessionID:     session,
		WorkDir:       dir,
	}); err != nil {
		return fmt.Errorf("update chat session agent state: %w", err)
	}
	return nil
}

// clearChatTurnResumePointerIfMatches drops the turn's resume pointer while it
// still names sessionID on the turn's runtime.
func clearChatTurnResumePointerIfMatches(ctx context.Context, qtx *db.Queries, t db.AgentTaskQueue, sessionID string) error {
	session := pgtype.Text{String: sessionID, Valid: true}
	if t.ChatTopicID.Valid {
		return qtx.ClearChatTopicSessionIfMatches(ctx, db.ClearChatTopicSessionIfMatchesParams{
			ID:        t.ChatTopicID,
			SessionID: session,
			RuntimeID: t.RuntimeID,
		})
	}
	if err := qtx.ClearChatSessionSessionIfMatches(ctx, db.ClearChatSessionSessionIfMatchesParams{
		ID:        t.ChatSessionID,
		AgentID:   t.AgentID,
		SessionID: session,
		RuntimeID: t.RuntimeID,
	}); err != nil {
		return err
	}
	return qtx.ClearChatSessionAgentStateIfMatches(ctx, db.ClearChatSessionAgentStateIfMatchesParams{
		ChatSessionID: t.ChatSessionID,
		AgentID:       t.AgentID,
		SessionID:     session,
		RuntimeID:     t.RuntimeID,
	})
}

// AdvanceCancelledChatTurnPointer moves a cancelled chat turn's pointer onto
// the session it recorded. Each statement reads the task row itself and
// matches only its own kind of turn, so running both is exact.
func AdvanceCancelledChatTurnPointer(ctx context.Context, qtx *db.Queries, taskID pgtype.UUID) error {
	if err := qtx.AdvanceCancelledChatSessionPointer(ctx, taskID); err != nil {
		return err
	}
	if err := qtx.AdvanceCancelledChatSessionAgentState(ctx, taskID); err != nil {
		return err
	}
	return qtx.AdvanceCancelledChatTopicPointer(ctx, taskID)
}

// stampChatTurnRollover keeps the last-session fallback from jumping back to a
// session older than a turn that overflowed its context: the topic's sessions
// for a topic turn, the chat's otherwise.
func stampChatTurnRollover(ctx context.Context, qtx *db.Queries, t db.AgentTaskQueue) error {
	if t.ChatTopicID.Valid {
		return qtx.MarkChatTopicFreshSession(ctx, db.MarkChatTopicFreshSessionParams{ID: t.ChatTopicID, Restarted: true})
	}
	return qtx.StampChatSessionRolloverAt(ctx, db.StampChatSessionRolloverAtParams{ID: t.ChatSessionID, AgentID: t.AgentID})
}
