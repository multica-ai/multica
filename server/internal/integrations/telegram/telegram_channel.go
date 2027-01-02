package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
)

// telegramChannel is ONE installation's getUpdates long-polling loop. Telegram
// has no WebSocket transport; long polling is the persistent-connection
// equivalent — one blocking loop per bot token, supervised per-installation by
// engine.Supervisor exactly like Feishu's WS long-conn and Slack's Socket
// Mode. The single-consumer constraint (Telegram 409s a second getUpdates
// consumer) maps 1:1 onto the Supervisor's WS-lease guarantee of at most one
// active loop per installation across replicas.
type telegramChannel struct {
	botID       int64
	botUsername string
	api         *botAPI
	handler     channel.InboundHandler
	logger      *slog.Logger
	moveChat    ChatMover
	// recent buffers the group messages this loop has seen so an @-mention can
	// carry the surrounding conversation (see recent_context.go). Nil disables.
	recent *recentContextBuffer
	// acceptsMedia says a photo or file a member sends can actually be
	// stored (see ChannelDeps.AcceptsMedia). Without it media keeps getting
	// the unsupported notice instead of a placeholder nothing stands behind.
	acceptsMedia bool
	// installationID and albums record which album items reached the engine
	// (see album.go). A nil ledger keeps the record in memory for one loop.
	installationID pgtype.UUID
	albums         AlbumLedger
	// reportReceive records why the bot receives nothing, or with an empty
	// issue that it has received for receiveSettle (see receive_issue.go), and
	// says whether that was written. Nil disables. receiveRetry spaces the
	// attempts to write that it receives again.
	reportReceive func(ctx context.Context, issue string) bool
	receiveSettle time.Duration
	receiveRetry  time.Duration
}

// pollRetryDelay spaces retries after a transient getUpdates failure inside
// one Connect attempt before giving the error to the Supervisor's backoff.
const pollRetryDelay = 2 * time.Second

func (c *telegramChannel) Type() channel.Type { return TypeTelegram }

func (c *telegramChannel) Capabilities() channel.Capability {
	return channel.CapText | channel.CapThreadReply | channel.CapQuoteReply |
		channel.CapTypingIndicator | channel.CapMessageEdit | channel.CapAttachment
}

// Disconnect is a no-op: the polling loop's whole lifetime is scoped to
// Connect (it returns when the run context is cancelled). Mirrors
// slackChannel.Disconnect.
func (c *telegramChannel) Disconnect(ctx context.Context) error { return nil }

// Send posts an outbound reply with this installation's bot token, reusing
// the shared sender (Markdown→rich message, chunking, threading).
func (c *telegramChannel) Send(ctx context.Context, out channel.OutboundMessage) (channel.SendResult, error) {
	return newSender(c.api, c.logger).Send(ctx, out)
}

// Connect runs the getUpdates long-polling receive loop until ctx is
// cancelled (returns nil — graceful stop) or the link fails in a way the loop
// cannot absorb (returns the error — the Supervisor reconnects under
// backoff). A 409 Conflict that comes back is surfaced as ErrConflict with a
// precise message: it means another consumer keeps polling this bot token, a
// state backoff cannot fix but the operator can.
func (c *telegramChannel) Connect(ctx context.Context) error {
	if c.handler == nil {
		return errors.New("telegram: inbound handler not configured")
	}
	// Polling starts at offset 0: Telegram then delivers all pending updates,
	// and the engine's (installation, message_id) dedup absorbs any the
	// previous run already processed — the same replay tolerance the Feishu WS
	// reconnect relies on. next is the update after the newest one read.
	var next int64
	albums := newAlbumBuffer(c.albums)
	// The bot counts as receiving once polling has gone receiveSettle without
	// a conflict; receiving says the installation has that on record.
	quietSince, receiving := time.Now(), c.reportReceive == nil
	var conflictedAt, triedAt time.Time
	for {
		offset, timeout := next, longPollTimeoutSecs
		if oldest, ok := albums.oldestUpdateID(); ok {
			// Telegram confirms an update once getUpdates asks past it. Asking
			// from the oldest held update keeps it unconfirmed (see album.go);
			// the answer comes at once, so space the calls.
			offset, timeout = oldest, 0
			if !sleepCtx(ctx, min(albumPollInterval, time.Until(albums.nextDue()))) {
				return nil
			}
		}
		updates, err := c.api.GetUpdates(ctx, offset, timeout)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			if errors.Is(err, ErrConflict) {
				// One getUpdates call from elsewhere ends this poll, and the
				// bot receives again right after. A program that keeps
				// polling, or a webhook, brings the conflict back before the
				// bot counts as receiving.
				lasting := !conflictedAt.IsZero() && time.Since(conflictedAt) < c.receiveSettle
				conflictedAt = time.Now()
				quietSince = conflictedAt
				if !lasting {
					c.logger.InfoContext(ctx, "telegram: another getUpdates call ended this poll; polling again", "bot_id", c.botID)
					if !sleepCtx(ctx, pollRetryDelay) {
						return nil
					}
					continue
				}
			}
			if issue := receiveIssueOf(err); issue != "" && c.reportReceive != nil {
				c.reportReceive(ctx, issue)
			}
			if errors.Is(err, ErrConflict) {
				c.logger.WarnContext(ctx, "telegram: getUpdates conflict — this bot token is polled by another instance; stop the other consumer or use a distinct bot per environment",
					"bot_id", c.botID)
				return err
			}
			if wait, ok := retryAfter(err); ok {
				c.logger.WarnContext(ctx, "telegram: getUpdates rate limited", "bot_id", c.botID, "retry_after", wait)
				if !sleepCtx(ctx, wait) {
					return nil
				}
				continue
			}
			// Transient network/API failure: one spaced retry loop inside the
			// attempt keeps a momentary blip from churning the Supervisor's
			// backoff; persistent failure still escalates via repeated errors.
			c.logger.WarnContext(ctx, "telegram: getUpdates failed", "bot_id", c.botID, "error", err)
			if !sleepCtx(ctx, pollRetryDelay) {
				return nil
			}
			return fmt.Errorf("telegram: getUpdates: %w", err)
		}
		if !receiving && time.Since(quietSince) >= c.receiveSettle && time.Since(triedAt) >= c.receiveRetry {
			// A write that failed is tried again on a later poll.
			receiving, triedAt = c.reportReceive(ctx, ""), time.Now()
		}
		for _, u := range updates {
			if u.UpdateID < next {
				// A held update, delivered again because it is kept
				// unconfirmed.
				continue
			}
			next = u.UpdateID + 1
			if !albums.hold(u, time.Now()) {
				if err := c.dispatch(ctx, u); err != nil {
					if ctx.Err() != nil {
						return nil
					}
					return err
				}
			}
			// u may have ended its sender's album.
			if err := c.dispatchReady(ctx, albums); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
		}
		if err := c.dispatchReady(ctx, albums); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
	}
}

// dispatchReady hands on, in order, the held albums and messages now free to
// go.
func (c *telegramChannel) dispatchReady(ctx context.Context, albums *albumBuffer) error {
	for _, h := range albums.ready(time.Now()) {
		var err error
		if h.album != nil {
			err = c.handOffAlbum(ctx, albums.ledger, h.album)
		} else {
			err = c.dispatch(ctx, h.update)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// handOffAlbum hands a collected album to the engine as one message: the
// items the ledger has not seen handed on, following whatever the album
// became the first time (see album.go).
func (c *telegramChannel) handOffAlbum(ctx context.Context, ledger AlbumLedger, a *pendingAlbum) error {
	defer channel.RecoverPanic(c.logger, "telegram: hand off album", "bot_id", c.botID, "update_id", a.items[0].UpdateID)
	items := itemKeys(a.items)
	keys := append([]string(nil), items...)
	for _, kind := range albumKinds {
		keys = append(keys, a.key.marker(kind))
	}
	handed, err := ledger.Handed(ctx, c.installationID, keys)
	if err != nil {
		return err
	}
	kind := albumUnseen
	for _, k := range albumKinds {
		if handed[a.key.marker(k)] {
			kind = k
		}
	}
	var fresh []Update
	var freshKeys []string
	for i, u := range a.items {
		if !handed[items[i]] {
			fresh = append(fresh, u)
			freshKeys = append(freshKeys, items[i])
		}
	}
	if len(fresh) == 0 {
		return nil
	}
	markerMissing := kind == albumUnseen
	if markerMissing && len(fresh) < len(a.items) {
		// Part of the album reached the engine and the record of what it
		// became did not: read that off the whole album again.
		kind = albumTurn
		if msg, ok := inboundFromUpdates(a.items, c.botID, c.botUsername, nil, false); ok {
			kind = albumKindOf(msg)
		}
	}
	switch kind {
	case albumIssue:
		c.notifyAfterIssue(ctx, fresh[0])
	case albumHelp:
	default:
		msg, handled, err := c.deliver(ctx, fresh, kind == albumTurn)
		if err != nil || !handled {
			return err
		}
		if kind == albumUnseen {
			kind = albumKindOf(msg)
		}
	}
	if markerMissing {
		freshKeys = append(freshKeys, a.key.marker(kind))
	}
	return ledger.Record(ctx, c.installationID, freshKeys)
}

// albumKindOf is what an album's message became in the engine.
func albumKindOf(msg channel.InboundMessage) albumKind {
	if cmd, ok := engine.ParseIssueCommand(msg.CommandText); ok {
		if cmd.Title == "" {
			// A bare /issue only gets the usage reply; no issue to miss files.
			return albumHelp
		}
		return albumIssue
	}
	if engine.IsHelpCommand(msg.CommandText) {
		return albumHelp
	}
	return albumTurn
}

// dispatch translates one update and hands it to the engine. See deliver.
func (c *telegramChannel) dispatch(ctx context.Context, u Update) error {
	defer channel.RecoverPanic(c.logger, "telegram: dispatch update", "bot_id", c.botID, "update_id", u.UpdateID)
	if from, to, ok := chatMigration(u.Message); ok {
		if c.moveChat == nil {
			return nil
		}
		return c.moveChat(ctx, strconv.FormatInt(c.botID, 10), from, to)
	}
	_, _, err := c.deliver(ctx, []Update{u}, false)
	return err
}

// deliver translates one message, or the items of one album, and hands it to
// the engine; handled reports that the engine took it. A non-nil
// handler error is an infrastructure failure and propagates (Supervisor
// reconnects; the unconfirmed updates re-deliver and dedup absorbs
// duplicates). Product drops return nil. Photos, files, video and audio go
// through with a placeholder body the media resolver fills in — where there
// is storage to fill it from; otherwise, like an unsupported kind (sticker,
// location, …), they get a courteous notice in a private chat or when
// explicitly addressed to the bot in a group.
func (c *telegramChannel) deliver(ctx context.Context, items []Update, followUp bool) (msg channel.InboundMessage, handled bool, err error) {
	msg, ok := inboundFromUpdates(items, c.botID, c.botUsername, c.recent, followUp)
	if !ok {
		return msg, false, nil
	}
	for _, u := range items {
		c.recordRecent(u.Message, msg)
	}
	if msg.Type != channel.MsgTypeText {
		if msg.Source.ChatType == channel.ChatTypeGroup && !msg.AddressedToBot {
			// Unaddressed group media is buffered above and never a turn — the
			// same silence unaddressed text gets from the Router, decided here
			// so a photo nobody asked about costs no pipeline run.
			return msg, false, nil
		}
		if msg.Type == channel.MsgTypeUnknown || !c.acceptsMedia {
			c.notifyUnsupported(ctx, items[albumLead(items, c.botUsername)])
			return msg, false, nil
		}
	}
	// Bare control commands (/new, /clear) strip their directive into
	// CommandText and leave Text empty for Router to handle.
	if msg.Text == "" && msg.CommandText == "" {
		return msg, false, nil
	}
	if err := c.handler(ctx, msg); err != nil {
		c.notifyIssueDispatchError(msg)
		return msg, false, err
	}
	return msg, true, nil
}

// chatMigration reads the service message Telegram sends when a group becomes a
// supergroup and its chat id changes.
func chatMigration(m *Message) (from, to string, ok bool) {
	switch {
	case m == nil:
		return "", "", false
	case m.MigrateToChatID != 0:
		return strconv.FormatInt(m.Chat.ID, 10), strconv.FormatInt(m.MigrateToChatID, 10), true
	case m.MigrateFromChatID != 0:
		return strconv.FormatInt(m.MigrateFromChatID, 10), strconv.FormatInt(m.Chat.ID, 10), true
	}
	return "", "", false
}

// recordRecent buffers a human group message after it has been translated,
// so the window an @-mention reads never contains the mention itself. Runs
// for every group message the loop sees — addressed or not, text or media —
// because the next @-mention wants the conversation as members saw it. p2p
// messages are never buffered: a 1:1 chat is already one continuous session.
func (c *telegramChannel) recordRecent(m *Message, msg channel.InboundMessage) {
	if c.recent == nil || m == nil || msg.Source.ChatType != channel.ChatTypeGroup {
		return
	}
	var threadID int64
	if m.IsTopicMessage {
		threadID = m.MessageThreadID
	}
	c.recent.Record(m.Chat.ID, threadID, recentEntryFromMessage(m))
}

const (
	issueErrorReplyTimeout  = 5 * time.Second
	issueDispatchFailedText = "⚠️ I couldn't create that issue because an internal error occurred. Please try again."
)

// notifyIssueDispatchError prevents an addressed /issue command from failing
// silently when the engine returns an infrastructure error before it can
// produce a normal outcome. It is detached from the polling loop so the
// Supervisor can reconnect without waiting on the best-effort notice.
func (c *telegramChannel) notifyIssueDispatchError(msg channel.InboundMessage) {
	if !isAddressedIssueCommand(msg) {
		return
	}
	go func() {
		defer channel.RecoverPanic(c.logger, "telegram: issue dispatch-error reply", "message_id", msg.MessageID)
		ctx, cancel := context.WithTimeout(context.Background(), issueErrorReplyTimeout)
		defer cancel()
		chatID, err := strconv.ParseInt(msg.Source.ChatID, 10, 64)
		if err != nil {
			c.logger.Warn("telegram: issue dispatch-error reply has invalid chat id", "error", err)
			return
		}
		var threadID int64
		if msg.Source.ThreadID != "" {
			threadID, _ = strconv.ParseInt(msg.Source.ThreadID, 10, 64)
		}
		if _, err := c.api.SendMessage(ctx, sendMessageParams{
			ChatID:          chatID,
			Text:            issueDispatchFailedText,
			MessageThreadID: threadID,
			ReplyParameters: optionalReplyParameters(parseMessageRef(msg.MessageID)),
		}); err != nil {
			c.logger.WarnContext(ctx, "telegram: issue dispatch-error reply failed", "error", err)
		}
	}()
}

// notifyUnsupported tells an interacting sender their non-text message type is
// not handled yet. Preserve topic routing and quote the triggering message so
// the notice remains unambiguous in a busy group. Best-effort; failures are
// logged only.
func (c *telegramChannel) notifyUnsupported(ctx context.Context, u Update) {
	if u.Message == nil {
		return
	}
	if _, err := c.api.SendMessage(ctx, sendMessageParams{
		ChatID:          u.Message.Chat.ID,
		Text:            msgUnsupportedType,
		MessageThreadID: u.Message.MessageThreadID,
		ReplyParameters: &replyParameters{
			MessageID:                u.Message.MessageID,
			AllowSendingWithoutReply: true,
		},
	}); err != nil {
		c.logger.WarnContext(ctx, "telegram: unsupported-type notice failed", "error", err)
	}
}

// notifyAfterIssue tells the sender an album item that arrived after its
// album created an issue is not on the issue. Best-effort, like
// notifyUnsupported.
func (c *telegramChannel) notifyAfterIssue(ctx context.Context, u Update) {
	if _, err := c.api.SendMessage(ctx, sendMessageParams{
		ChatID:          u.Message.Chat.ID,
		Text:            msgFileAfterIssue,
		MessageThreadID: u.Message.MessageThreadID,
		ReplyParameters: &replyParameters{
			MessageID:                u.Message.MessageID,
			AllowSendingWithoutReply: true,
		},
	}); err != nil {
		c.logger.WarnContext(ctx, "telegram: late album file notice failed", "error", err)
	}
}

// sleepCtx sleeps for d or until ctx is done; false means ctx ended first.
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// ChannelDeps are the shared dependencies the Telegram Factory closes over.
// The engine inbound handler is supplied per-build via channel.Config.Handler.
type ChannelDeps struct {
	Decrypt Decrypter
	Logger  *slog.Logger
	// APIBase overrides the Bot API host (tests). Empty uses production.
	APIBase string
	// HTTPClient overrides the polling client (tests). Nil uses a default with
	// a timeout sized for long polling.
	HTTPClient *http.Client
	// RecentContextSize caps how many preceding group messages each polling
	// loop buffers per chat/topic and inlines as a <recent_context> block when
	// a member @-mentions the bot. <=0 disables the feature; the production
	// wiring sets DefaultRecentContextSize. Mirrors
	// lark.InboundEnricherConfig.RecentContextSize.
	RecentContextSize int
	// AcceptsMedia says the deployment stores what members send: object
	// storage is configured and a media resolver is registered. The wiring
	// sets it from the same condition, so the loop never accepts a photo the
	// pipeline cannot keep.
	AcceptsMedia bool
	// MoveChat carries a group's conversation to the new chat id it gets on
	// becoming a supergroup. The production wiring sets NewChatMover.
	MoveChat ChatMover
	// AlbumLedger records which album items reached the engine, so a restart
	// replays only what is new. The production wiring sets NewAlbumLedger;
	// nil keeps the record in memory for each polling loop.
	AlbumLedger AlbumLedger
	// RecordReceiveIssue shows on the installation why the bot receives no
	// messages. The production wiring sets NewReceiveIssueRecorder.
	RecordReceiveIssue ReceiveIssueRecorder
}

// RegisterTelegram registers the per-installation Telegram Factory so the
// engine.Supervisor builds + supervises one polling loop per active Telegram
// installation. Same contract as lark.RegisterFeishu / slack.RegisterSlack —
// no engine edit.
func RegisterTelegram(reg *channel.Registry, deps ChannelDeps) {
	reg.Register(TypeTelegram, newTelegramFactory(deps))
}

func newTelegramFactory(deps ChannelDeps) channel.Factory {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return func(cfg channel.Config) (channel.Channel, error) {
		var ic installConfig
		if err := json.Unmarshal(cfg.Raw, &ic); err != nil {
			return nil, fmt.Errorf("telegram: decode installation config: %w", err)
		}
		token, err := decryptToken(ic.BotTokenEncrypted, deps.Decrypt)
		if err != nil {
			return nil, fmt.Errorf("telegram: decrypt bot token: %w", err)
		}
		if token == "" {
			return nil, errors.New("telegram: installation has no bot token")
		}
		botID, err := strconv.ParseInt(ic.AppID, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("telegram: installation app_id is not a bot id: %w", err)
		}
		var reportReceive func(context.Context, string) bool
		if deps.RecordReceiveIssue != nil {
			reportReceive = func(ctx context.Context, issue string) bool {
				err := deps.RecordReceiveIssue(ctx, cfg.ID, ic.BotTokenEncrypted, issue)
				if err != nil {
					logger.WarnContext(ctx, "telegram: receive issue not recorded", "bot_id", botID, "issue", issue, "error", err)
				}
				return err == nil
			}
		}
		return &telegramChannel{
			installationID: cfg.ID,
			albums:         deps.AlbumLedger,
			botID:          botID,
			botUsername:    ic.BotUsername,
			api:            newBotAPI(deps.APIBase, token, deps.HTTPClient),
			handler:        cfg.Handler,
			logger:         logger,
			recent:         newRecentContextBuffer(deps.RecentContextSize),
			acceptsMedia:   deps.AcceptsMedia,
			moveChat:       deps.MoveChat,
			reportReceive:  reportReceive,
			receiveSettle:  receiveSettle,
			receiveRetry:   receiveRetry,
		}, nil
	}
}
