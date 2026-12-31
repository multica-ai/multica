package handler

import (
	"context"
	"errors"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/inboxread"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// beginCountingPool stands in for a replica on the test database and counts
// the transactions begun on it.
type beginCountingPool struct {
	*pgxpool.Pool
	begins atomic.Int32
}

func (p *beginCountingPool) Begin(ctx context.Context) (pgx.Tx, error) {
	p.begins.Add(1)
	return p.Pool.Begin(ctx)
}

// replicaInboxReads are the inbox reads that run on the read replica when one
// is configured.
var replicaInboxReads = []struct {
	name, path string
	archived   bool
	// summary marks the cross-workspace unread summary, which answers with a
	// count per workspace instead of the rows.
	summary bool
	handler func(*Handler, http.ResponseWriter, *http.Request)
}{
	{name: "list", path: "/api/inbox", handler: (*Handler).ListInbox},
	{name: "archived page", path: "/api/inbox/archived/page", archived: true, handler: (*Handler).ListArchivedInboxPage},
	{name: "unread summary", path: "/api/inbox/unread-summary", summary: true, handler: (*Handler).UnreadInboxSummary},
}

// eachReplicaInboxRead runs check for every replica inbox read, each against a
// fresh workspace with two notifications that read returns, and passes it a
// call that serves the read with the given replica and counts the workspace's
// rows.
func eachReplicaInboxRead(t *testing.T, check func(t *testing.T, read func(replica dbreader.ReplicaPool) int)) {
	for _, endpoint := range replicaInboxReads {
		t.Run(endpoint.name, func(t *testing.T) {
			workspaceID := limitInboxWorkspace(t, "Inbox replica "+endpoint.name)
			seedInboxRows(t, workspaceID, testUserID, 2, time.Now().UTC(), time.Millisecond)
			if endpoint.archived {
				dbfx.Exec(t, `UPDATE inbox_item SET archived = true WHERE workspace_id = $1`, workspaceID)
			}
			check(t, func(replica dbreader.ReplicaPool) int {
				t.Helper()
				h := *testHandler
				h.ReadSelector = dbreader.New(h.Queries, replica, nil)
				serve := func(w http.ResponseWriter, r *http.Request) { endpoint.handler(&h, w, r) }
				res := testutil.Call(t, inboxWorkspaceHandler(serve), inboxRequest(http.MethodGet, endpoint.path, workspaceID)).Want(http.StatusOK)
				if endpoint.summary {
					var summary []InboxWorkspaceUnreadResponse
					res.JSON(&summary)
					for _, row := range summary {
						if row.WorkspaceID == workspaceID {
							return int(row.Count)
						}
					}
					return 0
				}
				if endpoint.archived {
					var page archivedInboxPageResponse
					res.JSON(&page)
					return len(page.Items)
				}
				var items []InboxItemResponse
				res.JSON(&items)
				return len(items)
			})
		})
	}
}

func TestInboxReadsFromConfiguredReplica(t *testing.T) {
	eachReplicaInboxRead(t, func(t *testing.T, read func(dbreader.ReplicaPool) int) {
		replica := &beginCountingPool{Pool: testPool}
		if rows := read(replica); rows != 2 || replica.begins.Load() != 1 {
			t.Fatalf("rows = %d, replica transactions = %d; want 2 rows read in one replica transaction", rows, replica.begins.Load())
		}
	})
}

func TestInboxFreshReadsBypassReplica(t *testing.T) {
	for _, endpoint := range replicaInboxReads {
		t.Run(endpoint.name, func(t *testing.T) {
			workspaceID := limitInboxWorkspace(t, "Inbox fresh "+endpoint.name)
			seedInboxRows(t, workspaceID, testUserID, 2, time.Now().UTC(), time.Millisecond)
			if endpoint.archived {
				dbfx.Exec(t, `UPDATE inbox_item SET archived = true WHERE workspace_id = $1`, workspaceID)
			}
			replica := &beginCountingPool{Pool: testPool}
			h := *testHandler
			h.ReadSelector = dbreader.New(h.Queries, replica, nil)
			serve := func(w http.ResponseWriter, r *http.Request) { endpoint.handler(&h, w, r) }
			res := testutil.Call(t, inboxWorkspaceHandler(serve), inboxRequest(http.MethodGet, endpoint.path+"?fresh=1", workspaceID)).Want(http.StatusOK)

			var rows int
			switch {
			case endpoint.summary:
				var summary []InboxWorkspaceUnreadResponse
				res.JSON(&summary)
				for _, row := range summary {
					if row.WorkspaceID == workspaceID {
						rows = int(row.Count)
					}
				}
			case endpoint.archived:
				var page archivedInboxPageResponse
				res.JSON(&page)
				rows = len(page.Items)
			default:
				var items []InboxItemResponse
				res.JSON(&items)
				rows = len(items)
			}
			if rows != 2 || replica.begins.Load() != 0 {
				t.Fatalf("rows = %d, replica transactions = %d; want 2 rows read from primary (0 replica tx)", rows, replica.begins.Load())
			}
		})
	}
}

func TestInboxReadsFallBackToPrimaryWhenReplicaIsUnreachable(t *testing.T) {
	replica, err := pgxpool.New(context.Background(), "postgres://multica:multica@127.0.0.1:1/multica?sslmode=disable&connect_timeout=1")
	if err != nil {
		t.Fatalf("create unreachable pool: %v", err)
	}
	defer replica.Close()
	eachReplicaInboxRead(t, func(t *testing.T, read func(dbreader.ReplicaPool) int) {
		if rows := read(replica); rows != 2 {
			t.Fatalf("rows = %d, want the 2 rows from primary", rows)
		}
	})
}

// stalledReplicaPool hands out no connection until the caller gives up, as a
// saturated or slow-to-dial replica pool does.
type stalledReplicaPool struct{ *pgxpool.Pool }

func (stalledReplicaPool) Begin(ctx context.Context) (pgx.Tx, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestInboxReadsFallBackToPrimaryWhenReplicaConnectionTimesOut(t *testing.T) {
	eachReplicaInboxRead(t, func(t *testing.T, read func(dbreader.ReplicaPool) int) {
		if rows := read(stalledReplicaPool{Pool: testPool}); rows != 2 {
			t.Fatalf("rows = %d, want the 2 rows from primary", rows)
		}
	})
}

func TestInboxReadPostgresTimeoutAndLocalSettings(t *testing.T) {
	conn, err := testPool.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	var before string
	if err := conn.QueryRow(context.Background(), "SHOW statement_timeout").Scan(&before); err != nil {
		t.Fatal(err)
	}
	g := inboxread.New(inboxread.Config{Concurrency: 1, StatementTimeout: 50 * time.Millisecond})
	start := time.Now()
	err = g.Run(context.Background(), "summary", conn, func(ctx context.Context, tx pgx.Tx) error {
		var timeout, readOnly string
		if err := tx.QueryRow(ctx, "SELECT current_setting('statement_timeout'), current_setting('transaction_read_only')").Scan(&timeout, &readOnly); err != nil {
			return err
		}
		if timeout != "50ms" || readOnly != "on" {
			t.Errorf("transaction settings = %s, %s", timeout, readOnly)
		}
		_, err := tx.Exec(ctx, "SELECT pg_sleep(2)")
		return err
	})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "57014" {
		t.Fatalf("database did not terminate slow SQL: %v", err)
	}
	if time.Since(start) > time.Second {
		t.Fatal("statement timeout took too long")
	}
	var after string
	if err := conn.QueryRow(context.Background(), "SHOW statement_timeout").Scan(&after); err != nil {
		t.Fatalf("connection not reusable after rollback: %v", err)
	}
	if after != before {
		t.Fatalf("transaction setting leaked: before %s after %s", before, after)
	}
	if err := g.Run(context.Background(), "list", conn, func(ctx context.Context, tx pgx.Tx) error { _, err := tx.Exec(ctx, "SELECT 1"); return err }); err != nil {
		t.Fatalf("permit/transaction leaked: %v", err)
	}
}

func TestInboxReadCallerCancellationKeepsDatabaseBudget(t *testing.T) {
	g := inboxread.New(inboxread.Config{Concurrency: 1, StatementTimeout: 50 * time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	err := g.Run(ctx, "list", testPool, func(ctx context.Context, tx pgx.Tx) error {
		cancel()
		if ctx.Err() != nil {
			t.Fatalf("caller canceled active SQL context: %v", ctx.Err())
		}
		_, err := tx.Exec(ctx, "SELECT pg_sleep(2)")
		return err
	})
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "57014" {
		t.Fatalf("permit returned before database timeout: %v", err)
	}
}

func TestAllInboxReadHandlersShareCapacity(t *testing.T) {
	h := *testHandler
	h.InboxReads = inboxread.New(inboxread.Config{Concurrency: 1, QueueWait: 200 * time.Millisecond})
	started, finish, result := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	go func() {
		result <- h.InboxReads.Run(context.Background(), "summary", testPool, func(context.Context, pgx.Tx) error { close(started); <-finish; return nil })
	}()
	<-started
	defer func() {
		close(finish)
		if err := <-result; err != nil {
			t.Error(err)
		}
	}()
	// Each refused read waits out the guard's queue; wait them out together.
	// The group returns only after every endpoint has answered, before the
	// deferred release of the held permit.
	t.Run("endpoints", func(t *testing.T) {
		for _, endpoint := range []struct {
			path    string
			handler http.HandlerFunc
		}{
			{"/api/inbox", h.ListInbox},
			{"/api/inbox/unread-count", h.CountUnreadInbox},
			{"/api/inbox/unread-summary", h.UnreadInboxSummary},
			{"/api/inbox/snoozed", h.ListSnoozedInbox},
			{"/api/inbox/archived", h.ListArchivedInbox},
			{"/api/inbox/archived/page", h.ListArchivedInboxPage},
			{"/api/inbox/archived/facets", h.GetArchivedInboxFacets},
		} {
			t.Run(endpoint.path, func(t *testing.T) {
				t.Parallel()
				rec := testutil.Call(t, inboxWorkspaceHandler(endpoint.handler), inboxRequest(http.MethodGet, endpoint.path, testWorkspaceID)).Want(http.StatusServiceUnavailable)
				if rec.Header().Get("Retry-After") != "1" {
					t.Fatal("missing Retry-After")
				}
			})
		}
	})
}

func TestInboxReadErrorContract(t *testing.T) {
	for _, tc := range []struct {
		err    error
		status int
	}{
		{inboxread.ErrBusy, 503},
		{context.DeadlineExceeded, 503},
		{&pgconn.PgError{Code: "57014"}, 503},
		{&pgconn.PgError{Code: "42P01"}, 500},
		{context.Canceled, 499},
	} {
		rec := httptest.NewRecorder()
		writeInboxReadError(rec, tc.err, "failed to read inbox")
		if rec.Code != tc.status {
			t.Fatalf("%v => %d, want %d", tc.err, rec.Code, tc.status)
		}
		if tc.status == 503 && rec.Header().Get("Retry-After") != "1" {
			t.Fatal("missing Retry-After")
		}
		if tc.status == 499 && rec.Body.Len() != 0 {
			t.Fatal("wrote a body after cancellation")
		}
	}
}

const inboxStressInstances = 3

// inboxStressInstance stands in for one API process: its own pool and guard,
// and the number of inbox queries it runs at once.
type inboxStressInstance struct {
	pool         *pgxpool.Pool
	guard        *inboxread.Guard
	active, peak atomic.Int32
}

func newInboxStressInstances(t *testing.T, cfg inboxread.Config) []*inboxStressInstance {
	t.Helper()
	instances := make([]*inboxStressInstance, inboxStressInstances)
	for i := range instances {
		poolCfg := testPool.Config().Copy()
		poolCfg.MaxConns, poolCfg.MinConns = 25, 0
		pool, err := pgxpool.NewWithConfig(context.Background(), poolCfg)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(pool.Close)
		if err := pool.Ping(context.Background()); err != nil {
			t.Fatal(err)
		}
		instances[i] = &inboxStressInstance{pool: pool, guard: inboxread.New(cfg)}
	}
	return instances
}

// read runs one guarded inbox read whose SQL is the given statement.
func (i *inboxStressInstance) read(onStart func(), sql string, args ...any) error {
	return i.guard.Run(context.Background(), "list", i.pool, func(ctx context.Context, tx pgx.Tx) error {
		n := i.active.Add(1)
		defer i.active.Add(-1)
		for previous := i.peak.Load(); n > previous; previous = i.peak.Load() {
			if i.peak.CompareAndSwap(previous, n) {
				break
			}
		}
		onStart()
		_, err := tx.Exec(ctx, sql, args...)
		return err
	})
}

// This local database stress test verifies connection isolation with three
// independent API budgets. It does not measure staging CPU or daemon API SLOs.
func TestInboxReadThreeInstancesBoundSlowSQL(t *testing.T) {
	const requestsPerInstance = 30 // 10x a list/summary/snoozed refresh.
	var accepted, refused atomic.Int32
	started := make(chan struct{}, inboxStressInstances*2)
	results := make(chan error, inboxStressInstances*requestsPerInstance)
	instances := newInboxStressInstances(t, inboxread.Config{Concurrency: 2, QueueLimit: 20})
	// Slow reads wait on an advisory lock this test holds until the control
	// reads finish, so they stay in flight for the whole control window
	// however long a loaded runner takes.
	lockKey := rand.Int64()
	holder, err := testPool.Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := holder.Exec(context.Background(), "SELECT pg_advisory_lock($1)", lockKey); err != nil {
		holder.Release()
		t.Fatal(err)
	}
	releaseSlowReads := sync.OnceFunc(func() {
		if _, err := holder.Exec(context.Background(), "SELECT pg_advisory_unlock($1)", lockKey); err != nil {
			t.Errorf("release slow reads: %v", err)
		}
		holder.Release()
	})
	t.Cleanup(releaseSlowReads)
	onStart := func() {
		select {
		case started <- struct{}{}:
		default:
		}
	}
	for _, instance := range instances {
		for range requestsPerInstance {
			go func() {
				err := instance.read(onStart, "SELECT pg_advisory_xact_lock_shared($1)", lockKey)
				if err == nil {
					accepted.Add(1)
				} else if inboxread.IsUnavailable(err) {
					refused.Add(1)
					err = nil
				}
				results <- err
			}()
		}
	}
	for range inboxStressInstances * 2 {
		select {
		case <-started:
		case <-time.After(time.Second):
			t.Fatal("slow reads did not start")
		}
	}
	var controls sync.WaitGroup
	controlResults := make(chan error, inboxStressInstances)
	var maxControlLatency [inboxStressInstances]time.Duration
	for index, instance := range instances {
		controls.Go(func() {
			for range 50 {
				ctx, cancel := context.WithTimeout(context.Background(), time.Second)
				start := time.Now()
				var value int
				err := instance.pool.QueryRow(ctx, "SELECT 1").Scan(&value)
				cancel()
				maxControlLatency[index] = max(maxControlLatency[index], time.Since(start))
				if err != nil {
					controlResults <- err
					return
				}
				time.Sleep(20 * time.Millisecond)
			}
			controlResults <- nil
		})
	}
	controls.Wait()
	releaseSlowReads()
	for range instances {
		if err := <-controlResults; err != nil {
			t.Errorf("unrelated database read failed: %v", err)
		}
	}
	for range inboxStressInstances * requestsPerInstance {
		if err := <-results; err != nil {
			t.Error(err)
		}
	}
	for index, instance := range instances {
		if n := instance.peak.Load(); n > 2 {
			t.Errorf("instance %d ran %d inbox queries", index, n)
		}
		t.Logf("instance=%d peak_inbox_queries=%d max_control_latency=%s", index, instance.peak.Load(), maxControlLatency[index])
	}
	if refused.Load() == 0 {
		t.Error("burst did not exercise overload rejection")
	}
	t.Logf("inbox_requests=%d accepted=%d unavailable=%d control_reads=%d", inboxStressInstances*requestsPerInstance, accepted.Load(), refused.Load(), inboxStressInstances*50)
}

// Clients that reconnect together send each instance about 170 inbox reads per
// second for 5 seconds, more than its 10 permits serve at this query time.
// Every read must succeed, and other reads must still get connections from the
// same pool. The wall-clock limits are far above the expected waits, so a
// stalled runner does not fail the test; the inboxread package checks the
// default limits against the same burst on a fake clock.
func TestInboxReadReconnectBurstServesEveryRead(t *testing.T) {
	const reads, perSecond, permits = 850, 170, 10
	instances := newInboxStressInstances(t, inboxread.Config{
		Concurrency: permits, StatementTimeout: time.Minute, RequestTimeout: 3 * time.Minute, QueueWait: 3 * time.Minute,
	})
	var burst, controls sync.WaitGroup
	burstDone := make(chan struct{})
	for index, instance := range instances {
		burst.Go(func() {
			ticker := time.NewTicker(time.Second / perSecond)
			defer ticker.Stop()
			for range reads {
				<-ticker.C
				burst.Go(func() {
					if err := instance.read(func() {}, "SELECT pg_sleep(0.08)"); err != nil {
						t.Errorf("instance %d: inbox read failed: %v", index, err)
					}
				})
			}
		})
		controls.Go(func() {
			var count int
			var slowest time.Duration
			for {
				select {
				case <-burstDone:
					t.Logf("instance=%d peak_inbox_queries=%d control_reads=%d max_control_latency=%s", index, instance.peak.Load(), count, slowest)
					return
				case <-time.After(20 * time.Millisecond):
				}
				start := time.Now()
				if _, err := instance.pool.Exec(t.Context(), "SELECT 1"); err != nil {
					t.Errorf("instance %d: unrelated database read failed: %v", index, err)
				}
				count++
				slowest = max(slowest, time.Since(start))
				// The rest of the pool stays free for other endpoints.
				if used := instance.pool.Stat().AcquiredConns(); used > permits+1 {
					t.Errorf("instance %d: inbox burst holds %d connections", index, used)
				}
			}
		})
	}
	burst.Wait()
	close(burstDone)
	controls.Wait()
	for index, instance := range instances {
		if n := instance.peak.Load(); n != permits {
			t.Errorf("instance %d ran %d inbox queries at once, want %d", index, n, permits)
		}
	}
}
