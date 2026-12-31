package handler

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func createSquadChatForTest(t *testing.T, squadID string) ChatSessionResponse {
	t.Helper()
	req := withChatTestWorkspaceCtx(t, newRequest("POST", "/api/chat/sessions", map[string]string{"squad_id": squadID}))
	var session ChatSessionResponse
	testutil.Call(t, testHandler.CreateChatSession, req).Want(http.StatusCreated).JSON(&session)
	dbfx.Cleanup(t, testutil.DeleteChatSessionByID, session.ID)
	if session.SquadID == nil || *session.SquadID != squadID {
		t.Fatalf("wrong squad: %+v", session)
	}
	return session
}

func TestSquadChatHandoff(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	leader, runtimeID, daemonID := createRuntimeGuardAgent(t, ctx)
	worker := dbfx.Agent(t, "Reviewer", runtimeID)
	squad := dbfx.Squad(t, "Review team", leader, testutil.Cols{"instructions": "Ask the reviewer for evidence."})
	dbfx.SquadMember(t, squad, "agent", worker)
	session := createSquadChatForTest(t, squad)
	if session.AgentID != leader {
		t.Fatal("wrong leader")
	}
	var sessions []ChatSessionResponse
	testutil.Call(t, testHandler.ListChatSessions, withChatTestWorkspaceCtx(t, newRequest("GET", "/api/chat/sessions", nil))).Want(http.StatusOK).JSON(&sessions)
	found := false
	for _, row := range sessions {
		if row.ID == session.ID {
			found = row.SquadID != nil && *row.SquadID == squad
		}
	}
	if !found {
		t.Fatal("missing squad in history")
	}

	root := sendDirectChat(t, ctx, leader, session.ID, "Check the change.")
	sendDirectChat(t, ctx, leader, session.ID, "Next request")
	if resp := claimChatTask(t, root); !strings.Contains(resp.Agent.Instructions, "Ask the reviewer") || !strings.Contains(resp.Agent.Instructions, worker) {
		t.Fatalf("missing briefing: %s", resp.Agent.Instructions)
	}
	complete := func(id, body, provider string) {
		t.Helper()
		markTaskRunning(t, ctx, id)
		for range 2 {
			if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(id), completeResult(t, body), provider, "", "", false, "", ""); err != nil {
				t.Fatal(err)
			}
		}
	}
	child := func(parent, agent string) string {
		t.Helper()
		var id string
		dbfx.QueryRow(t, `SELECT id FROM agent_task_queue WHERE chat_session_id=$1 AND delegated_from_task_id=$2 AND agent_id=$3 AND squad_id=$4 AND originator_source='delegation' AND originator_user_id=$5`, session.ID, parent, agent, squad, testUserID).Scan(&id)
		return id
	}
	mention := formatMention("Reviewer", "agent", worker)
	complete(root, mention+"\nReview the patch.", "leader-session")
	memberTask := child(root, worker)
	claimed := claimTaskForRuntimeGuard(t, runtimeID, daemonID)
	if claimed.ChatMessage != "Review the patch." || claimed.PriorSessionID != "" {
		t.Fatalf("unexpected member input: %+v", claimed)
	}
	complete(memberTask, "All checks passed.", "member-session")
	reply := child(memberTask, leader)
	claimed = claimTaskForRuntimeGuard(t, runtimeID, daemonID)
	if !strings.Contains(claimed.ChatMessage, "All checks passed.") || strings.Contains(claimed.ChatMessage, "Next request") || claimed.PriorSessionID != "leader-session" {
		t.Fatalf("unexpected leader input: %+v", claimed)
	}
	complete(reply, mention+"\nFinal answer.", "leader-session")
	if count := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE chat_session_id=$1", session.ID); count != 4 {
		t.Fatalf("unexpected extra runs: %d", count)
	}
	if next := claimTaskForRuntimeGuard(t, runtimeID, daemonID); next.ChatMessage != "Next request" {
		t.Fatalf("lost next turn: %+v", next)
	}
}

func TestSquadChatBoundaries(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	leader, direct, runtimeID, _ := setupDirectChatSession(t, ctx, "Personal")
	other := dbfx.Agent(t, "Other", runtimeID)
	squad := dbfx.Squad(t, "Team", leader)
	for _, body := range []map[string]string{{}, {"squad_id": "invalid"}, {"squad_id": squad, "agent_id": leader}} {
		req := withChatTestWorkspaceCtx(t, newRequest("POST", "/api/chat/sessions", body))
		testutil.Call(t, testHandler.CreateChatSession, req).Want(http.StatusBadRequest)
	}
	session := createSquadChatForTest(t, squad)
	for _, sid := range []string{session.ID, direct} {
		root := sendDirectChat(t, ctx, leader, sid, "A question")
		markTaskRunning(t, ctx, root)
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(root), completeResult(t, formatMention("Other", "agent", other)+"\nDo this."), "", "", "", false, "", ""); err != nil {
			t.Fatal(err)
		}
		if n := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE chat_session_id=$1", sid); n != 1 {
			t.Fatalf("unexpected dispatch: %d", n)
		}
		if sid == session.ID {
			dbfx.SquadMember(t, squad, "agent", other, testutil.Cols{"role": "Review"})
		}
	}
	dbfx.Exec(t, "UPDATE squad SET leader_id=$1 WHERE id=$2", other, squad)
	req := withChatTestWorkspaceCtx(t, withURLParam(newRequest("POST", "/api/chat/sessions/"+session.ID+"/messages", map[string]string{"content": "private follow-up"}), "sessionId", session.ID))
	testutil.Call(t, testHandler.SendChatMessage, req).Want(http.StatusConflict)
	dbfx.Exec(t, "UPDATE squad SET archived_at=now() WHERE id=$1", squad)
	req = withChatTestWorkspaceCtx(t, newRequest("POST", "/api/chat/sessions", map[string]string{"squad_id": squad}))
	testutil.Call(t, testHandler.CreateChatSession, req).Want(http.StatusNotFound)
}

func TestSquadChatInvocationAndMembership(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	leader, runtimeID, _ := createRuntimeGuardAgent(t, ctx)
	owner := createPlainMember(t, uuid.NewString()+"@example.test")
	restricted := dbfx.Agent(t, "Private", runtimeID, testutil.Cols{"owner_id": owner})
	privateSquad := dbfx.Squad(t, "Private team", restricted)
	req := withChatTestWorkspaceCtx(t, newRequest("POST", "/api/chat/sessions", map[string]string{"squad_id": privateSquad}))
	testutil.Call(t, testHandler.CreateChatSession, req).Want(http.StatusForbidden)

	squad := dbfx.Squad(t, "Team", leader)
	dbfx.SquadMember(t, squad, "agent", restricted)
	session := createSquadChatForTest(t, squad)
	dispatch := func(id string) {
		t.Helper()
		root := sendDirectChat(t, ctx, leader, session.ID, "Review")
		if strings.Contains(claimChatTask(t, root).Agent.Instructions, restricted) {
			t.Fatal("roster exposed a private agent")
		}
		markTaskRunning(t, ctx, root)
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(root), completeResult(t, formatMention("Agent", "agent", id)+"\nDo this."), "", "", "", false, "", ""); err != nil {
			t.Fatal(err)
		}
	}
	dispatch(restricted)
	if count := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE chat_session_id=$1 AND agent_id=$2", session.ID, restricted); count != 0 {
		t.Fatal("private member received work")
	}
	worker := dbfx.Agent(t, "Worker", runtimeID)
	dbfx.SquadMember(t, squad, "agent", worker)
	dispatch(worker)
	task, err := testHandler.Queries.ClaimAgentTask(ctx, db.ClaimAgentTaskParams{
		AgentID: parseUUID(worker), RuntimeID: parseUUID(runtimeID), PrepareLeaseSecs: 30,
	})
	if err != nil {
		t.Fatal(err)
	}
	dbfx.Exec(t, "DELETE FROM squad_member WHERE squad_id=$1 AND member_id=$2", squad, worker)
	runtime, err := testHandler.Queries.GetAgentRuntime(ctx, task.RuntimeID)
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, _, _, failure := testHandler.buildClaimedTaskResponse(newOwnerDaemonRequest(http.MethodPost, "/claim", nil), &task, runtime, runtimeID, testWorkspaceID)
	if failure == nil || failure.outcome != "chat_squad_unavailable" {
		t.Fatalf("unexpected claim after member removal: %+v", failure)
	}
}
