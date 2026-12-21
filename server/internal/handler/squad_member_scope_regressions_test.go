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
	db "github.com/multica-ai/multica/server/pkg/db/generated"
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
			"status": "queued", "squad_id": squadB, "trigger_comment_id": root, "comment_thread_id": root,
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
		if yOutcome.Status != DispatchDeferred || yOutcome.ReasonCode != ReasonDeferred {
			t.Fatalf("hand-off outcome = (%s, %s), want deferred while the other squad's task holds the thread", yOutcome.Status, yOutcome.ReasonCode)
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

// A member run keeps its squad when it comments on ANOTHER issue: the source
// task records the issue the run executed on, and that issue's scope — not
// the target's — decides the hand-off's squad. The run was scoped by the
// child issue its squad's leader created; handing off on the parent must not
// borrow the parent's assignee or origin.
func TestCreateComment_CrossIssueHandoffKeepsTheRunSquad(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	type crossFixture struct {
		x, y, squadA, squadB, parent, child, xRun, yRuntime string
	}
	newCrossFixture := func(t *testing.T) crossFixture {
		t.Helper()
		leaderA := createHandlerTestAgent(t, "cross issue leader", nil)
		x := createHandlerTestAgent(t, "cross issue member", nil)
		yRuntime := dbfx.Runtime(t, "cross issue claim runtime")
		y := dbfx.Agent(t, "cross issue shared member", yRuntime)
		leaderB := createHandlerTestAgent(t, "cross issue other leader", nil)
		squadA := dbfx.Squad(t, "Cross issue squad A", leaderA)
		dbfx.SquadMember(t, squadA, "agent", leaderA, testutil.Cols{"role": "leader"})
		dbfx.SquadMember(t, squadA, "agent", x)
		dbfx.SquadMember(t, squadA, "agent", y, testutil.Cols{"custom_env": []byte(`{"SCOPE":"A"}`)})
		squadB := dbfx.Squad(t, "Cross issue squad B", leaderB)
		dbfx.SquadMember(t, squadB, "agent", leaderB, testutil.Cols{"role": "leader"})
		dbfx.SquadMember(t, squadB, "agent", y)

		parent := dbfx.Issue(t, "cross issue parent")
		creating := dbfx.Task(t, leaderA, testutil.Cols{
			"runtime_id": handlerTestRuntimeID(t), "issue_id": parent, "status": "completed",
			"is_leader_task": true, "squad_id": squadA,
			"originator_user_id": testUserID, "accountable_user_id": testUserID,
		})
		child := dbfx.Issue(t, "cross issue child", testutil.Cols{
			"assignee_type": "agent", "assignee_id": x,
			"origin_type": "agent_create", "origin_id": creating,
		})
		xRun := dbfx.Task(t, x, testutil.Cols{
			"runtime_id": handlerTestRuntimeID(t), "issue_id": child, "status": "running",
			"originator_user_id": testUserID, "accountable_user_id": testUserID,
		})
		t.Cleanup(func() {
			testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE issue_id = ANY($1)`, []string{parent, child})
			testPool.Exec(context.Background(), `DELETE FROM comment WHERE issue_id = ANY($1)`, []string{parent, child})
		})
		return crossFixture{x: x, y: y, squadA: squadA, squadB: squadB, parent: parent, child: child, xRun: xRun, yRuntime: yRuntime}
	}

	postOnParent := func(t *testing.T, f crossFixture, parentID, content string) CommentResponse {
		t.Helper()
		req := withURLParam(newRequest(http.MethodPost, "/api/issues/"+f.parent+"/comments", map[string]any{"content": content, "parent_id": parentID}), "id", f.parent)
		req.Header.Set("X-Agent-ID", f.x)
		req.Header.Set("X-Task-ID", f.xRun)
		var resp CommentResponse
		postSquadDelegationComment(t, req, &resp)
		return resp
	}

	t.Run("defers beside the other squad's task and delivers once it drains", func(t *testing.T) {
		f := newCrossFixture(t)
		dbfx.Exec(t, `UPDATE issue SET assignee_type='squad', assignee_id=$1 WHERE id=$2`, f.squadB, f.parent)
		root := dbfx.Comment(t, f.parent, "parent thread root", testutil.Cols{
			"author_type": "member", "author_id": testUserID,
		})
		bTask := dbfx.Task(t, f.y, testutil.Cols{
			"runtime_id": f.yRuntime, "issue_id": f.parent, "status": "queued",
			"squad_id": f.squadB, "trigger_comment_id": root, "comment_thread_id": root,
		})

		resp := postOnParent(t, f, root, squadDelegationMention(f.y, "please take this"))

		var yOutcome *CommentTriggerOutcome
		for i := range resp.TriggerOutcomes {
			if resp.TriggerOutcomes[i].TargetType == "agent" && resp.TriggerOutcomes[i].TargetID == f.y {
				yOutcome = &resp.TriggerOutcomes[i]
			}
		}
		if yOutcome == nil {
			t.Fatalf("no trigger outcome for the mentioned member: %+v", resp.TriggerOutcomes)
		}
		if yOutcome.Status != DispatchDeferred || yOutcome.ReasonCode != ReasonDeferred {
			rows, _ := testPool.Query(context.Background(), `SELECT id::text, status, COALESCE(squad_id::text,'-'), COALESCE(comment_thread_id::text,'-'), COALESCE(trigger_comment_id::text,'-') FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2`, f.parent, f.y)
			var dump string
			for rows.Next() {
				var id, st, sq, th, tg string
				rows.Scan(&id, &st, &sq, &th, &tg)
				dump += fmt.Sprintf("[id=%s st=%s squad=%s thread=%s trig=%s] ", id, st, sq, th, tg)
			}
			rows.Close()
			t.Fatalf("hand-off outcome = (%s, %s), want deferred beside the other squad's task; tasks: %s; outcomes: %+v", yOutcome.Status, yOutcome.ReasonCode, dump, resp.TriggerOutcomes)
		}
		survivor, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(bTask))
		if err != nil || survivor.Status != "queued" {
			t.Fatalf("the other squad's task did not survive: %s / %v", survivor.Status, err)
		}
		for _, id := range survivor.CoalescedCommentIds {
			if uuidToString(id) == resp.ID {
				t.Fatal("the hand-off comment folded into the other squad's task")
			}
		}

		// The thread drains; the durable hand-off delivers exactly once, under
		// the issuing run's squad, and the claim runs with that squad's
		// member variables. The replay goes through the real obligation
		// drain, so the squad identity is resolved by the production routing
		// rather than restated by this test. Completing the blocking task the
		// way the terminal path does — the wake resets the input's backoff —
		// mirrors what a finished run triggers in production.
		dbfx.Exec(t, `UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1`, bTask)
		if err := testHandler.Queries.WakeCommentDeliveryObligations(ctx, db.WakeCommentDeliveryObligationsParams{
			IssueID: parseUUID(f.parent), AgentID: parseUUID(f.y),
		}); err != nil {
			t.Fatalf("wake obligations: %v", err)
		}
		if err := testHandler.DrainCommentDeliveryObligations(ctx, 50); err != nil {
			t.Fatalf("drain obligations: %v", err)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND status='queued'`, f.parent, f.y); n != 1 {
			t.Fatalf("queued tasks for the mentioned member after drain = %d, want exactly 1", n)
		}
		var isLeader bool
		var squadID *string
		dbfx.QueryRow(t, `
			SELECT is_leader_task, squad_id::text FROM agent_task_queue
			WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'
		`, f.parent, f.y).Scan(&isLeader, &squadID)
		if isLeader || squadID == nil || *squadID != f.squadA {
			t.Fatalf("delivered task = (leader %v, squad %v), want a member task of %s", isLeader, squadID, f.squadA)
		}
		_, _, env := claimSquadMemberEnvForTest(t, f.yRuntime)
		if env["SCOPE"] != "A" {
			t.Fatalf("claimed env = %v, want the origin squad's member variables", env)
		}
	})

	t.Run("enqueues under the run's squad when the parent has no squad of its own", func(t *testing.T) {
		f := newCrossFixture(t)
		dbfx.Exec(t, `UPDATE issue SET assignee_type='agent', assignee_id=$1 WHERE id=$2`, f.x, f.parent)
		root := dbfx.Comment(t, f.parent, "parent thread root", testutil.Cols{
			"author_type": "member", "author_id": testUserID,
		})

		postOnParent(t, f, root, squadDelegationMention(f.y, "please take this"))

		var isLeader bool
		var squadID *string
		dbfx.QueryRow(t, `
			SELECT is_leader_task, squad_id::text FROM agent_task_queue
			WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'
		`, f.parent, f.y).Scan(&isLeader, &squadID)
		if isLeader || squadID == nil || *squadID != f.squadA {
			t.Fatalf("mentioned member's task = (leader %v, squad %v), want a member task of %s", isLeader, squadID, f.squadA)
		}
	})
}

// A member run of a direct-mode squad hands the work back to ITS OWN leader
// even from another issue: the leader it names runs as that squad's leader,
// never folded into the leader's queued work for a second squad, and the
// replay after that work drains resolves the role through the production
// routing.
func TestCreateComment_CrossIssueHandbackToOwnLeader(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	// The parent belongs to squad B; A's leader is also a member of B, so he
	// can hold B's queued work in the same thread his member's hand-back
	// lands in.
	// Each subtest builds its own rows: the hand-back completes and drains
	// the blocking task, so a shared fixture would hand the next subtest a
	// spent thread.
	type handbackFixture struct {
		leaderA, x, squadA, squadB, parent, xRun, root, bForMember, leaderARuntime string
	}
	newHandbackFixture := func(t *testing.T) handbackFixture {
		t.Helper()
		leaderA := createHandlerTestAgent(t, "handback leader", nil)
		x := createHandlerTestAgent(t, "handback member", nil)
		leaderB := createHandlerTestAgent(t, "handback other leader", nil)
		leaderARuntime := dbfx.Runtime(t, "handback leader runtime")
		dbfx.Exec(t, `UPDATE agent SET runtime_id=$1 WHERE id=$2`, leaderARuntime, leaderA)
		squadA := dbfx.Squad(t, "Handback squad A", leaderA, testutil.Cols{"handoff_mode": "direct"})
		dbfx.SquadMember(t, squadA, "agent", leaderA, testutil.Cols{"role": "leader", "custom_env": []byte(`{"SCOPE":"A"}`)})
		dbfx.SquadMember(t, squadA, "agent", x)
		squadB := dbfx.Squad(t, "Handback squad B", leaderB)
		dbfx.SquadMember(t, squadB, "agent", leaderB, testutil.Cols{"role": "leader"})
		dbfx.SquadMember(t, squadB, "agent", leaderA, testutil.Cols{"custom_env": []byte(`{"SCOPE":"B"}`)})

		parent := dbfx.Issue(t, "handback parent", testutil.Cols{
			"assignee_type": "squad", "assignee_id": squadB,
		})
		creating := dbfx.Task(t, leaderA, testutil.Cols{
			"runtime_id": leaderARuntime, "issue_id": parent, "status": "completed",
			"is_leader_task": true, "squad_id": squadA,
			"originator_user_id": testUserID, "accountable_user_id": testUserID,
		})
		child := dbfx.Issue(t, "handback child", testutil.Cols{
			"assignee_type": "agent", "assignee_id": x,
			"origin_type": "agent_create", "origin_id": creating,
		})
		xRun := dbfx.Task(t, x, testutil.Cols{
			"runtime_id": handlerTestRuntimeID(t), "issue_id": child, "status": "running",
			"originator_user_id": testUserID, "accountable_user_id": testUserID,
		})
		root := dbfx.Comment(t, parent, "leader's original comment on the parent", testutil.Cols{
			"author_type": "agent", "author_id": leaderA, "source_task_id": creating,
		})
		t.Cleanup(func() {
			testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE issue_id = ANY($1)`, []string{parent, child})
			testPool.Exec(context.Background(), `DELETE FROM comment WHERE issue_id = ANY($1)`, []string{parent, child})
		})
		// Squad B already queued its own work for A's leader in this thread.
		bForMember := dbfx.Task(t, leaderA, testutil.Cols{
			"runtime_id": leaderARuntime, "issue_id": parent, "status": "queued",
			"squad_id": squadB, "trigger_comment_id": root, "comment_thread_id": root,
		})
		return handbackFixture{leaderA: leaderA, x: x, squadA: squadA, squadB: squadB, parent: parent, xRun: xRun, root: root, bForMember: bForMember, leaderARuntime: leaderARuntime}
	}

	postFromChild := func(t *testing.T, f handbackFixture, content string) CommentResponse {
		t.Helper()
		req := withURLParam(newRequest(http.MethodPost, "/api/issues/"+f.parent+"/comments", map[string]any{
			"content": content, "parent_id": f.root,
		}), "id", f.parent)
		req.Header.Set("X-Agent-ID", f.x)
		req.Header.Set("X-Task-ID", f.xRun)
		var resp CommentResponse
		postSquadDelegationComment(t, req, &resp)
		return resp
	}

	t.Run("naming the own leader defers beside the other squad's work and hands back once it drains", func(t *testing.T) {
		f := newHandbackFixture(t)
		resp := postFromChild(t, f, squadDelegationMention(f.leaderA, "back to you"))

		var leaderOutcome *CommentTriggerOutcome
		for i := range resp.TriggerOutcomes {
			if resp.TriggerOutcomes[i].TargetType == "agent" && resp.TriggerOutcomes[i].TargetID == f.leaderA {
				leaderOutcome = &resp.TriggerOutcomes[i]
			}
		}
		if leaderOutcome == nil {
			t.Fatalf("no trigger outcome for the named leader: %+v", resp.TriggerOutcomes)
		}
		if leaderOutcome.Status != DispatchDeferred || leaderOutcome.ReasonCode != ReasonDeferred {
			t.Fatalf("hand-back outcome = (%s, %s), want deferred beside the other squad's work", leaderOutcome.Status, leaderOutcome.ReasonCode)
		}
		survivor, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(f.bForMember))
		if err != nil || survivor.Status != "queued" {
			t.Fatalf("the other squad's work did not survive: %s / %v", survivor.Status, err)
		}
		for _, id := range survivor.CoalescedCommentIds {
			if uuidToString(id) == resp.ID {
				t.Fatal("the hand-back folded into the other squad's task")
			}
		}

		// First claim: B's own work delivers with B's variables and its own
		// comment only.
		bTaskID, bLeader, bEnv := claimSquadMemberEnvForTest(t, f.leaderARuntime)
		if bLeader || bEnv["SCOPE"] != "B" {
			t.Fatalf("first claim = (leader %v, scope %v), want B's member run", bLeader, bEnv["SCOPE"])
		}
		dbfx.Exec(t, `UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1`, bTaskID)
		// The terminal wake resets the input's backoff, as a finished run
		// does in production, and the replay resolves the hand-back through
		// the production drain.
		if err := testHandler.Queries.WakeCommentDeliveryObligations(ctx, db.WakeCommentDeliveryObligationsParams{
			IssueID: parseUUID(f.parent), AgentID: parseUUID(f.leaderA),
		}); err != nil {
			t.Fatalf("wake obligations: %v", err)
		}
		if err := testHandler.DrainCommentDeliveryObligations(ctx, 50); err != nil {
			t.Fatalf("drain obligations: %v", err)
		}
		var isLeader bool
		var squadID *string
		dbfx.QueryRow(t, `
			SELECT is_leader_task, squad_id::text FROM agent_task_queue
			WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'
		`, f.parent, f.leaderA).Scan(&isLeader, &squadID)
		if !isLeader || squadID == nil || *squadID != f.squadA {
			t.Fatalf("hand-back task = (leader %v, squad %v), want the leader task of %s", isLeader, squadID, f.squadA)
		}
		aTaskID, aLeader, aEnv := claimSquadMemberEnvForTest(t, f.leaderARuntime)
		if !aLeader || aEnv["SCOPE"] != "A" {
			t.Fatalf("second claim = (leader %v, scope %v), want A's leader run", aLeader, aEnv["SCOPE"])
		}
		queuedRow, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(aTaskID))
		if err != nil {
			t.Fatal(err)
		}
		delivered := map[string]bool{uuidToString(queuedRow.TriggerCommentID): true}
		for _, id := range queuedRow.CoalescedCommentIds {
			delivered[uuidToString(id)] = true
		}
		if !delivered[resp.ID] {
			t.Fatalf("the hand-back comment never reached the leader: delivered=%v", delivered)
		}
		if delivered[f.root] {
			t.Fatalf("B's own comment was delivered to A's leader run: %v", delivered)
		}
	})

	t.Run("naming the own squad defers the same way", func(t *testing.T) {
		f := newHandbackFixture(t)
		req := withURLParam(newRequest(http.MethodPost, "/api/issues/"+f.parent+"/comments", map[string]any{
			"content": "[@Target](mention://squad/" + f.squadA + ") back to the squad", "parent_id": f.root,
		}), "id", f.parent)
		req.Header.Set("X-Agent-ID", f.x)
		req.Header.Set("X-Task-ID", f.xRun)
		var resp CommentResponse
		postSquadDelegationComment(t, req, &resp)

		for _, o := range resp.TriggerOutcomes {
			if o.TargetType == "squad" && o.TargetID == f.squadA {
				if o.Status != DispatchDeferred || o.ReasonCode != ReasonDeferred {
					t.Fatalf("@squad hand-back outcome = (%s, %s), want deferred beside the other squad's work", o.Status, o.ReasonCode)
				}
			}
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND agent_id=$2 AND status='queued'`, f.parent, f.leaderA); n != 1 {
			t.Fatalf("queued tasks for the leader = %d, want the other squad's work alone", n)
		}
	})

	t.Run("an un-named reply hands back to the own leader, not the assignee's", func(t *testing.T) {
		f := newHandbackFixture(t)
		postFromChild(t, f, "done with my part")

		// The reply names nobody: the hand-back goes to A's leader (deferred
		// beside B's queued work), never to squad B's leader or anyone else —
		// the only queued row in the thread stays B's own work.
		if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1 AND status='queued'`, f.parent); n != 1 {
			t.Fatalf("queued tasks in the thread = %d, want only the other squad's own work", n)
		}
		dbfx.Exec(t, `UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1`, f.bForMember)
		if err := testHandler.Queries.WakeCommentDeliveryObligations(ctx, db.WakeCommentDeliveryObligationsParams{
			IssueID: parseUUID(f.parent), AgentID: parseUUID(f.leaderA),
		}); err != nil {
			t.Fatalf("wake obligations: %v", err)
		}
		if err := testHandler.DrainCommentDeliveryObligations(ctx, 50); err != nil {
			t.Fatalf("drain obligations: %v", err)
		}
		var isLeader bool
		var squadID *string
		dbfx.QueryRow(t, `
			SELECT is_leader_task, squad_id::text FROM agent_task_queue
			WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'
		`, f.parent, f.leaderA).Scan(&isLeader, &squadID)
		if !isLeader || squadID == nil || *squadID != f.squadA {
			t.Fatalf("un-named hand-back = (leader %v, squad %v), want the leader task of %s", isLeader, squadID, f.squadA)
		}
	})
}

// A leader run that names ITSELF on another issue keeps the role the target
// issue gives it. The delegating squad must not overlay the run: a leader task
// of squad A mentioning its own agent on the parent issues as a plain run when
// the parent is individually assigned, and as the leader of the squad the
// parent is assigned to when it leads that one — the same as before member
// hand-backs learned to cross issues.
func TestCreateComment_LeaderSelfMentionKeepsTargetIssueRole(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	type selfMentionFixture struct {
		l, squadA, parent, lRun, lRuntime, root string
	}
	newSelfMentionFixture := func(t *testing.T, handoffMode string) selfMentionFixture {
		t.Helper()
		l := createHandlerTestAgent(t, "self mention leader", nil)
		lRuntime := dbfx.Runtime(t, "self mention leader runtime")
		dbfx.Exec(t, `UPDATE agent SET runtime_id=$1 WHERE id=$2`, lRuntime, l)
		squadA := dbfx.Squad(t, "Self mention squad A", l, testutil.Cols{"handoff_mode": handoffMode})
		dbfx.SquadMember(t, squadA, "agent", l, testutil.Cols{"role": "leader", "custom_env": []byte(`{"SCOPE":"A"}`)})

		parent := dbfx.Issue(t, "self mention parent")
		creating := dbfx.Task(t, l, testutil.Cols{
			"runtime_id": lRuntime, "issue_id": parent, "status": "completed",
			"is_leader_task": true, "squad_id": squadA,
			"originator_user_id": testUserID, "accountable_user_id": testUserID,
		})
		child := dbfx.Issue(t, "self mention child", testutil.Cols{
			"assignee_type": "squad", "assignee_id": squadA,
			"origin_type": "agent_create", "origin_id": creating,
		})
		// The child's leader run: what claiming a squad-assigned child gives L.
		lRun := dbfx.Task(t, l, testutil.Cols{
			"runtime_id": lRuntime, "issue_id": child, "status": "running",
			"is_leader_task": true, "squad_id": squadA,
			"originator_user_id": testUserID, "accountable_user_id": testUserID,
		})
		root := dbfx.Comment(t, parent, "root of the parent thread", testutil.Cols{
			"author_type": "member", "author_id": testUserID,
		})
		t.Cleanup(func() {
			testPool.Exec(context.Background(), `DELETE FROM agent_task_queue WHERE issue_id = ANY($1)`, []string{parent, child})
			testPool.Exec(context.Background(), `DELETE FROM comment WHERE issue_id = ANY($1)`, []string{parent, child})
		})
		return selfMentionFixture{l: l, squadA: squadA, parent: parent, lRun: lRun, lRuntime: lRuntime, root: root}
	}

	postSelfMention := func(t *testing.T, f selfMentionFixture) CommentResponse {
		t.Helper()
		req := withURLParam(newRequest(http.MethodPost, "/api/issues/"+f.parent+"/comments", map[string]any{
			"content": squadDelegationMention(f.l, "noting this for my next run"), "parent_id": f.root,
		}), "id", f.parent)
		req.Header.Set("X-Agent-ID", f.l)
		req.Header.Set("X-Task-ID", f.lRun)
		var resp CommentResponse
		postSquadDelegationComment(t, req, &resp)
		return resp
	}

	t.Run("individually assigned parent keeps a plain run", func(t *testing.T) {
		f := newSelfMentionFixture(t, "direct")
		dbfx.Exec(t, `UPDATE issue SET assignee_type='agent', assignee_id=$1 WHERE id=$2`, f.l, f.parent)

		resp := postSelfMention(t, f)

		var isLeader bool
		var squadID *string
		dbfx.QueryRow(t, `
			SELECT is_leader_task, squad_id::text FROM agent_task_queue
			WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'
		`, f.parent, f.l).Scan(&isLeader, &squadID)
		if isLeader || squadID != nil {
			t.Fatalf("self-mention task = (leader %v, squad %v), want a plain run", isLeader, squadID)
		}
		// The leader's child run finished posting; freeing its claim capacity
		// lets the follow-up run take the work, as a daemon would.
		dbfx.Exec(t, `UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1`, f.lRun)
		taskID, leader, env := claimSquadMemberEnvForTest(t, f.lRuntime)
		if leader || env["SCOPE"] != "" {
			t.Fatalf("claim = (leader %v, scope %q), want the agent's global environment", leader, env["SCOPE"])
		}
		row, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(taskID))
		if err != nil {
			t.Fatal(err)
		}
		if uuidToString(row.TriggerCommentID) != resp.ID {
			t.Fatalf("claimed run's trigger = %s, want the self-mention comment %s", uuidToString(row.TriggerCommentID), resp.ID)
		}
	})

	t.Run("squad-assigned parent keeps that squad's leader role", func(t *testing.T) {
		f := newSelfMentionFixture(t, "direct")
		leaderB := createHandlerTestAgent(t, "self mention B leader", nil)
		squadB := dbfx.Squad(t, "Self mention squad B", f.l)
		dbfx.SquadMember(t, squadB, "agent", f.l, testutil.Cols{"role": "leader", "custom_env": []byte(`{"SCOPE":"B"}`)})
		dbfx.SquadMember(t, squadB, "agent", leaderB)
		dbfx.Exec(t, `UPDATE issue SET assignee_type='squad', assignee_id=$1 WHERE id=$2`, squadB, f.parent)

		resp := postSelfMention(t, f)

		var isLeader bool
		var squadID *string
		dbfx.QueryRow(t, `
			SELECT is_leader_task, squad_id::text FROM agent_task_queue
			WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'
		`, f.parent, f.l).Scan(&isLeader, &squadID)
		if !isLeader || squadID == nil || *squadID != squadB {
			t.Fatalf("self-mention task = (leader %v, squad %v), want squad B's leader run", isLeader, squadID)
		}
		dbfx.Exec(t, `UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1`, f.lRun)
		taskID, leader, env := claimSquadMemberEnvForTest(t, f.lRuntime)
		if !leader || env["SCOPE"] != "B" {
			t.Fatalf("claim = (leader %v, scope %q), want squad B's leader run with its variables", leader, env["SCOPE"])
		}
		row, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(taskID))
		if err != nil {
			t.Fatal(err)
		}
		if uuidToString(row.TriggerCommentID) != resp.ID {
			t.Fatalf("claimed run's trigger = %s, want the self-mention comment %s", uuidToString(row.TriggerCommentID), resp.ID)
		}
	})

	t.Run("leader-coordination keeps the same roles", func(t *testing.T) {
		f := newSelfMentionFixture(t, "leader")
		dbfx.Exec(t, `UPDATE issue SET assignee_type='agent', assignee_id=$1 WHERE id=$2`, f.l, f.parent)

		postSelfMention(t, f)

		var isLeader bool
		var squadID *string
		dbfx.QueryRow(t, `
			SELECT is_leader_task, squad_id::text FROM agent_task_queue
			WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'
		`, f.parent, f.l).Scan(&isLeader, &squadID)
		if isLeader || squadID != nil {
			t.Fatalf("leader-mode self-mention task = (leader %v, squad %v), want a plain run", isLeader, squadID)
		}
	})
}
