package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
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
	privateIssue := fx.Issue(t, "Secret task", dbfx.Cols{"project_id": privateProject})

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

	t.Run("issue label lifecycle", func(t *testing.T) {
		invoke := func(actor, slug, tool string, args map[string]any, wantError bool) map[string]any {
			t.Helper()
			status, result, failed := callMCP(actor, "/w/"+slug+"/mcp", map[string]any{
				"jsonrpc": "2.0", "id": 1, "method": "tools/call",
				"params": map[string]any{"name": tool, "arguments": args},
			})
			if status != http.StatusOK || failed != wantError {
				t.Fatalf("%s in %s: status=%d error=%v result=%v", tool, slug, status, failed, result)
			}
			return result
		}
		call := func(tool string, args map[string]any) map[string]any {
			t.Helper()
			return invoke(ownerRWToken, wsASlug, tool, args, false)
		}
		label := call("create_label", map[string]any{"name": "Blocked", "color": "#336699"})["label"].(map[string]any)
		id := label["id"].(string)
		hasLabel := func(args map[string]any) bool {
			for _, item := range call("list_labels", args)["labels"].([]any) {
				if item.(map[string]any)["id"] == id {
					return true
				}
			}
			return false
		}
		issue := map[string]any{"issue": issueIdent}
		call("attach_label", map[string]any{"issue": issueIdent, "label": "Blocked"})
		if !hasLabel(issue) {
			t.Fatal("attached label missing from issue")
		}
		fx.WorkspaceID = wsB
		issueB := fx.Issue(t, "Task in B")
		fx.WorkspaceID = wsA
		ownerB := mintScopedPATDirect(t, fx.UserID, []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}, wsB)
		labelB := invoke(ownerB, wsBSlug, "create_label", map[string]any{"name": "Blocked", "color": "#abcdef"}, false)["label"].(map[string]any)["id"].(string)
		invoke(ownerB, wsBSlug, "attach_label", map[string]any{"issue": issueB, "label": labelB}, false)

		invoke(ownerRWToken, wsASlug, "list_labels", map[string]any{"issue": issueB}, true)
		invoke(memberROToken, wsASlug, "list_labels", map[string]any{"issue": privateIssue}, true)
		for _, tool := range []string{"attach_label", "detach_label"} {
			invoke(ownerRWToken, wsASlug, tool, map[string]any{"issue": issueIdent, "label": labelB}, true)
		}
		checkOnlyLabel := func(result map[string]any, want string) {
			t.Helper()
			labels := result["labels"].([]any)
			if len(labels) != 1 || labels[0].(map[string]any)["id"] != want {
				t.Fatalf("expected only label %s, got %v", want, labels)
			}
		}
		checkOnlyLabel(call("list_labels", issue), id)
		checkOnlyLabel(invoke(ownerB, wsBSlug, "list_labels", map[string]any{"issue": issueB}, false), labelB)

		call("detach_label", map[string]any{"issue": issueIdent, "label": id})
		if hasLabel(issue) || !hasLabel(map[string]any{}) {
			t.Fatal("detach should remove only the link to the issue")
		}
	})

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

	// 6. update_issue with empty strings clears project_id and assignee fields cleanly (no 400).
	_, assignedIssue, assignErr := callMCP(ownerRWToken, "/w/"+wsASlug+"/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      10,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "update_issue",
			"arguments": map[string]any{
				"issue":         issueIdent,
				"assignee_type": "member",
				"assignee_id":   fx.UserID,
				"priority":      "high",
			},
		},
	})
	if assignErr {
		t.Fatalf("update_issue assign failed: %v", assignedIssue)
	}
	_, clearedIssue, clearErr := callMCP(ownerRWToken, "/w/"+wsASlug+"/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      11,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "update_issue",
			"arguments": map[string]any{
				"issue":         issueIdent,
				"project_id":    "",
				"assignee_type": "",
				"assignee_id":   "",
			},
		},
	})
	if clearErr {
		t.Fatalf("update_issue clear fields failed: %v", clearedIssue)
	}
	clearedMap := clearedIssue["issue"].(map[string]any)
	if clearedMap["project_id"] != nil || clearedMap["assignee_id"] != nil || clearedMap["assignee_type"] != nil {
		t.Fatalf("expected project_id/assignee_id/assignee_type cleared to nil, got %v", clearedMap)
	}

	// 7. list_issues with open_only=true still honors limit and priority filters (uses status_categories).
	fx.Issue(t, "Second high open task", dbfx.Cols{"priority": "high"})
	_, filteredIssues, filterErr := callMCP(ownerROToken, "/w/"+wsASlug+"/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      12,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "list_issues",
			"arguments": map[string]any{
				"open_only": true,
				"priority":  "high",
				"limit":     1,
			},
		},
	})
	if filterErr {
		t.Fatalf("list_issues open_only+priority+limit failed: %v", filteredIssues)
	}
	if got := filteredIssues["issues"].([]any); len(got) != 1 {
		t.Fatalf("expected limit=1 open high issue, got %d (%v)", len(got), got)
	}

	// 8. list_agents_and_squads preserves squad leader_id from real SquadResponse.
	rt := fx.Runtime(t, "MCP Test Runtime")
	leaderAgent := fx.Agent(t, "Squad Leader", rt)
	q := db.New(testPool)
	if _, err := q.CreateSquad(context.Background(), db.CreateSquadParams{
		WorkspaceID: parseUUID(wsA),
		Name:        "Core Engineering",
		LeaderID:    parseUUID(leaderAgent),
		CreatorID:   parseUUID(fx.UserID),
	}); err != nil {
		t.Fatalf("create squad: %v", err)
	}
	_, asPayload, asErr := callMCP(ownerROToken, "/w/"+wsASlug+"/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      13,
		"method":  "tools/call",
		"params":  map[string]any{"name": "list_agents_and_squads", "arguments": map[string]any{}},
	})
	if asErr {
		t.Fatalf("list_agents_and_squads failed: %v", asPayload)
	}
	squads := asPayload["squads"].([]any)
	if len(squads) == 0 || squads[0].(map[string]any)["leader_id"] != leaderAgent {
		t.Fatalf("expected squad leader_id=%q, got %v", leaderAgent, squads)
	}

	// 9. Workspace-bound full PAT isolation: cannot mint unrestricted tokens, cross Daemon workspaces, or cross WS workspaces.
	wsALockedFull := mintScopedPATDirect(t, fx.UserID, []string{auth.PATScopeFull}, wsA)

	// 9a. Cannot mint a new unrestricted PAT or session JWT.
	for _, tc := range []struct {
		path string
		body string
	}{
		{"/api/tokens", `{"name":"escalated"}`},
		{"/api/cli-token", `{}`},
		{"/api/cli-login-code", `{"code_challenge":"E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM"}`},
	} {
		req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Authorization", "Bearer "+wsALockedFull)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("workspace-locked full PAT on POST %s: status = %d, want 403 (body: %s)", tc.path, rec.Code, rec.Body.String())
		}
	}

	// 9b. Daemon routes: wsB denied (403), wsA allowed (200), /api/daemon/workspaces filtered to wsA only.
	reqDaemonB := httptest.NewRequest(http.MethodGet, "/api/daemon/workspaces/"+wsB+"/repos", nil)
	reqDaemonB.Header.Set("Authorization", "Bearer "+wsALockedFull)
	recDaemonB := httptest.NewRecorder()
	router.ServeHTTP(recDaemonB, reqDaemonB)
	if recDaemonB.Code != http.StatusForbidden {
		t.Fatalf("workspace-locked full PAT on daemon wsB: status = %d, want 403 (body: %s)", recDaemonB.Code, recDaemonB.Body.String())
	}

	reqDaemonA := httptest.NewRequest(http.MethodGet, "/api/daemon/workspaces/"+wsA+"/repos", nil)
	reqDaemonA.Header.Set("Authorization", "Bearer "+wsALockedFull)
	recDaemonA := httptest.NewRecorder()
	router.ServeHTTP(recDaemonA, reqDaemonA)
	if recDaemonA.Code != http.StatusOK {
		t.Fatalf("workspace-locked full PAT on daemon wsA: status = %d, want 200 (body: %s)", recDaemonA.Code, recDaemonA.Body.String())
	}

	reqDaemonList := httptest.NewRequest(http.MethodGet, "/api/daemon/workspaces", nil)
	reqDaemonList.Header.Set("Authorization", "Bearer "+wsALockedFull)
	recDaemonList := httptest.NewRecorder()
	router.ServeHTTP(recDaemonList, reqDaemonList)
	if recDaemonList.Code != http.StatusOK {
		t.Fatalf("daemon workspaces list status = %d, want 200", recDaemonList.Code)
	}
	var daemonWS []map[string]any
	_ = json.Unmarshal(recDaemonList.Body.Bytes(), &daemonWS)
	if len(daemonWS) != 1 || daemonWS[0]["id"] != wsA {
		t.Fatalf("expected daemon workspaces filtered to wsA only, got %v", daemonWS)
	}

	// 9c. WebSocket PAT resolver enforces workspace binding.
	pr := &patResolver{queries: q}
	if _, ok := pr.ResolveToken(context.Background(), wsALockedFull); ok {
		t.Fatal("ResolveToken without workspace must reject workspace-locked PAT")
	}
	if _, ok := pr.ResolveTokenForWorkspace(context.Background(), wsALockedFull, wsB); ok {
		t.Fatal("ResolveTokenForWorkspace must reject mismatched workspace wsB")
	}
	if uid, ok := pr.ResolveTokenForWorkspace(context.Background(), wsALockedFull, wsA); !ok || uid != fx.UserID {
		t.Fatalf("ResolveTokenForWorkspace(wsA) = (%q, %v), want (%q, true)", uid, ok, fx.UserID)
	}

	// 10. External MCP comment provenance + persisted MCP call logs (MUL-10961).
	signTestJWT := func(uid, email string) string {
		tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
			"sub":   uid,
			"email": email,
			"exp":   time.Now().Add(time.Hour).Unix(),
		}).SignedString(auth.JWTSecret())
		if err != nil {
			t.Fatalf("sign jwt: %v", err)
		}
		return tok
	}
	ownerJWT := signTestJWT(fx.UserID, "owner@example.test")
	memberJWT := signTestJWT(memberUser, "member@example.test")
	createdIssueID := createdIssue["issue"].(map[string]any)["id"].(string)

	namedMCPToken := mintNamedScopedPATDirect(t, fx.UserID, "Claude Code · Alpha", []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}, wsA)
	_, mcpCommentRes, mcpCommentErr := callMCP(namedMCPToken, "/w/"+wsASlug+"/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      20,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "add_comment",
			"arguments": map[string]any{
				"issue":           issueIdent,
				"content":         "External MCP review note",
				"idempotency_key": "idem-mul-10961",
			},
		},
	})
	if mcpCommentErr {
		t.Fatalf("named add_comment failed: %v", mcpCommentRes)
	}
	mcpComment := mcpCommentRes["comment"].(map[string]any)
	mcpCommentID := mcpComment["id"].(string)
	if mcpComment["actor_source"] != "mcp" || mcpComment["actor_source_label"] != "Claude Code" {
		t.Fatalf("MCP comment response provenance = (%v, %v), want (mcp, Claude Code)", mcpComment["actor_source"], mcpComment["actor_source_label"])
	}

	// Trigger an explicit read-only add_comment denial so we can assert it in ?status=failed.
	_, _, roCommentErr := callMCP(ownerROToken, "/w/"+wsASlug+"/mcp", map[string]any{
		"jsonrpc": "2.0",
		"id":      21,
		"method":  "tools/call",
		"params": map[string]any{
			"name": "add_comment",
			"arguments": map[string]any{
				"issue":   issueIdent,
				"content": "Should be denied",
			},
		},
	})
	if !roCommentErr {
		t.Fatal("expected read-only add_comment to be denied")
	}

	// Direct REST comment must NEVER accept a client-forged X-Actor-Source: mcp header.
	restCommentReq := httptest.NewRequest(http.MethodPost, "/api/issues/"+createdIssueID+"/comments", strings.NewReader(`{"content":"Human direct comment"}`))
	restCommentReq.Header.Set("Authorization", "Bearer "+ownerJWT)
	restCommentReq.Header.Set("X-Workspace-ID", wsA)
	restCommentReq.Header.Set("X-Actor-Source", "mcp")
	restCommentReq.Header.Set("Content-Type", "application/json")
	restCommentRec := httptest.NewRecorder()
	router.ServeHTTP(restCommentRec, restCommentReq)
	if restCommentRec.Code != http.StatusCreated {
		t.Fatalf("direct REST comment status = %d, want 201 (body: %s)", restCommentRec.Code, restCommentRec.Body.String())
	}
	var restComment map[string]any
	_ = json.Unmarshal(restCommentRec.Body.Bytes(), &restComment)
	if restComment["actor_source"] != nil || restComment["actor_source_label"] != nil {
		t.Fatalf("forged REST comment must have nil provenance, got (%v, %v)", restComment["actor_source"], restComment["actor_source_label"])
	}

	// Timeline endpoint must expose actor_source/actor_source_label on the MCP comment only.
	tlReq := httptest.NewRequest(http.MethodGet, "/api/issues/"+createdIssueID+"/timeline", nil)
	tlReq.Header.Set("Authorization", "Bearer "+ownerJWT)
	tlReq.Header.Set("X-Workspace-ID", wsA)
	tlRec := httptest.NewRecorder()
	router.ServeHTTP(tlRec, tlReq)
	if tlRec.Code != http.StatusOK {
		t.Fatalf("timeline status = %d, want 200", tlRec.Code)
	}
	var tlEntries []map[string]any
	_ = json.Unmarshal(tlRec.Body.Bytes(), &tlEntries)
	foundMCPInTimeline := false
	for _, entry := range tlEntries {
		if entry["id"] == mcpCommentID {
			foundMCPInTimeline = true
			if entry["actor_source"] != "mcp" || entry["actor_source_label"] != "Claude Code" {
				t.Fatalf("timeline MCP comment provenance = (%v, %v), want (mcp, Claude Code)", entry["actor_source"], entry["actor_source_label"])
			}
		}
		if entry["id"] == restComment["id"] && entry["actor_source"] != nil {
			t.Fatalf("timeline REST comment unexpectedly had actor_source=%v", entry["actor_source"])
		}
	}
	if !foundMCPInTimeline {
		t.Fatalf("MCP comment %s missing from timeline", mcpCommentID)
	}

	// GET /api/mcp/logs returns persisted comment log + denied log for owner, filtered cleanly.
	logsReq := httptest.NewRequest(http.MethodGet, "/api/mcp/logs?comment_id="+mcpCommentID, nil)
	logsReq.Header.Set("Authorization", "Bearer "+ownerJWT)
	logsReq.Header.Set("X-Workspace-ID", wsA)
	logsRec := httptest.NewRecorder()
	router.ServeHTTP(logsRec, logsReq)
	if logsRec.Code != http.StatusOK {
		t.Fatalf("GET /api/mcp/logs status = %d, want 200 (body: %s)", logsRec.Code, logsRec.Body.String())
	}
	var logsResp struct {
		Logs    []map[string]any `json:"logs"`
		Clients []string         `json:"clients"`
	}
	if err := json.Unmarshal(logsRec.Body.Bytes(), &logsResp); err != nil {
		t.Fatalf("decode mcp logs: %v", err)
	}
	if len(logsResp.Logs) != 1 {
		t.Fatalf("expected 1 log for comment_id=%s, got %d (%v)", mcpCommentID, len(logsResp.Logs), logsResp.Logs)
	}
	logRow := logsResp.Logs[0]
	if logRow["tool_name"] != "add_comment" || logRow["target_type"] != "comment" || logRow["target_id"] != mcpCommentID || logRow["issue_identifier"] != issueIdent || logRow["status"] != "ok" || logRow["client_name"] != "Claude Code" || logRow["idempotency_key"] != "idem-mul-10961" {
		t.Fatalf("unexpected mcp_call_log row: %+v", logRow)
	}

	// Denied write call must appear under ?status=failed.
	failedLogsReq := httptest.NewRequest(http.MethodGet, "/api/mcp/logs?status=failed", nil)
	failedLogsReq.Header.Set("Authorization", "Bearer "+ownerJWT)
	failedLogsReq.Header.Set("X-Workspace-ID", wsA)
	failedLogsRec := httptest.NewRecorder()
	router.ServeHTTP(failedLogsRec, failedLogsReq)
	if failedLogsRec.Code != http.StatusOK {
		t.Fatalf("GET /api/mcp/logs?status=failed status = %d, want 200", failedLogsRec.Code)
	}
	var failedResp struct {
		Logs []map[string]any `json:"logs"`
	}
	_ = json.Unmarshal(failedLogsRec.Body.Bytes(), &failedResp)
	foundDenied := false
	for _, row := range failedResp.Logs {
		if row["status"] == "denied" && row["tool_name"] == "add_comment" {
			foundDenied = true
			break
		}
	}
	if !foundDenied {
		t.Fatalf("expected denied add_comment log in ?status=failed, got %v", failedResp.Logs)
	}

	// User isolation: another member in wsA sees only their own MCP calls and NEVER owner's logs.
	otherLogsReq := httptest.NewRequest(http.MethodGet, "/api/mcp/logs", nil)
	otherLogsReq.Header.Set("Authorization", "Bearer "+memberJWT)
	otherLogsReq.Header.Set("X-Workspace-ID", wsA)
	otherLogsRec := httptest.NewRecorder()
	router.ServeHTTP(otherLogsRec, otherLogsReq)
	if otherLogsRec.Code != http.StatusOK {
		t.Fatalf("member GET /api/mcp/logs status = %d, want 200", otherLogsRec.Code)
	}
	var otherLogsResp struct {
		Logs []map[string]any `json:"logs"`
	}
	_ = json.Unmarshal(otherLogsRec.Body.Bytes(), &otherLogsResp)
	for _, row := range otherLogsResp.Logs {
		if row["user_id"] != memberUser {
			t.Fatalf("member saw log belonging to user %v, want only %s", row["user_id"], memberUser)
		}
		if row["target_id"] == mcpCommentID {
			t.Fatalf("member saw owner's add_comment log %s", mcpCommentID)
		}
	}

	otherCommentLogReq := httptest.NewRequest(http.MethodGet, "/api/mcp/logs?comment_id="+mcpCommentID, nil)
	otherCommentLogReq.Header.Set("Authorization", "Bearer "+memberJWT)
	otherCommentLogReq.Header.Set("X-Workspace-ID", wsA)
	otherCommentLogRec := httptest.NewRecorder()
	router.ServeHTTP(otherCommentLogRec, otherCommentLogReq)
	if otherCommentLogRec.Code != http.StatusOK {
		t.Fatalf("member GET /api/mcp/logs?comment_id status = %d, want 200", otherCommentLogRec.Code)
	}
	var otherCommentLogs struct {
		Logs []map[string]any `json:"logs"`
	}
	_ = json.Unmarshal(otherCommentLogRec.Body.Bytes(), &otherCommentLogs)
	if len(otherCommentLogs.Logs) != 0 {
		t.Fatalf("member saw %d logs for owner's comment_id, want 0", len(otherCommentLogs.Logs))
	}

	// MCP-scoped PAT must be rejected (403) on GET /api/mcp/logs.
	patLogsReq := httptest.NewRequest(http.MethodGet, "/api/mcp/logs", nil)
	patLogsReq.Header.Set("Authorization", "Bearer "+namedMCPToken)
	patLogsReq.Header.Set("X-Workspace-ID", wsA)
	patLogsRec := httptest.NewRecorder()
	router.ServeHTTP(patLogsRec, patLogsReq)
	if patLogsRec.Code != http.StatusForbidden {
		t.Fatalf("MCP-scoped PAT on GET /api/mcp/logs status = %d, want 403", patLogsRec.Code)
	}
}

func mintScopedPATDirect(t *testing.T, userID string, scopes []string, workspaceID string) string {
	return mintNamedScopedPATDirect(t, userID, "mcp-test-"+uuid.NewString()[:8], scopes, workspaceID)
}

func mintNamedScopedPATDirect(t *testing.T, userID string, name string, scopes []string, workspaceID string) string {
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
		Name:        name,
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
