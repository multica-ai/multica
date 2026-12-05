package handler

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/multica-ai/multica/server/internal/collab"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
	"github.com/multica-ai/multica/server/internal/testutil"
)

const docMax = fieldlimit.DocContentMaxChars

func wantDocContentTooLong(t *testing.T, resp *testutil.Response, actual int) {
	t.Helper()
	body := resp.Want(http.StatusRequestEntityTooLarge).Map()
	if body["code"] != "field_too_long" || body["field"] != "content" || body["max_chars"] != float64(docMax) {
		t.Fatalf("too-long response = %v", body)
	}
	if actual > 0 && body["actual_chars"] != float64(actual) {
		t.Fatalf("actual_chars = %v, want %d", body["actual_chars"], actual)
	}
}

func patchDoc(t *testing.T, id string, body map[string]any) *testutil.Response {
	t.Helper()
	return testutil.Call(t, testHandler.UpdateDoc, withURLParam(newRequest("PATCH", "/api/docs/"+id, body), "id", id))
}

func editDoc(t *testing.T, id string, edits ...collab.TextEdit) *testutil.Response {
	t.Helper()
	return testutil.Call(t, testHandler.EditDoc, withURLParam(newRequest("POST", "/api/docs/"+id+"/edits", map[string]any{"edits": edits}), "id", id))
}

func docRevision(t *testing.T, id string) int64 {
	t.Helper()
	var doc DocResponse
	testutil.Call(t, testHandler.GetDoc, withURLParam(newRequest("GET", "/api/docs/"+id, nil), "id", id)).Want(http.StatusOK).JSON(&doc)
	return doc.Revision
}

func TestDocContentLimit(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	create := func(content string) *testutil.Response {
		return testutil.Call(t, testHandler.CreateDoc, newRequest("POST", "/api/docs", map[string]any{"title": "Long", "content": content}))
	}
	wantDocContentTooLong(t, create(strings.Repeat("界", docMax+1)), docMax+1)

	doc := createDocForTest(t)
	wantDocContentTooLong(t, patchDoc(t, doc.ID, map[string]any{"base_revision": 1, "content": strings.Repeat("x", docMax+1)}), docMax+1)
	// Counted in characters: CJK text at the limit is 192 KiB and still fits.
	patchDoc(t, doc.ID, map[string]any{"base_revision": 1, "content": "Status: draft " + strings.Repeat("界", docMax-14)}).Want(http.StatusOK)

	wantDocContentTooLong(t, editDoc(t, doc.ID, collab.TextEdit{OldText: "draft", NewText: "ready!"}), docMax+1)
	// A replace_all that would build a huge string is refused before it does.
	wantDocContentTooLong(t, editDoc(t, doc.ID, collab.TextEdit{OldText: "界", NewText: strings.Repeat("x", 64), ReplaceAll: true}), 0)
	editDoc(t, doc.ID, collab.TextEdit{OldText: "draft", NewText: "ready"}).Want(http.StatusOK)

	// Restoring a version over the limit would make the doc longer.
	dbfx.Exec(t, `UPDATE doc_version SET content = $1 WHERE doc_id = $2 AND number = 1`, strings.Repeat("v", docMax+1), doc.ID)
	wantDocContentTooLong(t, patchDoc(t, doc.ID, map[string]any{"base_revision": docRevision(t, doc.ID), "action": "restore", "action_ref": 1}), docMax+1)

	// 413 is what ends a live session the service cannot store.
	wantDocContentTooLong(t, testutil.Call(t, testHandler.StoreCollabDoc, withURLParam(newRequest("POST", "/internal/collab/docs/"+doc.ID+"/store", map[string]any{
		"base_revision": docRevision(t, doc.ID), "content": strings.Repeat("y", docMax+1), "ystate": "AQID",
		"contributors": []DocContributor{{Type: "member", ID: testUserID}},
	}), "id", doc.ID)), docMax+1)
}

// With live editing on, the session decides whether merged or edited text
// fits, and its refusal comes back as the same 413.
func TestLiveDocWriteRefusedByTheSessionIsTooLong(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	doc := createDocForTest(t)
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		_, _ = w.Write([]byte(`{"error":"content_too_large","status":"too_large","revision":1}`))
	}))
	defer service.Close()
	useCollab(t, service.URL)

	wantDocContentTooLong(t, editDoc(t, doc.ID, collab.TextEdit{OldText: "Original", NewText: "Edited"}), 0)
	wantDocContentTooLong(t, patchDoc(t, doc.ID, map[string]any{"base_revision": 1, "content": "Edited"}), 0)
}

// A doc saved longer than the limit before it existed never goes through the
// collaboration service: no live session, and its writes go straight to the
// database. It can be cut down but not grown, and once it is under the limit
// it is edited live again.
func TestOversizedDocFromBeforeTheLimitBypassesCollab(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	doc := createDocForTest(t)
	stored := "MARK" + strings.Repeat("a", docMax+96)
	dbfx.Exec(t, `UPDATE doc SET content = $1 WHERE id = $2`, stored, doc.ID)

	var mu sync.Mutex
	var calls []string
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.URL.Path)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"status":"ok","revision":1,"content":"","title":"","merged":false,"loaded":false}`))
	}))
	defer service.Close()
	useCollab(t, service.URL)
	sessionCalls := func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), calls...)
	}

	ticket := testutil.Call(t, testHandler.CreateDocCollabTicket, withURLParam(newRequest("POST", "/api/docs/"+doc.ID+"/collab-ticket", map[string]any{"state": true}), "id", doc.ID))
	if body := ticket.Want(http.StatusConflict).Map(); body["code"] != docTooLargeForLiveCode {
		t.Fatalf("ticket response = %v", body)
	}
	wantDocContentTooLong(t, testutil.Call(t, testHandler.GetCollabDoc, withURLParam(newRequest("GET", "/internal/collab/docs/"+doc.ID, nil), "id", doc.ID)), docMax+100)
	testutil.Call(t, testHandler.GetDoc, withURLParam(newRequest("GET", "/api/docs/"+doc.ID+"?flush=true", nil), "id", doc.ID)).Want(http.StatusOK)

	wantDocContentTooLong(t, patchDoc(t, doc.ID, map[string]any{"base_revision": 1, "content": stored + "b"}), docMax+101)
	var updated DocWriteResponse
	patchDoc(t, doc.ID, map[string]any{"base_revision": 1, "content": "MARK" + strings.Repeat("a", docMax+46)}).Want(http.StatusOK).JSON(&updated)
	if updated.Revision != 2 {
		t.Fatalf("a shorter write must land directly: revision %d", updated.Revision)
	}
	// Written directly, so a stale base is refused instead of merged.
	testutil.Call(t, testHandler.UpdateDoc, withURLParam(newRequest("PATCH", "/api/docs/"+doc.ID, map[string]any{"base_revision": 1, "content": "MARK"}), "id", doc.ID)).Want(http.StatusConflict)

	wantDocContentTooLong(t, editDoc(t, doc.ID, collab.TextEdit{OldText: "MARK", NewText: "MARKX"}), docMax+51)
	editDoc(t, doc.ID, collab.TextEdit{OldText: "MARK", NewText: "M"}).Want(http.StatusOK)
	if got := sessionCalls(); len(got) != 0 {
		t.Fatalf("a doc over the limit must not reach the service: %v", got)
	}

	// Cut under the limit: live editing again.
	patchDoc(t, doc.ID, map[string]any{"base_revision": docRevision(t, doc.ID), "content": "M" + strings.Repeat("a", docMax-1)}).Want(http.StatusOK)
	var resp DocCollabTicketResponse
	testutil.Call(t, testHandler.CreateDocCollabTicket, withURLParam(newRequest("POST", "/api/docs/"+doc.ID+"/collab-ticket", nil), "id", doc.ID)).Want(http.StatusOK).JSON(&resp)
	if !resp.Enabled {
		t.Fatalf("a doc under the limit must get a ticket: %+v", resp)
	}
	editDoc(t, doc.ID, collab.TextEdit{OldText: "M", NewText: "Mark"}).Want(http.StatusOK)
	if got := sessionCalls(); len(got) != 1 || got[0] != "/internal/documents/doc:"+doc.ID+"/edit" {
		t.Fatalf("a doc under the limit must be edited through the service: %v", got)
	}
}

// A writer still on a revision from before the doc was cut under the limit
// would hand the service that long revision as its merge base. It is sent
// back to rebase on the current doc instead, and nothing reaches the service.
func TestDocWriteBasedOnARevisionOverTheLimitIsAConflict(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	doc := createDocForTest(t)
	patchDoc(t, doc.ID, map[string]any{"base_revision": 1, "content": "# First\n\nCut down"}).Want(http.StatusOK)
	dbfx.Exec(t, `UPDATE doc_revision SET content = $1 WHERE doc_id = $2 AND revision = 1`, strings.Repeat("<p>x</p>", docMax/8+1), doc.ID)

	var mu sync.Mutex
	var calls []string
	service := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.URL.Path)
		mu.Unlock()
		_, _ = w.Write([]byte(`{"status":"ok","revision":2}`))
	}))
	defer service.Close()
	useCollab(t, service.URL)

	body := patchDoc(t, doc.ID, map[string]any{"base_revision": 1, "content": "# First\n\nMine"}).Want(http.StatusConflict).Map()
	if body["code"] != "revision_conflict" || body["actual_revision"] != float64(2) {
		t.Fatalf("conflict response = %v", body)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 0 {
		t.Fatalf("a merge base over the limit must not reach the service: %v", calls)
	}
}

// A doc from before the limit may be rewritten at the same length, even when
// the new characters take more bytes.
func TestOversizedDocKeepsItsLengthInWiderCharacters(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	doc := createDocForTest(t)
	const stored = 100_000
	dbfx.Exec(t, `UPDATE doc SET content = $1 WHERE id = $2`, strings.Repeat("a", stored), doc.ID)
	var updated DocWriteResponse
	editDoc(t, doc.ID, collab.TextEdit{OldText: "a", NewText: "🙂", ReplaceAll: true}).Want(http.StatusOK).JSON(&updated)
	if updated.Content != strings.Repeat("🙂", stored) {
		t.Fatalf("same-length rewrite not applied: %d bytes", len(updated.Content))
	}
	// Growing it by one character is still refused.
	wantDocContentTooLong(t, patchDoc(t, doc.ID, map[string]any{"base_revision": updated.Revision, "content": updated.Content + "🙂"}), stored+1)
}
