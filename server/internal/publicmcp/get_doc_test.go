package publicmcp

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
)

const testDocID = "11111111-1111-1111-1111-111111111111"

func newDocService(t *testing.T, content string) *Service {
	t.Helper()
	fallback := newFakeBackend(t, &[]recordedCall{})
	return New(Config{Backend: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || !strings.HasPrefix(r.URL.Path, "/api/docs/") {
			fallback.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":       testDocID,
			"title":    "Long spec",
			"content":  content,
			"revision": 7,
		})
	})})
}

// readDocParts calls get_doc until no next_offset is returned and returns
// each part's payload in order.
func readDocParts(t *testing.T, svc *Service) []map[string]any {
	t.Helper()
	pat := middleware.PATAuth{UserID: "user-1", Scopes: []string{auth.PATScopeMCPRead}}
	var parts []map[string]any
	args := map[string]any{"doc_id": testDocID}
	for part := 1; ; part++ {
		if part > 20 {
			t.Fatalf("still reading after 20 parts")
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
		parts = append(parts, payload)
		next, more := payload["next_offset"]
		if !more {
			return parts
		}
		if stringVal(doc["content"]) == "" {
			t.Fatalf("part %d carried no content", part)
		}
		args = map[string]any{"doc_id": testDocID, "offset": next}
	}
}

func joinDocParts(parts []map[string]any) string {
	var b strings.Builder
	for _, p := range parts {
		doc, _ := p["doc"].(map[string]any)
		b.WriteString(stringVal(doc["content"]))
	}
	return b.String()
}

// A doc longer than one tool result must come back in whole parts that keep
// the revision and title, and read back to the same content.
func TestGetDocReadsLongContentInParts(t *testing.T) {
	content := strings.Repeat("## 设计 \"spec\"\n- step\twith a \\ path \x01\u2028 🚀 <a&b>\n", 4000)
	parts := readDocParts(t, newDocService(t, content))
	if len(parts) < 2 {
		t.Fatalf("got %d part, want the long doc split", len(parts))
	}
	if got := joinDocParts(parts); got != content {
		t.Fatalf("parts joined to %d bytes, want %d bytes of the original", len(got), len(content))
	}
}

// A doc whose whole result fits the cap exactly must come back in one piece,
// as before; one byte more must split and still join back to the original.
func TestGetDocSplitsOnlyPastTheCap(t *testing.T) {
	empty := readDocParts(t, newDocService(t, ""))
	envelope, err := marshalToolJSON(empty[0])
	if err != nil {
		t.Fatal(err)
	}
	fits := strings.Repeat("a", maxToolResultBytes-len(envelope))

	parts := readDocParts(t, newDocService(t, fits))
	if len(parts) != 1 {
		t.Fatalf("a doc filling the cap exactly came back in %d parts, want 1", len(parts))
	}
	if got := joinDocParts(parts); got != fits {
		t.Fatalf("got %d bytes, want the whole %d-byte doc", len(got), len(fits))
	}

	over := fits + "b"
	parts = readDocParts(t, newDocService(t, over))
	if len(parts) != 2 {
		t.Fatalf("a doc one byte over the cap came back in %d parts, want 2", len(parts))
	}
	if got := joinDocParts(parts); got != over {
		t.Fatalf("parts joined to %d bytes, want %d bytes of the original", len(got), len(over))
	}
}

func TestGetDocRejectsOffsetPastTheEnd(t *testing.T) {
	svc := New(Config{Backend: newFakeBackend(t, &[]recordedCall{})})
	pat := middleware.PATAuth{UserID: "user-1", Scopes: []string{auth.PATScopeMCPRead}}
	rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": toolGetDoc, "arguments": map[string]any{
			"doc_id": testDocID, "offset": 10_000,
		}},
	})
	if payload, isErr := decodeToolPayload(t, rec); !isErr {
		t.Fatalf("offset past the end succeeded: %v", payload)
	}
}
