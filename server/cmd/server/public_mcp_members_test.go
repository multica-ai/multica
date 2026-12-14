package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/realtime"
	dbfx "github.com/multica-ai/multica/server/internal/testutil"
)

func TestPublicMCPListMembersAssignmentAndVisibility(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}
	f := dbfx.New(testPool, testWorkspaceID, testUserID)
	slug := "mcp-members-" + uuid.NewString()[:8]
	f.WorkspaceID = f.Workspace(t, "MCP member discovery", slug)
	f.Member(t, f.WorkspaceID, f.UserID, "owner")
	member := f.User(t, "Assignment Target", "target-"+uuid.NewString()+"@example.test")
	memberRow := f.Member(t, f.WorkspaceID, member, "member")
	guest := f.User(t, "Guest Caller", "guest-"+uuid.NewString()+"@example.test")
	shared := f.User(t, "Shared Guest", "shared-"+uuid.NewString()+"@example.test")
	hidden := f.User(t, "Hidden Guest", "hidden-"+uuid.NewString()+"@example.test")
	for _, user := range []string{guest, shared, hidden} {
		f.Member(t, f.WorkspaceID, user, "guest")
	}
	project := f.Project(t, "Shared guest project")
	otherProject := f.Project(t, "Other guest project")
	for _, entry := range []struct{ user, project string }{{guest, project}, {shared, project}, {hidden, otherProject}} {
		f.InsertNoID(t, "project_member", dbfx.Cols{
			"workspace_id": f.WorkspaceID, "project_id": entry.project,
			"user_id": entry.user, "added_by": f.UserID,
		}, "workspace_id = $1 AND project_id = $2 AND user_id = $3", f.WorkspaceID, entry.project, entry.user)
	}
	// API calls create these rows outside the fixture builders.
	f.Cleanup(t, `DELETE FROM issue WHERE workspace_id = $1`, f.WorkspaceID)
	f.Cleanup(t, `DELETE FROM activity_log WHERE workspace_id = $1`, f.WorkspaceID)
	f.Cleanup(t, `DELETE FROM mcp_call_log WHERE workspace_id = $1`, f.WorkspaceID)
	router, _ := NewRouterWithOptions(testPool, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil, RouterOptions{})
	ownerRead := mintScopedPATDirect(t, f.UserID, []string{auth.PATScopeMCPRead}, f.WorkspaceID)
	ownerWrite := mintScopedPATDirect(t, f.UserID, []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}, f.WorkspaceID)
	guestRead := mintScopedPATDirect(t, guest, []string{auth.PATScopeMCPRead}, f.WorkspaceID)
	call := func(token, tool string, args map[string]any) (map[string]any, bool) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": tool, "arguments": args}})
		req := httptest.NewRequest(http.MethodPost, "/w/"+slug+"/mcp", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var envelope struct {
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &envelope) != nil || len(envelope.Result.Content) == 0 {
			t.Fatalf("MCP response: %d %s", rec.Code, rec.Body.String())
		}
		if envelope.Result.IsError {
			return nil, true
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(envelope.Result.Content[0].Text), &payload); err != nil {
			t.Fatal(err)
		}
		return payload, false
	}
	payload, failed := call(ownerRead, "list_members", map[string]any{"query": "assignment target"})
	if failed {
		t.Fatal("member discovery failed")
	}
	members := payload["members"].([]any)
	if len(members) != 1 {
		t.Fatalf("filtered members=%v", members)
	}
	found := members[0].(map[string]any)
	if found["user_id"] != member || found["user_id"] == memberRow || len(found) != 4 {
		t.Fatalf("member projection=%v", found)
	}
	created, failed := call(ownerWrite, "create_issue", map[string]any{"title": "Human-assigned MCP task", "status": "backlog", "assignee_type": "member", "assignee_id": found["user_id"]})
	if failed {
		t.Fatal("assignment with discovered user_id failed")
	}
	issue := created["issue"].(map[string]any)
	if issue["assignee_id"] != member || issue["assignee_type"] != "member" {
		t.Fatalf("assigned issue=%v", issue)
	}
	_, failed = call(ownerRead, "create_issue", map[string]any{"title": "Read-only must not write"})
	if !failed {
		t.Fatal("read-only token created issue")
	}
	visible, failed := call(guestRead, "list_members", map[string]any{})
	if failed {
		t.Fatal("guest discovery failed")
	}
	seen := map[string]bool{}
	for _, raw := range visible["members"].([]any) {
		row := raw.(map[string]any)
		seen[row["user_id"].(string)] = true
		if len(row) != 4 {
			t.Fatalf("unexpected guest-visible fields=%v", row)
		}
	}
	if !seen[guest] || !seen[shared] || !seen[member] || seen[hidden] {
		t.Fatalf("guest visibility=%v", seen)
	}
	_, failed = call(ownerRead, "list_members", map[string]any{"workspace": "unrelated-workspace"})
	if !failed {
		t.Fatal("workspace-bound token escaped its workspace")
	}
}
