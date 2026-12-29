package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/realtime"
)

func TestUsagePricesRouteRequiresAuthAndNotWorkspace(t *testing.T) {
	router := NewRouter(nil, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil)

	// Unauthenticated POST must be rejected with 401 before reaching the handler.
	req := httptest.NewRequest(http.MethodPost, "/api/usage/prices", strings.NewReader(`{"models":[]}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated POST /api/usage/prices status = %d, want 401", rec.Code)
	}

	// Verify route registration and middleware stack: behind Auth + APIRateLimiter,
	// and outside WorkspaceContext (user-scoped endpoint).
	found := false
	err := chi.Walk(router.(chi.Routes), func(method, route string, _ http.Handler, mws ...func(http.Handler) http.Handler) error {
		if method != http.MethodPost || route != "/api/usage/prices" {
			return nil
		}
		found = true
		var hasAuth, hasRateLimit, hasWorkspace bool
		for _, mw := range mws {
			name := middlewareName(mw)
			if strings.Contains(name, ".Auth.") {
				hasAuth = true
			}
			if strings.HasSuffix(name, "(*APIRateLimiter).Middleware-fm") {
				hasRateLimit = true
			}
			if strings.Contains(name, "WorkspaceContext") {
				hasWorkspace = true
			}
		}
		if !hasAuth {
			t.Errorf("POST /api/usage/prices missing Auth middleware")
		}
		if !hasRateLimit {
			t.Errorf("POST /api/usage/prices missing APIRateLimiter middleware")
		}
		if hasWorkspace {
			t.Errorf("POST /api/usage/prices unexpectedly wrapped in WorkspaceContext")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	if !found {
		t.Fatal("POST /api/usage/prices route not registered")
	}
}
