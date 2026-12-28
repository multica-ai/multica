package main

import (
	"net/http"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/realtime"
)

func middlewareName(mw func(http.Handler) http.Handler) string {
	return runtime.FuncForPC(reflect.ValueOf(mw).Pointer()).Name()
}

// TestAPIRateLimitCoversRESTRoutes holds that every route behind the regular
// Auth middleware passes the API rate limiter (MUL-11336), so a route added
// to the REST group or the plugin bridge is limited without extra
// configuration.
func TestAPIRateLimitCoversRESTRoutes(t *testing.T) {
	router := NewRouter(nil, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil)

	checked := 0
	err := chi.Walk(router.(chi.Routes), func(method, route string, _ http.Handler, mws ...func(http.Handler) http.Handler) error {
		var authAt, limitAt, failuresAt = -1, -1, -1
		for i, mw := range mws {
			name := middlewareName(mw)
			switch {
			// Inlining changes the package prefix and numeric closure suffix.
			// Match the Auth function boundary instead of a compiler-specific name.
			case strings.Contains(name, ".Auth."):
				authAt = i
			case strings.HasSuffix(name, "(*APIRateLimiter).Middleware-fm"):
				limitAt = i
			case strings.HasSuffix(name, "(*APIRateLimiter).AuthFailures-fm"):
				failuresAt = i
			}
		}
		if authAt < 0 {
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

func TestAPIRateLimitConfigFromEnvDefaultsAndOverrides(t *testing.T) {
	t.Setenv("RATE_LIMIT_API_ACTION", "")
	t.Setenv("RATE_LIMIT_API_PAT_UNIT_BYTES", "")
	t.Setenv("RATE_LIMIT_API_PAT_HEAVY_COMMENTS_ACTION", "")
	t.Setenv("RATE_LIMIT_API_PAT_HEAVY_COMMENTS_PER_HOUR", "")
	t.Setenv("RATE_LIMIT_API_PAT_HEAVY_COMMENTS_BURST", "")

	cfg := apiRateLimitConfigFromEnv(nil)
	if cfg.Action != entitlement.ActionEnforce {
		t.Fatalf("default Action = %q, want enforce", cfg.Action)
	}
	if cfg.PATUnitBytes != middleware.DefaultPATUnitBytes {
		t.Fatalf("default PATUnitBytes = %d, want %d", cfg.PATUnitBytes, middleware.DefaultPATUnitBytes)
	}
	if cfg.PATHeavyCommentsBurst != middleware.DefaultPATHeavyCommentsBurst {
		t.Fatalf("default PATHeavyCommentsBurst = %d, want %d", cfg.PATHeavyCommentsBurst, middleware.DefaultPATHeavyCommentsBurst)
	}
	if cfg.PATHeavyCommentsAction != "" {
		t.Fatalf("default PATHeavyCommentsAction = %q, want empty (inherits Action)", cfg.PATHeavyCommentsAction)
	}

	t.Setenv("RATE_LIMIT_API_PAT_UNIT_BYTES", "0")
	t.Setenv("RATE_LIMIT_API_PAT_HEAVY_COMMENTS_ACTION", "observe")
	t.Setenv("RATE_LIMIT_API_PAT_HEAVY_COMMENTS_PER_HOUR", "45")
	t.Setenv("RATE_LIMIT_API_PAT_HEAVY_COMMENTS_BURST", "8")

	overridden := apiRateLimitConfigFromEnv(nil)
	if overridden.PATUnitBytes != 0 {
		t.Fatalf("overridden PATUnitBytes = %d, want 0", overridden.PATUnitBytes)
	}
	if overridden.PATHeavyCommentsAction != entitlement.ActionObserve {
		t.Fatalf("overridden PATHeavyCommentsAction = %q, want observe", overridden.PATHeavyCommentsAction)
	}
	if overridden.PATHeavyCommentsPerHour != 45 || overridden.PATHeavyCommentsBurst != 8 {
		t.Fatalf("overridden heavy comments = (%d, %d), want (45, 8)",
			overridden.PATHeavyCommentsPerHour, overridden.PATHeavyCommentsBurst)
	}

	// Docker Compose passes unset env vars as empty strings (""): when PAT rate
	// limiting is active (self-hosted PATPerHour > 0 or Cloud connected), empty
	// string must still enable the 30/hour default, whereas explicit "0" disables it.
	t.Setenv("RATE_LIMIT_API_ACTION", "enforce")
	t.Setenv("RATE_LIMIT_API_PAT_PER_HOUR", "2500")
	t.Setenv("RATE_LIMIT_API_PAT_HEAVY_COMMENTS_PER_HOUR", "")
	t.Setenv("RATE_LIMIT_API_PAT_HEAVY_COMMENTS_ACTION", "")
	composeCfg := effectiveAPIRateLimitConfig(apiRateLimitConfigFromEnv(nil), false)
	if composeCfg.PATHeavyCommentsPerHour != middleware.DefaultPATHeavyCommentsPerHour {
		t.Fatalf("empty env with PATPerHour>0: PATHeavyCommentsPerHour = %d, want %d",
			composeCfg.PATHeavyCommentsPerHour, middleware.DefaultPATHeavyCommentsPerHour)
	}

	t.Setenv("RATE_LIMIT_API_PAT_PER_HOUR", "0")
	cloudCfg := effectiveAPIRateLimitConfig(apiRateLimitConfigFromEnv(nil), true)
	if cloudCfg.PATHeavyCommentsPerHour != middleware.DefaultPATHeavyCommentsPerHour {
		t.Fatalf("empty env with Cloud enabled: PATHeavyCommentsPerHour = %d, want %d",
			cloudCfg.PATHeavyCommentsPerHour, middleware.DefaultPATHeavyCommentsPerHour)
	}

	t.Setenv("RATE_LIMIT_API_PAT_HEAVY_COMMENTS_PER_HOUR", "0")
	disabledCfg := effectiveAPIRateLimitConfig(apiRateLimitConfigFromEnv(nil), true)
	if disabledCfg.PATHeavyCommentsPerHour != 0 {
		t.Fatalf("explicit 0 env: PATHeavyCommentsPerHour = %d, want 0", disabledCfg.PATHeavyCommentsPerHour)
	}
}
