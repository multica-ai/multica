package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// An agent assignee's runs that no daemon has claimed yet follow the issue's
// status and assignee (MUL-10519, MUL-10597). Claimed work, comment runs and
// other agents' runs are never touched.

type unclaimedRunsFixture struct {
	runtimeID string
	issueID   string
}

func newUnclaimedRunsFixture(t *testing.T, name string, issue testutil.Cols) unclaimedRunsFixture {
	t.Helper()
	runtimeID := dbfx.Runtime(t, name+" runtime")
	issueID := dbfx.Issue(t, name+" issue", issue)
	t.Cleanup(func() { dbfx.Exec(t, "DELETE FROM agent_task_queue WHERE issue_id = $1", issueID) })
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
	t.Cleanup(func() { dbfx.Exec(t, "DELETE FROM agent_task_queue WHERE issue_id = $1", issueID) })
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
