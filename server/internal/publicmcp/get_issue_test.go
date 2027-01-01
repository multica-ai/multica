package publicmcp

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// issueFixture is an issue with its discussion, served the way the comment
// API serves it: thread summaries oldest first, and a thread as its root plus
// the newest tail replies below a cursor, with the cursor in headers.
type issueFixture struct {
	description string
	pinned      []map[string]any
	threads     []map[string]any // thread roots, oldest first
	thread      []map[string]any // root, then replies oldest first
	rootCap     int              // thread summaries per backend window; 0 for all
	source      map[string]any   // a large issue field, when set
	rootReads   []int
	tails       []int // tail of every thread read, in order
}

func commentID(n int) string {
	return fmt.Sprintf("00000000-0000-4000-8000-%012d", n)
}

func fixtureComment(n int, parent any, content string) map[string]any {
	return map[string]any{
		"id":          commentID(n),
		"issue_id":    "iss-1",
		"author_type": "member",
		"author_id":   "user-1",
		"content":     content,
		"type":        "comment",
		"parent_id":   parent,
		"created_at":  "2026-12-16T13:30:12Z",
		"updated_at":  "2026-12-16T13:30:12Z",
		"revision":    3,
		"reactions":   []any{},
		"attachments": []any{},
	}
}

func (f *issueFixture) service(t *testing.T) *Service {
	t.Helper()
	r := chi.NewRouter()
	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
	r.Get("/api/workspaces", func(w http.ResponseWriter, req *http.Request) {
		writeJSON(w, []map[string]any{{"id": "ws-1", "name": "Acme", "slug": "acme"}})
	})
	r.Get("/api/issues/{id}", func(w http.ResponseWriter, req *http.Request) {
		issue := map[string]any{
			"id":                   "iss-1",
			"identifier":           "ACM-42",
			"title":                "Long discussion",
			"status":               "in_progress",
			"revision":             9,
			"description":          f.description,
			"description_revision": 4,
		}
		if f.source != nil {
			issue["source_context"] = f.source
		}
		if req.URL.Query().Get("include") == "pinned_comments" {
			issue["pinned_comments"] = nonNilSlice(f.pinned)
		}
		writeJSON(w, issue)
	})
	r.Get("/api/issues/{id}/comments", func(w http.ResponseWriter, req *http.Request) {
		q := req.URL.Query()
		if q.Get("roots_only") == "true" {
			limit := f.rootCap
			requested, _ := strconv.Atoi(q.Get("root_limit"))
			if requested > 0 && (limit == 0 || requested < limit) {
				limit = requested
			}
			rows := f.window(w, q, f.threads, limit)
			f.rootReads = append(f.rootReads, len(rows))
			if requested > 0 {
				rows = slices.Clone(rows)
				for i, row := range rows {
					rows[i] = maps.Clone(row)
					rows[i]["root_cursor_at"] = "at-" + stringVal(row["id"])
				}
			}
			writeJSON(w, nonNilSlice(rows))
			return
		}
		if q.Get("thread") != commentID(0) {
			http.Error(w, `{"error":"thread anchor not found in this issue"}`, http.StatusNotFound)
			return
		}
		tail, _ := strconv.Atoi(q.Get("tail"))
		f.tails = append(f.tails, tail)
		replies := f.window(w, q, f.thread[1:], tail)
		writeJSON(w, append([]map[string]any{f.thread[0]}, replies...))
	})
	r.Get("/api/issues/{id}/comments/{commentId}", func(w http.ResponseWriter, req *http.Request) {
		want := chi.URLParam(req, "commentId")
		for _, list := range [][]map[string]any{f.pinned, f.threads, f.thread} {
			for _, c := range list {
				if c["id"] == want {
					writeJSON(w, c)
					return
				}
			}
		}
		http.Error(w, `{"error":"comment not found"}`, http.StatusNotFound)
	})
	return New(Config{Backend: r})
}

// window serves the newest limit comments below the request's cursor, with
// the cursor of the rest in headers. The fake cursor names the oldest
// comment returned.
func (f *issueFixture) window(w http.ResponseWriter, q url.Values, comments []map[string]any, limit int) []map[string]any {
	if beforeID := q.Get("before_id"); beforeID != "" {
		if q.Get("before") != "at-"+beforeID {
			panic(fmt.Sprintf("before = %q, want the cursor issued with before_id %s", q.Get("before"), beforeID))
		}
		for i, c := range comments {
			if c["id"] == beforeID {
				comments = comments[:i]
				break
			}
		}
	}
	if limit > 0 && len(comments) > limit {
		comments = comments[len(comments)-limit:]
		oldest := stringVal(comments[0]["id"])
		w.Header().Set(headerNextBefore, "at-"+oldest)
		w.Header().Set(headerNextBeforeID, oldest)
	}
	return comments
}

// callGetIssue returns the decoded result, the size of the tool result text,
// and whether the call failed.
func callGetIssue(t *testing.T, svc *Service, args map[string]any) (map[string]any, int, bool) {
	t.Helper()
	pat := middleware.PATAuth{UserID: "user-1", Scopes: []string{auth.PATScopeMCPRead}}
	rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": toolGetIssue, "arguments": args},
	})
	var rpc struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rpc); err != nil || len(rpc.Result.Content) == 0 {
		t.Fatalf("bad rpc response: %v (%s)", err, rec.Body.String())
	}
	text := rpc.Result.Content[0].Text
	if rpc.Result.IsError {
		return map[string]any{"error": text}, len(text), true
	}
	if len(text) > maxToolResultBytes {
		t.Fatalf("result is %d bytes, over the %d-byte limit", len(text), maxToolResultBytes)
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(text), &payload); err != nil {
		t.Fatalf("result is not valid JSON (%d bytes): %v", len(text), err)
	}
	return payload, len(text), false
}

func mustGetIssue(t *testing.T, svc *Service, args map[string]any) map[string]any {
	t.Helper()
	payload, _, isErr := callGetIssue(t, svc, args)
	if isErr {
		t.Fatalf("get_issue %v failed: %v", args, payload["error"])
	}
	return payload
}

// readAllPages follows next_cursor from a first call and returns each page.
// Follow-up calls pass only what the tool description asks for: the issue,
// the thread_id, and the cursor.
func readAllPages(t *testing.T, svc *Service, args map[string]any) []map[string]any {
	t.Helper()
	return followCursor(t, svc, args, "next_cursor")
}

func followCursor(t *testing.T, svc *Service, args map[string]any, cursorKey string) []map[string]any {
	t.Helper()
	var pages []map[string]any
	for {
		if len(pages) > 100 {
			t.Fatalf("still paging after 100 pages")
		}
		page := mustGetIssue(t, svc, args)
		pages = append(pages, page)
		next, ok := page[cursorKey].(string)
		if !ok {
			return pages
		}
		follow := map[string]any{"issue": args["issue"], "cursor": next}
		if thread, ok := args["thread_id"]; ok {
			follow["thread_id"] = thread
		}
		args = follow
	}
}

func copyArgs(args map[string]any) map[string]any {
	out := make(map[string]any, len(args)+1)
	for k, v := range args {
		out[k] = v
	}
	return out
}

func listIDs(t *testing.T, page map[string]any, key string) []string {
	t.Helper()
	raw, _ := page[key].([]any)
	ids := make([]string, len(raw))
	for i, c := range raw {
		ids[i] = stringVal(c.(map[string]any)["id"])
	}
	return ids
}

// readText reads content_of from offset 0 to the end and joins the parts.
func readText(t *testing.T, svc *Service, contentOf string, wantRevision int) string {
	t.Helper()
	var b strings.Builder
	args := map[string]any{"issue": "ACM-42", "content_of": contentOf}
	for part := 1; ; part++ {
		if part > 20 {
			t.Fatalf("still reading %s after 20 parts", contentOf)
		}
		payload := mustGetIssue(t, svc, args)
		if intVal(payload["revision"]) != wantRevision {
			t.Fatalf("%s part %d revision = %v, want %d", contentOf, part, payload["revision"], wantRevision)
		}
		b.WriteString(stringVal(payload["content"]))
		next, ok := payload["next_offset"]
		if !ok {
			return b.String()
		}
		args = map[string]any{"issue": "ACM-42", "content_of": contentOf, "offset": next}
		if digest, ok := payload["digest"]; ok {
			args["digest"] = digest
		}
	}
}

// A result that fits comes back exactly as before: no cursor, no cut text.
func TestGetIssueSmallResultUnchanged(t *testing.T) {
	f := &issueFixture{
		description: "Short description.",
		pinned:      []map[string]any{fixtureComment(900, nil, "Decision: ship M1")},
		threads: []map[string]any{
			fixtureComment(1, nil, "first"),
			fixtureComment(2, nil, "second"),
		},
	}
	page := mustGetIssue(t, f.service(t), map[string]any{"issue": "ACM-42"})
	for _, key := range []string{"next_cursor", "pinned_next_cursor", "omitted_issue_fields"} {
		if _, ok := page[key]; ok {
			t.Fatalf("small result has %s: %v", key, page)
		}
	}
	issue := page["issue"].(map[string]any)
	if issue["description"] != "Short description." || issue["description_next_offset"] != nil {
		t.Fatalf("issue = %v, want the whole description", issue)
	}
	if got := listIDs(t, page, "comment_threads"); strings.Join(got, ",") != commentID(1)+","+commentID(2) {
		t.Fatalf("comment_threads = %v, want both threads in order", got)
	}
	if got := listIDs(t, page, "pinned_comments"); len(got) != 1 {
		t.Fatalf("pinned_comments = %v, want the pin", got)
	}
}

func TestGetIssueSelectedFields(t *testing.T) {
	var calls []recordedCall
	var logged db.InsertMCPCallLogParams
	svc := New(Config{
		Backend: newFakeBackend(t, &calls), AppURL: "https://multica.ai",
		OnCallLogged: func(entry db.InsertMCPCallLogParams) { logged = entry },
	})
	page := mustGetIssue(t, svc, map[string]any{
		"issue": "ACM-42", "fields": []string{"identifier", "status"},
	})
	issue := page["issue"].(map[string]any)
	if len(page) != 2 || page["workspace"] != "acme" || len(issue) != 2 || issue["identifier"] != "ACM-42" || issue["status"] != "in_progress" {
		t.Fatalf("want only workspace and selected issue fields, got %v", page)
	}
	var reads int
	for _, call := range calls {
		if call.Path == "/api/workspaces" {
			continue
		}
		reads++
		q, _ := url.ParseQuery(call.Query)
		keys := strings.Split(q.Get("fields"), ",")
		if call.Path != "/api/issues/ACM-42" || q.Has("include") || !slices.Contains(keys, "status") ||
			!slices.Contains(keys, "identifier") || slices.Contains(keys, "pinned_comments") || slices.Contains(keys, "description") {
			t.Fatalf("unexpected backend read %s?%s", call.Path, call.Query)
		}
	}
	if reads != 1 {
		t.Fatalf("got %d backend reads, want one issue read", reads)
	}

	page = mustGetIssue(t, svc, map[string]any{
		"issue": "ACM-42", "fields": []string{"url", "description"}, "include_description": false,
	})
	issue = page["issue"].(map[string]any)
	if len(issue) != 1 || issue["url"] != "https://multica.ai/acme/issues/ACM-42" {
		t.Fatalf("expected just the derived URL, got %v", issue)
	}
	if logged.TargetID != "iss-1" || logged.IssueIdentifier != "ACM-42" {
		t.Fatal("field selection dropped the issue identity from the audit log")
	}
}

func TestGetIssueSelectiveDiscussion(t *testing.T) {
	f := &issueFixture{
		description: strings.Repeat("x", maxToolResultBytes),
		thread:      []map[string]any{fixtureComment(0, nil, "root")},
		pinned:      []map[string]any{fixtureComment(1, nil, "decision")},
	}
	svc := f.service(t)
	page := mustGetIssue(t, svc, map[string]any{
		"issue": "ACM-42", "fields": []string{"description"}, "include_description": false,
	})
	if len(page["issue"].(map[string]any)) != 0 || len(page) != 2 {
		t.Fatal("excluding the only selected field must not restore the full issue")
	}
	page = mustGetIssue(t, svc, map[string]any{
		"issue": "ACM-42", "thread_id": commentID(0), "include_description": false, "include_pinned": false,
	})
	issue := page["issue"].(map[string]any)
	if _, ok := issue["description"]; ok || issue["description_next_offset"] != nil || page["pinned_comments"] != nil ||
		issue["status"] != "in_progress" || !slices.Equal(listIDs(t, page, "comments"), []string{commentID(0)}) {
		t.Fatal("expected the thread without a description, offset or pins")
	}
	page = mustGetIssue(t, svc, map[string]any{
		"issue": "ACM-42", "include_comments": false, "include_pinned": true,
	})
	if page["comment_threads"] != nil || !slices.Equal(listIDs(t, page, "pinned_comments"), []string{commentID(1)}) {
		t.Fatal("expected pins without thread summaries")
	}
}

func TestGetIssueRejectsInvalidSelection(t *testing.T) {
	svc := (&issueFixture{}).service(t)
	for _, args := range []map[string]any{
		{"fields": nil}, {"fields": "title"}, {"fields": []string{}}, {"fields": []any{"id", 1}},
		{"fields": []string{" "}}, {"fields": []string{"status,pinned_comments"}}, {"fields": []string{"pinned_comments"}},
		{"include_description": "false"}, {"include_pinned": 1},
	} {
		args["issue"] = "ACM-42"
		if _, _, isErr := callGetIssue(t, svc, args); !isErr {
			t.Errorf("expected a tool error for %v", args)
		}
	}
}

// A result that fills the limit exactly, with no comments, must not grow.
func TestGetIssueFullResultWithoutCommentsUnchanged(t *testing.T) {
	f := &issueFixture{}
	_, size, _ := callGetIssue(t, f.service(t), map[string]any{"issue": "ACM-42"})
	f.description = strings.Repeat("a", maxToolResultBytes-size)

	page, size, _ := callGetIssue(t, f.service(t), map[string]any{"issue": "ACM-42"})
	if size != maxToolResultBytes {
		t.Fatalf("result is %d bytes, want exactly %d", size, maxToolResultBytes)
	}
	if issue := page["issue"].(map[string]any); issue["description"] != f.description {
		t.Fatalf("a description filling the limit exactly was cut")
	}
}

// Many threads come back newest first across pages; every page is valid JSON
// within the limit, the first carries the issue, and each thread appears once.
func TestGetIssuePagesThreadSummaries(t *testing.T) {
	f := &issueFixture{description: "What is going on?", rootCap: 120}
	var want []string
	for i := 1; i <= 300; i++ {
		f.threads = append(f.threads, fixtureComment(i, nil, strings.Repeat("讨论 ", 60)))
		want = append(want, commentID(i))
	}
	pages := readAllPages(t, f.service(t), map[string]any{"issue": "ACM-42"})
	if len(pages) < 3 {
		t.Fatalf("got %d pages, want 300 threads split across several", len(pages))
	}
	first := pages[0]
	if issue := first["issue"].(map[string]any); issue["title"] != "Long discussion" || issue["status"] != "in_progress" || issue["description"] != "What is going on?" {
		t.Fatalf("first page issue = %v, want the whole issue", issue)
	}
	if _, ok := first["pinned_comments"]; !ok {
		t.Fatalf("first page has no pinned_comments")
	}
	if ids := listIDs(t, first, "comment_threads"); ids[len(ids)-1] != commentID(300) {
		t.Fatalf("first page ends with %s, want the newest thread", ids[len(ids)-1])
	}
	var got []string
	for i := len(pages) - 1; i >= 0; i-- {
		got = append(got, listIDs(t, pages[i], "comment_threads")...)
		if i > 0 {
			if _, ok := pages[i]["pinned_comments"]; ok {
				t.Fatalf("page %d repeats pinned_comments", i+1)
			}
			if issue := pages[i]["issue"].(map[string]any); issue["description"] != nil || issue["identifier"] != "ACM-42" {
				t.Fatalf("page %d issue = %v, want only its identity", i+1, issue)
			}
		}
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("pages joined to %d threads, want all 300 once and in order", len(got))
	}
}

// An expanded thread keeps its question on the first page and pages through
// every reply once, across backend windows and size cuts alike.
func TestGetIssuePagesThreadReplies(t *testing.T) {
	f := &issueFixture{thread: []map[string]any{fixtureComment(0, nil, "Why does the build fail?")}}
	var want []string
	for i := 1; i <= 120; i++ {
		f.thread = append(f.thread, fixtureComment(i, commentID(0), strings.Repeat("log line\n", 300+i)))
		want = append(want, commentID(i))
	}
	pages := readAllPages(t, f.service(t), map[string]any{
		"issue": "ACM-42", "thread_id": commentID(0), "comment_limit": 50,
	})
	for i, tail := range f.tails {
		if tail != 50 {
			t.Fatalf("thread read %d used tail %d, want the first call's comment_limit 50 throughout", i+1, tail)
		}
	}
	firstIDs := listIDs(t, pages[0], "comments")
	if firstIDs[0] != commentID(0) {
		t.Fatalf("first page starts with %s, want the thread root", firstIDs[0])
	}
	if firstIDs[len(firstIDs)-1] != commentID(120) {
		t.Fatalf("first page ends with %s, want the newest reply", firstIDs[len(firstIDs)-1])
	}
	var got []string
	for i := len(pages) - 1; i >= 0; i-- {
		ids := listIDs(t, pages[i], "comments")
		if i == 0 {
			ids = ids[1:]
		}
		for _, id := range ids {
			if id == commentID(0) {
				t.Fatalf("page %d repeats the thread root", i+1)
			}
		}
		got = append(got, ids...)
		if pages[i]["thread_id"] != commentID(0) {
			t.Fatalf("page %d thread_id = %v", i+1, pages[i]["thread_id"])
		}
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("pages joined to %d replies, want all 120 once and in order", len(got))
	}
}

// A short question with one huge reply shows the question, the reply's ID and
// its start; the rest of the reply reads back exactly through content_of.
func TestGetIssueLongReplyReadsInParts(t *testing.T) {
	reply := strings.Repeat("panic: \"boom\" at 🚀 <a&b>\n", 9000)
	f := &issueFixture{thread: []map[string]any{
		fixtureComment(0, nil, "Short question?"),
		fixtureComment(1, commentID(0), reply),
	}}
	svc := f.service(t)
	page := mustGetIssue(t, svc, map[string]any{"issue": "ACM-42", "thread_id": commentID(0)})
	comments := page["comments"].([]any)
	if len(comments) != 2 {
		t.Fatalf("got %d comments, want the root and the cut reply", len(comments))
	}
	root, cut := comments[0].(map[string]any), comments[1].(map[string]any)
	if root["content"] != "Short question?" || root["content_next_offset"] != nil {
		t.Fatalf("root = %v, want the whole question", root)
	}
	start := stringVal(cut["content"])
	if cut["id"] != commentID(1) || start == "" || !strings.HasPrefix(reply, start) || intVal(cut["content_next_offset"]) != len(start) {
		t.Fatalf("reply = id %v, %d bytes, next offset %v; want its start and where it stops", cut["id"], len(start), cut["content_next_offset"])
	}
	if _, ok := page["next_cursor"]; ok {
		t.Fatalf("next_cursor set though no older reply is left")
	}
	if got := readText(t, svc, commentID(1), 3); got != reply {
		t.Fatalf("reply read back as %d bytes, want %d", len(got), len(reply))
	}
}

// A long description and long pins are cut to previews that keep the issue
// fields; the comments still get room, and each text reads back whole.
func TestGetIssueLongDescriptionAndPins(t *testing.T) {
	desc := strings.Repeat("Spec paragraph with \"quotes\" and 中文.\n", 3000)
	pin := strings.Repeat("Decision log. ", 2300)
	f := &issueFixture{
		description: desc,
		pinned: []map[string]any{
			fixtureComment(900, nil, pin),
			fixtureComment(901, nil, pin),
		},
		threads: []map[string]any{fixtureComment(1, nil, "status?"), fixtureComment(2, nil, "done")},
	}
	svc := f.service(t)
	page := mustGetIssue(t, svc, map[string]any{"issue": "ACM-42"})
	issue := page["issue"].(map[string]any)
	if issue["title"] != "Long discussion" || issue["status"] != "in_progress" || intVal(issue["revision"]) != 9 {
		t.Fatalf("issue fields lost: %v", issue)
	}
	gotDesc := stringVal(issue["description"])
	if !strings.HasPrefix(desc, gotDesc) || intVal(issue["description_next_offset"]) != len(gotDesc) || len(gotDesc) < issueDescriptionPreviewBytes {
		t.Fatalf("description = %d bytes, next offset %v; want a preview grown into the free room", len(gotDesc), issue["description_next_offset"])
	}
	for _, raw := range page["pinned_comments"].([]any) {
		p := raw.(map[string]any)
		if got := stringVal(p["content"]); !strings.HasPrefix(pin, got) || intVal(p["content_next_offset"]) != len(got) {
			t.Fatalf("pin %v = %d bytes, want a preview with its next offset", p["id"], len(got))
		}
	}
	if got := listIDs(t, page, "comment_threads"); len(got) != 2 {
		t.Fatalf("comment_threads = %v, want both threads beside the previews", got)
	}
	if got := readText(t, svc, "description", 4); got != desc {
		t.Fatalf("description read back as %d bytes, want %d", len(got), len(desc))
	}
	if got := readText(t, svc, commentID(901), 3); got != pin {
		t.Fatalf("pin read back as %d bytes, want %d", len(got), len(pin))
	}
}

func TestGetIssueWithoutCommentsCutsLongDescription(t *testing.T) {
	f := &issueFixture{description: strings.Repeat("x", 3*maxToolResultBytes)}
	page := mustGetIssue(t, f.service(t), map[string]any{"issue": "ACM-42", "include_comments": false})
	issue := page["issue"].(map[string]any)
	if n := intVal(issue["description_next_offset"]); n < maxToolResultBytes/2 || n != len(stringVal(issue["description"])) {
		t.Fatalf("description cut at %d, want most of the result filled", n)
	}
	if _, ok := page["comment_threads"]; ok {
		t.Fatalf("include_comments=false returned comments")
	}
}

func TestGetIssueRejectsBadCursors(t *testing.T) {
	f := &issueFixture{
		threads: []map[string]any{fixtureComment(1, nil, "a")},
		thread:  []map[string]any{fixtureComment(0, nil, "root")},
	}
	svc := f.service(t)
	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{"not a cursor", map[string]any{"cursor": "%%%"}, "not a next_cursor"},
		{"other thread", map[string]any{"cursor": issueCursor{Thread: commentID(0)}.encode()}, "different thread_id"},
		{"without comments", map[string]any{"cursor": issueCursor{}.encode(), "include_comments": false}, "include_comments=false"},
		{"without pins", map[string]any{"cursor": issueCursor{Pinned: true}.encode(), "include_pinned": false}, "include_pinned=true"},
		{"comment gone", map[string]any{"cursor": issueCursor{After: commentID(77)}.encode()}, "no longer exists"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := copyArgs(tc.args)
			args["issue"] = "ACM-42"
			payload, _, isErr := callGetIssue(t, svc, args)
			if !isErr || !strings.Contains(stringVal(payload["error"]), tc.want) {
				t.Fatalf("got %v, want an error mentioning %q", payload, tc.want)
			}
		})
	}
}

// The Markdown resource is sized on its own: it lists every short thread even
// when the same discussion as JSON would need several get_issue pages.
func TestIssueResourceListsEveryThread(t *testing.T) {
	f := &issueFixture{}
	for i := 1; i <= 400; i++ {
		f.threads = append(f.threads, fixtureComment(i, nil, "OK"))
	}
	svc := f.service(t)
	if pages := readAllPages(t, svc, map[string]any{"issue": "ACM-42"}); len(pages) < 2 {
		t.Fatalf("fixture fits one get_issue page; make it larger")
	}
	markdown, err := svc.readIssueResourceMarkdown(t.Context(), &callContext{pat: middleware.PATAuth{UserID: "user-1"}}, workspaceSummary{ID: "ws-1", Slug: "acme"}, "ACM-42")
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{commentID(1), commentID(400)} {
		if !strings.Contains(markdown, id) {
			t.Fatalf("resource Markdown (%d bytes) is missing thread %s", len(markdown), id)
		}
	}
}

// Replies that all fit move from one backend window to the next through the
// backend cursor, without repeating the root.
func TestGetIssueFollowsBackendWindows(t *testing.T) {
	f := &issueFixture{thread: []map[string]any{fixtureComment(0, nil, "root")}}
	for i := 1; i <= 30; i++ {
		f.thread = append(f.thread, fixtureComment(i, commentID(0), "ok"))
	}
	pages := readAllPages(t, f.service(t), map[string]any{
		"issue": "ACM-42", "thread_id": commentID(0), "comment_limit": 10,
	})
	if len(pages) != 3 {
		t.Fatalf("got %d pages, want 3 windows of 10 replies", len(pages))
	}
	for i, want := range []int{11, 10, 10} {
		if got := len(listIDs(t, pages[i], "comments")); got != want {
			t.Fatalf("page %d has %d comments, want %d", i+1, got, want)
		}
	}
	if ids := listIDs(t, pages[2], "comments"); ids[0] != commentID(1) {
		t.Fatalf("last page starts with %s, want the oldest reply", ids[0])
	}
}

// Two replies too large for one result each take a page of their own, cut,
// and the second page continues right below the first.
func TestGetIssueCutRepliesPageInOrder(t *testing.T) {
	big := strings.Repeat("z", 2*maxToolResultBytes)
	f := &issueFixture{thread: []map[string]any{
		fixtureComment(0, nil, "root"),
		fixtureComment(1, commentID(0), big),
		fixtureComment(2, commentID(0), big),
	}}
	pages := readAllPages(t, f.service(t), map[string]any{"issue": "ACM-42", "thread_id": commentID(0)})
	if len(pages) != 2 {
		t.Fatalf("got %d pages, want one per reply", len(pages))
	}
	for i, want := range [][]string{{commentID(0), commentID(2)}, {commentID(1)}} {
		got := listIDs(t, pages[i], "comments")
		if strings.Join(got, ",") != strings.Join(want, ",") {
			t.Fatalf("page %d = %v, want %v", i+1, got, want)
		}
		comments := pages[i]["comments"].([]any)
		cut := comments[len(comments)-1].(map[string]any)
		if n := intVal(cut["content_next_offset"]); n == 0 || n != len(stringVal(cut["content"])) {
			t.Fatalf("page %d reply cut at %v, want its start and where it stops", i+1, cut["content_next_offset"])
		}
	}
}

// Many pinned comments page through pinned_next_cursor; the first page still
// carries the issue and the latest threads beside the newest pins.
func TestGetIssuePagesManyPins(t *testing.T) {
	f := &issueFixture{threads: []map[string]any{fixtureComment(1, nil, "latest status")}}
	var want []string
	for i := 0; i < 150; i++ {
		f.pinned = append(f.pinned, fixtureComment(1000+i, nil, strings.Repeat("Decision. ", 80)))
		want = append(want, commentID(1000+i))
	}
	svc := f.service(t)
	pages := followCursor(t, svc, map[string]any{"issue": "ACM-42"}, "pinned_next_cursor")
	first := pages[0]
	if issue := first["issue"].(map[string]any); issue["title"] != "Long discussion" || issue["status"] != "in_progress" {
		t.Fatalf("first page issue = %v, want its fields", issue)
	}
	if got := listIDs(t, first, "comment_threads"); len(got) != 1 {
		t.Fatalf("first page comment_threads = %v, want the latest thread beside the pins", got)
	}
	var got []string
	for i := len(pages) - 1; i >= 0; i-- {
		got = append(got, listIDs(t, pages[i], "pinned_comments")...)
		if i > 0 {
			if _, ok := pages[i]["comment_threads"]; ok {
				t.Fatalf("pin page %d carries comment threads", i+1)
			}
		}
	}
	if len(pages) < 2 || strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("%d pin pages joined to %d pins, want all 150 once and in order", len(pages), len(got))
	}
}

// A large issue field is left out by name rather than breaking the result,
// with or without comments, and reads back through content_of.
func TestGetIssueLeavesOutLargeFields(t *testing.T) {
	source := map[string]any{"kind": "chat", "snapshot": strings.Repeat("transcript line\n", 4500)}
	f := &issueFixture{source: source, threads: []map[string]any{fixtureComment(1, nil, "status?")}}
	svc := f.service(t)
	for _, args := range []map[string]any{
		{"issue": "ACM-42"},
		{"issue": "ACM-42", "include_comments": false},
	} {
		page := mustGetIssue(t, svc, args)
		issue := page["issue"].(map[string]any)
		if _, ok := issue["source_context"]; ok || issue["status"] != "in_progress" {
			t.Fatalf("%v: issue = %d fields with source_context %v, want it left out and the rest kept", args, len(issue), ok)
		}
		if omitted, _ := page["omitted_issue_fields"].([]any); len(omitted) != 1 || omitted[0] != "source_context" {
			t.Fatalf("%v: omitted_issue_fields = %v, want source_context", args, page["omitted_issue_fields"])
		}
	}
	want, err := marshalToolJSON(source)
	if err != nil {
		t.Fatal(err)
	}
	if got := readText(t, svc, "source_context", 9); got != string(want) {
		t.Fatalf("source_context read back as %d bytes, want %d", len(got), len(want))
	}
}

// A field can change while the issue revision stays the same, so a later part
// must name the field's digest, and a changed field fails rather than join
// two versions.
func TestGetIssueFieldReadRejectsChangedField(t *testing.T) {
	f := &issueFixture{source: map[string]any{"title": "Source v1", "snapshot": strings.Repeat("line\n", 30_000)}}
	svc := f.service(t)
	first := mustGetIssue(t, svc, map[string]any{"issue": "ACM-42", "content_of": "source_context"})
	digest, _ := first["digest"].(string)
	next, ok := first["next_offset"]
	if digest == "" || !ok {
		t.Fatalf("first part = digest %q, next_offset %v; want both", digest, next)
	}

	cases := []struct {
		name string
		args map[string]any
		want string
	}{
		{"without digest", map[string]any{"offset": next}, "needs the digest"},
		{"field changed", map[string]any{"offset": next, "digest": digest}, "read it again from offset 0"},
	}
	f.source["title"] = "Source v2"
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args := copyArgs(tc.args)
			args["issue"], args["content_of"] = "ACM-42", "source_context"
			payload, _, isErr := callGetIssue(t, svc, args)
			if !isErr || !strings.Contains(stringVal(payload["error"]), tc.want) {
				t.Fatalf("got %v, want an error mentioning %q", payload, tc.want)
			}
		})
	}
	if got := mustGetIssue(t, svc, map[string]any{"issue": "ACM-42", "content_of": "source_context"})["digest"]; got == digest {
		t.Fatalf("digest %v did not change with the field", got)
	}
}

func TestGetIssueBoundsSummaryReadsAcrossByteCuts(t *testing.T) {
	f := &issueFixture{}
	var want []string
	for i := 1; i <= 400; i++ {
		f.threads = append(f.threads, fixtureComment(i, nil, strings.Repeat("x", 200)))
		want = append(want, commentID(i))
	}
	svc := f.service(t)
	pages := readAllPages(t, svc, map[string]any{"issue": "ACM-42"})
	var got []string
	for i := len(pages) - 1; i >= 0; i-- {
		got = append(got, listIDs(t, pages[i], "comment_threads")...)
		for _, v := range pages[i]["comment_threads"].([]any) {
			if _, ok := v.(map[string]any)["root_cursor_at"]; ok {
				t.Fatal("backend cursor metadata reached the tool result")
			}
		}
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatal("missing, repeated or reordered summaries")
	}
	if len(f.rootReads) != len(pages) {
		t.Fatalf("%d reads for %d pages", len(f.rootReads), len(pages))
	}
	for _, n := range f.rootReads {
		if n > 128 {
			t.Fatalf("read %d roots for one page", n)
		}
	}
	// A byte cut inside a window must seek from the last item returned, not
	// re-read that window and skip its newer items in memory.
	next, err := decodeIssueCursor(stringVal(pages[0]["next_cursor"]), "")
	ids := listIDs(t, pages[0], "comment_threads")
	if err != nil || next == nil || next.BeforeID != ids[0] || next.Before != "at-"+ids[0] || next.After != "" {
		t.Fatalf("next cursor = %+v, err = %v", next, err)
	}

	// A cursor issued before bounded reads may point outside the first window.
	old := issueCursor{After: commentID(30)}.encode()
	page := mustGetIssue(t, svc, map[string]any{"issue": "ACM-42", "cursor": old})
	if ids := listIDs(t, page, "comment_threads"); len(ids) != 29 || ids[28] != commentID(29) {
		t.Fatalf("old cursor returned %v", ids)
	}
}
