package express

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

func (s *Service) ResolverSet() engine.ResolverSet {
	return engine.ResolverSet{
		Installation: s, Identity: s, Dedup: s, Audit: s, Replier: s,
		Session: sessionBinder{engine.NewChatSession(s.q, s.tx, TypeExpress, engine.SessionTitles{
			Group: "eXpress group", Direct: "eXpress direct message", Fallback: "eXpress chat",
		})},
		OriginType: "express_chat",
	}
}

func (s *Service) ResolveInstallation(ctx context.Context, msg channel.InboundMessage) (engine.ResolvedInstallation, error) {
	var route callbackRoute
	if json.Unmarshal(msg.Raw, &route) != nil {
		return engine.ResolvedInstallation{}, engine.ErrInstallationNotFound
	}
	id, err := util.ParseUUID(route.InstallationID)
	if err != nil || !id.Valid {
		return engine.ResolvedInstallation{}, engine.ErrInstallationNotFound
	}
	row, err := s.activeInstallation(ctx, id)
	if errors.Is(err, ErrNotFound) || (err == nil && !row.InstalledAt.Time.Equal(route.InstalledAt)) {
		return engine.ResolvedInstallation{}, engine.ErrInstallationNotFound
	}
	if err != nil {
		return engine.ResolvedInstallation{}, err
	}
	return engine.ResolvedInstallation{
		ID: row.ID, WorkspaceID: row.WorkspaceID, AgentID: row.AgentID, InstallerUserID: row.InstallerUserID, Active: true, Platform: row,
	}, nil
}

func (s *Service) ResolveSender(ctx context.Context, inst engine.ResolvedInstallation, msg channel.InboundMessage) (engine.ResolvedIdentity, error) {
	binding, err := s.q.GetChannelUserBindingByUserID(ctx, db.GetChannelUserBindingByUserIDParams{InstallationID: inst.ID, ChannelUserID: msg.Source.SenderID})
	if errors.Is(err, pgx.ErrNoRows) {
		return engine.ResolvedIdentity{}, engine.ErrSenderUnbound
	}
	if err != nil {
		return engine.ResolvedIdentity{}, err
	}
	if binding.WorkspaceID != inst.WorkspaceID || binding.ChannelType != string(TypeExpress) {
		return engine.ResolvedIdentity{}, engine.ErrSenderUnbound
	}
	member, err := s.q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: binding.MulticaUserID, WorkspaceID: inst.WorkspaceID})
	if errors.Is(err, pgx.ErrNoRows) {
		return engine.ResolvedIdentity{}, engine.ErrSenderNotMember
	}
	if err != nil {
		return engine.ResolvedIdentity{}, err
	}
	return engine.ResolvedIdentity{UserID: member.UserID}, nil
}

func (s *Service) RecordDrop(ctx context.Context, inst pgtype.UUID, msg channel.InboundMessage, reason engine.DropReason) error {
	return s.q.RecordChannelInboundDrop(ctx, db.RecordChannelInboundDropParams{
		ID: dbid.NewV7(), ChannelType: string(TypeExpress), EventType: "command", DropReason: string(reason), InstallationID: inst,
		ChannelChatID:    pgtype.Text{String: msg.Source.ChatID, Valid: msg.Source.ChatID != ""},
		ChannelEventID:   pgtype.Text{String: msg.EventID, Valid: msg.EventID != ""},
		ChannelMessageID: pgtype.Text{String: msg.MessageID, Valid: msg.MessageID != ""},
	})
}

type sessionBinder struct {
	session *engine.ChatSession
}

func ensureInput(inst engine.ResolvedInstallation, sender pgtype.UUID, msg channel.InboundMessage) engine.EnsureSessionInput {
	return engine.EnsureSessionInput{
		WorkspaceID: inst.WorkspaceID, AgentID: inst.AgentID, InstallationID: inst.ID, Sender: sender,
		BindingKey: msg.Source.ChatID, ChatType: msg.Source.ChatType, BindingConfig: []byte("{}"),
	}
}

func (b sessionBinder) EnsureSession(ctx context.Context, p engine.EnsureSessionParams) (pgtype.UUID, error) {
	return b.session.EnsureSession(ctx, ensureInput(p.Installation, p.Sender, p.Message))
}

func (b sessionBinder) StartSession(ctx context.Context, p engine.StartSessionParams) (engine.StartSessionResult, error) {
	out, err := b.session.StartSession(ctx, engine.StartSessionInput{
		EnsureSessionInput: ensureInput(p.Installation, p.Creator, p.Message), Initiator: p.Sender,
		Body: p.Message.Text, CommandText: p.Message.CommandText, MessageID: p.Message.MessageID,
		ClaimToken: p.ClaimToken, MediaPendingSeconds: p.MediaPendingSeconds, BeforeCommit: p.BeforeCommit,
		PersistMessage: p.PersistMessage, HistoryBoundaryPending: p.HistoryBoundaryPending,
	})
	return engine.StartSessionResult{SessionID: out.SessionID, BindingID: out.BindingID, RouteRevision: out.RouteRevision, Append: out.Append}, err
}

func (b sessionBinder) MarkPendingFresh(ctx context.Context, session pgtype.UUID, messageID string) error {
	return b.session.MarkPendingFresh(ctx, session, messageID)
}

func (b sessionBinder) AppendMessage(ctx context.Context, p engine.AppendParams) (engine.AppendResult, error) {
	return b.session.AppendUserMessage(ctx, engine.AppendInput{
		SessionID: p.SessionID, Sender: p.Sender, InstallationID: p.InstallationID, Body: p.Message.Text,
		CommandText: p.Message.CommandText, MessageID: p.Message.MessageID, ClaimToken: p.ClaimToken,
		MediaPendingSeconds: p.MediaPendingSeconds, ForceFresh: p.Message.ForceFresh,
	})
}

func (b sessionBinder) BindMedia(ctx context.Context, p engine.BindMediaParams) (engine.BindMediaResult, error) {
	return b.session.BindMediaRefsWithResult(ctx, engine.BindMediaInput{
		MessageID: p.MessageID, SessionID: p.SessionID, WorkspaceID: p.WorkspaceID, Sender: p.Sender, MediaRefs: p.MediaRefs,
	})
}
