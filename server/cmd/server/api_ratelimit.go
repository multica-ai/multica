package main

import (
	"log/slog"
	"net/netip"
	"os"
	"strings"

	"github.com/redis/go-redis/v9"

	"github.com/multica-ai/multica/server/internal/entitlement"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/middleware"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// apiRateLimitConfigFromEnv reads the deployment's API rate limits
// (MUL-11336). Every limit defaults to 0, unlimited, so a deployment limits
// nothing until it sets one. With Multica Cloud connected, PAT requests in a
// workspace follow the workspace's api_requests gate instead.
func apiRateLimitConfigFromEnv(trustedProxies []netip.Prefix) middleware.APIRateLimitConfig {
	action := entitlement.ActionEnforce
	if raw := strings.ToLower(strings.TrimSpace(os.Getenv("RATE_LIMIT_API_ACTION"))); raw != "" {
		switch entitlement.Action(raw) {
		case entitlement.ActionOff, entitlement.ActionObserve, entitlement.ActionEnforce:
			action = entitlement.Action(raw)
		default:
			slog.Warn("invalid env var, using default", "name", "RATE_LIMIT_API_ACTION", "value", raw, "default", action)
		}
	}
	return middleware.APIRateLimitConfig{
		Action:                 action,
		PATPerHour:             envNonNegativeInt("RATE_LIMIT_API_PAT_PER_HOUR", 0),
		SessionPerHour:         envNonNegativeInt("RATE_LIMIT_API_SESSION_PER_HOUR", 0),
		TaskPerHour:            envNonNegativeInt("RATE_LIMIT_API_TASK_PER_HOUR", 0),
		UnauthenticatedPerHour: envNonNegativeInt("RATE_LIMIT_API_UNAUTHENTICATED_PER_HOUR", 0),
		TrustedProxies:         trustedProxies,
	}
}

func newAPIRateLimiter(
	cfg middleware.APIRateLimitConfig,
	rdb redis.UniversalClient,
	queries *db.Queries,
	gates *entitlement.Client,
	metrics *obsmetrics.BusinessMetrics,
) *middleware.APIRateLimiter {
	deps := middleware.APIRateLimitDeps{Redis: rdb, Queries: queries}
	if gates.Enabled() {
		deps.Gates = gates
	}
	if metrics != nil {
		deps.Metrics = metrics
	}
	return middleware.NewAPIRateLimiter(cfg, deps)
}
