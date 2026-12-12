package realtime

import (
	"context"

	"github.com/multica-ai/multica/server/internal/redisresilience"
)

// DefaultRelayMaxFrameBytes caps single WebSocket frames written to Redis
// Streams (XADD) to prevent oversized payloads from spiking Redis memory or
// XREAD client output buffers. Overridable via REALTIME_RELAY_MAX_FRAME_BYTES.
const DefaultRelayMaxFrameBytes = 64 * 1024

func isExemptFromRelayFrameLimit(scopeType string) bool {
	return scopeType == ScopeDaemonRuntime || scopeType == ScopeWecomOutbound
}

// allowRelayFrameSize enforces the generic Redis relay frame ceiling.
// Control/channel scopes (ScopeDaemonRuntime, ScopeWecomOutbound) are exempt.
// Oversized WebSocket frames skip cross-node XADD (local hub delivery is
// unaffected), record a labeled metric by event_type, and emit a 5s
// rate-limited warning.
func allowRelayFrameSize(scopeType, scopeID string, frame []byte, maxBytes int) bool {
	if maxBytes <= 0 || len(frame) <= maxBytes || isExemptFromRelayFrameLimit(scopeType) {
		return true
	}
	eventType, _ := peekTypeActor(frame)
	if eventType == "" {
		eventType = "unknown"
	}
	M.RecordRedisOversizedFrame(eventType)
	redisresilience.DefaultLogLimiter().Warn(
		"realtime:oversized_frame",
		"realtime/redis: skipping oversized frame XADD",
		"event_type", eventType,
		"scope", scopeType,
		"scope_id", scopeID,
		"frame_bytes", len(frame),
		"max_bytes", maxBytes,
	)
	return false
}

// relayWriteContext bounds synchronous XADD writes to DefaultRelayWriteTimeout
// (200ms) so Redis outages cannot stall HTTP producers such as
// POST /api/daemon/tasks/{id}/messages. Maintenance and heartbeat loops keep
// their own 2s contexts.
func relayWriteContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), redisresilience.DefaultRelayWriteTimeout)
}

// SetWriteBreaker overrides the write-path circuit breaker on ShardedStreamRelay.
// Intended for isolated tests.
func (r *ShardedStreamRelay) SetWriteBreaker(b *redisresilience.CircuitBreaker) {
	r.writeBreaker = b
}

// SetWriteBreaker overrides the write-path circuit breaker on RedisRelay.
// Intended for isolated tests.
func (r *RedisRelay) SetWriteBreaker(b *redisresilience.CircuitBreaker) {
	r.writeBreaker = b
}

func allowRelayWrite(breaker *redisresilience.CircuitBreaker, component, scopeType, scopeID, stream string) (allowed bool, isProbe bool) {
	allowed, isProbe = redisresilience.AllowDegradable(context.Background(), breaker)
	if allowed {
		return true, isProbe
	}
	M.RedisXAddErrors.Add(1)
	M.SetRedisLastError(redisresilience.ErrCircuitOpen.Error())
	redisresilience.DefaultLogLimiter().Warn(
		component+":circuit_open",
		component+": XADD skipped while write circuit breaker is open",
		"scope", scopeType,
		"scope_id", scopeID,
		"stream", stream,
	)
	return false, false
}

func observeRelayWriteError(breaker *redisresilience.CircuitBreaker, isProbe bool, component, msg string, err error, attrs ...any) {
	redisresilience.Observe(context.Background(), breaker, isProbe, err)
	M.RedisXAddErrors.Add(1)
	M.SetRedisLastError(err.Error())
	out := make([]any, 0, len(attrs)+2)
	out = append(out, "error", err)
	out = append(out, attrs...)
	redisresilience.DefaultLogLimiter().Warn(component+":xadd_error", msg, out...)
}

func warnRelayXReadError(component, msg string, err error, attrs ...any) {
	out := make([]any, 0, len(attrs)+2)
	out = append(out, "error", err)
	out = append(out, attrs...)
	redisresilience.DefaultLogLimiter().Warn(component+":xread_error", msg, out...)
}
