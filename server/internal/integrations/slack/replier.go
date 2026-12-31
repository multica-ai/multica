package slack

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/slack-go/slack"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// This file is the Slack OutboundReplier — the engine seam that delivers a
// verdict-driven reply back to the user (MUL-3666, completing the stage-3
// Replier=nil tail). It posts through the same bot-token Send path as the
// EventChatDone outbound subscriber, so it needs no new transport.
//
// Outcomes handled:
//   - NeedsBinding: the sender is unbound. Mint a single-use binding token and
//     reply with a "link your account" prompt pointing at the in-product redeem
//     page. After they bind, their next message reaches the agent. Outside a
//     1:1 DM the prompt is ephemeral (only the sender sees it).
//   - AgentOffline / AgentArchived: a status notice so the user is not left
//     wondering why nothing happened.
//   - Ingested with an /issue created: a confirmation of the new issue.

const (
	agentOfflineText  = "⚠️ The agent is offline right now. Your message was received and will be handled once it's back online."
	agentArchivedText = "⚠️ This agent has been archived and can't respond. Please contact your workspace admin."
	freshPendingText  = "✅ Fresh start ready. Your next chat message will run without previous context."
	chatStartedText   = "✅ Started a new Multica chat. Your next message will enter it."
	issueUsageText    = "Please include an issue title. Use:\n\n`/issue <title>`\n`[description]` (optional)"
	// bindingPromptUnavailableText replaces the binding prompt in a channel
	// when Slack refuses the private (ephemeral) delivery. It carries no link:
	// a binding link redeems for whoever opens it first, so it must never be
	// posted where other people can see it. A DM to the bot is private and
	// gets the normal prompt.
	bindingPromptUnavailableText = "👋 To start chatting with me, send me a direct message first to link your Slack account to Multica."
)

// bindingMinter is the binding-token surface the replier needs.
// *BindingTokenService satisfies it.
type bindingMinter interface {
	Mint(ctx context.Context, workspaceID, installationID pgtype.UUID, slackUserID, displayName string) (BindingToken, error)
}

type controlAckLedger interface {
	RecordChannelOutboundMessage(ctx context.Context, arg db.RecordChannelOutboundMessageParams) error
}

// OutboundReplier implements engine.OutboundReplier for Slack.
type OutboundReplier struct {
	binding     bindingMinter
	decrypt     Decrypter
	newSender   func(creds credentials) replySender
	userInfo    func(ctx context.Context, creds credentials, userID string) (*slack.User, error)
	appURL      string
	bindingPath string
	logger      *slog.Logger
	ledger      controlAckLedger
}

// OutboundReplierConfig configures the replier. Binding + AppURL are required
// for the NeedsBinding prompt to work; without them the prompt is skipped (the
// offline/archived/issue notices still fire).
type OutboundReplierConfig struct {
	Binding bindingMinter
	Decrypt Decrypter
	// AppURL is the Multica web app host the user clicks into to redeem the
	// binding token (e.g. https://multica.example). It comes from MULTICA_APP_URL
	// (falling back to FRONTEND_ORIGIN) and is intentionally separate from
	// MULTICA_PUBLIC_URL, which is the backend/API public URL used for webhook and
	// daemon-facing endpoints — the bind page (/slack/bind) is served by the web
	// app, so the link must point at the app host, not the API host. Mirrors the
	// Lark replier's AppURL.
	AppURL      string
	BindingPath string // default "/slack/bind"
	Logger      *slog.Logger
	Queries     *db.Queries
}

var _ engine.OutboundReplier = (*OutboundReplier)(nil)

// NewOutboundReplier builds the replier. The sender factory mirrors the outbound
// subscriber: only the bot token is needed to post.
func NewOutboundReplier(cfg OutboundReplierConfig) *OutboundReplier {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	bindingPath := cfg.BindingPath
	if bindingPath == "" {
		bindingPath = "/slack/bind"
	}
	if !strings.HasPrefix(bindingPath, "/") {
		bindingPath = "/" + bindingPath
	}
	r := &OutboundReplier{
		binding:     cfg.Binding,
		decrypt:     cfg.Decrypt,
		appURL:      strings.TrimRight(cfg.AppURL, "/"),
		bindingPath: bindingPath,
		logger:      logger,
		ledger:      cfg.Queries,
	}
	r.newSender = func(c credentials) replySender {
		return newSlackSender(c, slack.New(c.BotToken), logger)
	}
	r.userInfo = func(ctx context.Context, c credentials, userID string) (*slack.User, error) {
		return slack.New(c.BotToken).GetUserInfoContext(ctx, userID)
	}
	return r
}

// Reply routes each outcome to its user-visible message. Errors are logged, not
// propagated: the replier runs detached from the inbound ACK path.
func (r *OutboundReplier) Reply(ctx context.Context, inst engine.ResolvedInstallation, msg channel.InboundMessage, res engine.Result) {
	switch res.Outcome {
	case engine.OutcomeNeedsBinding:
		if err := r.sendBindingPrompt(ctx, inst, msg, res); err != nil {
			r.logger.WarnContext(ctx, "slack replier: binding prompt failed",
				"installation_id", util.UUIDToString(inst.ID), "error", err)
		}
	case engine.OutcomeAgentOffline:
		if err := r.postResult(ctx, inst, msg, res, agentOfflineText); err != nil {
			r.logger.WarnContext(ctx, "slack replier: offline notice failed",
				"installation_id", util.UUIDToString(inst.ID), "error", err)
		}
	case engine.OutcomeNeedsVerification:
		if err := r.postResult(ctx, inst, msg, res, engine.VerificationNoticeEnglish(res)); err != nil {
			r.logger.WarnContext(ctx, "slack replier: verification notice failed",
				"installation_id", util.UUIDToString(inst.ID), "error", err)
		}
	case engine.OutcomeAgentArchived:
		if err := r.postResult(ctx, inst, msg, res, agentArchivedText); err != nil {
			r.logger.WarnContext(ctx, "slack replier: archived notice failed",
				"installation_id", util.UUIDToString(inst.ID), "error", err)
		}
	case engine.OutcomeFreshPending:
		if err := r.postResult(ctx, inst, msg, res, freshPendingText); err != nil {
			r.logger.WarnContext(ctx, "slack replier: fresh-start confirmation failed",
				"installation_id", util.UUIDToString(inst.ID), "error", err)
		}
	case engine.OutcomeChatStarted:
		if err := r.postResult(ctx, inst, msg, res, chatStartedText); err != nil {
			r.logger.WarnContext(ctx, "slack replier: new-chat confirmation failed", "installation_id", util.UUIDToString(inst.ID), "error", err)
		}
	case engine.OutcomeHelp:
		helpText := strings.ReplaceAll(engine.HelpTextEnglish, "`/", "`@Multica /")
		if err := r.postResult(ctx, inst, msg, res, helpText); err != nil {
			r.logger.WarnContext(ctx, "slack replier: help reply failed",
				"installation_id", util.UUIDToString(inst.ID), "error", err)
		}
	case engine.OutcomeIssueUsage:
		if err := r.postResult(ctx, inst, msg, res, issueUsageText); err != nil {
			r.logger.WarnContext(ctx, "slack replier: issue usage reply failed",
				"installation_id", util.UUIDToString(inst.ID), "error", err)
		}
	case engine.OutcomeIngested:
		// Only an /issue product result warrants an immediate reply; a plain
		// chat message stays silent (the agent's own reply lands via ChatDone).
		if res.IssueID.Valid {
			text := issueCreatedText(res)
			if res.IssueDuplicate {
				text = issueDuplicateText(res)
			}
			if err := r.postResult(ctx, inst, msg, res, text); err != nil {
				r.logger.WarnContext(ctx, "slack replier: issue outcome reply failed",
					"installation_id", util.UUIDToString(inst.ID), "error", err)
			}
		}
	}
}

func (r *OutboundReplier) postResult(ctx context.Context, inst engine.ResolvedInstallation, msg channel.InboundMessage, res engine.Result, text string) error {
	row, ok := inst.Platform.(db.ChannelInstallation)
	if !ok {
		return errors.New("installation platform row unavailable")
	}
	creds, err := decodeCredentials(row.Config, r.decrypt)
	if err != nil {
		return fmt.Errorf("decode credentials: %w", err)
	}
	kind := "control_ack"
	if res.Outcome == engine.OutcomeIngested && res.IssueID.Valid {
		kind = "issue_ack"
	}
	sent, err := r.newSender(creds).SendWithMetadata(ctx, channel.OutboundMessage{
		ChatID: msg.Source.ChatID, Text: text, ThreadID: msg.Source.ThreadID,
	}, outboundMetadata(res.ChannelBindingID, res.ChannelRouteRevision, kind))
	if err != nil {
		return fmt.Errorf("post slack reply: %w", err)
	}
	if r.ledger == nil || !res.ChannelBindingID.Valid {
		return nil
	}
	ids := sent.MessageIDs
	if len(ids) == 0 && sent.MessageID != "" {
		ids = []string{sent.MessageID}
	}
	for _, id := range ids {
		if err := r.ledger.RecordChannelOutboundMessage(ctx, db.RecordChannelOutboundMessageParams{
			OutboundInstallationID: inst.ID, OutboundChannelType: string(TypeSlack),
			OutboundMessageID: id, OutboundBindingID: res.ChannelBindingID,
			OutboundRouteRevision: res.ChannelRouteRevision, OutboundKind: kind,
		}); err != nil {
			return fmt.Errorf("record slack control acknowledgement: %w", err)
		}
	}
	return nil
}

func (r *OutboundReplier) sendBindingPrompt(ctx context.Context, inst engine.ResolvedInstallation, msg channel.InboundMessage, res engine.Result) error {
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
	token, err := r.binding.Mint(ctx, inst.WorkspaceID, inst.ID, sender, r.displayName(ctx, inst, sender))
	if err != nil {
		return fmt.Errorf("mint binding token: %w", err)
	}
	bindURL := r.appURL + r.bindingPath + "?token=" + url.QueryEscape(token.Raw)
	// Wrap the URL as an explicit Slack link <url|label>: formatMrkdwn protects
	// these from its markdown passes, so the base64url token's `_`/`-` chars are
	// not mangled into italics.
	text := "👋 To start chatting with me, link your Slack account to Multica: <" +
		bindURL + "|link your account>\n(This link expires in 15 minutes.)"
	if msg.Source.ChatType == channel.ChatTypeP2P {
		// A 1:1 DM is already private to the sender.
		return r.postResult(ctx, inst, msg, res, text)
	}
	// In a channel or multi-person DM the link must reach only the sender: the
	// token binds the sender's Slack id to whichever Multica user confirms it
	// first, so a link visible to others lets them claim the sender's identity.
	row, ok := inst.Platform.(db.ChannelInstallation)
	if !ok {
		return errors.New("installation platform row unavailable")
	}
	creds, err := decodeCredentials(row.Config, r.decrypt)
	if err != nil {
		return fmt.Errorf("decode credentials: %w", err)
	}
	ephemeralErr := r.newSender(creds).SendEphemeral(ctx, channel.OutboundMessage{
		ChatID: msg.Source.ChatID, Text: text, ThreadID: msg.Source.ThreadID,
	}, sender)
	if ephemeralErr == nil {
		return nil
	}
	// Never fall back to posting the link publicly; point the sender at a DM.
	if err := r.postResult(ctx, inst, msg, res, bindingPromptUnavailableText); err != nil {
		return fmt.Errorf("private binding prompt failed (%v) and DM notice failed: %w", ephemeralErr, err)
	}
	return fmt.Errorf("private binding prompt failed, posted DM notice instead: %w", ephemeralErr)
}

// displayName looks up what Slack calls the sender, for the confirmation page.
// Best-effort: empty when the app lacks users:read or Slack does not answer in
// time.
func (r *OutboundReplier) displayName(ctx context.Context, inst engine.ResolvedInstallation, sender string) string {
	row, ok := inst.Platform.(db.ChannelInstallation)
	if !ok || r.userInfo == nil {
		return ""
	}
	creds, err := decodeCredentials(row.Config, r.decrypt)
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(ctx, engine.DisplayNameTimeout)
	defer cancel()
	user, err := r.userInfo(ctx, creds, sender)
	if err != nil || user == nil {
		return ""
	}
	return slackDisplayName(*user)
}

func issueCreatedText(res engine.Result) string {
	id := issueResultIdentifier(res)
	title := memberIssueTitle(strings.TrimSpace(res.IssueTitle))
	if title == "" {
		return "✅ Created " + id
	}
	return "✅ Created " + id + " — " + title
}

func issueDuplicateText(res engine.Result) string {
	id := issueResultIdentifier(res)
	title := memberIssueTitle(strings.TrimSpace(res.IssueTitle))
	if title == "" {
		return "⚠️ Not created — active issue " + id + " already exists."
	}
	return "⚠️ Not created — active issue " + id + " already exists: " + title
}

func memberIssueTitle(title string) string {
	title = channel.BreakMarkdownLinkAdjacency(title)
	// formatMrkdwn deliberately preserves existing Slack entities such as
	// <url|label> and <@user>. Encode their opening delimiter before that pass
	// so member-authored links and mentions are handled as visible text.
	return strings.ReplaceAll(title, "<", "&lt;")
}

func issueResultIdentifier(res engine.Result) string {
	if res.IssueIdentifier != "" {
		return res.IssueIdentifier
	}
	return fmt.Sprintf("#%d", res.IssueNumber)
}
