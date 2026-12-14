package qq

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

const (
	eventC2CMessage      = "C2C_MESSAGE_CREATE"
	eventGroupAt         = "GROUP_AT_MESSAGE_CREATE"
	callbackOpDispatch   = 0
	callbackOpValidation = 13
)

type messageAuthor struct {
	ID           string `json:"id"`
	UserOpenID   string `json:"user_openid"`
	MemberOpenID string `json:"member_openid"`
	Username     string `json:"username"`
	Bot          bool   `json:"bot"`
}

type messageAttachment struct {
	URL         string `json:"url"`
	Filename    string `json:"filename"`
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
}

type messageEvent struct {
	ID          string              `json:"id"`
	Author      messageAuthor       `json:"author"`
	Content     string              `json:"content"`
	GroupOpenID string              `json:"group_openid"`
	MessageType int                 `json:"message_type"`
	Attachments []messageAttachment `json:"attachments"`
}

type rawEvent struct {
	AppID     string       `json:"app_id"`
	EventType string       `json:"event_type"`
	Message   messageEvent `json:"message"`
}

type gatewayPayload struct {
	ID string          `json:"id"`
	Op int             `json:"op"`
	S  int64           `json:"s"`
	T  string          `json:"t"`
	D  json.RawMessage `json:"d"`
}

// normalizeMessage translates one QQ message event into the shared inbound
// envelope. The platform strips the @-mention from GROUP_AT_MESSAGE_CREATE
// content; receiving that event is itself the "addressed to bot" verdict.
func normalizeMessage(appID, eventType string, event messageEvent) (channel.InboundMessage, bool) {
	if appID == "" || event.ID == "" || event.Author.Bot {
		return channel.InboundMessage{}, false
	}
	var chatType channel.ChatType
	var chatID, senderID string
	switch eventType {
	case eventC2CMessage:
		chatType = channel.ChatTypeP2P
		chatID = event.Author.UserOpenID
		senderID = event.Author.UserOpenID
	case eventGroupAt:
		chatType = channel.ChatTypeGroup
		chatID = event.GroupOpenID
		senderID = event.Author.MemberOpenID
	default:
		return channel.InboundMessage{}, false
	}
	if chatID == "" || senderID == "" {
		return channel.InboundMessage{}, false
	}

	content := strings.TrimSpace(event.Content)
	kind := channel.MsgTypeText
	parts := []string{}
	if content != "" {
		parts = append(parts, content)
	}
	for _, attachment := range event.Attachments {
		mediaKind, placeholder := attachmentPlaceholder(attachment)
		if mediaKind != channel.MsgTypeText && kind == channel.MsgTypeText {
			kind = mediaKind
		}
		parts = append(parts, placeholder)
	}
	if len(parts) == 0 {
		return channel.InboundMessage{}, false
	}

	raw, _ := json.Marshal(rawEvent{AppID: appID, EventType: eventType, Message: event})
	return channel.InboundMessage{
		EventID:   event.ID,
		MessageID: event.ID,
		Source: channel.Source{
			ChannelType: TypeQQ,
			ChatID:      chatID,
			ChatType:    chatType,
			SenderID:    senderID,
		},
		Type:           kind,
		Text:           strings.Join(parts, "\n"),
		CommandText:    content,
		AddressedToBot: chatType == channel.ChatTypeGroup,
		Raw:            raw,
	}, true
}

func attachmentPlaceholder(attachment messageAttachment) (channel.MsgType, string) {
	contentType := strings.ToLower(attachment.ContentType)
	name := strings.TrimSpace(attachment.Filename)
	switch {
	case strings.HasPrefix(contentType, "image/"):
		return channel.MsgTypeImage, "[Image]"
	case strings.HasPrefix(contentType, "video/"):
		return channel.MsgTypeVideo, "[Video]"
	case contentType == "voice" || strings.HasPrefix(contentType, "audio/"):
		return channel.MsgTypeAudio, "[Audio]"
	case contentType == "file" || contentType == "":
		if name != "" {
			return channel.MsgTypeFile, "[File: " + name + "]"
		}
		return channel.MsgTypeFile, "[File]"
	default:
		if name != "" {
			return channel.MsgTypeFile, "[File: " + name + "]"
		}
		return channel.MsgTypeFile, "[File]"
	}
}

func decodeRaw(msg channel.InboundMessage) (rawEvent, error) {
	var raw rawEvent
	if len(msg.Raw) == 0 {
		return rawEvent{}, errors.New("qq: inbound message Raw is empty")
	}
	if err := json.Unmarshal(msg.Raw, &raw); err != nil {
		return rawEvent{}, fmt.Errorf("decode qq inbound raw: %w", err)
	}
	return raw, nil
}
