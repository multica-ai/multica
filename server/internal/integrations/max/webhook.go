package max

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

const secretHeader = "X-Max-Bot-Api-Secret"

type Channel struct {
	install *InstallService
	handle  func(context.Context, channel.InboundMessage) error
}

func NewChannel(install *InstallService, handle func(context.Context, channel.InboundMessage) error) *Channel {
	return &Channel{install: install, handle: handle}
}

func (c *Channel) ServeWebhook(w http.ResponseWriter, r *http.Request, installationID pgtype.UUID) {
	row, err := c.install.get(r.Context(), installationID)
	if errors.Is(err, pgx.ErrNoRows) {
		// A new subscription may receive an update before installation commits.
		// Ask MAX to retry rather than acknowledging a message we cannot route.
		w.WriteHeader(http.StatusNotFound)
		return
	}
	if err == nil && row.Status != "active" {
		// Accept stale deliveries without processing so MAX does not retry them.
		w.WriteHeader(http.StatusOK)
		return
	}
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	cfg := DecodePublicConfig(row.Config)
	creds, err := c.install.credentials(row)
	if err != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	c.serveUpdate(w, r, row.ID, cfg, creds.WebhookSecret)
}

func (c *Channel) serveUpdate(w http.ResponseWriter, r *http.Request, installationID pgtype.UUID, cfg PublicConfig, secret string) {
	headers := r.Header.Values(secretHeader)
	if secret == "" || len(headers) != 1 || subtle.ConstantTimeCompare([]byte(headers[0]), []byte(secret)) != 1 {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if cfg.WebhookPending {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
		} else {
			w.WriteHeader(http.StatusBadRequest)
		}
		return
	}
	msg, valid, err := decodeUpdate(raw, installationID, cfg)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if valid && c.handle(r.Context(), msg) != nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
}

type update struct {
	Type      string       `json:"update_type"`
	Timestamp int64        `json:"timestamp"`
	User      providerUser `json:"user"`
	Message   *message     `json:"message"`
}

type message struct {
	Sender    providerUser `json:"sender"`
	Recipient struct {
		Type   string `json:"chat_type"`
		ChatID int64  `json:"chat_id"`
		UserID int64  `json:"user_id"`
	} `json:"recipient"`
	Link *struct {
		Type    string       `json:"type"`
		Sender  providerUser `json:"sender"`
		Message struct {
			MID string `json:"mid"`
		} `json:"message"`
	} `json:"link"`
	Body *struct {
		MID         string            `json:"mid"`
		Text        string            `json:"text"`
		Attachments []json.RawMessage `json:"attachments"`
		Markup      []struct {
			Type     string `json:"type"`
			UserID   int64  `json:"user_id"`
			UserLink string `json:"user_link"`
		} `json:"markup"`
	} `json:"body"`
}

func decodeUpdate(raw []byte, id pgtype.UUID, cfg PublicConfig) (channel.InboundMessage, bool, error) {
	var upd update
	if json.Unmarshal(raw, &upd) != nil || upd.Type == "" {
		return channel.InboundMessage{}, false, errors.New("invalid MAX update")
	}
	msg := channel.InboundMessage{Source: channel.Source{ChannelType: TypeMax}, Type: channel.MsgTypeText}
	route := inboundRoute{InstallationID: id, BotID: cfg.BotID, EventType: upd.Type, WebhookGeneration: cfg.webhookGeneration}
	botID, _ := strconv.ParseInt(cfg.BotID, 10, 64)
	switch upd.Type {
	case "bot_started":
		if upd.User.ID <= 0 || upd.User.IsBot || upd.Timestamp <= 0 {
			return channel.InboundMessage{}, false, nil
		}
		msg.Source.SenderID = strconv.FormatInt(upd.User.ID, 10)
		msg.Source.ChatType = channel.ChatTypeP2P
		msg.Source.ChatID = "user:" + msg.Source.SenderID
		msg.MessageID = fmt.Sprintf("started:%d:%d", upd.User.ID, upd.Timestamp)
		msg.Text = "/help"
	case "message_created":
		incoming := upd.Message
		if incoming == nil {
			return channel.InboundMessage{}, false, errors.New("missing MAX message")
		}
		if incoming.Sender.ID <= 0 || incoming.Sender.IsBot || incoming.Body == nil || incoming.Body.MID == "" {
			return channel.InboundMessage{}, false, nil
		}
		msg.Source.SenderID = strconv.FormatInt(incoming.Sender.ID, 10)
		msg.MessageID = incoming.Body.MID
		msg.Text = strings.TrimSpace(incoming.Body.Text)
		switch incoming.Recipient.Type {
		case "dialog":
			if incoming.Recipient.UserID != 0 && incoming.Recipient.UserID != botID {
				return channel.InboundMessage{}, false, nil
			}
			msg.Source.ChatType = channel.ChatTypeP2P
			msg.Source.ChatID = "user:" + msg.Source.SenderID
		case "chat":
			if incoming.Recipient.ChatID == 0 {
				return channel.InboundMessage{}, false, nil
			}
			msg.Source.ChatType = channel.ChatTypeGroup
			msg.Source.ChatID = "chat:" + strconv.FormatInt(incoming.Recipient.ChatID, 10)
			for _, mention := range incoming.Body.Markup {
				if mention.Type == "user_mention" && ((mention.UserID != 0 && mention.UserID == botID) ||
					(mention.UserID == 0 && strings.EqualFold(mention.UserLink, "@"+cfg.BotUsername))) {
					msg.AddressedToBot = true
					break
				}
			}
			if cleaned, ok := stripLeadingMention(msg.Text, cfg.BotUsername); ok {
				msg.AddressedToBot = true
				msg.Text = cleaned
			}
		default:
			return channel.InboundMessage{}, false, nil
		}
		if link := incoming.Link; link != nil && link.Type == "reply" && link.Message.MID != "" {
			msg.ReplyTo = &channel.ReplyCtx{MessageID: link.Message.MID}
			msg.AddressedToBot = msg.AddressedToBot || (botID != 0 && link.Sender.ID == botID)
		}
		route.HasAttachments = len(incoming.Body.Attachments) > 0
		if msg.Text == "" {
			if !route.HasAttachments {
				return channel.InboundMessage{}, false, nil
			}
			msg.Text = "[Attachment unavailable in MAX integration]"
			msg.SkipAgentRun = true
		}
	default:
		return channel.InboundMessage{}, false, nil
	}
	msg.EventID = msg.MessageID
	msg.Raw, _ = json.Marshal(route)
	return msg, true, nil
}

func stripLeadingMention(text, username string) (string, bool) {
	prefix := "@" + username
	if username == "" || len(text) < len(prefix) || !strings.EqualFold(text[:len(prefix)], prefix) {
		return text, false
	}
	tail := text[len(prefix):]
	r, _ := utf8.DecodeRuneInString(tail)
	if tail != "" && !unicode.IsSpace(r) && !strings.ContainsRune(",:", r) {
		return text, false
	}
	return strings.TrimLeftFunc(tail, func(r rune) bool { return unicode.IsSpace(r) || r == ',' || r == ':' }), true
}

func parseRecipient(chatID string) (kind, id string, ok bool) {
	prefix, id, found := strings.Cut(chatID, ":")
	n, err := strconv.ParseInt(id, 10, 64)
	if !found || err != nil || n == 0 {
		return "", "", false
	}
	switch prefix {
	case "chat":
		return "chat_id", id, true
	case "user":
		return "user_id", id, n > 0
	default:
		return "", "", false
	}
}

func isProviderMessageID(mid string) bool { return mid != "" && !strings.HasPrefix(mid, "started:") }
