package publicmcp

import (
	"bytes"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/middleware"
)

type recordedCall struct {
	Method      string
	Path        string
	Query       string
	ActorSource string
	UserID      string
	WorkspaceID string
	IdemKey     string
	Body        map[string]any
}

func newFakeBackend(t *testing.T, calls *[]recordedCall) http.Handler {
	t.Helper()
	var mu sync.Mutex
	r := chi.NewRouter()
	record := func(req *http.Request) map[string]any {
		var body map[string]any
		_ = json.NewDecoder(req.Body).Decode(&body)
		mu.Lock()
		*calls = append(*calls, recordedCall{
			Method:      req.Method,
			Path:        req.URL.Path,
			Query:       req.URL.RawQuery,
			ActorSource: req.Header.Get("X-Actor-Source"),
			UserID:      req.Header.Get("X-User-ID"),
			WorkspaceID: req.Header.Get("X-Workspace-ID"),
			IdemKey:     req.Header.Get("Idempotency-Key"),
			Body:        body,
		})
		mu.Unlock()
		return body
	}
	writeJSON := func(w http.ResponseWriter, status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(v)
	}

	r.Get("/api/workspaces", func(w http.ResponseWriter, req *http.Request) {
		record(req)
		writeJSON(w, http.StatusOK, []map[string]any{
			{"id": "ws-1", "name": "Acme", "slug": "acme", "issue_prefix": "ACM"},
			{"id": "ws-2", "name": "Beta", "slug": "beta", "issue_prefix": "BET"},
		})
	})
	r.Get("/api/workspaces/{id}/members", func(w http.ResponseWriter, req *http.Request) {
		record(req)
		writeJSON(w, http.StatusOK, []map[string]any{
			{
				"id":          "member-row-1",
				"user_id":     "user-1",
				"name":        "Alice",
				"email":       "alice@example.test",
				"role":        "owner",
				"project_ids": []string{"secret-project"},
			},
		})
	})

	r.Get("/api/issues/search", func(w http.ResponseWriter, req *http.Request) {
		record(req)
		resp := map[string]any{
			"issues": []map[string]any{
				{"id": "iss-1", "identifier": "ACM-42", "title": "MCP support", "status": "in_progress"},
			},
		}
		if q := req.URL.Query(); q.Get("q") == "slow comments" && q.Get("allow_partial") == "true" {
			resp["comments_incomplete"] = true
		}
		writeJSON(w, http.StatusOK, resp)
	})
	r.Get("/api/docs/search", func(w http.ResponseWriter, req *http.Request) {
		record(req)
		writeJSON(w, http.StatusOK, map[string]any{
			"docs": []map[string]any{
				{"id": "11111111-1111-1111-1111-111111111111", "title": "Architecture", "visibility": "workspace", "revision": 3, "match_source": "title"},
			},
		})
	})
	r.Get("/api/projects/search", func(w http.ResponseWriter, req *http.Request) {
		record(req)
		writeJSON(w, http.StatusOK, map[string]any{
			"projects": []map[string]any{
				{"id": "proj-1", "title": "Platform MCP", "status": "in_progress", "issue_count": 5, "done_count": 2},
			},
		})
	})
	r.Get("/api/projects", func(w http.ResponseWriter, req *http.Request) {
		record(req)
		writeJSON(w, http.StatusOK, map[string]any{
			"projects": []map[string]any{
				{"id": "proj-1", "title": "Platform MCP", "status": "in_progress"},
			},
		})
	})
	r.Get("/api/projects/{id}", func(w http.ResponseWriter, req *http.Request) {
		record(req)
		if chi.URLParam(req, "id") != "proj-1" {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "project not found"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":          "proj-1",
			"title":       "Platform MCP",
			"description": "See [Architecture](mention://doc/11111111-1111-1111-1111-111111111111)",
			"status":      "in_progress",
		})
	})
	r.Get("/api/projects/{id}/resources", func(w http.ResponseWriter, req *http.Request) {
		record(req)
		writeJSON(w, http.StatusOK, map[string]any{
			"resources": []map[string]any{
				{"id": "res-1", "type": "github_repo", "name": "multica-ai/multica"},
			},
			"total": 1,
		})
	})
	r.Get("/api/issues", func(w http.ResponseWriter, req *http.Request) {
		record(req)
		writeJSON(w, http.StatusOK, map[string]any{
			"issues": []map[string]any{
				{"id": "iss-1", "identifier": "ACM-42", "title": "MCP support", "status": "in_progress", "project_id": "proj-1"},
			},
			"total": 1,
		})
	})
	r.Post("/api/issues", func(w http.ResponseWriter, req *http.Request) {
		body := record(req)
		writeJSON(w, http.StatusCreated, map[string]any{
			"id":            "iss-99",
			"identifier":    "ACM-99",
			"title":         body["title"],
			"assignee_type": body["assignee_type"],
			"assignee_id":   body["assignee_id"],
		})
	})
	r.Get("/api/issues/{id}", func(w http.ResponseWriter, req *http.Request) {
		record(req)
		issue := map[string]any{
			"id":         "iss-1",
			"identifier": "ACM-42",
			"title":      "MCP support",
			"status":     "in_progress",
		}
		if req.URL.Query().Get("include") == "pinned_comments" {
			issue["pinned_comments"] = []map[string]any{
				{"id": "c-pin", "content": "Decision: ship M1"},
			}
		}
		writeJSON(w, http.StatusOK, issue)
	})
	r.Put("/api/issues/{id}", func(w http.ResponseWriter, req *http.Request) {
		body := record(req)
		writeJSON(w, http.StatusOK, map[string]any{
			"id":         "iss-1",
			"identifier": "ACM-42",
			"status":     body["status"],
		})
	})
	r.Post("/api/issues/{id}/description/edits", func(w http.ResponseWriter, req *http.Request) {
		body := record(req)
		// The issue is at revision 3; edits bump it to 4.
		if rev, ok := body["expected_revision"]; ok && rev != float64(3) {
			writeJSON(w, http.StatusConflict, map[string]any{
				"code": "revision_conflict", "error": "issue changed since it was read", "current_revision": 3,
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"id":          "iss-1",
			"identifier":  "ACM-42",
			"description": "updated via edits",
			"revision":    4,
		})
	})
	r.Get("/api/issues/{id}/comments", func(w http.ResponseWriter, req *http.Request) {
		record(req)
		writeJSON(w, http.StatusOK, []map[string]any{
			{"id": "c-1", "content": "Thread root", "reply_count": 2},
		})
	})
	r.Post("/api/issues/{id}/comments", func(w http.ResponseWriter, req *http.Request) {
		body := record(req)
		writeJSON(w, http.StatusCreated, map[string]any{
			"id":        "c-new",
			"content":   body["content"],
			"parent_id": body["parent_id"],
		})
	})
	r.Get("/api/docs", func(w http.ResponseWriter, req *http.Request) {
		record(req)
		writeJSON(w, http.StatusOK, map[string]any{
			"folders": []any{},
			"docs": []map[string]any{
				{"id": "11111111-1111-1111-1111-111111111111", "title": "Architecture", "visibility": "workspace"},
			},
		})
	})
	r.Post("/api/docs", func(w http.ResponseWriter, req *http.Request) {
		body := record(req)
		writeJSON(w, http.StatusCreated, map[string]any{
			"id":       "doc-new",
			"title":    body["title"],
			"content":  body["content"],
			"revision": 1,
		})
	})
	r.Get("/api/docs/{id}", func(w http.ResponseWriter, req *http.Request) {
		record(req)
		writeJSON(w, http.StatusOK, map[string]any{
			"id":       chi.URLParam(req, "id"),
			"title":    "Architecture",
			"content":  "# Architecture\nDetails here.",
			"revision": 3,
		})
	})
	r.Patch("/api/docs/{id}", func(w http.ResponseWriter, req *http.Request) {
		body := record(req)
		writeJSON(w, http.StatusOK, map[string]any{
			"id":       chi.URLParam(req, "id"),
			"title":    body["title"],
			"content":  body["content"],
			"revision": 4,
		})
	})
	r.Post("/api/docs/{id}/edits", func(w http.ResponseWriter, req *http.Request) {
		record(req)
		writeJSON(w, http.StatusOK, map[string]any{
			"id":       chi.URLParam(req, "id"),
			"title":    "Architecture",
			"content":  "# Architecture\nUpdated.",
			"revision": 4,
		})
	})
	r.Get("/api/agents", func(w http.ResponseWriter, req *http.Request) {
		record(req)
		writeJSON(w, http.StatusOK, []map[string]any{
			{"id": "ag-1", "name": "Coder", "status": "idle", "custom_env": map[string]string{"SECRET": "should-not-leak"}},
		})
	})
	r.Get("/api/squads", func(w http.ResponseWriter, req *http.Request) {
		record(req)
		writeJSON(w, http.StatusOK, []map[string]any{
			{"id": "sq-1", "name": "Engineering Squad", "leader_id": "ag-0", "member_count": 4},
		})
	})

	return r
}

func postMCP(t *testing.T, svc *Service, path string, pat middleware.PATAuth, body any) *httptest.ResponseRecorder {
	t.Helper()
	return postMCPWithHeader(t, svc, path, pat, nil, body)
}

func postMCPWithHeader(t *testing.T, svc *Service, path string, pat middleware.PATAuth, header http.Header, body any) *httptest.ResponseRecorder {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal rpc: %v", err)
	}
	r := chi.NewRouter()
	r.Handle("/mcp", svc)
	r.Handle("/w/{slug}/mcp", svc)

	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range header {
		req.Header[k] = v
	}
	req = req.WithContext(middleware.WithPersonalAccessToken(req.Context(), pat))

	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	return rec
}

func decodeToolPayload(t *testing.T, rec *httptest.ResponseRecorder) (map[string]any, bool) {
	t.Helper()
	if rec.Code != http.StatusOK {
		t.Fatalf("HTTP status = %d, want 200 (body: %s)", rec.Code, rec.Body.String())
	}
	var rpc struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
		Error *rpcError `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &rpc); err != nil {
		t.Fatalf("unmarshal rpc response: %v (body: %s)", err, rec.Body.String())
	}
	if rpc.Error != nil {
		t.Fatalf("unexpected JSON-RPC error: %+v", rpc.Error)
	}
	if len(rpc.Result.Content) == 0 {
		t.Fatalf("empty tool content")
	}
	if rpc.Result.IsError {
		return map[string]any{"error": rpc.Result.Content[0].Text}, true
	}
	var payload map[string]any
	if err := json.Unmarshal([]byte(rpc.Result.Content[0].Text), &payload); err != nil {
		t.Fatalf("unmarshal tool text JSON: %v (text: %s)", err, rpc.Result.Content[0].Text)
	}
	return payload, false
}

func TestInitializeAndProtocolNegotiation(t *testing.T) {
	var calls []recordedCall
	svc := New(Config{Backend: newFakeBackend(t, &calls), AppURL: "https://multica.ai"})
	pat := middleware.PATAuth{UserID: "user-1", TokenPrefix: "mul_test1234", Scopes: []string{auth.PATScopeMCPRead}}

	rec := postMCP(t, svc, "/mcp", pat, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"protocolVersion": "2025-11-25",
			"clientInfo":      map[string]any{"name": "codex", "version": "1.0"},
		},
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var resp struct {
		Result struct {
			ProtocolVersion string `json:"protocolVersion"`
			ServerInfo      struct {
				Name string `json:"name"`
			} `json:"serverInfo"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if resp.Result.ProtocolVersion != "2025-11-25" {
		t.Fatalf("protocolVersion = %q, want 2025-11-25", resp.Result.ProtocolVersion)
	}
	if resp.Result.ServerInfo.Name != "multica" {
		t.Fatalf("serverInfo.name = %q, want multica", resp.Result.ServerInfo.Name)
	}
}

func TestNotificationsReturnAccepted(t *testing.T) {
	var calls []recordedCall
	svc := New(Config{Backend: newFakeBackend(t, &calls)})
	pat := middleware.PATAuth{UserID: "user-1", Scopes: []string{auth.PATScopeMCPRead}}

	rec := postMCP(t, svc, "/mcp", pat, map[string]any{
		"jsonrpc": "2.0",
		"method":  "notifications/initialized",
	})
	if rec.Code != http.StatusAccepted {
		t.Fatalf("notification status = %d, want 202", rec.Code)
	}
}

func TestMethodNotAllowedOnGet(t *testing.T) {
	var calls []recordedCall
	svc := New(Config{Backend: newFakeBackend(t, &calls)})
	req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	rec := httptest.NewRecorder()
	svc.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET status = %d, want 405", rec.Code)
	}
}

func TestReadOnlyScopeHidesAndDeniesWriteTools(t *testing.T) {
	var calls []recordedCall
	svc := New(Config{Backend: newFakeBackend(t, &calls)})
	readOnlyPAT := middleware.PATAuth{
		UserID: "user-1",
		Scopes: []string{auth.PATScopeMCPRead},
	}

	// tools/list must expose only the 9 read tools.
	rec := postMCP(t, svc, "/mcp", readOnlyPAT, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/list",
	})
	var listResp struct {
		Result struct {
			Tools []struct {
				Name string `json:"name"`
			} `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listResp); err != nil {
		t.Fatalf("unmarshal tools/list: %v", err)
	}
	if len(listResp.Result.Tools) != 9 {
		t.Fatalf("read-only tools count = %d, want 9", len(listResp.Result.Tools))
	}
	for _, tool := range listResp.Result.Tools {
		if spec, _ := lookupTool(tool.Name); spec.write {
			t.Fatalf("write tool %q leaked in read-only tools/list", tool.Name)
		}
	}

	// Calling a write tool directly must be denied before hitting backend.
	for _, writeTool := range []string{toolCreateIssue, toolUpdateIssue, toolAddComment, toolCreateDoc, toolEditDoc} {
		rec := postMCP(t, svc, "/w/acme/mcp", readOnlyPAT, map[string]any{
			"jsonrpc": "2.0",
			"id":      2,
			"method":  "tools/call",
			"params": map[string]any{
				"name":      writeTool,
				"arguments": map[string]any{"title": "blocked", "issue": "ACM-42", "content": "hi", "doc_id": "d1"},
			},
		})
		payload, isErr := decodeToolPayload(t, rec)
		if !isErr {
			t.Fatalf("write tool %q unexpectedly succeeded with read-only token", writeTool)
		}
		if !strings.Contains(stringVal(payload["error"]), "mcp:write") {
			t.Fatalf("error = %q, want mention of mcp:write", payload["error"])
		}
	}
	if len(calls) != 0 {
		t.Fatalf("backend received %d calls for scope-denied tools, want 0", len(calls))
	}
}

func TestWorkspaceBindingPreventsCrossWorkspaceAccess(t *testing.T) {
	var calls []recordedCall
	svc := New(Config{Backend: newFakeBackend(t, &calls)})
	lockedPAT := middleware.PATAuth{
		UserID:      "user-1",
		Scopes:      []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite},
		WorkspaceID: "ws-1",
	}

	// Connecting to /w/beta/mcp with a PAT locked to ws-1 (acme) must fail.
	rec := postMCP(t, svc, "/w/beta/mcp", lockedPAT, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      toolListIssues,
			"arguments": map[string]any{},
		},
	})
	payload, isErr := decodeToolPayload(t, rec)
	if !isErr || !strings.Contains(stringVal(payload["error"]), "not accessible") {
		t.Fatalf("expected cross-workspace denial, got isErr=%v payload=%v", isErr, payload)
	}

	// Passing workspace="beta" on /mcp with a PAT locked to ws-1 must also fail.
	rec2 := postMCP(t, svc, "/mcp", lockedPAT, map[string]any{
		"jsonrpc": "2.0",
		"id":      2,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      toolListIssues,
			"arguments": map[string]any{"workspace": "beta"},
		},
	})
	payload2, isErr2 := decodeToolPayload(t, rec2)
	if !isErr2 || !strings.Contains(stringVal(payload2["error"]), "locked to workspace") {
		t.Fatalf("expected locked workspace denial, got isErr=%v payload=%v", isErr2, payload2)
	}

	// list_workspaces must only return the locked workspace.
	rec3 := postMCP(t, svc, "/mcp", lockedPAT, map[string]any{
		"jsonrpc": "2.0",
		"id":      3,
		"method":  "tools/call",
		"params": map[string]any{
			"name":      toolListWorkspaces,
			"arguments": map[string]any{},
		},
	})
	payload3, isErr3 := decodeToolPayload(t, rec3)
	if isErr3 {
		t.Fatalf("list_workspaces failed: %v", payload3)
	}
	wsList, _ := payload3["workspaces"].([]any)
	if len(wsList) != 1 {
		t.Fatalf("locked list_workspaces len = %d, want 1", len(wsList))
	}
}

// `multica mcp --workspace <slug>` connects to /w/{slug}/mcp and locks the
// connection; `--workspace <uuid>` only sends X-Workspace-ID, which is a
// default that a tool's workspace argument can override within the token's
// scope. A workspace-scoped token stays locked either way.
func TestWorkspaceSelectorLockVersusDefault(t *testing.T) {
	unscopedPAT := middleware.PATAuth{
		UserID: "user-1",
		Scopes: []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite},
	}
	scopedPAT := unscopedPAT
	scopedPAT.WorkspaceID = "ws-1"
	uuidHeader := http.Header{"X-Workspace-Id": []string{"ws-2"}}

	listIssues := func(t *testing.T, path string, pat middleware.PATAuth, header http.Header, args map[string]any) (map[string]any, bool, string) {
		t.Helper()
		var calls []recordedCall
		svc := New(Config{Backend: newFakeBackend(t, &calls)})
		rec := postMCPWithHeader(t, svc, path, pat, header, map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params":  map[string]any{"name": toolListIssues, "arguments": args},
		})
		payload, isErr := decodeToolPayload(t, rec)
		for _, c := range calls {
			if c.Path == "/api/issues" {
				return payload, isErr, c.WorkspaceID
			}
		}
		return payload, isErr, ""
	}

	t.Run("slug URL locks an unscoped token", func(t *testing.T) {
		payload, isErr, _ := listIssues(t, "/w/acme/mcp", unscopedPAT, nil, map[string]any{"workspace": "beta"})
		if !isErr || !strings.Contains(stringVal(payload["error"]), "locked to workspace") {
			t.Fatalf("expected locked workspace denial, got isErr=%v payload=%v", isErr, payload)
		}
	})

	t.Run("UUID header is the default when no argument is passed", func(t *testing.T) {
		payload, isErr, ws := listIssues(t, "/mcp", unscopedPAT, uuidHeader, map[string]any{})
		if isErr || ws != "ws-2" {
			t.Fatalf("workspace = %q, want ws-2 (isErr=%v payload=%v)", ws, isErr, payload)
		}
	})

	t.Run("tool argument overrides the UUID header for an unscoped token", func(t *testing.T) {
		payload, isErr, ws := listIssues(t, "/mcp", unscopedPAT, uuidHeader, map[string]any{"workspace": "acme"})
		if isErr || ws != "ws-1" {
			t.Fatalf("workspace = %q, want ws-1 (isErr=%v payload=%v)", ws, isErr, payload)
		}
	})

	t.Run("workspace-scoped token ignores the UUID header and rejects other workspaces", func(t *testing.T) {
		payload, isErr, ws := listIssues(t, "/mcp", scopedPAT, uuidHeader, map[string]any{})
		if isErr || ws != "ws-1" {
			t.Fatalf("workspace = %q, want ws-1 (isErr=%v payload=%v)", ws, isErr, payload)
		}
		payload, isErr, _ = listIssues(t, "/mcp", scopedPAT, uuidHeader, map[string]any{"workspace": "beta"})
		if !isErr || !strings.Contains(stringVal(payload["error"]), "locked to workspace") {
			t.Fatalf("expected locked workspace denial, got isErr=%v payload=%v", isErr, payload)
		}
	})
}

func TestCreateIssueDates(t *testing.T) {
	schema := toolIndex[toolCreateIssue].definition["inputSchema"].(map[string]any)
	props := schema["properties"].(map[string]any)
	for _, field := range []string{"start_date", "due_date"} {
		prop, _ := props[field].(map[string]any)
		if prop["type"] != "string" || slices.Contains(schema["required"].([]string), field) {
			t.Errorf("create_issue should expose %s as an optional string", field)
		}
	}

	for _, tc := range []struct {
		name string
		args map[string]any
	}{
		{"start only", map[string]any{"title": "Plan", "start_date": "2026-03-02"}},
		{"both dates", map[string]any{"title": "Plan", "start_date": "2026-03-02", "due_date": "2026-03-06"}},
		{"due only", map[string]any{"title": "Plan", "due_date": "2026-03-06"}},
		{"no dates", map[string]any{"title": "Plan"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls []recordedCall
			svc := New(Config{Backend: newFakeBackend(t, &calls)})
			pat := middleware.PATAuth{UserID: "user-1", Scopes: []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}}
			rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
				"jsonrpc": "2.0", "id": 1, "method": "tools/call",
				"params": map[string]any{"name": toolCreateIssue, "arguments": tc.args},
			})
			if result, failed := decodeToolPayload(t, rec); failed {
				t.Fatalf("create_issue failed: %v", result)
			}
			var creates int
			for _, call := range calls {
				if call.Method == http.MethodPost && call.Path == "/api/issues" {
					creates++
					if !maps.Equal(call.Body, tc.args) {
						t.Errorf("create body = %v, want %v", call.Body, tc.args)
					}
				}
			}
			if creates != 1 {
				t.Fatalf("got %d POST /api/issues calls, want 1", creates)
			}
		})
	}
}

func TestAll14ToolsHappyPathAndActorStamp(t *testing.T) {
	var calls []recordedCall
	svc := New(Config{Backend: newFakeBackend(t, &calls), AppURL: "https://multica.ai"})
	rwPAT := middleware.PATAuth{
		UserID:      "user-1",
		TokenPrefix: "mul_rw123456",
		Scopes:      []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite},
	}

	// 1. tools/list returns all 14 tools
	rec := postMCP(t, svc, "/w/acme/mcp", rwPAT, map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	var listResp struct {
		Result struct {
			Tools []any `json:"tools"`
		} `json:"result"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &listResp)
	if len(listResp.Result.Tools) != 14 {
		t.Fatalf("tools/list count = %d, want 14", len(listResp.Result.Tools))
	}

	callTool := func(name string, args map[string]any) map[string]any {
		t.Helper()
		rec := postMCP(t, svc, "/w/acme/mcp", rwPAT, map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params":  map[string]any{"name": name, "arguments": args},
		})
		payload, isErr := decodeToolPayload(t, rec)
		if isErr {
			t.Fatalf("tool %s returned error: %v", name, payload)
		}
		return payload
	}

	// 2. search
	searchRes := callTool(toolSearch, map[string]any{"query": "MCP"})
	if len(searchRes["issues"].([]any)) != 1 || len(searchRes["docs"].([]any)) != 1 || len(searchRes["projects"].([]any)) != 1 {
		t.Fatalf("search unexpected result: %v", searchRes)
	}
	if got, present := searchRes["comments_incomplete"]; present {
		t.Fatalf("complete search reported comments_incomplete = %v", got)
	}
	if partialRes := callTool(toolSearch, map[string]any{"query": "slow comments"}); partialRes["comments_incomplete"] != true || len(partialRes["issues"].([]any)) != 1 {
		t.Fatalf("partial search did not report comments_incomplete: %v", partialRes)
	}

	// 3. get_project_context by name (resolves project + resources + linked doc + issues)
	projRes := callTool(toolGetProjectContext, map[string]any{"project": "Platform MCP"})
	if len(projRes["resources"].([]any)) != 1 || len(projRes["linked_docs"].([]any)) != 1 || len(projRes["issues"].([]any)) != 1 {
		t.Fatalf("get_project_context unexpected result: %v", projRes)
	}

	// 4. list_issues & 5. get_issue
	_ = callTool(toolListIssues, map[string]any{"status": "in_progress"})
	issueRes := callTool(toolGetIssue, map[string]any{"issue": "ACM-42"})
	issueMap := issueRes["issue"].(map[string]any)
	if issueMap["url"] != "https://multica.ai/acme/issues/ACM-42" {
		t.Fatalf("expected deep link on get_issue, got %v", issueMap["url"])
	}
	// Pinned comments ride on the issue read (MUL-11318) but are reported
	// beside the issue, as before.
	if pinned, _ := issueRes["pinned_comments"].([]any); len(pinned) != 1 || pinned[0].(map[string]any)["content"] != "Decision: ship M1" {
		t.Fatalf("get_issue pinned_comments = %v, want the pinned decision", issueRes["pinned_comments"])
	}
	if _, present := issueMap["pinned_comments"]; present {
		t.Fatalf("get_issue left pinned_comments inside the issue: %v", issueMap)
	}

	// 6. list_docs & 7. get_doc
	_ = callTool(toolListDocs, map[string]any{"scope": "workspace"})
	docRes := callTool(toolGetDoc, map[string]any{"doc_id": "11111111-1111-1111-1111-111111111111"})
	if docRes["doc"].(map[string]any)["url"] != "https://multica.ai/acme/docs/11111111-1111-1111-1111-111111111111" {
		t.Fatalf("expected deep link on get_doc, got %v", docRes["doc"])
	}

	// 8. list_agents_and_squads (must NOT leak custom_env, and must preserve squad leader_id!)
	asRes := callTool(toolListAgentsAndSquads, map[string]any{})
	agent0 := asRes["agents"].([]any)[0].(map[string]any)
	if _, leaked := agent0["custom_env"]; leaked {
		t.Fatalf("list_agents_and_squads leaked custom_env")
	}
	squad0 := asRes["squads"].([]any)[0].(map[string]any)
	if squad0["leader_id"] != "ag-0" {
		t.Fatalf("list_agents_and_squads squad leader_id = %v, want ag-0", squad0["leader_id"])
	}

	// 8b. list_members (must return current_user_id and compact fields without row id or project_ids)
	memRes := callTool(toolListMembers, map[string]any{})
	if memRes["current_user_id"] != "user-1" {
		t.Fatalf("list_members current_user_id = %v, want user-1", memRes["current_user_id"])
	}
	member0 := memRes["members"].([]any)[0].(map[string]any)
	if member0["user_id"] != "user-1" {
		t.Fatalf("list_members member0 user_id = %v, want user-1", member0["user_id"])
	}
	if _, leaked := member0["id"]; leaked {
		t.Fatalf("list_members leaked membership row id")
	}
	if _, leaked := member0["project_ids"]; leaked {
		t.Fatalf("list_members leaked project_ids")
	}

	// 9. create_issue
	created := callTool(toolCreateIssue, map[string]any{
		"title":         "Ship MCP",
		"assignee_type": "agent",
		"assignee_id":   "ag-1",
	})
	if created["issue"].(map[string]any)["identifier"] != "ACM-99" {
		t.Fatalf("unexpected create_issue result: %v", created)
	}

	// 10. update_issue with description_edits + status + empty-string field clears
	_ = callTool(toolUpdateIssue, map[string]any{
		"issue":             "ACM-42",
		"status":            "in_review",
		"project_id":        "",
		"assignee_id":       "",
		"assignee_type":     "",
		"description_edits": []map[string]any{{"old_text": "a", "new_text": "b"}},
	})

	// 11. add_comment with idempotency_key
	_ = callTool(toolAddComment, map[string]any{
		"issue":             "ACM-42",
		"content":           "Looks good",
		"parent_comment_id": "c-1",
		"idempotency_key":   "idem-123",
	})

	// 12. create_doc
	_ = callTool(toolCreateDoc, map[string]any{"title": "New Spec", "content": "# Spec"})

	// 13. edit_doc (find-and-replace) and edit_doc (base_revision)
	_ = callTool(toolEditDoc, map[string]any{
		"doc_id": "11111111-1111-1111-1111-111111111111",
		"edits":  []map[string]any{{"old_text": "Details here.", "new_text": "Updated."}},
	})
	_ = callTool(toolEditDoc, map[string]any{
		"doc_id":        "11111111-1111-1111-1111-111111111111",
		"content":       "Full replace",
		"base_revision": 4,
	})

	// Every backend invocation must carry X-Actor-Source: mcp and X-User-ID: user-1.
	if len(calls) == 0 {
		t.Fatal("expected backend calls")
	}
	foundIdem := false
	foundNullClear := false
	foundStatusCategories := false
	for _, c := range calls {
		if c.ActorSource != "mcp" {
			t.Fatalf("call %s %s had X-Actor-Source=%q, want mcp", c.Method, c.Path, c.ActorSource)
		}
		if c.UserID != "user-1" {
			t.Fatalf("call %s %s had X-User-ID=%q, want user-1", c.Method, c.Path, c.UserID)
		}
		if c.Path == "/api/issues/ACM-42/comments" && c.IdemKey == "idem-123" {
			foundIdem = true
		}
		if c.Method == http.MethodPut && c.Path == "/api/issues/ACM-42" {
			if v, ok := c.Body["project_id"]; ok && v == nil {
				if a, okA := c.Body["assignee_id"]; okA && a == nil {
					foundNullClear = true
				}
			}
		}
		if c.Method == http.MethodGet && c.Path == "/api/issues" && strings.Contains(c.Query, "status_categories=unstarted%2Cstarted") {
			foundStatusCategories = true
		}
	}
	if !foundIdem {
		t.Fatal("Idempotency-Key header was not forwarded on add_comment")
	}
	if !foundNullClear {
		t.Fatal("update_issue did not convert empty-string project_id/assignee_id to JSON null")
	}
	if !foundStatusCategories {
		t.Fatal("get_project_context did not use status_categories=unstarted,started for bounded open issues")
	}
}

func TestEditDocRefusesUnguardedFullOverwrite(t *testing.T) {
	var calls []recordedCall
	svc := New(Config{Backend: newFakeBackend(t, &calls)})
	rwPAT := middleware.PATAuth{
		UserID: "user-1",
		Scopes: []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite},
	}

	rec := postMCP(t, svc, "/w/acme/mcp", rwPAT, map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "tools/call",
		"params": map[string]any{
			"name": toolEditDoc,
			"arguments": map[string]any{
				"doc_id":  "11111111-1111-1111-1111-111111111111",
				"content": "overwrite without base_revision",
			},
		},
	})
	payload, isErr := decodeToolPayload(t, rec)
	if !isErr || !strings.Contains(stringVal(payload["error"]), "base_revision") {
		t.Fatalf("expected base_revision requirement error, got isErr=%v payload=%v", isErr, payload)
	}
}

func TestUpdateIssueDates(t *testing.T) {
	var calls []recordedCall
	svc := New(Config{Backend: newFakeBackend(t, &calls)})
	pat := middleware.PATAuth{UserID: "user-1", Scopes: []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}}
	schema := toolIndex[toolUpdateIssue].definition["inputSchema"].(map[string]any)
	props := schema["properties"].(map[string]any)
	required := schema["required"].([]string)

	t.Run("title and due date", func(t *testing.T) {
		rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": toolUpdateIssue, "arguments": map[string]any{
				"issue": "ACM-42", "title": "Check dates", "due_date": "2027-01-15",
			}},
		})
		if payload, isErr := decodeToolPayload(t, rec); isErr {
			t.Fatalf("update_issue failed: %v", payload)
		}
		puts := 0
		for _, call := range calls {
			if call.Method != http.MethodPut {
				continue
			}
			puts++
			if call.Path != "/api/issues/ACM-42" || len(call.Body) != 2 ||
				call.Body["title"] != "Check dates" || call.Body["due_date"] != "2027-01-15" {
				t.Fatalf("want only title and due_date in update, got %+v", call)
			}
		}
		if puts != 1 {
			t.Fatalf("got %d PUT requests, want one", puts)
		}
	})

	for _, field := range []string{"due_date", "start_date"} {
		t.Run(field, func(t *testing.T) {
			if slices.Contains(required, field) {
				t.Errorf("%s must be optional", field)
			}
			prop, _ := props[field].(map[string]any)
			types, _ := prop["type"].([]string)
			if !slices.Contains(types, "string") || !slices.Contains(types, "null") {
				t.Errorf("expected a nullable string in update_issue schema, got %v", prop)
			}
			for _, tc := range []struct {
				name        string
				input, want any
			}{
				{"set", "2026-12-20", "2026-12-20"},
				{"change", "2026-12-30", "2026-12-30"},
				{"clear-empty", "", nil},
				{"clear-null", nil, nil},
			} {
				t.Run(tc.name, func(t *testing.T) {
					calls = nil
					rec := postMCP(t, svc, "/w/acme/mcp", pat, map[string]any{
						"jsonrpc": "2.0", "id": 1, "method": "tools/call",
						"params": map[string]any{"name": toolUpdateIssue, "arguments": map[string]any{
							"issue": "ACM-42", field: tc.input,
						}},
					})
					if payload, isErr := decodeToolPayload(t, rec); isErr || len(calls) == 0 {
						t.Fatalf("update_issue failed: %v", payload)
					}
					got := calls[len(calls)-1]
					value, present := got.Body[field]
					if got.Method != http.MethodPut || got.Path != "/api/issues/ACM-42" ||
						!present || value != tc.want || len(got.Body) != 1 {
						t.Fatalf("want only %s=%v in update, got %+v", field, tc.want, got)
					}
				})
			}
		})
	}
}
