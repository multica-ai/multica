package realtime

import (
	"context"
	"encoding/json"
	"time"

	"github.com/multica-ai/multica/server/internal/redisresilience"
)

const (
	// DefaultRelayMaxFrameBytes caps generic WebSocket frames written to Redis
	// Streams (XADD) to prevent unbounded payloads (such as unprojected task
	// transcripts) from spiking Redis memory or XREAD client output buffers.
	// Overridable via REALTIME_RELAY_MAX_FRAME_BYTES.
	DefaultRelayMaxFrameBytes = 64 * 1024

	// DefaultRelaySnapshotMaxFrameBytes is the higher safety ceiling applied to
	// snapshot events whose API contracts (server/internal/fieldlimit) allow up
	// to 65,536 Unicode characters (192 KiB CJK, up to 384 KiB when heavily
	// JSON-escaped, plus attachments/reactions) and whose installed Web,
	// Desktop, and Mobile clients expect complete snapshots.
	DefaultRelaySnapshotMaxFrameBytes = 512 * 1024

	// controlRelayWriteTimeout bounds Redis XADD writes for non-degradable
	// control-plane and channel delivery scopes (ScopeDaemonRuntime and
	// ScopeWecomOutbound), keeping them isolated from the 200ms workspace WS
	// budget while still matching relayWriteRedis's 2s maintenance headroom.
	controlRelayWriteTimeout = 2 * time.Second
)

// isControlOrChannelScope reports whether scopeType carries non-degradable
// cross-replica control-plane or channel outbound frames. These scopes bypass
// the workspace WebSocket frame cap, shared write circuit breaker, and 200ms
// write deadline so transient workspace WS noise cannot suppress daemon wakeups
// or off-replica WeCom replies.
func isControlOrChannelScope(scopeType string) bool {
	return scopeType == ScopeDaemonRuntime || scopeType == ScopeWecomOutbound
}

// isFieldLimitedSnapshotEvent reports whether eventType carries a full entity
// snapshot whose fields are legitimately bounded by server/internal/fieldlimit
// (up to 65,536 Unicode characters) and consumed directly by installed clients.
func isFieldLimitedSnapshotEvent(eventType string) bool {
	switch eventType {
	case "issue:created", "issue:updated",
		"comment:created", "comment:updated", "comment:resolved", "comment:unresolved",
		"autopilot:created", "autopilot:updated",
		"project:created", "project:updated":
		return true
	default:
		return false
	}
}

// prepareRelayFrame enforces the Redis relay frame ceiling while preserving
// cross-replica consistency for supported writes:
//   - Control/channel scopes (ScopeDaemonRuntime, ScopeWecomOutbound) pass
//     through unchanged.
//   - Oversized chat:done and chat:message frames are compacted into their
//     backward-compatible invalidate-only shapes (stripping inline message
//     content/ID so Web, Desktop, and Mobile clients refetch cleanly).
//   - Snapshot events backed by fieldlimit (issues, comments, autopilots,
//     projects) allow up to max(maxBytes, DefaultRelaySnapshotMaxFrameBytes)
//     so valid 65,536-character CJK or JSON-escaped writes are never silently
//     dropped on peer replicas.
//   - Any remaining frame exceeding its ceiling skips cross-node XADD (local
//     hub delivery is unaffected), records a labeled metric by event_type, and
//     emits a 5s rate-limited warning.
func prepareRelayFrame(scopeType, scopeID string, frame []byte, maxBytes int) ([]byte, bool) {
	if maxBytes <= 0 || len(frame) <= maxBytes || isControlOrChannelScope(scopeType) {
		return frame, true
	}

	eventType, _ := peekTypeActor(frame)
	if eventType == "" {
		eventType = "unknown"
	}

	if compacted, ok := compactOversizedChatFrame(eventType, frame); ok && len(compacted) <= maxBytes {
		return compacted, true
	}

	effectiveLimit := maxBytes
	if isFieldLimitedSnapshotEvent(eventType) && DefaultRelaySnapshotMaxFrameBytes > effectiveLimit {
		effectiveLimit = DefaultRelaySnapshotMaxFrameBytes
		if len(frame) <= effectiveLimit {
			return frame, true
		}
	}

	M.RecordRedisOversizedFrame(eventType)
	redisresilience.DefaultLogLimiter().Warn(
		"realtime:oversized_frame",
		"realtime/redis: skipping oversized frame XADD",
		"event_type", eventType,
		"scope", scopeType,
		"scope_id", scopeID,
		"frame_bytes", len(frame),
		"max_bytes", effectiveLimit,
	)
	return nil, false
}

// compactOversizedChatFrame reduces oversized chat:done and chat:message frames
// to their documented backward-compatible invalidation payloads while keeping
// all top-level envelope metadata (type, actor_id, actor_type, event_id, etc.).
func compactOversizedChatFrame(eventType string, frame []byte) ([]byte, bool) {
	if eventType != "chat:done" && eventType != "chat:message" {
		return nil, false
	}

	var envelope map[string]any
	if err := json.Unmarshal(frame, &envelope); err != nil {
		return nil, false
	}
	payload, ok := envelope["payload"].(map[string]any)
	if !ok {
		return nil, false
	}

	compactPayload := make(map[string]any, 4)
	if sessionID, ok := payload["chat_session_id"]; ok {
		compactPayload["chat_session_id"] = sessionID
	}
	if taskID, ok := payload["task_id"]; ok {
		compactPayload["task_id"] = taskID
	}
	if eventType == "chat:message" {
		// Omit message_id and content so Web/Desktop skips the optimistic
		// empty-message insert and both Web and Mobile invalidate & refetch.
		if role, ok := payload["role"]; ok {
			compactPayload["role"] = role
		}
		if createdAt, ok := payload["created_at"]; ok {
			compactPayload["created_at"] = createdAt
		}
	}

	envelope["payload"] = compactPayload
	out, err := json.Marshal(envelope)
	if err != nil {
		return nil, false
	}
	return out, true
}

// relayWriteContext bounds synchronous degradable XADD writes to
// DefaultRelayWriteTimeout (200ms) so Redis outages cannot stall HTTP producers
// such as POST /api/daemon/tasks/{id}/messages.
func relayWriteContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), redisresilience.DefaultRelayWriteTimeout)
}

func controlRelayWriteContext() (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.Background(), controlRelayWriteTimeout)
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
	if breaker != nil {
		redisresilience.Observe(context.Background(), breaker, isProbe, err)
	}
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
