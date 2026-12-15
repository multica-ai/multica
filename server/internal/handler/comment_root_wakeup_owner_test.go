package handler

import (
	"context"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// An issue wakeup anchored to a thread (--parent) only decides where the woken
// run replies. Neither the wakeup nor the reruns and retries that inherit its
// anchor may become an owner of the member's root, or a plain reply in that
// thread starts both agents (#11890).
func TestConversationRootOwnersIgnoreWakeupThreadAnchor(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	leader := createHandlerTestAgent(t, "Wakeup anchor leader", nil)
	worker := createHandlerTestAgent(t, "Wakeup anchor worker", nil)
	issueID := dbfx.Issue(t, "Wakeup thread anchor")
	issue, err := testHandler.Queries.GetIssue(ctx, parseUUID(issueID))
	if err != nil {
		t.Fatal(err)
	}
	workerTask := func(cols testutil.Cols) string {
		t.Helper()
		base := testutil.Cols{"issue_id": issueID, "runtime_id": handlerTestRuntimeID(t), "status": "completed"}
		for k, v := range cols {
			base[k] = v
		}
		return dbfx.Task(t, worker, base)
	}
	wakeupEvidence := func(rootID string) testutil.Cols {
		return testutil.Cols{
			"trigger_comment_id": rootID, "trigger_evidence_kind": "issue_wakeup",
			"trigger_evidence_ref_id": testutil.Raw("gen_random_uuid()"),
		}
	}
	owners := func(commentID string) []string {
		t.Helper()
		comment, err := testHandler.Queries.GetComment(ctx, parseUUID(commentID))
		if err != nil {
			t.Fatal(err)
		}
		got, _ := testHandler.routeConversationOwnersForRoot(ctx, issue, comment, testUserID, commentTriggerComputeOptions{})
		ids := make([]string, 0, len(got))
		for _, trigger := range got {
			ids = append(ids, uuidToString(trigger.Agent.ID))
		}
		return ids
	}
	wantOwners := func(label, commentID string, want ...string) {
		t.Helper()
		got := owners(commentID)
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("%s: owners=%v, want %v", label, got, want)
		}
	}

	// The leader answered the member's root; a wakeup for the worker was then
	// anchored to the same thread and fired.
	rootID := dbfx.Comment(t, issueID, "Member root without a mention")
	dbfx.Task(t, leader, testutil.Cols{"issue_id": issueID, "trigger_comment_id": rootID, "runtime_id": handlerTestRuntimeID(t), "status": "completed"})
	wakeupID := workerTask(wakeupEvidence(rootID))
	wantOwners("fired wakeup", rootID, leader)

	// A manual rerun records its own evidence but keeps the anchor as its
	// trigger; a rerun of that rerun and a system retry keep it too.
	rerunID := workerTask(testutil.Cols{"trigger_comment_id": rootID, "trigger_evidence_kind": "issue_assignment", "rerun_of_task_id": wakeupID, "status": "failed"})
	retryID := workerTask(testutil.Cols{"trigger_comment_id": rootID, "trigger_evidence_kind": "issue_assignment", "retry_of_task_id": rerunID})
	workerTask(testutil.Cols{"trigger_comment_id": rootID, "trigger_evidence_kind": "issue_assignment", "rerun_of_task_id": retryID})
	wantOwners("rerun and retry chain of a wakeup", rootID, leader)

	// A comment that reached a rerun as a request repoints its trigger and
	// folds the anchor into coalesced_comment_ids. The run owns the new
	// comment, never the anchor.
	requestID := dbfx.Comment(t, issueID, "Explicit request to the worker", testutil.Cols{"parent_id": rootID})
	workerTask(testutil.Cols{
		"trigger_comment_id": requestID, "trigger_evidence_kind": "comment", "rerun_of_task_id": wakeupID,
		"coalesced_comment_ids": testutil.Raw(fmt.Sprintf("ARRAY['%s']::uuid[]", rootID)),
	})
	wantOwners("anchor folded into a rerun", rootID, leader)
	wantOwners("comment the rerun received", requestID, worker)

	// A root whose only tasks are an anchored wakeup and its rerun has no owner.
	anchorOnlyID := dbfx.Comment(t, issueID, "Root only used as a wakeup anchor")
	anchorWakeup := workerTask(wakeupEvidence(anchorOnlyID))
	workerTask(testutil.Cols{"trigger_comment_id": anchorOnlyID, "trigger_evidence_kind": "issue_assignment", "rerun_of_task_id": anchorWakeup})
	wantOwners("anchor-only root", anchorOnlyID)
}

// End to end through the real rerun, preview and create paths: a member
// reruns a failed wakeup that a squad leader anchored on the member's root.
// A plain reply in that thread must still preview and queue only the leader.
func TestCommentTriggers_PlainReplyAfterWakeupRerunRoutesOnlyLeader(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	leaderID := createHandlerTestAgent(t, "Wakeup rerun leader", nil)
	workerID := createHandlerTestAgent(t, "Wakeup rerun worker", nil)
	squadID := createCommentTriggerPreviewSquad(t, "Wakeup rerun squad", leaderID)
	issueID := createCommentTriggerPreviewIssue(t, "wakeup rerun routing #11890", "squad", squadID)

	rootID := postCommentForTriggerPreviewTest(t, issueID, map[string]any{"content": "please look into this"})
	if got := countQueuedCommentTriggerTasks(t, issueID, leaderID); got != 1 {
		t.Fatalf("root queued leader tasks = %d, want 1", got)
	}
	dbfx.Exec(t, `UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE issue_id=$1 AND agent_id=$2`, issueID, leaderID)

	wakeupID := dbfx.Task(t, workerID, testutil.Cols{
		"issue_id": issueID, "runtime_id": handlerTestRuntimeID(t), "status": "failed",
		"trigger_comment_id": rootID, "trigger_evidence_kind": "issue_wakeup",
		"trigger_evidence_ref_id": testutil.Raw("gen_random_uuid()"),
	})
	rerun, err := testHandler.TaskService.RerunIssue(ctx, parseUUID(issueID), parseUUID(wakeupID), pgtype.UUID{}, parseUUID(testUserID), false, nil)
	if err != nil {
		t.Fatal(err)
	}
	if uuidToString(rerun.TriggerCommentID) != rootID {
		t.Fatalf("fixture: rerun trigger = %s, want the wakeup anchor %s", uuidToString(rerun.TriggerCommentID), rootID)
	}
	dbfx.Exec(t, `UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1`, uuidToString(rerun.ID))

	replyParent := rootID
	preview := previewCommentTriggersForTest(t, issueID, CommentTriggerPreviewRequest{Content: "any update?", ParentID: &replyParent})
	requirePreviewAgents(t, preview, leaderID)

	postCommentForTriggerPreviewTest(t, issueID, map[string]any{"content": "any update?", "parent_id": rootID})
	if got := countQueuedCommentTriggerTasks(t, issueID, leaderID); got != 1 {
		t.Fatalf("plain reply queued leader tasks = %d, want 1", got)
	}
	if got := countQueuedCommentTriggerTasks(t, issueID, workerID); got != 0 {
		t.Fatalf("plain reply queued worker tasks = %d, want 0", got)
	}
}
