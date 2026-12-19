package handler

import (
	"bytes"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestCompleteTaskCompletionReplayAfterRuntimeOffline(t *testing.T) {
	runtimeID := dbfx.Runtime(t, "terminal completion replay runtime")
	agentID := dbfx.Agent(t, "terminal completion replay agent", runtimeID)
	issueID := dbfx.Issue(t, "terminal completion replay issue")

	for _, tc := range []struct {
		name         string
		status       string
		failure      any
		responseCode int
	}{
		{"runtime offline", "failed", "runtime_offline", http.StatusConflict},
		{"already completed", "completed", nil, http.StatusOK},
		{"different terminal reason", "failed", "agent_error.unknown", http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cols := testutil.Cols{
				"runtime_id": runtimeID, "issue_id": issueID,
				"status": tc.status, "failure_reason": tc.failure, "completed_at": testutil.Raw("now()"),
			}
			if tc.status == "completed" {
				cols["result"] = testutil.Raw(`'{"output":"original result"}'::jsonb`)
			}
			taskID := dbfx.Task(t, agentID, cols)
			before, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(taskID))
			if err != nil {
				t.Fatal(err)
			}

			req := newOwnerDaemonRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/complete", map[string]any{"output": "a late result"})
			response := testutil.Call(t, testHandler.CompleteTask, withURLParam(req, "taskId", taskID)).Want(tc.responseCode)
			if tc.responseCode == http.StatusConflict {
				var body struct {
					Code string `json:"code"`
				}
				response.JSON(&body)
				if body.Code != "task_completion_runtime_offline" {
					t.Fatalf("conflict code = %q", body.Code)
				}
			}

			after, err := testHandler.Queries.GetAgentTask(t.Context(), before.ID)
			if err != nil {
				t.Fatal(err)
			}
			if after.Status != before.Status || after.FailureReason != before.FailureReason || !bytes.Equal(after.Result, before.Result) {
				t.Fatalf("replay changed stored task: status=%q reason=%v result=%s", after.Status, after.FailureReason, after.Result)
			}
		})
	}
}
