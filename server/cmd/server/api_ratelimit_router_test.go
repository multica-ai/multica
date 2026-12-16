package main

import (
	"net/http"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/realtime"
)

func middlewareName(mw func(http.Handler) http.Handler) string {
	return runtime.FuncForPC(reflect.ValueOf(mw).Pointer()).Name()
}

// TestAPIRateLimitCoversRESTRoutes holds that every route behind the regular
// Auth middleware passes the API rate limiter (MUL-11336), so a route added
// to the REST group is limited without extra configuration. The plugin
// bridge is the one other Auth group: a host-page relay, not a public API.
func TestAPIRateLimitCoversRESTRoutes(t *testing.T) {
	router := NewRouter(nil, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil)

	checked := 0
	err := chi.Walk(router.(chi.Routes), func(method, route string, _ http.Handler, mws ...func(http.Handler) http.Handler) error {
		var authAt, limitAt, failuresAt = -1, -1, -1
		for i, mw := range mws {
			name := middlewareName(mw)
			switch {
			case strings.HasSuffix(name, "/middleware.Auth.1"), strings.HasSuffix(name, "/middleware.Auth.func1"):
				authAt = i
			case strings.HasSuffix(name, "(*APIRateLimiter).Middleware-fm"):
				limitAt = i
			case strings.HasSuffix(name, "(*APIRateLimiter).AuthFailures-fm"):
				failuresAt = i
			}
		}
		if authAt < 0 || strings.HasPrefix(route, pluginBridgePrefix) {
			return nil
		}
		checked++
		if limitAt != authAt+1 || failuresAt != authAt-1 {
			t.Errorf("%s %s: Auth at %d, AuthFailures at %d, rate limit at %d; want the limiter around Auth", method, route, authAt, failuresAt, limitAt)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk: %v", err)
	}
	if checked < 200 {
		t.Fatalf("checked %d routes behind Auth, want the whole REST group", checked)
	}
}
