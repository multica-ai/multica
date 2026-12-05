package lark

import (
	"context"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// OutboundReply holds Multica's own persisted assistant Markdown and bound
// attachments for a reply sent to Feishu as an interactive card. Feishu's IM
// GetMessage endpoint does not return schema-2.0 interactive card bodies
// faithfully, so resolving bot-authored cards from local provenance keeps
// quoted replies and newly-created topics grounded in what the agent actually
// sent.
type OutboundReply struct {
	ChatMessageID string
	Content       string
	Attachments   []OutboundReplyAttachment
}

// OutboundReplyAttachment describes one attachment bound to a persisted
// assistant reply so explicit quotes/forwards can re-bind it into the new turn.
type OutboundReplyAttachment struct {
	ID          string
	Filename    string
	ContentType string
	SizeBytes   int64
}

// OutboundReplyResolver looks up Multica's own persisted assistant replies by
// Feishu message_id, scoped to the active installation and the same Feishu chat.
type OutboundReplyResolver interface {
	ResolveOutboundReplies(ctx context.Context, appID string, chatID ChatID, messageIDs []string) map[string]OutboundReply
}

type outboundReplyQueries interface {
	GetChannelInstallationByAppID(ctx context.Context, arg db.GetChannelInstallationByAppIDParams) (db.ChannelInstallation, error)
	ListChannelOutboundMessagesByIDs(ctx context.Context, arg db.ListChannelOutboundMessagesByIDsParams) ([]db.ChannelOutboundMessage, error)
	GetChatMessageByTaskAssistant(ctx context.Context, taskID pgtype.UUID) (db.ChatMessage, error)
	GetChatSession(ctx context.Context, id pgtype.UUID) (db.ChatSession, error)
	ListAttachmentsByChatMessage(ctx context.Context, arg db.ListAttachmentsByChatMessageParams) ([]db.Attachment, error)
}

type dbOutboundReplyResolver struct {
	q      outboundReplyQueries
	logger *slog.Logger
}

// NewDBOutboundReplyResolver builds an OutboundReplyResolver backed by *db.Queries.
func NewDBOutboundReplyResolver(q outboundReplyQueries, logger *slog.Logger) OutboundReplyResolver {
	if q == nil {
		return nil
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &dbOutboundReplyResolver{q: q, logger: logger}
}

func (r *dbOutboundReplyResolver) ResolveOutboundReplies(ctx context.Context, appID string, chatID ChatID, messageIDs []string) map[string]OutboundReply {
	if r == nil || r.q == nil || appID == "" || chatID == "" || len(messageIDs) == 0 || ctx.Err() != nil {
		return nil
	}
	uniq := make([]string, 0, len(messageIDs))
	seen := make(map[string]bool, len(messageIDs))
	for _, id := range messageIDs {
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		uniq = append(uniq, id)
	}
	if len(uniq) == 0 {
		return nil
	}
	inst, err := r.q.GetChannelInstallationByAppID(ctx, db.GetChannelInstallationByAppIDParams{
		ChannelType: channelTypeFeishu,
		AppID:       appID,
	})
	if err != nil {
		r.logger.Warn("lark enricher: outbound installation lookup failed", "app_id", appID, "err", err)
		return nil
	}
	if InstallationStatus(inst.Status) != InstallationActive || !inst.WorkspaceID.Valid {
		return nil
	}
	rows, err := r.q.ListChannelOutboundMessagesByIDs(ctx, db.ListChannelOutboundMessagesByIDsParams{
		InstallationID:    inst.ID,
		ChannelMessageIds: uniq,
	})
	if err != nil {
		r.logger.Warn("lark enricher: outbound message lookup failed", "app_id", appID, "count", len(uniq), "err", err)
		return nil
	}
	if len(rows) == 0 {
		return nil
	}

	resolved := make(map[string]OutboundReply, len(rows))
	for _, row := range rows {
		if ctx.Err() != nil {
			break
		}
		if row.ChannelType != channelTypeFeishu || row.OutboundKind != "task_reply" || !row.TaskID.Valid {
			continue
		}
		msg, err := r.q.GetChatMessageByTaskAssistant(ctx, row.TaskID)
		if err != nil {
			r.logger.Warn("lark enricher: outbound assistant message lookup failed",
				"message_id", row.ChannelMessageID, "task_id", uuidString(row.TaskID), "err", err)
			continue
		}
		// Enforce same-installation and same-chat provenance so a message_id
		// from another chat cannot be resolved into this turn's context.
		if !msg.ChannelOutboundType.Valid || msg.ChannelOutboundType.String != channelTypeFeishu ||
			msg.ChannelOutboundInstallationID != inst.ID ||
			!msg.ChannelOutboundChatID.Valid || msg.ChannelOutboundChatID.String != string(chatID) {
			continue
		}
		sess, err := r.q.GetChatSession(ctx, msg.ChatSessionID)
		if err != nil || sess.WorkspaceID != inst.WorkspaceID || sess.Status != "active" {
			continue
		}
		reply := OutboundReply{
			ChatMessageID: uuidString(msg.ID),
			Content:       strings.TrimSpace(msg.Content),
		}
		atts, err := r.q.ListAttachmentsByChatMessage(ctx, db.ListAttachmentsByChatMessageParams{
			ChatMessageID: msg.ID,
			WorkspaceID:   inst.WorkspaceID,
		})
		if err != nil {
			r.logger.Warn("lark enricher: outbound attachment lookup failed",
				"message_id", row.ChannelMessageID, "chat_message_id", reply.ChatMessageID, "err", err)
		} else if len(atts) > 0 {
			reply.Attachments = make([]OutboundReplyAttachment, 0, len(atts))
			for _, att := range atts {
				if att.WorkspaceID != inst.WorkspaceID {
					continue
				}
				reply.Attachments = append(reply.Attachments, OutboundReplyAttachment{
					ID:          uuidString(att.ID),
					Filename:    att.Filename,
					ContentType: att.ContentType,
					SizeBytes:   att.SizeBytes,
				})
			}
		}
		if reply.Content == "" && len(reply.Attachments) == 0 {
			continue
		}
		resolved[row.ChannelMessageID] = reply
	}
	if len(resolved) == 0 {
		return nil
	}
	return resolved
}

func storedAttachmentKind(contentType, filename string) channel.MsgType {
	if isImageAttachment(contentType, filename) {
		return channel.MsgTypeImage
	}
	ct := strings.ToLower(strings.TrimSpace(strings.Split(contentType, ";")[0]))
	switch {
	case strings.HasPrefix(ct, "audio/"):
		return channel.MsgTypeAudio
	case strings.HasPrefix(ct, "video/"):
		return channel.MsgTypeVideo
	default:
		return channel.MsgTypeFile
	}
}
