package redisresilience

import (
	"context"
	"net/http"
	"sync/atomic"
)

type requestStateKey struct{}

// RequestState tracks whether a single HTTP request or WS-RPC invocation has
// already observed a Redis infrastructure failure. Once marked degraded,
// subsequent degradable cache reads/writes within the same request skip Redis
// in 0ms instead of stacking repeated timeouts.
type RequestState struct {
	degraded atomic.Bool
}

// WithRequestState attaches a fresh per-request degradation state to ctx.
// Always allocates a new state so nested RPC invocations cannot inherit or
// mutate state across calls (and never attach this to a long-lived WS
// connection context).
func WithRequestState(ctx context.Context) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, requestStateKey{}, &RequestState{})
}

// RequestDegraded reports whether the current request has already observed a
// Redis infrastructure failure.
func RequestDegraded(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	state, _ := ctx.Value(requestStateKey{}).(*RequestState)
	return state != nil && state.degraded.Load()
}

// MarkRequestDegraded marks the current request as degraded for remaining
// degradable cache operations.
func MarkRequestDegraded(ctx context.Context) {
	if ctx == nil {
		return
	}
	if state, _ := ctx.Value(requestStateKey{}).(*RequestState); state != nil {
		state.degraded.Store(true)
	}
}

// RequestStateMiddleware attaches a fresh per-request Redis degradation state
// to every HTTP request.
func RequestStateMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(w, r.WithContext(WithRequestState(r.Context())))
	})
}
