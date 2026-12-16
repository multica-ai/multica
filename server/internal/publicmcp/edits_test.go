package publicmcp

import (
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
)

func TestUpdateIssueChecksExpectedRevisionBeforeEdits(t *testing.T) {
	var calls []recordedCall
	svc := New(Config{Backend: newFakeBackend(t, &calls)})
	pat := middleware.PATAuth{UserID: "user-1", Scopes: []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}}
	rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": toolUpdateIssue, "arguments": map[string]any{
			"issue":             "ACM-42",
			"status":            "in_progress",
			"expected_revision": 3,
			"description_edits": []map[string]any{{"old_text": "a", "new_text": "b"}},
		}},
	})
	if payload, isErr := decodeToolPayload(t, rec); isErr {
		t.Fatalf("update_issue failed: %v", payload)
	}
	for _, c := range calls {
		if c.Path == "/api/issues/ACM-42/description/edits" {
			if c.Body["expected_revision"] != float64(3) {
				t.Fatalf("edits went out without the caller's expected_revision: %v", c.Body)
			}
			return
		}
	}
	t.Fatal("description edits were not sent")
}

func TestEditsAcceptNullOptionalArguments(t *testing.T) {
	svc := New(Config{Backend: newFakeBackend(t, &[]recordedCall{})})
	pat := middleware.PATAuth{UserID: "user-1", Scopes: []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}}
	edits := []map[string]any{{"old_text": "Details here.", "new_text": "Updated."}}
	for tool, args := range map[string]map[string]any{
		toolUpdateIssue: {"issue": "ACM-42", "expected_revision": nil, "description_edits": edits},
		toolEditDoc:     {"doc_id": "11111111-1111-1111-1111-111111111111", "title": nil, "content": nil, "edits": edits},
	} {
		rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": tool, "arguments": args},
		})
		if payload, isErr := decodeToolPayload(t, rec); isErr {
			t.Errorf("%s refused null optional arguments: %v", tool, payload)
		}
	}
}

func TestEditDocRefusesTitleOrContentWithEdits(t *testing.T) {
	for _, field := range []string{"title", "content"} {
		t.Run(field, func(t *testing.T) {
			var calls []recordedCall
			svc := New(Config{Backend: newFakeBackend(t, &calls)})
			pat := middleware.PATAuth{UserID: "user-1", Scopes: []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}}
			rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
				"jsonrpc": "2.0", "id": 1, "method": "tools/call",
				"params": map[string]any{"name": toolEditDoc, "arguments": map[string]any{
					"doc_id": "11111111-1111-1111-1111-111111111111",
					field:    "New",
					"edits":  []map[string]any{{"old_text": "Details here.", "new_text": "Updated."}},
				}},
			})
			payload, isErr := decodeToolPayload(t, rec)
			if !isErr || !strings.Contains(stringVal(payload["error"]), "separate call") {
				t.Fatalf("want an error instead of dropping %s, got isErr=%v payload=%v", field, isErr, payload)
			}
			for _, c := range calls {
				if c.Method != http.MethodGet {
					t.Fatalf("a refused call still wrote: %s %s", c.Method, c.Path)
				}
			}
		})
	}
}
