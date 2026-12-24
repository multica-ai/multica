// Canonical layer for messages in a forum topic: Telegram sends each of them
// with reply_to_message set to the message that opened the topic, whether or
// not the sender replied to anything. A private chat with the bot has topics
// too once the bot's owner turns them on.
package telegram

import (
	"strings"
	"testing"
)

func topicUpdate(text string, anchorFrom *User, reply *Message) Update {
	anchor := &Message{MessageID: 20, From: anchorFrom, Chat: Chat{ID: -100200, Type: "supergroup"},
		MessageThreadID: 20, IsTopicMessage: true}
	if reply == nil {
		reply = anchor
	}
	return Update{UpdateID: 1, Message: &Message{
		MessageID: 30, From: &User{ID: 111, FirstName: "Grace"},
		Chat: Chat{ID: -100200, Type: "supergroup"}, Text: text,
		MessageThreadID: 20, IsTopicMessage: true, ReplyToMessage: reply,
	}}
}

func TestInboundTopicAnchorIsNotAQuote(t *testing.T) {
	ada := &User{ID: 222, FirstName: "Ada"}
	for _, tt := range []struct{ name, text, want string }{
		{"mention", "@my_bot summarize this", "summarize this"},
		{"bare /clear", "/clear@my_bot", ""},
		{"bare /new", "/new@my_bot", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			msg, ok := inboundFromUpdate(topicUpdate(tt.text, ada, nil), 999, "my_bot")
			if !ok || !msg.AddressedToBot {
				t.Fatalf("ok=%v addressed=%v, want an addressed message", ok, msg.AddressedToBot)
			}
			if msg.Text != tt.want || msg.HasSelectedContext {
				t.Errorf("text=%q selected=%v, want %q with no selected context", msg.Text, msg.HasSelectedContext, tt.want)
			}
			if msg.Source.ThreadID != "20" {
				t.Errorf("thread = %q, want the topic", msg.Source.ThreadID)
			}
		})
	}
}

func TestInboundTopicOpenedByTheBotDoesNotAddressIt(t *testing.T) {
	bot := &User{ID: 999, IsBot: true, FirstName: "Team Bot"}
	msg, ok := inboundFromUpdate(topicUpdate("lunch at noon?", bot, nil), 999, "my_bot")
	if !ok || msg.AddressedToBot {
		t.Fatalf("ok=%v addressed=%v, want plain topic chatter left unaddressed", ok, msg.AddressedToBot)
	}
}

func TestInboundRealReplyInsideATopicStillQuotes(t *testing.T) {
	reply := &Message{MessageID: 25, From: &User{ID: 222, FirstName: "Ada"}, Chat: Chat{ID: -100200, Type: "supergroup"},
		Text: "the build is red", MessageThreadID: 20, IsTopicMessage: true}
	msg, ok := inboundFromUpdate(topicUpdate("@my_bot why?", nil, reply), 999, "my_bot")
	if !ok || !msg.HasSelectedContext || !strings.Contains(msg.Text, "the build is red") {
		t.Fatalf("ok=%v selected=%v text=%q, want the reply quoted", ok, msg.HasSelectedContext, msg.Text)
	}
	bot := &Message{MessageID: 26, From: &User{ID: 999, IsBot: true, FirstName: "Team Bot"}, Chat: Chat{ID: -100200, Type: "supergroup"},
		Text: "done", MessageThreadID: 20, IsTopicMessage: true}
	msg, ok = inboundFromUpdate(topicUpdate("and now?", nil, bot), 999, "my_bot")
	if !ok || !msg.AddressedToBot {
		t.Fatalf("ok=%v addressed=%v, want a reply to the bot addressed", ok, msg.AddressedToBot)
	}
}

func TestPrivateChatTopicsKeepTheirOwnSession(t *testing.T) {
	for _, tt := range []struct {
		name       string
		thread     int64
		topic      bool
		key, reply string
	}{
		{"no topic", 0, false, "111", ""},
		{"one topic", 11, true, "111:999:11", "11"},
		{"another topic", 22, true, "111:999:22", "22"},
		{"thread that is not a topic", 33, false, "111", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			msg, ok := inboundFromUpdate(Update{UpdateID: 1, Message: &Message{
				MessageID: 30, From: &User{ID: 111, FirstName: "Grace"}, Chat: Chat{ID: 111, Type: "private"},
				Text: "where were we?", MessageThreadID: tt.thread, IsTopicMessage: tt.topic,
			}}, 999, "my_bot")
			if !ok || !msg.AddressedToBot {
				t.Fatalf("ok=%v addressed=%v, want an addressed message", ok, msg.AddressedToBot)
			}
			key, cfg, reply := telegramSessionRouting(msg)
			if key != tt.key || reply != tt.reply {
				t.Errorf("key=%q reply thread=%q, want %q and %q", key, reply, tt.key, tt.reply)
			}
			if want := `{"chat_id":"111"}`; string(cfg) != want {
				t.Errorf("config = %s, want %s", cfg, want)
			}
		})
	}
}
