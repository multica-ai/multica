package handler

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestUserRuntimePreferenceLifecycleValidationAndAgentResolution(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	// Create an isolated workspace + user so workspace-owned default runtime
	// selection is deterministic regardless of other tests' seeded runtimes.
	wsID := dbfx.Workspace(t, "Pref Test WS", "pref-ws-"+uuid.NewString()[:8])
	userID := dbfx.User(t, "Pref User", "pref-user-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Exec(t, `INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`, wsID, userID)
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM user_runtime_preference WHERE workspace_id = $1`, wsID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM agent_user_runtime_config WHERE user_id = $1`, userID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM agent WHERE workspace_id = $1`, wsID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM agent_runtime WHERE workspace_id = $1`, wsID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM member WHERE workspace_id = $1`, wsID)
	})

	reqAs := func(method, path string, body any) *http.Request {
		r := newRequestAs(userID, method, path, body)
		r.Header.Set("X-Workspace-ID", wsID)
		return r
	}

	// 1. User with no runtimes gets no_user_runtime and editable=false.
	var emptyPref UserRuntimePreferenceResponse
	testutil.Call(t, testHandler.GetUserRuntimePreference, reqAs(http.MethodGet, "/api/runtime-preferences", nil)).
		Want(http.StatusOK).
		JSON(&emptyPref)
	if emptyPref.RuntimeID != nil || emptyPref.Editable || emptyPref.Persisted || emptyPref.ResolutionStatus != service.RuntimeConfigResolutionNoUserRuntime {
		t.Fatalf("empty pref mismatch: %+v", emptyPref)
	}

	// Add user runtimes: Codex (most recently seen -> default) and Cursor.
	cursorRT := dbfx.Runtime(t, "Pref Cursor", testutil.Cols{
		"workspace_id": wsID,
		"owner_id":     userID,
		"provider":     "cursor",
		"runtime_mode": "local",
		"status":       "online",
		"last_seen_at": time.Now().Add(-time.Minute),
	})
	codexRT := dbfx.Runtime(t, "Pref Codex", testutil.Cols{
		"workspace_id": wsID,
		"owner_id":     userID,
		"provider":     "codex",
		"runtime_mode": "local",
		"status":       "online",
		"last_seen_at": time.Now(),
	})
	qoderRT := dbfx.Runtime(t, "Pref Qoder", testutil.Cols{
		"workspace_id": wsID,
		"owner_id":     userID,
		"provider":     "qoder_cloud",
		"runtime_mode": "cloud",
		"status":       "online",
	})
	otherUser := dbfx.User(t, "Other Pref User", "other-pref-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Exec(t, `INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'member')`, wsID, otherUser)
	otherLocalRT := dbfx.Runtime(t, "Other Local", testutil.Cols{
		"workspace_id": wsID,
		"owner_id":     otherUser,
		"provider":     "claude",
		"runtime_mode": "local",
		"status":       "online",
		"visibility":   "public",
	})

	// 2. GET with no saved row defaults to first available non-qoder runtime (codexRT) and default model "".
	var defaultPref UserRuntimePreferenceResponse
	testutil.Call(t, testHandler.GetUserRuntimePreference, reqAs(http.MethodGet, "/api/runtime-preferences", nil)).
		Want(http.StatusOK).
		JSON(&defaultPref)
	if defaultPref.RuntimeID == nil || *defaultPref.RuntimeID != codexRT || defaultPref.Persisted || !defaultPref.Editable || defaultPref.MaxConcurrentTasks != 0 || defaultPref.PrioritizeOverRecommended {
		t.Fatalf("default pref mismatch: %+v", defaultPref)
	}

	// 3. Reject qoder_cloud, unowned public local runtime, invalid thinking/service_tier/concurrency.
	testutil.Call(t, testHandler.UpdateUserRuntimePreference, reqAs(http.MethodPut, "/api/runtime-preferences", map[string]any{
		"runtime_id": qoderRT,
	})).Want(http.StatusBadRequest)
	testutil.Call(t, testHandler.UpdateUserRuntimePreference, reqAs(http.MethodPut, "/api/runtime-preferences", map[string]any{
		"runtime_id": otherLocalRT,
	})).Want(http.StatusForbidden)
	testutil.Call(t, testHandler.UpdateUserRuntimePreference, reqAs(http.MethodPut, "/api/runtime-preferences", map[string]any{
		"max_concurrent_tasks": 51,
	})).Want(http.StatusBadRequest)
	testutil.Call(t, testHandler.UpdateUserRuntimePreference, reqAs(http.MethodPut, "/api/runtime-preferences", map[string]any{
		"runtime_id":     cursorRT,
		"thinking_level": "invalid-level",
	})).Want(http.StatusBadRequest)
	testutil.Call(t, testHandler.UpdateUserRuntimePreference, reqAs(http.MethodPut, "/api/runtime-preferences", map[string]any{
		"runtime_id":   cursorRT,
		"service_tier": "priority",
	})).Want(http.StatusBadRequest)
	testutil.Call(t, testHandler.UpdateUserRuntimePreference, reqAs(http.MethodPut, "/api/runtime-preferences", map[string]any{
		"runtime_id":     codexRT,
		"thinking_level": "invalid level",
	})).Want(http.StatusBadRequest)
	testutil.Call(t, testHandler.UpdateUserRuntimePreference, reqAs(http.MethodPut, "/api/runtime-preferences", map[string]any{
		"runtime_id":   codexRT,
		"service_tier": "invalid tier",
	})).Want(http.StatusBadRequest)
	testutil.Call(t, testHandler.ResetUserRuntimePreference, reqAs(http.MethodDelete, "/api/runtime-preferences", nil)).Want(http.StatusOK)

	// 4. Live-catalog 409 model refusal names the rejected model.
	cache := withModelListStores(t)
	if err := cache.Put(ctx, codexRT, []ModelEntry{{ID: "gpt-5.4", Label: "GPT 5.4", Default: true}}, nil, true); err != nil {
		t.Fatalf("seed model catalog cache: %v", err)
	}
	refusal := testutil.Call(t, testHandler.UpdateUserRuntimePreference, reqAs(http.MethodPut, "/api/runtime-preferences", map[string]any{
		"runtime_id": codexRT,
		"model":      "missing-model",
	})).Want(http.StatusConflict).Map()
	if refusal["code"] != string(service.RuntimeConfigResolutionModelUnavailable) {
		t.Fatalf("refusal code = %v, want model_unavailable", refusal["code"])
	}
	if msg, _ := refusal["resolution_message"].(string); !strings.Contains(msg, "missing-model") {
		t.Fatalf("expected missing-model in resolution_message, got %q", msg)
	}

	// 5. Toggling priority or setting concurrency keeps runtime_id NULL in DB until model/runtime is explicitly picked.
	var toggled UserRuntimePreferenceResponse
	testutil.Call(t, testHandler.UpdateUserRuntimePreference, reqAs(http.MethodPut, "/api/runtime-preferences", map[string]any{
		"prioritize_over_recommended": true,
		"max_concurrent_tasks":        4,
	})).Want(http.StatusOK).JSON(&toggled)
	if !toggled.Persisted || !toggled.PrioritizeOverRecommended || toggled.MaxConcurrentTasks != 4 || toggled.RuntimeID == nil || *toggled.RuntimeID != codexRT {
		t.Fatalf("toggled pref mismatch: %+v", toggled)
	}
	var dbRuntimeID *string
	if err := testPool.QueryRow(ctx, `SELECT runtime_id::text FROM user_runtime_preference WHERE workspace_id = $1 AND user_id = $2`, wsID, userID).Scan(&dbRuntimeID); err != nil {
		t.Fatalf("query db runtime_id: %v", err)
	}
	if dbRuntimeID != nil {
		t.Fatalf("expected NULL runtime_id in DB when only toggle/concurrency changed, got %q", *dbRuntimeID)
	}

	// 6. Setting a model without runtime_id pins runtime_id to default runtime (codexRT), and partial PUT merges fields.
	var pinned UserRuntimePreferenceResponse
	testutil.Call(t, testHandler.UpdateUserRuntimePreference, reqAs(http.MethodPut, "/api/runtime-preferences", map[string]any{
		"model":          "gpt-5.4",
		"thinking_level": "high",
		"service_tier":   "priority",
	})).Want(http.StatusOK).JSON(&pinned)
	if pinned.RuntimeID == nil || *pinned.RuntimeID != codexRT || pinned.Model != "gpt-5.4" || pinned.ThinkingLevel != "high" || pinned.ServiceTier != "priority" || pinned.MaxConcurrentTasks != 4 || !pinned.PrioritizeOverRecommended {
		t.Fatalf("pinned pref mismatch: %+v", pinned)
	}

	// 7. Verify interaction with GET /api/agents/{id}/runtime-config/current when prioritize_over_recommended is ON vs OFF.
	smartAgent := dbfx.Agent(t, "Pref Smart Agent", "", testutil.Cols{
		"workspace_id":    wsID,
		"owner_id":        userID,
		"share_runtime":   false,
		"recommended_cli": "cursor",
		"model":           "composer-2.5",
	})
	var summary AgentRuntimeConfigSummary
	testutil.Call(t, testHandler.GetAgentRuntimeCurrentConfig, withURLParam(reqAs(http.MethodGet, "/api/agents/"+smartAgent+"/runtime-config/current", nil), "id", smartAgent)).
		Want(http.StatusOK).
		JSON(&summary)
	if summary.Current.Source != service.RuntimeConfigSourceUserPreference || summary.Current.RuntimeID == nil || *summary.Current.RuntimeID != codexRT || summary.Current.Model != "gpt-5.4" {
		t.Fatalf("agent summary with pref ON mismatch: %+v", summary.Current)
	}

	// Turn priority switch OFF -> recommended_match (cursorRT) wins while preference fields stay saved.
	testutil.Call(t, testHandler.UpdateUserRuntimePreference, reqAs(http.MethodPut, "/api/runtime-preferences", map[string]any{
		"prioritize_over_recommended": false,
	})).Want(http.StatusOK)
	testutil.Call(t, testHandler.GetAgentRuntimeCurrentConfig, withURLParam(reqAs(http.MethodGet, "/api/agents/"+smartAgent+"/runtime-config/current", nil), "id", smartAgent)).
		Want(http.StatusOK).
		JSON(&summary)
	if summary.Current.Source != service.RuntimeConfigSourceRecommendedMatch || summary.Current.RuntimeID == nil || *summary.Current.RuntimeID != cursorRT || summary.Current.Model != "composer-2.5" {
		t.Fatalf("agent summary with pref OFF mismatch: %+v", summary.Current)
	}

	// 8. Different runtime switch resets provider-native model/thinking/service_tier.
	var switchedLocal UserRuntimePreferenceResponse
	testutil.Call(t, testHandler.UpdateUserRuntimePreference, reqAs(http.MethodPut, "/api/runtime-preferences", map[string]any{
		"runtime_id": cursorRT,
	})).Want(http.StatusOK).JSON(&switchedLocal)
	if switchedLocal.RuntimeID == nil || *switchedLocal.RuntimeID != cursorRT || switchedLocal.Model != "" || switchedLocal.ThinkingLevel != "" || switchedLocal.ServiceTier != "" || switchedLocal.MaxConcurrentTasks != 4 {
		t.Fatalf("runtime switch mismatch: %+v", switchedLocal)
	}

	// 9. Reset deletes persisted preference row and returns default state.
	var afterReset UserRuntimePreferenceResponse
	testutil.Call(t, testHandler.ResetUserRuntimePreference, reqAs(http.MethodDelete, "/api/runtime-preferences", nil)).
		Want(http.StatusOK).
		JSON(&afterReset)
	if afterReset.Persisted || afterReset.RuntimeID == nil || *afterReset.RuntimeID != codexRT || afterReset.MaxConcurrentTasks != 0 || afterReset.PrioritizeOverRecommended {
		t.Fatalf("after reset mismatch: %+v", afterReset)
	}
}

func TestUserRuntimePreferenceConcurrentPartialUpdatesPreserveBothFields(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}

	wsID := dbfx.Workspace(t, "Pref Race WS", "pref-race-"+uuid.NewString()[:8])
	userID := dbfx.User(t, "Pref Race User", "pref-race-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Exec(t, `INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`, wsID, userID)
	dbfx.Runtime(t, "Pref Race Codex", testutil.Cols{
		"workspace_id": wsID,
		"owner_id":     userID,
		"provider":     "codex",
		"runtime_mode": "local",
		"status":       "online",
		"last_seen_at": time.Now(),
	})
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM user_runtime_preference WHERE workspace_id = $1`, wsID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM agent_runtime WHERE workspace_id = $1`, wsID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM member WHERE workspace_id = $1`, wsID)
	})

	reqAs := func(method, path string, body any) *http.Request {
		r := newRequestAs(userID, method, path, body)
		r.Header.Set("X-Workspace-ID", wsID)
		return r
	}

	// Case 1: Concurrent partial updates on an existing row (25 rounds).
	for round := range 25 {
		var seeded UserRuntimePreferenceResponse
		testutil.Call(t, testHandler.UpdateUserRuntimePreference, reqAs(http.MethodPut, "/api/runtime-preferences", map[string]any{
			"max_concurrent_tasks":        2,
			"prioritize_over_recommended": false,
		})).Want(http.StatusOK).JSON(&seeded)

		var (
			wg    sync.WaitGroup
			start = make(chan struct{})
			respA UserRuntimePreferenceResponse
			respB UserRuntimePreferenceResponse
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			testutil.Call(t, testHandler.UpdateUserRuntimePreference, reqAs(http.MethodPut, "/api/runtime-preferences", map[string]any{
				"max_concurrent_tasks": 7,
			})).Want(http.StatusOK).JSON(&respA)
		}()
		go func() {
			defer wg.Done()
			<-start
			testutil.Call(t, testHandler.UpdateUserRuntimePreference, reqAs(http.MethodPut, "/api/runtime-preferences", map[string]any{
				"prioritize_over_recommended": true,
			})).Want(http.StatusOK).JSON(&respB)
		}()
		close(start)
		wg.Wait()

		var got UserRuntimePreferenceResponse
		testutil.Call(t, testHandler.GetUserRuntimePreference, reqAs(http.MethodGet, "/api/runtime-preferences", nil)).
			Want(http.StatusOK).JSON(&got)
		if got.MaxConcurrentTasks != 7 || !got.PrioritizeOverRecommended {
			t.Fatalf("round %d lost concurrent field update: respA=(%d,%v) respB=(%d,%v) got=(%d,%v)",
				round,
				respA.MaxConcurrentTasks, respA.PrioritizeOverRecommended,
				respB.MaxConcurrentTasks, respB.PrioritizeOverRecommended,
				got.MaxConcurrentTasks, got.PrioritizeOverRecommended,
			)
		}
		if (respA.MaxConcurrentTasks != 7 || !respA.PrioritizeOverRecommended) &&
			(respB.MaxConcurrentTasks != 7 || !respB.PrioritizeOverRecommended) {
			t.Fatalf("round %d expected second finisher to return merged (7,true), got respA=(%d,%v) respB=(%d,%v)",
				round, respA.MaxConcurrentTasks, respA.PrioritizeOverRecommended, respB.MaxConcurrentTasks, respB.PrioritizeOverRecommended,
			)
		}
	}

	// Case 2: Concurrent partial updates racing from NO persisted row (10 rounds).
	for round := range 10 {
		testutil.Call(t, testHandler.ResetUserRuntimePreference, reqAs(http.MethodDelete, "/api/runtime-preferences", nil)).
			Want(http.StatusOK)

		var (
			wg    sync.WaitGroup
			start = make(chan struct{})
		)
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-start
			testutil.Call(t, testHandler.UpdateUserRuntimePreference, reqAs(http.MethodPut, "/api/runtime-preferences", map[string]any{
				"max_concurrent_tasks": 7,
			})).Want(http.StatusOK)
		}()
		go func() {
			defer wg.Done()
			<-start
			testutil.Call(t, testHandler.UpdateUserRuntimePreference, reqAs(http.MethodPut, "/api/runtime-preferences", map[string]any{
				"prioritize_over_recommended": true,
			})).Want(http.StatusOK)
		}()
		close(start)
		wg.Wait()

		var got UserRuntimePreferenceResponse
		testutil.Call(t, testHandler.GetUserRuntimePreference, reqAs(http.MethodGet, "/api/runtime-preferences", nil)).
			Want(http.StatusOK).JSON(&got)
		if !got.Persisted || got.MaxConcurrentTasks != 7 || !got.PrioritizeOverRecommended {
			t.Fatalf("empty-row round %d lost field: got=%+v", round, got)
		}
	}

	// Case 3: 3-way concurrent partial updates across model, concurrency, and priority toggle.
	testutil.Call(t, testHandler.ResetUserRuntimePreference, reqAs(http.MethodDelete, "/api/runtime-preferences", nil)).
		Want(http.StatusOK)
	var (
		wg3    sync.WaitGroup
		start3 = make(chan struct{})
	)
	wg3.Add(3)
	go func() {
		defer wg3.Done()
		<-start3
		testutil.Call(t, testHandler.UpdateUserRuntimePreference, reqAs(http.MethodPut, "/api/runtime-preferences", map[string]any{
			"model": "gpt-5.4",
		})).Want(http.StatusOK)
	}()
	go func() {
		defer wg3.Done()
		<-start3
		testutil.Call(t, testHandler.UpdateUserRuntimePreference, reqAs(http.MethodPut, "/api/runtime-preferences", map[string]any{
			"max_concurrent_tasks": 5,
		})).Want(http.StatusOK)
	}()
	go func() {
		defer wg3.Done()
		<-start3
		testutil.Call(t, testHandler.UpdateUserRuntimePreference, reqAs(http.MethodPut, "/api/runtime-preferences", map[string]any{
			"prioritize_over_recommended": true,
		})).Want(http.StatusOK)
	}()
	close(start3)
	wg3.Wait()

	var finalPref UserRuntimePreferenceResponse
	testutil.Call(t, testHandler.GetUserRuntimePreference, reqAs(http.MethodGet, "/api/runtime-preferences", nil)).
		Want(http.StatusOK).JSON(&finalPref)
	if !finalPref.Persisted || finalPref.Model != "gpt-5.4" || finalPref.MaxConcurrentTasks != 5 || !finalPref.PrioritizeOverRecommended {
		t.Fatalf("3-way concurrent partial update lost fields: %+v", finalPref)
	}
}
