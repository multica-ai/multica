package publicmcp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func callBoundedTool(t *testing.T, backend http.Handler, name string, args map[string]any) map[string]any {
	t.Helper()
	svc := New(Config{Backend: backend, AppURL: "https://multica.ai"})
	pat := middleware.PATAuth{UserID: "user-1", Scopes: []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}}
	rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params":  map[string]any{"name": name, "arguments": args},
	})

	// The budget applies to the decoded text block, before JSON-RPC escaping.
	var rpc struct {
		Result struct {
			Content []struct{ Type, Text string }
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rpc); err != nil {
		t.Fatal(err)
	}
	if len(rpc.Result.Content) != 1 || rpc.Result.Content[0].Type != "text" {
		t.Fatal("expected a single text block")
	}
	text := rpc.Result.Content[0].Text
	if len(text) > 60_000 || !utf8.ValidString(text) || !json.Valid([]byte(text)) {
		t.Fatalf("%s returned invalid or oversized JSON (%d bytes)", name, len(text))
	}
	payload, isErr := decodeToolPayload(t, rec)
	if isErr {
		t.Fatalf("%s unexpectedly returned an error", name)
	}
	return payload
}

func checkPartialResult(t *testing.T, payload map[string]any, field string) {
	t.Helper()
	fields, _ := payload["truncated_fields"].([]any)
	hint := strings.TrimSpace(stringVal(payload["continuation"]))
	if payload["truncated"] != true || !slices.Contains(fields, any(field)) || hint == "" {
		t.Fatalf("expected a partial result with continuation and %q in truncated_fields", field)
	}
}

func TestGetIssueOversizedThread(t *testing.T) {
	const rootID = "22222222-2222-4222-8222-222222222222"
	for _, tc := range []struct{ name, root, reply string }{
		{"escaped replies", "Thread root", strings.Repeat("Ж<>&\\\"\n", 2000)},
		{"single 200 KiB comment", strings.Repeat("🌍", 50<<10), ""},
	} {
		for _, limit := range []int{20, 3} {
			t.Run(fmt.Sprintf("%s/limit=%d", tc.name, limit), func(t *testing.T) {
				var calls []recordedCall
				base := newFakeBackend(t, &calls)
				comments := []map[string]any{{"id": rootID, "content": tc.root}}
				if tc.reply != "" {
					for i := range limit {
						id := fmt.Sprintf("33333333-3333-4333-8333-%012d", i)
						comments = append(comments, map[string]any{"id": id, "parent_id": rootID, "content": tc.reply})
					}
				}
				backend := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/api/issues/iss-1/comments" {
						base.ServeHTTP(w, r)
						return
					}
					if q := r.URL.Query(); q.Get("thread") != rootID || q.Get("tail") != strconv.Itoa(limit) {
						t.Fatalf("unexpected thread query %q", r.URL.RawQuery)
					}
					_ = json.NewEncoder(w).Encode(comments)
				})
				payload := callBoundedTool(t, backend, toolGetIssue, map[string]any{
					"issue": "ACM-42", "thread_id": rootID, "comment_limit": limit,
				})
				issue, _ := payload["issue"].(map[string]any)
				if _, ok := payload["comments"].([]any); !ok || issue["identifier"] != "ACM-42" || payload["thread_id"] != rootID {
					t.Fatal("missing issue, thread or comments")
				}

				// Exercise the fallback independently of any limits the tool applies
				// to comments before it hands the result to the encoder.
				text, clipped, err := encodeToolResult(toolGetIssue, map[string]any{
					"thread_id": rootID, "comments": comments,
				}, false)
				if err != nil || !clipped || len(text) > maxToolResultBytes {
					t.Fatalf("expected a bounded thread, got %d bytes: %v", len(text), err)
				}
				var preview map[string]any
				if err := json.Unmarshal([]byte(text), &preview); err != nil {
					t.Fatal(err)
				}
				checkPartialResult(t, preview, "comments")
				rows, _ := preview["comments"].([]any)
				if len(rows) == 0 {
					t.Fatal("missing thread preview")
				}
				root, _ := rows[0].(map[string]any)
				content := stringVal(root["content"])
				if root["id"] != rootID || content == "" || !strings.HasPrefix(tc.root, content) {
					t.Fatal("expected the original root ID and a non-empty prefix of its content")
				}
				if tc.reply != "" {
					last, _ := rows[len(rows)-1].(map[string]any)
					body := stringVal(last["content"])
					if last["id"] != comments[limit]["id"] || body == "" || !strings.HasPrefix(tc.reply, body) {
						t.Fatal("the chronological tail must include the latest reply")
					}
				}
			})
		}
	}
}

func TestCreateDocOversizedResultPreservesWrite(t *testing.T) {
	var calls []recordedCall
	content := strings.Repeat("Ж", 100<<10)
	payload := callBoundedTool(t, newFakeBackend(t, &calls), toolCreateDoc, map[string]any{
		"title": "Large document", "content": content,
	})
	checkPartialResult(t, payload, "doc")
	doc, _ := payload["doc"].(map[string]any)
	if doc["id"] != "doc-new" || doc["revision"] != float64(1) {
		t.Fatal("missing created document ID or revision")
	}
	writes := 0
	for _, c := range calls {
		if c.Method == http.MethodPost && c.Path == "/api/docs" {
			writes++
			if c.Body["content"] != content {
				t.Fatal("result budget changed submitted document content")
			}
		}
	}
	if writes != 1 {
		t.Fatalf("document writes = %d, want 1", writes)
	}
}

func TestToolResultBudgetBoundary(t *testing.T) {
	const prefix = `{"doc":{"content":"Ж🌍<>&\"\\\n\t\u0001`
	const suffix = `","id":"doc-1"}}`
	for _, size := range []int{59_999, 60_000, 60_001} {
		t.Run(strconv.Itoa(size), func(t *testing.T) {
			padding := strings.Repeat("x", size-len(prefix)-len(suffix))
			content := "Ж🌍<>&\"\\\n\t\x01" + padding
			doc := map[string]any{"id": "doc-1", "content": content}
			text, truncated, err := encodeToolResult(toolGetDoc, map[string]any{"doc": doc}, false)
			if err != nil || len(text) > 60_000 || !json.Valid([]byte(text)) {
				t.Fatalf("invalid result of %d bytes: %v", len(text), err)
			}
			if truncated != (size > 60_000) {
				t.Fatalf("truncated = %v for %d bytes", truncated, size)
			}
			if !truncated && text != prefix+padding+suffix {
				t.Fatal("an in-budget result changed encoding")
			}
			if doc["content"] != content {
				t.Fatal("encoding mutated the original document")
			}
		})
	}
}

func TestToolResultBudgetPreservesMemberLimit(t *testing.T) {
	payload := map[string]any{
		"members": []map[string]any{{"user_id": "u1", "name": "A & B"}},
		"total":   2, "truncated": true,
	}
	text, truncated, err := encodeToolResult(toolListMembers, payload, false)
	if err != nil || !truncated || text != `{"members":[{"name":"A & B","user_id":"u1"}],"total":2,"truncated":true}` {
		t.Fatalf("unexpected member result %q, truncated=%t, err=%v", text, truncated, err)
	}
}

func TestListIssuesBudgetContinuesAfterReturnedItems(t *testing.T) {
	var items []map[string]any
	for i := range 50 {
		items = append(items, map[string]any{"id": strconv.Itoa(i), "title": strings.Repeat("界", 500)})
	}
	text, truncated, err := encodeToolResult(toolListIssues, map[string]any{
		"offset": 5, "limit": 50, "total": 70, "issues": items,
	}, false)
	if err != nil || !truncated || len(text) > 60_000 {
		t.Fatalf("expected a bounded page, got %d bytes: %v", len(text), err)
	}
	var page struct {
		Issues       []map[string]any
		Continuation string
	}
	if err := json.Unmarshal([]byte(text), &page); err != nil {
		t.Fatal(err)
	}
	n := len(page.Issues)
	if n == 0 || n >= len(items) || page.Issues[n-1]["id"] != items[n-1]["id"] ||
		!strings.Contains(page.Continuation, fmt.Sprintf("offset=%d.", 5+n)) {
		t.Fatalf("unexpected continuation for %d issues: %q", n, page.Continuation)
	}
}

func TestThreadBudgetKeepsRootAndNewestReplies(t *testing.T) {
	rows := []map[string]any{{"id": "root", "content": "Question"}}
	for i := range 50 {
		rows = append(rows, map[string]any{"id": strconv.Itoa(i), "content": strings.Repeat("x", 1500)})
	}
	text, truncated, err := encodeToolResult(toolGetIssue, map[string]any{
		"thread_id": "root", "comments": rows,
	}, false)
	if err != nil || !truncated || len(text) > 60_000 {
		t.Fatalf("expected a bounded thread, got %d bytes: %v", len(text), err)
	}
	var result struct{ Comments []struct{ ID string } }
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		t.Fatal(err)
	}
	n := len(result.Comments)
	if n < 2 || n >= len(rows) || result.Comments[0].ID != "root" {
		t.Fatalf("expected root and a shorter reply list, got %d rows", n)
	}
	for i := 1; i < n; i++ {
		if result.Comments[i].ID != rows[len(rows)-n+i]["id"] {
			t.Fatalf("wrong reply at position %d", i)
		}
	}
}

func TestWriteBudgetKeepsReceiptWhenAttachmentsDoNotFit(t *testing.T) {
	comment := map[string]any{
		"id": "c1", "issue_id": "i1", "revision": 1, "issue_revision": 9,
		"attachments": []any{map[string]any{"url": strings.Repeat("x", 75_000)}},
	}
	text, truncated, err := encodeToolResult(toolAddComment, map[string]any{"comment": comment}, true)
	if err != nil || !truncated || len(text) > 60_000 {
		t.Fatalf("expected a bounded receipt, got %d bytes: %v", len(text), err)
	}
	var result struct{ Comment map[string]any }
	if err := json.Unmarshal([]byte(text), &result); err != nil {
		t.Fatal(err)
	}
	if result.Comment["id"] != "c1" || result.Comment["issue_id"] != "i1" ||
		result.Comment["revision"] != float64(1) || result.Comment["issue_revision"] != float64(9) {
		t.Fatal("lost comment identity or revisions")
	}
}

func TestToolResultTooLargeLoggedAsError(t *testing.T) {
	// Even a single workspace cannot fit and its name has no preview.
	backend := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/workspaces" {
			t.Fatalf("unexpected request to %s", r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode([]workspaceSummary{{
			ID: "ws-1", Slug: "acme", Name: strings.Repeat("x", 80_000),
		}})
	})
	var logs []db.InsertMCPCallLogParams
	svc := New(Config{Backend: backend, OnCallLogged: func(p db.InsertMCPCallLogParams) {
		logs = append(logs, p)
	}})
	pat := middleware.PATAuth{UserID: "user-1", Scopes: []string{auth.PATScopeMCPRead}}
	rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": toolListWorkspaces},
	})
	payload, isErr := decodeToolPayload(t, rec)
	text := stringVal(payload["error"])
	var failure struct{ Code string }
	if !isErr || len(text) > 60_000 || json.Unmarshal([]byte(text), &failure) != nil || failure.Code != "result_too_large" {
		t.Fatal("expected a structured result_too_large error")
	}
	if len(logs) != 1 || logs[0].Status != "error" || logs[0].ErrorMessage != failure.Code {
		t.Fatal("expected one failed call in the audit log")
	}
}

func FuzzToolResultBudget(f *testing.F) {
	f.Add("short")
	f.Add(strings.Repeat("🌍", 50<<10))
	f.Add(strings.Repeat("\x00\n\\\"<>&Ж", 5000))
	f.Fuzz(func(t *testing.T, body string) {
		payload := map[string]any{"issue": map[string]any{"id": "i", "description": body}}
		text, _, err := encodeToolResult(toolGetIssue, payload, false)
		if err != nil || len(text) > 60_000 || !utf8.ValidString(text) || !json.Valid([]byte(text)) {
			t.Fatalf("invalid result of %d bytes: %v", len(text), err)
		}
	})
}

func TestCreateDocWithLongSlugReturnsReceipt(t *testing.T) {
	// Workspace slugs are only checked for format, not length. With an app URL
	// the slug appears in both the workspace field and the doc URL, so the
	// smallest preview of the doc still does not fit.
	slug := strings.Repeat("a", 31_000)
	var calls []recordedCall
	base := newFakeBackend(t, &calls)
	backend := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/workspaces" {
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": "ws-1", "name": "Acme", "slug": slug, "issue_prefix": "ACM"},
			})
			return
		}
		base.ServeHTTP(w, r)
	})
	var logs []db.InsertMCPCallLogParams
	svc := New(Config{Backend: backend, AppURL: "https://multica.ai", OnCallLogged: func(p db.InsertMCPCallLogParams) {
		logs = append(logs, p)
	}})
	pat := middleware.PATAuth{UserID: "user-1", Scopes: []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}}
	rec := postMCP(t, svc, "/mcp", pat, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": toolCreateDoc, "arguments": map[string]any{
			"title": "Doc", "content": "short",
		}},
	})
	payload, isErr := decodeToolPayload(t, rec)
	if isErr {
		t.Fatalf("a successful write was reported as an error: %v", payload["error"])
	}
	checkPartialResult(t, payload, "doc")
	doc, _ := payload["doc"].(map[string]any)
	if doc["id"] != "doc-new" || doc["revision"] != float64(1) {
		t.Fatalf("missing created document ID or revision: %v", doc)
	}
	writes := 0
	for _, c := range calls {
		if c.Method == http.MethodPost && c.Path == "/api/docs" {
			writes++
		}
	}
	if writes != 1 {
		t.Fatalf("document writes = %d, want 1", writes)
	}
	if len(logs) != 1 || logs[0].Status != "ok" {
		t.Fatalf("expected one ok call in the audit log, got %+v", logs)
	}
}

func TestLongToolErrorKeepsItsMessage(t *testing.T) {
	// The connection is locked to acme, so this fails before any request and
	// the error echoes the long selector. It must not read as result_too_large.
	var calls []recordedCall
	svc := New(Config{Backend: newFakeBackend(t, &calls)})
	pat := middleware.PATAuth{UserID: "user-1", Scopes: []string{auth.PATScopeMCPRead}}
	rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": toolListMembers, "arguments": map[string]any{
			"workspace": strings.Repeat("Ж", 30_500),
		}},
	})
	payload, isErr := decodeToolPayload(t, rec)
	text := stringVal(payload["error"])
	if !isErr || !strings.Contains(text, "locked to workspace") || strings.Contains(text, "result_too_large") {
		t.Fatalf("expected the original error, got %.200q", text)
	}
	if len(text) > maxToolResultBytes || !strings.HasSuffix(text, "[error message truncated]") || !utf8.ValidString(text) {
		t.Fatalf("error text is %d bytes or not valid UTF-8", len(text))
	}
}
