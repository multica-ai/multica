package handler

import (
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestIssueFamilySteerClaimAndAck(t *testing.T) {
	useTaskSupplementClaimGate(t)
	f := newSupplementFixture(t, "codex", "running", true)
	squad := dbfx.Squad(t, "Release", f.agentID)
	dbfx.Exec(t, "UPDATE issue SET assignee_type='squad', assignee_id=$2 WHERE id=$1", f.issueID, squad)
	dbfx.Exec(t, `UPDATE agent_task_queue SET is_leader_task=true, squad_id=$2,
		originator_user_id=$3, accountable_user_id=$3 WHERE id=$1`, f.taskID, squad, testUserID)
	child := dbfx.Issue(t, "Release notes", testutil.Cols{
		"parent_issue_id": f.issueID, "assignee_type": "squad", "assignee_id": squad,
	})
	dbfx.Cleanup(t, "DELETE FROM issue_child_event WHERE parent_id=$1", f.issueID)
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", child)
	issue, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(child))
	if err != nil {
		t.Fatal(err)
	}
	claim := func() map[string]any {
		return claimSupplement(t, ownerClaimRequest(f.taskID, map[string]any{
			"capabilities": []string{protocol.DaemonCapabilityTaskSupplementAuthorV1},
		}))
	}
	if got := claim(); len(got) != 0 {
		t.Fatalf("expected idle poll, got %v", got)
	}
	comment := dbfx.Comment(t, child, "Review the changelog")
	wait, err := testHandler.TaskService.EnqueueTaskForSquadLeader(t.Context(), issue, parseUUID(f.agentID), parseUUID(squad), parseUUID(comment), service.OriginDerived)
	if err != nil || wait.Status != "deferred" {
		t.Fatalf("enqueue family input: %s %v", wait.Status, err)
	}
	got := claim()
	content, _ := got["content"].(string)
	if got["comment_id"] != uuidToString(wait.ID) || !strings.Contains(content, child) || !strings.Contains(content, "Review the changelog") || !strings.Contains(content, issue.Title) {
		t.Fatalf("steered input = %+v", got)
	}
	if again := claim(); len(again) != 0 {
		t.Fatalf("claimed twice: %+v", again)
	}
	req := withURLParams(newOwnerDaemonRequest(http.MethodPost, "/ack", map[string]any{"delivered": true}), "taskId", f.taskID, "commentId", uuidToString(wait.ID))
	testutil.Call(t, testHandler.AckTaskSupplement, req).Want(http.StatusOK)
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE id=$1 AND context->'family_joined'->0->>'comment_id'=$2`, f.taskID, comment); n != 1 {
		t.Fatal("missing delivery record on the running task")
	}
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1", f.taskID)
	if err := testHandler.TaskService.PromoteDueDeferredTasksForRuntime(t.Context(), wait.RuntimeID); err != nil {
		t.Fatal(err)
	}
	if task, err := testHandler.Queries.GetAgentTask(t.Context(), wait.ID); err != nil || task.Status != "cancelled" {
		t.Fatalf("joined input replayed: %s %v", task.Status, err)
	}
}
