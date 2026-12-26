package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// sentHTML is what a request puts in the chat: the HTML of a rich message, or
// the text of a plain one, escaped so that HTML sent as plain text shows.
func sentHTML(body map[string]any) string {
	if rich, ok := body["rich_message"].(map[string]any); ok {
		text, _ := rich["html"].(string)
		return text
	}
	text, _ := body["text"].(string)
	return html.EscapeString(text)
}

var htmlTag = regexp.MustCompile(`<[^>]*>`)

// sentText is sentHTML without its tags.
func sentText(body map[string]any) string { return visibleText(sentHTML(body)) }

func visibleText(rendered string) string {
	return html.UnescapeString(htmlTag.ReplaceAllString(rendered, ""))
}

const (
	tableReply     = "Costs:\n| Item | Cost |\n|---|--:|\n| a | $HOME |\n| b \\|\\| c | 2 |"
	tableReplyHTML = `<p>Costs:</p><table bordered striped><tr><th>Item</th><th align="right">Cost</th></tr>` +
		`<tr><td>a</td><td align="right">$HOME</td></tr><tr><td>b || c</td><td align="right">2</td></tr></table>`
)

func (h *progressHarness) finish(content string) {
	h.t.Helper()
	h.openEditSlot()
	done := telegramTestEvent()
	done.Payload = protocol.ChatDonePayload{TaskID: h.taskID, ChatSessionID: done.ChatSessionID, Content: content}
	h.o.enqueueTerminalReply(done)
}

func (h *progressHarness) want(n int, method, content string) {
	h.t.Helper()
	if got := h.last(n); got.method != method || clockless(got.text) != content {
		h.t.Fatalf("request %d = %+v\nwant %s %q", n, got, method, content)
	}
}

// Every way an agent's text reaches the chat shows its table as one.
func TestTableReplyOnEverySendPath(t *testing.T) {
	const steps = "<blockquote>💻 Running make test</blockquote>"
	t.Run("streamed, under progress steps, and the final edit", func(t *testing.T) {
		h := newProgressHarness(t, channel.ChatTypeP2P)
		h.text(tableReply)
		h.want(1, "sendRichMessage", tableReplyHTML)
		h.tool("exec_command", map[string]any{"command": "make test"})
		h.want(2, "editMessageText", tableReplyHTML+steps)
		h.text("Done.")
		h.want(3, "editMessageText", tableReplyHTML+"<p>Done.</p>")
		h.finish(tableReply)
		h.want(4, "editMessageText", tableReplyHTML)
	})
	t.Run("the edit that takes the steps off", func(t *testing.T) {
		h := newProgressHarness(t, channel.ChatTypeP2P)
		h.text(tableReply)
		h.tool("exec_command", map[string]any{"command": "make test"})
		h.want(2, "editMessageText", tableReplyHTML+steps)
		h.o.handleTaskCancelled(events.Event{
			TaskID: h.taskID, ChatSessionID: telegramTestEvent().ChatSessionID, Type: protocol.EventTaskCancelled,
		})
		h.want(3, "editMessageText", tableReplyHTML)
	})
	t.Run("a final message of its own", func(t *testing.T) {
		h := newProgressHarness(t, channel.ChatTypeP2P)
		h.finish(tableReply)
		h.want(1, "sendRichMessage", tableReplyHTML)
	})
	t.Run("sender.Send", func(t *testing.T) {
		requests := serveReplies(t, func(int, string) string { return "" })
		s := newSender(newBotAPI(requests.url, "123:secret", http.DefaultClient), testLogger())
		if _, err := s.Send(t.Context(), channel.OutboundMessage{ChatID: "42", Text: tableReply}); err != nil {
			t.Fatal(err)
		}
		if got := requests.sent; len(got) != 1 || got[0].method != "sendRichMessage" || sentHTML(got[0].body) != tableReplyHTML {
			t.Fatalf("requests = %+v", got)
		}
	})
}

type replyServer struct {
	url  string
	sent []sentRequest
}

// serveReplies is a Bot API that refuses the nth request with the description
// refuse gives for it, and accepts it when that is empty. It is for tests that
// send from their own goroutine.
func serveReplies(t *testing.T, refuse func(n int, method string) string) *replyServer {
	t.Helper()
	s := &replyServer{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		method := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		s.sent = append(s.sent, sentRequest{method, body})
		w.Header().Set("Content-Type", "application/json")
		if description := refuse(len(s.sent), method); description != "" {
			_, _ = fmt.Fprintf(w, `{"ok":false,"error_code":400,"description":%q}`, description)
			return
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":99,"chat":{"id":42,"type":"private"}}}`))
	}))
	t.Cleanup(srv.Close)
	s.url = srv.URL
	return s
}

// Telegram refusing the formatting costs the reply its formatting, not its
// text: each part goes out as the agent wrote it, to the same message.
func TestFinalReplyFallsBackToPlainText(t *testing.T) {
	refuseRich := func(_ int, method string) string {
		if method == "sendRichMessage" {
			return "Bad Request: RICH_MESSAGE_BLOCKS_TOO_MANY"
		}
		return ""
	}
	newOutbound := func(t *testing.T, server *replyServer) *Outbound {
		q := newTelegramOutboundQueries(t)
		q.channelOrigin = true
		o := NewOutbound(q, nil, server.url, http.DefaultClient, testLogger())
		return o
	}

	t.Run("new messages", func(t *testing.T) {
		server := serveReplies(t, refuseRich)
		content := markdownTable(3, 500)
		done := telegramTestEvent()
		done.Payload = protocol.ChatDonePayload{TaskID: done.TaskID, ChatSessionID: done.ChatSessionID, Content: content}
		if err := sendTerminalReplySynchronouslyForTest(t.Context(), newOutbound(t, server), done); err != nil {
			t.Fatal(err)
		}
		parts := chunkMessage(content, maxMessageUnits)
		if len(parts) < 2 || len(server.sent) != 2*len(parts) {
			t.Fatalf("%d requests for %d parts, want a refused and a plain one for each", len(server.sent), len(parts))
		}
		for i, part := range parts {
			rich, plain := server.sent[2*i], server.sent[2*i+1]
			if rich.method != "sendRichMessage" || plain.method != "sendMessage" || plain.body["text"] != part {
				t.Errorf("part %d went out as %s then %s %.80q, want %.80q", i, rich.method, plain.method, plain.body["text"], part)
			}
		}
	})

	t.Run("the final edit", func(t *testing.T) {
		server := serveReplies(t, func(n int, _ string) string {
			if n == 2 {
				return "Bad Request: RICH_MESSAGE_HTML_INVALID"
			}
			return ""
		})
		o := newOutbound(t, server)
		done := telegramTestEvent()
		done.Payload = protocol.ChatDonePayload{TaskID: done.TaskID, ChatSessionID: done.ChatSessionID, Content: tableReply}
		o.handleTaskMessage(events.Event{
			TaskID: done.TaskID, ChatSessionID: done.ChatSessionID, Type: protocol.EventTaskMessage,
			Payload: protocol.TaskMessagePayload{TaskID: done.TaskID, Type: "text", Content: "Working"},
		})
		if err := sendTerminalReplySynchronouslyForTest(context.Background(), o, done); err != nil {
			t.Fatal(err)
		}
		if len(server.sent) != 3 {
			t.Fatalf("requests = %+v, want a send and two edits", server.sent)
		}
		last := server.sent[2]
		if _, rich := last.body["rich_message"]; rich || last.method != "editMessageText" ||
			last.body["message_id"] != float64(99) || last.body["text"] != tableReply {
			t.Fatalf("last request = %+v, want a plain edit of message 99", last)
		}
	})
}
