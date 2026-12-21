package handler

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// TestSteerCommentRespectsSquadScope is the in-flight half of the squad scope
// rule: a comment that routes to a squad role only steers a running turn that
// already runs as that same role in that same squad. Otherwise a delegation
// from squad A would be executed by a turn running as squad B's leader, which
// launches with B's member env; the comment then keeps its normal trigger and
// is replayed once the run completes.
func TestSteerCommentRespectsSquadScope(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	cases := []struct {
		name        string
		taskLeader  bool
		taskSquad   string // own | other
		incoming    string // leader:own | member:own | member:other | plain
		wantSteered bool
	}{
		{name: "member comment steers a member turn of its own squad", taskSquad: "own", incoming: "member:own", wantSteered: true},
		{name: "member comment does not steer a leader turn of its own squad", taskLeader: true, taskSquad: "own", incoming: "member:own"},
		{name: "member comment does not steer another squad's leader turn", taskLeader: true, taskSquad: "other", incoming: "member:own"},
		{name: "member comment does not steer another squad's member turn", taskSquad: "other", incoming: "member:own"},
		{name: "leader comment steers a leader turn of its own squad", taskLeader: true, taskSquad: "own", incoming: "leader:own", wantSteered: true},
		{name: "leader comment does not steer a member turn", taskSquad: "own", incoming: "leader:own"},
		{name: "plain comment steers a member turn", taskSquad: "own", incoming: "plain", wantSteered: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			runtimeID := dbfx.Runtime(t, "steer scope", testutil.Cols{"provider": "codex"})
			agentID := dbfx.Agent(t, "Steer scope agent", runtimeID)
			ownSquad := dbfx.Squad(t, "Steer scope own squad", agentID)
			otherSquad := dbfx.Squad(t, "Steer scope other squad", agentID)
			dbfx.SquadMember(t, ownSquad, "agent", agentID)
			dbfx.SquadMember(t, otherSquad, "agent", agentID)
			issueID := dbfx.Issue(t, "steer scope issue")
			commentID := dbfx.Comment(t, issueID, "please also do this", testutil.Cols{
				"author_type": "member", "author_id": testUserID,
			})

			var taskSquad any
			switch tc.taskSquad {
			case "own":
				taskSquad = ownSquad
			case "other":
				taskSquad = otherSquad
			}
			taskID := dbfx.Task(t, agentID, testutil.Cols{
				"issue_id": issueID, "runtime_id": runtimeID, "status": "running",
				"started_at": testutil.Raw("now()"), "is_leader_task": tc.taskLeader, "squad_id": taskSquad,
			})
			dbfx.Exec(t, `INSERT INTO task_supplement_capability (task_id, workspace_id, issue_id, capability) VALUES ($1, $2, $3, $4)`,
				taskID, testWorkspaceID, issueID, protocol.DaemonCapabilityTaskSupplementV1)
			dbfx.Cleanup(t, `DELETE FROM task_supplement_capability WHERE task_id = $1`, taskID)
			dbfx.Cleanup(t, `DELETE FROM task_supplement WHERE task_id = $1`, taskID)
			dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)

			agent, err := testHandler.Queries.GetAgent(ctx, parseUUID(agentID))
			if err != nil {
				t.Fatalf("get agent: %v", err)
			}
			issue, err := testHandler.Queries.GetIssue(ctx, parseUUID(issueID))
			if err != nil {
				t.Fatalf("get issue: %v", err)
			}
			comment, err := testHandler.Queries.GetComment(ctx, parseUUID(commentID))
			if err != nil {
				t.Fatalf("get comment: %v", err)
			}

			trigger := commentAgentTrigger{Agent: agent, Source: commentTriggerSourceMentionAgent}
			switch tc.incoming {
			case "leader:own":
				squad, err := testHandler.Queries.GetSquad(ctx, parseUUID(ownSquad))
				if err != nil {
					t.Fatalf("load own squad: %v", err)
				}
				trigger.Squad = &squad
			case "member:own":
				trigger.MemberSquadID = parseUUID(ownSquad)
			case "member:other":
				trigger.MemberSquadID = parseUUID(otherSquad)
			}

			kept, steered := testHandler.steerCommentAgentTriggers(ctx, issue, comment, "member", testUserID, testUserID,
				[]commentAgentTrigger{trigger}, commentSteerRequest{TaskIDs: []pgtype.UUID{parseUUID(taskID)}})

			if tc.wantSteered {
				if _, ok := steered[agentID]; !ok {
					t.Fatalf("comment did not steer the running turn of its own scope (kept %d triggers)", len(kept))
				}
				return
			}
			if len(steered) != 0 {
				t.Fatalf("steered a turn of another squad scope: %+v", steered)
			}
			if len(kept) != 1 {
				t.Fatalf("kept %d triggers, want the comment's normal trigger", len(kept))
			}
			if n := dbfx.Count(t, `SELECT count(*) FROM task_supplement WHERE task_id = $1`, taskID); n != 0 {
				t.Fatalf("stored %d receipts on a turn of another scope", n)
			}
		})
	}
}
