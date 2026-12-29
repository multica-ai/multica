package ghsnapshot

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/metrics"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type emptyRows struct{}

func (*emptyRows) Close()                                       {}
func (*emptyRows) Err() error                                   { return nil }
func (*emptyRows) CommandTag() pgconn.CommandTag                { return pgconn.NewCommandTag("") }
func (*emptyRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (*emptyRows) Next() bool                                   { return false }
func (*emptyRows) Scan(...any) error                            { return nil }
func (*emptyRows) Values() ([]any, error)                       { return nil, nil }
func (*emptyRows) RawValues() [][]byte                          { return nil }
func (*emptyRows) Conn() *pgx.Conn                              { return nil }
func (*emptyRows) TypeMap() *pgtype.Map                         { return nil }

type queryCountingDB struct {
	queries int
}

func (*queryCountingDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.NewCommandTag(""), nil
}

func (d *queryCountingDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	d.queries++
	return &emptyRows{}, nil
}

func (*queryCountingDB) QueryRow(context.Context, string, ...any) pgx.Row { return nil }

func (*queryCountingDB) Begin(context.Context) (pgx.Tx, error) {
	return nil, errors.New("queryCountingDB does not begin transactions")
}

func enabledClient(t *testing.T) *Client {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return &Client{appID: "1", privateKey: key, tokens: map[int64]cachedToken{}, now: time.Now}
}

func TestListGitHubPRRowsByAddressUsesConfiguredReplica(t *testing.T) {
	primaryDB := &queryCountingDB{}
	replicaDB := &queryCountingDB{}
	primaryQueries := db.New(primaryDB)
	m := NewManager(nil, primaryQueries, nil, nil)
	m.SetReadSelector(dbreader.New(primaryQueries, replicaDB, nil))

	rows, err := m.listGitHubPRRowsByAddress(context.Background(), db.ListGitHubPRRowsByAddressParams{
		InstallationID: 1,
		RepoOwner:      "owner",
		RepoName:       "repo",
		PrNumber:       2,
	})
	if err != nil {
		t.Fatalf("list rows: %v", err)
	}
	if len(rows) != 0 {
		t.Fatalf("rows = %#v, want empty result", rows)
	}
	if primaryDB.queries != 0 || replicaDB.queries != 1 {
		t.Fatalf("query calls: primary=%d replica=%d, want primary=0 replica=1", primaryDB.queries, replicaDB.queries)
	}
}

func TestChecksWatchSweepUsesConfiguredReplica(t *testing.T) {
	primaryDB := &queryCountingDB{}
	replicaDB := &queryCountingDB{}
	primaryQueries := db.New(primaryDB)
	m := NewManager(nil, primaryQueries, nil, nil)
	m.SetReadSelector(dbreader.New(primaryQueries, replicaDB, nil))

	m.sweepChecksWatched(context.Background())
	if primaryDB.queries != 0 || replicaDB.queries != 1 {
		t.Fatalf("query calls: primary=%d replica=%d, want primary=0 replica=1", primaryDB.queries, replicaDB.queries)
	}
}

// TestManagerDisabledNoOps is the clean-degradation guarantee (acceptance
// criterion 4): with no App key the manager touches nothing.
func TestManagerDisabledNoOps(t *testing.T) {
	m := NewManager(nil, nil, nil, nil)
	if m.Enabled() {
		t.Fatal("nil-client manager must be disabled")
	}
	m.Enqueue(1, "o", "r", 2)
	m.MaybeEnqueueOnView(1, "o", "r", 2, time.Time{}, false)
	m.EnqueueIfConsumed(context.Background(), 1, "o", "r", 2)
	if len(m.queue) != 0 {
		t.Fatalf("disabled manager enqueued %d items, want 0", len(m.queue))
	}
	// Start must be a safe no-op (no workers, no panic).
	m.Start(context.Background())
}

type errRow struct{ err error }

func (r errRow) Scan(...any) error { return r.err }

type failingQueryRowDB struct{ queryCountingDB }

func (*failingQueryRowDB) QueryRow(context.Context, string, ...any) pgx.Row {
	return errRow{err: errors.New("database unavailable")}
}

// TestEnqueueIfConsumedDropsOnGateError: a failed gate lookup drops the
// refresh instead of enqueueing it, so a database hiccup cannot release every
// unconsumed PR onto the GitHub API. The sweeps re-arm consumed PRs later.
func TestEnqueueIfConsumedDropsOnGateError(t *testing.T) {
	m := NewManager(enabledClient(t), db.New(&failingQueryRowDB{}), nil, nil)
	m.EnqueueIfConsumed(context.Background(), 1, "o", "r", 7)
	if len(m.queue) != 0 {
		t.Fatalf("gate error enqueued %d items, want 0", len(m.queue))
	}
}

// TestEnqueueCoalesces proves the dedup / single-in-flight key (acceptance
// criterion 3): the same PR address enqueued repeatedly is coalesced to one
// pending item; distinct addresses are not.
func TestEnqueueCoalesces(t *testing.T) {
	m := NewManager(enabledClient(t), nil, nil, nil)
	// Workers are NOT started, so items accumulate in the queue for inspection.
	m.Enqueue(1, "o", "r", 7)
	m.Enqueue(1, "o", "r", 7)
	m.Enqueue(1, "o", "r", 7)
	if len(m.queue) != 1 {
		t.Fatalf("same address enqueued 3× produced %d queued items, want 1", len(m.queue))
	}
	m.Enqueue(1, "o", "r", 8) // different PR
	m.Enqueue(1, "o", "other", 7)
	if len(m.queue) != 3 {
		t.Fatalf("queue length = %d, want 3 distinct", len(m.queue))
	}
}

// TestMaybeEnqueueOnViewRespectsTTL: a fresh snapshot is not refreshed on view;
// a stale or missing one is.
func TestMaybeEnqueueOnViewRespectsTTL(t *testing.T) {
	m := NewManager(enabledClient(t), nil, nil, nil)
	now := time.Unix(10000, 0)
	m.now = func() time.Time { return now }

	if m.MaybeEnqueueOnView(1, "o", "r", 1, now.Add(-10*time.Second), true) || len(m.queue) != 0 { // fresh (<60s)
		t.Fatal("fresh snapshot should not refresh on view")
	}
	stale := m.MaybeEnqueueOnView(1, "o", "r", 2, now.Add(-5*time.Minute), true) // stale
	missing := m.MaybeEnqueueOnView(1, "o", "r", 3, time.Time{}, false)          // never fetched
	if !stale || !missing || len(m.queue) != 2 {
		t.Fatalf("stale/missing snapshots enqueued %d (reported %v, %v), want 2", len(m.queue), stale, missing)
	}
}

// TestProcessRateLimitedSetsPause proves a rate-limited fetch records a pause
// only for that installation (acceptance criterion 3) and writes nothing.
func TestProcessRateLimitedSetsPause(t *testing.T) {
	m := NewManager(enabledClient(t), nil, nil, nil)
	now := time.Unix(20000, 0)
	m.now = func() time.Time { return now }
	m.jitter = func() time.Duration { return 0 }
	// A cancelled ctx keeps the rescheduled retry from lingering after the test.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	m.ctx = ctx
	m.fetch = func(context.Context, *Client, int64, string, string, int32) (*PRSnapshot, error) {
		return nil, &RateLimitError{RetryAfter: 90 * time.Second}
	}
	// queries/pool are nil; the fetch errors before any DB access, proving the
	// rate-limit path never touches storage.
	m.process(ctx, address{InstallationID: 1, Owner: "o", Repo: "r", Number: 1})

	if got := m.rateUntil[1]; !got.Equal(now.Add(90 * time.Second)) {
		t.Fatalf("rateUntil = %v, want %v", got, now.Add(90*time.Second))
	}
}

func TestRateLimitedInstallationDoesNotOccupyWorkers(t *testing.T) {
	m := NewManager(enabledClient(t), nil, nil, nil)
	m.concurrency = 12
	m.sweepInterval = time.Hour
	m.jitter = func() time.Duration { return 0 }
	m.extendRateLimit(1, 2*time.Second)

	limitedFetched := make(chan struct{}, 1)
	otherFetched := make(chan struct{}, 1)
	m.fetch = func(_ context.Context, _ *Client, installationID int64, _ string, _ string, _ int32) (*PRSnapshot, error) {
		switch installationID {
		case 1:
			limitedFetched <- struct{}{}
		case 2:
			otherFetched <- struct{}{}
		}
		return nil, errors.New("stop after fetch")
	}

	// Fill an entire worker pool with addresses from the paused installation,
	// then queue an unrelated tenant behind them.
	for number := int32(1); number <= int32(m.concurrency); number++ {
		m.Enqueue(1, "o", "r", number)
	}
	m.Enqueue(2, "o", "r", 1)

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	m.Start(ctx)

	select {
	case <-otherFetched:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("rate-limited installation occupied the global worker pool")
	}
	select {
	case <-limitedFetched:
		t.Fatal("paused installation fetched before Retry-After")
	default:
	}
}

func TestRateLimitDeadlineNeverShortens(t *testing.T) {
	m := NewManager(enabledClient(t), nil, nil, nil)
	now := time.Unix(21000, 0)
	m.now = func() time.Time { return now }

	m.extendRateLimit(1, 90*time.Second)
	m.extendRateLimit(1, 30*time.Second)
	if got := m.rateUntil[1]; !got.Equal(now.Add(90 * time.Second)) {
		t.Fatalf("shorter Retry-After replaced deadline: %v", got)
	}

	m.extendRateLimit(1, 2*time.Minute)
	if got := m.rateUntil[1]; !got.Equal(now.Add(2 * time.Minute)) {
		t.Fatalf("later Retry-After was not retained: %v", got)
	}
}

func TestRateLimitIsolatedByInstallation(t *testing.T) {
	m := NewManager(enabledClient(t), nil, nil, nil)
	now := time.Unix(22000, 0)
	m.now = func() time.Time { return now }
	m.jitter = func() time.Duration { return 0 }
	m.extendRateLimit(1, time.Hour)

	called := false
	m.fetch = func(context.Context, *Client, int64, string, string, int32) (*PRSnapshot, error) {
		called = true
		return nil, errors.New("stop after fetch")
	}
	m.process(context.Background(), address{InstallationID: 2, Owner: "o", Repo: "r", Number: 1})
	if !called {
		t.Fatal("installation 1 rate limit blocked installation 2")
	}
	if pause := m.rateLimitPause(2); pause > 0 {
		t.Fatalf("installation 2 unexpectedly paused for %v", pause)
	}
}

func TestPersistentRateLimitReturnsToTTLSweep(t *testing.T) {
	m := NewManager(enabledClient(t), nil, nil, nil)
	m.jitter = func() time.Duration { return 0 }
	m.ctx = context.Background()
	m.fetch = func(context.Context, *Client, int64, string, string, int32) (*PRSnapshot, error) {
		return nil, &RateLimitError{RetryAfter: time.Millisecond}
	}

	m.process(context.Background(), address{InstallationID: 1, Owner: "o", Repo: "r", Number: 1})
	// The old implementation scheduled an unbounded direct retry here. The
	// manager now records Retry-After and returns ownership to the bounded
	// open/draft TTL sweep or a later external event.
	time.Sleep(10 * time.Millisecond)
	if len(m.queue) != 0 {
		t.Fatalf("rate-limited fetch scheduled %d direct retries, want 0", len(m.queue))
	}
}

func beginChaseRefresh(m *Manager, addr address) {
	m.mu.Lock()
	m.active[addr], m.inFlight[addr] = true, true
	m.mu.Unlock()
}

func finishUndecidedRefresh(m *Manager, addr address) {
	beginChaseRefresh(m, addr)
	m.finish(addr, true)
}

// TestScheduleChaseBounded proves the chase window terminates (acceptance
// criterion 7): consecutive timed retries stop after maxChaseAttempts.
func TestScheduleChaseBounded(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(enabledClient(t), nil, nil, nil)
		addr := address{InstallationID: 1, Owner: "o", Repo: "r", Number: 1}
		finishUndecidedRefresh(m, addr)
		retries := 0
		for {
			time.Sleep(time.Hour)
			synctest.Wait()
			if len(m.queue) == 0 {
				break
			}
			if <-m.queue != addr {
				t.Fatal("chase queued the wrong address")
			}
			retries++
			// The retried fetch is still undecided.
			m.mu.Lock()
			m.inFlight[addr] = true
			m.mu.Unlock()
			m.finish(addr, true)
		}
		if retries != maxChaseAttempts {
			t.Fatalf("chase ran %d timed retries, want %d", retries, maxChaseAttempts)
		}
		if len(m.active)+len(m.attempts)+len(m.chaseTimers) != 0 {
			t.Fatal("chase past the cap retained state")
		}
	})
}

// TestChaseBurstKeepsScheduledRetry: undecided webhook refreshes count toward
// the cap, but reaching it must not cancel the retry already scheduled.
func TestChaseBurstKeepsScheduledRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(enabledClient(t), nil, nil, nil)
		addr := address{InstallationID: 1, Owner: "o", Repo: "r", Number: 1}
		for range maxChaseAttempts + 1 {
			finishUndecidedRefresh(m, addr)
		}
		m.mu.Lock()
		attempts, scheduled := m.attempts[addr], m.chaseTimers[addr] != nil
		m.mu.Unlock()
		if attempts != maxChaseAttempts || !scheduled {
			t.Fatalf("burst left attempts=%d scheduled=%v, want capped count and the first retry", attempts, scheduled)
		}
		time.Sleep(m.chaseBackoff[0])
		synctest.Wait()
		if len(m.queue) != 1 || <-m.queue != addr {
			t.Fatal("burst canceled the scheduled retry")
		}
		// The retry is still undecided; the window is exhausted, so it stops.
		m.mu.Lock()
		m.inFlight[addr] = true
		m.mu.Unlock()
		m.finish(addr, true)
		time.Sleep(time.Hour)
		synctest.Wait()
		if len(m.queue)+len(m.active)+len(m.attempts)+len(m.chaseTimers) != 0 {
			t.Fatal("exhausted chase kept retrying or retained state")
		}
	})
}

func TestChaseSettlementKeepsGenericRetry(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(enabledClient(t), db.New(&queryCountingDB{}), nil, nil)
		m.fetch = func(context.Context, *Client, int64, string, string, int32) (*PRSnapshot, error) {
			return &PRSnapshot{}, nil
		}
		addr := address{InstallationID: 1, Number: 1}
		finishUndecidedRefresh(m, addr)
		m.scheduleRetry(addr, time.Hour)
		beginChaseRefresh(m, addr)
		chase := m.process(t.Context(), addr) // No remaining PR rows.
		m.finish(addr, chase)
		time.Sleep(time.Minute)
		synctest.Wait()
		if len(m.attempts)+len(m.chaseTimers)+len(m.queue) != 0 {
			t.Fatal("settled chase survived")
		}
		time.Sleep(time.Hour)
		synctest.Wait()
		if len(m.queue) != 1 || <-m.queue != addr {
			t.Fatal("settlement canceled the independent retry")
		}
	})
}

func TestChaseKeepsFirstDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(enabledClient(t), nil, nil, nil)
		addr := address{Number: 1}
		timeStep := m.chaseBackoff[0] / 2
		finishUndecidedRefresh(m, addr)
		time.Sleep(timeStep)
		finishUndecidedRefresh(m, addr)
		time.Sleep(timeStep)
		synctest.Wait()
		if len(m.queue) != 1 || <-m.queue != addr || m.attempts[addr] != 2 {
			t.Fatal("duplicate chase postponed the first deadline or lost an attempt")
		}
		m.finish(addr, false)
		time.Sleep(time.Hour)
		synctest.Wait()
		if len(m.queue) != 0 || len(m.attempts) != 0 {
			t.Fatal("duplicate timer or abandoned attempts survived")
		}
	})
}

func TestChaseActiveOverlap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(enabledClient(t), nil, nil, nil)
		addr := address{Number: 1}
		finishUndecidedRefresh(m, addr)
		beginChaseRefresh(m, addr)
		// The old timer expires after process returns an undecided result
		// but before the worker can finish.
		chase := true
		time.Sleep(m.chaseBackoff[0])
		synctest.Wait()
		if m.trailing[addr] || len(m.queue) != 0 || m.attempts[addr] != 1 {
			t.Fatal("chase duplicated an active refresh or reset its backoff")
		}
		m.finish(addr, chase)
		time.Sleep(m.chaseBackoff[0])
		synctest.Wait()
		if len(m.queue) != 0 {
			t.Fatal("active worker restarted the backoff")
		}
		time.Sleep(m.chaseBackoff[1] - m.chaseBackoff[0])
		synctest.Wait()
		if len(m.queue) != 1 || <-m.queue != addr {
			t.Fatal("active worker did not continue the chase")
		}
	})
}

func TestChaseStaleCallback(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(enabledClient(t), nil, nil, nil)
		addr := address{Number: 1}
		finishUndecidedRefresh(m, addr)
		// Simulate a replacement after Stop lost the race: leave the old callback runnable.
		m.mu.Lock()
		delete(m.chaseTimers, addr)
		m.scheduleChaseLocked(addr)
		replacement := m.chaseTimers[addr]
		m.mu.Unlock()
		time.Sleep(m.chaseBackoff[0])
		synctest.Wait()
		if m.chaseTimers[addr] != replacement || m.attempts[addr] != 2 || len(m.queue) != 0 {
			t.Fatal("stale callback interfered with replacement")
		}
	})
}

func TestChaseQueueFull(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m := NewManager(enabledClient(t), nil, nil, nil)
		m.queue = make(chan address)
		finishUndecidedRefresh(m, address{Number: 1})
		time.Sleep(time.Hour)
		synctest.Wait()
		if len(m.active)+len(m.attempts)+len(m.chaseTimers) != 0 {
			t.Fatal("dropped chase retained state")
		}
	})
}

// TestRefreshResultsAreRecorded keeps the results reported here in step with
// the label values the metrics package accepts; an unknown one is dropped.
func TestRefreshResultsAreRecorded(t *testing.T) {
	m := metrics.NewBusinessMetrics()
	results := []string{RefreshChanged, RefreshUnchanged, RefreshHeadMismatch, RefreshFailed}
	for _, r := range results {
		m.RecordGitHubPRSnapshotRefresh(r)
	}
	if got := metrics.SumAllCounters(m); got != float64(len(results)) {
		t.Fatalf("recorded %v refresh results, want %d", got, len(results))
	}
}
