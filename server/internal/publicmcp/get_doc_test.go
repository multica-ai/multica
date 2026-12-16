package publicmcp

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
)

// A doc longer than one tool result must come back in whole parts that keep
// the revision and title, and read back to the same content.
func TestGetDocReadsLongContentInParts(t *testing.T) {
	content := strings.Repeat("## 设计 \"spec\"\n- step\twith a \\ path \x01\u2028 🚀 <a&b>\n", 4000)
	fallback := newFakeBackend(t, &[]recordedCall{})
	svc := New(Config{Backend: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, "/api/docs/") {
			fallback.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":       "11111111-1111-1111-1111-111111111111",
			"title":    "Long spec",
			"content":  content,
			"revision": 7,
		})
	})})
	pat := middleware.PATAuth{UserID: "user-1", Scopes: []string{auth.PATScopeMCPRead}}

	var got strings.Builder
	args := map[string]any{"doc_id": "11111111-1111-1111-1111-111111111111"}
	for part := 1; ; part++ {
		if part > 20 {
			t.Fatalf("still reading after 20 parts, got %d of %d bytes", got.Len(), len(content))
		}
		rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
			"jsonrpc": "2.0", "id": part, "method": "tools/call",
			"params": map[string]any{"name": toolGetDoc, "arguments": args},
		})
		payload, isErr := decodeToolPayload(t, rec)
		if isErr {
			t.Fatalf("get_doc part %d failed: %v", part, payload)
		}
		doc, _ := payload["doc"].(map[string]any)
		if intVal(doc["revision"]) != 7 || doc["title"] != "Long spec" {
			t.Fatalf("part %d lost the doc metadata: revision=%v title=%v", part, doc["revision"], doc["title"])
		}
		got.WriteString(stringVal(doc["content"]))
		next, more := payload["next_offset"]
		if !more {
			break
		}
		if part == 1 && got.Len() == 0 {
			t.Fatalf("first part carried no content")
		}
		args = map[string]any{"doc_id": "11111111-1111-1111-1111-111111111111", "offset": next}
	}
	if got.String() != content {
		t.Fatalf("parts joined to %d bytes, want %d bytes of the original", got.Len(), len(content))
	}
}

func TestGetDocRejectsOffsetPastTheEnd(t *testing.T) {
	svc := New(Config{Backend: newFakeBackend(t, &[]recordedCall{})})
	pat := middleware.PATAuth{UserID: "user-1", Scopes: []string{auth.PATScopeMCPRead}}
	rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": toolGetDoc, "arguments": map[string]any{
			"doc_id": "11111111-1111-1111-1111-111111111111", "offset": 10_000,
		}},
	})
	if payload, isErr := decodeToolPayload(t, rec); !isErr {
		t.Fatalf("offset past the end succeeded: %v", payload)
	}
}
