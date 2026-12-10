package publicmcp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
)

type memoryAuditRecorder struct {
	mu     sync.Mutex
	events []AuditEvent
}

func (m *memoryAuditRecorder) Record(ev AuditEvent) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events = append(m.events, ev)
}

func (m *memoryAuditRecorder) snapshot() []AuditEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]AuditEvent, len(m.events))
	copy(out, m.events)
	return out
}

func TestSanitizeAuditEventRedactsSecrets(t *testing.T) {
	ev, ok := sanitizeAuditEvent(AuditEvent{
		WorkspaceID:  "ws-1",
		UserID:       "user-1",
		AuthType:     "oauth",
		ClientName:   "OpenCode\nCLI",
		Method:       "tools/call",
		Target:       "create_issue",
		Status:       AuditStatusError,
		ErrorCode:    "tool_error",
		ErrorMessage: "auth failed with Bearer secret-jwt and moa_abc12345 and mul_xyz98765\nline2",
		DurationMS:   -5,
	})
	if !ok {
		t.Fatal("expected sanitized event to be valid")
	}
	if ev.ClientName != "OpenCode CLI" {
		t.Errorf("ClientName = %q, want %q", ev.ClientName, "OpenCode CLI")
	}
	if ev.DurationMS != 0 {
		t.Errorf("DurationMS = %d, want 0", ev.DurationMS)
	}
	for _, secret := range []string{"secret-jwt", "moa_abc12345", "mul_xyz98765"} {
		if strings.Contains(ev.ErrorMessage, secret) {
			t.Errorf("ErrorMessage leaked secret %q: %q", secret, ev.ErrorMessage)
		}
	}
	if !strings.Contains(ev.ErrorMessage, "[redacted]") {
		t.Errorf("expected [redacted] marker in %q", ev.ErrorMessage)
	}
}

func TestAuditRecordingForToolsAndResources(t *testing.T) {
	const (
		wsID   = "01950000-0000-7000-8000-000000000001"
		userID = "01950000-0000-7000-8000-000000000002"
		grant  = "01950000-0000-7000-8000-000000000003"
	)

	backend := chi.NewRouter()
	backend.Get("/api/workspaces", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{"id": wsID, "name": "Acme", "slug": "acme", "issue_prefix": "ACM"},
		})
	})
	backend.Get("/api/issues", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issues": []map[string]any{
				{"id": "iss-1", "identifier": "ACM-1", "title": "Fix bug", "status": "todo"},
			},
		})
	})
	backend.Get("/api/issues/{id}", func(w http.ResponseWriter, r *http.Request) {
		if chi.URLParam(r, "id") == "ACM-999" {
			http.Error(w, `{"error":"issue not found"}`, http.StatusNotFound)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "iss-1", "identifier": "ACM-1", "title": "Fix bug", "status": "todo",
		})
	})
	backend.Get("/api/issues/{id}/pinned-comments", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]any{})
	})
	backend.Get("/api/issues/{id}/comments", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode([]any{})
	})
	backend.Get("/api/docs", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"docs": []any{}})
	})
	backend.Get("/api/projects", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"projects": []any{}})
	})

	rec := &memoryAuditRecorder{}
	svc := New(Config{
		Backend: backend,
		AppURL:  "https://multica.ai",
		Audit:   rec,
	})

	callMCP := func(scopes []string, body map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(http.MethodPost, "/w/acme/mcp", bytes.NewReader(raw))
		req = req.WithContext(middleware.WithPersonalAccessToken(req.Context(), middleware.PATAuth{
			UserID:      userID,
			WorkspaceID: wsID,
			Scopes:      scopes,
			AuthType:    "oauth",
			GrantID:     grant,
			ClientName:  "OpenCode",
		}))
		w := httptest.NewRecorder()
		svc.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
		}
	}

	// 1. Successful tool call
	callMCP([]string{auth.PATScopeMCPRead}, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params":  map[string]any{"name": "list_issues", "arguments": map[string]any{}},
	})
	// 2. Scope-denied write tool call
	callMCP([]string{auth.PATScopeMCPRead}, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params":  map[string]any{"name": "create_issue", "arguments": map[string]any{"title": "Nope"}},
	})
	// 3. Resource read success
	callMCP([]string{auth.PATScopeMCPRead}, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "resources/read",
		"params":  map[string]any{"uri": "multica://w/acme/issues/ACM-1"},
	})
	// 4. Resource read not found error
	callMCP([]string{auth.PATScopeMCPRead}, map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "resources/read",
		"params":  map[string]any{"uri": "multica://w/acme/issues/ACM-999"},
	})
	// 5. initialize / ping should NOT spam audit log
	callMCP([]string{auth.PATScopeMCPRead}, map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "ping",
	})

	events := rec.snapshot()
	if len(events) != 4 {
		t.Fatalf("recorded %d events, want 4: %+v", len(events), events)
	}

	if events[0].Method != "tools/call" || events[0].Target != "list_issues" || events[0].Status != AuditStatusOK || events[0].ClientName != "OpenCode" || events[0].AuthType != "oauth" || events[0].CredentialID != grant {
		t.Errorf("event[0] mismatch: %+v", events[0])
	}
	if events[1].Method != "tools/call" || events[1].Target != "create_issue" || events[1].Status != AuditStatusScopeDenied || events[1].ErrorCode != "scope_denied" {
		t.Errorf("event[1] mismatch: %+v", events[1])
	}
	if events[2].Method != "resources/read" || events[2].Target != "multica://w/acme/issues/ACM-1" || events[2].Status != AuditStatusOK {
		t.Errorf("event[2] mismatch: %+v", events[2])
	}
	if events[3].Method != "resources/read" || events[3].Status != AuditStatusError || events[3].ErrorCode != "not_found" {
		t.Errorf("event[3] mismatch: %+v", events[3])
	}
}
