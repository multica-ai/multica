package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/realtime"
	dbfx "github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestPublicMCPEndToEndRoutesAndIsolation(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}

	fx := dbfx.New(testPool, testWorkspaceID, testUserID)
	wsASlug := "mcp-a-" + uuid.NewString()[:8]
	wsA := fx.Workspace(t, "MCP Workspace A", wsASlug)
	fx.Member(t, wsA, fx.UserID, "owner")

	wsBSlug := "mcp-b-" + uuid.NewString()[:8]
	wsB := fx.Workspace(t, "MCP Workspace B", wsBSlug)
	fx.Member(t, wsB, fx.UserID, "owner")

	// Second user who is a regular member of wsA and NOT a member of a private project.
	memberUser := fx.User(t, "MCP Member", "mcp-member-"+uuid.NewString()+"@example.test")
	fx.Member(t, wsA, memberUser, "member")

	fx.WorkspaceID = wsA
	publicProject := fx.Project(t, "Public Roadmap")
	privateProject := fx.Project(t, "Secret Project", dbfx.Cols{"visibility": "private"})
	fx.Issue(t, "Public task", dbfx.Cols{"project_id": publicProject})
	fx.Issue(t, "Secret task", dbfx.Cols{"project_id": privateProject})

	router, _ := NewRouterWithOptions(testPool, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil, RouterOptions{})

	ownerRWToken := mintScopedPATDirect(t, fx.UserID, []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}, wsA)
	ownerROToken := mintScopedPATDirect(t, fx.UserID, []string{auth.PATScopeMCPRead}, wsA)
	memberROToken := mintScopedPATDirect(t, memberUser, []string{auth.PATScopeMCPRead}, wsA)

	// 1. MCP-scoped PATs must be rejected on regular REST API routes and daemon routes.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/issues"},
		{http.MethodGet, "/api/tokens"},
		{http.MethodPost, "/api/tokens"},
		{http.MethodGet, "/api/cloud-billing/balance"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, nil)
		req.Header.Set("Authorization", "Bearer "+ownerRWToken)
		req.Header.Set("X-Workspace-ID", wsA)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("MCP-scoped PAT on %s %s: status = %d, want 403 (body: %s)", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}

	callMCP := func(token, path string, rpcBody map[string]any) (int, map[string]any, bool) {
		t.Helper()
		raw, _ := json.Marshal(rpcBody)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			return rec.Code, nil, true
		}
		var env struct {
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("unmarshal rpc: %v (%s)", err, rec.Body.String())
		}
		if len(env.Result.Content) == 0 {
			return rec.Code, nil, env.Result.IsError
		}
		if env.Result.IsError {
			return rec.Code, map[string]any{"error": env.Result.Content[0].Text}, true
		}
		var payload map[string]any
		_ = json.Unmarshal([]byte(env.Result.Content[0].Text), &payload)
		return rec.Code, payload, false
	}

	// 2. Workspace-locked PAT cannot access wsB via /w/{wsBSlug}/mcp.
	_, crossPayload, crossErr := callMCP(ownerRWToken, "/w/"+wsBSlug+"/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params":  map[string]any{"name": "list_issues", "arguments": map[string]any{}},
	})
	if !crossErr {
		t.Fatalf("expected cross-workspace denial, got payload=%v", crossPayload)
	}

	// 3. Read-only PAT can read project context and search, but cannot create issues.
	_, projPayload, projErr := callMCP(ownerROToken, "/w/"+wsASlug+"/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params":  map[string]any{"name": "get_project_context", "arguments": map[string]any{"project": "Public Roadmap"}},
	})
	if projErr {
		t.Fatalf("get_project_context failed: %v", projPayload)
	}
	if issues, _ := projPayload["issues"].([]any); len(issues) != 1 {
		t.Fatalf("expected 1 public project issue, got %v", projPayload["issues"])
	}

	_, writeBlocked, writeErr := callMCP(ownerROToken, "/w/"+wsASlug+"/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params":  map[string]any{"name": "create_issue", "arguments": map[string]any{"title": "Blocked"}},
	})
	if !writeErr || !strings.Contains(writeBlocked["error"].(string), "mcp:write") {
		t.Fatalf("expected mcp:write denial, got err=%v payload=%v", writeErr, writeBlocked)
	}

	// 4. Read-write PAT creates an issue, posts a comment, creates a doc, and edits the doc.
	_, createdIssue, createErr := callMCP(ownerRWToken, "/w/"+wsASlug+"/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      4,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "create_issue",
			"arguments": map[string]any{"title": "Created via MCP", "project_id": publicProject},
		},
	})
	if createErr {
		t.Fatalf("create_issue failed: %v", createdIssue)
	}
	issueIdent := createdIssue["issue"].(map[string]any)["identifier"].(string)

	_, addedComment, commentErr := callMCP(ownerRWToken, "/w/"+wsASlug+"/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      5,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "add_comment",
			"arguments": map[string]any{"issue": issueIdent, "content": "Conclusion from Codex", "idempotency_key": "mcp-idem-1"},
		},
	})
	if commentErr {
		t.Fatalf("add_comment failed: %v", addedComment)
	}

	_, createdDoc, docErr := callMCP(ownerRWToken, "/w/"+wsASlug+"/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      6,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      "create_doc",
			"arguments": map[string]any{"title": "MCP Spec", "content": "Initial draft line."},
		},
	})
	if docErr {
		t.Fatalf("create_doc failed: %v", createdDoc)
	}
	docID := createdDoc["doc"].(map[string]any)["id"].(string)

	_, editedDoc, editErr := callMCP(ownerRWToken, "/w/"+wsASlug+"/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      7,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "edit_doc",
			"arguments": map[string]any{
				"doc_id": docID,
				"edits":  []map[string]any{{"old_text": "Initial draft line.", "new_text": "Finalized via MCP."}},
			},
		},
	})
	if editErr {
		t.Fatalf("edit_doc failed: %v", editedDoc)
	}
	if editedDoc["doc"].(map[string]any)["content"] != "Finalized via MCP." {
		t.Fatalf("unexpected edited doc content: %v", editedDoc["doc"])
	}

	// 5. Private project isolation: non-member memberUser must NOT see Secret Project or Secret task over MCP.
	_, secretProjPayload, secretProjErr := callMCP(memberROToken, "/w/"+wsASlug+"/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      8,
		"method":  "tools/call",
		"params":  map[string]any{"name": "get_project_context", "arguments": map[string]any{"project": privateProject}},
	})
	if !secretProjErr {
		t.Fatalf("non-member unexpectedly read private project over MCP: %v", secretProjPayload)
	}

	_, memberIssuesPayload, memberIssuesErr := callMCP(memberROToken, "/w/"+wsASlug+"/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      9,
		"method":  "tools/call",
		"params":  map[string]any{"name": "list_issues", "arguments": map[string]any{}},
	})
	if memberIssuesErr {
		t.Fatalf("member list_issues failed: %v", memberIssuesPayload)
	}
	for _, raw := range memberIssuesPayload["issues"].([]any) {
		if raw.(map[string]any)["title"] == "Secret task" {
			t.Fatal("private project issue leaked to non-member via MCP list_issues")
		}
	}
}

func mintScopedPATDirect(t *testing.T, userID string, scopes []string, workspaceID string) string {
	t.Helper()
	raw, err := auth.GeneratePATToken()
	if err != nil {
		t.Fatalf("generate pat: %v", err)
	}
	prefix := raw
	if len(prefix) > 12 {
		prefix = prefix[:12]
	}
	params := db.CreatePersonalAccessTokenParams{
		UserID:      parseUUID(userID),
		Name:        "mcp-test-" + uuid.NewString()[:8],
		TokenHash:   auth.HashToken(raw),
		TokenPrefix: prefix,
		Scopes:      scopes,
	}
	if workspaceID != "" {
		params.WorkspaceID = parseUUID(workspaceID)
	}
	q := db.New(testPool)
	pat, err := q.CreatePersonalAccessToken(context.Background(), params)
	if err != nil {
		t.Fatalf("create pat: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM personal_access_token WHERE id = $1`, pat.ID)
	})
	return raw
}
