package handler

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// An agent assignee's runs that no daemon has claimed yet follow the issue's
// status and assignee (MUL-10519, MUL-10597); a squad's follow its assignee. Claimed work, comment runs and
// other agents' runs are never touched.

type unclaimedRunsFixture struct {
	runtimeID string
	issueID   string
}

func newUnclaimedRunsFixture(t *testing.T, name string, issue testutil.Cols) unclaimedRunsFixture {
	t.Helper()
	runtimeID := dbfx.Runtime(t, name+" runtime")
	issueID := dbfx.Issue(t, name+" issue", issue)
	t.Cleanup(func() { dbfx.Exec(t, testutil.DeleteTasksWhere("issue_id = $1"), issueID) })
	return unclaimedRunsFixture{runtimeID: runtimeID, issueID: issueID}
}

func (f unclaimedRunsFixture) task(t *testing.T, agentID string, cols testutil.Cols) string {
	t.Helper()
	base := testutil.Cols{"issue_id": f.issueID, "runtime_id": f.runtimeID, "status": "queued"}
	for k, v := range cols {
		base[k] = v
	}
	if base["status"] == "running" || base["status"] == "dispatched" {
		base["dispatched_at"] = testutil.Raw("now()")
	}
	if base["status"] == "running" {
		base["started_at"] = testutil.Raw("now()")
	}
	return dbfx.Task(t, agentID, base)
}

// commentRun is a run answering a comment in its own thread, as a mention
// queues it.
func (f unclaimedRunsFixture) commentRun(t *testing.T, agentID, step string) string {
	t.Helper()
	commentID := dbfx.Comment(t, f.issueID, "can you take a look?")
	t.Cleanup(func() { dbfx.Exec(t, "DELETE FROM comment WHERE id = $1", commentID) })
	return f.task(t, agentID, testutil.Cols{
		"trigger_comment_id": commentID, "comment_thread_id": commentID, "workflow_step": step,
	})
}

func wantRunStatus(t *testing.T, label, taskID, want string) {
	t.Helper()
	if got := taskStatus(t, taskID); got != want {
		t.Fatalf("%s: status %q, want %q", label, got, want)
	}
}

// assignmentRuns lists an agent's unfinished runs on the issue outside every
// comment thread, newest first: id, status and step.
func assignmentRuns(t *testing.T, issueID, agentID string) [][3]string {
	t.Helper()
	rows, err := testPool.Query(t.Context(), `SELECT id::text, status, COALESCE(workflow_step, '') FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND comment_thread_id IS NULL
		  AND status IN ('queued', 'deferred', 'dispatched', 'running')
		ORDER BY created_at DESC, id DESC`, issueID, agentID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out [][3]string
	for rows.Next() {
		var r [3]string
		if err := rows.Scan(&r[0], &r[1], &r[2]); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func TestUnclaimedRunsOfThePreviousOwnerAreCancelledOnReassign(t *testing.T) {
	f := newUnclaimedRunsFixture(t, "unclaimed reassign", testutil.Cols{"status": "in_progress"})
	holder := dbfx.Agent(t, "unclaimed reassign holder", f.runtimeID)
	other := dbfx.Agent(t, "unclaimed reassign other", f.runtimeID)
	next := dbfx.Agent(t, "unclaimed reassign next", f.runtimeID)
	dbfx.Exec(t, `UPDATE issue SET assignee_type = 'agent', assignee_id = $2 WHERE id = $1`, f.issueID, holder)
	queued := f.task(t, holder, nil)
	running := f.task(t, holder, testutil.Cols{"status": "running"})
	comment := f.commentRun(t, holder, "in_progress")
	otherQueued := f.task(t, other, nil)

	updateIssueForTest(t, f.issueID, map[string]any{"assignee_type": "agent", "assignee_id": next}).Want(http.StatusOK)

	wantRunStatus(t, "previous owner's queued run", queued, "cancelled")
	wantRunStatus(t, "previous owner's running run", running, "running")
	wantRunStatus(t, "previous owner's comment run", comment, "queued")
	wantRunStatus(t, "another agent's queued run", otherQueued, "queued")
	if runs := assignmentRuns(t, f.issueID, next); len(runs) != 1 || runs[0][1] != "queued" {
		t.Fatalf("new owner's runs = %v, want one queued run", runs)
	}
}

func TestBatchUnassignCancelsOnlyUnclaimedAssignmentRuns(t *testing.T) {
	f := newUnclaimedRunsFixture(t, "batch unassign", testutil.Cols{"status": "in_progress"})
	agent := dbfx.Agent(t, "batch unassign holder", f.runtimeID)
	dbfx.Exec(t, "UPDATE issue SET assignee_type='agent', assignee_id=$2 WHERE id=$1", f.issueID, agent)
	queued := f.task(t, agent, nil)
	running := f.task(t, agent, testutil.Cols{"status": "running"})
	comment := f.commentRun(t, agent, "in_progress")
	before := tasksOn(t, f.issueID)

	testutil.Call(t, testHandler.BatchUpdateIssues, newRequest("POST", "/api/issues/batch-update", map[string]any{
		"issue_ids": []string{f.issueID},
		"updates":   map[string]any{"assignee_type": nil, "assignee_id": nil},
	})).Want(http.StatusOK)

	if _, kind, id := issueStatusAndAssignee(t, f.issueID); kind != "" || id != "" {
		t.Fatalf("assignee after clearing = %q %q", kind, id)
	}
	wantRunStatus(t, "assignment", queued, "cancelled")
	wantRunStatus(t, "running", running, "running")
	wantRunStatus(t, "comment", comment, "queued")
	if got := tasksOn(t, f.issueID); got != before {
		t.Fatalf("run count after batch unassign = %d, want %d (unchanged)", got, before)
	}
}

// The previous owner is a squad: its leader's waiting run is cancelled the same
// way, and the one assignment run left belongs to the new owner. Two of the
// new owners run as the same agent as the old squad, so its waiting run would
// otherwise take the slot the new assignment needs (MUL-12381).
func TestUnclaimedRunOfThePreviousSquadIsCancelledOnReassign(t *testing.T) {
	runtimeID := dbfx.Runtime(t, "unclaimed squad reassign runtime")
	leader := dbfx.Agent(t, "unclaimed squad reassign leader", runtimeID)
	other := dbfx.Agent(t, "unclaimed squad reassign other", runtimeID)
	squadA := dbfx.Squad(t, "unclaimed squad reassign A", leader)
	squadB := dbfx.Squad(t, "unclaimed squad reassign B", leader)

	type run struct{ agent, squad string }
	liveRuns := func(t *testing.T, issueID string) []run {
		t.Helper()
		rows, err := testPool.Query(t.Context(), `SELECT agent_id::text, COALESCE(squad_id::text, '') FROM agent_task_queue
			WHERE issue_id = $1 AND status IN ('queued', 'deferred', 'dispatched', 'running')`, issueID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []run
		for rows.Next() {
			var r run
			if err := rows.Scan(&r.agent, &r.squad); err != nil {
				t.Fatal(err)
			}
			out = append(out, r)
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		return out
	}
	batchUpdate := func(t *testing.T, issueID string, updates map[string]any) {
		t.Helper()
		testutil.Call(t, testHandler.BatchUpdateIssues, newRequest("POST", "/api/issues/batch-update", map[string]any{
			"issue_ids": []string{issueID}, "updates": updates,
		})).Want(http.StatusOK)
	}
	singleUpdate := func(t *testing.T, issueID string, updates map[string]any) {
		t.Helper()
		updateIssueForTest(t, issueID, updates).Want(http.StatusOK)
	}

	for _, target := range []struct {
		name, assigneeType, assigneeID string
		want                           []run
	}{
		{"the leader in person", "agent", leader, []run{{leader, ""}}},
		{"another squad of the same leader", "squad", squadB, []run{{leader, squadB}}},
		{"another agent", "agent", other, []run{{other, ""}}},
		{"a member", "member", testUserID, nil},
	} {
		for _, write := range []struct {
			name   string
			update func(*testing.T, string, map[string]any)
		}{{"update", singleUpdate}, {"batch", batchUpdate}} {
			t.Run(target.name+"/"+write.name, func(t *testing.T) {
				issue := blockerTestIssue(t, map[string]any{"status": "todo", "assignee_type": "squad", "assignee_id": squadA})
				t.Cleanup(func() { dbfx.Exec(t, testutil.DeleteTasksWhere("issue_id = $1"), issue.ID) })
				if got := liveRuns(t, issue.ID); !slices.Equal(got, []run{{leader, squadA}}) {
					t.Fatalf("runs after assigning squad A = %v, want its leader's run", got)
				}

				write.update(t, issue.ID, map[string]any{"assignee_type": target.assigneeType, "assignee_id": target.assigneeID})

				if got := liveRuns(t, issue.ID); !slices.Equal(got, target.want) {
					t.Fatalf("runs after reassigning = %v, want %v", got, target.want)
				}
			})
		}
	}
}

// Only the squad's own unclaimed assignment work goes, workflow stages and
// reruns included: its comment runs, wakeups and claimed work stay, and so does
// another squad's run.
func TestReassigningFromASquadKeepsItsOtherRuns(t *testing.T) {
	f := newUnclaimedRunsFixture(t, "unclaimed squad keep", testutil.Cols{"status": "in_progress"})
	leader := dbfx.Agent(t, "unclaimed squad keep leader", f.runtimeID)
	next := dbfx.Agent(t, "unclaimed squad keep next", f.runtimeID)
	squadID := dbfx.Squad(t, "unclaimed squad keep squad", leader)
	otherSquad := dbfx.Squad(t, "unclaimed squad keep other squad", leader)
	dbfx.Exec(t, `UPDATE issue SET assignee_type = 'squad', assignee_id = $2 WHERE id = $1`, f.issueID, squadID)
	stage := func(squad string, cols testutil.Cols) string {
		base := testutil.Cols{"squad_id": squad, "is_leader_task": true, "status": "deferred", "fire_at": testutil.Raw("now()")}
		for k, v := range cols {
			base[k] = v
		}
		return f.task(t, leader, base)
	}
	finished := stage(squadID, testutil.Cols{"status": "completed", "fire_at": nil, "completed_at": testutil.Raw("now()")})
	rerun, err := testHandler.TaskService.RerunIssue(t.Context(), parseUUID(f.issueID), parseUUID(finished), pgtype.UUID{}, parseUUID(testUserID), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	// After the rerun, which clears the leader's other waiting runs itself.
	assignment := stage(squadID, nil)
	handedOver := stage(squadID, testutil.Cols{"context": `{"workflow_handoff_revision": 1}`})
	commentID := dbfx.Comment(t, f.issueID, "squad, can you take a look?")
	t.Cleanup(func() { dbfx.Exec(t, "DELETE FROM comment WHERE id = $1", commentID) })
	kept := map[string][2]string{
		"comment run":         {stage(squadID, testutil.Cols{"trigger_comment_id": commentID, "comment_thread_id": commentID}), "deferred"},
		"wakeup":              {stage(squadID, testutil.Cols{"context": `{"wakeup_id": "` + uuid.NewString() + `"}`}), "deferred"},
		"running run":         {stage(squadID, testutil.Cols{"status": "running", "fire_at": nil}), "running"},
		"another squad's run": {stage(otherSquad, nil), "deferred"},
	}

	updateIssueForTest(t, f.issueID, map[string]any{"assignee_type": "agent", "assignee_id": next}).Want(http.StatusOK)

	wantRunStatus(t, "squad's assignment run", assignment, "cancelled")
	wantRunStatus(t, "squad's workflow stage run", handedOver, "cancelled")
	wantRunStatus(t, "squad's rerun", uuidToString(rerun.ID), "cancelled")
	for label, run := range kept {
		wantRunStatus(t, label, run[0], run[1])
	}
}

// A run a workflow step queued for the squad goes like any other assignment
// run, whether the issue was created in the step or moved into it, and however
// many steps are waiting. The new owner's run is then the only one left.
func TestReassigningFromASquadCancelsItsWorkflowRuns(t *testing.T) {
	seedTestCatalog(t)
	runtimeID := dbfx.Runtime(t, "unclaimed squad steps runtime")
	leader := dbfx.Agent(t, "unclaimed squad steps leader", runtimeID)
	squadID := dbfx.Squad(t, "unclaimed squad steps squad", leader)
	projectID := createWorkflowTestProject(t, "unclaimed squad steps project")
	for _, step := range []string{"in_progress", "in_review"} {
		setColumnHandoff(t, projectID, step, map[string]any{"handler": map[string]any{"type": "squad", "id": squadID}}).Want(http.StatusOK)
	}
	for _, tc := range []struct {
		name, createdIn string
		moves           []string
		waiting         int
	}{
		{"created in the step", "in_progress", nil, 1},
		{"moved into the step", "todo", []string{"in_progress"}, 1},
		{"two steps waiting", "todo", []string{"in_progress", "in_review"}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issue := blockerTestIssue(t, map[string]any{"status": tc.createdIn, "project_id": projectID})
			t.Cleanup(func() { dbfx.Exec(t, testutil.DeleteTasksWhere("issue_id = $1"), issue.ID) })
			for _, status := range tc.moves {
				updateIssueForTest(t, issue.ID, map[string]any{"status": status}).Want(http.StatusOK)
			}
			const live = `SELECT count(*) FROM agent_task_queue
				WHERE issue_id = $1 AND status IN ('queued', 'deferred') AND squad_id IS NOT DISTINCT FROM $2`
			if n := dbfx.Count(t, live, issue.ID, squadID); n != tc.waiting {
				t.Fatalf("squad runs waiting = %d, want %d", n, tc.waiting)
			}

			updateIssueForTest(t, issue.ID, map[string]any{"assignee_type": "agent", "assignee_id": leader}).Want(http.StatusOK)

			if n := dbfx.Count(t, live, issue.ID, squadID); n != 0 {
				t.Fatalf("squad runs left after reassigning = %d, want none", n)
			}
			if n := dbfx.Count(t, live, issue.ID, nil); n != 1 {
				t.Fatalf("leader's own runs = %d, want one", n)
			}
		})
	}
}

func TestUnclaimedReviewRunIsCancelledWhenTheIssueLeavesReview(t *testing.T) {
	f := newUnclaimedRunsFixture(t, "unclaimed leave review", testutil.Cols{"status": "in_review"})
	reviewer := dbfx.Agent(t, "unclaimed leave review reviewer", f.runtimeID)
	dbfx.Exec(t, `UPDATE issue SET assignee_type = 'agent', assignee_id = $2 WHERE id = $1`, f.issueID, reviewer)
	queued := f.task(t, reviewer, testutil.Cols{"workflow_step": "in_review"})
	comment := f.commentRun(t, reviewer, "in_review")

	updateIssueForTest(t, f.issueID, map[string]any{"status": "blocked"}).Want(http.StatusOK)

	wantRunStatus(t, "queued review run", queued, "cancelled")
	wantRunStatus(t, "comment run", comment, "queued")
}

func TestUnclaimedRunMovesWithTheIssueOtherwise(t *testing.T) {
	f := newUnclaimedRunsFixture(t, "unclaimed follow", testutil.Cols{"status": "todo"})
	owner := dbfx.Agent(t, "unclaimed follow owner", f.runtimeID)
	dbfx.Exec(t, `UPDATE issue SET assignee_type = 'agent', assignee_id = $2 WHERE id = $1`, f.issueID, owner)
	queued := f.task(t, owner, testutil.Cols{"workflow_step": "todo"})
	comment := f.commentRun(t, owner, "todo")

	updateIssueForTest(t, f.issueID, map[string]any{"status": "in_progress"}).Want(http.StatusOK)

	wantRunStatus(t, "queued run", queued, "queued")
	if got := taskWorkflowStep(t, queued); got != "in_progress" {
		t.Fatalf("queued run step = %q, want in_progress", got)
	}
	if got := taskWorkflowStep(t, comment); got != "todo" {
		t.Fatalf("comment run step = %q, want it kept at todo", got)
	}
	updateIssueForTest(t, f.issueID, map[string]any{"title": "renamed"}).Want(http.StatusOK)
	wantRunStatus(t, "queued run after a title edit", queued, "queued")
}

// handoffFixture is an issue in a project whose in_progress step hands to
// implementer and whose in_review step hands to reviewer.
func handoffFixture(t *testing.T, name, implementer, reviewer string) (unclaimedRunsFixture, string) {
	t.Helper()
	seedTestCatalog(t)
	runtimeID := dbfx.Runtime(t, name+" runtime")
	if implementer == "" {
		implementer = dbfx.Agent(t, name+" implementer", runtimeID)
	}
	if reviewer == "" {
		reviewer = implementer
	}
	projectID := deliveryProject(t, name+" project", implementer)
	setColumnHandoff(t, projectID, "in_review", handToAgent(reviewer, "Review it.")).Want(http.StatusOK)
	issueID := dbfx.Issue(t, name+" issue", testutil.Cols{
		"project_id": projectID, "status": "in_progress", "assignee_type": "agent", "assignee_id": implementer,
	})
	t.Cleanup(func() { dbfx.Exec(t, testutil.DeleteTasksWhere("issue_id = $1"), issueID) })
	return unclaimedRunsFixture{runtimeID: runtimeID, issueID: issueID}, implementer
}

// MUL-10597: a mention queued the next step's handler before the issue moved
// there. The mention run answers its comment at the old step; the handoff
// still gets a run bound to the step it entered.
func TestHandoffIsNotAbsorbedByACommentRun(t *testing.T) {
	runtimeID := dbfx.Runtime(t, "handoff comment runtime")
	reviewer := dbfx.Agent(t, "handoff comment reviewer", runtimeID)
	f, _ := handoffFixture(t, "handoff comment", "", reviewer)
	f.runtimeID = runtimeID
	comment := f.commentRun(t, reviewer, "in_progress")

	updateIssueForTest(t, f.issueID, map[string]any{"status": "in_review"}).Want(http.StatusOK)

	if got := taskWorkflowStep(t, comment); got != "in_progress" {
		t.Fatalf("comment run step = %q, want it kept", got)
	}
	runs := assignmentRuns(t, f.issueID, reviewer)
	if len(runs) != 1 || runs[0][2] != "in_review" {
		t.Fatalf("reviewer's handoff runs = %v, want one bound to in_review", runs)
	}
}

// A handoff into a step the same agent handles reuses its queued run, which
// moves to the entered step.
func TestHandoffReusesTheAgentsQueuedRun(t *testing.T) {
	f, agent := handoffFixture(t, "handoff reuse", "", "")
	queued := f.task(t, agent, testutil.Cols{"workflow_step": "in_progress"})

	updateIssueForTest(t, f.issueID, map[string]any{"status": "in_review"}).Want(http.StatusOK)

	runs := assignmentRuns(t, f.issueID, agent)
	if len(runs) != 1 || runs[0][0] != queued || runs[0][2] != "in_review" {
		t.Fatalf("runs = %v, want the queued run moved to in_review", runs)
	}
}

// A run a daemon already claimed keeps its step and its brief; the handoff
// waits behind it with a run of its own.
func TestHandoffWaitsBehindAClaimedRun(t *testing.T) {
	f, agent := handoffFixture(t, "handoff claimed", "", "")
	claimed := f.task(t, agent, testutil.Cols{"status": "dispatched", "workflow_step": "in_progress"})

	updateIssueForTest(t, f.issueID, map[string]any{"status": "in_review"}).Want(http.StatusOK)

	if got := taskWorkflowStep(t, claimed); got != "in_progress" {
		t.Fatalf("claimed run step = %q, want it kept", got)
	}
	runs := assignmentRuns(t, f.issueID, agent)
	if len(runs) != 2 || runs[0][1] != "deferred" || runs[0][2] != "in_review" {
		t.Fatalf("runs = %v, want a deferred run for in_review behind the claimed one", runs)
	}
	// Once the claimed run finishes, the promoter releases the handoff run.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, claimed)
	if err := testHandler.TaskService.PromoteDueDeferredTasksForRuntime(t.Context(), parseUUID(f.runtimeID)); err != nil {
		t.Fatal(err)
	}
	if runs := assignmentRuns(t, f.issueID, agent); len(runs) != 1 || runs[0][1] != "queued" {
		t.Fatalf("runs after the claimed one finished = %v, want the handoff run queued", runs)
	}
}

// The step's handler got the issue before, and its run from then is still
// waiting when the issue comes back. The handoff reuses that run only by moving
// it to the step it entered, so the run can finish the step.
func TestHandoffBackToTheSameAgentMovesItsWaitingRun(t *testing.T) {
	runtimeID := dbfx.Runtime(t, "handoff back runtime")
	reviewer := dbfx.Agent(t, "handoff back reviewer", runtimeID)
	f, _ := handoffFixture(t, "handoff back", "", reviewer)
	f.runtimeID = runtimeID
	waiting := f.task(t, reviewer, testutil.Cols{"workflow_step": "todo"})

	updateIssueForTest(t, f.issueID, map[string]any{"status": "in_review"}).Want(http.StatusOK)

	runs := assignmentRuns(t, f.issueID, reviewer)
	if len(runs) != 1 || runs[0][0] != waiting || runs[0][2] != "in_review" {
		t.Fatalf("reviewer's runs = %v, want its waiting run moved to in_review", runs)
	}
}

// A squad's waiting stage run is not the leader's own run: a handoff from the
// squad to its leader in person gets a run of its own, which survives the
// confirmation's default of stopping the squad's runs.
func TestHandoffFromASquadToItsLeaderGetsItsOwnRun(t *testing.T) {
	runtimeID := dbfx.Runtime(t, "handoff squad leader runtime")
	leader := dbfx.Agent(t, "handoff squad leader", runtimeID)
	f, _ := handoffFixture(t, "handoff squad leader", "", leader)
	f.runtimeID = runtimeID
	squadID := dbfx.Squad(t, "handoff squad leader squad", leader)
	t.Cleanup(func() { dbfx.Exec(t, testutil.DeleteSquadByID, squadID) })
	dbfx.Exec(t, `UPDATE issue SET assignee_type = 'squad', assignee_id = $2 WHERE id = $1`, f.issueID, squadID)
	stage := f.task(t, leader, testutil.Cols{"squad_id": squadID, "is_leader_task": true, "workflow_step": "in_progress"})

	updateIssueForTest(t, f.issueID, map[string]any{"status": "in_review", "stop_previous_assignee_runs": true}).Want(http.StatusOK)

	wantRunStatus(t, "squad stage run", stage, "cancelled")
	var own int
	dbfx.QueryRow(t, `SELECT count(*) FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND squad_id IS NULL
		  AND status IN ('queued', 'deferred') AND workflow_step = 'in_review'`, f.issueID, leader).Scan(&own)
	if own != 1 {
		t.Fatalf("leader's own runs for in_review = %d, want one", own)
	}
}

// Once the status and assignee have committed, losing the request must not
// leave the new handler idle or report a skipped handoff on the timeline.
func TestHandoffStartsReviewerAfterRequestCancellation(t *testing.T) {
	reviewer := dbfx.Agent(t, "handoff reviewer", dbfx.Runtime(t, "handoff reviewer runtime"))
	f, _ := handoffFixture(t, "handoff disconnect", "", reviewer)
	caller := newRunOnlyAutopilotFixture(t, reviewer, testUserID)
	h := *testHandler
	h.Bus = events.New()
	var handoffRun string
	h.Bus.Subscribe(protocol.EventIssueUpdated, func(e events.Event) {
		if e.ActorType != "agent" || e.ActorID != caller.LeaderAgentID {
			t.Errorf("handoff actor = %s %s, want agent %s", e.ActorType, e.ActorID, caller.LeaderAgentID)
		}
		payload, _ := e.Payload.(map[string]any)
		if handoff, ok := payload["workflow_handoff"].(map[string]string); ok && handoff["to_id"] == reviewer {
			handoffRun = handoff["run"]
		}
	})

	req := withURLParam(newRequest("PUT", "/api/issues/"+f.issueID, map[string]any{"status": "in_review"}), "id", f.issueID)
	req.Header.Set("X-Agent-ID", caller.LeaderAgentID)
	req.Header.Set("X-Task-ID", caller.LeaderTaskID)
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()
	afterUnclaimedRunsReconciledHook = func(context.Context) { cancel() }
	t.Cleanup(func() { afterUnclaimedRunsReconciledHook = nil })
	testutil.Call(t, h.UpdateIssue, req.WithContext(ctx)).Want(http.StatusOK)

	if ctx.Err() != context.Canceled {
		t.Fatal("request was not cancelled before the handoff decision")
	}
	status, assigneeType, assigneeID := issueStatusAndAssignee(t, f.issueID)
	if status != "in_review" || assigneeType != "agent" || assigneeID != reviewer {
		t.Fatalf("committed issue = %s %s %s, want in_review assigned to agent %s", status, assigneeType, assigneeID, reviewer)
	}
	if runs := assignmentRuns(t, f.issueID, reviewer); len(runs) != 1 || runs[0][1] != "queued" || runs[0][2] != "in_review" {
		t.Errorf("reviewer's runs = %v, want one queued run for in_review", runs)
	}
	if handoffRun != "true" {
		t.Errorf("workflow_handoff.run = %q, want true", handoffRun)
	}
}

func TestBatchHandoffFinishesOnlyCommittedIssueAfterCancellation(t *testing.T) {
	reviewer := dbfx.Agent(t, "batch reviewer", dbfx.Runtime(t, "batch reviewer runtime"))
	first, _ := handoffFixture(t, "batch disconnect first", "", reviewer)
	next, owner := handoffFixture(t, "batch disconnect next", "", reviewer)
	req := workflowRequest(http.MethodPost, "/api/issues/batch", map[string]any{
		"issue_ids": []string{first.issueID, next.issueID},
		"updates":   map[string]any{"status": "in_review"},
	})
	ctx, cancel := context.WithCancel(req.Context())
	defer cancel()

	// The update event is published synchronously between the run decision
	// and dispatch. Only the first issue has committed at this point.
	h := *testHandler
	h.Bus = events.New()
	h.Bus.Subscribe(protocol.EventIssueUpdated, func(events.Event) { cancel() })
	testutil.Call(t, h.BatchUpdateIssues, req.WithContext(ctx)).Want(http.StatusOK)

	if runs := assignmentRuns(t, first.issueID, reviewer); len(runs) != 1 || runs[0][1] != "queued" || runs[0][2] != "in_review" {
		t.Errorf("first issue's runs = %v, want one queued run for in_review", runs)
	}
	if status, kind, id := issueStatusAndAssignee(t, next.issueID); status != "in_progress" || kind != "agent" || id != owner {
		t.Errorf("next issue = %s %s %s, want unchanged", status, kind, id)
	}
}

// A daemon claims the agent's waiting run while the handoff into its own step
// is being decided. The claimed run keeps the step it was queued for, and the
// handoff waits behind it with a run of its own, so the entered step runs
// once.
func TestHandoffRacingAClaimRunsTheStepOnce(t *testing.T) {
	f, agent := handoffFixture(t, "handoff claim race", "", "")
	waiting := f.task(t, agent, testutil.Cols{"workflow_step": "in_progress"})
	afterUnclaimedRunsReconciledHook = func(ctx context.Context) {
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'dispatched', dispatched_at = now() WHERE id = $1`, waiting)
	}
	t.Cleanup(func() { afterUnclaimedRunsReconciledHook = nil })

	updateIssueForTest(t, f.issueID, map[string]any{"status": "in_review"}).Want(http.StatusOK)

	if got := taskWorkflowStep(t, waiting); got != "in_progress" {
		t.Fatalf("claimed run step = %q, want it kept at in_progress", got)
	}
	var forStep int
	dbfx.QueryRow(t, `SELECT count(*) FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2 AND workflow_step = 'in_review'
		  AND status IN ('queued', 'deferred', 'dispatched', 'running')`, f.issueID, agent).Scan(&forStep)
	if forStep != 1 {
		t.Fatalf("runs bound to in_review = %d, want one", forStep)
	}
}

// A suppressed handoff into the agent's own step admits no run, but the
// agent's waiting run still moves to the entered step.
func TestSuppressedHandoffStillMovesTheWaitingRun(t *testing.T) {
	f, agent := handoffFixture(t, "handoff suppressed", "", "")
	waiting := f.task(t, agent, testutil.Cols{"workflow_step": "in_progress"})

	updateIssueForTest(t, f.issueID, map[string]any{"status": "in_review", "suppress_run": true}).Want(http.StatusOK)

	runs := assignmentRuns(t, f.issueID, agent)
	if len(runs) != 1 || runs[0][0] != waiting || runs[0][2] != "in_review" {
		t.Fatalf("runs = %v, want the waiting run moved to in_review", runs)
	}
}

// A later handoff completes before the earlier suppressed write finishes.
// The run reused by that later handoff must stay on the current step.
func TestSuppressedHandoffKeepsNewerStep(t *testing.T) {
	f, agent := handoffFixture(t, "overlapping handoffs", seededReadyAgentID(t), "")
	waiting := f.task(t, agent, testutil.Cols{"workflow_step": "in_progress"})
	afterUnclaimedRunsReconciledHook = func(context.Context) {
		afterUnclaimedRunsReconciledHook = nil
		updateIssueForTest(t, f.issueID, map[string]any{"status": "in_progress"}).Want(http.StatusOK)
	}
	t.Cleanup(func() { afterUnclaimedRunsReconciledHook = nil })
	updateIssueForTest(t, f.issueID, map[string]any{"status": "in_review", "suppress_run": true}).Want(http.StatusOK)
	status, _, _ := issueStatusAndAssignee(t, f.issueID)
	if status != "in_progress" {
		t.Fatalf("final issue status = %q, want in_progress", status)
	}
	if got := taskWorkflowStep(t, waiting); got != status {
		t.Errorf("queued step = %q, want %q", got, status)
	}
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='dispatched', dispatched_at=now() WHERE id=$1", waiting)
	agentUpdateIssue(t, f.issueID, agent, waiting, map[string]any{"status": "in_review"}).Want(http.StatusOK)
}

// The same overlap without suppress_run: the earlier handoff is overtaken
// before its admission runs. It neither pulls the reused run back nor queues
// a run for the step the issue left.
func TestOvertakenHandoffAdmitsNoRun(t *testing.T) {
	f, agent := handoffFixture(t, "overtaken handoff", seededReadyAgentID(t), "")
	waiting := f.task(t, agent, testutil.Cols{"workflow_step": "in_progress"})
	afterUnclaimedRunsReconciledHook = func(context.Context) {
		afterUnclaimedRunsReconciledHook = nil
		updateIssueForTest(t, f.issueID, map[string]any{"status": "in_progress"}).Want(http.StatusOK)
	}
	t.Cleanup(func() { afterUnclaimedRunsReconciledHook = nil })

	updateIssueForTest(t, f.issueID, map[string]any{"status": "in_review"}).Want(http.StatusOK)

	runs := assignmentRuns(t, f.issueID, agent)
	if len(runs) != 1 || runs[0][0] != waiting || runs[0][2] != "in_progress" {
		t.Fatalf("runs = %v, want only the waiting run, on in_progress", runs)
	}
}
