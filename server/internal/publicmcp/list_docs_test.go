package publicmcp

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
)

// A workspace with more docs than fit in one tool result must list them in
// whole pages that keep the folders and together hold every doc once.
func TestListDocsPagesThroughALargeWorkspace(t *testing.T) {
	var docs, folders []map[string]any
	for i := range 400 {
		docs = append(docs, map[string]any{
			"id":           fmt.Sprintf("00000000-0000-0000-0000-%012d", i),
			"workspace_id": "22222222-2222-2222-2222-222222222222",
			"folder_id":    nil,
			"title":        fmt.Sprintf("Runbook %d: how we handle the weekly release checklist", i),
			"revision":     3,
			"visibility":   "workspace",
			"created_at":   "2026-12-16T13:00:00Z",
			"updated_at":   "2026-12-16T13:00:00Z",
		})
	}
	for i := range 3 {
		folders = append(folders, map[string]any{"id": fmt.Sprintf("folder-%d", i), "title": "Team"})
	}
	fallback := newFakeBackend(t, &[]recordedCall{})
	svc := New(Config{AppURL: "https://multica.ai", Backend: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/docs" {
			fallback.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"folders": folders, "docs": docs})
	})})
	pat := middleware.PATAuth{UserID: "user-1", Scopes: []string{auth.PATScopeMCPRead}}

	var seen []string
	args := map[string]any{}
	for page := 1; ; page++ {
		if page > 20 {
			t.Fatalf("still listing after 20 pages, saw %d of %d docs", len(seen), len(docs))
		}
		rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
			"jsonrpc": "2.0", "id": page, "method": "tools/call",
			"params": map[string]any{"name": toolListDocs, "arguments": args},
		})
		payload, isErr := decodeToolPayload(t, rec)
		if isErr {
			t.Fatalf("list_docs page %d failed: %v", page, payload)
		}
		if got, _ := payload["folders"].([]any); len(got) != len(folders) {
			t.Fatalf("page %d has %d folders, want %d", page, len(got), len(folders))
		}
		if intVal(payload["total_docs"]) != len(docs) {
			t.Fatalf("page %d total_docs = %v, want %d", page, payload["total_docs"], len(docs))
		}
		pageDocs, _ := payload["docs"].([]any)
		if len(pageDocs) == 0 {
			t.Fatalf("page %d carried no docs", page)
		}
		for _, raw := range pageDocs {
			d, _ := raw.(map[string]any)
			if stringVal(d["url"]) == "" {
				t.Fatalf("doc %v has no url", d["id"])
			}
			seen = append(seen, stringVal(d["id"]))
		}
		next, more := payload["next_offset"]
		if !more {
			break
		}
		args = map[string]any{"offset": next}
	}
	if len(seen) != len(docs) {
		t.Fatalf("pages held %d docs, want %d", len(seen), len(docs))
	}
	for i, id := range seen {
		if id != docs[i]["id"] {
			t.Fatalf("doc %d is %s, want %s", i, id, docs[i]["id"])
		}
	}
}
