package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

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

func TestIssueSearchReadsFromReplica(t *testing.T) {
	replica := useCountingReplica(t)

	testutil.Call(t, testHandler.SearchIssues, newRequest(http.MethodGet, "/api/issues/search?q=replica-routing-needle", nil)).Want(http.StatusOK)
	replica.want(t, 0, 1)
}

type stubProgress struct {
	caughtUpTo time.Time
}

func (p stubProgress) CaughtUpTo() (time.Time, bool) { return p.caughtUpTo, true }

// useWatermarkGate routes testHandler's write-triggered reads through a gate
// whose replica has caught up to caughtUpTo.
func useWatermarkGate(t *testing.T, caughtUpTo time.Time) {
	t.Helper()
	previous := testHandler.ReadWatermark
	testHandler.ReadWatermark = dbreader.NewWatermarkGate(stubProgress{caughtUpTo: caughtUpTo}, nil)
	t.Cleanup(func() { testHandler.ReadWatermark = previous })
}

func withReadAfter(req *http.Request, watermark time.Time) *http.Request {
	q := req.URL.Query()
	q.Set(QueryReadAfter, strconv.FormatInt(watermark.UnixMilli(), 10))
	req.URL.RawQuery = q.Encode()
	return req
}

// The client refetches these lists right after a write (its own mutation or a
// realtime event). They may use the replica only when it holds every write the
// request's watermark covers; otherwise a refetch could read the old state and
// the client would keep it.
func TestWriteTriggeredReadsFollowWatermark(t *testing.T) {
	replica := useCountingReplica(t)

	agentID := createHandlerTestAgent(t, "ReplicaRouting", []byte("[]"))
	issueID := dbfx.Issue(t, "replica routing issue")
	dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": handlerTestRuntimeID(t),
		"status":     "completed",
		"issue_id":   issueID,
	})

	type endpoint struct {
		name    string
		handler http.HandlerFunc
		request func() *http.Request
		// What a replica read of this endpoint sends to the replica.
		replicaQueries, replicaBegins int64
	}
	endpoints := []endpoint{
		{"issue table rows", testHandler.ListIssueTableRows, issueTableRowsTestRequest, 0, 1},
		{"agent tasks with usage", testHandler.ListAgentTasks, func() *http.Request {
			return withURLParam(newRequest(http.MethodGet, "/api/agents/"+agentID+"/tasks?include_usage=true", nil), "id", agentID)
		}, 2, 0},
		{"issue task runs", testHandler.ListTasksByIssue, func() *http.Request {
			return withURLParam(newRequest(http.MethodGet, "/api/issues/"+issueID+"/task-runs", nil), "id", issueID)
		}, 2, 0},
		{"agent task snapshot", testHandler.ListWorkspaceAgentTaskSnapshot, func() *http.Request {
			return newRequest(http.MethodGet, "/api/agent-task-snapshot", nil)
		}, 1, 0},
		{"all chat sessions", testHandler.ListChatSessions, func() *http.Request {
			return withChatTestWorkspaceCtx(t, newRequest(http.MethodGet, "/api/chat/sessions?status=all", nil))
		}, 1, 0},
	}
	for _, inbox := range []struct{ path string }{{"/api/inbox"}, {"/api/inbox/snoozed"}, {"/api/inbox/archived/page"}} {
		handler := map[string]http.HandlerFunc{
			"/api/inbox":               testHandler.ListInbox,
			"/api/inbox/snoozed":       testHandler.ListSnoozedInbox,
			"/api/inbox/archived/page": testHandler.ListArchivedInboxPage,
		}[inbox.path]
		path := inbox.path
		endpoints = append(endpoints, endpoint{path, inboxWorkspaceHandler(handler), func() *http.Request {
			return inboxRequest(http.MethodGet, path, testWorkspaceID)
		}, 0, 1})
	}

	now := time.Now()
	for _, tc := range []struct {
		name       string
		caughtUpTo time.Time
		watermark  *time.Time
		onReplica  bool
	}{
		{"no watermark stays on primary", now.Add(time.Hour), nil, false},
		{"replica holding the watermark serves it", now.Add(time.Hour), &now, true},
		{"replica behind the watermark stays on primary", now.Add(-time.Second), &now, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			useWatermarkGate(t, tc.caughtUpTo)
			for _, e := range endpoints {
				t.Run(e.name, func(t *testing.T) {
					replica.reset()
					req := e.request()
					if tc.watermark != nil {
						req = withReadAfter(req, *tc.watermark)
					}
					testutil.Call(t, ReadWatermarkHeaders(e.handler).ServeHTTP, req).Want(http.StatusOK)
					if tc.onReplica {
						replica.want(t, e.replicaQueries, e.replicaBegins)
					} else {
						replica.want(t, 0, 0)
					}
				})
			}
		})
	}
}

// One unread summary answers every request of an account that joined its
// generation, whatever their watermarks, so it never uses the replica.
func TestUnreadInboxSummaryStaysOnPrimary(t *testing.T) {
	replica := useCountingReplica(t)
	useWatermarkGate(t, time.Now().Add(time.Hour))

	req := withReadAfter(inboxRequest(http.MethodGet, "/api/inbox/unread-summary", testWorkspaceID), time.Now())
	testutil.Call(t, ReadWatermarkHeaders(inboxWorkspaceHandler(testHandler.UnreadInboxSummary)).ServeHTTP, req).Want(http.StatusOK)
	replica.want(t, 0, 0)
}

func TestReadWatermarkHeaders(t *testing.T) {
	var gotReadAfter string
	h := ReadWatermarkHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotReadAfter = dbreader.ReadAfter(r.Context())
		w.WriteHeader(http.StatusNoContent)
	}))

	t.Run("a write response is stamped after the handler runs", func(t *testing.T) {
		before := time.Now().UnixMilli()
		req := httptest.NewRequest(http.MethodPost, "/api/issues?read_after=123", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)

		stamp, err := strconv.ParseInt(rec.Header().Get(HeaderWriteAt), 10, 64)
		if err != nil || stamp < before {
			t.Fatalf("%s = %q, want a Unix millisecond time >= %d", HeaderWriteAt, rec.Header().Get(HeaderWriteAt), before)
		}
		if gotReadAfter != "123" {
			t.Fatalf("handler saw watermark %q, want 123", gotReadAfter)
		}
	})

	t.Run("a read response is not stamped", func(t *testing.T) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/issues", nil))
		if got := rec.Header().Get(HeaderWriteAt); got != "" {
			t.Fatalf("GET response %s = %q, want none", HeaderWriteAt, got)
		}
		if gotReadAfter != "" {
			t.Fatalf("handler saw watermark %q without the header", gotReadAfter)
		}
	})

	t.Run("a streamed write response is stamped before its first flush", func(t *testing.T) {
		streaming := ReadWatermarkHeaders(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if err := http.NewResponseController(w).Flush(); err != nil {
				t.Fatalf("flush through the stamping writer: %v", err)
			}
		}))
		rec := httptest.NewRecorder()
		streaming.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/daemon/claim", nil))
		if !rec.Flushed || rec.Header().Get(HeaderWriteAt) == "" {
			t.Fatalf("flushed = %v, %s = %q; want a flushed, stamped response", rec.Flushed, HeaderWriteAt, rec.Header().Get(HeaderWriteAt))
		}
	})
}

// busyReplicaPool hands out no connection: every begin waits for its deadline,
// as a pool with all connections checked out does.
type busyReplicaPool struct{ begins atomic.Int64 }

func (*busyReplicaPool) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, context.DeadlineExceeded
}

func (*busyReplicaPool) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, context.DeadlineExceeded
}

func (*busyReplicaPool) QueryRow(context.Context, string, ...any) pgx.Row {
	return nil
}

func (p *busyReplicaPool) Begin(ctx context.Context) (pgx.Tx, error) {
	p.begins.Add(1)
	<-ctx.Done()
	return nil, ctx.Err()
}

// Reads that begin their own transaction must not fail because the replica
// refuses connections: the begin falls back to primary.
func TestReplicaTransactionReadsFallBackWhenReplicaIsDown(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	down, err := pgxpool.New(context.Background(), "postgres://multica:multica@127.0.0.1:1/multica?sslmode=disable&connect_timeout=1")
	if err != nil {
		t.Fatalf("create unreachable pool: %v", err)
	}
	t.Cleanup(down.Close)

	for _, read := range []struct {
		name    string
		handler http.HandlerFunc
		request func() *http.Request
	}{
		{"issue search", testHandler.SearchIssues, func() *http.Request {
			return newRequest(http.MethodGet, "/api/issues/search?q=replica-down-needle", nil)
		}},
		{"inbox", inboxWorkspaceHandler(testHandler.ListInbox), func() *http.Request {
			return withReadAfter(inboxRequest(http.MethodGet, "/api/inbox", testWorkspaceID), time.Now())
		}},
		{"issue table rows", testHandler.ListIssueTableRows, func() *http.Request {
			return withReadAfter(issueTableRowsTestRequest(), time.Now())
		}},
	} {
		t.Run(read.name, func(t *testing.T) {
			// A fresh selector per read, so each one meets the down replica
			// instead of a circuit an earlier read opened.
			useReplica(t, down)
			useWatermarkGate(t, time.Now().Add(time.Hour))
			testutil.Call(t, ReadWatermarkHeaders(read.handler).ServeHTTP, read.request()).Want(http.StatusOK)
		})
	}
}

// The inbox read guard gives a begin only a short budget. A replica pool with
// no connection to spare within it must send the read to primary, as a busy
// primary pool would have queued it, instead of answering 503.
func TestInboxFallsBackWhenReplicaPoolIsBusy(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	busy := &busyReplicaPool{}
	useReplica(t, busy)
	useWatermarkGate(t, time.Now().Add(time.Hour))

	req := withReadAfter(inboxRequest(http.MethodGet, "/api/inbox", testWorkspaceID), time.Now())
	testutil.Call(t, ReadWatermarkHeaders(inboxWorkspaceHandler(testHandler.ListInbox)).ServeHTTP, req).Want(http.StatusOK)
	if busy.begins.Load() != 1 {
		t.Fatalf("replica begins = %d, want 1 before falling back", busy.begins.Load())
	}
}

// stalledSetupTx begins at once but never answers a statement.
type stalledSetupTx struct{ pgx.Tx }

func (stalledSetupTx) Exec(ctx context.Context, _ string, _ ...any) (pgconn.CommandTag, error) {
	<-ctx.Done()
	return pgconn.CommandTag{}, ctx.Err()
}

func (stalledSetupTx) Rollback(context.Context) error { return nil }

// stalledSetupReplicaPool hands out connections that cannot prepare a read in
// time, as an overloaded replica does.
type stalledSetupReplicaPool struct{ busyReplicaPool }

func (p *stalledSetupReplicaPool) Begin(context.Context) (pgx.Tx, error) {
	p.begins.Add(1)
	return stalledSetupTx{}, nil
}

// The inbox read guard's setup budget covers its SET LOCAL statements as well
// as the begin; a replica too slow to run them must leave the read to primary.
func TestInboxFallsBackWhenReplicaSetupTimesOut(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	stalled := &stalledSetupReplicaPool{}
	useReplica(t, stalled)
	useWatermarkGate(t, time.Now().Add(time.Hour))

	req := withReadAfter(inboxRequest(http.MethodGet, "/api/inbox", testWorkspaceID), time.Now())
	testutil.Call(t, ReadWatermarkHeaders(inboxWorkspaceHandler(testHandler.ListInbox)).ServeHTTP, req).Want(http.StatusOK)
	if stalled.begins.Load() != 1 {
		t.Fatalf("replica begins = %d, want 1 before falling back", stalled.begins.Load())
	}
}
