package publicmcp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
)

// An issue with a long discussion must still come back whole: the oldest
// comments give way, never the issue itself.
func TestGetIssueDropsOldestCommentsToFitBudget(t *testing.T) {
	const total = 200
	comments := make([]map[string]any, total)
	for i := range comments {
		comments[i] = map[string]any{"id": fmt.Sprintf("c-%d", i), "content": strings.Repeat("评论", 100)}
	}
	fallback := newFakeBackend(t, &[]recordedCall{})
	svc := New(Config{Backend: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/comments") {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(comments)
			return
		}
		fallback.ServeHTTP(w, r)
	})})
	pat := middleware.PATAuth{UserID: "user-1", Scopes: []string{auth.PATScopeMCPRead}}
	for key, args := range map[string]map[string]any{
		"comment_threads": {"issue": "ACM-42"},
		"comments":        {"issue": "ACM-42", "thread_id": "c-0"},
	} {
		t.Run(key, func(t *testing.T) {
			rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
				"jsonrpc": "2.0", "id": 1, "method": "tools/call",
				"params": map[string]any{"name": toolGetIssue, "arguments": args},
			})
			payload, isErr := decodeToolPayload(t, rec)
			if isErr {
				t.Fatalf("get_issue failed: %v", payload)
			}
			issue, _ := payload["issue"].(map[string]any)
			if issue["identifier"] != "ACM-42" {
				t.Fatalf("get_issue lost the issue: %v", payload["issue"])
			}
			kept, _ := payload[key].([]any)
			if len(kept) == 0 || len(kept) >= total {
				t.Fatalf("kept %d of %d comments, want some left out", len(kept), total)
			}
			if got := intVal(payload["comments_omitted"]); got != total-len(kept) {
				t.Fatalf("comments_omitted = %d, want %d", got, total-len(kept))
			}
			for i, raw := range kept {
				if want := fmt.Sprintf("c-%d", total-len(kept)+i); raw.(map[string]any)["id"] != want {
					t.Fatalf("comment %d is %v, want %s (newest kept, oldest first)", i, raw.(map[string]any)["id"], want)
				}
			}
		})
	}
}
