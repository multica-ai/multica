// Canonical layer for messages in a forum topic: Telegram sends each of them
// with reply_to_message set to the message that opened the topic, whether or
// not the sender replied to anything.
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
