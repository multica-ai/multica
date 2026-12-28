package publicmcp

import (
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
)

// writesTo returns the non-GET calls the backend saw, as "METHOD path".
func writesTo(calls []recordedCall) []string {
	var out []string
	for _, c := range calls {
		if c.Method != http.MethodGet {
			out = append(out, c.Method+" "+c.Path)
		}
	}
	return out
}

func callUpdateIssue(t *testing.T, args map[string]any) ([]recordedCall, map[string]any, bool) {
	t.Helper()
	var calls []recordedCall
	svc := New(Config{Backend: newFakeBackend(t, &calls)})
	pat := middleware.PATAuth{UserID: "user-1", Scopes: []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}}
	rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": toolUpdateIssue, "arguments": args},
	})
	payload, isErr := decodeToolPayload(t, rec)
	return calls, payload, isErr
}

const (
	editsPath = "POST /api/issues/ACM-42/description/edits"
	putPath   = "PUT /api/issues/ACM-42"
)

func TestUpdateIssueChecksExpectedRevisionBeforeEdits(t *testing.T) {
	edits := []map[string]any{{"old_text": "a", "new_text": "b"}}

	// Current revision: the edits carry it, and the status update is pinned
	// to the revision the edits wrote.
	calls, payload, isErr := callUpdateIssue(t, map[string]any{
		"issue": "ACM-42", "status": "in_progress", "expected_revision": 3, "description_edits": edits,
	})
	if isErr {
		t.Fatalf("update_issue failed: %v", payload)
	}
	if got := writesTo(calls); len(got) != 2 || got[0] != editsPath || got[1] != putPath {
		t.Fatalf("want edits then one PUT, got %v", got)
	}
	var editBody, putBody map[string]any
	for _, c := range calls {
		switch c.Method + " " + c.Path {
		case editsPath:
			editBody = c.Body
		case putPath:
			putBody = c.Body
		}
	}
	if editBody["expected_revision"] != float64(3) {
		t.Fatalf("edits went out without the caller's expected_revision: %v", editBody)
	}
	if putBody["expected_revision"] != float64(4) || putBody["status"] != "in_progress" {
		t.Fatalf("the status update must be pinned to the revision the edits wrote: %v", putBody)
	}

	// Stale revision: the edits are refused and nothing else is written.
	calls, payload, isErr = callUpdateIssue(t, map[string]any{
		"issue": "ACM-42", "status": "in_progress", "expected_revision": 2, "description_edits": edits,
	})
	if !isErr {
		t.Fatalf("a stale expected_revision must fail: %v", payload)
	}
	if got := writesTo(calls); len(got) != 1 || got[0] != editsPath {
		t.Fatalf("a refused edit must not be followed by a PUT: %v", got)
	}

	// Edits alone with a revision: one write, no empty PUT after it.
	calls, payload, isErr = callUpdateIssue(t, map[string]any{
		"issue": "ACM-42", "expected_revision": 3, "description_edits": edits,
	})
	if isErr {
		t.Fatalf("update_issue failed: %v", payload)
	}
	if got := writesTo(calls); len(got) != 1 || got[0] != editsPath {
		t.Fatalf("edits alone must be one write: %v", got)
	}
}

func TestEditsAcceptNullOptionalArguments(t *testing.T) {
	edits := []map[string]any{{"old_text": "Details here.", "new_text": "Updated."}}

	// update_issue: a null expected_revision is not sent in either step.
	calls, payload, isErr := callUpdateIssue(t, map[string]any{"issue": "ACM-42", "expected_revision": nil, "description_edits": edits})
	if isErr {
		t.Fatalf("update_issue refused a null expected_revision with edits: %v", payload)
	}
	if got := writesTo(calls); len(got) != 1 || got[0] != editsPath {
		t.Fatalf("edits with a null expected_revision must be one write: %v", got)
	}
	if _, sent := calls[len(calls)-1].Body["expected_revision"]; sent {
		t.Fatalf("a null expected_revision must not be sent: %v", calls[len(calls)-1].Body)
	}
	calls, payload, isErr = callUpdateIssue(t, map[string]any{"issue": "ACM-42", "expected_revision": nil, "status": "done"})
	if isErr {
		t.Fatalf("update_issue refused a null expected_revision: %v", payload)
	}
	if got := writesTo(calls); len(got) != 1 || got[0] != putPath {
		t.Fatalf("want one PUT, got %v", got)
	}
	if _, sent := calls[len(calls)-1].Body["expected_revision"]; sent {
		t.Fatalf("a null expected_revision must not be sent as 0: %v", calls[len(calls)-1].Body)
	}

	// edit_doc: null title and content still count as not sent.
	var docCalls []recordedCall
	svc := New(Config{Backend: newFakeBackend(t, &docCalls)})
	pat := middleware.PATAuth{UserID: "user-1", Scopes: []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}}
	rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": toolEditDoc, "arguments": map[string]any{
			"doc_id": "11111111-1111-1111-1111-111111111111", "title": nil, "content": nil, "edits": edits,
		}},
	})
	if payload, isErr := decodeToolPayload(t, rec); isErr {
		t.Errorf("edit_doc refused null optional arguments: %v", payload)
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
