package telegram

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
)

// forwardTestInbound runs a message through the Bot API decoding, so the test
// covers the field name Telegram uses to mark a forward.
func forwardTestInbound(t *testing.T, chatType, content string, forwarded bool) channel.InboundMessage {
	t.Helper()
	origin := ""
	if forwarded {
		origin = `"forward_origin":{"type":"hidden_user","date":1,"sender_user_name":"Bob"},`
	}
	var u Update
	if err := json.Unmarshal([]byte(`{"update_id":1,"message":{"message_id":5,"from":{"id":3,"first_name":"Ada"},"chat":{"id":7,"type":"`+
		chatType+`"},`+origin+content+`}}`), &u); err != nil {
		t.Fatal(err)
	}
	msg, ok := inboundFromUpdate(u, 999, "my_bot")
	if !ok || !msg.AddressedToBot {
		t.Fatalf("ok = %v, msg = %+v", ok, msg)
	}
	return msg
}

// A forwarded message is someone else's text. It reaches the agent marked as
// forwarded, and a command inside it is never the sender's.
func TestForwardedMessageIsContextNotACommand(t *testing.T) {
	for _, chatType := range []string{"private", "supergroup"} {
		for _, command := range []string{"/new", "/new start over", "/clear", "/clear start over", "/issue broken page", "/help"} {
			for _, forwarded := range []bool{true, false} {
				t.Run(fmt.Sprintf("%s %s forwarded=%v", chatType, command, forwarded), func(t *testing.T) {
					text := command
					if chatType != "private" {
						text = "@my_bot " + command
					}
					msg := forwardTestInbound(t, chatType, fmt.Sprintf(`"text":%q`, text), forwarded)
					_, control := engine.ParseControlCommand(msg.CommandText)
					_, issue := engine.ParseIssueCommand(msg.CommandText)
					isCommand := control || issue || engine.IsHelpCommand(msg.CommandText)
					if isCommand == forwarded {
						t.Fatalf("CommandText %q read as a command = %v", msg.CommandText, isCommand)
					}
					if !forwarded {
						return
					}
					if want := "<forwarded_message>\n" + text + "\n</forwarded_message>"; msg.Text != want {
						t.Fatalf("Text = %q, want %q", msg.Text, want)
					}
					if msg.ForceFresh || !msg.HasSelectedContext {
						t.Fatalf("ForceFresh = %v, HasSelectedContext = %v", msg.ForceFresh, msg.HasSelectedContext)
					}
				})
			}
		}
	}
}

func TestForwardedPhotoKeepsItsFile(t *testing.T) {
	msg := forwardTestInbound(t, "private", `"caption":"/issue see [Image]","photo":[{"file_id":"p1","width":4,"height":4}]`, true)
	if want := "<forwarded_message>\n[Image]\n/issue see [Image]\n</forwarded_message>"; msg.Text != want {
		t.Fatalf("Text = %q, want %q", msg.Text, want)
	}
	if _, issue := engine.ParseIssueCommand(msg.CommandText); issue {
		t.Fatalf("CommandText %q read as /issue", msg.CommandText)
	}
	raw, err := decodeTelegramRaw(msg)
	if err != nil || len(raw.Media) != 1 || raw.Media[0].FileID != "p1" || raw.Media[0].PlaceholderIndex != 0 {
		t.Fatalf("raw = %+v, err = %v", raw, err)
	}
}
