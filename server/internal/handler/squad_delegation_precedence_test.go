package handler

import (
	"context"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// TestCreateComment_VerifiedDelegationOutranksAssignedSquad is the routing-to-
// claim regression for an agent that is a member of one squad and the leader
// of the squad the issue is assigned to. A leader run of the FIRST squad names
// it, so the run must execute as that squad's member: the queued row, the
// in-flight bind and the claim all carry the delegating squad, and the claim
// injects its member env rather than the assigned squad's.
func TestCreateComment_VerifiedDelegationOutranksAssignedSquad(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	runtimeID := handlerTestRuntimeID(t)
	leaderA := createHandlerTestAgent(t, "precedence leader A", nil)
	agentX := createHandlerTestAgent(t, "precedence member X", nil)

	squadA := dbfx.Squad(t, "Precedence squad A", leaderA)
	dbfx.SquadMember(t, squadA, "agent", leaderA, testutil.Cols{"role": "leader"})
	dbfx.SquadMember(t, squadA, "agent", agentX, testutil.Cols{"custom_env": []byte(`{"SQUAD":"A"}`)})
	squadB := dbfx.Squad(t, "Precedence squad B", agentX)
	dbfx.SquadMember(t, squadB, "agent", agentX, testutil.Cols{
		"role":       "leader",
		"custom_env": []byte(`{"SQUAD":"B"}`),
	})

	issueID := dbfx.Issue(t, "delegation outranks the assigned squad", testutil.Cols{
		"assignee_type": "squad",
		"assignee_id":   squadB,
	})
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)
		testPool.Exec(context.Background(), `DELETE FROM comment WHERE issue_id = $1`, issueID)
	})

	// Squad A's leader run on this issue is the authoring run that delegates.
	// Running, not completed: the mention gate resolves the invoking human only
	// from a live authoring task, and a finished run's comment has no
	// originator to invoke the member with.
	authorTaskID := dbfx.Task(t, leaderA, testutil.Cols{
		"runtime_id": runtimeID, "issue_id": issueID, "status": "running",
		"is_leader_task": true, "squad_id": squadA,
		"originator_user_id": testUserID, "accountable_user_id": testUserID,
	})

	req := withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
		"content": squadDelegationMention(agentX, "please take this"),
	}), "id", issueID)
	req.Header.Set("X-Agent-ID", leaderA)
	req.Header.Set("X-Task-ID", authorTaskID)
	postSquadDelegationComment(t, req, &CommentResponse{})

	var isLeader bool
	var squadID *string
	dbfx.QueryRow(t, `
		SELECT is_leader_task, squad_id::text FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'
	`, issueID, agentX).Scan(&isLeader, &squadID)
	if isLeader || squadID == nil || *squadID != squadA {
		t.Fatalf("queued run = leader %v / squad %v, want a member run of squad A", isLeader, squadID)
	}

	// The claim injects the delegating squad's member env, never the assigned
	// squad's.
	claimedID, claimedLeader, env := claimSquadMemberEnvForTest(t, runtimeID)
	if claimedLeader {
		t.Fatalf("claimed run %s is a leader task, want a member run", claimedID)
	}
	if env["SQUAD"] != "A" {
		t.Fatalf("claimed env = %v, want squad A's member env", env)
	}
}
