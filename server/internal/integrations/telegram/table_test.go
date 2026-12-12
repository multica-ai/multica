package telegram

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestLayoutTables(t *testing.T) {
	tests := []struct {
		name, in, want string
	}{
		{
			name: "narrow table is aligned in a code block",
			in:   "Results:\n| Task | State |\n|:--|--:|\n| **Login** | done |\n| `a` & b | in review |\nBye",
			want: "Results:\n```\nTask   State\n-----  ---------\nLogin  done\na & b  in review\n```\nBye",
		},
		{
			name: "outer pipes are optional",
			in:   "a | b\n--- | ---\n1 | 2",
			want: "```\na  b\n-  -\n1  2\n```",
		},
		{
			name: "wide characters take two columns",
			in:   "| 名称 | n |\n|---|---|\n| ab | 1 |\n| ✅ | 2 |",
			want: "```\n名称  n\n----  -\nab    1\n✅    2\n```",
		},
		{
			name: "wide table becomes one block per row",
			in:   "| Task | Note |\n|---|---|\n| Login | The session expires after thirty days |\n| Search | |",
			want: "**Task:** Login\n**Note:** The session expires after thirty days\n\n**Task:** Search",
		},
		{
			name: "links stay links",
			in:   "| PR | State |\n|---|---|\n| [12](https://x.dev/12) | open |\n| [Ada](mailto:a@x.dev) | done |\nBye",
			want: "**PR:** [12](https://x.dev/12)\n**State:** open\n\n**PR:** [Ada](mailto:a@x.dev)\n**State:** done\n\nBye",
		},
		{
			name: "line breaks in a cell are kept",
			in:   "| A | B |\n|---|---|\n| one<br>two | 1 |",
			want: "**A:** one\ntwo\n**B:** 1",
		},
		{
			name: "escaped and extra pipes lose no text",
			in:   "| A | B |\n|---|---|\n| x \\| y | `a|b` |\n| only |",
			want: "```\nA      B\n-----  ---\nx | y  a|b\nonly\n```",
		},
		{name: "table in a code block is left alone", in: "```\n| A | B |\n|---|---|\n| 1 | 2 |\n```", want: "```\n| A | B |\n|---|---|\n| 1 | 2 |\n```"},
		{name: "table without rows yet", in: "| A | B |\n|---|---|", want: "| A | B |\n|---|---|"},
		{name: "column counts differ", in: "| A | B |\n|---|\n| 1 | 2 |", want: "| A | B |\n|---|\n| 1 | 2 |"},
		{name: "pipes and rules in prose", in: "a | b\nc | d\n\ntitle\n---\ntext", want: "a | b\nc | d\n\ntitle\n---\ntext"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := layoutTables(tt.in); got != tt.want {
				t.Errorf("got:\n%s\nwant:\n%s", got, tt.want)
			}
		})
	}
}

// Every way a reply reaches Telegram aligns the table, and does it before the
// text is split: alignment adds spaces, Telegram refuses a message over its
// limit, and the reply would be lost.
func TestRepliesAlignTablesWithinTheMessageLimit(t *testing.T) {
	table := "| A | B |\n|---|---|\n| " + strings.Repeat("x", 30) + " | 1 |\n" + strings.Repeat("| a | 1 |\n", 340)
	if utf16Units(table) > maxMessageUnits {
		t.Fatal("the table should fit in one message before it is aligned")
	}
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Text string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		bodies = append(bodies, req.Text)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":99,"chat":{"id":42,"type":"private"}}}`))
	}))
	defer srv.Close()

	paths := map[string]func(t *testing.T){
		"streamed text": func(*testing.T) {
			st := &streamState{accumulated: table}
			bodies = append(bodies, st.render(st.startedAt))
		},
		"direct send": func(t *testing.T) {
			s := newSender(newBotAPI(srv.URL, "t", srv.Client()), nil)
			if _, err := s.Send(context.Background(), channel.OutboundMessage{ChatID: "42", Text: table}); err != nil {
				t.Fatal(err)
			}
		},
		"final reply": func(t *testing.T) {
			q := newTelegramOutboundQueries(t)
			q.channelOrigin = true
			o := NewOutbound(q, nil, srv.URL, srv.Client(), nil)
			o.wait = func(context.Context, time.Duration) error { return nil }
			done := telegramTestEvent()
			done.Payload = protocol.ChatDonePayload{TaskID: done.TaskID, ChatSessionID: done.ChatSessionID, Content: table}
			if err := sendTerminalReplySynchronouslyForTest(context.Background(), o, done); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, send := range paths {
		t.Run(name, func(t *testing.T) {
			bodies = nil
			send(t)
			if len(bodies) == 0 || !strings.HasPrefix(bodies[0], "<pre>A"+strings.Repeat(" ", 31)+"B\n") {
				t.Fatalf("table is not aligned: %.80q", bodies)
			}
			for i, body := range bodies {
				if got := utf16Units(body); got > 4096 {
					t.Errorf("message %d has %d UTF-16 units", i, got)
				}
			}
		})
	}
}
