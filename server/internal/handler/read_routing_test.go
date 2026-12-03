package handler

import (
	"context"
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// countingReplicaPool stands in for a read replica: it serves from the test
// database and counts what reached it, so a test can tell replica reads from
// primary reads without a second PostgreSQL.
type countingReplicaPool struct {
	inner   *pgxpool.Pool
	queries atomic.Int64
	begins  atomic.Int64
}

func (p *countingReplicaPool) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	p.queries.Add(1)
	return p.inner.Exec(ctx, sql, args...)
}

func (p *countingReplicaPool) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	p.queries.Add(1)
	return p.inner.Query(ctx, sql, args...)
}

func (p *countingReplicaPool) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	p.queries.Add(1)
	return p.inner.QueryRow(ctx, sql, args...)
}

func (p *countingReplicaPool) Begin(ctx context.Context) (pgx.Tx, error) {
	p.begins.Add(1)
	return p.inner.Begin(ctx)
}

func (p *countingReplicaPool) reset() {
	p.queries.Store(0)
	p.begins.Store(0)
}

func (p *countingReplicaPool) want(t *testing.T, queries, begins int64) {
	t.Helper()
	if got := p.queries.Load(); got != queries {
		t.Errorf("replica sqlc reads = %d, want %d", got, queries)
	}
	if got := p.begins.Load(); got != begins {
		t.Errorf("replica transactions = %d, want %d", got, begins)
	}
}

// useReplica points testHandler's read routing at replica for one test.
func useReplica(t *testing.T, replica dbreader.Pool) {
	t.Helper()
	previous := testHandler.ReadSelector
	testHandler.ReadSelector = dbreader.NewWithReplicaPool(testHandler.Queries, replica, nil)
	t.Cleanup(func() { testHandler.ReadSelector = previous })
}

func useCountingReplica(t *testing.T) *countingReplicaPool {
	t.Helper()
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	replica := &countingReplicaPool{inner: testPool}
	useReplica(t, replica)
	return replica
}

func issueTableRowsTestRequest() *http.Request {
	groupKey := "status:todo"
	return newRequest(http.MethodPost, "/api/issues/table/rows", issueTableRowsRequest{
		Query: issueTableQuerySpec{
			Scope: issueTableScope{Kind: "workspace"},
			Sort:  issueTableSortRequest{Field: "position", Direction: "asc"},
		},
		Group:    issueTableGroupSpec{Kind: "status"},
		GroupKey: &groupKey,
		Page:     issueTablePageRequest{Limit: 10},
	})
}

// Each Dashboard endpoint sends exactly its one rollup query to the replica;
// the membership, project and agent access checks stay on primary.
func TestDashboardRollupsReadFromReplica(t *testing.T) {
	replica := useCountingReplica(t)

	for _, endpoint := range []struct {
		path    string
		handler http.HandlerFunc
	}{
		{"/api/dashboard/usage/daily", testHandler.GetDashboardUsageDaily},
		{"/api/dashboard/usage/by-agent", testHandler.GetDashboardUsageByAgent},
		{"/api/dashboard/usage/by-squad", testHandler.GetDashboardUsageBySquad},
		{"/api/dashboard/agent-runtime", testHandler.GetDashboardAgentRunTime},
		{"/api/dashboard/squad-runtime", testHandler.GetDashboardSquadRunTime},
		{"/api/dashboard/runtime/daily", testHandler.GetDashboardRunTimeDaily},
		{"/api/dashboard/failures/daily", testHandler.GetDashboardFailuresDaily},
		{"/api/dashboard/failures/by-agent", testHandler.GetDashboardFailuresByAgent},
		{"/api/dashboard/failures/by-squad", testHandler.GetDashboardFailuresBySquad},
	} {
		t.Run(endpoint.path, func(t *testing.T) {
			replica.reset()
			testutil.Call(t, endpoint.handler, newRequest(http.MethodGet, endpoint.path+"?days=1&tz=UTC", nil)).Want(http.StatusOK)
			replica.want(t, 1, 0)
		})
	}
}

func TestDisplayReadsUseReplica(t *testing.T) {
	replica := useCountingReplica(t)

	agentID := createHandlerTestAgent(t, "ReplicaRouting", []byte("[]"))
	issueID := dbfx.Issue(t, "replica routing issue")
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": handlerTestRuntimeID(t),
		"status":     "completed",
		"issue_id":   issueID,
	})

	t.Run("agent tasks with usage", func(t *testing.T) {
		replica.reset()
		req := withURLParam(newRequest(http.MethodGet, "/api/agents/"+agentID+"/tasks?include_usage=true", nil), "id", agentID)
		var tasks []AgentTaskResponse
		testutil.Call(t, testHandler.ListAgentTasks, req).Want(http.StatusOK).JSON(&tasks)
		if len(tasks) != 1 || tasks[0].ID != taskID {
			t.Fatalf("tasks = %+v, want only %s", tasks, taskID)
		}
		// ListAgentTasks and ListAgentTaskUsage.
		replica.want(t, 2, 0)
	})

	t.Run("issue task runs", func(t *testing.T) {
		replica.reset()
		req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+issueID+"/task-runs", nil), "id", issueID)
		var tasks []AgentTaskResponse
		testutil.Call(t, testHandler.ListTasksByIssue, req).Want(http.StatusOK).JSON(&tasks)
		if len(tasks) != 1 || tasks[0].ID != taskID {
			t.Fatalf("tasks = %+v, want only %s", tasks, taskID)
		}
		// ListTasksByIssue and ListIssueTaskUsage.
		replica.want(t, 2, 0)
	})

	t.Run("active issue task runs stay on primary", func(t *testing.T) {
		replica.reset()
		req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+issueID+"/task-runs?active=true", nil), "id", issueID)
		testutil.Call(t, testHandler.ListTasksByIssue, req).Want(http.StatusOK)
		replica.want(t, 0, 0)
	})

	t.Run("agent task snapshot", func(t *testing.T) {
		replica.reset()
		testutil.Call(t, testHandler.ListWorkspaceAgentTaskSnapshot, newRequest(http.MethodGet, "/api/agent-task-snapshot", nil)).Want(http.StatusOK)
		replica.want(t, 1, 0)
	})

	t.Run("all chat sessions", func(t *testing.T) {
		replica.reset()
		req := withChatTestWorkspaceCtx(t, newRequest(http.MethodGet, "/api/chat/sessions?status=all", nil))
		testutil.Call(t, testHandler.ListChatSessions, req).Want(http.StatusOK)
		replica.want(t, 1, 0)
	})

	t.Run("issue search", func(t *testing.T) {
		replica.reset()
		testutil.Call(t, testHandler.SearchIssues, newRequest(http.MethodGet, "/api/issues/search?q=replica-routing-needle", nil)).Want(http.StatusOK)
		replica.want(t, 0, 1)
	})

	t.Run("issue table rows", func(t *testing.T) {
		replica.reset()
		testutil.Call(t, testHandler.ListIssueTableRows, issueTableRowsTestRequest()).Want(http.StatusOK)
		replica.want(t, 0, 1)
	})

	for _, endpoint := range []struct {
		path    string
		handler http.HandlerFunc
	}{
		{"/api/inbox", testHandler.ListInbox},
		{"/api/inbox/unread-summary", testHandler.UnreadInboxSummary},
		{"/api/inbox/snoozed", testHandler.ListSnoozedInbox},
		{"/api/inbox/archived/page", testHandler.ListArchivedInboxPage},
	} {
		t.Run(endpoint.path, func(t *testing.T) {
			replica.reset()
			testutil.Call(t, inboxWorkspaceHandler(endpoint.handler), inboxRequest(http.MethodGet, endpoint.path, testWorkspaceID)).Want(http.StatusOK)
			replica.want(t, 0, 1)
		})
	}
}

// A replica that refuses connections must not fail transaction reads: the
// begin falls back to primary through each read's own wrapping of the error.
func TestReplicaTransactionReadsFallBackWhenReplicaIsDown(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	down, err := pgxpool.New(context.Background(), "postgres://multica:multica@127.0.0.1:1/multica?sslmode=disable&connect_timeout=1")
	if err != nil {
		t.Fatalf("create unreachable pool: %v", err)
	}
	t.Cleanup(down.Close)

	for _, call := range []struct {
		name string
		run  func(t *testing.T)
	}{
		{"issue search", func(t *testing.T) {
			testutil.Call(t, testHandler.SearchIssues, newRequest(http.MethodGet, "/api/issues/search?q=replica-down-needle", nil)).Want(http.StatusOK)
		}},
		{"inbox", func(t *testing.T) {
			testutil.Call(t, inboxWorkspaceHandler(testHandler.ListInbox), inboxRequest(http.MethodGet, "/api/inbox", testWorkspaceID)).Want(http.StatusOK)
		}},
		{"issue table rows", func(t *testing.T) {
			testutil.Call(t, testHandler.ListIssueTableRows, issueTableRowsTestRequest()).Want(http.StatusOK)
		}},
	} {
		t.Run(call.name, func(t *testing.T) {
			// A fresh selector per read, so each one meets the down replica
			// instead of a circuit an earlier read already opened.
			useReplica(t, down)
			call.run(t)
		})
	}
}
