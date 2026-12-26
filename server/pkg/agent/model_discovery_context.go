package agent

import "context"

type modelDiscoveryLifecycleKey struct{}

// WithModelDiscoveryLifecycle bounds background catalog refreshes by lifecycle.
// The caller's context still controls foreground discovery; its cancellation
// does not end a refresh shared with subsequent callers.
func WithModelDiscoveryLifecycle(ctx, lifecycle context.Context) context.Context {
	return context.WithValue(ctx, modelDiscoveryLifecycleKey{}, lifecycle)
}
