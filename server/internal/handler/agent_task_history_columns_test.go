package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const historyViewSentinel = "provider-only-history-sentinel"

type historySentinelPool struct {
	*pgxpool.Pool
	read bool
}

type historySentinelRows struct {
	pgx.Rows
	pool *historySentinelPool
}

func (p *historySentinelPool) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	rows, err := p.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return &historySentinelRows{Rows: rows, pool: p}, nil
}

func (r *historySentinelRows) Next() bool {
	if !r.Rows.Next() {
		return false
	}
	for _, raw := range r.RawValues() {
		if bytes.Contains(raw, []byte(historyViewSentinel)) {
			r.pool.read = true
		}
	}
	return true
}

// ListAgentTasks is the agent run-history read. It omits columns only claim /
// transcript paths consume, but its response must still match the full task
// row converted through taskToResponse.
func TestListAgentTasksSkipsUnusedColumnsAndKeepsResponseFields(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	runtimeID := dbfx.Runtime(t, "history projection runtime")
	agentID := dbfx.Agent(t, "history projection agent", runtimeID)
	issueID := dbfx.Issue(t, "history projection issue")
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":              runtimeID,
		"issue_id":                issueID,
		"status":                  "completed",
		"completed_at":            testutil.Raw("now()"),
		"error":                   "kept error",
		"trigger_summary":         "kept trigger summary",
		"handoff_note":            "kept handoff note",
		"branch_name":             "kept-branch",
		"work_dir":                "/workspace/ws-1/task-1",
		"delivered_comment_ids":   testutil.Raw("ARRAY['00000000-0000-0000-0000-000000000001']::uuid[]"),
		"result":                  testutil.Raw(`'{"output":"` + historyViewSentinel + `-result","comment":"inline reply"}'::jsonb`),
		"issue_snapshot":          testutil.Raw(`'{"v":1,"sentinel":"` + historyViewSentinel + `-snapshot"}'::jsonb`),
		"runtime_mcp_overlay":     testutil.Raw(`'{"sentinel":"` + historyViewSentinel + `-overlay"}'::jsonb`),
		"runtime_connected_apps":  testutil.Raw(`'[{"sentinel":"` + historyViewSentinel + `-apps"}]'::jsonb`),
		"session_id":              historyViewSentinel + "-session",
		"wait_reason":             historyViewSentinel + "-wait",
		"force_fresh_session":     true,
		"quick_actions_disabled":  true,
		"session_rollout_missing": true,
	})

	// The full row through taskToResponse is the pre-optimization response
	// (except result, which run history has always left out).
	full, err := testHandler.Queries.GetAgentTask(t.Context(), parseUUID(taskID))
	if err != nil {
		t.Fatalf("get seeded task: %v", err)
	}
	full.Result = nil
	want := []AgentTaskResponse{taskToResponse(full, testWorkspaceID)}
	testHandler.hydrateTaskRuntimeIdentity(t.Context(), parseUUID(testWorkspaceID), []db.AgentTaskQueue{full}, want)
	wantJSON, err := json.Marshal(want[0])
	if err != nil {
		t.Fatal(err)
	}

	req := withURLParam(newRequest(http.MethodGet, "/api/agents/"+agentID+"/tasks", nil), "id", agentID)
	resp := testutil.Call(t, testHandler.ListAgentTasks, req).Want(http.StatusOK)
	var got []AgentTaskResponse
	resp.JSON(&got)
	if len(got) != 1 {
		t.Fatalf("got %d rows, want 1", len(got))
	}
	gotJSON, err := json.Marshal(got[0])
	if err != nil {
		t.Fatal(err)
	}
	var wantMap, gotMap map[string]any
	if err := json.Unmarshal(wantJSON, &wantMap); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(gotJSON, &gotMap); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotMap, wantMap) {
		t.Fatalf("ListAgentTasks response fields changed\n got: %s\nwant: %s", gotJSON, wantJSON)
	}

	// A full-history request is the control proving the sentinel columns are
	// stored, while ListAgentTasks must not transfer them from PostgreSQL.
	primary, replica := &historySentinelPool{Pool: testPool}, &historySentinelPool{Pool: testPool}
	h := *testHandler
	h.Queries = db.New(primary)
	h.ReadSelector = dbreader.New(h.Queries, replica, nil)
	req = withURLParam(newRequest(http.MethodGet, "/api/agents/"+agentID+"/tasks", nil), "id", agentID)
	testutil.Call(t, h.ListAgentTasks, req).Want(http.StatusOK)
	if primary.read || replica.read {
		t.Fatalf("ListAgentTasks transferred a dropped column (primary=%v replica=%v)", primary.read, replica.read)
	}

	// Control: the sentinel columns are stored on the row; the full task-run
	// history read observes them through the same pool.
	primary.read, replica.read = false, false
	req = withURLParam(newRequest(http.MethodGet, "/api/issues/"+issueID+"/task-runs", nil), "id", issueID)
	testutil.Call(t, h.ListTasksByIssue, req).Want(http.StatusOK)
	if !primary.read && !replica.read {
		t.Fatal("control: sentinel columns were not observed on the full row")
	}
}
