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

func (r sentRequest) previewHidden() bool {
	options, _ := r.body["link_preview_options"].(map[string]any)
	return options["is_disabled"] == true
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
		hidePreview         bool
		workspaceReads      int
	}{
		{"mention link", "Filed [MUL-12](mention://issue/" + referenceIssueID + ").",
			`Filed <a href="` + issuePage + referenceIssueID + `">MUL-12</a>.`, true, 1},
		{"bare identifier", "MUL-12 is done, UTF-8 is not an issue",
			`<a href="` + issuePage + `MUL-12">MUL-12</a> is done, UTF-8 is not an issue`, true, 1},
		{"code stays as written", "run `multica issue get MUL-12`",
			"run <code>multica issue get MUL-12</code>", false, 0},
		{"a link of the agent's own keeps its preview", "MUL-12: https://example.com/a",
			`<a href="` + issuePage + `MUL-12">MUL-12</a>: https://example.com/a`, false, 1},
		{"no reference", "see [docs](https://example.com)",
			`see <a href="https://example.com">docs</a>`, false, 0},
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
			if sent.previewHidden() != tc.hidePreview {
				t.Errorf("preview hidden = %v, want %v", sent.previewHidden(), tc.hidePreview)
			}
			if q.workspaceReads != tc.workspaceReads {
				t.Errorf("workspace reads = %d, want %d", q.workspaceReads, tc.workspaceReads)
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
