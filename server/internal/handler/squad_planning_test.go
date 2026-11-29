package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// Planning aggregation: the squad's open assigned issues plus one level of
// children with assignee/blocker metadata, workspace-scoped. Seeding reuses
// the shared fixtures; assertions stay on this test's rows.
func TestGetSquadPlanning_AggregatesTreeAndAwaiting(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	leader := createPlainMember(t, "planning-leader@multica.test")
	squad := createSquadAsLeader(t, "", "Planning Squad", leader, "member")
	worker := createHandlerTestAgent(t, "Planning Worker", nil)
	_ = worker

	// Parent with two children: one unassigned (drives awaiting), one done.
	parentID := dbfx.Issue(t, "Planning parent", testutil.Cols{
		"assignee_type": "squad",
		"assignee_id":   squad.ID,
		"status":        "in_progress",
	})
	doneChild := dbfx.Issue(t, "Planning done child", testutil.Cols{
		"assignee_type": "agent",
		"assignee_id":   worker,
		"status":        "done",
		"parent_issue_id": parentID,
	})
	openChild := dbfx.Issue(t, "Planning open child", testutil.Cols{
		"status":          "todo",
		"parent_issue_id": parentID,
	})

	// A blocker edge into the parent from another open issue.
	blocker := dbfx.Issue(t, "Planning blocker", testutil.Cols{ "status": "in_progress" })
	if _, err := testPool.Exec(ctx,
		`INSERT INTO issue_blocker (workspace_id, issue_id, blocker_issue_id, created_by_type, created_by_id)
		 VALUES ($1, $2, $3, 'member', $4)`,
		testWorkspaceID, parentID, blocker, testUserID); err != nil {
		t.Fatalf("insert blocker: %v", err)
	}

	w := httptest.NewRecorder()
	req := squadScopeReq("", "GET", "/api/squads/"+squad.ID+"/planning", nil, map[string]string{"id": squad.ID})
	testHandler.GetSquadPlanning(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var resp struct {
		SquadID       string `json:"squad_id"`
		LeaderType    string `json:"leader_type"`
		AwaitingCount int    `json:"awaiting_count"`
		Issues        []struct {
			ID               string `json:"id"`
			Identifier       string `json:"identifier"`
			Title            string `json:"title"`
			AwaitingDispatch bool   `json:"awaiting_dispatch"`
			BlockedBy        []struct {
				Identifier string `json:"identifier"`
				Closed     bool   `json:"closed"`
			} `json:"blocked_by"`
			Children []struct {
				Title       string `json:"title"`
				Status      string `json:"status"`
				AssigneeID  string `json:"assignee_id"`
				UnassignedB bool   `json:"awaiting_dispatch"`
			} `json:"children"`
		} `json:"issues"`
	}
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode planning: %v", err)
	}
	if resp.LeaderType != "member" {
		t.Fatalf("leader_type = %q, want member", resp.LeaderType)
	}
	if len(resp.Issues) != 1 || resp.Issues[0].ID != parentID {
		t.Fatalf("issues = %+v, want exactly the parent", resp.Issues)
	}
	node := resp.Issues[0]
	if !node.AwaitingDispatch {
		t.Fatal("parent with an unassigned child must be awaiting dispatch")
	}
	if resp.AwaitingCount != 1 {
		t.Fatalf("awaiting_count = %d, want 1", resp.AwaitingCount)
	}
	if len(node.Children) != 2 {
		t.Fatalf("children = %d, want 2", len(node.Children))
	}
	if len(node.BlockedBy) != 1 || node.BlockedBy[0].Closed {
		t.Fatalf("blocked_by = %+v, want one open blocker", node.BlockedBy)
	}
	_ = doneChild
	_ = openChild
}

// An agent-led squad renders the same payload (read-only in the UI); the
// endpoint never filters on leadership.
func TestGetSquadPlanning_AgentLedSquad(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agentLeader := createHandlerTestAgent(t, "Planning agent leader", nil)
	squad := createSquadAsLeader(t, "", "Planning agent-led", agentLeader, "agent")

	w := httptest.NewRecorder()
	req := squadScopeReq("", "GET", "/api/squads/"+squad.ID+"/planning", nil, map[string]string{"id": squad.ID})
	testHandler.GetSquadPlanning(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	var resp struct {
		LeaderType string `json:"leader_type"`
		Issues     []struct {
			ID string `json:"id"`
		} `json:"issues"`
	}
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode planning: %v", err)
	}
	if resp.LeaderType != "agent" {
		t.Fatalf("leader_type = %q, want agent", resp.LeaderType)
	}
}

// Workspaces are scoped: another workspace's squad never appears.
func TestGetSquadPlanning_WorkspaceScope(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	otherWS := dbfx.Workspace(t, "Other planning ws", "other-planning-ws")
	otherUser := dbfx.User(t, "Other planning user", "other-planning@multica.test")
	otherLeader := dbfx.Member(t, otherWS, otherUser, "owner")
	squad := dbfx.Squad(t, "Other ws planning squad", otherLeader, testutil.Cols{
		"workspace_id": otherWS,
	})

	w := httptest.NewRecorder()
	req := squadScopeReq("", "GET", "/api/squads/"+squad+"/planning", nil, map[string]string{"id": squad})
	testHandler.GetSquadPlanning(w, req)
	// The squad row lives in another workspace; loadSquadInWorkspace misses → 404.
	if w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-workspace squad, got %d: %s", w.Code, w.Body.String())
	}
	_ = otherLeader
}
