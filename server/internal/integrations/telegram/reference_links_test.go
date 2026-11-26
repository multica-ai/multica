package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"html"
	"net/http"
	"net/http/httptest"
	"regexp"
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

func (r sentRequest) previewHidden() bool {
	options, _ := r.body["link_preview_options"].(map[string]any)
	return options["is_disabled"] == true
}

// preview is "" for Telegram's default, "off" for no preview, or the URL the
// request names for its preview.
func (r sentRequest) preview() string {
	options, ok := r.body["link_preview_options"].(map[string]any)
	switch {
	case !ok:
		return ""
	case options["is_disabled"] == true:
		return "off"
	default:
		url, _ := options["url"].(string)
		return url
	}
}

// visibleText is what a sent part shows: its HTML without tags.
func (r sentRequest) visibleText() string {
	text, _ := r.body["text"].(string)
	return html.UnescapeString(htmlTag.ReplaceAllString(text, ""))
}

var htmlTag = regexp.MustCompile(`<[^>]*>`)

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
		preview             string
		workspaceReads      int
	}{
		{"mention link", "Filed [MUL-12](mention://issue/" + referenceIssueID + ").",
			`Filed <a href="` + issuePage + referenceIssueID + `">MUL-12</a>.`, "off", 1},
		{"bare identifier", "MUL-12 is done, UTF-8 is not an issue",
			`<a href="` + issuePage + `MUL-12">MUL-12</a> is done, UTF-8 is not an issue`, "off", 1},
		{"code stays as written", "run `multica issue get MUL-12`",
			"run <code>multica issue get MUL-12</code>", "", 0},
		{"the agent's own link keeps the preview though it comes later", "MUL-12: https://example.com/a.",
			`<a href="` + issuePage + `MUL-12">MUL-12</a>: https://example.com/a.`, "https://example.com/a", 1},
		{"a scheme in capitals is still the agent's link", "[docs](HTTPS://example.com) MUL-12",
			`<a href="HTTPS://example.com">docs</a> <a href="` + issuePage + `MUL-12">MUL-12</a>`, "HTTPS://example.com", 1},
		{"an address in code is not previewed", "`curl https://example.com` for MUL-12",
			`<code>curl https://example.com</code> for <a href="` + issuePage + `MUL-12">MUL-12</a>`, "off", 1},
		{"a broadcast mention adds no link", "[@all](mention://all/all) done",
			"@all done", "", 0},
		{"a bracket the URL opened stays in the preview target", "MUL-12 https://example.com/a(b)",
			`<a href="` + issuePage + `MUL-12">MUL-12</a> https://example.com/a(b)`, "https://example.com/a(b)", 1},
		{"a bracket around the URL is not part of it", "MUL-12 (see https://example.com/a)",
			`<a href="` + issuePage + `MUL-12">MUL-12</a> (see https://example.com/a)`, "https://example.com/a", 1},
		{"no reference", "see [docs](https://example.com)",
			`see <a href="https://example.com">docs</a>`, "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o, q, requests := newReferenceLinkOutbound(t)
			if err := sendTerminalReplySynchronouslyForTest(t.Context(), o, referenceLinkReply(tc.content)); err != nil {
				t.Fatal(err)
			}
			if len(*requests) != 1 || (*requests)[0].method != "sendMessage" {
				t.Fatalf("requests = %+v, want one sendMessage", *requests)
			}
			sent := (*requests)[0]
			if sent.body["text"] != tc.want {
				t.Errorf("text = %q\nwant   %q", sent.body["text"], tc.want)
			}
			if got := sent.preview(); got != tc.preview {
				t.Errorf("preview = %q, want %q", got, tc.preview)
			}
			if q.workspaceReads != tc.workspaceReads {
				t.Errorf("workspace reads = %d, want %d", q.workspaceReads, tc.workspaceReads)
			}
		})
	}
}

// Each part of a long reply decides its own preview: the agent's link in one
// part must not turn on a preview of a Multica page in another.
func TestFinalReplyPreviewIsDecidedPerPart(t *testing.T) {
	o, _, requests := newReferenceLinkOutbound(t)
	content := "see https://example.com/a\n" + strings.Repeat("x", 3480) + "\nMUL-12 done"
	if err := sendTerminalReplySynchronouslyForTest(t.Context(), o, referenceLinkReply(content)); err != nil {
		t.Fatal(err)
	}
	if len(*requests) != 2 {
		t.Fatalf("requests = %d, want 2 parts", len(*requests))
	}
	if got := (*requests)[0].preview(); got != "" {
		t.Errorf("part 1 preview = %q, want Telegram's default", got)
	}
	if got := (*requests)[1].preview(); got != "off" {
		t.Errorf("part 2 preview = %q, want off", got)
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
				visible.WriteString(r.visibleText())
				linked = linked || strings.Contains(r.body["text"].(string), page)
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
	a, q, requests := newReferenceLinkOutbound(t)
	content := "MUL-12 " + strings.Repeat("x", 3600)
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
	if got := (*requests)[0].visibleText() + (*requests)[1].visibleText(); got != content {
		t.Errorf("delivered text differs from the reply (%d vs %d bytes)", len(got), len(content))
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
	want := `Filed <a href="https://app.example/acme/issues/` + referenceIssueID + `">MUL-12</a>.`
	if edit.body["text"] != want || !edit.previewHidden() {
		t.Errorf("final edit = %+v\nwant text %q without a preview", edit.body, want)
	}
}

func TestFinalReplyGoesOutUnlinkedWhenWorkspaceReadFails(t *testing.T) {
	o, q, requests := newReferenceLinkOutbound(t)
	q.workspaceErr = errors.New("database unavailable")
	if err := sendTerminalReplySynchronouslyForTest(t.Context(), o, referenceLinkReply("MUL-12 is done")); err != nil {
		t.Fatal(err)
	}
	if len(*requests) != 1 || (*requests)[0].body["text"] != "MUL-12 is done" || (*requests)[0].previewHidden() {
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
				text, _ := (*requests)[i].body["text"].(string)
				if got := strings.Contains(text, page); got != want {
					t.Errorf("part %d linked = %v, want %v; text tail %q", i+1, got, want, text[max(0, len(text)-80):])
				}
			}
		})
	}
}

// A web link cut by a part boundary is not named as the preview: Telegram
// would preview the half in this part.
func TestFinalReplyPreviewSkipsALinkCutByABoundary(t *testing.T) {
	o, _, requests := newReferenceLinkOutbound(t)
	content := "MUL-12 " + strings.Repeat("x", 3480) + " https://example.com/" + strings.Repeat("a", 30)
	if err := sendTerminalReplySynchronouslyForTest(t.Context(), o, referenceLinkReply(content)); err != nil {
		t.Fatal(err)
	}
	if len(*requests) != 2 {
		t.Fatalf("requests = %d, want 2 parts", len(*requests))
	}
	if got := (*requests)[0].preview(); got != "off" {
		t.Errorf("part 1 preview = %q, want off", got)
	}
	if got := (*requests)[1].preview(); got != "" {
		t.Errorf("part 2 preview = %q, want Telegram's default", got)
	}
}

// A code block cut by a part boundary is reopened in the next part, and the
// reference after it still gets its link while the one in the code does not.
func TestFinalReplyLinksReferencesAfterAReopenedCodeBlock(t *testing.T) {
	const page = "https://app.example/acme/issues/MUL-12"
	o, _, requests := newReferenceLinkOutbound(t)
	content := "```sh\n" + strings.Repeat("echo one\n", 400) + "echo MUL-12\n```\nMUL-12 done"
	if err := sendTerminalReplySynchronouslyForTest(t.Context(), o, referenceLinkReply(content)); err != nil {
		t.Fatal(err)
	}
	if len(*requests) != 2 {
		t.Fatalf("requests = %d, want 2 parts", len(*requests))
	}
	text, _ := (*requests)[1].body["text"].(string)
	want := "echo MUL-12</code></pre>\n<a href=\"" + page + "\">MUL-12</a> done"
	if !strings.HasPrefix(text, `<pre><code class="language-sh">echo one`) || !strings.HasSuffix(text, want) {
		t.Errorf("part 2 = %q, want a reopened code block ending in %q", text, want)
	}
}
