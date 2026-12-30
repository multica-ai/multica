package agent

import "context"

type modelDiscoveryLifecycleKey struct{}

// WithModelDiscoveryLifecycle bounds background catalog refreshes by lifecycle.
// The caller's context still controls foreground discovery; its cancellation
// does not end a refresh shared with subsequent callers.
func WithModelDiscoveryLifecycle(ctx, lifecycle context.Context) context.Context {
	return context.WithValue(ctx, modelDiscoveryLifecycleKey{}, lifecycle)
}

type liveModelDiscoveryKey struct{}

// WithLiveModelDiscovery makes discovery skip the memo and run the CLI, then
// memoize a verified result. The model picker needs this because the memo
// cannot see an agent sign-in or CLI upgrade that happened after it was filled.
// Concurrent live calls for one cache key share a single run.
func WithLiveModelDiscovery(ctx context.Context) context.Context {
	return context.WithValue(ctx, liveModelDiscoveryKey{}, true)
}
