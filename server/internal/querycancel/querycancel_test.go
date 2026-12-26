package querycancel

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func TestRecordClassification(t *testing.T) {
	queryCanceled := &pgconn.PgError{Code: "57014"}
	tests := []struct {
		name          string
		cancelRequest bool
		err           error
		want          bool
	}{
		{"client canceled query", true, context.Canceled, true},
		{"wrapped client cancellation", true, fmt.Errorf("get workspace: %w", context.Canceled), true},
		{"server-side query_canceled", true, queryCanceled, true},
		{"live request with canceled child context", false, context.Canceled, false},
		{"statement timeout on live request", false, queryCanceled, false},
		{"deadline on canceled request", true, context.DeadlineExceeded, false},
		{"real failure on canceled request", true, errors.New("connection reset"), false},
		{"no rows on canceled request", true, pgx.ErrNoRows, false},
		{"success on canceled request", true, nil, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requestCtx, cancel := context.WithCancel(context.Background())
			defer cancel()
			ctx := Track(requestCtx)
			if tt.cancelRequest {
				cancel()
			}
			Tracer{}.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{Err: tt.err})
			if got := Observed(ctx); got != tt.want {
				t.Fatalf("Observed = %v, want %v", got, tt.want)
			}
		})
	}
}

// A call whose own context was not cancelled by the request must not be
// marked, even after the client left: the error it got is its own.
func TestRecordIgnoresCallsNotCanceledByRequest(t *testing.T) {
	queryCanceled := &pgconn.PgError{Code: "57014"}
	tests := []struct {
		name     string
		queryCtx func(request context.Context) context.Context
	}{
		{"detached from request", func(request context.Context) context.Context {
			// Like inboxread's guard: WithoutCancel keeps the marker value.
			return context.WithoutCancel(request)
		}},
		{"child timeout expired first", func(request context.Context) context.Context {
			ctx, cancel := context.WithTimeout(request, time.Nanosecond)
			t.Cleanup(cancel)
			<-ctx.Done()
			return ctx
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			requestCtx, cancel := context.WithCancel(context.Background())
			defer cancel()
			tracked := Track(requestCtx)
			queryCtx := tt.queryCtx(tracked)
			cancel()
			Tracer{}.TraceQueryEnd(queryCtx, nil, pgx.TraceQueryEndData{Err: queryCanceled})
			if Observed(tracked) {
				t.Fatal("statement timeout after the client left was recorded as a client cancellation")
			}
		})
	}
}

func TestTrackKeepsExistingMarker(t *testing.T) {
	ctx := Track(context.Background())
	if again := Track(ctx); again != ctx {
		t.Fatal("Track replaced an existing marker; outer and inner middleware would read different markers")
	}
}

func TestRecordIgnoresUntrackedContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	Tracer{}.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{Err: context.Canceled})
	if Observed(ctx) {
		t.Fatal("untracked context reported a cancellation")
	}
}

// openTracedPool returns a pool with Tracer installed, or skips when the
// database is unreachable.
func openTracedPool(t *testing.T, maxConns int32) *pgxpool.Pool {
	t.Helper()
	dbURL := os.Getenv("DATABASE_URL")
	if dbURL == "" {
		dbURL = "postgres://multica:multica@localhost:5432/multica?sslmode=disable"
	}
	cfg, err := pgxpool.ParseConfig(dbURL)
	if err != nil {
		t.Fatalf("parse database url: %v", err)
	}
	cfg.ConnConfig.Tracer = Tracer{}
	cfg.MaxConns = maxConns
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Skipf("skipping: could not connect to database: %v", err)
	}
	if err := pool.Ping(context.Background()); err != nil {
		pool.Close()
		t.Skipf("skipping: database not reachable: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

func TestTracerMarksCanceledQuery(t *testing.T) {
	pool := openTracedPool(t, 2)
	requestCtx, cancel := context.WithCancel(t.Context())
	ctx := Track(requestCtx)
	time.AfterFunc(50*time.Millisecond, cancel)

	var ignored any
	err := pool.QueryRow(ctx, "SELECT pg_sleep(30)").Scan(&ignored)
	if err == nil {
		t.Fatal("query succeeded after the request was canceled")
	}
	if !Observed(ctx) {
		t.Fatalf("canceled query was not recorded (err: %v)", err)
	}
}

func TestTracerMarksCanceledPoolAcquire(t *testing.T) {
	pool := openTracedPool(t, 1)
	held, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatalf("acquire: %v", err)
	}
	defer held.Release()

	requestCtx, cancel := context.WithCancel(t.Context())
	ctx := Track(requestCtx)
	time.AfterFunc(50*time.Millisecond, cancel)

	if _, err := pool.Exec(ctx, "SELECT 1"); err == nil {
		t.Fatal("exec succeeded while the only connection was held")
	}
	if !Observed(ctx) {
		t.Fatal("canceled pool acquire was not recorded")
	}
}

func TestTracerIgnoresStatementTimeoutOnLiveRequest(t *testing.T) {
	pool := openTracedPool(t, 2)
	ctx := Track(t.Context())

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(ctx, "SET LOCAL statement_timeout = '50ms'"); err != nil {
		t.Fatalf("set statement_timeout: %v", err)
	}
	_, err = tx.Exec(ctx, "SELECT pg_sleep(30)")
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "57014" {
		t.Fatalf("want SQLSTATE 57014, got %v", err)
	}
	if Observed(ctx) {
		t.Fatal("statement timeout on a live request was recorded as a client cancellation")
	}
}
