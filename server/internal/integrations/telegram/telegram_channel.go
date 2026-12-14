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

	"github.com/multica-ai/multica/server/internal/integrations/channel"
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
// the shared sender (Markdown→Telegram HTML, chunking, threading).
func (c *telegramChannel) Send(ctx context.Context, out channel.OutboundMessage) (channel.SendResult, error) {
	return newSender(c.api, c.logger).Send(ctx, out)
}

// Connect runs the getUpdates long-polling receive loop until ctx is
// cancelled (returns nil — graceful stop) or the link fails in a way the loop
// cannot absorb (returns the error — the Supervisor reconnects under
// backoff). A 409 Conflict is surfaced as ErrConflict with a precise message:
// it means another consumer is polling this bot token, a state backoff cannot
// fix but the operator can.
func (c *telegramChannel) Connect(ctx context.Context) error {
	if c.handler == nil {
		return errors.New("telegram: inbound handler not configured")
	}
	// Polling starts at offset 0: Telegram then delivers all pending updates,
	// and the engine's (installation, message_id) dedup absorbs any the
	// previous run already processed — the same replay tolerance the Feishu WS
	// reconnect relies on. next is the update after the newest one read.
	var next int64
	albums := newAlbumBuffer()
	for {
		offset, timeout := next, longPollTimeoutSecs
		if oldest, ok := albums.oldestUpdateID(); ok {
			// Telegram confirms an update once getUpdates asks past it. Asking
			// from the oldest album item still collecting keeps it unconfirmed
			// (see album.go); the answer comes at once, so space the calls.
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
		for _, u := range updates {
			if u.UpdateID < next {
				// An album item still collecting, delivered again because it
				// is kept unconfirmed.
				continue
			}
			next = u.UpdateID + 1
			if err := c.receive(ctx, albums, u); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
		}
		if err := c.dispatchAlbums(ctx, albums, albums.due(time.Now())); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
	}
}

// receive takes one update off the poll: an album item is collected, anything
// else dispatched, after the albums it ends.
func (c *telegramChannel) receive(ctx context.Context, albums *albumBuffer, u Update) error {
	if err := c.dispatchAlbums(ctx, albums, albums.endedBy(u)); err != nil {
		return err
	}
	if albums.add(u, time.Now()) {
		return nil
	}
	return c.dispatch(ctx, u)
}

// dispatchAlbums hands each collected album to the engine as one message.
func (c *telegramChannel) dispatchAlbums(ctx context.Context, albums *albumBuffer, done []*pendingAlbum) error {
	for _, a := range done {
		addressed, err := c.deliver(ctx, a.items, albums.addressedBefore(a.key))
		if err != nil {
			return err
		}
		albums.handOff(a.key, addressed)
	}
	return nil
}

// dispatch translates one update and hands it to the engine. See deliver.
func (c *telegramChannel) dispatch(ctx context.Context, u Update) error {
	if from, to, ok := chatMigration(u.Message); ok {
		if c.moveChat == nil {
			return nil
		}
		return c.moveChat(ctx, strconv.FormatInt(c.botID, 10), from, to)
	}
	_, err := c.deliver(ctx, []Update{u}, false)
	return err
}

// deliver translates one message, or the items of one album, and hands it to
// the engine; addressed reports whether it addressed the bot. A non-nil
// handler error is an infrastructure failure and propagates (Supervisor
// reconnects; the unconfirmed updates re-deliver and dedup absorbs
// duplicates). Product drops return nil. Photos, files, video and audio go
// through with a placeholder body the media resolver fills in — where there
// is storage to fill it from; otherwise, like an unsupported kind (sticker,
// location, …), they get a courteous notice in a private chat or when
// explicitly addressed to the bot in a group.
func (c *telegramChannel) deliver(ctx context.Context, items []Update, followUp bool) (addressed bool, err error) {
	msg, ok := inboundFromUpdates(items, c.botID, c.botUsername, c.recent, followUp)
	if !ok {
		return false, nil
	}
	for _, u := range items {
		c.recordRecent(u.Message, msg)
	}
	if msg.Type != channel.MsgTypeText {
		if msg.Source.ChatType == channel.ChatTypeGroup && !msg.AddressedToBot {
			// Unaddressed group media is buffered above and never a turn — the
			// same silence unaddressed text gets from the Router, decided here
			// so a photo nobody asked about costs no pipeline run.
			return false, nil
		}
		if msg.Type == channel.MsgTypeUnknown || !c.acceptsMedia {
			c.notifyUnsupported(ctx, items[albumLead(items, c.botID, c.botUsername)])
			return msg.AddressedToBot, nil
		}
	}
	// Bare control commands (/new, /clear) strip their directive into
	// CommandText and leave Text empty for Router to handle.
	if msg.Text == "" && msg.CommandText == "" {
		return msg.AddressedToBot, nil
	}
	if err := c.handler(ctx, msg); err != nil {
		c.notifyIssueDispatchError(msg)
		return false, err
	}
	return msg.AddressedToBot, nil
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
		return &telegramChannel{
			botID:        botID,
			botUsername:  ic.BotUsername,
			api:          newBotAPI(deps.APIBase, token, deps.HTTPClient),
			handler:      cfg.Handler,
			logger:       logger,
			recent:       newRecentContextBuffer(deps.RecentContextSize),
			acceptsMedia: deps.AcceptsMedia,
			moveChat:     deps.MoveChat,
		}, nil
	}
}
