package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// resolveQuotedChatMessage checks that a quote points at something the sender
// can see in this chat. The caller holds the session lock. Hidden inputs,
// other chats, system notices and failed turns are all "not available": the
// answer must not tell a caller that an id exists elsewhere.
func resolveQuotedChatMessage(ctx context.Context, q *db.Queries, sessionID pgtype.UUID, quoted string) (pgtype.UUID, error) {
	if quoted == "" {
		return pgtype.UUID{}, nil
	}
	id, err := util.ParseUUID(quoted)
	if err != nil {
		return pgtype.UUID{}, ErrQuotedMessageUnavailable
	}
	original, err := q.GetVisibleChatMessageInSession(ctx, db.GetVisibleChatMessageInSessionParams{
		ID: id, ChatSessionID: sessionID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return pgtype.UUID{}, ErrQuotedMessageUnavailable
	}
	if err != nil {
		return pgtype.UUID{}, fmt.Errorf("load quoted chat message: %w", err)
	}
	if original.MessageKind == protocol.ChatMessageKindProjectNotice || original.FailureReason.Valid {
		return pgtype.UUID{}, ErrQuotedMessageUnavailable
	}
	return original.ID, nil
}
