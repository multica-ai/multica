package redisresilience

import (
	"sync/atomic"
	"time"
)

const (
	// DefaultFailureThreshold is the number of consecutive Redis infrastructure
	// errors that trip the shared circuit breaker.
	DefaultFailureThreshold = 5
	// DefaultOpenDuration is how long degradable cache/relay operations short-circuit
	// after the breaker opens before allowing a single half-open probe.
	DefaultOpenDuration = 10 * time.Second
)

const (
	breakerClosed int32 = iota
	breakerOpen
	breakerHalfOpen
)

// BreakerConfig configures a CircuitBreaker. Zero values use package defaults.
type BreakerConfig struct {
	FailureThreshold int
	OpenDuration     time.Duration
	Now              func() time.Time
}

// CircuitBreaker is a lock-free short-window circuit breaker with a single
// half-open probe guarded by atomic CAS.
//
// Transitions:
//   - Closed -> Open after FailureThreshold consecutive infrastructure failures.
//   - Open -> HalfOpen after OpenDuration elapses; only one caller wins the
//     halfOpenProbing CAS and receives isProbe=true while concurrent callers
//     continue to short-circuit.
//   - HalfOpen -> Closed when the probe succeeds; HalfOpen -> Open (re-armed
//     for OpenDuration) when the probe hits an infrastructure failure.
type CircuitBreaker struct {
	failureThreshold int64
	openDuration     time.Duration
	now              func() time.Time

	state           atomic.Int32
	failures        atomic.Int64
	openedUntilNano atomic.Int64
	halfOpenProbing atomic.Bool
}

// NewCircuitBreaker creates a CircuitBreaker with defaults applied.
func NewCircuitBreaker(cfg BreakerConfig) *CircuitBreaker {
	threshold := cfg.FailureThreshold
	if threshold <= 0 {
		threshold = DefaultFailureThreshold
	}
	openDuration := cfg.OpenDuration
	if openDuration <= 0 {
		openDuration = DefaultOpenDuration
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &CircuitBreaker{
		failureThreshold: int64(threshold),
		openDuration:     openDuration,
		now:              nowFn,
	}
}

// Allow reports whether a degradable Redis call may proceed and whether this
// caller owns the single half-open probe token. Callers that receive
// isProbe=true MUST eventually call RecordSuccess(true), RecordFailure(true),
// or ReleaseProbe() so half-open probing never stalls.
func (b *CircuitBreaker) Allow() (allowed bool, isProbe bool) {
	if b == nil {
		return true, false
	}
	switch b.state.Load() {
	case breakerClosed:
		return true, false
	case breakerOpen:
		if b.now().UnixNano() < b.openedUntilNano.Load() {
			return false, false
		}
		return b.tryAcquireProbe()
	case breakerHalfOpen:
		return b.tryAcquireProbe()
	default:
		return true, false
	}
}

func (b *CircuitBreaker) tryAcquireProbe() (allowed bool, isProbe bool) {
	if !b.halfOpenProbing.CompareAndSwap(false, true) {
		return false, false
	}
	// Re-check state after winning the CAS to handle races with a previous
	// probe finishing right before we acquired the slot.
	switch b.state.Load() {
	case breakerClosed:
		b.halfOpenProbing.Store(false)
		return true, false
	case breakerOpen:
		if b.now().UnixNano() < b.openedUntilNano.Load() {
			b.halfOpenProbing.Store(false)
			return false, false
		}
	}
	b.state.Store(breakerHalfOpen)
	return true, true
}

// RecordSuccess records a healthy Redis outcome (including redis.Nil).
func (b *CircuitBreaker) RecordSuccess(isProbe bool) {
	if b == nil {
		return
	}
	if isProbe {
		b.failures.Store(0)
		b.openedUntilNano.Store(0)
		b.state.Store(breakerClosed)
		b.halfOpenProbing.Store(false)
		return
	}
	if b.state.Load() == breakerClosed {
		b.failures.Store(0)
	}
}

// RecordFailure records a Redis infrastructure error.
func (b *CircuitBreaker) RecordFailure(isProbe bool) {
	if b == nil {
		return
	}
	if isProbe {
		b.failures.Store(0)
		b.openedUntilNano.Store(b.now().Add(b.openDuration).UnixNano())
		b.state.Store(breakerOpen)
		b.halfOpenProbing.Store(false)
		return
	}
	if b.state.Load() != breakerClosed {
		return
	}
	if b.failures.Add(1) >= b.failureThreshold {
		b.openedUntilNano.Store(b.now().Add(b.openDuration).UnixNano())
		b.state.Store(breakerOpen)
		b.failures.Store(0)
	}
}

// ReleaseProbe releases an inconclusive half-open probe (for example when the
// caller's own context was canceled before Redis responded) without closing or
// re-arming the breaker.
func (b *CircuitBreaker) ReleaseProbe() {
	if b == nil {
		return
	}
	b.halfOpenProbing.Store(false)
}

// IsOpen reports whether the breaker is currently blocking normal traffic.
func (b *CircuitBreaker) IsOpen() bool {
	if b == nil {
		return false
	}
	return b.state.Load() != breakerClosed
}

// Reset restores the breaker to closed state. Intended for tests.
func (b *CircuitBreaker) Reset() {
	if b == nil {
		return
	}
	b.failures.Store(0)
	b.openedUntilNano.Store(0)
	b.state.Store(breakerClosed)
	b.halfOpenProbing.Store(false)
}
