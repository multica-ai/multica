package agent

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"
)

// A CLI upgraded in place keeps its path, and so its memo key. A user looking at
// the picker must still see the new models, without task startup losing its memo.
func TestLiveModelDiscoverySeesInPlaceUpgrade(t *testing.T) {
	key := t.Name()
	t.Cleanup(func() {
		modelCacheMu.Lock()
		delete(modelCache, key)
		modelCacheMu.Unlock()
	})
	synctest.Test(t, func(t *testing.T) {
		installed, calls := "old", 0
		var failure error
		list := func(ctx context.Context) (string, error) {
			t.Helper()
			catalog, err := cachedDiscoveryWithContext(ctx, key, func(context.Context) (Catalog, error) {
				calls++
				return Catalog{Models: []Model{{ID: installed}}}, failure
			})
			if err != nil {
				return "", err
			}
			return catalog.Models[0].ID, nil
		}
		expect := func(step string, ctx context.Context, model string, wantCalls int) {
			t.Helper()
			got, err := list(ctx)
			if err != nil || got != model || calls != wantCalls {
				t.Fatalf("%s: got (%q, %v) after %d probes, want %q after %d", step, got, err, calls, model, wantCalls)
			}
		}
		task, live := t.Context(), WithLiveModelDiscovery(t.Context())

		expect("cold", live, "old", 1)
		expect("burst", live, "old", 1)

		installed = "new"
		time.Sleep(time.Minute)
		expect("task startup keeps the memo", task, "old", 1)
		expect("live request", live, "new", 2)
		expect("task startup sees the refreshed memo", task, "new", 2)

		// A failed live probe is reported, and does not cost tasks the memo.
		time.Sleep(time.Minute)
		failure = errors.New("discovery failed")
		if _, err := list(live); !errors.Is(err, failure) {
			t.Fatalf("live failure = %v, want %v", err, failure)
		}
		expect("task startup after a failed live request", task, "new", 3)
	})
}
