package agent

import "context"

type (
	modelDiscoveryLifecycleKey struct{}
	liveModelDiscoveryKey      struct{}
)

// WithModelDiscoveryLifecycle bounds background catalog refreshes by lifecycle.
// The caller's context still controls foreground discovery; its cancellation
// does not end a refresh shared with subsequent callers.
func WithModelDiscoveryLifecycle(ctx, lifecycle context.Context) context.Context {
	return context.WithValue(ctx, modelDiscoveryLifecycleKey{}, lifecycle)
}

// WithLiveModelDiscovery asks ListModels for the CLI's current answer instead of
// a memoized one, for callers showing the catalog to a user. Task startup keeps
// the memo so it never waits on a discovery subprocess.
func WithLiveModelDiscovery(ctx context.Context) context.Context {
	return context.WithValue(ctx, liveModelDiscoveryKey{}, true)
}

// LiveModelDiscovery reports whether ctx was marked by WithLiveModelDiscovery.
func LiveModelDiscovery(ctx context.Context) bool {
	live, _ := ctx.Value(liveModelDiscoveryKey{}).(bool)
	return live
}
