package redisresilience

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/redis/go-redis/v9"
)

func TestCircuitBreaker_OpenHalfOpenSingleProbeAndRecover(t *testing.T) {
	now := time.Date(2026, 12, 11, 11, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	b := NewCircuitBreaker(BreakerConfig{
		FailureThreshold: 5,
		OpenDuration:     10 * time.Second,
		Now:              clock,
	})

	// 4 consecutive failures stay closed.
	for i := 0; i < 4; i++ {
		allowed, probe := b.Allow()
		if !allowed || probe {
			t.Fatalf("attempt %d: got allowed=%v probe=%v, want true/false", i, allowed, probe)
		}
		b.RecordFailure(false)
		if b.IsOpen() {
			t.Fatalf("breaker opened prematurely after %d failures", i+1)
		}
	}

	// Success resets consecutive count.
	b.RecordSuccess(false)
	for i := 0; i < 4; i++ {
		b.RecordFailure(false)
	}
	if b.IsOpen() {
		t.Fatal("breaker opened after only 4 failures following a success")
	}

	// 5th consecutive failure trips the breaker.
	b.RecordFailure(false)
	if !b.IsOpen() {
		t.Fatal("breaker did not open on 5th consecutive failure")
	}
	if allowed, _ := b.Allow(); allowed {
		t.Fatal("breaker allowed traffic while open")
	}

	// Advance past OpenDuration: concurrent callers must allow strictly ONE probe.
	advance(10 * time.Second)
	var probeWinners atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			allowed, probe := b.Allow()
			if allowed {
				if !probe {
					t.Errorf("expected allowed caller in half-open to be a probe")
				}
				probeWinners.Add(1)
			}
		}()
	}
	wg.Wait()
	if got := probeWinners.Load(); got != 1 {
		t.Fatalf("half-open probe winners = %d, want 1", got)
	}

	// Failed probe re-arms open window for another 10s.
	b.RecordFailure(true)
	if !b.IsOpen() {
		t.Fatal("breaker did not stay open after failed probe")
	}
	advance(5 * time.Second)
	if allowed, _ := b.Allow(); allowed {
		t.Fatal("breaker allowed probe before re-armed open duration elapsed")
	}

	// Advance past re-armed open duration; cancel releases probe without wedging.
	advance(5 * time.Second)
	allowed, probe := b.Allow()
	if !allowed || !probe {
		t.Fatalf("expected half-open probe, got allowed=%v probe=%v", allowed, probe)
	}
	b.ReleaseProbe()

	// Next caller can acquire probe and close breaker on success.
	allowed, probe = b.Allow()
	if !allowed || !probe {
		t.Fatalf("expected half-open probe after ReleaseProbe, got allowed=%v probe=%v", allowed, probe)
	}
	b.RecordSuccess(true)
	if b.IsOpen() {
		t.Fatal("breaker did not close after successful probe")
	}
	if allowed, probe := b.Allow(); !allowed || probe {
		t.Fatalf("closed breaker Allow() = (%v, %v), want (true, false)", allowed, probe)
	}
}

func TestRequestState_IsolationAndMiddleware(t *testing.T) {
	parent := context.Background()
	if RequestDegraded(parent) {
		t.Fatal("bare context should not be degraded")
	}

	rpc1 := WithRequestState(parent)
	MarkRequestDegraded(rpc1)
	if !RequestDegraded(rpc1) {
		t.Fatal("rpc1 should be marked degraded")
	}
	if RequestDegraded(parent) {
		t.Fatal("parent context must not be polluted by rpc1")
	}

	// Fresh child state starts clean even if derived from a degraded context.
	rpc2 := WithRequestState(rpc1)
	if RequestDegraded(rpc2) {
		t.Fatal("WithRequestState must allocate a fresh clean state")
	}

	// Middleware isolates HTTP requests from one another.
	var seen []bool
	handler := RequestStateMiddleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, RequestDegraded(r.Context()))
		MarkRequestDegraded(r.Context())
		seen = append(seen, RequestDegraded(r.Context()))
		w.WriteHeader(http.StatusOK)
	}))
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		handler.ServeHTTP(rec, req)
	}
	want := []bool{false, true, false, true}
	if len(seen) != len(want) {
		t.Fatalf("seen = %v, want %v", seen, want)
	}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatalf("seen[%d] = %v, want %v (full=%v)", i, seen[i], want[i], seen)
		}
	}
}

func TestLogLimiter_AggregatesSuppressedCountPerWindow(t *testing.T) {
	now := time.Date(2026, 12, 11, 11, 0, 0, 0, time.UTC)
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn}))
	limiter := NewLogLimiter(5*time.Second, func() time.Time { return now }, logger)

	if !limiter.Warn("pat_cache:get", "redis down", "error", "refused") {
		t.Fatal("first warning should emit")
	}
	for i := 0; i < 7; i++ {
		now = now.Add(500 * time.Millisecond)
		if limiter.Warn("pat_cache:get", "redis down", "error", "refused") {
			t.Fatalf("warning %d within 5s window should be suppressed", i+1)
		}
	}
	// Independent component is not suppressed by pat_cache:get.
	if !limiter.Warn("membership_cache:get", "redis down", "error", "refused") {
		t.Fatal("independent component should emit immediately")
	}

	// Advance past 5s since pat_cache:get's first log.
	now = now.Add(2 * time.Second)
	if !limiter.Warn("pat_cache:get", "redis down", "error", "refused") {
		t.Fatal("warning after 5s window should emit")
	}

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d log lines, want 3:\n%s", len(lines), buf.String())
	}
	if !strings.Contains(lines[0], "suppressed_count=0") {
		t.Fatalf("first line missing suppressed_count=0: %s", lines[0])
	}
	if !strings.Contains(lines[2], "suppressed_count=7") {
		t.Fatalf("third line missing suppressed_count=7: %s", lines[2])
	}
}

func TestIsInfraErrorAndObserve(t *testing.T) {
	b := NewCircuitBreaker(BreakerConfig{FailureThreshold: 5, OpenDuration: 10 * time.Second})
	reqCtx := WithRequestState(context.Background())

	// nil and redis.Nil never trip breaker or degrade request.
	for i := 0; i < 10; i++ {
		if Observe(reqCtx, b, false, nil) {
			t.Fatal("nil error must not be infra error")
		}
		if Observe(reqCtx, b, false, redis.Nil) {
			t.Fatal("redis.Nil must not be infra error")
		}
	}
	if b.IsOpen() || RequestDegraded(reqCtx) {
		t.Fatal("nil / redis.Nil must never open breaker or degrade request")
	}

	// Caller-canceled parentCtx never trips breaker or degrades request.
	canceledCtx, cancel := context.WithCancel(WithRequestState(context.Background()))
	cancel()
	for i := 0; i < 10; i++ {
		if Observe(canceledCtx, b, false, context.Canceled) {
			t.Fatal("caller context.Canceled must not be infra error")
		}
		if Observe(canceledCtx, b, false, context.DeadlineExceeded) {
			t.Fatal("error under canceled parentCtx must not be infra error")
		}
	}
	if b.IsOpen() || RequestDegraded(canceledCtx) {
		t.Fatal("caller cancel must never open breaker or degrade request")
	}

	// Application-level Redis error does not trip breaker.
	if IsInfraError(context.Background(), errors.New("WRONGTYPE Operation against a key holding the wrong kind of value")) {
		t.Fatal("WRONGTYPE must not be classified as infra error")
	}

	// Infrastructure errors ARE classified and trip the breaker.
	infraErrs := []error{
		context.DeadlineExceeded,
		syscall.ECONNREFUSED,
		io.EOF,
		redis.ErrPoolTimeout,
		errors.New("LOADING Redis is loading the dataset in memory"),
		errors.New("CLUSTERDOWN Hash slot not served"),
	}
	for _, err := range infraErrs {
		if !IsInfraError(context.Background(), err) {
			t.Fatalf("expected %v to be classified as infra error", err)
		}
	}

	for i := 0; i < 5; i++ {
		ctx := WithRequestState(context.Background())
		if !Observe(ctx, b, false, infraErrs[i]) {
			t.Fatalf("Observe(%v) returned false", infraErrs[i])
		}
		if !RequestDegraded(ctx) {
			t.Fatalf("Observe(%v) did not mark request degraded", infraErrs[i])
		}
	}
	if !b.IsOpen() {
		t.Fatal("5 infra errors should open breaker")
	}
}
