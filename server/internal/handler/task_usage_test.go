package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type taskUsageByUserResponse struct {
	Usage []TaskUsageData `json:"usage"`
}

func getTaskUsageByUser(t *testing.T, taskID, userID, workspaceID string) *testutil.Response {
	t.Helper()
	req := withURLParam(asUser(newRequest(http.MethodGet, "/api/tasks/"+taskID+"/usage", nil), userID), "taskId", taskID)
	req = req.WithContext(middleware.SetMemberContext(req.Context(), workspaceID, db.Member{}))
	return testutil.Call(t, testHandler.GetTaskUsageByUser, req)
}

func TestGetTaskUsageByUser_ReturnsRecordedUsage(t *testing.T) {
	_, taskID := contextReceiptFixture(t, "usage")
	dbfx.Exec(t, `
		INSERT INTO task_usage (task_id, provider, model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_usd_ticks)
		VALUES ($1, 'anthropic', 'claude-opus-5', 96000, 34000, 712000, 50000, NULL),
		       ($1, 'openai',    'gpt-5.6-terra', 31000, 12000, 158000, 11000, 3310000000)
	`, taskID)
	dbfx.Cleanup(t, `DELETE FROM task_usage WHERE task_id = $1`, taskID)

	var got taskUsageByUserResponse
	getTaskUsageByUser(t, taskID, testUserID, testWorkspaceID).Want(http.StatusOK).JSON(&got)
	if len(got.Usage) != 2 {
		t.Fatalf("usage = %+v, want two (provider, model) rows", got.Usage)
	}
	opus, terra := got.Usage[0], got.Usage[1]
	if opus.Model != "claude-opus-5" || opus.Provider != "anthropic" || opus.InputTokens != 96000 ||
		opus.OutputTokens != 34000 || opus.CacheReadTokens != 712000 || opus.CacheWriteTokens != 50000 || opus.CostUsdTicks != nil {
		t.Fatalf("opus row = %+v", opus)
	}
	if terra.Model != "gpt-5.6-terra" || terra.CostUsdTicks == nil || *terra.CostUsdTicks != 3310000000 {
		t.Fatalf("terra row = %+v", terra)
	}
}

// A run without usage is not an error: the dialog renders no chip.
func TestGetTaskUsageByUser_EmptyIsList(t *testing.T) {
	_, taskID := contextReceiptFixture(t, "usage empty")
	rec := getTaskUsageByUser(t, taskID, testUserID, testWorkspaceID).Want(http.StatusOK)
	var raw map[string]any
	rec.JSON(&raw)
	if usage, ok := raw["usage"].([]any); !ok || len(usage) != 0 {
		t.Fatalf("usage = %#v, want []", raw["usage"])
	}
}

// Usage is readable exactly where the run's transcript is.
func TestGetTaskUsageByUser_FollowsRunVisibility(t *testing.T) {
	_, taskID := contextReceiptFixture(t, "usage other workspace")
	getTaskUsageByUser(t, taskID, testUserID, "00000000-0000-0000-0000-000000000001").Want(http.StatusNotFound)

	f := newPrivateProjectFixture(t)
	agentID := seededHandlerTestAgent(t)
	secretTask := dbfx.Task(t, agentID, testutil.Cols{"issue_id": f.secretIssue, "runtime_id": testRuntimeID})
	getTaskUsageByUser(t, secretTask, f.outsider, testWorkspaceID).Want(http.StatusNotFound)
	getTaskUsageByUser(t, secretTask, f.insider, testWorkspaceID).Want(http.StatusOK)
}
