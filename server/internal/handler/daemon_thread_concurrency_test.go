package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestDaemonClaimThreadConcurrencyAndSiblingRuns(t *testing.T) {
	requireDB(t)

	runtimeID := dbfx.Runtime(t, "thread-conc-rt", testutil.Cols{
		"daemon_id":  "daemon-thread-conc",
		"provider":   "claude",
		"visibility": "public",
		"status":     "online",
	})
	agentID := dbfx.Agent(t, "LambdaConc", runtimeID, testutil.Cols{
		"max_concurrent_tasks": 6,
	})
	issueID := dbfx.Issue(t, "Parallel threads issue")
	commentA := dbfx.Comment(t, issueID, "Check landing page")
	commentB := dbfx.Comment(t, issueID, "Check analytics")

	// Completed prior run on Thread A (its session must NOT leak into Thread B).
	dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":         runtimeID,
		"issue_id":           issueID,
		"status":             "completed",
		"session_id":         "sess-thread-a-old",
		"work_dir":           "/ws/thread-a/workdir",
		"trigger_comment_id": commentA,
		"started_at":         testutil.Raw("now() - interval '5 minutes'"),
		"completed_at":       testutil.Raw("now() - interval '4 minutes'"),
	})

	// Active running task in Thread A.
	runA := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":         runtimeID,
		"issue_id":           issueID,
		"status":             "running",
		"trigger_comment_id": commentA,
		"trigger_summary":    "Check landing page",
		"started_at":         testutil.Raw("now() - interval '10 seconds'"),
	})

	// Queued task in Thread B.
	taskB := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":         runtimeID,
		"issue_id":           issueID,
		"status":             "queued",
		"trigger_comment_id": commentB,
		"trigger_summary":    "Check analytics",
	})
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id = $1`, issueID)

	// 1. Legacy daemon (without thread-concurrency-v1) cannot claim Thread B while Thread A is running.
	legacyReq := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/runtimes/"+runtimeID+"/claim", nil)
	var legacyResp struct {
		Task *AgentTaskResponse `json:"task"`
	}
	testutil.Call(t, testHandler.ClaimTaskByRuntime, withURLParam(legacyReq, "runtimeId", runtimeID)).
		Want(http.StatusOK).JSON(&legacyResp)
	if legacyResp.Task != nil {
		t.Fatalf("expected legacy daemon claim to be serialized, got task %s", legacyResp.Task.ID)
	}

	// 2. Capable daemon (with thread-concurrency-v1) claims Thread B concurrently via batch claim,
	// gets thread-scoped resume (no session from Thread A), comment_thread_id=commentB, and active_sibling_runs=[runA].
	batchReq := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/claim", map[string]any{
		"daemon_id":   "daemon-thread-conc",
		"runtime_ids": []string{runtimeID},
		"max_tasks":   2,
	})
	batchReq.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityThreadConcurrencyV1)
	var batchResp struct {
		Tasks []AgentTaskResponse `json:"tasks"`
	}
	testutil.Call(t, testHandler.ClaimTasksByRuntime, batchReq).Want(http.StatusOK).JSON(&batchResp)
	if len(batchResp.Tasks) != 1 {
		t.Fatalf("expected 1 claimed task, got %d", len(batchResp.Tasks))
	}
	claimedB := batchResp.Tasks[0]
	if claimedB.ID != taskB {
		t.Fatalf("expected claimed task %s, got %s", taskB, claimedB.ID)
	}
	if claimedB.CommentThreadID != commentB {
		t.Fatalf("expected comment_thread_id=%s, got %q", commentB, claimedB.CommentThreadID)
	}
	if claimedB.PriorSessionID != "" || claimedB.PriorWorkDir != "" {
		t.Fatalf("expected Thread B cold start without Thread A session/workdir, got session=%q workdir=%q",
			claimedB.PriorSessionID, claimedB.PriorWorkDir)
	}
	if len(claimedB.ActiveSiblingRuns) != 1 {
		t.Fatalf("expected 1 active sibling run, got %+v", claimedB.ActiveSiblingRuns)
	}
	sibling := claimedB.ActiveSiblingRuns[0]
	if sibling.TaskID != runA || sibling.AgentID != agentID || sibling.CommentThreadID != commentA || sibling.TriggerSummary != "Check landing page" {
		t.Fatalf("unexpected active sibling run payload: %+v", sibling)
	}
}
