package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/realtime"
	dbfx "github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestPublicMCPListMembersAssignmentAndVisibility(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}

	fx := dbfx.New(testPool, testWorkspaceID, testUserID)
	slug := "mcp-members-" + uuid.NewString()[:8]
	fx.WorkspaceID = fx.Workspace(t, "MCP Members Test", slug)
	fx.Member(t, fx.WorkspaceID, fx.UserID, "owner")

	targetUser := fx.User(t, "Alice Assignee", "alice-"+uuid.NewString()+"@example.test")
	targetMemberRow := fx.Member(t, fx.WorkspaceID, targetUser, "member")

	guestCaller := fx.User(t, "Guest Caller", "guest-caller-"+uuid.NewString()+"@example.test")
	sharedGuest := fx.User(t, "Shared Guest", "shared-guest-"+uuid.NewString()+"@example.test")
	hiddenGuest := fx.User(t, "Hidden Guest", "hidden-guest-"+uuid.NewString()+"@example.test")
	for _, u := range []string{guestCaller, sharedGuest, hiddenGuest} {
		fx.Member(t, fx.WorkspaceID, u, "guest")
	}

	sharedProject := fx.Project(t, "Shared Project")
	otherProject := fx.Project(t, "Other Project")
	for _, entry := range []struct{ user, project string }{
		{guestCaller, sharedProject},
		{sharedGuest, sharedProject},
		{hiddenGuest, otherProject},
	} {
		fx.InsertNoID(t, "project_member", dbfx.Cols{
			"workspace_id": fx.WorkspaceID,
			"project_id":   entry.project,
			"user_id":      entry.user,
			"added_by":     fx.UserID,
		}, "workspace_id = $1 AND project_id = $2 AND user_id = $3", fx.WorkspaceID, entry.project, entry.user)
	}

	// Clean up rows created indirectly by HTTP handlers outside fixture builders.
	fx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id IN (SELECT id FROM issue WHERE workspace_id = $1)`, fx.WorkspaceID)
	fx.Cleanup(t, `DELETE FROM issue WHERE workspace_id = $1`, fx.WorkspaceID)
	fx.Cleanup(t, `DELETE FROM activity_log WHERE workspace_id = $1`, fx.WorkspaceID)
	fx.Cleanup(t, `DELETE FROM mcp_call_log WHERE workspace_id = $1`, fx.WorkspaceID)

	bus := events.New()
	registerActivityListeners(bus, db.New(testPool))
	var (
		eventsMu     sync.Mutex
		updatedEvts  []map[string]any
	)
	bus.Subscribe(protocol.EventIssueUpdated, func(e events.Event) {
		if payload, ok := e.Payload.(map[string]any); ok {
			eventsMu.Lock()
			updatedEvts = append(updatedEvts, payload)
			eventsMu.Unlock()
		}
	})

	router, _ := NewRouterWithOptions(testPool, realtime.NewHub(), bus, analytics.NoopClient{}, nil, RouterOptions{})
	ownerRead := mintScopedPATDirect(t, fx.UserID, []string{auth.PATScopeMCPRead}, fx.WorkspaceID)
	ownerWrite := mintScopedPATDirect(t, fx.UserID, []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}, fx.WorkspaceID)
	guestRead := mintScopedPATDirect(t, guestCaller, []string{auth.PATScopeMCPRead}, fx.WorkspaceID)

	call := func(token, tool string, args map[string]any) (map[string]any, bool) {
		t.Helper()
		raw, _ := json.Marshal(map[string]any{
			"jsonrpc": "2.0",
			"id":      1,
			"method":  "tools/call",
			"params":  map[string]any{"name": tool, "arguments": args},
		})
		req := httptest.NewRequest(http.MethodPost, "/w/"+slug+"/mcp", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		var env struct {
			Result struct {
				IsError bool `json:"isError"`
				Content []struct {
					Text string `json:"text"`
				} `json:"content"`
			} `json:"result"`
		}
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &env) != nil || len(env.Result.Content) == 0 {
			t.Fatalf("unexpected MCP response: status=%d body=%s", rec.Code, rec.Body.String())
		}
		if env.Result.IsError {
			return map[string]any{"error": env.Result.Content[0].Text}, true
		}
		var payload map[string]any
		if err := json.Unmarshal([]byte(env.Result.Content[0].Text), &payload); err != nil {
			t.Fatalf("decode tool payload: %v", err)
		}
		return payload, false
	}

	// 1. Owner discovers member by query; gets user_id (not membership row id) and current_user_id.
	foundPayload, failed := call(ownerRead, "list_members", map[string]any{"query": "alice assignee"})
	if failed {
		t.Fatalf("list_members failed: %v", foundPayload)
	}
	if foundPayload["current_user_id"] != fx.UserID {
		t.Fatalf("current_user_id = %v, want %q", foundPayload["current_user_id"], fx.UserID)
	}
	if got := int(foundPayload["total"].(float64)); got != 1 {
		t.Fatalf("total = %d, want 1", got)
	}
	if got := foundPayload["truncated"].(bool); got {
		t.Fatalf("truncated = true, want false")
	}
	members := foundPayload["members"].([]any)
	if len(members) != 1 {
		t.Fatalf("filtered members = %v", members)
	}
	alice := members[0].(map[string]any)
	if alice["user_id"] != targetUser || alice["user_id"] == targetMemberRow || len(alice) != 4 {
		t.Fatalf("unexpected member projection: %v", alice)
	}

	// 2. Owner assigns an issue using discovered user_id, then filters by it, then unassigns with only assignee_id="".
	created, failed := call(ownerWrite, "create_issue", map[string]any{
		"title":         "Human-assigned MCP task",
		"status":        "backlog",
		"assignee_type": "member",
		"assignee_id":   alice["user_id"],
	})
	if failed {
		t.Fatalf("create_issue with discovered user_id failed: %v", created)
	}
	issue := created["issue"].(map[string]any)
	if issue["assignee_id"] != targetUser || issue["assignee_type"] != "member" {
		t.Fatalf("assigned issue = %v", issue)
	}
	issueIdent := issue["identifier"].(string)

	filtered, failed := call(ownerRead, "list_issues", map[string]any{"assignee_id": alice["user_id"]})
	if failed {
		t.Fatalf("list_issues by member user_id failed: %v", filtered)
	}
	if list := filtered["issues"].([]any); len(list) != 1 || list[0].(map[string]any)["identifier"] != issueIdent {
		t.Fatalf("list_issues filtered = %v, want %s", list, issueIdent)
	}

	unassigned, failed := call(ownerWrite, "update_issue", map[string]any{
		"issue":       issueIdent,
		"assignee_id": "",
	})
	if failed {
		t.Fatalf("single-sided unassign failed: %v", unassigned)
	}
	unassignedIssue := unassigned["issue"].(map[string]any)
	if unassignedIssue["assignee_id"] != nil || unassignedIssue["assignee_type"] != nil {
		t.Fatalf("expected unassigned issue, got assignee_id=%v assignee_type=%v", unassignedIssue["assignee_id"], unassignedIssue["assignee_type"])
	}

	// 3. Guest visibility: sees regular member, self, and shared-project guest, but NOT hidden guest on another project.
	guestPayload, failed := call(guestRead, "list_members", map[string]any{})
	if failed {
		t.Fatalf("guest list_members failed: %v", guestPayload)
	}
	if guestPayload["current_user_id"] != guestCaller {
		t.Fatalf("guest current_user_id = %v, want %q", guestPayload["current_user_id"], guestCaller)
	}
	seen := map[string]bool{}
	for _, raw := range guestPayload["members"].([]any) {
		row := raw.(map[string]any)
		if len(row) != 4 {
			t.Fatalf("unexpected guest-visible member fields: %v", row)
		}
		seen[row["user_id"].(string)] = true
	}
	if !seen[guestCaller] || !seen[sharedGuest] || !seen[targetUser] || seen[hiddenGuest] {
		t.Fatalf("guest visibility = %v (want caller/shared/target visible, hidden excluded)", seen)
	}

	// 4. Unassigning an agent-assigned issue via single-sided empty string must
	// emit assignee_changed=true, write an activity_log entry, and cancel the
	// agent's unclaimed queued run.
	rt := fx.Runtime(t, "MCP Unassign Runtime")
	agentID := fx.Agent(t, "MCP Queued Agent", rt)
	for _, tc := range []struct {
		name      string
		clearArgs map[string]any
	}{
		{"clear assignee_id only", map[string]any{"assignee_id": ""}},
		{"clear assignee_type only", map[string]any{"assignee_type": ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			createdAgentIssue, failed := call(ownerWrite, "create_issue", map[string]any{
				"title":         "Agent task to unassign: " + tc.name,
				"status":        "todo",
				"assignee_type": "agent",
				"assignee_id":   agentID,
			})
			if failed {
				t.Fatalf("create_issue assigned to agent failed: %v", createdAgentIssue)
			}
			agentIssue := createdAgentIssue["issue"].(map[string]any)
			agentIssueID := agentIssue["id"].(string)
			agentIssueIdent := agentIssue["identifier"].(string)

			var queuedBefore int
			if err := testPool.QueryRow(context.Background(),
				`SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND status = 'queued'`,
				agentIssueID,
			).Scan(&queuedBefore); err != nil {
				t.Fatalf("query queued runs before unassign: %v", err)
			}
			if queuedBefore != 1 {
				t.Fatalf("queued runs before unassign = %d, want 1", queuedBefore)
			}

			eventsMu.Lock()
			beforeEvtCount := len(updatedEvts)
			eventsMu.Unlock()

			args := map[string]any{"issue": agentIssueIdent}
			for k, v := range tc.clearArgs {
				args[k] = v
			}
			unassignedResp, failed := call(ownerWrite, "update_issue", args)
			if failed {
				t.Fatalf("unassign failed: %v", unassignedResp)
			}
			uIssue := unassignedResp["issue"].(map[string]any)
			if uIssue["assignee_id"] != nil || uIssue["assignee_type"] != nil {
				t.Fatalf("expected cleared assignee, got %v / %v", uIssue["assignee_type"], uIssue["assignee_id"])
			}

			eventsMu.Lock()
			newEvts := append([]map[string]any(nil), updatedEvts[beforeEvtCount:]...)
			eventsMu.Unlock()
			if len(newEvts) == 0 {
				t.Fatal("expected EventIssueUpdated after unassign")
			}
			if changed, _ := newEvts[len(newEvts)-1]["assignee_changed"].(bool); !changed {
				t.Fatalf("EventIssueUpdated assignee_changed = %v, want true", newEvts[len(newEvts)-1]["assignee_changed"])
			}

			var activityCount int
			if err := testPool.QueryRow(context.Background(),
				`SELECT count(*) FROM activity_log WHERE issue_id = $1 AND action = 'assignee_changed'`,
				agentIssueID,
			).Scan(&activityCount); err != nil {
				t.Fatalf("query activity_log: %v", err)
			}
			if activityCount != 1 {
				t.Fatalf("activity_log assignee_changed count = %d, want 1", activityCount)
			}

			var queuedAfter, cancelledAfter int
			if err := testPool.QueryRow(context.Background(),
				`SELECT count(*) FILTER (WHERE status = 'queued'), count(*) FILTER (WHERE status = 'cancelled') FROM agent_task_queue WHERE issue_id = $1`,
				agentIssueID,
			).Scan(&queuedAfter, &cancelledAfter); err != nil {
				t.Fatalf("query agent_task_queue after unassign: %v", err)
			}
			if queuedAfter != 0 || cancelledAfter != 1 {
				t.Fatalf("agent_task_queue after unassign: queued=%d cancelled=%d, want queued=0 cancelled=1", queuedAfter, cancelledAfter)
			}
		})
	}

	// 5. Workspace-bound token cannot query another workspace.
	if _, failed := call(ownerRead, "list_members", map[string]any{"workspace": "unrelated-workspace"}); !failed {
		t.Fatal("workspace-bound token escaped its workspace")
	}
}
