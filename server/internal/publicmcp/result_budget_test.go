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
)

func callTruncatedTool(t *testing.T, backend http.Handler, name, field string, args map[string]any) map[string]any {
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
	fields, _ := payload["truncated_fields"].([]any)
	hint := strings.TrimSpace(stringVal(payload["continuation"]))
	if isErr || payload["truncated"] != true || !slices.Contains(fields, any(field)) || hint == "" {
		t.Fatalf("expected a partial %s result with continuation and %q in truncated_fields", name, field)
	}
	return payload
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
				payload := callTruncatedTool(t, backend, toolGetIssue, "comments", map[string]any{
					"issue": "ACM-42", "thread_id": rootID, "comment_limit": limit,
				})
				issue, _ := payload["issue"].(map[string]any)
				rows, _ := payload["comments"].([]any)
				if issue["identifier"] != "ACM-42" || payload["thread_id"] != rootID || len(rows) == 0 {
					t.Fatal("missing issue, thread or comments")
				}
				root, _ := rows[0].(map[string]any)
				content := stringVal(root["content"])
				if root["id"] != rootID || content == "" || !strings.HasPrefix(tc.root, content) {
					t.Fatal("expected the original root ID and a non-empty prefix of its content")
				}
			})
		}
	}
}

func TestCreateDocOversizedResultPreservesWrite(t *testing.T) {
	var calls []recordedCall
	content := strings.Repeat("Ж", 100<<10)
	payload := callTruncatedTool(t, newFakeBackend(t, &calls), toolCreateDoc, "doc", map[string]any{
		"title": "Large document", "content": content,
	})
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
