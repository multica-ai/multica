package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/realtime"
	dbfx "github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/featureflag"
)

// A task token is bound to one workspace. Even when the runtime owner owns a
// second workspace (and started the run themselves on their own runtime and
// agent), every /api/runtimes/{runtimeId}/* route must reject requests that
// target a runtime in another workspace with 404.
func TestTaskTokenCannotAccessRuntimesInOtherWorkspace(t *testing.T) {
	db := dbfx.New(testPool, testWorkspaceID, testUserID)
	wsA := db.Workspace(t, "Runtime Scope A", "runtime-scope-a-"+uuid.NewString())
	wsB := db.Workspace(t, "Runtime Scope B", "runtime-scope-b-"+uuid.NewString())
	db.Member(t, wsA, db.UserID, "owner")
	db.Member(t, wsB, db.UserID, "owner")

	db.WorkspaceID = wsA
	runtimeA := db.Runtime(t, "Runtime A", dbfx.Cols{
		"workspace_id": wsA,
		"owner_id":     db.UserID,
		"runtime_mode": "local",
		"daemon_id":    uuid.NewString(),
		"visibility":   "private",
		"custom_name":  "Original A",
	})
	agentA := db.Agent(t, "Owner Agent A", runtimeA, dbfx.Cols{
		"workspace_id": wsA,
		"owner_id":     db.UserID,
		"runtime_mode": "local",
	})
	taskA := db.Task(t, agentA, dbfx.Cols{
		"runtime_id":          runtimeA,
		"status":              "running",
		"originator_user_id":  db.UserID,
		"accountable_user_id": db.UserID,
	})
	tokenA := mintInboxTaskToken(t, db, taskA, agentA)

	runtimeB := db.Runtime(t, "Runtime B", dbfx.Cols{
		"workspace_id": wsB,
		"owner_id":     db.UserID,
		"visibility":   "private",
		"custom_name":  "Original B",
	})

	humanPAT := "mul_runtime_scope_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	db.Insert(t, "personal_access_token", dbfx.Cols{
		"user_id":      db.UserID,
		"name":         "runtime-scope-test",
		"token_hash":   auth.HashToken(humanPAT),
		"token_prefix": humanPAT[:12],
	})

	flags := featureflag.NewStaticProvider()
	router, _ := NewRouterWithOptions(testPool, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil,
		RouterOptions{FeatureFlags: featureflag.NewService(flags)})

	call := func(token, workspaceHeader, method, path string, body any) *httptest.ResponseRecorder {
		var reader *bytes.Reader
		if body == nil {
			reader = bytes.NewReader(nil)
		} else {
			raw, err := json.Marshal(body)
			if err != nil {
				t.Fatalf("marshal body: %v", err)
			}
			reader = bytes.NewReader(raw)
		}
		req := httptest.NewRequest(method, path, reader)
		req.Header.Set("Authorization", "Bearer "+token)
		if workspaceHeader != "" {
			req.Header.Set("X-Workspace-ID", workspaceHeader)
		}
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Walk every registered route under /api/runtimes/{runtimeId} so a newly
	// added sub-route cannot bypass workspace isolation.
	var runtimeRoutes []inboxRoute
	if err := chi.Walk(router, func(method, pattern string, _ http.Handler, _ ...func(http.Handler) http.Handler) error {
		if strings.HasPrefix(pattern, "/api/runtimes/{runtimeId}") {
			runtimeRoutes = append(runtimeRoutes, inboxRoute{method, pattern})
		}
		return nil
	}); err != nil {
		t.Fatalf("walk router: %v", err)
	}
	if len(runtimeRoutes) < 15 {
		t.Fatalf("expected at least 15 /api/runtimes/{runtimeId} routes, found %d", len(runtimeRoutes))
	}

	restartID := strings.Repeat("a", 32)
	restartBody := map[string]any{"instance_id": strings.Repeat("b", 32)}
	routeBody := func(pattern string) any {
		switch pattern {
		case "/api/runtimes/{runtimeId}", "/api/runtimes/{runtimeId}/":
			return map[string]any{"custom_name": "Hijacked B", "visibility": "public"}
		case "/api/runtimes/{runtimeId}/update":
			return map[string]any{"target_version": "9.9.9"}
		case "/api/runtimes/{runtimeId}/restart":
			return restartBody
		case "/api/runtimes/{runtimeId}/local-skills/import":
			return map[string]any{"skill_key": "x"}
		case "/api/runtimes/{runtimeId}/unbind-agents-and-delete", "/api/runtimes/{runtimeId}/archive-agents-and-delete":
			return map[string]any{"expected_active_agent_ids": []string{}}
		case "/api/runtimes/{runtimeId}/revoke-workspace-access":
			return map[string]any{"expected_nonowner_agent_ids": []string{}, "expected_task_ids": []string{}}
		default:
			return map[string]any{}
		}
	}

	for _, wsHeader := range []string{"", wsA} {
		for _, rt := range runtimeRoutes {
			path := strings.NewReplacer(
				"{runtimeId}", runtimeB,
				"{updateId}", uuid.NewString(),
				"{restartId}", restartID,
				"{requestId}", uuid.NewString(),
				"{tool}", "lark-cli",
			).Replace(rt.pattern)
			var body any
			if rt.method == http.MethodPost || rt.method == http.MethodPatch {
				body = routeBody(rt.pattern)
			}
			rec := call(tokenA, wsHeader, rt.method, path, body)
			if rec.Code != http.StatusNotFound {
				t.Errorf("task token (wsHeader=%q) %s %s: status %d, want 404: %s", wsHeader, rt.method, path, rec.Code, rec.Body)
			}
		}
	}

	// Confirm runtimeB was untouched by every refused write/delete attempt.
	var customName, visibility string
	if err := testPool.QueryRow(t.Context(), `SELECT custom_name, visibility FROM agent_runtime WHERE id = $1`, runtimeB).Scan(&customName, &visibility); err != nil {
		t.Fatalf("runtimeB disappeared after refused requests: %v", err)
	}
	if customName != "Original B" || visibility != "private" {
		t.Fatalf("runtimeB mutated: custom_name=%q visibility=%q", customName, visibility)
	}

	// Same-workspace task token controls still succeed.
	if rec := call(tokenA, wsA, http.MethodGet, "/api/runtimes/"+runtimeA+"/usage", nil); rec.Code != http.StatusOK {
		t.Fatalf("same-workspace task token GET usage: status %d, want 200: %s", rec.Code, rec.Body)
	}
	if rec := call(tokenA, wsA, http.MethodPatch, "/api/runtimes/"+runtimeA, map[string]any{"custom_name": "Renamed A"}); rec.Code != http.StatusOK {
		t.Fatalf("same-workspace task token PATCH: status %d, want 200: %s", rec.Code, rec.Body)
	}

	// Enable trials so a disabled feature cannot mask a missing human-only check.
	flags.Set(featureflags.MulticaV1, featureflag.Rule{Default: true})
	if rec := call(humanPAT, wsA, http.MethodGet, "/api/runtimes/trials", nil); rec.Code != http.StatusOK {
		t.Fatalf("owner GET trials: status %d, want 200: %s", rec.Code, rec.Body)
	}

	// Even the owner's own task cannot access trials or control a restart.
	restart := "/api/runtimes/" + runtimeA + "/restart"
	if rec := call(humanPAT, wsA, http.MethodGet, restart, nil); rec.Code != http.StatusOK {
		t.Fatalf("owner GET restart: status %d, want 200: %s", rec.Code, rec.Body)
	}
	for _, route := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, restart, nil},
		{http.MethodPost, restart, restartBody},
		{http.MethodPost, restart + "/" + restartID + "/cancel", nil},
		{http.MethodGet, "/api/runtimes/trials", nil},
		{http.MethodPost, "/api/runtimes/" + runtimeA + "/trial", nil},
	} {
		if rec := call(tokenA, wsA, route.method, route.path, route.body); rec.Code != http.StatusForbidden {
			t.Errorf("same-workspace task token %s %s: status %d, want 403: %s", route.method, route.path, rec.Code, rec.Body)
		}
	}

	// Human PAT controls: allowed in workspace B, rejected when scoped to workspace A.
	if rec := call(humanPAT, wsB, http.MethodGet, "/api/runtimes/"+runtimeB+"/usage", nil); rec.Code != http.StatusOK {
		t.Fatalf("human PAT in wsB GET usage: status %d, want 200: %s", rec.Code, rec.Body)
	}
	if rec := call(humanPAT, wsA, http.MethodGet, "/api/runtimes/"+runtimeB+"/usage", nil); rec.Code != http.StatusNotFound {
		t.Fatalf("human PAT in wsA GET runtimeB usage: status %d, want 404: %s", rec.Code, rec.Body)
	}
	if rec := call(humanPAT, wsA, http.MethodPatch, "/api/runtimes/"+runtimeB, map[string]any{"custom_name": "Wrong WS"}); rec.Code != http.StatusNotFound {
		t.Fatalf("human PAT in wsA PATCH runtimeB: status %d, want 404: %s", rec.Code, rec.Body)
	}
}
