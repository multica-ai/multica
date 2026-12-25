package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

// receiveRichMessage polls one message through a fake Bot API and returns what
// reaches the engine and how many notices the sender got.
func receiveRichMessage(t *testing.T, message string) (received []channel.InboundMessage, notices int) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			notices++
			_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":2,"chat":{"id":7,"type":"private"}}}`))
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":[{"update_id":1,"message":` + message + `}]}`))
	}))
	defer srv.Close()
	ch := &telegramChannel{
		botID: 999, botUsername: "my_bot", logger: testLogger(),
		api:    newBotAPI(srv.URL, "123:abc", srv.Client()),
		recent: newRecentContextBuffer(5),
		handler: func(_ context.Context, m channel.InboundMessage) error {
			received = append(received, m)
			return nil
		},
	}
	updates, err := ch.api.GetUpdates(context.Background(), 0, longPollTimeoutSecs)
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range updates {
		if err := ch.dispatch(context.Background(), u); err != nil {
			t.Fatal(err)
		}
	}
	return received, notices
}

func TestRichMessageReachesTheAgentAsText(t *testing.T) {
	const private = `"message_id":1,"from":{"id":7,"first_name":"Ada"},"chat":{"id":7,"type":"private"},`
	tests := []struct {
		name, blocks, want string
	}{
		{
			name: "headings, inline text and links",
			blocks: `{"type":"heading","size":2,"text":"Plan"},
				{"type":"paragraph","text":["See ",{"type":"bold","text":["the ",{"type":"url","text":"docs","url":"https://x.dev"}]}," or ",{"type":"url","text":"https://y.dev","url":"https://y.dev"},{"type":"custom_emoji","custom_emoji_id":"5","alternative_text":"👍"}]},
				{"type":"divider"},{"type":"footer","text":"end"}`,
			want: "## Plan\n\nSee the docs (https://x.dev) or https://y.dev👍\n\n---\n\nend",
		},
		{
			name: "nested and checkbox lists",
			blocks: `{"type":"list","items":[
				{"label":"1.","blocks":[{"type":"paragraph","text":"one"},{"type":"list","items":[{"label":"•","blocks":[{"type":"paragraph","text":"sub"}]}]}]},
				{"label":"•","has_checkbox":true,"is_checked":true,"blocks":[{"type":"paragraph","text":"done"}]},
				{"label":"•","has_checkbox":true,"blocks":[{"type":"paragraph","text":"open"}]}]}`,
			want: "1. one\n   \n   - sub\n- [x] done\n- [ ] open",
		},
		{
			name:   "code keeps its text",
			blocks: `{"type":"pre","language":"go","text":"if a {\n\tb()\n}"},{"type":"mathematical_expression","expression":"E = mc^2"}`,
			want:   "```go\nif a {\n\tb()\n}\n```\n\nE = mc^2",
		},
		{
			name:   "table",
			blocks: `{"type":"table","caption":"Costs","cells":[[{"text":"Item","is_header":true},{"text":"Cost","is_header":true}],[{"text":"a|b"},{"text":["1",{"type":"superscript","text":"st"}]}],[{"text":"c"},{}]]}`,
			want:   "Costs\n\n| Item | Cost |\n| --- | --- |\n| a\\|b | 1st |\n| c |  |",
		},
		{
			name: "quotes and details",
			blocks: `{"type":"blockquote","blocks":[{"type":"paragraph","text":"first"},{"type":"paragraph","text":"second"}],"credit":"Bob"},
				{"type":"pullquote","text":"big"},{"type":"details","summary":"More","blocks":[{"type":"paragraph","text":"hidden"}]}`,
			want: "> first\n> \n> second\n> \n> Bob\n\n> big\n\nMore\n\nhidden",
		},
		{
			name:   "media is named and keeps its caption",
			blocks: `{"type":"photo","photo":[{"file_id":"p"}],"caption":{"text":"A chart","credit":"Eve"}},{"type":"anchor","name":"x"}`,
			want:   "[photo]\n\nA chart\n\nEve",
		},
		{
			name:   "a block this version does not know loses nothing else",
			blocks: `{"type":"paragraph","text":"before"},{"type":"hologram","text":42,"blocks":"?"},{"type":"paragraph","text":"after"}`,
			want:   "before\n\n[hologram]\n\nafter",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			received, notices := receiveRichMessage(t, `{`+private+`"rich_message":{"blocks":[`+tt.blocks+`]}}`)
			if len(received) != 1 || notices != 0 {
				t.Fatalf("received %d messages and %d notices, want 1 and 0", len(received), notices)
			}
			if received[0].Text != tt.want || received[0].Type != channel.MsgTypeText {
				t.Errorf("type %q, text:\n%s\nwant:\n%s", received[0].Type, received[0].Text, tt.want)
			}
		})
	}

	t.Run("quoted in a group", func(t *testing.T) {
		received, _ := receiveRichMessage(t, `{"message_id":2,"from":{"id":7,"first_name":"Ada"},"chat":{"id":-100,"type":"supergroup"},"text":"@my_bot check this",
			"reply_to_message":{"message_id":1,"from":{"id":8,"first_name":"Bob"},"chat":{"id":-100,"type":"supergroup"},"rich_message":{"blocks":[{"type":"paragraph","text":"the plan"}]}}}`)
		if len(received) != 1 || !strings.Contains(received[0].Text, "\nthe plan\n</quoted_message>") {
			t.Errorf("received = %+v", received)
		}
	})

	t.Run("mentioning the bot in a group", func(t *testing.T) {
		received, _ := receiveRichMessage(t, `{"message_id":2,"from":{"id":7,"first_name":"Ada"},"chat":{"id":-100,"type":"supergroup"},
			"rich_message":{"blocks":[{"type":"paragraph","text":[{"type":"mention","text":"@my_bot","username":"my_bot"}," check this"]}]}}`)
		if len(received) != 1 || !received[0].AddressedToBot || received[0].CommandText != "check this" {
			t.Errorf("received = %+v", received)
		}
	})

	t.Run("a command for the bot in a group", func(t *testing.T) {
		received, _ := receiveRichMessage(t, `{"message_id":2,"from":{"id":7,"first_name":"Ada"},"chat":{"id":-100,"type":"supergroup"},
			"rich_message":{"blocks":[{"type":"paragraph","text":[{"type":"bot_command","text":"/status@my_bot","bot_command":"/status@my_bot"}]}]}}`)
		if len(received) != 1 || !received[0].AddressedToBot {
			t.Errorf("received = %+v", received)
		}
	})

	// The address of a link is shown to the agent but is not a mention.
	t.Run("a link to the bot does not address it", func(t *testing.T) {
		received, _ := receiveRichMessage(t, `{"message_id":2,"from":{"id":7,"first_name":"Ada"},"chat":{"id":-100,"type":"supergroup"},
			"rich_message":{"blocks":[{"type":"paragraph","text":["read ",{"type":"url","text":"here","url":"https://example.com/@my_bot"}]}]}}`)
		for _, m := range received {
			if m.AddressedToBot {
				t.Errorf("addressed by a link: %+v", m)
			}
		}
	})

	t.Run("forwarded in a private chat", func(t *testing.T) {
		received, notices := receiveRichMessage(t, `{`+private+`"forward_origin":{"type":"hidden_user","date":1,"sender_user_name":"AI"},
			"rich_message":{"blocks":[{"type":"paragraph","text":"/clear the answer"}]}}`)
		if len(received) != 1 || notices != 0 || !strings.Contains(received[0].Text, "<forwarded_message>\n/clear the answer\n</forwarded_message>") {
			t.Errorf("received %+v and %d notices", received, notices)
		}
	})

	t.Run("in the recent group window", func(t *testing.T) {
		var m Message
		if err := json.Unmarshal([]byte(`{"message_id":1,"from":{"id":7,"first_name":"Ada"},"chat":{"id":-100,"type":"supergroup"},
			"rich_message":{"blocks":[{"type":"heading","size":1,"text":"Plan"},{"type":"paragraph","text":"ship it"}]}}`), &m); err != nil {
			t.Fatal(err)
		}
		if got := recentEntryFromMessage(&m).Text; got != "# Plan\n\nship it" {
			t.Errorf("recent entry = %q", got)
		}
	})

	t.Run("styling and links keep their spacing", func(t *testing.T) {
		received, _ := receiveRichMessage(t, `{`+private+`"rich_message":{"blocks":[{"type":"paragraph","text":["a",{"type":"bold","text":" "},"b ",{"type":"url","text":"","url":"https://x.dev"}]}]}}`)
		if len(received) != 1 || received[0].Text != "a b https://x.dev" {
			t.Errorf("received = %+v", received)
		}
	})

	// Only the mention itself is taken out; a link or code that contains the
	// username reaches the agent unchanged.
	const linkAndCode = `[{"type":"url","text":"guide","url":"https://example.com/@my_bot/guide"}," and ",{"type":"code","text":"@my_bot help"}]`
	const kept = "guide (https://example.com/@my_bot/guide) and @my_bot help"
	t.Run("a mention leaves links and code alone", func(t *testing.T) {
		received, _ := receiveRichMessage(t, `{"message_id":2,"from":{"id":7,"first_name":"Ada"},"chat":{"id":-100,"type":"supergroup"},
			"rich_message":{"blocks":[{"type":"paragraph","text":[{"type":"mention","text":"@my_bot","username":"my_bot"}," read"]},{"type":"paragraph","text":`+linkAndCode+`}]}}`)
		if want := "read\n\n" + kept; len(received) != 1 || received[0].Text != want || received[0].CommandText != want {
			t.Errorf("received = %+v, want text %q", received, want)
		}
	})

	t.Run("a reply to the bot leaves links and code alone", func(t *testing.T) {
		received, _ := receiveRichMessage(t, `{"message_id":2,"from":{"id":7,"first_name":"Ada"},"chat":{"id":-100,"type":"supergroup"},
			"reply_to_message":{"message_id":1,"from":{"id":999,"is_bot":true,"first_name":"Bot"},"chat":{"id":-100,"type":"supergroup"},"text":"done"},
			"rich_message":{"blocks":[{"type":"paragraph","text":`+linkAndCode+`}]}}`)
		if len(received) != 1 || !strings.HasSuffix(received[0].Text, "\n\n"+kept) || received[0].CommandText != kept {
			t.Errorf("received = %+v, want text ending in %q", received, kept)
		}
	})

	// A passage picked out of a rich message comes as rich texts, with the
	// quote's text empty.
	const richQuote = `"quote":{"text":"","rich_texts":["step ",{"type":"bold","text":"two"}],"position":5,"is_manual":true}`
	t.Run("a passage quoted from a rich message", func(t *testing.T) {
		received, _ := receiveRichMessage(t, `{"message_id":2,"from":{"id":7,"first_name":"Ada"},"chat":{"id":-100,"type":"supergroup"},"text":"@my_bot why",
			"reply_to_message":{"message_id":1,"from":{"id":8,"first_name":"Bob"},"chat":{"id":-100,"type":"supergroup"},"rich_message":{"blocks":[{"type":"paragraph","text":"step one"},{"type":"paragraph","text":"step two"}]}},`+richQuote+`}`)
		if len(received) != 1 || !strings.Contains(received[0].Text, "<quoted_part>\nstep two\n</quoted_part>") {
			t.Errorf("received = %+v", received)
		}
	})

	t.Run("a quoted passage with a mention and a command", func(t *testing.T) {
		received, _ := receiveRichMessage(t, `{`+private+`"text":"why?","external_reply":{"origin":{"type":"hidden_user","sender_user_name":"Carol"}},
			"quote":{"text":"","rich_texts":["ask ",{"type":"mention","text":"@ada","username":"ada"}," to run ",{"type":"bot_command","text":"/status@my_bot","bot_command":"/status@my_bot"}],"position":0,"is_manual":true}}`)
		if want := "<quoted_message sender=\"Carol\" type=\"text\">\nask @ada to run /status@my_bot\n</quoted_message>\n\nwhy?"; len(received) != 1 || received[0].Text != want {
			t.Errorf("received = %+v, want text %q", received, want)
		}
	})

	t.Run("a passage quoted from a rich message in another chat", func(t *testing.T) {
		received, _ := receiveRichMessage(t, `{`+private+`"text":"why?","external_reply":{"origin":{"type":"hidden_user","sender_user_name":"Carol"}},`+richQuote+`}`)
		if want := "<quoted_message sender=\"Carol\" type=\"text\">\nstep two\n</quoted_message>\n\nwhy?"; len(received) != 1 || received[0].Text != want {
			t.Errorf("received = %+v, want text %q", received, want)
		}
	})

	// Telegram changes these types between versions. One message it cannot
	// read must not stop the bot from receiving the others.
	t.Run("unreadable content is answered, not an error", func(t *testing.T) {
		for _, rich := range []string{`"?"`, `{"blocks":"?"}`, `{"blocks":[null,{}]}`,
			`{"blocks":[{"type":"heading","size":2,"text":42}]}`, `{"blocks":[{"type":"paragraph","text":42}]}`, `{"blocks":[{"type":"pre","text":""}]}`, `{"blocks":[{"type":"blockquote","blocks":[]}]}`} {
			received, notices := receiveRichMessage(t, `{`+private+`"rich_message":`+rich+`}`)
			if len(received) != 0 || notices != 1 {
				t.Errorf("%s: received %d messages and %d notices, want 0 and 1", rich, len(received), notices)
			}
		}
	})
}
