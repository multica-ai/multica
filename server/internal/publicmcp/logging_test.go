package publicmcp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestResolveMCPClientLabel(t *testing.T) {
	cases := []struct {
		name string
		cc   *callContext
		want string
	}{
		{
			name: "oauth client name wins over token and header",
			cc: &callContext{
				pat:        middleware.PATAuth{ClientName: "Claude Code", TokenName: "Other · Dev"},
				clientName: "codex/1.0",
			},
			want: "Claude Code",
		},
		{
			name: "pat token name strips workspace suffix",
			cc: &callContext{
				pat: middleware.PATAuth{TokenName: "Cursor · Multica"},
			},
			want: "Cursor",
		},
		{
			name: "pat token name without separator stays intact",
			cc: &callContext{
				pat: middleware.PATAuth{TokenName: "My CI Bot"},
			},
			want: "My CI Bot",
		},
		{
			name: "normalizes known client header",
			cc: &callContext{
				clientName: "claude-code/1.2.3",
			},
			want: "Claude Code",
		},
		{
			name: "ignores generic http user agents",
			cc: &callContext{
				clientName: "Go-http-client/1.1",
			},
			want: "",
		},
		{
			name: "sanitizes control characters",
			cc: &callContext{
				pat: middleware.PATAuth{ClientName: "Codex\n\tAgent"},
			},
			want: "Codex Agent",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveMCPClientLabel(tc.cc); got != tc.want {
				t.Fatalf("resolveMCPClientLabel() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestExecuteTool_RecordsCallLogsAndStampsClientLabel(t *testing.T) {
	var seenLabels []string
	var logged []db.InsertMCPCallLogParams

	backend := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenLabels = append(seenLabels, middleware.MCPClientLabelFromContext(r.Context()))
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/workspaces":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"id": "11111111-1111-1111-1111-111111111111", "name": "Acme", "slug": "acme"},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/issues/ACM-42/comments":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":       "22222222-2222-2222-2222-222222222222",
				"issue_id": "33333333-3333-3333-3333-333333333333",
				"content":  "Shipped via MCP",
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	svc := New(Config{
		Backend: backend,
		AppURL:  "https://multica.ai",
		OnCallLogged: func(entry db.InsertMCPCallLogParams) {
			logged = append(logged, entry)
		},
	})

	// 1. Successful add_comment records target comment, issue identifier, summary, idempotency_key, and stamps client label.
	reqBody := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"add_comment","arguments":{"issue":"ACM-42","content":"Shipped via MCP","idempotency_key":"idem-123"}}}`
	req := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(reqBody))
	req = req.WithContext(middleware.WithPersonalAccessToken(req.Context(), middleware.PATAuth{
		UserID:      "44444444-4444-4444-4444-444444444444",
		TokenID:     "55555555-5555-5555-5555-555555555555",
		TokenName:   "Claude Code · Acme",
		TokenPrefix: "mul_abc12345",
		Scopes:      []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite},
		WorkspaceID: "11111111-1111-1111-1111-111111111111",
		AuthType:    "pat",
	}))
	rec := httptest.NewRecorder()
	svc.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}

	if len(seenLabels) == 0 || seenLabels[len(seenLabels)-1] != "Claude Code" {
		t.Fatalf("backend saw MCP client labels %v, want last = %q", seenLabels, "Claude Code")
	}
	if len(logged) != 1 {
		t.Fatalf("logged len = %d, want 1", len(logged))
	}
	got := logged[0]
	if got.ToolName != toolAddComment || got.ActionKind != "write" || got.Status != "ok" {
		t.Fatalf("unexpected log basics: tool=%q kind=%q status=%q", got.ToolName, got.ActionKind, got.Status)
	}
	if got.ClientName != "Claude Code" || got.TokenName != "Claude Code · Acme" || got.TokenPrefix != "mul_abc12345" {
		t.Fatalf("unexpected log client/token: client=%q token=%q prefix=%q", got.ClientName, got.TokenName, got.TokenPrefix)
	}
	if got.TargetType != "comment" || got.TargetID != "22222222-2222-2222-2222-222222222222" {
		t.Fatalf("unexpected target: type=%q id=%q", got.TargetType, got.TargetID)
	}
	if got.IssueIdentifier != "ACM-42" || got.Summary != "Shipped via MCP" || got.IdempotencyKey != "idem-123" {
		t.Fatalf("unexpected meta: ident=%q summary=%q idem=%q", got.IssueIdentifier, got.Summary, got.IdempotencyKey)
	}

	// 2. Scope-denied write tool records status="denied" without touching backend.
	prevBackendCalls := len(seenLabels)
	deniedReq := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewBufferString(reqBody))
	deniedReq = deniedReq.WithContext(middleware.WithPersonalAccessToken(deniedReq.Context(), middleware.PATAuth{
		UserID:      "44444444-4444-4444-4444-444444444444",
		TokenName:   "Cursor · Acme",
		TokenPrefix: "mul_ro123456",
		Scopes:      []string{auth.PATScopeMCPRead},
		WorkspaceID: "11111111-1111-1111-1111-111111111111",
		AuthType:    "pat",
	}))
	deniedRec := httptest.NewRecorder()
	svc.ServeHTTP(deniedRec, deniedReq)
	if len(seenLabels) != prevBackendCalls {
		t.Fatalf("scope-denied call touched backend: got %d calls, want %d", len(seenLabels), prevBackendCalls)
	}
	if len(logged) != 2 {
		t.Fatalf("logged len = %d, want 2", len(logged))
	}
	deniedLog := logged[1]
	if deniedLog.Status != "denied" || deniedLog.ActionKind != "write" || deniedLog.IssueIdentifier != "ACM-42" || !deniedLog.WorkspaceID.Valid {
		t.Fatalf("unexpected denied log: %+v", deniedLog)
	}
}

// A create acts on no existing object, so an ID passed along with it is not
// the target of the call. Only the created object is.
func TestExtractCallMetadataCreateTargetsOnlyTheResult(t *testing.T) {
	const stray, created = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222"
	for tool, key := range map[string]string{toolCreateIssue: "issue", toolCreateDoc: "doc"} {
		args := map[string]any{"title": "Plan", "issue": stray, "doc_id": stray}
		if m := extractCallMetadata(tool, args, nil); m.TargetType != key || m.TargetID != "" || m.IssueID != "" || m.IssueIdentifier != "" || m.Summary != "Plan" {
			t.Errorf("failed %s: %+v", tool, m)
		}
		args["issue"] = "ABC-1"
		if m := extractCallMetadata(tool, args, nil); m.IssueIdentifier != "" {
			t.Errorf("failed %s with an identifier: %+v", tool, m)
		}
		if m := extractCallMetadata(tool, args, map[string]any{key: map[string]any{"id": created, "title": "Plan"}}); m.TargetID != created {
			t.Errorf("successful %s: %+v", tool, m)
		}
	}
}
