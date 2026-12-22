package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/realtime"
	dbfx "github.com/multica-ai/multica/server/internal/testutil"
)

// Logs written by real MCP calls are read back through the logs API: a
// recorded target shows its details only while the reader can open it, in
// their own logs too.
func TestPublicMCPLogDetailsFollowCurrentAccess(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}

	fx := dbfx.New(testPool, testWorkspaceID, testUserID)
	slug := "mcp-logvis-" + uuid.NewString()[:8]
	fx.WorkspaceID = fx.Workspace(t, "MCP Log Visibility", slug)
	fx.Member(t, fx.WorkspaceID, fx.UserID, "owner")
	alice := fx.User(t, "Alice", "alice-logvis-"+uuid.NewString()+"@example.test")
	bob := fx.User(t, "Bob", "bob-logvis-"+uuid.NewString()+"@example.test")
	fx.Member(t, fx.WorkspaceID, alice, "member")
	fx.Member(t, fx.WorkspaceID, bob, "member")
	fx.Cleanup(t, `DELETE FROM mcp_call_log WHERE workspace_id = $1`, fx.WorkspaceID)

	project := fx.Project(t, "Private project", dbfx.Cols{"visibility": "private"})
	hiddenProject := fx.Project(t, "Hidden project", dbfx.Cols{"visibility": "private"})
	fx.InsertNoID(t, "project_member", dbfx.Cols{
		"workspace_id": fx.WorkspaceID, "project_id": project, "user_id": alice, "added_by": fx.UserID,
	}, "project_id = $1 AND user_id = $2", project, alice)
	issue := fx.Issue(t, "Quarterly reorg", dbfx.Cols{"project_id": project})
	hiddenIssue := fx.Issue(t, "Never shared", dbfx.Cols{"project_id": hiddenProject})

	router, _ := NewRouterWithOptions(testPool, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil, RouterOptions{})
	bearer := func(user string) string {
		token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
			"sub": user, "exp": time.Now().Add(time.Hour).Unix(),
		}).SignedString(auth.JWTSecret())
		if err != nil {
			t.Fatalf("sign jwt: %v", err)
		}
		return token
	}
	serve := func(method, path, token string, body any) *httptest.ResponseRecorder {
		t.Helper()
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Workspace-ID", fx.WorkspaceID)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}
	createDoc := func(user, title string) string {
		t.Helper()
		rec := serve(http.MethodPost, "/api/docs", bearer(user), map[string]any{"title": title, "visibility": "private"})
		var doc struct {
			ID string `json:"id"`
		}
		if rec.Code != http.StatusCreated || json.Unmarshal(rec.Body.Bytes(), &doc) != nil {
			t.Fatalf("create doc: %d %s", rec.Code, rec.Body)
		}
		fx.Cleanup(t, `DELETE FROM doc WHERE id = $1`, doc.ID)
		fx.Cleanup(t, `DELETE FROM doc_version WHERE doc_id = $1`, doc.ID)
		return doc.ID
	}
	bobDoc := createDoc(bob, "Bob private doc")
	createDoc(alice, "Alice private doc")

	alicePAT := mintScopedPATDirect(t, alice, []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}, fx.WorkspaceID)
	latest := func(user, scope string) handler.MCPCallLogResponse {
		t.Helper()
		rec := serve(http.MethodGet, "/api/mcp/logs?limit=1&scope="+scope, bearer(user), nil)
		var resp handler.ListMCPCallLogsResponse
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &resp) != nil || len(resp.Logs) != 1 {
			t.Fatalf("read logs: %d %s", rec.Code, rec.Body)
		}
		return resp.Logs[0]
	}
	// call runs one tool as Alice and returns the entry in her own logs.
	call := func(tool string, args map[string]any) handler.MCPCallLogResponse {
		t.Helper()
		rec := serve(http.MethodPost, "/w/"+slug+"/mcp", alicePAT, map[string]any{
			"jsonrpc": "2.0", "id": 1, "method": "tools/call",
			"params": map[string]any{"name": tool, "arguments": args},
		})
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: %d %s", tool, rec.Code, rec.Body)
		}
		log := latest(alice, "me")
		if log.ToolName != tool {
			t.Fatalf("latest log is %s, want %s", log.ToolName, tool)
		}
		return log
	}
	detailsHidden := func(l handler.MCPCallLogResponse) bool {
		return l.TargetID == "" && l.IssueID == nil && l.IssueIdentifier == "" && l.Summary == "" &&
			l.ErrorMessage == "" && l.IdempotencyKey == ""
	}

	// An ID the caller cannot open reads the same whether or not it exists.
	normalized := func(l handler.MCPCallLogResponse) handler.MCPCallLogResponse {
		l.ID, l.CreatedAt, l.DurationMs = "", "", 0
		return l
	}
	for _, tc := range []struct {
		tool, hiddenID string
		args           func(id string) map[string]any
	}{
		{"get_doc", bobDoc, func(id string) map[string]any { return map[string]any{"doc_id": id} }},
		{"get_issue", hiddenIssue, func(id string) map[string]any { return map[string]any{"issue": id} }},
		{"add_comment", hiddenIssue, func(id string) map[string]any {
			return map[string]any{"issue": id, "content": "hello", "idempotency_key": "k-1"}
		}},
	} {
		hidden, missing := call(tc.tool, tc.args(tc.hiddenID)), call(tc.tool, tc.args(uuid.NewString()))
		if hidden.Status != "error" || !detailsHidden(hidden) {
			t.Errorf("%s on a hidden target: %+v, want a failed call without details", tc.tool, hidden)
		}
		if !reflect.DeepEqual(normalized(hidden), normalized(missing)) {
			t.Errorf("%s: hidden target %+v differs from a missing one %+v", tc.tool, hidden, missing)
		}
	}

	// Losing access hides the title, and deleting the issue keeps it hidden.
	if l := call("get_issue", map[string]any{"issue": issue}); l.Summary != "Quarterly reorg" || l.TargetID != issue {
		t.Fatalf("log of a readable issue: %+v", l)
	}
	fx.Exec(t, `DELETE FROM project_member WHERE project_id = $1 AND user_id = $2`, project, alice)
	if l := latest(alice, "me"); !detailsHidden(l) {
		t.Errorf("own log after losing access: %+v", l)
	}
	fx.Exec(t, `DELETE FROM issue WHERE id = $1`, issue)
	if l := latest(alice, "me"); !detailsHidden(l) {
		t.Errorf("own log after losing access and deletion: %+v", l)
	}

	// A name that matches several projects fails with a list of them, which no
	// single target covers: the log keeps the name typed, not the list.
	for _, title := range []string{"Merger north", "Merger south"} {
		id := fx.Project(t, title, dbfx.Cols{"visibility": "private"})
		fx.InsertNoID(t, "project_member", dbfx.Cols{
			"workspace_id": fx.WorkspaceID, "project_id": id, "user_id": alice, "added_by": fx.UserID,
		}, "project_id = $1 AND user_id = $2", id, alice)
	}
	ambiguous := call("get_project_context", map[string]any{"project": "merger"})
	var recorded string
	if err := testPool.QueryRow(t.Context(), `SELECT error_message FROM mcp_call_log WHERE id = $1`, ambiguous.ID).Scan(&recorded); err != nil || !strings.Contains(recorded, "Merger north") {
		t.Fatalf("recorded error %q (%v), want the matching projects", recorded, err)
	}
	fx.Exec(t, `DELETE FROM project_member WHERE workspace_id = $1 AND user_id = $2`, fx.WorkspaceID, alice)
	for name, l := range map[string]handler.MCPCallLogResponse{"member": ambiguous, "former member": latest(alice, "me")} {
		if l.Status != "error" || l.Summary != "merger" || l.ErrorMessage != "" {
			t.Errorf("own log of an ambiguous project name as a %s: %+v", name, l)
		}
	}
	if l := call("get_project_context", map[string]any{"project": "nowhere"}); !strings.Contains(l.ErrorMessage, "not found") {
		t.Errorf("own log of an unknown project name: %+v", l)
	}

	// A call without a target keeps its error for the caller. Others see the
	// failed call but not the text, which counts the caller's private docs.
	own := call("list_docs", map[string]any{"scope": "private", "offset": 99, "idempotency_key": "k-2"})
	if own.Status != "error" || !strings.Contains(own.ErrorMessage, "1 docs") || own.IdempotencyKey != "k-2" {
		t.Errorf("own list_docs log: %+v", own)
	}
	if l := latest(fx.UserID, "workspace"); l.ID != own.ID || l.Status != "error" || l.ErrorMessage != "" || l.IdempotencyKey != "" {
		t.Errorf("owner view of a member's list_docs error: %+v", l)
	}
	own = call("search", map[string]any{"query": "pricing"})
	if own.Summary != "pricing" {
		t.Errorf("own search log: %+v", own)
	}
	if l := latest(fx.UserID, "workspace"); l.ID != own.ID || l.Summary != "pricing" {
		t.Errorf("owner view of a member's search: %+v", l)
	}
}
