package qq

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	msgFreshPending = "✅ Fresh start ready. Your next chat message will run without previous context."
	msgChatStarted  = "✅ Started a new Multica chat. Your next message will enter it."
	msgIssueUsage   = "Please include an issue title. Use:\n\n/issue <title>\n[description] (optional)"
)

type bindingMinter interface {
	Mint(ctx context.Context, workspaceID, installationID pgtype.UUID, qqUserID string) (BindingToken, error)
}

// OutboundReplier implements engine.OutboundReplier for QQ.
type OutboundReplier struct {
	binding     bindingMinter
	box         *secretbox.Box
	appURL      string
	bindingPath string
	apiBase     string
	tokenURL    string
	logger      *slog.Logger
}

type OutboundReplierConfig struct {
	Binding     bindingMinter
	Box         *secretbox.Box
	AppURL      string
	BindingPath string
	APIBase     string
	TokenURL    string
	Logger      *slog.Logger
}

var _ engine.OutboundReplier = (*OutboundReplier)(nil)

func NewOutboundReplier(cfg OutboundReplierConfig) *OutboundReplier {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	bindingPath := cfg.BindingPath
	if bindingPath == "" {
		bindingPath = "/qq/bind"
	}
	if !strings.HasPrefix(bindingPath, "/") {
		bindingPath = "/" + bindingPath
	}
	return &OutboundReplier{
		binding:     cfg.Binding,
		box:         cfg.Box,
		appURL:      strings.TrimRight(cfg.AppURL, "/"),
		bindingPath: bindingPath,
		apiBase:     cfg.APIBase,
		tokenURL:    cfg.TokenURL,
		logger:      logger,
	}
}

func (r *OutboundReplier) Reply(ctx context.Context, inst engine.ResolvedInstallation, msg channel.InboundMessage, res engine.Result) {
	var text string
	switch res.Outcome {
	case engine.OutcomeNeedsBinding:
		if err := r.sendBindingPrompt(ctx, inst, msg, res); err != nil {
			r.logger.WarnContext(ctx, "qq replier: binding prompt failed",
				"installation_id", util.UUIDToString(inst.ID), "error", err)
		}
		return
	case engine.OutcomeAgentOffline:
		text = "This agent is offline. Start its runtime in Multica, then send your message again."
	case engine.OutcomeAgentArchived:
		text = "This agent is archived. Restore it in Multica before continuing."
	case engine.OutcomeInvokeDenied:
		text = "You don't have permission to run this agent. Check your workspace access in Multica."
	case engine.OutcomeFreshPending:
		text = msgFreshPending
	case engine.OutcomeChatStarted:
		text = msgChatStarted
	case engine.OutcomeHelp:
		text = strings.ReplaceAll(engine.HelpTextEnglish, "`", "")
	case engine.OutcomeIssueUsage:
		text = msgIssueUsage
	case engine.OutcomeIngested:
		if res.IssueID.Valid {
			text = "Created " + res.IssueIdentifier + ": " + res.IssueTitle
			if res.IssueDuplicate {
				text = "This issue already exists: " + res.IssueIdentifier
			}
		}
	case engine.OutcomeDropped:
		switch res.DropReason {
		case engine.DropReasonNonWorkspaceMember:
			text = "You are no longer a member of this Multica workspace."
		case engine.DropReasonRevokedInstallation:
			text = "This QQ bot isn't connected to Multica (or was disconnected). Ask a workspace admin to reconnect it."
		}
	}
	if text == "" {
		return
	}
	if err := r.post(ctx, inst, msg, text); err != nil {
		r.logger.WarnContext(ctx, "qq replier: status reply failed",
			"installation_id", util.UUIDToString(inst.ID), "error", err)
	}
}

func (r *OutboundReplier) sendBindingPrompt(ctx context.Context, inst engine.ResolvedInstallation, msg channel.InboundMessage, res engine.Result) error {
	if msg.Source.ChatType == channel.ChatTypeGroup {
		return r.post(ctx, inst, msg, "To link your QQ account to Multica, open a private chat with this bot and send a message there.")
	}
	sender := res.Sender
	if sender == "" {
		sender = msg.Source.SenderID
	}
	if sender == "" {
		return errors.New("missing sender id")
	}
	if r.binding == nil {
		return errors.New("binding service not configured")
	}
	if r.appURL == "" {
		return errors.New("app url not configured")
	}
	token, err := r.binding.Mint(ctx, inst.WorkspaceID, inst.ID, sender)
	if err != nil {
		return fmt.Errorf("mint binding token: %w", err)
	}
	bindURL := r.appURL + r.bindingPath + "?token=" + url.QueryEscape(token.Raw)
	return r.post(ctx, inst, msg, "👋 To start chatting with me, link your QQ account to Multica:\n"+bindURL+"\n(This link expires in 15 minutes.)")
}

func (r *OutboundReplier) post(ctx context.Context, inst engine.ResolvedInstallation, msg channel.InboundMessage, text string) error {
	row, ok := inst.Platform.(db.ChannelInstallation)
	if !ok {
		return errors.New("installation platform row unavailable")
	}
	creds, err := decodeCredentials(row.Config, r.box)
	if err != nil {
		return fmt.Errorf("decode credentials: %w", err)
	}
	client := NewClient(ClientConfig{
		AppID: creds.AppID, AppSecret: creds.AppSecret, APIBase: r.apiBase, TokenURL: r.tokenURL,
	})
	_, err = client.SendText(ctx, msg.Source.ChatType, msg.Source.ChatID, msg.MessageID, 1, text)
	return err
}
