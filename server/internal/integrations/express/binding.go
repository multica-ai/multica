package express

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (s *Service) Redeem(ctx context.Context, raw string, userID pgtype.UUID) (db.ChannelBindingToken, error) {
	if len(raw) != base64.RawURLEncoding.EncodedLen(32) {
		return db.ChannelBindingToken{}, ErrTokenInvalid
	}
	tx, err := s.tx.Begin(ctx)
	if err != nil {
		return db.ChannelBindingToken{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	q := s.q.WithTx(tx)
	row, err := q.ConsumeChannelBindingToken(ctx, hashToken(raw))
	if errors.Is(err, pgx.ErrNoRows) {
		return db.ChannelBindingToken{}, ErrTokenInvalid
	}
	if err != nil {
		return db.ChannelBindingToken{}, err
	}
	if row.ChannelType != string(TypeExpress) {
		return db.ChannelBindingToken{}, ErrTokenInvalid
	}
	inst, err := q.GetChannelInstallationInWorkspace(ctx, db.GetChannelInstallationInWorkspaceParams{
		ID: row.InstallationID, WorkspaceID: row.WorkspaceID, ChannelType: string(TypeExpress),
	})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (inst.Status != "active" || row.CreatedAt.Time.Before(inst.InstalledAt.Time))) {
		return db.ChannelBindingToken{}, ErrTokenInvalid
	}
	if err != nil {
		return db.ChannelBindingToken{}, err
	}
	_, err = q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: userID, WorkspaceID: row.WorkspaceID})
	if errors.Is(err, pgx.ErrNoRows) {
		return db.ChannelBindingToken{}, ErrNotMember
	}
	if err != nil {
		return db.ChannelBindingToken{}, err
	}
	_, err = q.CreateChannelUserBinding(ctx, db.CreateChannelUserBindingParams{
		WorkspaceID: row.WorkspaceID, MulticaUserID: userID, InstallationID: row.InstallationID,
		ChannelType: string(TypeExpress), ChannelUserID: row.ChannelUserID, Config: []byte("{}"),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return db.ChannelBindingToken{}, ErrAlreadyBound
	}
	if err != nil {
		return db.ChannelBindingToken{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return db.ChannelBindingToken{}, err
	}
	return row, nil
}

func (s *Service) bindingText(ctx context.Context, inst db.ChannelInstallation, msg channel.InboundMessage) (string, error) {
	if msg.Source.ChatType != channel.ChatTypeP2P {
		return "Message this bot privately to link your Multica account, then return to this chat.", nil
	}
	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	raw := base64.RawURLEncoding.EncodeToString(random[:])
	_, err := s.q.CreateChannelBindingToken(ctx, db.CreateChannelBindingTokenParams{
		TokenHash: hashToken(raw), InstallationID: inst.ID, WorkspaceID: inst.WorkspaceID,
		ChannelType: string(TypeExpress), ChannelUserID: msg.Source.SenderID,
		ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(15 * time.Minute), Valid: true},
	})
	if err != nil {
		return "", err
	}
	return "Link your Multica account to send messages to this agent. This link is valid for 15 minutes:\n" + s.appURL + "/express/bind?token=" + url.QueryEscape(raw), nil
}

func (s *Service) Reply(ctx context.Context, inst engine.ResolvedInstallation, msg channel.InboundMessage, result engine.Result) {
	row, ok := inst.Platform.(db.ChannelInstallation)
	if !ok {
		return
	}
	var text string
	switch result.Outcome {
	case engine.OutcomeNeedsBinding:
		var err error
		text, err = s.bindingText(ctx, row, msg)
		if err != nil {
			s.log.WarnContext(ctx, "eXpress binding prompt failed", "error", err)
			return
		}
	case engine.OutcomeAgentOffline:
		text = "The Multica agent is offline. Try again when its runtime is connected."
	case engine.OutcomeAgentArchived:
		text = "The Multica agent is archived."
	case engine.OutcomeInvokeDenied:
		text = "You do not have permission to use this Multica agent."
	case engine.OutcomeFreshPending:
		text = "The next message will run without the previous agent context."
	case engine.OutcomeChatStarted:
		text = "Started a new Multica chat."
	case engine.OutcomeHelp:
		text = engine.HelpTextEnglish
	case engine.OutcomeIssueUsage:
		text = "Use /issue <title> and put the optional description on the following lines."
	case engine.OutcomeIngested:
		if result.IssueID.Valid {
			link := channel.IssueWebLink(s.appURL, result.IssueWorkspaceSlug, result.IssueIdentifier)
			if result.IssueDuplicate {
				text = "This issue already exists: " + link
			} else {
				text = "Created issue " + result.IssueIdentifier + ": " + link
			}
		}
	case engine.OutcomeDropped:
		if result.DropReason == engine.DropReasonNonWorkspaceMember || result.DropReason == engine.DropReasonUnboundUser {
			text = "You need a linked Multica account and membership in this workspace."
		}
	}
	if result.Outcome != engine.OutcomeDropped {
		var route callbackRoute
		if json.Unmarshal(msg.Raw, &route) == nil && route.HasUnsupportedMedia {
			if text != "" {
				text += "\n\n"
			}
			text += unsupportedMedia
		}
	}

	if text == "" {
		return
	}
	if _, err := s.sendActive(ctx, row, msg.Source.ChatID, text); err != nil && !errors.Is(err, ErrNotFound) {
		s.log.WarnContext(ctx, "eXpress reply failed", "error", err)
	}
}
