package lark

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// OutcomeReplier reacts to the Dispatcher's verdict by posting the
// appropriate Lark-side reply card. This is the outbound half of the
// `EventEmitter` contract in hub.go: NeedsBinding sends the binding
// prompt to the sender's open_id, AgentOffline / AgentArchived send
// a status notice into the chat, and FreshPending / IssueUsage send
// command guidance. OutcomeIngested is owned by the Patcher (task
// lifecycle); OutcomeDropped is silent.
//
// Reply is best-effort by design: a transient Lark outage MUST NOT
// fail the inbound pipeline. Any command state or chat message is already
// durable by the time we get here, so a reply failure cannot roll it back.
// Errors are logged and swallowed.
type OutcomeReplier interface {
	Reply(ctx context.Context, inst Installation, msg InboundMessage, res DispatchResult)
}

// OutcomeReplierQueries is the narrow subset of *db.Queries the
// replier needs. Pinned via an interface so tests substitute a fake.
type OutcomeReplierQueries interface {
	GetAgent(ctx context.Context, id pgtype.UUID) (db.Agent, error)
}

// BindingTokenMinter is the narrow dependency the outcome replier needs from
// BindingTokenService. Keeping this as an interface lets tests pin the Lark
// binding URL without constructing a database-backed token service.
type BindingTokenMinter interface {
	Mint(ctx context.Context, workspaceID, installationID pgtype.UUID, openID OpenID) (BindingToken, error)
}

// noopReplier is the safe default when Lark is wired without an
// outbound APIClient (stub) or without a BindingTokenService. It
// logs each outcome that would have produced a reply so an operator
// can see the gap in production logs.
type noopReplier struct {
	log *slog.Logger
}

func (n *noopReplier) Reply(ctx context.Context, inst Installation, msg InboundMessage, res DispatchResult) {
	switch res.Outcome {
	case OutcomeNeedsBinding, OutcomeAgentOffline, OutcomeAgentArchived, OutcomeFreshPending, OutcomeChatStarted, Outcome(engine.OutcomeHelp), OutcomeIssueUsage:
		n.log.Warn("lark outcome replier: outbound reply skipped (replier not wired)",
			"outcome", string(res.Outcome),
			"installation_id", uuidString(inst.ID),
			"chat_id", string(msg.ChatID),
			"open_id", string(msg.SenderOpenID),
		)
	}
}

// NewNoopOutcomeReplier returns the no-op replier. Used as the
// fallback when the production wiring is incomplete (e.g. stub
// APIClient, no binding token service).
func NewNoopOutcomeReplier(log *slog.Logger) OutcomeReplier {
	if log == nil {
		log = slog.Default()
	}
	return &noopReplier{log: log}
}

// LarkOutcomeReplier is the production OutcomeReplier. It composes:
//
//   - APIClient — to send the binding prompt card (open_id-targeted)
//     and the offline/archived notice cards (chat_id-targeted).
//   - BindingTokenService — to mint a one-shot binding token for the
//     NeedsBinding flow.
//   - CredentialsResolver — to decrypt app_secret per call (the
//     plaintext secret never lives on the in-memory installation row).
//   - OutcomeReplierQueries — for the agent name shown on cards.
//
// The replier is constructed once at boot and shared across the Hub's
// supervisor goroutines; all dependencies must be goroutine-safe
// (the standard implementations are).
type LarkOutcomeReplier struct {
	client       APIClient
	bindingSvc   BindingTokenMinter
	credentials  CredentialsResolver
	queries      OutcomeReplierQueries
	appURL       string // e.g. https://multica.example, trailing slash trimmed
	bindingPath  string // path component of the binding URL, default "/lark/bind"
	noticeHeader string // header text used by the offline/archived cards
	log          *slog.Logger
}

// OutcomeReplierConfig wires the production replier. AppURL is the Multica web
// app host the user clicks into to redeem the binding token or open an issue
// (e.g. https://multica.example). It comes from MULTICA_APP_URL and is
// intentionally separate from MULTICA_PUBLIC_URL, which is the backend/API
// public URL used for webhook and daemon-facing endpoints. Empty means the
// binding flow can only log the open_id, not produce a clickable card. The
// other fields default at construction.
type OutcomeReplierConfig struct {
	APIClient   APIClient
	BindingSvc  BindingTokenMinter
	Credentials CredentialsResolver
	Queries     OutcomeReplierQueries
	AppURL      string
	BindingPath string
	Logger      *slog.Logger
}

// NewLarkOutcomeReplier validates the configuration and returns the
// production replier. Missing dependencies fall back to noop so the
// boot path stays robust on partially-configured deployments.
func NewLarkOutcomeReplier(cfg OutcomeReplierConfig) OutcomeReplier {
	log := cfg.Logger
	if log == nil {
		log = slog.Default()
	}
	if cfg.APIClient == nil || cfg.BindingSvc == nil || cfg.Credentials == nil || cfg.Queries == nil {
		return NewNoopOutcomeReplier(log)
	}
	if !cfg.APIClient.IsConfigured() {
		log.Warn("lark outcome replier: APIClient.IsConfigured()=false; downgrading to noop replier")
		return NewNoopOutcomeReplier(log)
	}
	if cfg.AppURL == "" {
		log.Warn("lark outcome replier: MULTICA_APP_URL not set; binding prompt CTA will not work")
	}
	bindingPath := cfg.BindingPath
	if bindingPath == "" {
		bindingPath = "/lark/bind"
	}
	if !strings.HasPrefix(bindingPath, "/") {
		bindingPath = "/" + bindingPath
	}
	return &LarkOutcomeReplier{
		client:       cfg.APIClient,
		bindingSvc:   cfg.BindingSvc,
		credentials:  cfg.Credentials,
		queries:      cfg.Queries,
		appURL:       strings.TrimRight(cfg.AppURL, "/"),
		bindingPath:  bindingPath,
		noticeHeader: "Multica",
		log:          log,
	}
}

// Reply implements OutcomeReplier. Reads carefully — the switch is
// the SOURCE OF TRUTH for which outcomes generate a reply, and a
// missing branch silently drops the user-visible side effect.
func (r *LarkOutcomeReplier) Reply(ctx context.Context, inst Installation, msg InboundMessage, res DispatchResult) {
	switch res.Outcome {
	case OutcomeNeedsBinding:
		if err := r.sendBindingPrompt(ctx, inst, msg, res); err != nil {
			r.log.Warn("lark outcome replier: binding prompt failed",
				"installation_id", uuidString(inst.ID),
				"open_id", string(res.SenderOpenID),
				"err", err.Error(),
			)
		}
	case OutcomeAgentOffline:
		if err := r.sendChatNotice(ctx, inst, msg, agentOfflineCopy); err != nil {
			r.log.Warn("lark outcome replier: offline notice failed",
				"installation_id", uuidString(inst.ID),
				"chat_id", string(msg.ChatID),
				"err", err.Error(),
			)
		}
	case OutcomeAgentArchived:
		if err := r.sendChatNotice(ctx, inst, msg, agentArchivedCopy); err != nil {
			r.log.Warn("lark outcome replier: archived notice failed",
				"installation_id", uuidString(inst.ID),
				"chat_id", string(msg.ChatID),
				"err", err.Error(),
			)
		}
	case OutcomeFreshPending:
		if err := r.sendChatNotice(ctx, inst, msg, freshPendingCopy); err != nil {
			r.log.Warn("lark outcome replier: fresh-start confirmation failed",
				"installation_id", uuidString(inst.ID),
				"chat_id", string(msg.ChatID),
				"err", err.Error(),
			)
		}
	case OutcomeChatStarted:
		if err := r.sendChatNotice(ctx, inst, msg, chatStartedCopy); err != nil {
			r.log.Warn("lark outcome replier: new-chat confirmation failed", "installation_id", uuidString(inst.ID), "chat_id", string(msg.ChatID), "err", err.Error())
		}
	case Outcome(engine.OutcomeHelp):
		if err := r.sendChatNotice(ctx, inst, msg, engine.HelpTextChinese); err != nil {
			r.log.Warn("lark outcome replier: help reply failed",
				"installation_id", uuidString(inst.ID),
				"chat_id", string(msg.ChatID),
				"err", err.Error(),
			)
		}
	case OutcomeIssueUsage:
		copy := issueUsageCopy
		if res.IssueUsageHadMedia {
			copy = issueUsageWithMediaCopy
		}
		if err := r.sendNoticeCard(ctx, inst, msg, copy, commandReplyTarget(msg)); err != nil {
			r.log.Warn("lark outcome replier: issue usage reply failed",
				"installation_id", uuidString(inst.ID),
				"chat_id", string(msg.ChatID),
				"err", err.Error(),
			)
		}
	case OutcomeIngested:
		// The agent's chat reply itself goes through the Patcher. An /issue
		// command gets an immediate product result: either the newly created
		// issue or the active duplicate that blocked it. Gate on IssueID.Valid
		// so a plain chat message stays silent here.
		if res.IssueID.Valid {
			if err := r.sendIssueOutcome(ctx, inst, msg, res); err != nil {
				r.log.Warn("lark outcome replier: issue outcome reply failed",
					"installation_id", uuidString(inst.ID),
					"chat_id", string(msg.ChatID),
					"issue_id", uuidString(res.IssueID),
					"err", err.Error(),
				)
			}
		}
	case OutcomeIssueSubscription:
		text := engine.SubscriptionReplyText(engineSubscriptionResult(res), r.appURL, nil)
		if err := r.sendReplyText(ctx, inst, msg, text); err != nil {
			r.log.Warn("lark outcome replier: issue subscription reply failed",
				"installation_id", uuidString(inst.ID),
				"chat_id", string(msg.ChatID),
				"err", err.Error(),
			)
		}
	case OutcomeDropped:
		// OutcomeDropped is informational; no user-visible reply.
	}
}

func engineSubscriptionResult(res DispatchResult) engine.Result {
	return engine.Result{
		IssueID:            res.IssueID,
		IssueNumber:        res.IssueNumber,
		IssueIdentifier:    res.IssueIdentifier,
		IssueWorkspaceSlug: res.IssueWorkspaceSlug,
		IssueTitle:         res.IssueTitle,
		Subscription:       res.Subscription,
	}
}

func (r *LarkOutcomeReplier) sendBindingPrompt(ctx context.Context, inst Installation, msg InboundMessage, res DispatchResult) error {
	if res.SenderOpenID == "" {
		return errors.New("missing sender open_id")
	}
	if r.appURL == "" {
		return errors.New("app_url not configured")
	}
	token, err := r.bindingSvc.Mint(ctx, inst.WorkspaceID, inst.ID, res.SenderOpenID)
	if err != nil {
		return fmt.Errorf("mint binding token: %w", err)
	}
	bindURL := r.appURL + r.bindingPath + "?token=" + url.QueryEscape(token.Raw)
	creds, err := r.installationCredentials(inst)
	if err != nil {
		return err
	}
	if err := r.client.SendBindingPromptCard(ctx, BindingPromptParams{
		InstallationID: creds,
		OpenID:         res.SenderOpenID,
		BindURL:        bindURL,
	}); err != nil {
		if msg.ChatType == ChatTypeGroup && isBindingPromptUnavailable(err) {
			if fallbackErr := r.sendChatNotice(ctx, inst, msg, bindingPromptUnavailableCopy); fallbackErr != nil {
				return fmt.Errorf("send binding prompt fallback failed after private prompt unavailable: %v: %w", err, fallbackErr)
			}
			return nil
		}
		return err
	}
	// The binding card lands in the member's private chat with the bot, so
	// a group trigger would otherwise get no visible reply at all and the
	// bot looks unresponsive. Point the member at their private chat
	// without stating their binding status in front of the group; the
	// bind link itself stays private.
	if msg.ChatType == ChatTypeGroup {
		if ackErr := r.sendChatNotice(ctx, inst, msg, bindingPromptSentCopy); ackErr != nil {
			return fmt.Errorf("binding prompt sent but group notice failed: %w", ackErr)
		}
	}
	return nil
}

func isBindingPromptUnavailable(err error) bool {
	return larkErrorCode(err) == codeNoAvailability
}

// sendIssueOutcome posts either the created confirmation or active-duplicate
// conflict as plain text, with a link to the relevant issue when configured.
func (r *LarkOutcomeReplier) sendIssueOutcome(ctx context.Context, inst Installation, msg InboundMessage, res DispatchResult) error {
	text := issueCreatedText(res, r.appURL)
	if res.IssueDuplicate {
		text = issueDuplicateText(res, r.appURL)
	} else if res.IssueChatSubscribed {
		text += "\n" + engine.IssueChatSubscribedNote(engineSubscriptionResult(res))
	}
	return r.sendReplyText(ctx, inst, msg, text)
}

// sendReplyText posts a command's plain-text result (/issue, /subscribe,
// /unsubscribe) in a topic under the command message; see commandReplyTarget.
func (r *LarkOutcomeReplier) sendReplyText(ctx context.Context, inst Installation, msg InboundMessage, text string) error {
	if msg.ChatID == "" {
		return errors.New("missing chat_id")
	}
	creds, err := r.installationCredentials(inst)
	if err != nil {
		return err
	}
	// Share the Patcher's classified fallback: a thread reply that
	// fails because the topic cannot receive it (recalled trigger,
	// topics disabled, aggregated message) falls back to a chat-level
	// send so the product result is not lost; transport/5xx/rate-limit
	// failures stay failures rather than leaking into the group chat.
	return sendWithReplyFallback(r.log, "send issue outcome text", commandReplyTarget(msg), func(t ReplyTarget) error {
		_, err := r.client.SendTextMessage(ctx, SendTextParams{
			InstallationID: creds,
			ChatID:         msg.ChatID,
			Text:           text,
			ReplyTarget:    t,
		})
		return err
	})
}

// commandReplyTarget places a group command's reply in a topic under the
// command message, opening one when the command was sent at chat level, so
// command results and the subscription updates that follow (posted under the
// same message, see chatPoster) stay out of the main chat. Agent replies keep
// inboundReplyTarget: a follow-up inside a new topic would start a separate
// topic session. Direct messages stay chat-level.
func commandReplyTarget(msg InboundMessage) ReplyTarget {
	if msg.MessageID == "" || (msg.ThreadID == "" && msg.ChatType != ChatTypeGroup) {
		return ReplyTarget{}
	}
	return ReplyTarget{MessageID: msg.MessageID, InThread: true}
}

// inboundReplyTarget mirrors threadReplyTarget (used by the event-driven
// Patcher) case for case — topic trigger threads, ordinary group trigger
// replies natively, p2p and untriggered sends stay chat-level — but
// reads the live InboundMessage the replier already holds, so it needs
// no DB round-trip. Keep the two in lockstep: a user cannot tell whether
// an answer came from the synchronous replier or the task patcher, so
// they must not place their replies differently.
func inboundReplyTarget(msg InboundMessage) ReplyTarget {
	if msg.MessageID == "" {
		return ReplyTarget{}
	}
	if msg.ThreadID != "" {
		return ReplyTarget{MessageID: msg.MessageID, InThread: true}
	}
	if msg.ChatType != ChatTypeGroup {
		return ReplyTarget{}
	}
	return ReplyTarget{MessageID: msg.MessageID}
}

// issueCreatedText composes the user-facing confirmation. Identifier
// always wins over a bare number — DispatchResult.IssueIdentifier
// already encodes the workspace prefix when available. AppURL is optional:
// when empty (self-host operators who haven't configured MULTICA_APP_URL) the
// message still confirms the issue, just without a deep link the user can tap.
func issueCreatedText(res DispatchResult, appURL string) string {
	identifier := res.IssueIdentifier
	if identifier == "" {
		identifier = fmt.Sprintf("#%d", res.IssueNumber)
	}
	title := strings.TrimSpace(res.IssueTitle)
	var line string
	if title == "" {
		line = fmt.Sprintf("Created %s", identifier)
	} else {
		line = fmt.Sprintf("Created %s — %s", identifier, title)
	}
	// Link off IssueIdentifier, not the local display value: the "#42" fallback
	// above is a degraded label, never a routable identifier.
	if link := channel.IssueWebLink(appURL, res.IssueWorkspaceSlug, res.IssueIdentifier); link != "" {
		return line + "\n" + link
	}
	return line
}

func issueDuplicateText(res DispatchResult, appURL string) string {
	identifier := res.IssueIdentifier
	if identifier == "" {
		identifier = fmt.Sprintf("#%d", res.IssueNumber)
	}
	title := strings.TrimSpace(res.IssueTitle)
	var line string
	if title == "" {
		line = fmt.Sprintf("Not created — active issue %s already exists.", identifier)
	} else {
		line = fmt.Sprintf("Not created — active issue %s already exists: %s", identifier, title)
	}
	// Link off IssueIdentifier, not the local display value: the "#42" fallback
	// above is a degraded label, never a routable identifier.
	if link := channel.IssueWebLink(appURL, res.IssueWorkspaceSlug, res.IssueIdentifier); link != "" {
		return line + "\n" + link
	}
	return line
}

func (r *LarkOutcomeReplier) sendChatNotice(ctx context.Context, inst Installation, msg InboundMessage, body string) error {
	return r.sendNoticeCard(ctx, inst, msg, body, inboundReplyTarget(msg))
}

func (r *LarkOutcomeReplier) sendNoticeCard(ctx context.Context, inst Installation, msg InboundMessage, body string, target ReplyTarget) error {
	if msg.ChatID == "" {
		return errors.New("missing chat_id")
	}
	creds, err := r.installationCredentials(inst)
	if err != nil {
		return err
	}
	header := r.noticeHeader
	if agent, aerr := r.queries.GetAgent(ctx, inst.AgentID); aerr == nil && agent.Name != "" {
		header = agent.Name
	}
	cardJSON, err := renderNoticeCard(header, body)
	if err != nil {
		return fmt.Errorf("render notice card: %w", err)
	}
	// Same classified fallback as sendIssueOutcome: only thread-reply
	// failures that mean the topic cannot receive the message fall back
	// to a chat-level send; ambiguous/transport failures stay failures.
	return sendWithReplyFallback(r.log, "send notice card", target, func(t ReplyTarget) error {
		_, err := r.client.SendInteractiveCard(ctx, SendCardParams{
			InstallationID: creds,
			ChatID:         msg.ChatID,
			CardJSON:       cardJSON,
			ReplyTarget:    t,
		})
		return err
	})
}

func (r *LarkOutcomeReplier) installationCredentials(inst Installation) (InstallationCredentials, error) {
	secret, err := r.credentials.DecryptAppSecret(inst)
	if err != nil {
		return InstallationCredentials{}, fmt.Errorf("decrypt app_secret: %w", err)
	}
	creds := InstallationCredentials{
		AppID:     inst.AppID,
		AppSecret: secret,
		Region:    RegionOrDefault(inst.Region),
	}
	if inst.TenantKey.Valid {
		creds.TenantKey = inst.TenantKey.String
	}
	return creds, nil
}

// renderNoticeCard produces a minimal text-only interactive card for
// the offline / archived dispatch outcomes. Lark requires
// update_multi=true on every card we may patch later; these notice
// cards are one-shot, so update_multi is left false (the card stays
// as-is). Header / body match the Chinese voice used elsewhere in
// the integration.
func renderNoticeCard(header, body string) (string, error) {
	doc := map[string]any{
		"config": map[string]any{"wide_screen_mode": true},
		"header": map[string]any{
			"template": "grey",
			"title":    map[string]any{"tag": "plain_text", "content": header},
		},
		"elements": []any{
			map[string]any{
				"tag": "div",
				"text": map[string]any{
					"tag":     "plain_text",
					"content": body,
				},
			},
		},
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// agentOfflineCopy and agentArchivedCopy are the user-visible Chinese
// strings for the two daemon/agent unavailability outcomes. They
// match the §4.6 design: an offline agent will run when the daemon
// comes back; an archived agent needs operator action.
const (
	agentOfflineCopy             = "Agent 当前离线，消息已记录。下次 daemon 上线后会自动继续处理。"
	agentArchivedCopy            = "这个 Agent 已被归档，无法继续处理消息。请联系工作区管理员恢复或重新绑定。"
	freshPendingCopy             = "✅ 已准备从空上下文运行。你的下一条聊天消息仍会进入当前对话，但不会带上之前的上下文。"
	chatStartedCopy              = "✅ 已新建 Multica 对话。你的下一条消息会进入该对话。"
	issueUsageCopy               = "请填写任务标题，格式如下：\n\n`/issue <标题>`\n`[描述]`（可选）"
	issueUsageWithMediaCopy      = "请添加标题，并与图片或视频一起重新发送（*图片或视频可以位于命令之前或之后*）：\n\n`/issue <标题>`\n`[描述]`（可选）"
	bindingPromptSentCopy        = "请查看你与机器人的私聊，并按提示操作。\n完成后回到群里重新 @ 我。"
	bindingPromptUnavailableCopy = "你还未绑定 Multica 账户，绑定卡片未能发送到你的私聊。\n请先打开机器人对话并发送一条消息，再回到群里重试；仍失败请联系管理员检查应用可用范围。"
)
