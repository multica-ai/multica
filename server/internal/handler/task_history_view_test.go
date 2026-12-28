package handler

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strings"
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

func seedHistorySentinelTask(t *testing.T, agentID, issueID, status string, age string) string {
	t.Helper()
	cols := testutil.Cols{
		"issue_id":                issueID,
		"runtime_id":              handlerTestRuntimeID(t),
		"status":                  status,
		"created_at":              testutil.Raw("now() - interval '" + age + "'"),
		"result":                  testutil.Raw(`'{"output":"` + historyViewSentinel + `-result","comment":"inline reply"}'::jsonb`),
		"issue_snapshot":          testutil.Raw(`'{"v":1,"sentinel":"` + historyViewSentinel + `-snapshot"}'::jsonb`),
		"runtime_mcp_overlay":     testutil.Raw(`'{"sentinel":"` + historyViewSentinel + `-overlay"}'::jsonb`),
		"runtime_connected_apps":  testutil.Raw(`'[{"sentinel":"` + historyViewSentinel + `-apps"}]'::jsonb`),
		"session_id":              historyViewSentinel + "-session",
		"wait_reason":             historyViewSentinel + "-wait",
		"handoff_note":            "kept handoff note",
		"trigger_summary":         "kept trigger summary",
		"error":                   "kept error",
		"force_fresh_session":     true,
		"quick_actions_disabled":  true,
		"session_rollout_missing": true,
	}
	if status == "running" {
		cols["started_at"] = testutil.Raw("now()")
	}
	if status == "completed" || status == "failed" || status == "cancelled" {
		cols["completed_at"] = testutil.Raw("now()")
	}
	return dbfx.Task(t, agentID, cols)
}

func TestIssueTaskHistoryViewSkipsStoredResults(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	f := newFamilyFixture(t)
	parent := seedHistorySentinelTask(t, f.agentID, f.parentID, "completed", "2 minutes")
	child := seedHistorySentinelTask(t, f.agentID, f.childA, "failed", "1 minute")
	active := seedHistorySentinelTask(t, f.agentID, f.parentID, "running", "10 seconds")
	dbfx.Exec(t, `INSERT INTO task_usage (task_id, provider, model, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_usd_ticks, credits_micros)
		VALUES ($1, 'openai', 'history-view-model', 100, 50, 20, 10, 2000000000, 1250000)`, parent)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM task_usage WHERE task_id = $1`, parent)
	})

	for _, scope := range []string{"", "scope=subtree", "active=true", "scope=subtree&active=true"} {
		legacy := runsRequest(t, f.parentID, scope)
		historyQuery := "view=history"
		if scope != "" {
			historyQuery += "&" + scope
		}
		history := runsRequest(t, f.parentID, historyQuery)
		if len(history) != len(legacy) || len(history) == 0 {
			t.Fatalf("%s: history rows = %d, legacy rows = %d", scope, len(history), len(legacy))
		}
		byID := make(map[string]AgentTaskResponse, len(legacy))
		for _, row := range legacy {
			if row.Result == nil {
				t.Fatalf("%s: legacy row %s lost its result", scope, row.ID)
			}
			byID[row.ID] = row
		}
		for _, row := range history {
			if row.Result != nil {
				t.Fatalf("%s: history row %s returned result %v", scope, row.ID, row.Result)
			}
			want, ok := byID[row.ID]
			if !ok {
				t.Fatalf("%s: history returned unknown row %s", scope, row.ID)
			}
			want.Result = nil
			if !reflect.DeepEqual(row, want) {
				t.Fatalf("%s: history row %s differs from legacy\nhistory: %+v\nlegacy:  %+v", scope, row.ID, row, want)
			}
		}
		if scope == "" {
			var parentRow AgentTaskResponse
			for _, row := range history {
				if row.ID == parent {
					parentRow = row
				}
			}
			if len(parentRow.Usage) != 1 || parentRow.Usage[0].InputTokens != 100 {
				t.Fatalf("history view lost usage: %+v", parentRow.Usage)
			}
			if parentRow.Attribution == nil || parentRow.Attribution.Source == "" {
				t.Fatalf("history view lost attribution: %+v", parentRow.Attribution)
			}
			if parentRow.HandoffNote != "kept handoff note" || parentRow.Error == nil || *parentRow.Error != "kept error" {
				t.Fatalf("history view lost kept fields: %+v", parentRow)
			}
			_ = child
			_ = active
		}
	}

	// The lightweight projection must not transfer the sentinel columns from
	// PostgreSQL at all. A full-history request is the control that proves the
	// sentinel is stored and observable on the old path.
	primary, replica := &historySentinelPool{Pool: testPool}, &historySentinelPool{Pool: testPool}
	h := *testHandler
	h.Queries = db.New(primary)
	h.ReadSelector = dbreader.New(h.Queries, replica, nil)
	req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+f.parentID+"/task-runs?view=history", nil), "id", f.parentID)
	testutil.Call(t, h.ListTasksByIssue, req).Want(http.StatusOK)
	if primary.read || replica.read {
		t.Fatalf("history view transferred a dropped column (primary=%v replica=%v)", primary.read, replica.read)
	}
	primary.read, replica.read = false, false
	req = withURLParam(newRequest(http.MethodGet, "/api/issues/"+f.parentID+"/task-runs", nil), "id", f.parentID)
	testutil.Call(t, h.ListTasksByIssue, req).Want(http.StatusOK)
	if !primary.read && !replica.read {
		t.Fatal("legacy full-history control did not read the sentinel")
	}

	// Agent run history also drops the same unused columns, not only result.
	primary.read, replica.read = false, false
	req = withURLParam(newRequest(http.MethodGet, "/api/agents/"+f.agentID+"/tasks", nil), "id", f.agentID)
	testutil.Call(t, h.ListAgentTasks, req).Want(http.StatusOK)
	if primary.read || replica.read {
		t.Fatalf("agent history transferred a dropped column (primary=%v replica=%v)", primary.read, replica.read)
	}
}

func TestIssueTaskHistoryViewUsesHistoryQueries(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	h, recorder := newRecordingSearchHandler(t)
	f := newFamilyFixture(t)
	f.task(t, f.parentID, "completed")
	f.task(t, f.parentID, "running")

	call := func(query string) {
		t.Helper()
		req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+f.parentID+"/task-runs?"+query, nil), "id", f.parentID)
		testutil.Call(t, h.ListTasksByIssue, req).Want(http.StatusOK)
	}

	recorder.reset()
	call("view=history")
	if got := recorder.count("-- name: ListTasksByIssueHistory :many"); got != 1 {
		t.Fatalf("ListTasksByIssueHistory queries = %d, want 1", got)
	}
	if got := recorder.count("-- name: ListTasksByIssue :many"); got != 0 {
		t.Fatalf("legacy ListTasksByIssue queries = %d, want 0", got)
	}

	recorder.reset()
	call("view=history&scope=subtree")
	if got := recorder.count("-- name: ListTasksByIssueSubtreeHistory :many"); got != 1 {
		t.Fatalf("ListTasksByIssueSubtreeHistory queries = %d, want 1", got)
	}
	if got := recorder.count("-- name: ListTasksByIssueSubtree :many"); got != 0 {
		t.Fatalf("legacy ListTasksByIssueSubtree queries = %d, want 0", got)
	}

	recorder.reset()
	call("view=history&active=true")
	if got := recorder.count("-- name: ListActiveTasksByIssueHistory :many"); got != 1 {
		t.Fatalf("ListActiveTasksByIssueHistory queries = %d, want 1", got)
	}
	if got := recorder.count("-- name: ListActiveTasksByIssue :many"); got != 0 {
		t.Fatalf("legacy ListActiveTasksByIssue queries = %d, want 0", got)
	}

	recorder.reset()
	call("")
	if got := recorder.count("-- name: ListTasksByIssue :many"); got != 1 {
		t.Fatalf("legacy ListTasksByIssue queries = %d, want 1", got)
	}
	if got := recorder.count("-- name: ListTasksByIssueHistory :many"); got != 0 {
		t.Fatalf("history ListTasksByIssueHistory queries = %d, want 0", got)
	}

	req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+f.parentID+"/task-runs?view=unknown", nil), "id", f.parentID)
	testutil.Call(t, h.ListTasksByIssue, req).Want(http.StatusBadRequest)
}

// BenchmarkIssueTaskHistoryView reproduces the response-size and latency
// comparison for a 100-run issue where each completed run stored a 64 KiB
// result. Run with:
//
//	go test ./internal/handler -run '^$' -bench '^BenchmarkIssueTaskHistoryView$' -benchtime=5x -count=1
func BenchmarkIssueTaskHistoryView(b *testing.B) {
	if testHandler == nil || testPool == nil {
		b.Skip("database not available")
	}
	runtimeID := dbfx.Runtime(b, "history view benchmark runtime")
	agentID := dbfx.Agent(b, "history view benchmark agent", runtimeID)
	issueID := dbfx.Issue(b, "history view benchmark issue")
	payload := strings.Repeat("x", 64*1024)
	for i := range 100 {
		dbfx.Task(b, agentID, testutil.Cols{
			"issue_id":   issueID,
			"runtime_id": runtimeID,
			"status":     "completed",
			"created_at": testutil.Raw(fmt.Sprintf("now() - interval '%d seconds'", i+1)),
			"result":     testutil.Raw(`'{"output":"` + payload + `","comment":"done"}'::jsonb`),
			"issue_snapshot": testutil.Raw(`'{"v":1,"title_sha256":"` + strings.Repeat("a", 64) +
				`","description_sha256":"` + strings.Repeat("b", 64) + `"}'::jsonb`),
		})
	}
	request := func(query string) *http.Request {
		return withURLParam(newRequest(http.MethodGet, "/api/issues/"+issueID+"/task-runs"+query, nil), "id", issueID)
	}
	for _, tc := range []struct {
		name       string
		query      string
		wantResult bool
	}{
		{name: "legacy", query: "", wantResult: true},
		{name: "history", query: "?view=history", wantResult: false},
	} {
		b.Run(tc.name, func(b *testing.B) {
			// Verify the benchmark hit the intended projection before timing.
			var rows []AgentTaskResponse
			testutil.Call(b, testHandler.ListTasksByIssue, request(tc.query)).Want(http.StatusOK).JSON(&rows)
			if len(rows) != 100 {
				b.Fatalf("rows = %d, want 100", len(rows))
			}
			for _, row := range rows {
				if (row.Result != nil) != tc.wantResult {
					b.Fatalf("result present = %v, want %v", row.Result != nil, tc.wantResult)
				}
			}
			b.ReportAllocs()
			b.ResetTimer()
			var responseBytes int
			for range b.N {
				resp := testutil.Call(b, testHandler.ListTasksByIssue, request(tc.query)).Want(http.StatusOK)
				responseBytes = resp.Body.Len()
			}
			b.StopTimer()
			b.ReportMetric(float64(responseBytes), "response-bytes")
		})
	}
}
