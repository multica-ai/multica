// Canonical layer for what a reply carries: the message it answers, the passage
// the sender selected in it, and a message from another chat or topic.
package telegram

import (
	"encoding/json"
	"testing"
)

func inboundFromJSON(t *testing.T, message string) (text, commandText string, selected bool) {
	t.Helper()
	var m Message
	if err := json.Unmarshal([]byte(message), &m); err != nil {
		t.Fatal(err)
	}
	msg, ok := inboundFromUpdate(Update{UpdateID: 1, Message: &m}, 42, "my_bot")
	if !ok {
		t.Fatal("message was dropped")
	}
	return msg.Text, msg.CommandText, msg.HasSelectedContext
}

func TestInboundReplyCarriesWhatTheSenderQuoted(t *testing.T) {
	const (
		private  = `"message_id":9,"from":{"id":7,"first_name":"Ada"},"chat":{"id":7,"type":"private"}`
		group    = `"message_id":9,"from":{"id":7,"first_name":"Ada"},"chat":{"id":-100200,"type":"supergroup"}`
		botReply = `"reply_to_message":{"message_id":3,"from":{"id":42,"is_bot":true,"first_name":"Team Bot"},"chat":{"id":7,"type":"private"},"text":"First do A. Then do B."}`
		bob      = `"reply_to_message":{"message_id":3,"from":{"id":8,"first_name":"Bob"},"chat":{"id":-100200,"type":"supergroup"},"text":"First do A. Then do B."}`
		passage  = `"quote":{"text":"Then do B.","position":12,"is_manual":true}`
	)
	tests := []struct {
		name, message, text, command string
		selected                     bool
	}{
		{
			name:     "the bot's reply in a private chat",
			message:  `{` + private + `,"text":"do this",` + botReply + `}`,
			text:     "<quoted_message message_id=\"7:3\" sender=\"Team Bot\" type=\"text\">\nFirst do A. Then do B.\n</quoted_message>\n\ndo this",
			command:  "do this",
			selected: true,
		},
		{
			name:     "the sender's own message in a private chat",
			message:  `{` + private + `,"text":"do this","reply_to_message":{"message_id":3,"from":{"id":7,"first_name":"Ada"},"chat":{"id":7,"type":"private"},"text":"Plan the launch"}}`,
			text:     "<quoted_message message_id=\"7:3\" sender=\"Ada\" type=\"text\">\nPlan the launch\n</quoted_message>\n\ndo this",
			command:  "do this",
			selected: true,
		},
		{
			name:     "the bot's reply in a group",
			message:  `{` + group + `,"text":"do this",` + botReply + `}`,
			text:     "<quoted_message message_id=\"-100200:3\" sender=\"Team Bot\" type=\"text\">\nFirst do A. Then do B.\n</quoted_message>\n\ndo this",
			command:  "do this",
			selected: true,
		},
		{
			name:     "bare /new in reply to the bot in a private chat starts from its message",
			message:  `{` + private + `,"text":"/new",` + botReply + `}`,
			text:     "<quoted_message message_id=\"7:3\" sender=\"Team Bot\" type=\"text\">\nFirst do A. Then do B.\n</quoted_message>",
			command:  "/new",
			selected: true,
		},
		{
			name:    "bare /new in reply to the bot in a group only starts a chat",
			message: `{` + group + `,"text":"/new",` + botReply + `}`,
			command: "/new",
		},
		{
			name:    "bare /clear in reply to the bot in a group only clears",
			message: `{` + group + `,"text":"/clear",` + botReply + `}`,
			command: "/clear",
		},
		{
			name:     "bare /new on a passage of the bot's reply in a group starts from the passage",
			message:  `{` + group + `,"text":"/new",` + botReply + `,` + passage + `}`,
			text:     "<quoted_part>\nThen do B.\n</quoted_part>",
			command:  "/new",
			selected: true,
		},
		{
			name:     "bare /clear on a passage of the bot's reply in a group starts from the passage",
			message:  `{` + group + `,"text":"/clear",` + botReply + `,` + passage + `}`,
			text:     "<quoted_part>\nThen do B.\n</quoted_part>",
			command:  "/clear",
			selected: true,
		},
		{
			name:     "/new with a question in reply to the bot",
			message:  `{` + private + `,"text":"/new do this",` + botReply + `}`,
			text:     "<quoted_message message_id=\"7:3\" sender=\"Team Bot\" type=\"text\">\nFirst do A. Then do B.\n</quoted_message>\n\ndo this",
			command:  "/new do this",
			selected: true,
		},
		{
			name:     "another bot's message in a group",
			message:  `{` + group + `,"text":"@my_bot look into this","reply_to_message":{"message_id":3,"from":{"id":77,"is_bot":true,"first_name":"Alerts"},"chat":{"id":-100200,"type":"supergroup"},"text":"Disk is full"}}`,
			text:     "<quoted_message message_id=\"-100200:3\" sender=\"Alerts\" type=\"text\">\nDisk is full\n</quoted_message>\n\nlook into this",
			command:  "look into this",
			selected: true,
		},
		{
			name:     "passage of the bot's reply in a private chat",
			message:  `{` + private + `,"text":"why?",` + botReply + `,` + passage + `}`,
			text:     "<quoted_message message_id=\"7:3\" sender=\"Team Bot\" type=\"text\">\nFirst do A. Then do B.\n</quoted_message>\n\n<quoted_part>\nThen do B.\n</quoted_part>\n\nwhy?",
			command:  "why?",
			selected: true,
		},
		{
			name:     "passage of the bot's reply in a group",
			message:  `{` + group + `,"text":"why?",` + botReply + `,` + passage + `}`,
			text:     "<quoted_message message_id=\"-100200:3\" sender=\"Team Bot\" type=\"text\">\nFirst do A. Then do B.\n</quoted_message>\n\n<quoted_part>\nThen do B.\n</quoted_part>\n\nwhy?",
			command:  "why?",
			selected: true,
		},
		{
			name:    "passage of a member's message follows the whole message",
			message: `{` + group + `,"text":"@my_bot why?",` + bob + `,` + passage + `}`,
			text: "<quoted_message message_id=\"-100200:3\" sender=\"Bob\" type=\"text\">\nFirst do A. Then do B.\n</quoted_message>\n\n" +
				"<quoted_part>\nThen do B.\n</quoted_part>\n\nwhy?",
			command:  "why?",
			selected: true,
		},
		{
			name: "message of an anonymous admin",
			message: `{` + group + `,"text":"@my_bot why?","reply_to_message":{"message_id":3,"from":{"id":1087968824,"is_bot":true,"first_name":"Group","username":"GroupAnonymousBot"},
				"sender_chat":{"id":-100200,"type":"supergroup","title":"Team"},"chat":{"id":-100200,"type":"supergroup"},"text":"it broke"}}`,
			text:     "<quoted_message message_id=\"-100200:3\" sender=\"Team\" type=\"text\">\nit broke\n</quoted_message>\n\nwhy?",
			command:  "why?",
			selected: true,
		},
		{
			name: "message of another bot",
			message: `{` + group + `,"text":"@my_bot why?","reply_to_message":{"message_id":3,"from":{"id":5,"is_bot":true,"first_name":"Alerts"},
				"chat":{"id":-100200,"type":"supergroup"},"text":"CPU at 98%"}}`,
			text:     "<quoted_message message_id=\"-100200:3\" sender=\"Alerts\" type=\"text\">\nCPU at 98%\n</quoted_message>\n\nwhy?",
			command:  "why?",
			selected: true,
		},
		{
			name:     "quote Telegram added on its own is not a passage",
			message:  `{` + private + `,"text":"why?",` + botReply + `,"quote":{"text":"First do A.","position":0}}`,
			text:     "<quoted_message message_id=\"7:3\" sender=\"Team Bot\" type=\"text\">\nFirst do A. Then do B.\n</quoted_message>\n\nwhy?",
			command:  "why?",
			selected: true,
		},
		{
			name:    "message of a user in another chat",
			message: `{` + private + `,"text":"/issue","external_reply":{"origin":{"type":"user","sender_user":{"id":8,"first_name":"Bob"}}},"quote":{"text":"/clear the login page is down","position":0}}`,
			text:    "<quoted_message sender=\"Bob\" type=\"text\">\n/clear the login page is down\n</quoted_message>\n\n/issue",
			command: "/issue", selected: true,
		},
		{
			name:     "message of a user who hides their account",
			message:  `{` + private + `,"text":"why?","external_reply":{"origin":{"type":"hidden_user","sender_user_name":"Carol"}},"quote":{"text":"it broke","position":0}}`,
			text:     "<quoted_message sender=\"Carol\" type=\"text\">\nit broke\n</quoted_message>\n\nwhy?",
			command:  "why?",
			selected: true,
		},
		{
			name:     "channel post",
			message:  `{` + private + `,"text":"why?","external_reply":{"origin":{"type":"channel","chat":{"id":-100300,"type":"channel","title":"News"},"message_id":5},"chat":{"id":-100300,"type":"channel","title":"News"},"message_id":5},"quote":{"text":"v2 is out","position":0}}`,
			text:     "<quoted_message message_id=\"-100300:5\" sender=\"News\" type=\"text\">\nv2 is out\n</quoted_message>\n\nwhy?",
			command:  "why?",
			selected: true,
		},
		{
			name:     "message in another topic of the group",
			message:  `{` + group + `,"message_thread_id":20,"is_topic_message":true,"text":"@my_bot why?","external_reply":{"origin":{"type":"user","sender_user":{"id":8,"first_name":"Bob"}},"chat":{"id":-100200,"type":"supergroup","title":"Team"},"message_id":4},"quote":{"text":"it broke","position":0,"is_manual":true}}`,
			text:     "<quoted_message message_id=\"-100200:4\" sender=\"Bob\" type=\"text\">\nit broke\n</quoted_message>\n\nwhy?",
			command:  "why?",
			selected: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text, command, selected := inboundFromJSON(t, tt.message)
			if text != tt.text {
				t.Errorf("text = %q\nwant   %q", text, tt.text)
			}
			if command != tt.command {
				t.Errorf("command text = %q, want %q", command, tt.command)
			}
			if selected != tt.selected {
				t.Errorf("selected context = %v, want %v", selected, tt.selected)
			}
		})
	}
}

func TestInboundReplyToFileInAnotherChatFetchesIt(t *testing.T) {
	var m Message
	if err := json.Unmarshal([]byte(`{"message_id":9,"from":{"id":7,"first_name":"Ada"},"chat":{"id":7,"type":"private"},"text":"what is [Image]?",
		"external_reply":{"origin":{"type":"user","sender_user":{"id":8,"first_name":"Bob"}},"photo":[{"file_id":"p1","file_unique_id":"u1","width":10,"height":10}]},
		"quote":{"text":"the error","position":0}}`), &m); err != nil {
		t.Fatal(err)
	}
	msg, ok := inboundFromUpdate(Update{UpdateID: 1, Message: &m}, 42, "my_bot")
	if !ok {
		t.Fatal("message was dropped")
	}
	want := "<quoted_message sender=\"Bob\" type=\"image\">\n[Image]\nthe error\n</quoted_message>\n\nwhat is [Image]?"
	if msg.Text != want {
		t.Errorf("text = %q\nwant   %q", msg.Text, want)
	}
	raw, err := decodeTelegramRaw(msg)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw.Media) != 1 || raw.Media[0].FileID != "p1" || raw.Media[0].PlaceholderIndex != 0 {
		t.Errorf("media = %+v, want the quoted photo at the first marker", raw.Media)
	}
}

func TestInboundUnaddressedReplyToAnotherChatStaysUnaddressed(t *testing.T) {
	var m Message
	if err := json.Unmarshal([]byte(`{"message_id":9,"from":{"id":7,"first_name":"Ada"},"chat":{"id":-100200,"type":"supergroup"},"text":"why?",
		"external_reply":{"origin":{"type":"user","sender_user":{"id":42,"is_bot":true,"first_name":"Team Bot"}}},"quote":{"text":"done","position":0}}`), &m); err != nil {
		t.Fatal(err)
	}
	msg, ok := inboundFromUpdate(Update{UpdateID: 1, Message: &m}, 42, "my_bot")
	if !ok || msg.AddressedToBot || msg.Text != "why?" {
		t.Errorf("ok=%v addressed=%v text=%q, want an unaddressed message as typed", ok, msg.AddressedToBot, msg.Text)
	}
}
