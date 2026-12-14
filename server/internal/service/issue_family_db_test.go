package service

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
)

// Exercise the real capture trigger, wakeup dispatch and both runtime promoters.
func TestIssueFamilyWakeupDrainDB(t *testing.T) {
	f, s, parent, agent := wakeFixture(t)
	ctx := t.Context()
	squad := f.Squad(t, "Review", agent)
	child := f.Issue(t, "Child", testutil.Cols{"parent_issue_id": parent, "assignee_type": "squad", "assignee_id": squad})
	f.Exec(t, "UPDATE issue SET assignee_type='agent', assignee_id=$2 WHERE id=$1", parent, agent)
	f.Cleanup(t, "DELETE FROM issue_child_event WHERE parent_id=$1", parent)
	childRun := f.Task(t, agent, testutil.Cols{
		"issue_id": child, "runtime_id": testutil.Raw("(SELECT runtime_id FROM agent WHERE id='" + agent + "')"),
		"is_leader_task": true, "squad_id": squad, "status": "running",
		"originator_user_id": f.UserID, "accountable_user_id": f.UserID,
	})
	watch := wakeCreate(t, f, s, parent, WakeupInput{AgentID: agent, Kind: "event", EventTypes: []string{"task.deferred"}, Instruction: "Observe deferrals"})
	w := wakeCreate(t, f, s, parent, WakeupInput{AgentID: agent, Kind: "event", EventTypes: []string{"comment.created"}, Instruction: "Check the build"})
	comment := f.Comment(t, util.UUIDToString(parent), "build finished")
	wakeDispatch(t, s, w)
	rule, err := f.q.LocklessWakeup(ctx, w.ID)
	if err != nil {
		t.Fatal(err)
	}
	wait, err := f.q.GetAgentTask(ctx, rule.LastTaskID)
	if err != nil || wait.Status != "deferred" || wait.IssueID != parent || !strings.Contains(wait.HandoffNote.String, comment) {
		t.Fatalf("deferred wakeup: %+v %v", wait, err)
	}
	if got := f.Count(t, `SELECT count(*) FROM issue_wakeup_receipt WHERE wakeup_id=$1 AND event_type='task.deferred' AND payload->>'task_id'=$2`, watch.ID, util.UUIDToString(wait.ID)); got != 1 {
		t.Fatalf("task.deferred receipts = %d", got)
	}
	if err := s.Tasks.PromoteDueDeferredTasksForRuntime(ctx, wait.RuntimeID); err != nil {
		t.Fatal(err)
	}
	if task, err := f.q.GetAgentTask(ctx, wait.ID); err != nil || task.Status != "deferred" {
		t.Fatalf("premature promotion: %s %v", task.Status, err)
	}
	f.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1", childRun)
	claimed, _, err := s.Tasks.ClaimTasksForRuntimes(ctx, []pgtype.UUID{wait.RuntimeID}, 1)
	if err != nil || len(claimed) != 1 || claimed[0].ID != wait.ID || claimed[0].HandoffNote != wait.HandoffNote {
		t.Fatalf("claim after child completion: %+v %v", claimed, err)
	}
}

func TestIssueFamilyExecutorAssignmentsDB(t *testing.T) {
	f, s, parent, agent := wakeFixture(t)
	ctx := t.Context()
	f.Exec(t, "UPDATE agent SET max_concurrent_tasks=3 WHERE id=$1", agent)
	f.Exec(t, "UPDATE issue SET assignee_type='agent', assignee_id=$2 WHERE id=$1", parent, agent)
	f.Cleanup(t, "DELETE FROM issue_child_event WHERE parent_id=$1", parent)
	for _, title := range []string{"First", "Second", "Parent"} {
		issueID := parent
		if title != "Parent" {
			issueID = parseTestUUID(t, f.Issue(t, title, testutil.Cols{"parent_issue_id": parent, "assignee_type": "agent", "assignee_id": agent}))
			f.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", issueID)
		}
		issue, err := f.q.GetIssue(ctx, issueID)
		if err != nil {
			t.Fatal(err)
		}
		task, err := s.Tasks.EnqueueTaskForIssueByActor(ctx, issue, parseTestUUID(t, f.UserID))
		if err != nil || task.Status != "queued" {
			t.Fatalf("%s enqueue: %s %v", title, task.Status, err)
		}
		claimed, err := s.Tasks.ClaimTaskForRuntime(ctx, task.RuntimeID)
		if err != nil || claimed == nil || claimed.ID != task.ID {
			t.Fatalf("%s did not get an independent run: %+v %v", title, claimed, err)
		}
	}
}
