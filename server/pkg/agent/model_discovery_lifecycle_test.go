package agent

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func staleLifecycleCatalog(t *testing.T, key string) string {
	t.Helper()
	now := modelCacheNow()
	modelCacheMu.Lock()
	modelCache[key] = modelCacheEntry{
		models:     []Model{{ID: "verified"}},
		freshUntil: now.Add(-time.Minute), staleUntil: now.Add(time.Hour),
	}
	modelCacheMu.Unlock()
	t.Cleanup(func() {
		waitLifecycleRefreshIdle(t, key)
		modelCacheMu.Lock()
		delete(modelCache, key)
		modelCacheMu.Unlock()
	})
	return key
}

func waitLifecycleRefreshIdle(t *testing.T, key string) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	poll := time.NewTicker(time.Millisecond)
	defer poll.Stop()
	for {
		modelCacheMu.Lock()
		busy := modelCacheInflight[key]
		modelCacheMu.Unlock()
		if !busy {
			return
		}
		select {
		case <-deadline.C:
			t.Fatal("background refresh did not finish")
		case <-poll.C:
		}
	}
}

func TestModelRefreshStopsWithLifecycle(t *testing.T) {
	key := staleLifecycleCatalog(t, t.Name())
	root, stop := context.WithCancel(t.Context())
	defer stop()
	request, cancelRequest := context.WithCancel(t.Context())
	defer cancelRequest()
	type requestValueKey struct{}
	request = context.WithValue(request, requestValueKey{}, "request value")
	started := make(chan context.Context, 1)
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	catalog, err := cachedDiscoveryWithContext(WithModelDiscoveryLifecycle(request, root), key, func(ctx context.Context) (Catalog, error) {
		started <- ctx
		select {
		case <-ctx.Done():
			// Some discovery adapters can still return models on cancellation.
			// A stopped refresh must not publish them over the verified cache.
			return Catalog{Models: []Model{{ID: "canceled result"}}}, nil
		case <-release:
			return Catalog{}, context.Canceled
		}
	})
	if err != nil || len(catalog.Models) != 1 || catalog.Models[0].ID != "verified" {
		t.Fatalf("stale catalog = %+v, %v", catalog, err)
	}
	var probe context.Context
	select {
	case probe = <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("refresh did not start")
	}
	if probe.Value(requestValueKey{}) != "request value" {
		t.Fatal("refresh lost caller values")
	}
	cancelRequest()
	if probe.Err() != nil {
		t.Fatalf("caller cancellation stopped shared refresh: %v", probe.Err())
	}
	stop()
	select {
	case <-probe.Done():
	case <-time.After(time.Second):
		t.Fatal("daemon lifecycle cancellation did not stop background refresh")
	}
	waitLifecycleRefreshIdle(t, key)
	modelCacheMu.Lock()
	got := modelCache[key].models[0].ID
	modelCacheMu.Unlock()
	if got != "verified" {
		t.Fatalf("canceled refresh replaced verified catalog with %q", got)
	}
}

func TestModelRefreshWithoutLifecycleOutlivesCaller(t *testing.T) {
	key := staleLifecycleCatalog(t, t.Name())
	request, cancel := context.WithCancel(t.Context())
	defer cancel()
	started := make(chan context.Context, 1)
	release := make(chan struct{})
	releaseRefresh := sync.OnceFunc(func() { close(release) })
	t.Cleanup(releaseRefresh)
	catalog, err := cachedDiscoveryWithContext(request, key, func(ctx context.Context) (Catalog, error) {
		started <- ctx
		<-release
		return Catalog{Models: []Model{{ID: "refreshed"}}}, nil
	})
	if err != nil || catalog.Models[0].ID != "verified" {
		t.Fatalf("stale catalog = %+v, %v", catalog, err)
	}
	probe := <-started
	cancel()
	probeErr := probe.Err()
	releaseRefresh()
	waitLifecycleRefreshIdle(t, key)
	if probeErr != nil {
		t.Fatalf("caller cancellation stopped unscoped refresh: %v", probeErr)
	}
	modelCacheMu.Lock()
	got := modelCache[key].models[0].ID
	modelCacheMu.Unlock()
	if got != "refreshed" {
		t.Fatalf("refresh did not publish verified catalog: %q", got)
	}
}

func TestModelRefreshDoesNotStartAfterLifecycleEnds(t *testing.T) {
	key := staleLifecycleCatalog(t, t.Name())
	root, stop := context.WithCancel(t.Context())
	stop()
	var calls atomic.Int32
	catalog, err := cachedDiscoveryWithContext(WithModelDiscoveryLifecycle(t.Context(), root), key, func(context.Context) (Catalog, error) {
		calls.Add(1)
		return Catalog{Models: []Model{{ID: "late result"}}}, nil
	})
	if err != nil || catalog.Models[0].ID != "verified" {
		t.Fatalf("stale catalog = %+v, %v", catalog, err)
	}
	waitLifecycleRefreshIdle(t, key)
	if calls.Load() != 0 {
		t.Fatalf("started %d refreshes after daemon shutdown", calls.Load())
	}
}

func TestModelRefreshDropsResultWhenShutdownRacesDiscovery(t *testing.T) {
	key := staleLifecycleCatalog(t, t.Name())
	root, stop := context.WithCancel(t.Context())
	defer stop()
	_, err := cachedDiscoveryWithContext(WithModelDiscoveryLifecycle(t.Context(), root), key, func(context.Context) (Catalog, error) {
		// Shutdown has completed, but the AfterFunc that cancels the
		// refresh may still be waiting to run when discovery returns.
		stop()
		return Catalog{Models: []Model{{ID: "late"}}}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	waitLifecycleRefreshIdle(t, key)
	if root.Err() == nil {
		t.Fatal("discovery never reached shutdown")
	}
	modelCacheMu.Lock()
	defer modelCacheMu.Unlock()
	if got := modelCache[key].models[0].ID; got != "verified" {
		t.Fatalf("refresh published %q after shutdown", got)
	}
}
