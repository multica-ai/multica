package handler

import (
	"context"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// TestMergeCommentIntoPendingTask_SquadRole pins which squad roles a folded
// comment may land on. The queued run keeps the role it was enqueued with; a
// run with no squad role yet takes the one the new comment routes to; a
// member obligation (even of the same squad) and a different squad's leader
// context are never overwritten by leader input, so those comments defer
// instead of merging. Member input is the mirror image: it folds into a
// member turn of its own squad or a generic turn, and never into a leader
// turn of any squad — that turn would run the delegation under the leader
// role with another squad's member env.
func TestMergeCommentIntoPendingTask_SquadRole(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	cases := []struct {
		name       string
		pendingIs  bool
		pendingHas bool   // pending task carries a squad
		incoming   string // generic | leader:<own|other> | member:<own|other>
		merge      bool
		wantLeader bool
		wantSquad  string // own | other | none
	}{
		{name: "same-squad leader comment continues the leader turn", pendingIs: true, pendingHas: true, incoming: "leader:own", merge: true, wantLeader: true, wantSquad: "own"},
		{name: "generic turn becomes the leader turn", pendingIs: false, pendingHas: false, incoming: "leader:own", merge: true, wantLeader: true, wantSquad: "own"},
		{name: "leader comment does not overwrite a same-squad member turn", pendingIs: false, pendingHas: true, incoming: "leader:own"},
		{name: "generic turn becomes a member turn", pendingIs: false, pendingHas: false, incoming: "member:own", merge: true, wantLeader: false, wantSquad: "own"},
		{name: "member turn folds another delegation from its own squad", pendingIs: false, pendingHas: true, incoming: "member:own", merge: true, wantLeader: false, wantSquad: "own"},
		{name: "member-role comment does not overwrite a same-squad leader turn", pendingIs: true, pendingHas: true, incoming: "member:own"},
		{name: "another squad's delegation does not overwrite a leader turn", pendingIs: true, pendingHas: true, incoming: "member:other"},
		{name: "member turn keeps its role under a plain comment", pendingIs: false, pendingHas: true, incoming: "generic", merge: true, wantLeader: false, wantSquad: "own"},
		{name: "leader turn keeps its role under a plain comment", pendingIs: true, pendingHas: true, incoming: "generic", merge: true, wantLeader: true, wantSquad: "own"},
		{name: "another squad's leader comment does not overwrite a member turn", pendingIs: false, pendingHas: true, incoming: "leader:other"},
		{name: "another squad's delegation does not overwrite a member turn", pendingIs: false, pendingHas: true, incoming: "member:other"},
		{name: "another squad's leader comment does not overwrite a leader turn", pendingIs: true, pendingHas: true, incoming: "leader:other"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			agentID := createHandlerTestAgent(t, "Merge role agent", nil)
			runtimeID := handlerTestRuntimeID(t)
			ownSquad := dbfx.Squad(t, "Merge role own squad", agentID)
			otherSquad := dbfx.Squad(t, "Merge role other squad", agentID)
			dbfx.SquadMember(t, ownSquad, "agent", agentID)
			dbfx.SquadMember(t, otherSquad, "agent", agentID)
			issueID := dbfx.Issue(t, "merge keeps the queued run's squad role", testutil.Cols{
				"assignee_type": "agent", "assignee_id": agentID,
			})
			t.Cleanup(func() {
				testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)
				testPool.Exec(context.Background(), `DELETE FROM comment WHERE issue_id = $1`, issueID)
			})

			// The queued run was triggered by a human's top-level comment; the
			// new comment is that human's reply in the same thread.
			triggerCommentID := dbfx.Comment(t, issueID, "please take this", testutil.Cols{
				"author_type": "member", "author_id": testUserID,
			})
			newCommentID := dbfx.Comment(t, issueID, "and this too", testutil.Cols{
				"author_type": "member", "author_id": testUserID, "parent_id": triggerCommentID,
			})

			var pendingSquad any
			if tc.pendingHas {
				pendingSquad = ownSquad
			}
			dbfx.Task(t, agentID, testutil.Cols{
				"runtime_id": runtimeID, "issue_id": issueID, "status": "queued",
				"trigger_comment_id": triggerCommentID, "is_leader_task": tc.pendingIs, "squad_id": pendingSquad,
				"originator_user_id": testUserID, "accountable_user_id": testUserID,
				"originator_source": "comment_source", "trigger_evidence_kind": "comment", "trigger_evidence_ref_id": triggerCommentID,
			})

			agent, err := testHandler.Queries.GetAgent(ctx, parseUUID(agentID))
			if err != nil {
				t.Fatalf("get agent: %v", err)
			}
			// The full row, not a stub: WithAcceptedCommentWrite re-reads the
			// issue and refuses the write when its project or assignee columns
			// differ from the row the merge was planned against, so a partial
			// issue would fail the delivery guard before the merge predicate
			// under test is even reached.
			issue, err := testHandler.Queries.GetIssue(ctx, parseUUID(issueID))
			if err != nil {
				t.Fatalf("get issue: %v", err)
			}
			trigger := commentAgentTrigger{Agent: agent, Source: commentTriggerSourceThreadParent}
			switch tc.incoming {
			case "leader:own":
				squad, err := testHandler.Queries.GetSquad(ctx, parseUUID(ownSquad))
				if err != nil {
					t.Fatalf("load own squad: %v", err)
				}
				trigger.Squad = &squad
			case "leader:other":
				squad, err := testHandler.Queries.GetSquad(ctx, parseUUID(otherSquad))
				if err != nil {
					t.Fatalf("load other squad: %v", err)
				}
				trigger.Squad = &squad
			case "member:own":
				trigger.MemberSquadID = parseUUID(ownSquad)
			case "member:other":
				trigger.MemberSquadID = parseUUID(otherSquad)
			}

			accepted := commentDeliveryRecordForTest(t, parseUUID(newCommentID), agent.ID)
			result := testHandler.mergeCommentIntoPendingTask(ctx, issue, trigger, accepted, pgtype.Text{})

			var gotLeader bool
			var gotSquadID *string
			var gotTrigger string
			var coalesced []string
			dbfx.QueryRow(t, `
				SELECT is_leader_task, squad_id::text, trigger_comment_id::text,
				       COALESCE(ARRAY(SELECT x::text FROM unnest(coalesced_comment_ids) x), '{}')
				FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2
			`, issueID, agentID).Scan(&gotLeader, &gotSquadID, &gotTrigger, &coalesced)
			gotSquad := "none"
			if gotSquadID != nil {
				gotSquad = "other"
				if *gotSquadID == ownSquad {
					gotSquad = "own"
				}
			}
			wantPendingSquad := "none"
			if tc.pendingHas {
				wantPendingSquad = "own"
			}

			if !tc.merge {
				if result != commentMergeNoPendingTask {
					t.Fatalf("merge result = %v, want commentMergeNoPendingTask", result)
				}
				if gotLeader != tc.pendingIs || gotSquad != wantPendingSquad || gotTrigger != triggerCommentID {
					t.Fatalf("a refused merge changed the queued run: leader=%v squad=%s trigger=%s", gotLeader, gotSquad, gotTrigger)
				}
				return
			}
			if result != commentMergeSucceeded {
				t.Fatalf("merge result = %v, want commentMergeSucceeded", result)
			}
			if gotLeader != tc.wantLeader || gotSquad != tc.wantSquad {
				t.Fatalf("merged run role = leader %v / squad %s, want leader %v / squad %s", gotLeader, gotSquad, tc.wantLeader, tc.wantSquad)
			}
			if gotTrigger != newCommentID {
				t.Fatalf("merged run trigger = %s, want the new comment %s", gotTrigger, newCommentID)
			}
			if !slices.Contains(coalesced, triggerCommentID) {
				t.Fatalf("the run's original trigger %s is not kept as a coalesced comment: %v", triggerCommentID, coalesced)
			}
		})
	}
}
