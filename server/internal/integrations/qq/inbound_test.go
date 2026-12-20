package qq

import (
	"encoding/json"
	"testing"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

func TestNormalizeC2CMessage(t *testing.T) {
	msg, ok := normalizeMessage("1020", eventC2CMessage, messageEvent{
		ID:      "msg-1",
		Author:  messageAuthor{UserOpenID: "user-openid", Username: "Alice"},
		Content: " hello ",
	})
	if !ok {
		t.Fatal("C2C message was dropped")
	}
	if msg.Source.ChannelType != TypeQQ || msg.Source.ChatType != channel.ChatTypeP2P {
		t.Fatalf("source = %+v", msg.Source)
	}
	if msg.Source.ChatID != "user-openid" || msg.Source.SenderID != "user-openid" {
		t.Fatalf("routing = %+v", msg.Source)
	}
	if msg.Text != "hello" || msg.CommandText != "hello" {
		t.Fatalf("text = %q command = %q", msg.Text, msg.CommandText)
	}
	if msg.AddressedToBot {
		t.Fatal("p2p message should not need an @-mention")
	}
	var raw rawEvent
	if err := json.Unmarshal(msg.Raw, &raw); err != nil || raw.AppID != "1020" || raw.EventType != eventC2CMessage {
		t.Fatalf("raw = %+v err = %v", raw, err)
	}
}

func TestNormalizeGroupAtMessageUsesMemberOpenID(t *testing.T) {
	msg, ok := normalizeMessage("1020", eventGroupAt, messageEvent{
		ID:          "msg-2",
		Author:      messageAuthor{MemberOpenID: "member-openid", Username: "Bob"},
		Content:     "run this",
		GroupOpenID: "group-openid",
	})
	if !ok {
		t.Fatal("group message was dropped")
	}
	if msg.Source.ChatType != channel.ChatTypeGroup || !msg.AddressedToBot {
		t.Fatalf("source = %+v", msg.Source)
	}
	if msg.Source.ChatID != "group-openid" || msg.Source.SenderID != "member-openid" {
		t.Fatalf("routing = %+v", msg.Source)
	}
}

func TestNormalizeMessageKeepsAttachmentPlaceholders(t *testing.T) {
	msg, ok := normalizeMessage("1020", eventC2CMessage, messageEvent{
		ID:      "msg-3",
		Author:  messageAuthor{UserOpenID: "user-openid"},
		Content: "look",
		Attachments: []messageAttachment{
			{ContentType: "image/png", Filename: "a.png"},
			{ContentType: "file", Filename: "notes.txt"},
			{ContentType: "voice"},
		},
	})
	if !ok {
		t.Fatal("message with media was dropped")
	}
	want := "look\n[Image]\n[File: notes.txt]\n[Audio]"
	if msg.Text != want {
		t.Fatalf("text = %q want %q", msg.Text, want)
	}
	if msg.Type != channel.MsgTypeImage {
		t.Fatalf("type = %q", msg.Type)
	}
}

func TestNormalizeMessageDropsBotsAndEmptyContent(t *testing.T) {
	if _, ok := normalizeMessage("1020", eventC2CMessage, messageEvent{
		ID: "bot", Author: messageAuthor{UserOpenID: "u", Bot: true}, Content: "hi",
	}); ok {
		t.Fatal("bot-authored message was accepted")
	}
	if _, ok := normalizeMessage("1020", eventC2CMessage, messageEvent{
		ID: "empty", Author: messageAuthor{UserOpenID: "u"},
	}); ok {
		t.Fatal("empty message was accepted")
	}
	if _, ok := normalizeMessage("1020", "GUILD_CREATE", messageEvent{
		ID: "other", Author: messageAuthor{UserOpenID: "u"}, Content: "hi",
	}); ok {
		t.Fatal("unsupported event was accepted")
	}
}
