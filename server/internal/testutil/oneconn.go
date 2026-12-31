package testutil

import (
	"bytes"
	"context"
	"runtime"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// OneConnection returns a pool like base with a single connection. Code that
// asks for a second connection while it holds the first, as a query on the pool
// inside a transaction does, would wait for itself forever. Here that query
// fails at once, and so does the test.
//
// Goroutines may still wait their turn for the connection.
func OneConnection(t testing.TB, base *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	cfg := base.Config()
	cfg.MaxConns, cfg.MinConns, cfg.MinIdleConns = 1, 0, 0
	cfg.ConnConfig.Tracer = &oneConnTracer{t: t, holders: map[*pgx.Conn]string{}}
	pool, err := pgxpool.NewWithConfig(context.Background(), cfg)
	if err != nil {
		t.Fatalf("open a one-connection pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// oneConnTracer remembers which goroutine took the connection.
type oneConnTracer struct {
	t       testing.TB
	mu      sync.Mutex
	holders map[*pgx.Conn]string
}

func (o *oneConnTracer) TraceAcquireStart(ctx context.Context, _ *pgxpool.Pool, _ pgxpool.TraceAcquireStartData) context.Context {
	self := goroutine()
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, holder := range o.holders {
		if holder == self {
			stack := make([]byte, 16<<10)
			o.t.Errorf("asked for a second connection while holding one:\n%s", stack[:runtime.Stack(stack, false)])
			ctx, cancel := context.WithCancel(ctx)
			cancel()
			return ctx
		}
	}
	return ctx
}

func (o *oneConnTracer) TraceAcquireEnd(_ context.Context, _ *pgxpool.Pool, data pgxpool.TraceAcquireEndData) {
	if data.Conn != nil {
		o.mu.Lock()
		o.holders[data.Conn] = goroutine()
		o.mu.Unlock()
	}
}

func (o *oneConnTracer) TraceRelease(_ *pgxpool.Pool, data pgxpool.TraceReleaseData) {
	o.mu.Lock()
	delete(o.holders, data.Conn)
	o.mu.Unlock()
}

func (*oneConnTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return ctx
}

func (*oneConnTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// goroutine names the calling goroutine by the header of its stack trace.
func goroutine() string {
	buf := make([]byte, 64)
	name, _, _ := bytes.Cut(buf[:runtime.Stack(buf, false)], []byte(" ["))
	return string(name)
}
