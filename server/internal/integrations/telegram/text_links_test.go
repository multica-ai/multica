package telegram

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
)

// linkMessage decodes a Bot API message, so the tests cover the JSON Telegram
// sends for a hidden link.
func linkMessage(t *testing.T, chatType, content string) *Message {
	t.Helper()
	var m Message
	if err := json.Unmarshal([]byte(`{"message_id":5,"from":{"id":3,"first_name":"Ada"},"chat":{"id":7,"type":"`+chatType+`"},`+content+`}`), &m); err != nil {
		t.Fatal(err)
	}
	return &m
}

func TestHiddenLinksReachTheAgent(t *testing.T) {
	const link = `"type":"text_link","url":"https://example.com/a"`
	for _, tt := range []struct{ name, content, want string }{
		{"in the middle", `"text":"read here please","entities":[{"offset":5,"length":4,` + link + `}]`,
			"read here (https://example.com/a) please"},
		{"after an emoji", `"text":"👍 here","entities":[{"offset":3,"length":4,` + link + `}]`,
			"👍 here (https://example.com/a)"},
		{"two links, one also bold", `"text":"one two","entities":[{"offset":0,"length":3,` + link + `},{"offset":4,"length":3,"type":"bold"},{"offset":4,"length":3,"type":"text_link","url":"https://example.com/b"}]`,
			"one (https://example.com/a) two (https://example.com/b)"},
		{"link text ending in a newline", `"text":"here\nnext","entities":[{"offset":0,"length":5,` + link + `}]`,
			"here (https://example.com/a)\nnext"},
		{"link text that is the address", `"text":"https://example.com/a","entities":[{"offset":0,"length":21,` + link + `}]`,
			"https://example.com/a"},
		{"plain address", `"text":"https://example.com/a","entities":[{"offset":0,"length":21,"type":"url"}]`,
			"https://example.com/a"},
		{"range outside the text", `"text":"here","entities":[{"offset":2,"length":9,` + link + `}]`,
			"here"},
		{"photo caption", `"caption":"see here","caption_entities":[{"offset":4,"length":4,` + link + `}],"photo":[{"file_id":"p1","width":4,"height":4}]`,
			"[Image]\nsee here (https://example.com/a)"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			msg, ok := inboundFromUpdate(Update{UpdateID: 1, Message: linkMessage(t, "private", tt.content)}, 999, "my_bot")
			if !ok || msg.Text != tt.want {
				t.Fatalf("ok = %v, Text = %q, want %q", ok, msg.Text, tt.want)
			}
		})
	}
}

func TestHiddenLinkReachesTheIssue(t *testing.T) {
	m := linkMessage(t, "private", `"text":"/issue broken page\nsee here","entities":[{"offset":0,"length":6,"type":"bot_command"},{"offset":23,"length":4,"type":"text_link","url":"https://example.com/a"}]`)
	msg, _ := inboundFromUpdate(Update{UpdateID: 1, Message: m}, 999, "my_bot")
	issue, ok := engine.ParseIssueCommand(msg.CommandText)
	if !ok || issue.Title != "broken page" || issue.Description != "see here (https://example.com/a)" {
		t.Fatalf("issue = %+v, ok = %v", issue, ok)
	}
}

func TestHiddenLinkInGroupContext(t *testing.T) {
	linked := linkMessage(t, "supergroup", `"text":"read here","entities":[{"offset":5,"length":4,"type":"text_link","url":"https://example.com/a"}]`)
	const want = "read here (https://example.com/a)"

	recent := newRecentContextBuffer(DefaultRecentContextSize)
	recent.Record(7, 0, recentEntryFromMessage(linked))
	ask := linkMessage(t, "supergroup", `"text":"@my_bot summarize"`)
	ask.MessageID = 6
	msg, _ := inboundFromUpdateWithContext(Update{UpdateID: 2, Message: ask}, 999, "my_bot", recent)
	if !strings.Contains(msg.Text, "[Ada]: "+want+"\n") {
		t.Errorf("recent context lost the link: %q", msg.Text)
	}

	ask.ReplyToMessage = linked
	msg, _ = inboundFromUpdate(Update{UpdateID: 3, Message: ask}, 999, "my_bot")
	if !strings.Contains(msg.Text, "\n"+want+"\n</quoted_message>") {
		t.Errorf("quote lost the link: %q", msg.Text)
	}
}

// A link that points at the bot is not a mention of it.
func TestHiddenLinkDoesNotAddressTheBot(t *testing.T) {
	m := linkMessage(t, "supergroup", `"text":"read here","entities":[{"offset":5,"length":4,"type":"text_link","url":"https://example.com/@my_bot"}]`)
	if msg, ok := inboundFromUpdate(Update{UpdateID: 1, Message: m}, 999, "my_bot"); !ok || msg.AddressedToBot {
		t.Fatalf("ok = %v, addressed = %v", ok, msg.AddressedToBot)
	}
}
