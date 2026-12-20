package handler

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// A member run on a child issue its squad's leader created carries no squad_id
// of its own: the claim handler scopes it to the creating squad. Comment
// routing must resolve the same squad, or the member's hand-off degrades to a
// squad-less mention that another squad's queued task absorbs.
func TestCreateComment_SubIssueHandoffStaysInOriginSquad(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	newFixture := func(t *testing.T) (leaderA, x, y, squadA, squadB, issueID, root string) {
		t.Helper()
		leaderA = createHandlerTestAgent(t, "origin squad leader", nil)
		x = createHandlerTestAgent(t, "origin squad member", nil)
		y = createHandlerTestAgent(t, "shared member", nil)
		leaderB := createHandlerTestAgent(t, "other squad leader", nil)
		squadA = dbfx.Squad(t, "Origin squad", leaderA, testutil.Cols{"handoff_mode": "direct"})
		dbfx.SquadMember(t, squadA, "agent", leaderA, testutil.Cols{"role": "leader"})
		dbfx.SquadMember(t, squadA, "agent", x)
		dbfx.SquadMember(t, squadA, "agent", y)
		squadB = dbfx.Squad(t, "Other squad", leaderB)
		dbfx.SquadMember(t, squadB, "agent", leaderB, testutil.Cols{"role": "leader"})
		dbfx.SquadMember(t, squadB, "agent", y)

		// The child issue came from squad A: one of its leader runs created it
		// and it is assigned straight to a member.
		parent := dbfx.Issue(t, "origin squad parent", testutil.Cols{
			"assignee_type": "squad", "assignee_id": squadA,
		})
		creating := dbfx.Task(t, leaderA, testutil.Cols{
			"runtime_id": handlerTestRuntimeID(t), "issue_id": parent, "status": "completed",
			"is_leader_task": true, "squad_id": squadA,
			"originator_user_id": testUserID, "accountable_user_id": testUserID,
		})
		issueID = dbfx.Issue(t, "child issue handed to a member", testutil.Cols{
			"assignee_type": "agent", "assignee_id": x,
			"origin_type": "agent_create", "origin_id": creating,
		})
		root = dbfx.Comment(t, issueID, "thread root", testutil.Cols{
			"author_type": "member", "author_id": testUserID,
		})
		t.Cleanup(func() {
			testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE issue_id = ANY($1)`, []string{parent, issueID})
			testPool.Exec(context.Background(), `DELETE FROM comment WHERE issue_id = $1`, issueID)
		})
		return leaderA, x, y, squadA, squadB, issueID, root
	}

	post := func(t *testing.T, issueID, agentID, taskID, parent, content string) CommentResponse {
		t.Helper()
		body := map[string]any{"content": content}
		if parent != "" {
			body["parent_id"] = parent
		}
		req := withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", body), "id", issueID)
		req.Header.Set("X-Agent-ID", agentID)
		req.Header.Set("X-Task-ID", taskID)
		var resp CommentResponse
		postSquadDelegationComment(t, req, &resp)
		return resp
	}

	runningTask := func(t *testing.T, agentID, issueID string, cols ...testutil.Cols) string {
		t.Helper()
		all := append([]testutil.Cols{{
			"runtime_id": handlerTestRuntimeID(t), "issue_id": issueID, "status": "running",
			"originator_user_id": testUserID, "accountable_user_id": testUserID,
		}}, cols...)
		return dbfx.Task(t, agentID, all...)
	}

	t.Run("hand-off to a shared member defers instead of joining the other squad's task", func(t *testing.T) {
		_, x, y, squadA, squadB, issueID, root := newFixture(t)
		xRun := runningTask(t, x, issueID)
		bTask := runningTask(t, y, issueID, testutil.Cols{
			"status": "queued", "squad_id": squadB, "trigger_comment_id": root,
		})

		resp := post(t, issueID, x, xRun, root, squadDelegationMention(y, "please take this"))

		var yOutcome *CommentTriggerOutcome
		for i := range resp.TriggerOutcomes {
			if resp.TriggerOutcomes[i].TargetType == "agent" && resp.TriggerOutcomes[i].TargetID == y {
				yOutcome = &resp.TriggerOutcomes[i]
			}
		}
		if yOutcome == nil {
			t.Fatalf("no trigger outcome for the mentioned member: %+v", resp.TriggerOutcomes)
		}
		if yOutcome.Status == DispatchCoalesced || yOutcome.Status == DispatchQueued {
			t.Fatalf("hand-off started or joined a task (%s) while the other squad's task holds the thread", yOutcome.Status)
		}
		survivor, err := testHandler.Queries.GetAgentTask(context.Background(), parseUUID(bTask))
		if err != nil || survivor.Status != "queued" {
			t.Fatalf("the other squad's queued task did not survive: %s / %v", survivor.Status, err)
		}
		if uuidToString(survivor.SquadID) != squadB {
			t.Fatalf("the surviving task changed squad: %s", uuidToString(survivor.SquadID))
		}
		for _, id := range survivor.CoalescedCommentIds {
			if uuidToString(id) == resp.ID {
				t.Fatal("the hand-off comment folded into the other squad's task")
			}
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'`, issueID, y); n != 1 {
			t.Fatalf("queued tasks for the mentioned member = %d, want the other squad's task alone", n)
		}
		_ = squadA
	})

	t.Run("hand-off to a shared member enqueues under the origin squad when the lane is free", func(t *testing.T) {
		_, x, y, squadA, _, issueID, root := newFixture(t)
		xRun := runningTask(t, x, issueID)

		post(t, issueID, x, xRun, root, squadDelegationMention(y, "please take this"))

		var isLeader bool
		var squadID *string
		dbfx.QueryRow(t, `
			SELECT is_leader_task, squad_id::text FROM agent_task_queue
			WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'
		`, issueID, y).Scan(&isLeader, &squadID)
		if isLeader || squadID == nil || *squadID != squadA {
			t.Fatalf("mentioned member's task = (leader %v, squad %v), want a member task of %s", isLeader, squadID, squadA)
		}
	})

	t.Run("a hand-back names the origin squad's leader, not the assignee", func(t *testing.T) {
		leaderA, x, _, squadA, _, issueID, root := newFixture(t)
		xRun := runningTask(t, x, issueID)

		post(t, issueID, x, xRun, root, "done with my part")

		var isLeader bool
		var squadID *string
		dbfx.QueryRow(t, `
			SELECT is_leader_task, squad_id::text FROM agent_task_queue
			WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'
		`, issueID, leaderA).Scan(&isLeader, &squadID)
		if !isLeader || squadID == nil || *squadID != squadA {
			t.Fatalf("hand-back task = (leader %v, squad %v), want the leader task of %s", isLeader, squadID, squadA)
		}
	})
}

// A rerun of a squad-member execution keeps the source task's squad and role.
// The issue's own assignee routing must not reset it to a squad-less run that
// claims with the agent's global variables, or with whichever squad created
// the issue.
func TestRerunKeepsTheSourceTaskSquadRole(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	leaderA := createHandlerTestAgent(t, "rerun scope leader", nil)
	x := createHandlerTestAgent(t, "rerun scope member", nil)
	squadA := dbfx.Squad(t, "Rerun scope squad", leaderA)
	dbfx.SquadMember(t, squadA, "agent", leaderA, testutil.Cols{"role": "leader"})
	dbfx.SquadMember(t, squadA, "agent", x)
	// Created by a human, so no claim-time scope can invent a squad: only the
	// source task's own stamp can carry the role through.
	issueID := dbfx.Issue(t, "rerun keeps the member role", testutil.Cols{
		"assignee_type": "agent", "assignee_id": x,
	})
	root := dbfx.Comment(t, issueID, "delegation root", testutil.Cols{
		"author_type": "member", "author_id": testUserID,
	})
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)
		testPool.Exec(context.Background(), `DELETE FROM comment WHERE issue_id = $1`, issueID)
	})
	src := dbfx.Task(t, x, testutil.Cols{
		"runtime_id": handlerTestRuntimeID(t), "issue_id": issueID, "status": "completed",
		"squad_id": squadA, "trigger_comment_id": root,
		"originator_user_id": testUserID, "accountable_user_id": testUserID,
	})

	for _, fresh := range []bool{false, true} {
		rerun, err := testHandler.TaskService.RerunIssue(ctx, parseUUID(issueID), parseUUID(src), pgtype.UUID{}, parseUUID(testUserID), fresh, nil)
		if err != nil {
			t.Fatalf("rerun (fresh %v): %v", fresh, err)
		}
		if rerun.SquadID != parseUUID(squadA) || rerun.IsLeaderTask {
			t.Fatalf("rerun (fresh %v) = (squad %s, leader %v), want (squad %s, member)", fresh, uuidToString(rerun.SquadID), rerun.IsLeaderTask, squadA)
		}
		if rerun.RerunOfTaskID != parseUUID(src) {
			t.Fatalf("rerun (fresh %v) lost its lineage", fresh)
		}
		if _, err := testHandler.TaskService.CancelTask(ctx, rerun.ID); err != nil {
			t.Fatal(err)
		}
	}
}

// Rerunning one squad's execution must not take the thread's pending slot away
// from the other squad's queued work, and must not deliver the comments that
// execution parked as reconcile-only (they belong to the other squad's own
// follow-up), nor promote one of them to a trigger when the original trigger
// is gone.
func TestRerunKeepsOtherSquadsCommentAndQueue(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	leaderA := createHandlerTestAgent(t, "rerun interleave leader", nil)
	x := createHandlerTestAgent(t, "rerun interleave dual role", nil)
	bMember := createHandlerTestAgent(t, "rerun interleave B member", nil)
	squadA := dbfx.Squad(t, "Rerun interleave squad A", leaderA)
	dbfx.SquadMember(t, squadA, "agent", leaderA, testutil.Cols{"role": "leader"})
	dbfx.SquadMember(t, squadA, "agent", x)
	squadB := dbfx.Squad(t, "Rerun interleave squad B", x)
	dbfx.SquadMember(t, squadB, "agent", x, testutil.Cols{"role": "leader"})
	dbfx.SquadMember(t, squadB, "agent", bMember)
	issueID := dbfx.Issue(t, "rerun interleave issue", testutil.Cols{
		"assignee_type": "agent", "assignee_id": x,
	})
	root := dbfx.Comment(t, issueID, "interleave root", testutil.Cols{
		"author_type": "member", "author_id": testUserID,
	})
	bReply := dbfx.Comment(t, issueID, "B member's reply", testutil.Cols{
		"author_type": "agent", "author_id": bMember, "parent_id": root,
	})
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)
		testPool.Exec(context.Background(), `DELETE FROM comment WHERE issue_id = $1`, issueID)
	})
	memberRun := func(cols ...testutil.Cols) string {
		all := append([]testutil.Cols{{
			"runtime_id": handlerTestRuntimeID(t), "issue_id": issueID, "status": "completed",
			"squad_id": squadA, "trigger_comment_id": root,
			"originator_user_id": testUserID, "accountable_user_id": testUserID,
		}}, cols...)
		return dbfx.Task(t, x, all...)
	}

	t.Run("keeps the other squad's queued task and refuses the slot instead", func(t *testing.T) {
		src := memberRun(testutil.Cols{
			"coalesced_comment_ids": []string{bReply},
			"context":               []byte(fmt.Sprintf(`{"reconcile_only_comment_ids":["%s"]}`, bReply)),
		})
		bLeaderTask := dbfx.Task(t, x, testutil.Cols{
			"runtime_id": handlerTestRuntimeID(t), "issue_id": issueID, "status": "queued",
			"is_leader_task": true, "squad_id": squadB, "trigger_comment_id": root,
		})
		if _, err := testHandler.TaskService.RerunIssue(ctx, parseUUID(issueID), parseUUID(src), pgtype.UUID{}, parseUUID(testUserID), false, nil); !errors.Is(err, service.ErrDuplicatePendingTask) {
			t.Fatalf("rerun error = %v, want the occupied-slot duplicate", err)
		}
		survivor, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(bLeaderTask))
		if err != nil || survivor.Status != "queued" {
			t.Fatalf("the other squad's leader task did not survive: %s / %v", survivor.Status, err)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2 AND squad_id = $3 AND status = 'queued'`, issueID, x, squadA); n != 0 {
			t.Fatalf("this squad's rerun queued %d tasks beside the other squad's work", n)
		}
	})

	t.Run("drops the parked comment from the copied plan", func(t *testing.T) {
		src := memberRun(testutil.Cols{
			"coalesced_comment_ids": []string{bReply},
			"context":               []byte(fmt.Sprintf(`{"reconcile_only_comment_ids":["%s"]}`, bReply)),
		})
		rerun, err := testHandler.TaskService.RerunIssue(ctx, parseUUID(issueID), parseUUID(src), pgtype.UUID{}, parseUUID(testUserID), false, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, id := range rerun.CoalescedCommentIds {
			if uuidToString(id) == bReply {
				t.Fatal("the parked reply was copied into this squad's rerun")
			}
		}
		if rerun.SquadID != parseUUID(squadA) {
			t.Fatalf("rerun squad = %s, want %s", uuidToString(rerun.SquadID), squadA)
		}
		if _, err := testHandler.TaskService.CancelTask(ctx, rerun.ID); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("never promotes a parked reply to the trigger", func(t *testing.T) {
		dbfx.Exec(t, `UPDATE comment SET deleted_at = now() WHERE id = $1`, root)
		src := memberRun(testutil.Cols{
			"coalesced_comment_ids": []string{bReply},
			"context":               []byte(fmt.Sprintf(`{"reconcile_only_comment_ids":["%s"]}`, bReply)),
		})
		rerun, err := testHandler.TaskService.RerunIssue(ctx, parseUUID(issueID), parseUUID(src), pgtype.UUID{}, parseUUID(testUserID), false, nil)
		if err != nil {
			t.Fatal(err)
		}
		if rerun.TriggerCommentID.Valid && uuidToString(rerun.TriggerCommentID) == bReply {
			t.Fatal("a parked reply of another squad became this run's trigger")
		}
		if _, err := testHandler.TaskService.CancelTask(ctx, rerun.ID); err != nil {
			t.Fatal(err)
		}
	})
}
