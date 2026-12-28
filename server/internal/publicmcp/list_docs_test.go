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

func listDocsService(t *testing.T, folders, docs []map[string]any) *Service {
	t.Helper()
	fallback := newFakeBackend(t, &[]recordedCall{})
	return New(Config{AppURL: "https://multica.ai", Backend: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/docs" {
			fallback.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"folders": folders, "docs": docs})
	})})
}

func callListDocs(t *testing.T, svc *Service, args map[string]any) (map[string]any, bool) {
	t.Helper()
	rec := postMCP(t, svc, "/w/acme/mcp", middleware.PATAuth{UserID: "user-1", Scopes: []string{auth.PATScopeMCPRead}}, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": toolListDocs, "arguments": args},
	})
	return decodeToolPayload(t, rec)
}

// A page with no docs left (an empty workspace, or offset at the end) is an
// empty list without a cursor, and folders that alone pass the budget are an
// error rather than JSON cut in the middle.
func TestListDocsEmptyPages(t *testing.T) {
	folders := []map[string]any{{"id": "folder-1", "title": "Team"}}
	docs := []map[string]any{
		{"id": "00000000-0000-0000-0000-000000000001", "title": "One"},
		{"id": "00000000-0000-0000-0000-000000000002", "title": "Two"},
	}
	for name, tc := range map[string]struct {
		docs []map[string]any
		args map[string]any
	}{
		"no docs":           {docs: []map[string]any{}, args: map[string]any{}},
		"offset at the end": {docs: docs, args: map[string]any{"offset": len(docs)}},
	} {
		t.Run(name, func(t *testing.T) {
			payload, isErr := callListDocs(t, listDocsService(t, folders, tc.docs), tc.args)
			if isErr {
				t.Fatalf("list_docs failed: %v", payload)
			}
			got, ok := payload["docs"].([]any)
			if !ok || len(got) != 0 {
				t.Fatalf("docs = %#v, want an empty list", payload["docs"])
			}
			if _, more := payload["next_offset"]; more {
				t.Fatalf("empty page has next_offset %v", payload["next_offset"])
			}
			if intVal(payload["total_docs"]) != len(tc.docs) {
				t.Fatalf("total_docs = %v, want %d", payload["total_docs"], len(tc.docs))
			}
		})
	}

	t.Run("folders over the budget", func(t *testing.T) {
		big := []map[string]any{{"id": "folder-1", "title": strings.Repeat("a", maxToolResultBytes)}}
		payload, isErr := callListDocs(t, listDocsService(t, big, []map[string]any{}), map[string]any{})
		if !isErr {
			t.Fatalf("list_docs returned a result for folders over the budget: %d folders", len(payload["folders"].([]any)))
		}
		if !strings.Contains(stringVal(payload["error"]), "no room") {
			t.Fatalf("error = %v, want the folders-leave-no-room error", payload["error"])
		}
	})
}

// The last doc is returned when the result without a cursor fits exactly, and
// refused only when it is one byte over.
func TestListDocsLastPageFitsExactly(t *testing.T) {
	doc := map[string]any{"id": "00000000-0000-0000-0000-000000000001", "title": "Runbook"}
	folders := func(pad int) []map[string]any {
		return []map[string]any{{"id": "folder-1", "title": strings.Repeat("a", pad)}}
	}
	svc := listDocsService(t, nil, nil)
	resultBytes := func(pad int) int {
		encoded, err := marshalToolJSON(map[string]any{
			"workspace":  "acme",
			"folders":    folders(pad),
			"docs":       []map[string]any{{"id": doc["id"], "title": doc["title"], "url": svc.docURL("acme", stringVal(doc["id"]))}},
			"total_docs": 1,
		})
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		return len(encoded)
	}
	exact := maxToolResultBytes - resultBytes(0)
	if resultBytes(exact) != maxToolResultBytes {
		t.Fatalf("padding %d gives %d bytes, want %d", exact, resultBytes(exact), maxToolResultBytes)
	}

	payload, isErr := callListDocs(t, listDocsService(t, folders(exact), []map[string]any{doc}), map[string]any{})
	if isErr {
		t.Fatalf("list_docs refused a result of exactly %d bytes: %v", maxToolResultBytes, payload)
	}
	if got, _ := payload["docs"].([]any); len(got) != 1 {
		t.Fatalf("docs = %#v, want the one doc", payload["docs"])
	}
	if _, more := payload["next_offset"]; more {
		t.Fatalf("last page has next_offset %v", payload["next_offset"])
	}

	payload, isErr = callListDocs(t, listDocsService(t, folders(exact+1), []map[string]any{doc}), map[string]any{})
	if !isErr {
		t.Fatalf("list_docs returned a result one byte over the budget: %v docs", payload["docs"])
	}
	if !strings.Contains(stringVal(payload["error"]), "no room") {
		t.Fatalf("error = %v, want the folders-leave-no-room error", payload["error"])
	}
}
