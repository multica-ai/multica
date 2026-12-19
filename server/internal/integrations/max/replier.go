package max

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
)

type replier struct {
	install     *InstallService
	binding     *BindingTokenService
	frontendURL string
}

func NewReplier(install *InstallService, binding *BindingTokenService, frontendURL string) engine.OutboundReplier {
	return &replier{install: install, binding: binding, frontendURL: strings.TrimRight(frontendURL, "/")}
}

func (r *replier) Reply(ctx context.Context, inst engine.ResolvedInstallation, msg channel.InboundMessage, res engine.Result) {
	text := replyText(res)
	var route inboundRoute
	_ = json.Unmarshal(msg.Raw, &route)
	if route.HasAttachments && (res.Outcome == engine.OutcomeIngested || res.Outcome == engine.OutcomeChatStarted) {
		const note = "MAX attachments aren’t supported here. Send the content as text."
		if text == "" {
			text = note
		} else {
			text += "\n" + note
		}
	}
	if text == "" && res.Outcome != engine.OutcomeNeedsBinding {
		return
	}
	tx, row, err := r.install.lockActive(ctx, inst.ID, route.BotID)
	if errors.Is(err, pgx.ErrNoRows) || errors.Is(err, ErrNotFound) {
		return
	}
	if err != nil {
		slog.WarnContext(ctx, "MAX response routing failed", "error", err)
		return
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	if DecodePublicConfig(row.Config).webhookGeneration != route.WebhookGeneration {
		return
	}
	kind, recipient, ok := parseRecipient(msg.Source.ChatID)
	if !ok {
		return
	}
	if res.Outcome == engine.OutcomeNeedsBinding {
		if msg.Source.ChatType == channel.ChatTypeGroup {
			text = "Open a private chat with this MAX bot to link your Multica account."
		} else {
			if r.frontendURL == "" || r.binding == nil {
				return
			}
			token, err := r.binding.mint(ctx, r.binding.q.WithTx(tx), inst.WorkspaceID, inst.ID, msg.Source.SenderID)
			if err != nil {
				slog.WarnContext(ctx, "MAX binding link could not be created", "error", err)
				return
			}
			text = "Link your MAX account to Multica within 15 minutes:\n" + r.frontendURL + "/max/bind?token=" + url.QueryEscape(token.Raw)
		}
	}
	creds, err := r.install.credentials(row)
	if err == nil {
		parent := msg.MessageID
		if !isProviderMessageID(parent) {
			parent = ""
		}
		_, err = r.install.api(creds.Token).send(ctx, kind, recipient, text, parent)
	}
	commit, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
	defer cancel()
	if commitErr := tx.Commit(commit); commitErr != nil {
		slog.WarnContext(ctx, "MAX response transaction could not commit", "error", commitErr)
	}
	if err != nil {
		slog.WarnContext(ctx, "MAX response could not be sent", "error", err)
	}
}

func replyText(res engine.Result) string {
	switch res.Outcome {
	case engine.OutcomeHelp:
		return strings.ReplaceAll(engine.HelpTextEnglish, "`", "")
	case engine.OutcomeAgentOffline:
		return "The agent is offline. Try again once the agent is available."
	case engine.OutcomeAgentArchived:
		return "This agent is archived. Ask a workspace admin to restore it in Multica."
	case engine.OutcomeInvokeDenied:
		return "You don’t have access to run this agent."
	case engine.OutcomeFreshPending:
		return "Your next message will start a fresh agent session."
	case engine.OutcomeChatStarted:
		return "Started a new Multica chat."
	case engine.OutcomeIssueUsage:
		return "Send /issue followed by the issue title."
	case engine.OutcomeIngested:
		if res.IssueID.Valid {
			if res.IssueDuplicate {
				return "Issue already exists: " + res.IssueIdentifier
			}
			return "Created issue " + res.IssueIdentifier
		}
	}
	return ""
}
