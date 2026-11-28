package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// createSquadAsLeader creates a squad through the handler with an explicit
// leader_type and registers cleanup for the squad + its members.
func createSquadAsLeader(t *testing.T, userID, name, leaderID, leaderType string) SquadResponse {
	t.Helper()
	w := httptest.NewRecorder()
	body := map[string]any{
		"name":      name,
		"leader_id": leaderID,
	}
	if leaderType != "" {
		body["leader_type"] = leaderType
	}
	testHandler.CreateSquad(w, squadScopeReq(userID, "POST", "/api/squads", body, nil))
	if w.Code != http.StatusCreated {
		t.Fatalf("CreateSquad(%s, leader_type=%s): expected 201, got %d: %s", name, leaderType, w.Code, w.Body.String())
	}
	var resp SquadResponse
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil {
		t.Fatalf("decode squad: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM squad_member WHERE squad_id = $1`, resp.ID)
		testPool.Exec(context.Background(), `DELETE FROM squad WHERE id = $1`, resp.ID)
	})
	return resp
}

func insertSquadAutopilot(t *testing.T, squadID, title string) string {
	t.Helper()
	var apID string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO autopilot (
			workspace_id, title, assignee_type, assignee_id, status,
			execution_mode, created_by_type, created_by_id
		)
		VALUES ($1, $2, 'squad', $3, 'active', 'run_only', 'member', $4)
		RETURNING id
	`, testWorkspaceID, title, squadID, testUserID).Scan(&apID); err != nil {
		t.Fatalf("insert squad autopilot: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM autopilot WHERE id = $1`, apID)
	})
	return apID
}

func autopilotPauseState(t *testing.T, apID string) (string, string) {
	t.Helper()
	var status, reason string
	if err := testPool.QueryRow(context.Background(),
		`SELECT status, pause_reason FROM autopilot WHERE id = $1`, apID).Scan(&status, &reason); err != nil {
		t.Fatalf("read autopilot: %v", err)
	}
	return status, reason
}

// A plain member can create a squad led by an active workspace member; the
// human leader lands in the roster with the leader role.
func TestCreateSquad_MemberLeader(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	caller := createPlainMember(t, "squad-human-leader-caller@multica.test")
	leader := createPlainMember(t, "squad-human-leader@multica.test")

	squad := createSquadAsLeader(t, caller, "Human Led Squad", leader, "member")
	if squad.LeaderType != "member" {
		t.Fatalf("leader_type = %q, want member", squad.LeaderType)
	}
	if squad.LeaderID != leader {
		t.Fatalf("leader_id = %q, want %q", squad.LeaderID, leader)
	}

	ctx := context.Background()
	var role string
	if err := testPool.QueryRow(ctx,
		`SELECT role FROM squad_member WHERE squad_id = $1 AND member_type = 'member' AND member_id = $2`,
		squad.ID, leader).Scan(&role); err != nil {
		t.Fatalf("leader member row missing: %v", err)
	}
	if role != "leader" {
		t.Fatalf("leader roster role = %q, want leader", role)
	}
}

// leader_type defaults to agent when omitted, preserving old-client behavior.
func TestCreateSquad_MissingLeaderTypeDefaultsAgent(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agentID := createHandlerTestAgent(t, "human-leader-default-agent", nil)
	squad := createSquadAsLeader(t, "", "Default Leader Type Squad", agentID, "")
	if squad.LeaderType != "agent" {
		t.Fatalf("leader_type = %q, want agent", squad.LeaderType)
	}
}

// A human leader must be an active workspace member.
func TestCreateSquad_MemberLeaderRequiresActiveMember(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	outsider := dbfx.User(t, "Squad outsider", "squad-human-outsider@multica.test")

	w := httptest.NewRecorder()
	testHandler.CreateSquad(w, squadScopeReq("", "POST", "/api/squads", map[string]any{
		"name":        "Outsider Led",
		"leader_id":   outsider,
		"leader_type": "member",
	}, nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for non-member leader, got %d: %s", w.Code, w.Body.String())
	}
}

// Rotating leadership from an agent to a human pauses the squad's active
// autopilots with squad_leader_not_runnable: dispatch resolves to an Agent
// run the human leader cannot host.
func TestUpdateSquad_RotateToHumanPausesAutopilots(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agentLeader := createHandlerTestAgent(t, "rotate-to-human-agent", nil)
	squad := createSquadAsLeader(t, "", "Rotate To Human", agentLeader, "agent")
	apID := insertSquadAutopilot(t, squad.ID, "Rotate human autopilot")

	human := createPlainMember(t, "rotate-to-human-leader@multica.test")
	w := httptest.NewRecorder()
	testHandler.UpdateSquad(w, squadScopeReq("", "PATCH", "/api/squads", map[string]any{
		"leader_id":   human,
		"leader_type": "member",
	}, map[string]string{"id": squad.ID}))
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	status, reason := autopilotPauseState(t, apID)
	if status != "paused" || reason != "squad_leader_not_runnable" {
		t.Fatalf("autopilot after rotation = (%s, %s), want (paused, squad_leader_not_runnable)", status, reason)
	}
}

// The current human leader manages their own squad — rename and rotate
// leadership back to an agent — without being the creator (D15).
func TestUpdateSquad_HumanLeaderManagesAndRotates(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	creator := createPlainMember(t, "human-leader-manage-creator@multica.test")
	human := createPlainMember(t, "human-leader-manage-leader@multica.test")

	// Creator builds a member-led squad through the API.
	creatorAgent := createHandlerTestAgent(t, "human-leader-manage-agent", nil)
	w := httptest.NewRecorder()
	testHandler.CreateSquad(w, squadScopeReq(creator, "POST", "/api/squads", map[string]any{
		"name":        "Leader Managed Squad",
		"leader_id":   creatorAgent,
		"leader_type": "agent",
	}, nil))
	if w.Code != http.StatusCreated {
		t.Fatalf("creator squad create: got %d: %s", w.Code, w.Body.String())
	}
	var squad SquadResponse
	if err := json.NewDecoder(w.Body).Decode(&squad); err != nil {
		t.Fatalf("decode squad: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM squad_member WHERE squad_id = $1`, squad.ID)
		testPool.Exec(context.Background(), `DELETE FROM squad WHERE id = $1`, squad.ID)
	})

	// The creator rotates leadership to the plain human member.
	w = httptest.NewRecorder()
	testHandler.UpdateSquad(w, squadScopeReq(creator, "PATCH", "/api/squads", map[string]any{
		"leader_id":   human,
		"leader_type": "member",
	}, map[string]string{"id": squad.ID}))
	if w.Code != http.StatusOK {
		t.Fatalf("creator rotate to human: got %d: %s", w.Code, w.Body.String())
	}

	// The new human leader (not creator, not admin) can rename the squad.
	w = httptest.NewRecorder()
	testHandler.UpdateSquad(w, squadScopeReq(human, "PATCH", "/api/squads", map[string]any{
		"name": "Renamed By Human Leader",
	}, map[string]string{"id": squad.ID}))
	if w.Code != http.StatusOK {
		t.Fatalf("human leader rename: got %d: %s", w.Code, w.Body.String())
	}

	// An unrelated plain member still cannot manage it.
	outsider := createPlainMember(t, "human-leader-manage-outsider@multica.test")
	w = httptest.NewRecorder()
	testHandler.UpdateSquad(w, squadScopeReq(outsider, "PATCH", "/api/squads", map[string]any{
		"name": "Renamed By Outsider",
	}, map[string]string{"id": squad.ID}))
	if w.Code != http.StatusForbidden {
		t.Fatalf("outsider manage: expected 403, got %d", w.Code)
	}

	// The human leader rotates leadership back to an agent.
	w = httptest.NewRecorder()
	testHandler.UpdateSquad(w, squadScopeReq(human, "PATCH", "/api/squads", map[string]any{
		"leader_id":   creatorAgent,
		"leader_type": "agent",
	}, map[string]string{"id": squad.ID}))
	if w.Code != http.StatusOK {
		t.Fatalf("human leader rotate back to agent: got %d: %s", w.Code, w.Body.String())
	}

	var leaderType string
	if err := testPool.QueryRow(context.Background(),
		`SELECT leader_type FROM squad WHERE id = $1`, squad.ID).Scan(&leaderType); err != nil {
		t.Fatalf("read squad: %v", err)
	}
	if leaderType != "agent" {
		t.Fatalf("leader_type after rotate-back = %q, want agent", leaderType)
	}
}

// Removing the human leader from the roster is blocked, like the agent
// leader, until leadership rotates.
func TestRemoveSquadMember_BlocksMemberLeader(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	human := createPlainMember(t, "human-leader-remove@multica.test")
	squad := createSquadAsLeader(t, "", "Human Leader Removal", human, "member")

	w := httptest.NewRecorder()
	testHandler.RemoveSquadMember(w, squadScopeReq("", "DELETE", "/api/squads/"+squad.ID+"/members", map[string]any{
		"member_type": "member",
		"member_id":   human,
	}, map[string]string{"id": squad.ID}))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 removing member leader, got %d: %s", w.Code, w.Body.String())
	}
}

// Creating an autopilot against a member-led squad is rejected: dispatch can
// only resolve to the leader's Agent run.
func TestCreateAutopilot_MemberLedSquadRejected(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	human := createPlainMember(t, "human-leader-autopilot@multica.test")
	squad := createSquadAsLeader(t, "", "Human Led Autopilot Squad", human, "member")

	w := httptest.NewRecorder()
	testHandler.CreateAutopilot(w, newRequest("POST", "/api/autopilots?workspace_id="+testWorkspaceID, map[string]any{
		"title":          "Human led squad autopilot",
		"assignee_type":  "squad",
		"assignee_id":    squad.ID,
		"execution_mode": "run_only",
	}))
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for member-led squad, got %d: %s", w.Code, w.Body.String())
	}
}

// Archiving a member-led squad hands issues to the leader as a direct member
// assignee and pauses squad autopilots instead of rewriting them to an agent.
func TestDeleteSquad_MemberLeaderTransfers(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	human := createPlainMember(t, "human-leader-archive@multica.test")
	squad := createSquadAsLeader(t, "", "Human Led Archive", human, "member")

	issueID := dbfx.Issue(t, "Human led archive issue", testutil.Cols{
		"assignee_type": "squad",
		"assignee_id":   squad.ID,
	})
	apID := insertSquadAutopilot(t, squad.ID, "Human led archive autopilot")

	w := httptest.NewRecorder()
	testHandler.DeleteSquad(w, squadScopeReq("", "DELETE", "/api/squads", nil, map[string]string{"id": squad.ID}))
	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d: %s", w.Code, w.Body.String())
	}

	var assigneeType, assigneeID string
	if err := testPool.QueryRow(ctx,
		`SELECT assignee_type, assignee_id::text FROM issue WHERE id = $1`, issueID).Scan(&assigneeType, &assigneeID); err != nil {
		t.Fatalf("read issue: %v", err)
	}
	if assigneeType != "member" || assigneeID != human {
		t.Fatalf("issue after archive = (%s, %s), want (member, %s)", assigneeType, assigneeID, human)
	}

	status, reason := autopilotPauseState(t, apID)
	if status != "paused" || reason != "squad_leader_not_runnable" {
		t.Fatalf("autopilot after archive = (%s, %s), want (paused, squad_leader_not_runnable)", status, reason)
	}
}

// Removing a workspace member who still leads squads is blocked until
// leadership rotates (member_leads_squads protection, D13).
func TestDeleteMember_BlocksSquadLeader(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	leaderUser := dbfx.User(t, "Squad leader delete", "human-leader-delete@multica.test")
	leader := dbfx.Member(t, testWorkspaceID, leaderUser, "member")
	squad := createSquadAsLeader(t, "", "Human Leader Delete", leaderUser, "member")

	w := httptest.NewRecorder()
	testHandler.DeleteMember(w, squadScopeReq("", "DELETE", "/api/workspaces/"+testWorkspaceID+"/members/"+leader, nil, map[string]string{
		"id":       testWorkspaceID,
		"memberId": leader,
	}))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for member leading squads, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "leads squads") {
		t.Fatalf("error should name the blocking squads, got: %s", w.Body.String())
	}

	// Rotate leadership back to an agent, then removal proceeds.
	agentLeader := createHandlerTestAgent(t, "human-leader-delete-rotate", nil)
	w = httptest.NewRecorder()
	testHandler.UpdateSquad(w, squadScopeReq("", "PATCH", "/api/squads", map[string]any{
		"leader_id":   agentLeader,
		"leader_type": "agent",
	}, map[string]string{"id": squad.ID}))
	if w.Code != http.StatusOK {
		t.Fatalf("rotate leader back: got %d: %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	testHandler.DeleteMember(w, squadScopeReq("", "DELETE", "/api/workspaces/"+testWorkspaceID+"/members/"+leader, nil, map[string]string{
		"id":       testWorkspaceID,
		"memberId": leader,
	}))
	if w.Code != http.StatusNoContent {
		t.Fatalf("expected 204 after leadership rotation, got %d: %s", w.Code, w.Body.String())
	}
	_ = ctx
}

// Commenting on a member-led squad's issue merges into the leader's live
// dispatch request instead of waking an Agent run: the cascade yields no
// issue-assignee squad trigger, one request row stands after repeated
// comments, and the leader's own comments add nothing.
func TestCommentTrigger_MemberLedSquadNotifiesLeader(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	human := createPlainMember(t, "human-leader-comment@multica.test")
	squad := createSquadAsLeader(t, "", "Human Led Comment Squad", human, "member")
	issueID := dbfx.Issue(t, "Human led comment issue", testutil.Cols{
		"assignee_type": "squad",
		"assignee_id":   squad.ID,
	})
	t.Cleanup(func() {
		testPool.Exec(ctx, `DELETE FROM inbox_item WHERE issue_id = $1`, issueID)
	})
	issue, err := testHandler.Queries.GetIssue(ctx, parseUUID(issueID))
	if err != nil {
		t.Fatalf("load issue: %v", err)
	}

	commenter := createPlainMember(t, "human-leader-commenter@multica.test")

	// A member comment routes to nobody and delivers the leader's request.
	triggers, _ := testHandler.computeCommentAgentTriggers(ctx, issue, "please take a look", nil, "member", commenter, commentTriggerComputeOptions{})
	if triggersContainIssueAssigneeSquadLeader(triggers) {
		t.Fatal("member-led squad must not produce an issue-assignee squad trigger")
	}
	var n int
	if err := testPool.QueryRow(ctx,
		`SELECT count(*) FROM inbox_item WHERE type = 'squad_dispatch_requested' AND issue_id = $1`,
		issueID).Scan(&n); err != nil {
		t.Fatalf("count dispatch requests: %v", err)
	}
	if n != 1 {
		t.Fatalf("dispatch request rows = %d, want 1 after member comment", n)
	}

	// Repeated comments merge into the same row.
	_, _ = testHandler.computeCommentAgentTriggers(ctx, issue, "still waiting", nil, "member", commenter, commentTriggerComputeOptions{})
	if err := testPool.QueryRow(ctx,
		`SELECT count(*) FROM inbox_item WHERE type = 'squad_dispatch_requested' AND issue_id = $1`,
		issueID).Scan(&n); err != nil {
		t.Fatalf("recount dispatch requests: %v", err)
	}
	if n != 1 {
		t.Fatalf("dispatch request rows = %d, want 1 after repeat comment", n)
	}

	// The leader's own comment does not notify itself.
	_, _ = testHandler.computeCommentAgentTriggers(ctx, issue, "on it", nil, "member", human, commentTriggerComputeOptions{})
	if err := testPool.QueryRow(ctx,
		`SELECT count(*) FROM inbox_item WHERE type = 'squad_dispatch_requested' AND issue_id = $1`,
		issueID).Scan(&n); err != nil {
		t.Fatalf("recount dispatch requests: %v", err)
	}
	if n != 1 {
		t.Fatalf("dispatch request rows = %d, want 1 after leader comment", n)
	}

	// No agent task was created for the comment.
	var tasks int
	if err := testPool.QueryRow(ctx,
		`SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issueID).Scan(&tasks); err != nil {
		t.Fatalf("count tasks: %v", err)
	}
	if tasks != 0 {
		t.Fatalf("agent tasks = %d, want 0 for member-led squad comments", tasks)
	}
}
