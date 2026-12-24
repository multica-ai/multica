package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	referenceWorkspaceID = "ffffffff-ffff-4fff-8fff-ffffffffffff"
	referenceIssueID     = "44444444-4444-4444-8444-444444444444"
)

type referenceLinkQueries struct {
	*fakeTelegramOutboundQueries
	workspaceErr   error
	workspaceReads int
}

func (q *referenceLinkQueries) GetWorkspace(_ context.Context, id pgtype.UUID) (db.Workspace, error) {
	q.workspaceReads++
	return db.Workspace{ID: id, Slug: "acme", IssuePrefix: "MUL"}, q.workspaceErr
}

type sentRequest struct {
	method string
	body   map[string]any
}

func newReferenceLinkOutbound(t *testing.T) (*Outbound, *referenceLinkQueries, *[]sentRequest) {
	t.Helper()
	var requests []sentRequest
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode %s request: %v", r.URL.Path, err)
		}
		requests = append(requests, sentRequest{r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:], body})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true,"result":{"message_id":99,"chat":{"id":42,"type":"private"},"date":0,"text":"x"}}`))
	}))
	t.Cleanup(api.Close)
	q := &referenceLinkQueries{fakeTelegramOutboundQueries: newTelegramOutboundQueries(t)}
	q.channelOrigin = true
	o := NewOutbound(q, nil, api.URL, api.Client(), nil)
	o.SetAppURL("https://app.example/")
	return o, q, &requests
}

func referenceLinkReply(content string) events.Event {
	e := telegramTestEvent()
	e.WorkspaceID = referenceWorkspaceID
	e.Payload = protocol.ChatDonePayload{TaskID: e.TaskID, ChatSessionID: e.ChatSessionID, Content: content}
	return e
}

func TestFinalReplyLinksReferencesToWebPages(t *testing.T) {
	const issuePage = "https://app.example/acme/issues/"
	for _, tc := range []struct {
		name, content, want string
		workspaceReads      int
	}{
		{"mention link", "Filed [MUL-12](mention://issue/" + referenceIssueID + ").",
			`Filed <a href="` + issuePage + referenceIssueID + `">MUL-12</a>.`, 1},
		{"bare identifier", "MUL-12 is done, UTF-8 is not an issue",
			`<a href="` + issuePage + `MUL-12">MUL-12</a> is done, UTF-8 is not an issue`, 1},
		{"code stays as written", "run `multica issue get MUL-12`",
			"run <code>multica issue get MUL-12</code>", 0},
		{"beside the agent's own link", "MUL-12: https://example.com/a.",
			`<a href="` + issuePage + `MUL-12">MUL-12</a>: https://example.com/a.`, 1},
		{"a scheme in capitals", "[docs](HTTPS://example.com) MUL-12",
			`<a href="HTTPS://example.com">docs</a> <a href="` + issuePage + `MUL-12">MUL-12</a>`, 1},
		{"a broadcast mention adds no link", "[@all](mention://all/all) done",
			"@all done", 0},
		{"in a table", "| Issue |\n|---|\n| MUL-12 |",
			`<table bordered striped><tr><th>Issue</th></tr><tr><td><a href="` + issuePage + `MUL-12">MUL-12</a></td></tr></table>`, 1},
		{"no reference", "see [docs](https://example.com)",
			`see <a href="https://example.com">docs</a>`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, q, requests := newReferenceLinkOutbound(t)
			if err := sendTerminalReplySynchronouslyForTest(t.Context(), o, referenceLinkReply(tc.content)); err != nil {
				t.Fatal(err)
			}
			if len(*requests) != 1 || (*requests)[0].method != "sendRichMessage" {
				t.Fatalf("requests = %+v, want one sendRichMessage", *requests)
			}
			sent := (*requests)[0]
			want := tc.want
			if !strings.HasPrefix(want, "<table") {
				want = "<p>" + want + "</p>"
			}
			if got := sentHTML(sent.body); got != want {
				t.Errorf("text = %q\nwant   %q", got, want)
			}
			if q.workspaceReads != tc.workspaceReads {
				t.Errorf("workspace reads = %d, want %d", q.workspaceReads, tc.workspaceReads)
			}
		})
	}
}

// Parts are cut from the text as written, so a longer address never moves a
// boundary: the visible text is the agent's, in the same parts, linked or not.
func TestFinalReplyPartsDoNotDependOnLinks(t *testing.T) {
	const page = `<a href="https://app.example/acme/issues/MUL-12">MUL-12</a>`
	for _, tc := range []struct {
		name, content string
		parts         int
		linked        bool
	}{
		{"a link near the end of a part stays whole", strings.Repeat("x", 3490) + " MUL-12", 1, true},
		{"a link does not push the text into a second part", "MUL-12 " + strings.Repeat("x", 3480), 1, true},
		{"a reference cut by a boundary stays as written", strings.Repeat("x", 3497) + " MUL-12", 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, _, requests := newReferenceLinkOutbound(t)
			if err := sendTerminalReplySynchronouslyForTest(t.Context(), o, referenceLinkReply(tc.content)); err != nil {
				t.Fatal(err)
			}
			if len(*requests) != tc.parts {
				t.Fatalf("requests = %d, want %d parts", len(*requests), tc.parts)
			}
			var visible strings.Builder
			linked := false
			for _, r := range *requests {
				visible.WriteString(sentText(r.body))
				linked = linked || strings.Contains(sentHTML(r.body), page)
			}
			if visible.String() != tc.content {
				t.Errorf("visible text differs from the reply (%d vs %d bytes)", visible.Len(), len(tc.content))
			}
			if linked != tc.linked {
				t.Errorf("linked = %v, want %v", linked, tc.linked)
			}
		})
	}
}

// A delivery resumed in another process after the first part landed sends the
// rest exactly once, even when that process cannot read the workspace.
func TestFinalReplyResumedWithoutWorkspaceSendsTheRest(t *testing.T) {
	t.Run("text", func(t *testing.T) {
		content := "MUL-12 " + strings.Repeat("x", 3600)
		first, rest := resumeWithoutWorkspace(t, content)
		if got := sentText(first.body) + sentText(rest.body); got != content {
			t.Errorf("delivered text differs from the reply (%d vs %d bytes)", len(got), len(content))
		}
	})
	t.Run("a table cut between the parts", func(t *testing.T) {
		content := "MUL-12\n" + markdownTable(3, 400)
		parts := chunkMessage(content, maxMessageUnits)
		if len(parts) != 2 {
			t.Fatalf("parts = %d, want 2", len(parts))
		}
		first, rest := resumeWithoutWorkspace(t, content)
		if got, want := sentText(first.body), visibleText(formatHTML(parts[0])); got != want {
			t.Errorf("first part = %q\nwant %q", got, want)
		}
		if got, want := sentHTML(rest.body), formatHTML(parts[1]); got != want || !strings.Contains(got, "<th>h1</th>") {
			t.Errorf("rest = %q\nwant %q with the table's header", got, want)
		}
	})
}

// resumeWithoutWorkspace delivers a reply of two parts from two processes, the
// second without the workspace, and returns what each sent.
func resumeWithoutWorkspace(t *testing.T, content string) (first, rest sentRequest) {
	t.Helper()
	a, q, requests := newReferenceLinkOutbound(t)
	e := referenceLinkReply(content)
	a.enqueueTerminalReply(e)
	a.terminalMu.Lock()
	reply := a.terminalSessions[e.ChatSessionID].queue[0]
	a.terminalMu.Unlock()
	for i := 0; reply.chunkIndex < 1 && i < 10; i++ {
		if result := a.sendNextTerminalRequest(t.Context(), reply); result.done {
			t.Fatalf("finished before the first part: %+v", result)
		}
	}
	if reply.chunkIndex != 1 || len(*requests) != 1 {
		t.Fatalf("first part not sent: chunkIndex=%d requests=%d", reply.chunkIndex, len(*requests))
	}
	lapseDeliveryLease(t, reply.lease.turnID)

	q.workspaceErr = errors.New("database unavailable")
	b := NewOutbound(q, nil, a.apiBase, a.client, nil)
	b.SetAppURL("https://app.example/")
	if err := sendTerminalReplySynchronouslyForTest(t.Context(), b, e); err != nil {
		t.Fatal(err)
	}
	if len(*requests) != 2 {
		t.Fatalf("requests = %d, want the first part and the rest", len(*requests))
	}
	return (*requests)[0], (*requests)[1]
}

// The next message of a table reads like the first: the header it repeats has
// its links, and the rest of a row cut in two stays in its column. The plain
// text is the agent's.
func TestFinalReplyContinuesATable(t *testing.T) {
	const page = `<a href="https://app.example/acme/issues/MUL-12">MUL-12</a>`
	long := strings.Repeat("y", 3600)
	for _, tc := range []struct {
		name, content string
		html, plain   string
	}{
		{"a reference in the header",
			"| MUL-12 | b |\n|---|---|\n" + strings.Repeat("| 1 | "+strings.Repeat("x", 90)+" |\n", 40),
			"<tr><th>" + page + "</th><th>b</th></tr><tr><td>1</td><td>x", "| MUL-12 | b |\n|---|---|\n| 1 | x"},
		{"a row cut in its second column",
			"| a | b | c |\n|---|---|---|\n| 1 | " + long + " | 3 |\n| 4 | 5 | 6 |",
			"</tr><tr><td></td><td>" + strings.Repeat("y", 134) + "</td><td>3</td></tr><tr><td>4</td>",
			"|---|---|---|\n" + strings.Repeat("y", 134) + " | 3 |\n| 4 |"},
		{"a row cut in its first column",
			"| a | b |\n|---|---|\n| " + long + " | 2 |",
			"</tr><tr><td>" + strings.Repeat("y", 122) + "</td><td>2</td></tr></table>",
			"|---|---|\n" + strings.Repeat("y", 122) + " | 2 |"},
		{"a row cut in its last column, after more pipes than columns",
			"| a | b |\n|---|---|\n| 1 | 2 | 3 " + long + " |",
			"</tr><tr><td></td><td>" + strings.Repeat("y", 132) + "</td></tr></table>",
			"|---|---|\n" + strings.Repeat("y", 132) + " |"},
		{"a row cut at an escaped pipe",
			"| a | b |\n|---|---|\n| 1 | " + strings.Repeat("y", 3473) + "\\| z |",
			"</tr><tr><td></td><td>| z</td></tr></table>", "|---|---|\n\\| z |"},
		{"a row cut in a quote",
			"> | a | b |\n> |---|---|\n> | 1 | " + long + " |",
			"</tr><tr><td></td><td>" + strings.Repeat("y", 132) + "</td></tr></table></blockquote>",
			"> |---|---|\n" + strings.Repeat("y", 132) + " |"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := &Outbound{q: &referenceLinkQueries{}, appURL: "https://app.example"}
			parts := o.replyParts(t.Context(), referenceWorkspaceID, tc.content)
			if len(parts) != 2 {
				t.Fatalf("parts = %d, want 2", len(parts))
			}
			assertValidTelegramHTML(t, parts[1].html)
			if !strings.Contains(parts[1].html, tc.html) {
				t.Errorf("html = %.600q\nwant it to have %.300q", parts[1].html, tc.html)
			}
			if !strings.Contains(parts[1].plain, tc.plain) || strings.Contains(parts[1].plain, "http") {
				t.Errorf("plain = %.300q\nwant it to have %.300q", parts[1].plain, tc.plain)
			}
		})
	}
}

// HTML that Telegram would cut short, here from the addresses of links, goes
// out as the plain text instead of losing its end.
func TestFinalReplyTooLongAsHTMLIsPlain(t *testing.T) {
	done := referenceLinkReply(strings.TrimSpace(strings.Repeat("MUL-1 ", 580)))
	for _, tc := range []struct{ name, streamed, method string }{
		{"a new message", "", "sendMessage"},
		{"the final edit", "Working", "editMessageText"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, _, requests := newReferenceLinkOutbound(t)
			if tc.streamed != "" {
				o.handleTaskMessage(events.Event{
					TaskID: done.TaskID, ChatSessionID: done.ChatSessionID, WorkspaceID: done.WorkspaceID, Type: protocol.EventTaskMessage,
					Payload: protocol.TaskMessagePayload{TaskID: done.TaskID, Type: "text", Content: tc.streamed},
				})
			}
			if err := sendTerminalReplySynchronouslyForTest(t.Context(), o, done); err != nil {
				t.Fatal(err)
			}
			last := (*requests)[len(*requests)-1]
			if last.method != tc.method || last.body["text"] != done.Payload.(protocol.ChatDonePayload).Content {
				t.Errorf("last request = %.300v, want the text in a %s", last, tc.method)
			}
		})
	}
}

// The final edit replaces the streamed text even when only the link differs.
func TestFinalEditLinksStreamedReferences(t *testing.T) {
	o, q, requests := newReferenceLinkOutbound(t)
	content := "Filed [MUL-12](mention://issue/" + referenceIssueID + ")."
	done := referenceLinkReply(content)
	o.handleTaskMessage(events.Event{
		TaskID: done.TaskID, ChatSessionID: done.ChatSessionID, WorkspaceID: done.WorkspaceID, Type: protocol.EventTaskMessage,
		Payload: protocol.TaskMessagePayload{TaskID: done.TaskID, Type: "text", Content: content},
	})
	if q.workspaceReads != 0 {
		t.Errorf("a streamed frame read the workspace %d times", q.workspaceReads)
	}
	o.mu.Lock()
	schedule := o.streams[done.TaskID].schedule
	o.mu.Unlock()
	schedule.mu.Lock()
	schedule.lastEdit = time.Time{}
	schedule.mu.Unlock()
	if err := sendTerminalReplySynchronouslyForTest(t.Context(), o, done); err != nil {
		t.Fatal(err)
	}
	if len(*requests) != 2 || (*requests)[1].method != "editMessageText" {
		t.Fatalf("requests = %+v, want a send and an edit", *requests)
	}
	edit := (*requests)[1]
	want := `<p>Filed <a href="https://app.example/acme/issues/` + referenceIssueID + `">MUL-12</a>.</p>`
	if sentHTML(edit.body) != want {
		t.Errorf("final edit = %+v\nwant text %q", edit.body, want)
	}
}

func TestFinalReplyGoesOutUnlinkedWhenWorkspaceReadFails(t *testing.T) {
	o, q, requests := newReferenceLinkOutbound(t)
	q.workspaceErr = errors.New("database unavailable")
	if err := sendTerminalReplySynchronouslyForTest(t.Context(), o, referenceLinkReply("MUL-12 is done")); err != nil {
		t.Fatal(err)
	}
	if len(*requests) != 1 || sentHTML((*requests)[0].body) != "<p>MUL-12 is done</p>" {
		t.Fatalf("requests = %+v, want the reply as written", *requests)
	}
}

// A Markdown reference cut by a part boundary is linked only in the part that
// holds all of it: rewriting half of one shows a bare address, and an insert
// at the boundary would land in both parts.
func TestFinalReplyLinksOnlyWholeReferencesInAPart(t *testing.T) {
	const page = "https://app.example/acme/issues/MUL-12"
	label := strings.Repeat("x", 3491) + " [MUL-12]"
	for _, tc := range []struct {
		name, content string
		linkedParts   []bool
	}{
		{"an inline link whose label ends a part", label + "(mention://issue/MUL-12)", []bool{false, false}},
		{"a reference link whose label ends a part", label + " tail\n\n[MUL-12]: mention://issue/MUL-12", []bool{true, false}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, _, requests := newReferenceLinkOutbound(t)
			if err := sendTerminalReplySynchronouslyForTest(t.Context(), o, referenceLinkReply(tc.content)); err != nil {
				t.Fatal(err)
			}
			if len(*requests) != len(tc.linkedParts) {
				t.Fatalf("requests = %d, want %d parts", len(*requests), len(tc.linkedParts))
			}
			for i, want := range tc.linkedParts {
				text := sentHTML((*requests)[i].body)
				if got := strings.Contains(text, page); got != want {
					t.Errorf("part %d linked = %v, want %v; text tail %q", i+1, got, want, text[max(0, len(text)-80):])
				}
			}
		})
	}
}

// The opening line put in front of a part must not move the link that comes
// after the code, or give one to the code.
func TestFinalReplyLinksReferencesAfterACutCodeBlock(t *testing.T) {
	const page = "https://app.example/acme/issues/MUL-12"
	o, _, requests := newReferenceLinkOutbound(t)
	content := "```sh\n" + strings.Repeat("echo one\n", 400) + "echo MUL-12\n```\nMUL-12 done"
	if err := sendTerminalReplySynchronouslyForTest(t.Context(), o, referenceLinkReply(content)); err != nil {
		t.Fatal(err)
	}
	if len(*requests) != 2 {
		t.Fatalf("requests = %d, want 2 parts", len(*requests))
	}
	text := sentHTML((*requests)[1].body)
	want := "echo MUL-12</code></pre><p><a href=\"" + page + "\">MUL-12</a> done</p>"
	if !strings.HasPrefix(text, `<pre><code class="language-sh">echo one`) || !strings.HasSuffix(text, want) {
		t.Errorf("part 2 = %q, want a code block ending in %q", text, want)
	}
}
