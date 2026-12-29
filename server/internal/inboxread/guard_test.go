package inboxread

import (
	"context"
	"errors"
	"io"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/multica-ai/multica/server/internal/metrics"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
)

type testTx struct{ pgx.Tx }

func (testTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}
func (testTx) Commit(context.Context) error   { return nil }
func (testTx) Rollback(context.Context) error { return nil }

type testStarter struct{ calls atomic.Int32 }

func (s *testStarter) Begin(context.Context) (pgx.Tx, error) { s.calls.Add(1); return testTx{}, nil }

type blockedStarter struct{}

func (blockedStarter) Begin(ctx context.Context) (pgx.Tx, error) { <-ctx.Done(); return nil, ctx.Err() }

func eventually(t *testing.T, condition func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for !condition() {
		if time.Now().After(deadline) {
			t.Fatal("condition did not become true")
		}
		time.Sleep(time.Millisecond)
	}
}

func TestBoundedExecutionAndQueue(t *testing.T) {
	g := New(Config{Concurrency: 2, QueueLimit: 20})
	starter := &testStarter{}
	gate := make(chan struct{})
	defer close(gate)
	var executing atomic.Int32
	query := func(context.Context, pgx.Tx) error { executing.Add(1); <-gate; return nil }
	results := make(chan error, 22)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for range 2 {
		go func() { results <- g.Run(ctx, "list", starter, query) }()
	}
	eventually(t, func() bool { return executing.Load() == 2 })
	for range 20 {
		go func() { results <- g.Run(ctx, "snoozed", starter, query) }()
	}
	eventually(t, func() bool { return len(g.queued) == 20 })
	if err := g.Run(ctx, "summary", starter, query); !errors.Is(err, ErrBusy) {
		t.Fatalf("overflow = %v", err)
	}
	if n := starter.calls.Load(); n != 2 {
		t.Fatalf("queued/rejected calls acquired connections: %d", n)
	}
	cancel()
	for range 20 {
		if err := <-results; !errors.Is(err, context.Canceled) {
			t.Fatalf("queued cancel = %v", err)
		}
	}
	if len(g.queued) != 0 || starter.calls.Load() != 2 {
		t.Fatalf("canceled queue kept %d places, %d connections", len(g.queued), starter.calls.Load())
	}
	// Already executing SQL owns its permits until the database work finishes.
	if len(g.active) != 2 {
		t.Fatal("cancellation released active database capacity")
	}
	gate <- struct{}{}
	gate <- struct{}{}
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	if len(g.active) != 0 || len(g.queued) != 0 {
		t.Fatal("capacity leaked")
	}
}

func TestQueueWaitAndPoolAcquireAreBounded(t *testing.T) {
	g := New(Config{Concurrency: 1, RequestTimeout: 4 * time.Second, QueueWait: 200 * time.Millisecond})
	starter := &testStarter{}
	release, err := g.acquire(context.Background(), "list")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	err = g.Run(context.Background(), "list", starter, func(context.Context, pgx.Tx) error { t.Fatal("entered SQL"); return nil })
	release()
	if !errors.Is(err, ErrBusy) || time.Since(start) > time.Second || starter.calls.Load() != 0 {
		t.Fatalf("queue wait = %v", err)
	}
	start = time.Now()
	err = g.Run(context.Background(), "list", blockedStarter{}, nil)
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > time.Second || len(g.active) != 0 {
		t.Fatalf("pool acquire = %v", err)
	}
}

func TestSummaryCancellationIsolationAndNoCache(t *testing.T) {
	g := New(Config{Concurrency: 2})
	ctx, cancel := context.WithCancel(context.Background())
	gate := make(chan struct{})
	started := make(chan struct{})
	var calls atomic.Int32
	query := func(ctx context.Context) (any, error) {
		if calls.Add(1) == 1 {
			close(started)
		}
		<-gate
		return "shared", ctx.Err()
	}
	first := make(chan error, 1)
	go func() { _, err := g.Summary(ctx, "user-a", query); first <- err }()
	<-started
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Fatalf("first = %v", err)
	}
	second := make(chan error, 1)
	go func() {
		value, err := g.Summary(context.Background(), "user-a", query)
		if value != "shared" && err == nil {
			err = errors.New("wrong shared value")
		}
		second <- err
	}()
	eventually(t, func() bool { return len(g.summaryWaiters) == 2 })
	// A different account never shares this account's data.
	value, err := g.Summary(context.Background(), "user-b", func(context.Context) (any, error) { return "other", nil })
	if err != nil || value != "other" {
		t.Fatalf("different user = %v, %v", value, err)
	}
	close(gate)
	if err := <-second; err != nil {
		t.Fatal(err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected one fresh read for the late caller, got: %d", calls.Load())
	}
	eventually(t, func() bool { return len(g.summaryWaiters) == 0 })
	value, err = g.Summary(context.Background(), "user-a", func(context.Context) (any, error) { return "fresh", nil })
	if err != nil || value != "fresh" {
		t.Fatalf("summary cached stale result: %v %v", value, err)
	}
}

func TestSummaryWaitersRemainBoundedAfterCancellation(t *testing.T) {
	g := New(Config{Concurrency: 3, QueueLimit: 1})
	gate := make(chan struct{})
	started := make(chan struct{})
	query := func(context.Context) (any, error) { started <- struct{}{}; <-gate; return nil, nil }
	for _, user := range []string{"a", "b", "c"} {
		ctx, cancel := context.WithCancel(context.Background())
		returned := make(chan error, 1)
		go func() { _, err := g.Summary(ctx, user, query); returned <- err }()
		<-started
		cancel()
		if err := <-returned; !errors.Is(err, context.Canceled) {
			t.Fatalf("canceled waiter = %v", err)
		}
	}
	// Their SQL still runs, so the three canceled callers keep their slots.
	ctx, cancel := context.WithCancel(context.Background())
	queued := make(chan error, 1)
	go func() { _, err := g.Summary(ctx, "d", query); queued <- err }()
	eventually(t, func() bool { return len(g.summaryWaiters) == 4 })
	if _, err := g.Summary(context.Background(), "d", query); !errors.Is(err, ErrBusy) {
		t.Fatalf("waiter overflow = %v", err)
	}
	// A caller canceled before its generation got a permit leaves at once.
	cancel()
	if err := <-queued; !errors.Is(err, context.Canceled) || len(g.summaryWaiters) != 3 {
		t.Fatalf("queued cancel = %v, waiters = %d", err, len(g.summaryWaiters))
	}
	close(gate)
	eventually(t, func() bool { return len(g.summaryWaiters) == 0 })
}

func TestConfigDefaultsAndInvalidValues(t *testing.T) {
	for _, name := range []string{"INBOX_READ_CONCURRENCY", "INBOX_READ_STATEMENT_TIMEOUT_MS", "INBOX_READ_TIMEOUT_MS"} {
		t.Setenv(name, "")
	}
	if cfg := ConfigFromEnv(); cfg.Concurrency != 2 || cfg.StatementTimeout != 3*time.Second || cfg.RequestTimeout != 5*time.Second {
		t.Fatalf("defaults = %+v", cfg)
	}
	t.Setenv("INBOX_READ_CONCURRENCY", "0")
	t.Setenv("INBOX_READ_STATEMENT_TIMEOUT_MS", "garbage")
	if cfg := ConfigFromEnv(); cfg.Concurrency != 2 || cfg.StatementTimeout != 3*time.Second {
		t.Fatalf("invalid config = %+v", cfg)
	}
	t.Setenv("INBOX_READ_STATEMENT_TIMEOUT_MS", "6000")
	if cfg := ConfigFromEnv(); cfg.RequestTimeout < cfg.StatementTimeout+time.Second {
		t.Fatalf("missing deadline headroom = %+v", cfg)
	}
}

func TestTransportFailureRetainsPermitUntilServerBudgetExpires(t *testing.T) {
	g := New(Config{Concurrency: 1, StatementTimeout: 20 * time.Millisecond})
	start := time.Now()
	err := g.Run(context.Background(), "list", &testStarter{}, func(context.Context, pgx.Tx) error { return io.ErrUnexpectedEOF })
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 500*time.Millisecond || elapsed > 2*time.Second {
		t.Fatalf("uncertain SQL permit duration = %s", elapsed)
	}
	if len(g.active) != 0 {
		t.Fatal("permit leaked after server budget expired")
	}
}

func TestSummaryLateRefreshDoesNotReusePreMutationSnapshot(t *testing.T) {
	g := New(Config{Concurrency: 2})
	var current, calls atomic.Int32
	started, finish := make(chan struct{}), make(chan struct{})
	query := func(context.Context) (any, error) {
		snapshot := current.Load()
		if calls.Add(1) == 1 {
			close(started)
			<-finish
		}
		return snapshot, nil
	}
	first, second := make(chan any, 1), make(chan any, 1)
	read := func(results chan<- any) {
		value, err := g.Summary(context.Background(), "user", query)
		if err != nil {
			results <- err
		} else {
			results <- value
		}
	}
	go read(first)
	<-started
	current.Store(1) // A committed mutation and its subsequent refresh event.
	go read(second)
	eventually(t, func() bool {
		g.summaryMu.Lock()
		defer g.summaryMu.Unlock()
		return g.summaryCalls["user"].next != nil
	})
	close(finish)
	if value := <-first; value != int32(0) {
		t.Fatalf("original generation lost its successful result: %v", value)
	}
	if value := <-second; value != int32(1) {
		t.Fatalf("refresh accepted stale snapshot: %v", value)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected one follow-up read, got %d", calls.Load())
	}
	g.summaryMu.Lock()
	defer g.summaryMu.Unlock()
	if len(g.summaryCalls) != 0 {
		t.Fatal("completed summary version leaked")
	}
}

func TestSummarySlowReadReturnsEachGenerationWithItsOwnBudget(t *testing.T) {
	g := New(Config{Concurrency: 2})
	starter := &testStarter{}
	var runs atomic.Int32
	var executing atomic.Int32
	started := make(chan struct{})
	secondGate := make(chan struct{})
	var releaseOnce sync.Once
	releaseSecond := func() { releaseOnce.Do(func() { close(secondGate) }) }
	defer releaseSecond()
	type result struct {
		value any
		err   error
	}
	query := func(ctx context.Context) (any, error) {
		var value int32
		err := g.Run(ctx, "summary", starter, func(context.Context, pgx.Tx) error {
			if n := executing.Add(1); n != 1 {
				t.Errorf("same account ran %d queries concurrently", n)
			}
			defer executing.Add(-1)
			value = runs.Add(1)
			if value == 1 {
				close(started)
			} else {
				<-secondGate // The first caller must return before this read finishes.
			}
			time.Sleep(1500 * time.Millisecond)
			return nil
		})
		return value, err
	}
	first, second := make(chan result, 1), make(chan result, 1)
	go func() { value, err := g.Summary(context.Background(), "user", query); first <- result{value, err} }()
	<-started
	time.Sleep(300 * time.Millisecond)
	go func() { value, err := g.Summary(context.Background(), "user", query); second <- result{value, err} }()
	for _, waiter := range []struct {
		result <-chan result
		want   int32
	}{{first, 1}, {second, 2}} {
		select {
		case got := <-waiter.result:
			if got.err != nil || got.value != waiter.want {
				t.Fatalf("generation result = %+v, want %d", got, waiter.want)
			}
			if waiter.want == 1 {
				releaseSecond()
			}
		case <-time.After(5 * time.Second):
			t.Fatal("generation did not finish")
		}
	}
	if runs.Load() != 2 {
		t.Fatalf("SQL executions = %d, want 2", runs.Load())
	}
}

// PendingSummaryCallers counts only callers already inside the generation that
// will run next, so a test can wait until callers share one query.
func TestPendingSummaryCallersCountsJoinedGeneration(t *testing.T) {
	g := New(Config{Concurrency: 2})
	started, finish := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	query := func(context.Context) (any, error) {
		if calls.Add(1) == 1 {
			close(started)
			<-finish
		}
		return nil, nil
	}
	if n := g.PendingSummaryCallers("user"); n != 0 {
		t.Fatalf("idle pending = %d", n)
	}
	done := make(chan error, 3)
	read := func() { _, err := g.Summary(context.Background(), "user", query); done <- err }
	go read()
	<-started
	if n := g.PendingSummaryCallers("user"); n != 0 {
		t.Fatalf("running generation counted as pending: %d", n)
	}
	go read()
	eventually(t, func() bool { return g.PendingSummaryCallers("user") == 1 })
	go read()
	eventually(t, func() bool { return g.PendingSummaryCallers("user") == 2 })
	if n := g.PendingSummaryCallers("other"); n != 0 {
		t.Fatalf("other user pending = %d", n)
	}
	close(finish)
	for range 3 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if calls.Load() != 2 {
		t.Fatalf("pending callers did not share one query: %d", calls.Load())
	}
	if n := g.PendingSummaryCallers("user"); n != 0 {
		t.Fatalf("finished pending = %d", n)
	}
}

// Clients that reconnect together must all be served by the default queue: 170
// reads per second for 5 seconds, each holding one of 10 permits for 150ms.
func TestReconnectBurstWaitsInsteadOfFailing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := New(Config{Concurrency: 10})
		starter := &testStarter{}
		var executing, peak, failed atomic.Int32
		var wg sync.WaitGroup
		for range 850 {
			wg.Go(func() {
				err := g.Run(t.Context(), "list", starter, func(context.Context, pgx.Tx) error {
					peak.Store(max(peak.Load(), executing.Add(1)))
					defer executing.Add(-1)
					time.Sleep(150 * time.Millisecond)
					return nil
				})
				if err != nil {
					failed.Add(1)
				}
			})
			time.Sleep(time.Second / 170)
		}
		wg.Wait()
		if failed.Load() != 0 || starter.calls.Load() != 850 || peak.Load() != 10 {
			t.Fatalf("failed = %d, transactions = %d, peak = %d; want 0, 850, 10", failed.Load(), starter.calls.Load(), peak.Load())
		}
	})
}

// setupDeadlineStarter records how long a read may wait for its connection.
type setupDeadlineStarter struct{ remaining time.Duration }

func (s *setupDeadlineStarter) Begin(ctx context.Context) (pgx.Tx, error) {
	deadline, _ := ctx.Deadline()
	s.remaining = time.Until(deadline)
	return testTx{}, nil
}

// A read that used up its lookup budget and almost the whole queue wait still
// gets the same connection and SQL time as one that never waited.
func TestQueueWaitDoesNotSpendReadBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := New(Config{Concurrency: 1})
		ctx, cancel := g.Context(t.Context())
		defer cancel()
		time.Sleep(g.requestTimeout) // Permission lookups.
		release, err := g.acquire(ctx, "list")
		if err != nil {
			t.Fatal(err)
		}
		time.AfterFunc(g.queueWait-time.Millisecond, release)
		starter := &setupDeadlineStarter{}
		var sql time.Duration
		err = g.Run(ctx, "list", starter, func(ctx context.Context, _ pgx.Tx) error {
			deadline, _ := ctx.Deadline()
			sql = time.Until(deadline)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if starter.remaining != 1250*time.Millisecond || sql != 3500*time.Millisecond {
			t.Fatalf("connection budget = %s, SQL budget = %s", starter.remaining, sql)
		}
	})
}

// The permit survives a failed replica attempt, so the fallback runs before
// reads that were already queued.
func TestAdmitQueuesOnceForSeveralRuns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := New(Config{Concurrency: 1})
		var order []string
		run := func(ctx context.Context, name string) error {
			return g.Run(ctx, "list", &testStarter{}, func(context.Context, pgx.Tx) error { order = append(order, name); return nil })
		}
		queued := make(chan error, 1)
		err := g.Admit(t.Context(), "list", func(ctx context.Context) error {
			go func() { queued <- run(t.Context(), "queued") }()
			synctest.Wait()
			if err := g.Run(ctx, "list", blockedStarter{}, nil); !errors.Is(err, context.DeadlineExceeded) {
				t.Errorf("replica attempt = %v", err)
			}
			return run(ctx, "fallback")
		})
		if err := errors.Join(err, <-queued); err != nil {
			t.Fatal(err)
		}
		if len(order) != 2 || order[0] != "fallback" || len(g.active) != 0 {
			t.Fatalf("order = %v, active = %d", order, len(g.active))
		}
	})
}

// A summary waiting for a permit has read nothing yet, so later callers share it.
func TestQueuedSummaryIsShared(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := New(Config{Concurrency: 1})
		starter := &testStarter{}
		query := func(ctx context.Context) (any, error) {
			return "count", g.Run(ctx, "summary", starter, func(context.Context, pgx.Tx) error { return nil })
		}
		release, err := g.acquire(t.Context(), "list")
		if err != nil {
			t.Fatal(err)
		}
		shared := make(chan error, 3)
		for range 3 {
			go func() { _, err := g.Summary(t.Context(), "stays", query); shared <- err }()
		}
		synctest.Wait()
		if n := g.PendingSummaryCallers("stays"); n != 3 {
			t.Fatalf("pending callers = %d, want 3", n)
		}
		release()
		for range 3 {
			if err := <-shared; err != nil {
				t.Fatal(err)
			}
		}
		synctest.Wait()
		if n := starter.calls.Load(); n != 1 {
			t.Fatalf("transactions = %d, want one shared read", n)
		}
		if len(g.active)+len(g.queued)+len(g.summaryWaiters)+len(g.summaryCalls) != 0 {
			t.Fatal("capacity leaked")
		}
	})
}

// Summaries whose callers all left while waiting must not keep other reads out
// of the queue, reach the database, or count as rejected.
func TestAbandonedSummaryLeavesQueue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const users = 10
		g := New(Config{Concurrency: 1, QueueLimit: users})
		g.Metrics = metrics.NewInboxReadMetrics()
		registry := prometheus.NewRegistry()
		registry.MustRegister(g.Metrics.Collectors()...)
		starter := &testStarter{}
		gate := make(chan struct{})
		query := func(ctx context.Context) (any, error) {
			return "count", g.Run(ctx, "summary", starter, func(context.Context, pgx.Tx) error { <-gate; return nil })
		}
		// abandon joins one caller per user, waits until all of them wait, and
		// cancels them together.
		abandon := func(names ...string) {
			t.Helper()
			ctx, cancel := context.WithCancel(t.Context())
			left := make(chan error, len(names))
			for _, name := range names {
				go func() { _, err := g.Summary(ctx, name, query); left <- err }()
			}
			synctest.Wait()
			cancel()
			for range names {
				if err := <-left; !errors.Is(err, context.Canceled) {
					t.Fatalf("abandoned summary = %v", err)
				}
			}
		}
		results := make(chan error, 2+users)
		go func() { _, err := g.Summary(t.Context(), "running", query); results <- err }()
		synctest.Wait()

		// The follow-up of a running summary never enters the queue.
		abandon("running")
		if g.summaryCalls["running"].next != nil {
			t.Fatal("abandoned follow-up is still scheduled")
		}
		names := make([]string, users)
		for i := range names {
			names[i] = string(rune('a' + i))
		}
		abandon(names...)
		// Users who come straight back start over instead of joining a canceled read.
		for _, name := range names[1:] {
			go func() { _, err := g.Summary(t.Context(), name, query); results <- err }()
		}
		synctest.Wait()
		if len(g.queued) != users-1 || len(g.summaryWaiters) != users {
			t.Fatalf("queued = %d, waiters = %d; want only live callers", len(g.queued), len(g.summaryWaiters))
		}
		go func() {
			results <- g.Run(t.Context(), "list", starter, func(context.Context, pgx.Tx) error { return nil })
		}()
		synctest.Wait()
		close(gate)
		for range 1 + users {
			if err := <-results; err != nil {
				t.Fatalf("live read = %v", err)
			}
		}
		synctest.Wait()
		if n := starter.calls.Load(); n != 1+users {
			t.Fatalf("transactions = %d, want %d", n, 1+users)
		}
		if n, err := testutil.GatherAndCount(registry, "multica_inbox_read_rejected_total"); err != nil || n != 0 {
			t.Fatalf("rejections = %d, %v", n, err)
		}
		if len(g.active)+len(g.queued)+len(g.summaryWaiters)+len(g.summaryCalls) != 0 {
			t.Fatal("capacity leaked")
		}
	})
}
