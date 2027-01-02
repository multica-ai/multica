package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
)

// reportModelList drives the real ReportModelListResult endpoint as a daemon
// would, including chi URL params and daemon auth, and returns the response
// recorder. Going through the handler (rather than decoding into a struct the
// test declares itself) is what makes these tests catch a wrong JSON tag or a
// mis-wired cache branch in production code.
func reportModelList(t *testing.T, requestID string, body map[string]any) *httptest.ResponseRecorder {
	t.Helper()
	req := newOwnerDaemonRequest(
		http.MethodPost,
		"/api/daemon/runtimes/"+testRuntimeID+"/models/"+requestID+"/result",
		body,
	)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("runtimeId", testRuntimeID)
	rctx.URLParams.Add("requestId", requestID)
	req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))

	w := httptest.NewRecorder()
	testHandler.ReportModelListResult(w, req)
	return w
}

// withModelListStores swaps in fresh model-list stores for one test and
// restores the originals afterwards, so cases cannot leak state into each other
// or into the rest of the suite.
func withModelListStores(t *testing.T) ModelCatalogCache {
	t.Helper()
	origStore, origCache := testHandler.ModelListStore, testHandler.ModelCatalogCache
	cache := NewInMemoryModelCatalogCache()
	testHandler.ModelListStore = NewInMemoryModelListStore()
	testHandler.ModelCatalogCache = cache
	t.Cleanup(func() {
		testHandler.ModelListStore, testHandler.ModelCatalogCache = origStore, origCache
	})
	return cache
}

// TestReportModelListResult_FallbackDoesNotPoisonCache is the MUL-5549
// regression, driven end to end through the handler.
//
// A runtime discovers its real catalog, then hits a transient discovery failure
// and the daemon reports the static stand-in. Before the fix that stand-in was
// indistinguishable from a real catalog: non-empty and `supported`, so it was
// stored as last-known-good and served for the full 24h window — pinning one
// blip as the answer for a day. It must now leave the cached catalog untouched.
func TestReportModelListResult_FallbackDoesNotPoisonCache(t *testing.T) {
	ctx := context.Background()
	cache := withModelListStores(t)

	// 1. A real discovery lands and is cached.
	real, err := testHandler.ModelListStore.Create(ctx, testRuntimeID)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if w := reportModelList(t, real.ID, map[string]any{
		"status":    "completed",
		"supported": true,
		"models": []map[string]any{
			{"id": "hy3", "label": "Hy3", "default": true},
			{"id": "glm-5.2", "label": "GLM 5.2"},
		},
	}); w.Code != http.StatusOK {
		t.Fatalf("report real catalog: expected 200, got %d: %s", w.Code, w.Body.String())
	}

	snapshot, err := cache.Get(ctx, testRuntimeID)
	if err != nil || snapshot == nil {
		t.Fatalf("expected the real catalog to be cached: snapshot=%v err=%v", snapshot, err)
	}
	if len(snapshot.Models) != 2 || snapshot.Models[0].ID != "hy3" {
		t.Fatalf("unexpected cached catalog: %+v", snapshot.Models)
	}

	// 2. Discovery fails; the daemon reports the static stand-in.
	fallback, err := testHandler.ModelListStore.Create(ctx, testRuntimeID)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if w := reportModelList(t, fallback.ID, map[string]any{
		"status":    "completed",
		"supported": true,
		"fallback":  true,
		"models": []map[string]any{
			{"id": "claude-sonnet-4.6", "label": "Claude Sonnet 4.6", "default": true},
			{"id": "gpt-5.5", "label": "GPT 5.5"},
		},
	}); w.Code != http.StatusOK {
		t.Fatalf("report fallback: expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// The refresh that asked for THIS request gets the real catalog back,
	// labelled with its capture time, instead of the stand-in (#11975)...
	cachedAt := snapshot.StoredAt
	stored, err := testHandler.ModelListStore.Get(ctx, fallback.ID)
	if err != nil || stored == nil {
		t.Fatalf("expected the fallback report to be stored: %v %v", stored, err)
	}
	if stored.Status != ModelListCompleted || len(stored.Models) != 2 || stored.Models[0].ID != "hy3" {
		t.Errorf("a fallback report must answer with the cached catalog, got %s %+v", stored.Status, stored.Models)
	}
	if !stored.Cached || stored.CachedAt == nil || !stored.CachedAt.Equal(cachedAt) {
		t.Errorf("the substituted catalog must carry its cache time: cached=%v cached_at=%v want %v", stored.Cached, stored.CachedAt, cachedAt)
	}

	// ...and the stand-in must not have replaced, evicted or refreshed it.
	snapshot, err = cache.Get(ctx, testRuntimeID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if snapshot == nil {
		t.Fatal("a fallback report must not evict the last known good catalog")
	}
	if len(snapshot.Models) != 2 || snapshot.Models[0].ID != "hy3" {
		t.Errorf("cached catalog was overwritten by the stand-in: %+v", snapshot.Models)
	}
	if !snapshot.StoredAt.Equal(cachedAt) {
		t.Errorf("a fallback report must not extend the cached catalog's lifetime: stored_at %v, want %v", snapshot.StoredAt, cachedAt)
	}
}

// TestReportModelListResult_FallbackWithoutCacheReturnsReportedModels covers
// the first refresh on a runtime: with no complete catalog to fall back on, the
// incomplete list is still better than nothing, so the picker gets it as-is.
func TestReportModelListResult_FallbackWithoutCacheReturnsReportedModels(t *testing.T) {
	ctx := context.Background()
	cache := withModelListStores(t)

	request, err := testHandler.ModelListStore.Create(ctx, testRuntimeID)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if w := reportModelList(t, request.ID, map[string]any{
		"status":    "completed",
		"supported": true,
		"fallback":  true,
		"models":    []map[string]any{{"id": "p/m", "label": "p/m"}},
	}); w.Code != http.StatusOK {
		t.Fatalf("report fallback: expected 200, got %d: %s", w.Code, w.Body.String())
	}

	stored, err := testHandler.ModelListStore.Get(ctx, request.ID)
	if err != nil || stored == nil {
		t.Fatalf("expected the fallback report to be stored: %v %v", stored, err)
	}
	if len(stored.Models) != 1 || stored.Models[0].ID != "p/m" || stored.Cached || stored.CachedAt != nil {
		t.Errorf("a cold-cache fallback must reach the picker unchanged: %+v", stored)
	}
	if snapshot, err := cache.Get(ctx, testRuntimeID); err != nil || snapshot != nil {
		t.Errorf("a fallback report must not seed the cache: %v %v", snapshot, err)
	}
}

// TestReportModelListResult_OmittedFallbackKeepsOldDaemonBehaviour pins
// backward compatibility: a daemon that predates the `fallback` field omits it,
// which must decode to false so its reports still warm the cache exactly as
// they did before. Reported through the real handler so a renamed JSON tag
// would surface here.
func TestReportModelListResult_OmittedFallbackKeepsOldDaemonBehaviour(t *testing.T) {
	ctx := context.Background()
	cache := withModelListStores(t)

	req, err := testHandler.ModelListStore.Create(ctx, testRuntimeID)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if w := reportModelList(t, req.ID, map[string]any{
		"status":    "completed",
		"supported": true,
		"models":    []map[string]any{{"id": "kimi-k3-1", "label": "Kimi K3 1"}},
	}); w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}

	snapshot, err := cache.Get(ctx, testRuntimeID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if snapshot == nil || len(snapshot.Models) != 1 || snapshot.Models[0].ID != "kimi-k3-1" {
		t.Fatalf("an older daemon's report must still be cached: %+v", snapshot)
	}
}

// TestReportModelListResult_EmptyCatalogStillDropsSnapshot guards the case the
// fallback flag must NOT swallow: an authoritative empty result really does say
// the runtime no longer advertises what we cached, so the snapshot goes.
func TestReportModelListResult_EmptyCatalogStillDropsSnapshot(t *testing.T) {
	ctx := context.Background()
	cache := withModelListStores(t)

	seeded, err := testHandler.ModelListStore.Create(ctx, testRuntimeID)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if w := reportModelList(t, seeded.ID, map[string]any{
		"status":    "completed",
		"supported": true,
		"models":    []map[string]any{{"id": "hy3", "label": "Hy3"}},
	}); w.Code != http.StatusOK {
		t.Fatalf("seed: expected 200, got %d: %s", w.Code, w.Body.String())
	}

	empty, err := testHandler.ModelListStore.Create(ctx, testRuntimeID)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if w := reportModelList(t, empty.ID, map[string]any{
		"status":    "completed",
		"supported": true,
		"models":    []map[string]any{},
	}); w.Code != http.StatusOK {
		t.Fatalf("empty report: expected 200, got %d: %s", w.Code, w.Body.String())
	}

	snapshot, err := cache.Get(ctx, testRuntimeID)
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if snapshot != nil {
		t.Errorf("an authoritative empty catalog must drop the snapshot, still have %+v", snapshot.Models)
	}
}

// TestModelCatalogCacheDecision pins the three-way branch ReportModelListResult
// takes on a completed report.
//
// The fallback row is the MUL-5549 regression. A static stand-in is non-empty
// and `supported`, so it used to be indistinguishable from a real catalog and
// got stored as last-known-good for the full 24h serve window. It must now be
// Keep: not stored, but also not allowed to evict a real catalog we already
// hold — a stand-in is no evidence about what the runtime supports.
func TestModelCatalogCacheDecision(t *testing.T) {
	for _, tc := range []struct {
		name      string
		models    []ModelEntry
		supported bool
		fallback  bool
		want      modelCatalogCacheAction
	}{
		{
			name:      "real non-empty catalog is stored",
			models:    sampleCatalog(),
			supported: true,
			want:      modelCatalogCacheStore,
		},
		{
			name:      "fallback catalog leaves the cache alone",
			models:    sampleCatalog(),
			supported: true,
			fallback:  true,
			want:      modelCatalogCacheKeep,
		},
		{
			name:      "authoritatively empty catalog drops the snapshot",
			models:    nil,
			supported: true,
			want:      modelCatalogCacheDrop,
		},
		{
			name:      "runtime that ignores model selection drops the snapshot",
			models:    sampleCatalog(),
			supported: false,
			want:      modelCatalogCacheDrop,
		},
		{
			name:      "an empty fallback still only keeps",
			models:    nil,
			supported: true,
			fallback:  true,
			want:      modelCatalogCacheKeep,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := modelCatalogCacheDecision(tc.models, tc.supported, tc.fallback)
			if got != tc.want {
				t.Errorf("modelCatalogCacheDecision = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestReportModelListResult_PartialHermesReportProvidesConfirmedEffort(t *testing.T) {
	ctx := context.Background()
	cache := withModelListStores(t)
	request, err := testHandler.ModelListStore.Create(ctx, testRuntimeID)
	if err != nil {
		t.Fatal(err)
	}
	w := reportModelList(t, request.ID, map[string]any{
		"status":                      "completed",
		"supported":                   true,
		"fallback":                    true,
		"effort_discovery_incomplete": true,
		"models": []ModelEntry{
			{
				ID: "confirmed", Label: "Confirmed", Default: true,
				Thinking: &ModelThinking{SupportedLevels: []ThinkingLevel{{Value: "high", Label: "High"}}},
			},
			{ID: "unprobed", Label: "Unprobed"},
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("report partial catalog: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	report, err := testHandler.ModelListStore.Get(ctx, request.ID)
	if err != nil || report == nil || len(report.Models) != 2 || report.Models[0].Thinking == nil {
		t.Fatalf("the picker must receive confirmed effort metadata: report=%+v err=%v", report, err)
	}
	if got := testHandler.acpThinkingDecision(ctx, "hermes", parseUUID(testRuntimeID), "confirmed", "high"); got != acpEffortPresent {
		t.Fatalf("save validation lost confirmed effort evidence: got %v, want %v", got, acpEffortPresent)
	}
	if got := testHandler.acpThinkingDecision(ctx, "hermes", parseUUID(testRuntimeID), "unprobed", "high"); got != acpEffortUnknown {
		t.Fatalf("unprobed model got decision %v, want unknown", got)
	}
	if got := testHandler.acpThinkingDecision(ctx, "hermes", parseUUID(testRuntimeID), "confirmed", "low"); got != acpEffortUnknown {
		t.Fatalf("unadvertised level got decision %v, want unknown", got)
	}
	if snapshot, err := cache.Get(ctx, testRuntimeID); err != nil || snapshot != nil {
		t.Fatalf("partial report must not populate the complete picker cache: got %v, err %v", snapshot, err)
	}

}

func TestReportModelListResult_AntigravityFailedHelpWithAndWithoutServerCache(t *testing.T) {
	ctx := context.Background()

	t.Run("cold fallback with server cache serves cached catalog labelled cached", func(t *testing.T) {
		cache := withModelListStores(t)
		seedReq, err := testHandler.ModelListStore.Create(ctx, testRuntimeID)
		if err != nil {
			t.Fatal(err)
		}
		if w := reportModelList(t, seedReq.ID, map[string]any{
			"status":    "completed",
			"supported": true,
			"models": []ModelEntry{{
				ID:       "gemini-4-neon",
				Label:    "Gemini 4 Neon",
				Thinking: &ModelThinking{SupportedLevels: []ThinkingLevel{{Value: "low", Label: "Low"}, {Value: "high", Label: "High"}}},
			}},
		}); w.Code != http.StatusOK {
			t.Fatalf("seed catalog: expected 200, got %d: %s", w.Code, w.Body.String())
		}
		seeded, err := cache.Get(ctx, testRuntimeID)
		if err != nil || seeded == nil {
			t.Fatalf("expected cached catalog, got %v err=%v", seeded, err)
		}

		// Cold daemon reports ungrouped models with fallback=true and
		// effort_discovery_incomplete=false.
		req, err := testHandler.ModelListStore.Create(ctx, testRuntimeID)
		if err != nil {
			t.Fatal(err)
		}
		if w := reportModelList(t, req.ID, map[string]any{
			"status":                      "completed",
			"supported":                   true,
			"fallback":                    true,
			"effort_discovery_incomplete": false,
			"models": []ModelEntry{
				{ID: "gemini-4-neon-low", Label: "Gemini 4 Neon (Low)"},
				{ID: "gemini-4-neon-high", Label: "Gemini 4 Neon (High)"},
			},
		}); w.Code != http.StatusOK {
			t.Fatalf("cold fallback: expected 200, got %d: %s", w.Code, w.Body.String())
		}

		stored, err := testHandler.ModelListStore.Get(ctx, req.ID)
		if err != nil || stored == nil {
			t.Fatalf("get request: %v %v", stored, err)
		}
		if stored.Status != ModelListCompleted || !stored.Cached || stored.CachedAt == nil || !stored.CachedAt.Equal(seeded.StoredAt) {
			t.Fatalf("expected cached catalog substitution, got status=%s cached=%v cached_at=%v want %v",
				stored.Status, stored.Cached, stored.CachedAt, seeded.StoredAt)
		}
		if len(stored.Models) != 1 || stored.Models[0].ID != "gemini-4-neon" || stored.Models[0].Thinking == nil {
			t.Fatalf("expected grouped cached catalog, got %+v", stored.Models)
		}
	})

	t.Run("cold fallback without server cache returns ungrouped list without caching", func(t *testing.T) {
		cache := withModelListStores(t)
		req, err := testHandler.ModelListStore.Create(ctx, testRuntimeID)
		if err != nil {
			t.Fatal(err)
		}
		if w := reportModelList(t, req.ID, map[string]any{
			"status":                      "completed",
			"supported":                   true,
			"fallback":                    true,
			"effort_discovery_incomplete": false,
			"models": []ModelEntry{
				{ID: "gemini-4-neon-low", Label: "Gemini 4 Neon (Low)"},
				{ID: "gemini-4-neon-high", Label: "Gemini 4 Neon (High)"},
			},
		}); w.Code != http.StatusOK {
			t.Fatalf("cold fallback: expected 200, got %d: %s", w.Code, w.Body.String())
		}
		stored, err := testHandler.ModelListStore.Get(ctx, req.ID)
		if err != nil || stored == nil {
			t.Fatalf("get request: %v %v", stored, err)
		}
		if stored.Status != ModelListCompleted || stored.Cached || len(stored.Models) != 2 {
			t.Fatalf("cold fallback without cache: got status=%s cached=%v models=%+v", stored.Status, stored.Cached, stored.Models)
		}
		if snap, err := cache.Get(ctx, testRuntimeID); err != nil || snap != nil {
			t.Fatalf("cold fallback must not seed server cache: snap=%v err=%v", snap, err)
		}
	})

	t.Run("warm failed refresh keeps server cache and reports failure with or without cache", func(t *testing.T) {
		for _, seedCache := range []bool{true, false} {
			cache := withModelListStores(t)
			if seedCache {
				seedReq, err := testHandler.ModelListStore.Create(ctx, testRuntimeID)
				if err != nil {
					t.Fatal(err)
				}
				if w := reportModelList(t, seedReq.ID, map[string]any{
					"status":    "completed",
					"supported": true,
					"models":    []ModelEntry{{ID: "gemini-4-neon", Label: "Gemini 4 Neon"}},
				}); w.Code != http.StatusOK {
					t.Fatalf("seed catalog: %d %s", w.Code, w.Body.String())
				}
			}

			req, err := testHandler.ModelListStore.Create(ctx, testRuntimeID)
			if err != nil {
				t.Fatal(err)
			}
			if w := reportModelList(t, req.ID, map[string]any{
				"status": "failed",
				"error":  "antigravity `--help` probe failed; keeping previous model catalog",
			}); w.Code != http.StatusOK {
				t.Fatalf("failed refresh (seedCache=%v): expected 200, got %d: %s", seedCache, w.Code, w.Body.String())
			}
			stored, err := testHandler.ModelListStore.Get(ctx, req.ID)
			if err != nil || stored == nil {
				t.Fatalf("get request: %v %v", stored, err)
			}
			if stored.Status != ModelListFailed || stored.Error == "" || len(stored.Models) != 0 {
				t.Fatalf("warm failed refresh (seedCache=%v) must fail cleanly: got %+v", seedCache, stored)
			}
			snap, err := cache.Get(ctx, testRuntimeID)
			if err != nil {
				t.Fatalf("cache get: %v", err)
			}
			if seedCache && (snap == nil || len(snap.Models) != 1 || snap.Models[0].ID != "gemini-4-neon") {
				t.Fatalf("warm failed refresh must preserve existing server cache, got %+v", snap)
			}
			if !seedCache && snap != nil {
				t.Fatalf("warm failed refresh without cache must keep cache empty, got %+v", snap)
			}
		}
	})
}
