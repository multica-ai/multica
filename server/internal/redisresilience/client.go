package redisresilience

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"syscall"
	"time"

	"github.com/redis/go-redis/v9"
)

const (
	// DefaultCacheTimeout bounds single-key hot-path Redis cache calls.
	DefaultCacheTimeout = 100 * time.Millisecond
	// DefaultBatchCacheTimeout gives bulk Pipeline GET calls (such as
	// RedisLivenessStore.IsAliveBatch or batched EmptyClaimCache.Probe) extra
	// headroom to avoid false-positive timeouts tripping the shared breaker.
	DefaultBatchCacheTimeout = 250 * time.Millisecond
	// DefaultRelayWriteTimeout bounds synchronous realtime relay XADD writes so
	// Redis outages cannot stall task message ingestion.
	DefaultRelayWriteTimeout = 200 * time.Millisecond
)

// ErrCircuitOpen is returned when a degradable operation (such as liveness
// Touch or relay XADD) is skipped because the circuit breaker is open or the
// request is already marked degraded. Returning a non-nil error ensures callers
// like daemon heartbeat immediately fall back to PostgreSQL.
var ErrCircuitOpen = errors.New("redisresilience: redis degraded or circuit open")

var (
	defaultCacheBreaker      = NewCircuitBreaker(BreakerConfig{})
	defaultRelayWriteBreaker = NewCircuitBreaker(BreakerConfig{})
	defaultLogLimiter        = NewLogLimiter(DefaultLogWindow, nil, nil)
)

// DefaultCacheBreaker returns the process-wide breaker shared by hot-path
// caches and RedisLivenessStore.
func DefaultCacheBreaker() *CircuitBreaker { return defaultCacheBreaker }

// DefaultRelayWriteBreaker returns the process-wide breaker for realtime relay
// XADD writes.
func DefaultRelayWriteBreaker() *CircuitBreaker { return defaultRelayWriteBreaker }

// DefaultLogLimiter returns the process-wide 5s warning log limiter.
func DefaultLogLimiter() *LogLimiter { return defaultLogLimiter }

// ResetDefaults restores process-wide breakers and log windows. Tests only.
func ResetDefaults() {
	defaultCacheBreaker.Reset()
	defaultRelayWriteBreaker.Reset()
	defaultLogLimiter.Reset()
}

// WithTimeout derives a bounded context for a Redis call.
func WithTimeout(parent context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if parent == nil {
		parent = context.Background()
	}
	return context.WithTimeout(parent, timeout)
}

// AllowDegradable reports whether a degradable Redis call may run. If the
// request already hit a Redis infrastructure error, it returns (false, false)
// immediately without touching the breaker.
func AllowDegradable(ctx context.Context, breaker *CircuitBreaker) (allowed bool, isProbe bool) {
	if RequestDegraded(ctx) {
		return false, false
	}
	if breaker == nil {
		return true, false
	}
	return breaker.Allow()
}

// Observe classifies err from a Redis call, updates breaker and per-request
// degradation state, and returns true when err was a Redis infrastructure error.
//
// Contract:
//   - nil / redis.Nil -> RecordSuccess (healthy Redis).
//   - parentCtx canceled -> ReleaseProbe if probing, not counted as failure.
//   - infrastructure error -> RecordFailure + MarkRequestDegraded.
//   - other application/protocol errors (e.g. WRONGTYPE) -> ReleaseProbe if
//     probing, not counted as infrastructure failure.
func Observe(parentCtx context.Context, breaker *CircuitBreaker, isProbe bool, err error) bool {
	if err == nil || errors.Is(err, redis.Nil) {
		breaker.RecordSuccess(isProbe)
		return false
	}
	if parentCtx != nil && parentCtx.Err() != nil {
		if isProbe {
			breaker.ReleaseProbe()
		}
		return false
	}
	if IsInfraError(parentCtx, err) {
		breaker.RecordFailure(isProbe)
		MarkRequestDegraded(parentCtx)
		return true
	}
	if isProbe {
		breaker.ReleaseProbe()
	}
	return false
}

// IsInfraError reports whether err represents a Redis connectivity, timeout,
// pool exhaustion, or server unavailability failure rather than a cache miss,
// caller cancellation/deadline, or application-level command error.
func IsInfraError(parentCtx context.Context, err error) bool {
	if err == nil || errors.Is(err, redis.Nil) {
		return false
	}
	if parentCtx != nil && parentCtx.Err() != nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	if errors.Is(err, context.Canceled) {
		return false
	}
	if errors.Is(err, redis.ErrPoolTimeout) ||
		errors.Is(err, redis.ErrClosed) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) ||
		errors.Is(err, syscall.ECONNREFUSED) ||
		errors.Is(err, syscall.ECONNRESET) ||
		errors.Is(err, syscall.EPIPE) ||
		errors.Is(err, syscall.ETIMEDOUT) {
		return true
	}
	var netErr net.Error
	if errors.As(err, &netErr) {
		return true
	}
	msg := err.Error()
	upper := strings.ToUpper(msg)
	for _, token := range []string{
		"LOADING",
		"CLUSTERDOWN",
		"MASTERDOWN",
		"READONLY",
		"TRYAGAIN",
		"NOREPLICAS",
		"OOM ",
		"MISCONF",
		"BUSY ",
	} {
		if strings.Contains(upper, token) {
			return true
		}
	}
	lower := strings.ToLower(msg)
	if lower == "eof" || strings.HasSuffix(lower, ": eof") || strings.Contains(lower, "unexpected eof") {
		return true
	}
	for _, token := range []string{
		"connection refused",
		"connection reset",
		"broken pipe",
		"i/o timeout",
		"pool timeout",
	} {
		if strings.Contains(lower, token) {
			return true
		}
	}
	return false
}
