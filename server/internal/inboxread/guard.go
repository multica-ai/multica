// Package inboxread bounds expensive inbox reads before they acquire a database
// connection. Budgets are per process; replicas must be sized together.
package inboxread

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/metrics"
)

var ErrBusy = errors.New("inbox read capacity unavailable")

const (
	// Queued reads hold no database connection, so a burst such as clients
	// reconnecting together waits its turn instead of failing. The whole
	// request must fit the 30s timeout of the CLI and mobile clients. Keep the
	// wait short of the API's 10s shutdown drain too: a read that waits this
	// long and then runs slow SQL can already outlast it.
	defaultQueueLimit = 1000
	defaultQueueWait  = 8 * time.Second
	// queryHeadroom lets the server-side statement timeout fire first.
	queryHeadroom  = 500 * time.Millisecond
	cleanupTimeout = 250 * time.Millisecond
)

type Config struct {
	Concurrency      int
	StatementTimeout time.Duration
	// RequestTimeout bounds one read after it leaves the queue: getting a
	// connection, the SQL, and cleanup.
	RequestTimeout time.Duration
	QueueLimit     int
	QueueWait      time.Duration
}

func ConfigFromEnv() Config {
	cfg := Config{
		Concurrency:      envInt("INBOX_READ_CONCURRENCY", 2, 1, 20),
		StatementTimeout: time.Duration(envInt("INBOX_READ_STATEMENT_TIMEOUT_MS", 3000, 1, 60000)) * time.Millisecond,
		RequestTimeout:   time.Duration(envInt("INBOX_READ_TIMEOUT_MS", 5000, 1000, 120000)) * time.Millisecond,
	}
	if cfg.RequestTimeout < cfg.StatementTimeout+time.Second {
		slog.Warn("inbox read deadline needs headroom above statement timeout; increasing deadline")
		cfg.RequestTimeout = cfg.StatementTimeout + 2*time.Second
	}
	return cfg
}

func envInt(name string, fallback, min, max int) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < min || n > max {
		slog.Warn("invalid inbox read setting; using default", "name", name, "default", fallback)
		return fallback
	}
	return n
}

type Guard struct {
	active           chan struct{}
	queued           chan struct{}
	summaryWaiters   chan struct{}
	summaryMu        sync.Mutex
	summaryCalls     map[string]*summaryQueue
	statementTimeout time.Duration
	requestTimeout   time.Duration
	queueWait        time.Duration
	Metrics          *metrics.InboxReadMetrics
}

type summaryQueue struct {
	current *summaryGeneration
	next    *summaryGeneration
}

// joinable returns the generation a new caller can share: one whose SQL has not
// begun and that still has callers. An abandoned current generation is already
// canceled, so its user's next caller starts another.
func (q *summaryQueue) joinable() *summaryGeneration {
	if !q.current.started && q.current.callers > 0 {
		return q.current
	}
	return q.next
}

type summaryGeneration struct {
	ctx     context.Context
	cancel  context.CancelFunc // leaves the queue once every caller has left
	query   func(context.Context) (any, error)
	started bool // holds a permit, so its SQL may have begun; protected by summaryMu
	callers int  // callers waiting on this generation; protected by summaryMu
	done    chan struct{}
	value   any
	err     error
}

func New(cfg Config) *Guard {
	if cfg.Concurrency <= 0 {
		cfg.Concurrency = 2
	}
	if cfg.StatementTimeout <= 0 {
		cfg.StatementTimeout = 3 * time.Second
	}
	if cfg.RequestTimeout <= 0 {
		cfg.RequestTimeout = 5 * time.Second
	}
	if cfg.QueueLimit <= 0 {
		cfg.QueueLimit = defaultQueueLimit
	}
	if cfg.QueueWait <= 0 {
		cfg.QueueWait = defaultQueueWait
	}
	return &Guard{
		active:           make(chan struct{}, cfg.Concurrency),
		queued:           make(chan struct{}, cfg.QueueLimit),
		summaryWaiters:   make(chan struct{}, cfg.Concurrency+cfg.QueueLimit),
		summaryCalls:     make(map[string]*summaryQueue),
		statementTimeout: cfg.StatementTimeout,
		requestTimeout:   cfg.RequestTimeout,
		queueWait:        cfg.QueueWait,
	}
}

func (g *Guard) acquire(ctx context.Context, operation string) (func(), error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case g.active <- struct{}{}:
		return g.release, nil
	default:
	}
	select {
	case g.queued <- struct{}{}:
	default:
		g.Metrics.Reject(operation, "queue_full")
		return nil, ErrBusy
	}
	g.Metrics.Queue(1)
	defer func() { <-g.queued; g.Metrics.Queue(-1) }()
	timer := time.NewTimer(g.queueWait)
	defer timer.Stop()
	select {
	case g.active <- struct{}{}:
		return g.release, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-timer.C:
		g.Metrics.Reject(operation, "queue_timeout")
		return nil, ErrBusy
	}
}

func (g *Guard) release() { <-g.active }

// permitKey marks a context whose caller holds a permit of the stored Guard.
type permitKey struct{}

// Admit waits for a permit and holds it while fn runs. Every Run under fn's
// context uses that permit, so a read that falls back from the replica to
// primary does not queue again.
func (g *Guard) Admit(ctx context.Context, operation string, fn func(context.Context) error) error {
	if ctx.Value(permitKey{}) == g {
		return fn(ctx)
	}
	release, err := g.acquire(ctx, operation)
	if err != nil {
		return err
	}
	defer release()
	return fn(context.WithValue(ctx, permitKey{}, g))
}

// Context starts the complete handler budget: permission lookups, the queue,
// and the read. The lookups get their own share so that a full queue wait
// still leaves the read its whole budget.
func (g *Guard) Context(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, g.requestTimeout+g.queueWait+g.requestTimeout)
}

type TxStarter interface {
	Begin(context.Context) (pgx.Tx, error)
}

// Run keeps the permit through SQL completion and rollback. Once SQL starts,
// a disconnected HTTP caller must not release capacity while Postgres still
// runs its statement. The database timeout fires before the detached Go budget.
// Queueing and pool acquisition remain cancellable and acquire no unbounded work.
func (g *Guard) Run(ctx context.Context, operation string, starter TxStarter, query func(context.Context, pgx.Tx) error) error {
	return g.Admit(ctx, operation, func(ctx context.Context) error {
		return g.run(ctx, operation, starter, query)
	})
}

func (g *Guard) run(ctx context.Context, operation string, starter TxStarter, query func(context.Context, pgx.Tx) error) (err error) {
	ctx, cancel := context.WithTimeout(ctx, g.requestTimeout)
	defer cancel()
	// Getting a connection may use whatever the SQL and cleanup do not need.
	deadline, _ := ctx.Deadline()
	setupCtx, setupCancel := context.WithDeadline(ctx, deadline.Add(-g.statementTimeout-queryHeadroom-cleanupTimeout))
	defer setupCancel()
	if err := setupCtx.Err(); err != nil {
		return err
	}
	start := time.Now()
	g.Metrics.Active(1)
	defer func() { g.Metrics.Active(-1); g.Metrics.Observe(operation, time.Since(start), err) }()

	tx, err := starter.Begin(setupCtx)
	if err != nil {
		// No SQL of this read ran, so a replica read may retry it on primary.
		return fmt.Errorf("begin inbox read: %w: %w", dbreader.ErrNotStarted, err)
	}
	var uncertainUntil time.Time
	defer func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), cleanupTimeout)
		defer cleanupCancel()
		_ = tx.Rollback(cleanupCtx)
		// A transport failure can hide a still-running backend. Keep its
		// permit until the server-side timeout could have stopped the SQL,
		// even when rollback cannot communicate with that connection.
		if wait := time.Until(uncertainUntil); wait > 0 {
			timer := time.NewTimer(wait)
			defer timer.Stop()
			<-timer.C
		}
	}()
	if _, err = tx.Exec(setupCtx, fmt.Sprintf("SET LOCAL statement_timeout = %d", g.statementTimeout.Milliseconds())); err != nil {
		return err
	}
	if _, err = tx.Exec(setupCtx, "SET LOCAL transaction_read_only = on"); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Include server timeout and network headroom, independently of the caller.
	// This is one sqlc query, fully scanned before commit, not a transaction
	// containing an arbitrary number of separately timed statements.
	queryCtx, queryCancel := context.WithTimeout(context.WithoutCancel(ctx), g.statementTimeout+queryHeadroom)
	defer queryCancel()
	queryDeadline := time.Now().Add(g.statementTimeout + queryHeadroom)
	queryStart := time.Now()
	err = query(queryCtx, tx)
	g.Metrics.ObserveQuery(operation, time.Since(queryStart))
	if err != nil {
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) && !errors.Is(err, pgx.ErrNoRows) {
			uncertainUntil = queryDeadline
		}
		return err
	}
	return tx.Commit(queryCtx)
}

// Summary coalesces requests into generations per authenticated account. A
// caller arriving after the generation got its permit waits for the next one,
// whose independent budget begins after the current generation finishes.
// Successful earlier callers never wait for a later refresh. A caller canceled
// while its generation is queued leaves at once, and a generation everyone left
// gives up its queue place and runs no SQL. After that, canceled callers retain
// their admission slot until the generation completes, bounding retained work.
func (g *Guard) Summary(ctx context.Context, userID string, query func(context.Context) (any, error)) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	select {
	case g.summaryWaiters <- struct{}{}:
	default:
		g.Metrics.Reject("summary", "waiters_full")
		return nil, ErrBusy
	}
	g.summaryMu.Lock()
	queue := g.summaryCalls[userID]
	var generation *summaryGeneration
	if queue == nil {
		generation = newSummaryGeneration(ctx, query)
		queue = &summaryQueue{current: generation}
		g.summaryCalls[userID] = queue
		go g.runSummary(userID, queue)
	} else if generation = queue.joinable(); generation == nil {
		generation = newSummaryGeneration(ctx, query)
		queue.next = generation
	}
	generation.callers++
	g.summaryMu.Unlock()
	select {
	case <-generation.done:
		<-g.summaryWaiters
		return generation.value, generation.err
	case <-ctx.Done():
		g.summaryMu.Lock()
		defer g.summaryMu.Unlock()
		if generation.started {
			go func() { <-generation.done; <-g.summaryWaiters }()
			return nil, ctx.Err()
		}
		<-g.summaryWaiters
		if generation.callers--; generation.callers == 0 {
			if queue.next == generation {
				queue.next = nil
			}
			generation.cancel()
		}
		return nil, ctx.Err()
	}
}

// PendingSummaryCallers reports how many callers have joined the user's
// generation that has not started yet, all of which will share its one query.
// It reads under the same lock that admits callers, so a count of n means n
// callers are already in that generation, not merely admitted to Summary.
func (g *Guard) PendingSummaryCallers(userID string) int {
	g.summaryMu.Lock()
	defer g.summaryMu.Unlock()
	if queue := g.summaryCalls[userID]; queue != nil {
		if generation := queue.joinable(); generation != nil {
			return generation.callers
		}
	}
	return 0
}

func newSummaryGeneration(ctx context.Context, query func(context.Context) (any, error)) *summaryGeneration {
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	return &summaryGeneration{ctx: ctx, cancel: cancel, query: query, done: make(chan struct{})}
}

func (g *Guard) runSummary(userID string, queue *summaryQueue) {
	for {
		generation := queue.current
		value, err := g.runGeneration(generation)
		generation.cancel()

		g.summaryMu.Lock()
		generation.value, generation.err = value, err
		close(generation.done)
		if queue.next == nil {
			delete(g.summaryCalls, userID)
			g.summaryMu.Unlock()
			return
		}
		queue.current, queue.next = queue.next, nil
		g.summaryMu.Unlock()
	}
}

// runGeneration queues for a permit before it marks the generation started, so
// callers that arrive during the wait share its query.
func (g *Guard) runGeneration(generation *summaryGeneration) (value any, err error) {
	ctx, cancel := g.Context(generation.ctx)
	defer cancel()
	err = g.Admit(ctx, "summary", func(ctx context.Context) error {
		g.summaryMu.Lock()
		generation.started = true
		g.summaryMu.Unlock()
		if err := ctx.Err(); err != nil {
			return err // Everyone left as the permit arrived.
		}
		if value, err = generation.query(ctx); err == nil {
			err = ctx.Err()
		}
		return err
	})
	return value, err
}

func IsUnavailable(err error) bool {
	var pgErr *pgconn.PgError
	return errors.Is(err, ErrBusy) || errors.Is(err, context.DeadlineExceeded) ||
		(errors.As(err, &pgErr) && pgErr.Code == "57014")
}
