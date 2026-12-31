package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"
	"github.com/go-chi/cors"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"

	"github.com/multica-ai/multica/server/internal/agentsecret"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/attachmentpreview"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/cloudclient"
	"github.com/multica-ai/multica/server/internal/collab"
	"github.com/multica-ai/multica/server/internal/connectedapps"
	"github.com/multica-ai/multica/server/internal/daemonws"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/extension"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/gitca"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	composiointeg "github.com/multica-ai/multica/server/internal/integrations/composio"
	"github.com/multica-ai/multica/server/internal/integrations/dingtalk"
	"github.com/multica-ai/multica/server/internal/integrations/lark"
	"github.com/multica-ai/multica/server/internal/integrations/sharecrm"
	"github.com/multica-ai/multica/server/internal/integrations/slack"
	"github.com/multica-ai/multica/server/internal/integrations/telegram"
	"github.com/multica-ai/multica/server/internal/integrations/wecom"
	"github.com/multica-ai/multica/server/internal/integrations/weixin"
	"github.com/multica-ai/multica/server/internal/mcpoauth"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/publicmcp"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/seatcapacity"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/storage"
	"github.com/multica-ai/multica/server/internal/themestore"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	composiosdk "github.com/multica-ai/multica/server/pkg/composio"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/featureflag"
	"github.com/multica-ai/multica/server/pkg/llm"
	publicapiv1 "github.com/multica-ai/multica/server/pkg/publicapi/v1"
)

var defaultOrigins = []string{
	"http://localhost:3000", // Next.js dev
	"http://localhost:5173", // electron-vite dev
	"http://localhost:5174", // electron-vite dev (fallback port)
}

const pluginBridgePrefix = "/api/plugin-bridge/v1"

// corsAllowedHeaders must list every header the browser clients send. A header
// missing here fails the preflight, so the request never reaches the handler at
// all — the failure looks nothing like "the server ignored my header".
// X-Client-Capabilities in particular was daemon-only (a Go client, never
// preflighted) until the web app started advertising chat-draft-restore-v1 on
// cancel.
var corsAllowedHeaders = []string{
	"Accept",
	"Authorization",
	"Content-Type",
	"Idempotency-Key",
	"If-Match",
	"X-Workspace-ID",
	"X-Workspace-Slug",
	"X-Request-ID",
	"X-Agent-ID",
	"X-Task-ID",
	"X-CSRF-Token",
	"X-Client-Platform",
	"X-Client-Version",
	"X-Client-OS",
	"X-Client-Capabilities",
	// The second factor of a request that needs one (MUL-12583).
	handler.SecondFactorHeader,
	// Sent by the host page when it relays a plugin surface's Action API call.
	"X-Multica-Plugin-Installation",
}

// corsExposedHeaders lists response headers browser clients are allowed to read.
// Without this a custom response header is silently unreadable from JS on a
// cross-origin request (only the CORS-safelisted response headers are exposed by
// default) — the header arrives on the wire and then disappears, which looks
// exactly like the server never sent it.
//
// Referencing the handler constant rather than re-typing the string keeps a
// rename from quietly switching the signal off (MUL-5492).
var corsExposedHeaders = append([]string{
	"Content-Disposition",
	"ETag",
	"X-Request-ID",
	handler.HeaderCommentsTruncated,
	handler.HeaderCommentsContextIncomplete,
	handler.HeaderNextBefore,
	handler.HeaderNextBeforeID,
	handler.HeaderTimelineTruncated,
	handler.HeaderActiveRunsTruncated,
	handler.HeaderAgentTasksNextCursor,
	handler.HeaderDashboardHistoryLimit,
}, middleware.APIRateLimitHeaders()...)

// logSecretboxGateDisabled explains why a secretbox-gated integration stayed
// off. A key that reached the process but fails to decode (invalid base64,
// wrong length) is an operator error the old blanket "not set" message hid:
// the operator reads "not set", goes to debug their env plumbing, and the real
// reason — the value arrived and was simply invalid — never surfaces
// (#9036). Distinguish the two so the log answers the question the operator
// will actually ask next.
func logSecretboxGateDisabled(label, envVar string, err error) {
	if os.Getenv(envVar) != "" {
		slog.Warn(label+" disabled ("+envVar+" is set but invalid)", "reason", err)
		return
	}
	slog.Info(label + " disabled (" + envVar + " not set)")
}

// newSecretBox seals with key and also opens ciphertext sealed under the
// optional envVar+"_PREVIOUS" key, so a key can be replaced while existing
// rows are re-encrypted.
func newSecretBox(envVar string, key []byte) (*secretbox.Box, error) {
	previous, err := secretbox.LoadPreviousKey(envVar)
	if err != nil {
		return nil, err
	}
	if previous == nil {
		return secretbox.New(key)
	}
	slog.Info("secretbox: previous key configured; opening ciphertext sealed under either key", "env", envVar+secretbox.PreviousKeySuffix)
	return secretbox.New(key, previous)
}

func registerPluginActionRoutes(r chi.Router, h *handler.Handler) {
	r.Get(publicapiv1.PathContext, h.GetPluginContext)
	r.Get(publicapiv1.PathIssue, h.GetPluginIssue)
	r.Patch(publicapiv1.PathIssue, h.PatchPluginIssue)
	r.Get(publicapiv1.PathIssueComments, h.ListPluginComments)
	r.Post(publicapiv1.PathIssueComments, h.CreatePluginComment)
	r.Get(publicapiv1.PathTaskMessages, h.ListPluginTaskMessages)
	r.Get(publicapiv1.PathStorageScope, h.ListPluginStorage)
	r.Get(publicapiv1.PathStorageValue, h.GetPluginStorage)
	r.Put(publicapiv1.PathStorageValue, h.PutPluginStorage)
	r.Delete(publicapiv1.PathStorageValue, h.DeletePluginStorage)
}

func allowedOrigins() []string {
	raw := strings.TrimSpace(os.Getenv("CORS_ALLOWED_ORIGINS"))
	if raw == "" {
		raw = strings.TrimSpace(os.Getenv("FRONTEND_ORIGIN"))
	}
	if raw == "" {
		return defaultOrigins
	}

	parts := strings.Split(raw, ",")
	origins := make([]string, 0, len(parts))
	for _, part := range parts {
		origin := strings.TrimSpace(part)
		if origin != "" {
			origins = append(origins, origin)
		}
	}
	if len(origins) == 0 {
		return defaultOrigins
	}
	return origins
}

// appURLFromEnv resolves the user-facing web app URL. It prefers
// MULTICA_APP_URL and falls back to FRONTEND_ORIGIN, matching how the backend
// resolves the app URL elsewhere (handler.daemonSetupURLsFromEnv) and the CLI
// login flow (cmd/multica tryResolveAppURL). Empty when neither is set.
func appURLFromEnv() string {
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("MULTICA_APP_URL")), "/"); v != "" {
		return v
	}
	return strings.TrimRight(strings.TrimSpace(os.Getenv("FRONTEND_ORIGIN")), "/")
}

// pluginActionBaseURL resolves the versioned public base a hook handler calls
// back into. Managed deployments give the Plugin API its own hostname through
// MULTICA_PLUGIN_API_URL; self-hosted and local deployments can leave it empty
// and serve the same /v1 contract on MULTICA_PUBLIC_URL.
func pluginActionBaseURL(publicURL string) string {
	if value := strings.TrimRight(strings.TrimSpace(os.Getenv("MULTICA_PLUGIN_API_URL")), "/"); value != "" {
		return value
	}
	publicURL = strings.TrimRight(strings.TrimSpace(publicURL), "/")
	if publicURL == "" {
		return ""
	}
	return publicURL + publicapiv1.BasePath
}

// normalizeServerVersion maps the unstamped "dev" default (main.go's
// `version` var, unchanged when the binary wasn't built with
// -X main.version=<tag>) to an empty string. handler.Config.ServerVersion
// feeds /api/config's server_version field with omitempty, so an empty
// string hides the Help popover's version row instead of rendering
// "Server version dev" for a local `go build`/`go run` or a self-hosted
// `docker build` without --build-arg VERSION.
func normalizeServerVersion(v string) string {
	if v == "dev" {
		return ""
	}
	return v
}

// NewRouter creates the fully-configured Chi router with all middleware and routes.
// rdb is optional: when non-nil the runtime local-skill request stores are
// swapped for Redis-backed implementations so multiple API nodes share the
// same pending queue (required for multi-node prod). This should be a request
// path Redis client, not the realtime relay's blocking read client. A nil rdb
// keeps the default in-memory stores which are fine for single-node dev and
// tests.
func NewRouter(pool *pgxpool.Pool, hub *realtime.Hub, bus *events.Bus, analyticsClient analytics.Client, rdb redis.UniversalClient) chi.Router {
	r, _ := NewRouterWithOptions(pool, hub, bus, analyticsClient, rdb, RouterOptions{})
	return r
}

type RouterOptions struct {
	// AgentSecrets seals agent env / args / MCP config at rest. Nil keeps
	// plaintext storage; main loads it with loadAgentSecrets.
	AgentSecrets        *agentsecret.Codec
	InboxReadMetrics    *obsmetrics.InboxReadMetrics
	HTTPMetrics         *obsmetrics.HTTPMetrics
	BusinessMetrics     *obsmetrics.BusinessMetrics
	ChannelLeaseMetrics *obsmetrics.ChannelLeaseMetrics
	// ChannelLeaseRedis is a dedicated non-blocking Redis client/pool. It is
	// required only when CHANNEL_WS_LEASE_BACKEND=redis.
	ChannelLeaseRedis redis.UniversalClient
	// WecomRelay is the realtime relay, seen through the two halves the WeCom
	// adapter needs: publish a reply to the other replicas, and register as
	// the consumer that delivers the ones they publish. Nil on a deployment
	// with no Redis — where it is also unnecessary, because one replica both
	// publishes the completion and holds the socket.
	// WecomSenders is the process-wide installation→socket registry, minted in
	// main so the relay's deliverer can be registered before the shard readers
	// start. Nil is tolerated (tests, embedders): one is minted here instead.
	WecomSenders *wecom.SendersRegistry

	// WecomRelayOutbound is the cross-replica router, already registered with
	// the relay and running. Nil on a deployment with no Redis, where it is
	// also unnecessary: one replica publishes the completion and holds the
	// socket both.
	WecomRelayOutbound *wecom.RelayOutbound

	// WecomMetrics is the WeCom adapter's health sink. Nil discards every
	// counter, which is what a deployment with /metrics turned off gets.
	WecomMetrics *obsmetrics.WecomMetrics
	DaemonHub    *daemonws.Hub
	DaemonWakeup service.TaskWakeupNotifier
	FeatureFlags *featureflag.Service
	// HeartbeatScheduler, when non-nil, replaces the default synchronous
	// passthrough scheduler on the constructed Handler. main.go injects a
	// BatchedHeartbeatScheduler here so the caller can also drive Run/Stop;
	// tests leave this nil and get the legacy synchronous behavior.
	HeartbeatScheduler handler.HeartbeatScheduler
	// LLMMaxRetries carries the parsed MULTICA_LLM_MAX_RETRIES budget. Unlike
	// its three MULTICA_LLM_* siblings it is injected rather than read here,
	// because an invalid value must fail the boot and only main() can exit —
	// terminating the process from inside a router constructor would also kill
	// any test that happened to have the variable set. nil means unset, which
	// is what tests and NewRouter get.
	LLMMaxRetries *llm.RetryOverride
	// LLMDisableThinking carries the parsed MULTICA_LLM_DISABLE_THINKING
	// switch. It follows its LLMMaxRetries sibling in being injected rather
	// than read here, for the same fail-the-boot-in-main-only reason: the raw
	// value is validated by parseLLMDisableThinking before the router exists.
	LLMDisableThinking bool
	// EmailService optionally overrides the default service.NewEmailService()
	// instance (primarily for integration tests capturing verification codes).
	EmailService *service.EmailService
	// APIRateLimitRedis is the API rate limiter's client. It must honor
	// context deadlines (ContextTimeoutEnabled) so a slow Redis admits
	// requests instead of delaying them. Nil falls back to the store client.
	APIRateLimitRedis redis.UniversalClient
	// CacheRedis backs the request-path caches (PAT, daemon token,
	// membership, empty claim, reclaim check, task supplement gate, task
	// transcript watch, model catalog). It must honor context deadlines and
	// fail fast (newCacheRedisClient) so a slow Redis becomes a cache miss
	// rather than a stalled request. Nil falls back to the store client.
	CacheRedis redis.UniversalClient
}

func buildChannelSupervisor(
	installations engine.InstallationStore,
	postgresLeases engine.LeaseStore,
	registry *channel.Registry,
	inbound channel.InboundHandler,
	opts RouterOptions,
) *engine.Supervisor {
	cfg, err := channelSupervisorConfigFromEnv(opts.ChannelLeaseMetrics)
	if err != nil {
		slog.Error("channel engine: invalid lease configuration; supervisor disabled", "error", err)
		return nil
	}

	backend := strings.ToLower(strings.TrimSpace(os.Getenv("CHANNEL_WS_LEASE_BACKEND")))
	if backend == "" {
		backend = "postgres"
	}
	var leases engine.LeaseStore
	switch backend {
	case "postgres":
		leases = postgresLeases
	case "redis":
		if opts.ChannelLeaseRedis == nil {
			slog.Error("channel engine: Redis lease backend selected but REDIS_URL is missing or invalid; supervisor disabled")
			return nil
		}
		namespace := strings.TrimSpace(os.Getenv("CHANNEL_WS_LEASE_NAMESPACE"))
		redisLeases, err := engine.NewRedisLeaseStore(opts.ChannelLeaseRedis, namespace)
		if err != nil {
			slog.Error("channel engine: Redis lease configuration invalid; supervisor disabled", "error", err)
			return nil
		}
		readyCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err = redisLeases.Ready(readyCtx)
		cancel()
		if err != nil {
			slog.Error("channel engine: Redis lease backend unavailable; supervisor disabled", "error", err)
			return nil
		}
		leases = redisLeases
	default:
		slog.Error("channel engine: unsupported CHANNEL_WS_LEASE_BACKEND; supervisor disabled", "backend", backend)
		return nil
	}

	slog.Info("channel engine: lease backend configured",
		"backend", backend,
		"ttl", cfg.LeaseTTL.String(),
		"renew_interval", cfg.LeaseRenewInterval.String(),
		"poll_interval", cfg.PollInterval.String(),
	)
	return engine.NewSupervisor(installations, leases, registry, inbound, cfg)
}

// channelLeasePollInterval is how often a Supervisor scans for installations
// it should be holding, and therefore how long a WebSocket lease takes to
// finish moving to another replica.
//
// Read through one function because two places are sized by it: the supervisor
// itself, and the WeCom cross-replica dispatcher's re-offer chain — a frame
// that arrives mid-move has to stay offerable until the move completes, and
// pinning that to a constant of its own would let the two drift apart on any
// deployment that tunes the knob.
func channelLeasePollInterval() (time.Duration, error) {
	return strictPositiveDurationEnv("CHANNEL_WS_LEASE_POLL_INTERVAL", 30*time.Second)
}

func channelSupervisorConfigFromEnv(leaseMetrics *obsmetrics.ChannelLeaseMetrics) (engine.Config, error) {
	ttl, err := strictPositiveDurationEnv("CHANNEL_WS_LEASE_TTL", 180*time.Second)
	if err != nil {
		return engine.Config{}, err
	}
	renew, err := strictPositiveDurationEnv("CHANNEL_WS_LEASE_RENEW_INTERVAL", 60*time.Second)
	if err != nil {
		return engine.Config{}, err
	}
	poll, err := channelLeasePollInterval()
	if err != nil {
		return engine.Config{}, err
	}
	retry, err := strictPositiveDurationEnv("CHANNEL_WS_LEASE_ERROR_RETRY_INTERVAL", 5*time.Second)
	if err != nil {
		return engine.Config{}, err
	}
	margin, err := strictPositiveDurationEnv("CHANNEL_WS_LEASE_EXPIRY_SAFETY_MARGIN", 5*time.Second)
	if err != nil {
		return engine.Config{}, err
	}
	cfg := engine.Config{
		LeaseTTL:                ttl,
		LeaseRenewInterval:      renew,
		PollInterval:            poll,
		LeaseErrorRetryInterval: retry,
		LeaseExpirySafetyMargin: margin,
		LeaseMetrics:            leaseMetrics,
		Logger:                  slog.Default(),
	}
	if err := cfg.Validate(); err != nil {
		return engine.Config{}, err
	}
	return cfg, nil
}

func strictPositiveDurationEnv(name string, fallback time.Duration) (time.Duration, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return fallback, nil
	}
	value, err := time.ParseDuration(raw)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("%s must be a positive duration (got %q)", name, raw)
	}
	return value, nil
}

func seatCapacityExecutor(cloudURL, serviceToken string) seatcapacity.Executor {
	executor, err := seatcapacity.New(seatcapacity.Config{
		BaseURL:      cloudURL,
		ServiceToken: serviceToken,
	})
	if err == nil {
		return executor
	}
	// A Cloud-connected deployment with malformed connection settings must not
	// silently restore unlimited membership. The fail-closed executor returns
	// 503 until the operator repairs the Cloud URL; it is deliberately
	// ineligible for recovery-worker startup so queued intents keep their retry
	// budget while configuration is broken.
	slog.Error("subscription seat capacity executor unavailable", "error", err)
	return seatcapacity.NewUnavailable(err)
}

// NewRouterWithOptions builds the fully-configured Chi router and
// returns the *handler.Handler it was constructed from. Callers that
// need to drive background lifecycle on services attached to the
// handler (e.g. starting the Lark inbound Hub under a long-running
// context, calling Wait on shutdown) use the returned handler;
// callers that only need the HTTP handler (tests, the simple
// NewRouter shim) discard the second value.
func NewRouterWithOptions(pool *pgxpool.Pool, hub *realtime.Hub, bus *events.Bus, analyticsClient analytics.Client, rdb redis.UniversalClient, opts RouterOptions) (chi.Router, *handler.Handler) {
	queries := db.New(pool)
	emailSvc := opts.EmailService
	if emailSvc == nil {
		emailSvc = service.NewEmailService()
	}
	daemonHub := opts.DaemonHub
	if daemonHub == nil {
		daemonHub = daemonws.NewHub()
	}

	// Initialize storage with S3 as primary, fallback to local
	var store storage.Storage
	s3 := storage.NewS3StorageFromEnv()
	if s3 != nil {
		store = s3
	} else {
		local := storage.NewLocalStorageFromEnv()
		if local != nil {
			store = local
		}
	}

	cfSigner := auth.NewCloudFrontSignerFromEnv()
	origins := allowedOrigins()

	signupConfig := handler.Config{
		AllowSignup:                    os.Getenv("ALLOW_SIGNUP") != "false",
		AllowedEmails:                  splitAndTrim(os.Getenv("ALLOWED_EMAILS")),
		AllowedEmailDomains:            splitAndTrim(os.Getenv("ALLOWED_EMAIL_DOMAINS")),
		DisableWorkspaceCreation:       os.Getenv("DISABLE_WORKSPACE_CREATION") == "true",
		WorkspaceCreationAllowedEmails: splitAndTrim(os.Getenv("WORKSPACE_CREATION_ALLOWED_EMAILS")),
		VCSIntegrationEnabled:          os.Getenv("MULTICA_VCS_INTEGRATION_ENABLED") == "true",
		PublicURL:                      strings.TrimRight(strings.TrimSpace(os.Getenv("MULTICA_PUBLIC_URL")), "/"),
		AppURL:                         appURLFromEnv(),
		TrustedProxies:                 middleware.TrustedProxiesFromEnv(os.Getenv),
		CloudURL:                       strings.TrimSpace(os.Getenv("MULTICA_CLOUD_URL")),
		CloudServiceToken:              strings.TrimSpace(os.Getenv("MULTICA_CLOUD_SERVICE_TOKEN")),
		CloudTimeout:                   35 * time.Second,
		AttachmentDownloadMode:         os.Getenv("ATTACHMENT_DOWNLOAD_MODE"),
		AttachmentDownloadURLTTL:       envDuration("ATTACHMENT_DOWNLOAD_URL_TTL", 30*time.Minute),
		MaxPreviewSizeBytes:            attachmentpreview.ConfiguredMaxSizeBytes(os.Getenv("MULTICA_MAX_PREVIEW_SIZE")),
		AttachmentFrameAncestors:       origins,
		PluginSurfaceOrigin:            strings.TrimRight(strings.TrimSpace(os.Getenv("MULTICA_PLUGIN_SURFACE_ORIGIN")), "/"),
		LLMAPIKey:                      strings.TrimSpace(os.Getenv("MULTICA_LLM_API_KEY")),
		LLMBaseURL:                     strings.TrimSpace(os.Getenv("MULTICA_LLM_BASE_URL")),
		LLMDefaultModel:                strings.TrimSpace(os.Getenv("MULTICA_LLM_DEFAULT_MODEL")),
		LLMMaxRetries:                  opts.LLMMaxRetries,
		LLMDisableThinking:             opts.LLMDisableThinking,
		ServerVersion:                  normalizeServerVersion(version),
		GitExtraCACerts:                gitca.Load(slog.Default()),
	}
	h := handler.New(queries, pool, hub, bus, emailSvc, store, cfSigner, analyticsClient, signupConfig, daemonHub)
	invitationRateLimits := handler.DefaultInvitationRateLimits()
	invitationRateLimits.Actor.Limit = envNonNegativeInt("RATE_LIMIT_INVITATION_ACTOR_10M", invitationRateLimits.Actor.Limit)
	invitationRateLimits.Workspace.Limit = envNonNegativeInt("RATE_LIMIT_INVITATION_WORKSPACE_24H", invitationRateLimits.Workspace.Limit)
	invitationRateLimits.Recipient.Limit = envNonNegativeInt("RATE_LIMIT_INVITATION_RECIPIENT_24H", invitationRateLimits.Recipient.Limit)
	h.InvitationRateLimiters = handler.NewMemoryInvitationRateLimiters(invitationRateLimits)
	h.Metrics = opts.BusinessMetrics
	if opts.BusinessMetrics != nil {
		h.PRRefresh.SetRecorder(opts.BusinessMetrics)
	}
	h.InboxReads.Metrics = opts.InboxReadMetrics
	h.FeatureFlags = opts.FeatureFlags
	h.AgentSecrets = opts.AgentSecrets
	if h.TaskService != nil {
		h.TaskService.AgentSecrets = opts.AgentSecrets
	}
	collabClient, err := collab.NewClient(os.Getenv("COLLAB_INTERNAL_URL"), os.Getenv("COLLAB_SECRET"))
	if err != nil {
		slog.Error("live doc editing disabled", "error", err)
	}
	h.Collab = collabClient
	if collabClient != nil {
		registerCollabListeners(bus, collabClient)
	}
	h.ThemeStore = themeStoreFromEnv()
	h.TaskService.FeatureFlags = opts.FeatureFlags
	h.TaskService.Metrics = opts.BusinessMetrics
	h.IssueService.Metrics = opts.BusinessMetrics
	if signupConfig.CloudURL != "" && signupConfig.CloudServiceToken == "" {
		// Cloud rejects unauthenticated calls, so Billing, entitlement policy
		// and seat capacity would all fail.
		slog.Warn("MULTICA_CLOUD_URL is set but MULTICA_CLOUD_SERVICE_TOKEN is empty; Cloud will reject these requests")
	}
	entitlementClient, entitlementErr := entitlement.New(entitlement.Config{
		BaseURL:      signupConfig.CloudURL,
		ServiceToken: signupConfig.CloudServiceToken,
		Observer:     opts.BusinessMetrics,
	})
	if entitlementErr != nil {
		slog.Error("entitlement policy client disabled by malformed Multica Cloud URL", "error", entitlementErr)
		opts.BusinessMetrics.RecordEntitlementConfigError()
	} else if entitlementClient.Enabled() {
		h.Entitlements = entitlementClient
		h.Features = entitlementClient
		h.AutopilotService.Entitlements = entitlementClient
		h.AutopilotService.QuotaMetrics = opts.BusinessMetrics
		storageQuota := service.StorageQuota{
			Sums:         queries,
			Entitlements: entitlementClient,
			Overages:     service.EntitlementOverages{Queries: queries},
		}
		if opts.BusinessMetrics != nil {
			storageQuota.Metrics = opts.BusinessMetrics
		}
		engine.SetMediaStoredHook(func(ctx context.Context, workspaceID pgtype.UUID) {
			storageQuota.RecordStored(ctx, workspaceID, service.StorageSourceChannel)
		})
	}
	// Multica Cloud billing and strict seat capacity are one managed deployment. Reuse
	// the same base URL so Billing cannot be readable while invitation writes
	// silently skip Cloud's authoritative seat policy.
	h.SeatCapacity = seatCapacityExecutor(signupConfig.CloudURL, signupConfig.CloudServiceToken)
	capacityLocker := seatcapacity.NewWorkspaceLocker(pool)
	h.SeatCapacityLocker = capacityLocker
	if seatcapacity.CanRunWorker(h.SeatCapacity) {
		h.SeatCapacityWorker = seatcapacity.NewWorker(queries, h.SeatCapacity, capacityLocker, seatcapacity.WorkerConfig{})
	}
	if opts.BusinessMetrics != nil {
		// Wire the BusinessMetrics receiver into the cloud client so every
		// outbound Multica Cloud request feeds the
		// multica_cloudruntime_request_* metrics (name kept for dashboard
		// continuity).
		if client, ok := h.CloudClient.(*cloudclient.Client); ok {
			client.SetRecorder(opts.BusinessMetrics)
		}
	}
	if opts.DaemonWakeup != nil {
		h.TaskService.Wakeup = opts.DaemonWakeup
		if notifier, ok := opts.DaemonWakeup.(handler.RuntimeProfileRefreshNotifier); ok {
			h.DaemonProfileRefresh = notifier
		}
		if notifier, ok := opts.DaemonWakeup.(handler.WorkspaceSetRefreshNotifier); ok {
			h.DaemonWorkspaceRefresh = notifier
		}
		if notifier, ok := opts.DaemonWakeup.(handler.LocalPRsChangedNotifier); ok {
			h.DaemonLocalPRs = notifier
		}
		if notifier, ok := opts.DaemonWakeup.(handler.DaemonPendingWorkNotifier); ok {
			h.DaemonPendingWork = notifier
		}
		if notifier, ok := opts.DaemonWakeup.(service.TaskTerminalNotifier); ok {
			h.TaskService.TerminalWakeup = notifier
		}
		if notifier, ok := opts.DaemonWakeup.(handler.DaemonTaskSupplementNotifier); ok {
			h.DaemonTaskSupplement = notifier
		}
		if notifier, ok := opts.DaemonWakeup.(handler.RuntimeGoneNotifier); ok {
			h.DaemonRuntimeGone = notifier
		}
	}
	// Report interval for transcripts nobody is reading (MUL-11279). Setting it
	// to the daemon default (150ms) turns the slow tier off without a release.
	h.TaskMessageSlowFlushInterval = envDuration("MULTICA_TASK_MESSAGE_SLOW_FLUSH_INTERVAL", handler.DefaultTaskMessageSlowFlushInterval)
	cacheRedis := opts.CacheRedis
	if cacheRedis == nil {
		cacheRedis = rdb
	}
	if cacheRedis != nil {
		h.ModelCatalogCache = handler.NewRedisModelCatalogCache(cacheRedis)
		h.TaskSupplementClaimGate = handler.NewRedisTaskSupplementClaimGate(cacheRedis)
		h.TaskTranscriptWatch = handler.NewRedisTaskTranscriptWatch(cacheRedis)
	}
	if rdb != nil {
		h.Restarts = handler.NewRestartStore(rdb)
		h.UpdateStore = handler.NewRedisUpdateStore(rdb)
		h.ModelListStore = handler.NewRedisModelListStore(rdb)
		h.LocalSkillListStore = handler.NewRedisLocalSkillListStore(rdb)
		h.LocalSkillImportStore = handler.NewRedisLocalSkillImportStore(rdb)
		h.GithubStarRelayStore = handler.NewRedisGithubStarRelayStore(rdb)
		h.LivenessStore = handler.NewRedisLivenessStore(rdb)
		h.QoderRateLimiter = handler.NewRedisWebhookRateLimiter(rdb, handler.WebhookRateLimit{Limit: 6, Window: time.Minute})
		h.WebhookDispatchScheduler = handler.NewRedisWebhookDispatchScheduler(rdb, handler.DefaultWebhookDispatchSchedule())
		h.WebhookIPRateLimiter = handler.NewRedisWebhookIPRateLimiter(rdb, handler.DefaultWebhookIPRateLimit())
		h.WebhookAbsoluteIPRateLimiter = handler.NewRedisWebhookAbsoluteIPRateLimiter(rdb, handler.DefaultWebhookAbsoluteIPRateLimit())
		h.InvitationRateLimiters = handler.NewRedisInvitationRateLimiters(rdb, invitationRateLimits)
	}

	// Channel engine (MUL-3620): the platform-agnostic inbound runtime.
	// Built UNCONDITIONALLY — it drives any channel.Channel, not just
	// Feishu, so it must not depend on the Lark master key (a future
	// Slack-only deployment has no Lark key). Platform adapters register a
	// Factory + ResolverSet into it below; the Supervisor enumerates active
	// installations across ALL channel types and routes each to its
	// registered platform's Factory. Installations whose channel_type has no
	// registered Factory are skipped by the Supervisor — either no platform is
	// configured, or (Slack/B2) the platform drives ONE deployment-level
	// connection of its own outside the per-installation supervisor. The Router
	// is the single shared inbound handler injected into every Channel.
	channelRegistry := channel.NewRegistry()
	channelRouter := engine.NewRouter(h.IssueService, h.TaskService, queries, engine.RouterConfig{
		Logger: slog.Default(), Lifecycle: h, AppURL: appURLFromEnv(),
	})
	// Debounce the per-session run trigger so a burst of messages collapses
	// into one agent run instead of one per message (MUL-2968).
	channelRouter.EnableRunBatching(engine.DefaultChatRunBatchWindow)
	h.ChannelRouter = channelRouter
	// Media intent-ledger reconciler: settles uploaded-but-unbound objects.
	// Built ONLY when a storage backend exists — store is nil when S3 is not
	// configured and the local upload dir failed to initialize, and a
	// reconciler with nil Storage would panic the worker goroutine on the
	// first unreferenced row (ledger rows can pre-exist from a boot where
	// storage WAS configured). Without storage the resolver skips every
	// upload, so no new rows appear and the ledger simply waits for a boot
	// with working storage. Started from main.go as its own worker.
	if store != nil {
		h.ChannelMediaReconciler = &service.ChannelMediaReconciler{
			Queries: queries,
			Storage: store,
			Logger:  slog.Default(),
		}
	}
	// Both bundled backends delete by prefix; started from main.go.
	if prefixStore, ok := store.(storage.PrefixStorage); ok {
		h.WorkspaceObjectPurger = &service.WorkspaceObjectPurger{
			Queries: queries,
			Storage: prefixStore,
			Logger:  slog.Default(),
		}
	}
	installationStore := lark.NewChannelInstallationStore(queries)
	h.ChannelSupervisor = buildChannelSupervisor(
		installationStore,
		installationStore,
		channelRegistry,
		channelRouter.Handle,
		opts,
	)

	// Lark integration. Only wired when MULTICA_LARK_SECRET_KEY is set:
	// the InstallationService refuses to fall back to plaintext storage
	// for app_secret, and the BindingTokenService cannot mint usable
	// tokens without it either. When the key is absent the Lark
	// handlers return 503 with a clear message; the rest of the server
	// continues to start so self-host deployments that have not opted
	// in to Lark are unaffected. Feishu registers its Factory + ResolverSet
	// into the channel engine above.
	if larkKey, err := secretbox.LoadKey("MULTICA_LARK_SECRET_KEY"); err == nil {
		box, err := newSecretBox("MULTICA_LARK_SECRET_KEY", larkKey)
		if err != nil {
			slog.Error("lark: secretbox.New failed; lark integration disabled", "error", err)
		} else {
			installSvc, err := lark.NewInstallationService(queries, box)
			if err != nil {
				slog.Error("lark: InstallationService init failed; lark integration disabled", "error", err)
			} else {
				h.LarkInstallations = installSvc
				h.LarkBindingTokens = lark.NewBindingTokenService(queries, pool)
				slog.Info("lark integration enabled")

				// APIClient: wire the real Lark Open Platform HTTP client
				// (IM v1 send/patch + binding-prompt + bot info). Setting
				// MULTICA_LARK_SECRET_KEY is the operator's opt-in for
				// the integration as a whole; we don't expose a separate
				// "HTTP enabled" knob because the inbound dispatcher
				// without outbound replies is not a useful production
				// state, and CI / integration tests that want to avoid
				// real Lark traffic can point MULTICA_LARK_HTTP_BASE_URL
				// at a mock server.
				//
				// MULTICA_LARK_HTTP_BASE_URL is an OPTIONAL deployment-wide
				// override. Normal operation leaves it empty: each call then
				// resolves its open-platform host from the installation's
				// region (open.feishu.cn vs open.larksuite.com), so one
				// deployment serves both clouds. Set it only to force every
				// installation onto one host — a proxy, a mock for tests, or
				// a single-cloud staging setup.
				larkClient := lark.NewHTTPAPIClient(lark.HTTPClientConfig{
					BaseURL: strings.TrimSpace(os.Getenv("MULTICA_LARK_HTTP_BASE_URL")),
					Logger:  slog.Default(),
				})
				h.LarkAPIClient = larkClient

				// Channel-backed store: routes the lark package's DB seams
				// onto the channel_* tables (MUL-3515). Interface-wired
				// consumers (patcher, typing indicator, dispatcher, hub,
				// backfills) take it directly; the constructor-based services
				// wrap *db.Queries internally, so they keep taking queries.
				cs := lark.NewChannelStore(queries)
				patcher := lark.NewPatcher(cs, installSvc, larkClient, lark.PatcherConfig{AppURL: appURLFromEnv()})
				if store != nil && patcher.SetAttachments(store) {
					h.DeclareChannelFileDelivery(string(channel.TypeFeishu))
				}
				patcher.Register(bus)

				// Typing indicator: shows a "processing" reaction on the user's
				// message while the agent is working. Terminal cleanup has its own
				// budget, with a durable retry worker for failed or missed cleanup.
				typingIndicator := lark.NewTypingIndicatorManager(larkClient, installSvc, cs, slog.Default())
				patcher.SetTypingIndicatorManager(typingIndicator)
				h.LarkTyping = typingIndicator

				// Inbound pipeline seams: lark_inbound_audit logger and the
				// shared channel-agnostic chat-session service. They back the
				// Feishu ResolverSet that the engine.Router runs through,
				// sharing the same IssueService + TaskService that back HTTP, so
				// /issue-created issues share counter, dup guard, project
				// boundary, broadcast, analytics and agent-enqueue with the rest
				// of the product. Feishu is just another consumer of the shared
				// engine.ChatSession (channel_type-keyed); the Lark session
				// titles preserve the pre-cutover wording.
				auditLogger := lark.NewAuditLogger(queries)
				feishuSession := engine.NewChatSession(queries, pool, channel.TypeFeishu, engine.SessionTitles{
					Group:    "Lark group chat",
					Direct:   "Lark direct message",
					Fallback: "Lark chat",
				})

				// OutcomeReplier wires the outbound side: NeedsBinding /
				// AgentOffline / AgentArchived / issue-created translate to a
				// Lark-side reply card. Requires the real APIClient and the
				// binding token service; otherwise it falls back to the noop
				// replier (outcomes logged, not delivered). We only register
				// it on the ResolverSet when it can actually deliver, so a
				// pre-outbound deployment pays no reply-goroutine cost.
				replier := lark.NewLarkOutcomeReplier(lark.OutcomeReplierConfig{
					APIClient:   larkClient,
					BindingSvc:  h.LarkBindingTokens,
					Credentials: installSvc,
					Queries:     queries,
					AppURL:      appURLFromEnv(),
					Logger:      slog.Default(),
				})
				var resolverReplier lark.OutcomeReplier
				if larkClient.IsConfigured() {
					resolverReplier = replier
				}

				// Feishu adapter (MUL-3620): the WSLongConnConnector talks
				// Lark's long-conn protocol over gorilla/websocket and wraps
				// every read with a ctx-cancel watchdog so lease loss /
				// shutdown breaks the blocking ReadMessage in bounded time —
				// the invariant §4.4 leans on. If the endpoint fetcher fails
				// to initialize (bad MULTICA_LARK_CALLBACK_BASE_URL or
				// similar), buildLarkConnector logs and falls back to the
				// NoopConnector so the lease / supervisor lifecycle still runs
				// against real DB rows — inbound messages are silently dropped
				// until the config is fixed, with the boot log labelling the
				// mode "noop".
				//
				// Registering the Factory (connect/send) + ResolverSet
				// (inbound pipeline seams) is all it takes to add the platform
				// to the engine — no engine edit.
				connector, connectorLabel := buildLarkConnector(installSvc, larkClient)
				lark.RegisterFeishu(channelRegistry, lark.FeishuChannelDeps{
					Connector:   connector,
					APIClient:   larkClient,
					Credentials: installSvc,
					Logger:      slog.Default(),
				})
				mediaResolver := lark.NewFeishuMediaResolver(larkClient, installSvc, store, engine.NewDBMediaIntentLedger(queries), slog.Default())
				channelRouter.Register(channel.TypeFeishu, lark.NewFeishuResolverSet(
					cs, feishuSession, auditLogger, resolverReplier, typingIndicator, mediaResolver,
				))
				slog.Info("lark inbound pipeline wired", "connector", connectorLabel)

				// One-shot union_id backfill for installations created
				// before migration 112 added bot_union_id. Runs off the
				// hot startup path so a slow Lark round-trip cannot block
				// HTTP listener boot. New installs already write
				// bot_union_id during the device-flow finalize, so this
				// is bridge code — it will simply find no rows to update
				// on a fresh deployment and exit. MUL-2671.
				go lark.BackfillBotUnionIDs(context.Background(), cs, larkClient, installSvc, slog.Default())
				go lark.BackfillLegacyInboundReceipts(context.Background(), cs, slog.Default())

				// Upgrade repair for deployments that ran the whole
				// integration against Lark international via the deployment-
				// wide base-URL override before per-installation region
				// existed: migration 116 backfilled their rows to 'feishu',
				// so relabel them to 'lark' (their true cloud) before the
				// operator clears the override. No-op on mainland / fresh
				// deployments. Off the hot startup path like the union_id
				// backfill. MUL-3083.
				go lark.BackfillRegionFromLegacyOverride(context.Background(), cs,
					strings.TrimSpace(os.Getenv("MULTICA_LARK_HTTP_BASE_URL")),
					strings.TrimSpace(os.Getenv("MULTICA_LARK_CALLBACK_BASE_URL")),
					slog.Default())

				// Device-flow registration service: end-to-end install
				// pipeline that talks to accounts.feishu.cn (RFC 8628)
				// for the QR-scan handshake and then commits the
				// resulting Bot credentials + the installer's
				// lark_user_binding in one DB transaction. The optional
				// MULTICA_LARK_REGISTRATION_DOMAIN / _LARK_DOMAIN env
				// vars override the protocol hosts for staging / dev.
				regCfg := lark.RegistrationConfig{
					Domain:     strings.TrimSpace(os.Getenv("MULTICA_LARK_REGISTRATION_DOMAIN")),
					LarkDomain: strings.TrimSpace(os.Getenv("MULTICA_LARK_REGISTRATION_LARK_DOMAIN")),
				}
				regClient := lark.NewRegistrationClient(regCfg)
				regSvc, rerr := lark.NewRegistrationService(
					lark.RegistrationServiceConfig{Logger: slog.Default()},
					regClient,
					larkClient,
					queries,
					pool,
					installSvc,
					h.LarkBindingTokens,
				)
				if rerr != nil {
					slog.Error("lark: RegistrationService init failed; install disabled", "error", rerr)
				} else {
					// Publish lark_installation:created at row-commit time so the
					// connection badge refreshes on every workspace client, not just
					// the tab that polls the install status to success.
					regSvc.SetEventBus(bus)
					// In-flight bind sessions must be readable by every
					// replica: the dialog polls the status endpoint every
					// ~5s and any replica can receive that poll. With the
					// state in one process's memory, a poll routed
					// elsewhere 404'd and the dialog reported "session
					// lost" ~5s after the QR rendered (MUL-7340).
					//
					// Without Redis the service keeps its in-process
					// store. That is correct for local development and a
					// single replica, and wrong for a multi-replica deploy
					// — which is why this says so out loud instead of
					// failing quietly at the first status poll.
					if rdb != nil {
						regSvc.SetInstallSessionStore(lark.NewRedisInstallSessionStore(rdb))
					} else {
						slog.Warn("lark device-flow install: no Redis; bind sessions are per-process and will not survive a multi-replica deployment")
					}
					h.LarkRegistration = regSvc
					slog.Info("lark device-flow install enabled")
				}
			}
		}
	} else {
		logSecretboxGateDisabled("lark integration", "MULTICA_LARK_SECRET_KEY", err)
	}

	// Slack integration. Multi-tenant B2 model (MUL-3666): Multica hosts ONE
	// Slack app, workspaces self-install via OAuth, and inbound runs on a single
	// deployment-level Socket Mode connection routed by team_id — replacing the
	// stage-3 per-installation connection model (MUL-3516).
	//
	// Two deployment-level env vars gate the two halves:
	//   - MULTICA_SLACK_SECRET_KEY decrypts the per-installation bot token
	//     (xoxb-) stored on the channel_installation row. It gates the inbound
	//     ResolverSet + the outbound reply subscriber, so without it there is no
	//     Slack at all.
	//   - MULTICA_SLACK_APP_TOKEN is the app-level token (xapp-) authorizing the
	//     single Socket Mode connection. It cannot be obtained via OAuth, so it
	//     is a one-time operator config. Without it, inbound is disabled (the
	//     ResolverSet + outbound are still wired so an existing install's replies
	//     keep flowing, but no new events are received).
	//
	// The ResolverSet/Outbound share the same engine.ChatSession, channel_*
	// tables, IssueService and TaskService as Feishu, so /issue, dedup, and
	// run-triggering behave identically. Feishu is untouched. Each Slack
	// installation is a bring-your-own-app (BYO) install carrying its OWN
	// app-level token, so a per-installation Slack Factory is registered and the
	// Supervisor drives one Socket Mode connection per installation (like Feishu).
	if slackKey, err := secretbox.LoadKey("MULTICA_SLACK_SECRET_KEY"); err == nil {
		box, err := newSecretBox("MULTICA_SLACK_SECRET_KEY", slackKey)
		if err != nil {
			slog.Error("slack: secretbox.New failed; slack integration disabled", "error", err)
		} else {
			// Outbound replier (MUL-3666): delivers NeedsBinding prompt /
			// AgentOffline / AgentArchived / issue-created notices. The binding
			// token service mints the single-use token embedded in the prompt's
			// redeem link; the redeem endpoint (registered below, public) binds
			// the Slack user to their Multica account.
			slackBindingSvc := slack.NewBindingTokenService(queries, pool)
			h.SlackBindingTokens = slackBindingSvc
			slackReplier := slack.NewOutboundReplier(slack.OutboundReplierConfig{
				Binding: slackBindingSvc,
				Decrypt: box.Open,
				// The bind link (/slack/bind) is a web-app page, so it must use the
				// app URL (MULTICA_APP_URL ?? FRONTEND_ORIGIN), NOT MULTICA_PUBLIC_URL
				// (the backend/API URL). Mirrors the Lark replier (appURLFromEnv).
				AppURL:  appURLFromEnv(),
				Queries: queries,
				Logger:  slog.Default(),
			})
			// Typing indicator (MUL-3874): a 👀 reaction on the user's message
			// while the agent works, cleared when the run finishes or fails.
			// Best-effort; failures are logged only. Registered before the
			// outbound reply subscriber so, on EventChatDone, the reaction clears
			// ahead of the reply (bus delivery is synchronous, in subscription
			// order). Subscribing here is also the only path that clears the
			// reaction on a failed run, which the outbound replier does not handle.
			slackTyping := slack.NewTypingIndicatorManager(queries, box.Open, slog.Default())
			slackTyping.Register(bus)
			// Slack attachments require object storage because each chat
			// attachment points to an uploaded object. When storage is disabled,
			// leave the media resolver unset and ingest Slack messages as text.
			var slackMedia engine.MediaResolver
			if store != nil {
				slackMedia = slack.NewMediaResolver(
					box.Open,
					store,
					engine.NewDBMediaIntentLedger(queries),
					slog.Default(),
				)
			}
			channelRouter.Register(slack.TypeSlack, slack.NewSlackResolverSet(queries, pool, slackReplier, slackTyping, slackMedia))
			slack.NewOutbound(queries, box.Open, slog.Default()).Register(bus)

			// On-demand history reader behind the unified `multica chat history`
			// command (MUL-3871): pull the session's Slack conversation when the
			// agent asks, instead of force-assembling it on every inbound.
			h.SlackHistory = slack.NewHistory(queries, box.Open, slog.Default())

			// `/issue`, `/new`, and `/clear` are real Slack slash commands delivered
			// over the same Socket Mode connection. `/issue` enqueues quick-create;
			// the two session controls reuse the shared route/context and task
			// services. Every outcome receives a private ephemeral acknowledgement.
			slackSlash := slack.NewSlashCommandProcessor(slack.SlashCommandConfig{
				Queries: queries,
				Tasks:   h.TaskService,
				Control: slack.NewSlackDMControlStarter(queries, pool, h.TaskService, h),
				Binding: slackBindingSvc,
				AppURL:  appURLFromEnv(),
				Logger:  slog.Default(),
			})

			// Per-installation inbound: the Supervisor builds + supervises one
			// Socket Mode connection per active Slack installation, authenticated
			// with that installation's OWN app-level token (xapp-, pasted at BYO
			// install) — no deployment-level app token, no single connection.
			slack.RegisterSlack(channelRegistry, slack.ChannelDeps{Decrypt: box.Open, Logger: slog.Default(), Slash: slackSlash})

			// BYO self-serve install (paste bot token + app-level token). The
			// InstallService needs only the at-rest encryption key — there is no
			// hosted OAuth client credential.
			installSvc, ierr := slack.NewInstallService(queries, pool, box, slog.Default())
			if ierr != nil {
				slog.Error("slack: InstallService init failed; install disabled", "error", ierr)
			} else {
				h.SlackInstall = installSvc
			}
			slog.Info("slack integration enabled (BYO per-installation socket mode)")
		}
	} else {
		logSecretboxGateDisabled("slack integration", "MULTICA_SLACK_SECRET_KEY", err)
	}

	// DingTalk uses one outbound Stream connection per BYO installation. The
	// AppSecret is encrypted at rest and the integration is inert unless its
	// dedicated deployment key is configured.
	if dingtalkKey, err := secretbox.LoadKey("MULTICA_DINGTALK_SECRET_KEY"); err == nil {
		box, err := newSecretBox("MULTICA_DINGTALK_SECRET_KEY", dingtalkKey)
		if err != nil {
			slog.Error("dingtalk: secretbox.New failed; integration disabled", "error", err)
		} else {
			dingtalkClient := dingtalk.NewClient(nil, "")
			bindingSvc := dingtalk.NewBindingTokenService(queries, pool)
			h.DingTalkBindingTokens = bindingSvc
			replier := dingtalk.NewOutboundReplier(dingtalk.OutboundReplierConfig{
				Binding: bindingSvc,
				Decrypt: box.Open,
				Client:  dingtalkClient,
				AppURL:  appURLFromEnv(),
				Logger:  slog.Default(),
			})
			ack := dingtalk.NewAckNotifier(dingtalkClient, box.Open, slog.Default(), queries)
			var media engine.MediaResolver
			if store != nil {
				media = dingtalk.NewMediaResolver(
					dingtalkClient,
					box.Open,
					store,
					engine.NewDBMediaIntentLedger(queries),
					slog.Default(),
				)
			}
			botNames := dingtalk.NewBotNameResolver(dingtalkClient, box.Open)
			channelRouter.Register(dingtalk.TypeDingTalk, dingtalk.NewDingTalkResolverSet(queries, pool, replier, ack, media, botNames))
			dingtalk.NewOutbound(queries, box.Open, dingtalkClient, ack, slog.Default()).Register(bus)
			dingtalk.RegisterDingTalk(channelRegistry, dingtalk.ChannelDeps{
				Decrypt:  box.Open,
				Client:   dingtalkClient,
				BotNames: botNames,
				Logger:   slog.Default(),
			})
			installSvc, installErr := dingtalk.NewInstallService(queries, pool, box, slog.Default())
			if installErr != nil {
				slog.Error("dingtalk: InstallService init failed; install disabled", "error", installErr)
			} else {
				h.DingTalkInstall = installSvc
			}
			slog.Info("dingtalk integration enabled (BYO per-installation stream mode)")
		}
	} else {
		logSecretboxGateDisabled("dingtalk integration", "MULTICA_DINGTALK_SECRET_KEY", err)
	}

	// WeCom smart-bot integration ("智能机器人" / aibot). Per-installation
	// WebSocket long connection to wss://openws.work.weixin.qq.com; the
	// Supervisor drives one connection per active wecom installation, gated
	// by the shared ws_lease_token so multi-replica deployments still hold
	// at most one active socket per bot (WeCom itself only permits one).
	//
	// Gated by MULTICA_WECOM_SECRET_KEY. Without it, the whole block is
	// skipped and the wecom Web-UI endpoints return 503; existing deployments
	// are unaffected. The smart-bot flow does NOT require any public HTTP
	// callback, so nothing else needs to be exposed to the internet.
	if wecomKey, err := secretbox.LoadKey("MULTICA_WECOM_SECRET_KEY"); err == nil {
		box, err := newSecretBox("MULTICA_WECOM_SECRET_KEY", wecomKey)
		if err != nil {
			slog.Error("wecom: secretbox.New failed; wecom integration disabled", "error", err)
		} else {
			credsResolver, err := wecom.NewSecretboxCredentialsResolver(box)
			if err != nil {
				slog.Error("wecom: credentials resolver init failed; wecom integration disabled", "error", err)
			} else {
				wecomStore := wecom.NewStore(queries)
				h.WecomStore = wecomStore
				h.WecomCredentials = credsResolver

				// Binding tokens back the per-user "link your Multica account"
				// prompt sent to first-time WeCom senders. aibot userids are
				// anonymized T-prefixed ids with no relation to real userids
				// or emails, so an explicit binding table is the only correct
				// answer — see wecom/binding.go for the rationale.
				wecomBinding := wecom.NewBindingTokenService(queries, pool)
				h.WecomBindingTokens = wecomBinding

				// Senders registry: the wecom OutboundReplier is created here
				// at boot, but the live wsSender it needs to push
				// aibot_send_msg only exists inside a running wecomChannel.
				// wecom.NewSendersRegistry mints a shared map; the
				// ChannelDeps write side and the Replier read side both
				// receive it, and each Channel.Connect self-registers on
				// entry and clears on exit.
				wecomSenders := opts.WecomSenders
				if wecomSenders == nil {
					wecomSenders = wecom.NewSendersRegistry()
				}
				// One registry, one metrics sink. Every outbound write goes
				// through here, and so do the counters that say how the
				// bubble ended — which is why the outbound subscriber takes
				// no sink of its own.
				wecomSenders.WithMetrics(wecomMetricsOrNil(opts.WecomMetrics))

				// Which language the bot writes its OWN copy in for readers
				// it cannot look a language up for — a group chat, or anyone
				// not linked to a Multica account yet. A linked person always
				// overrides this with their profile language. An unrecognised
				// value leaves the default (zh-Hans) in place, which is why
				// the resolved one is logged rather than the raw one.
				slog.Info("wecom deployment locale",
					"locale", wecom.SetDeploymentLocale(os.Getenv("MULTICA_WECOM_DEFAULT_LOCALE")))

				wecomReplier := wecom.NewOutboundReplier(wecom.OutboundReplierConfig{
					Binding: wecomBinding,
					Senders: wecomSenders,
					AppURL:  appURLFromEnv(),
					// Without this the replier has no way to read a reader's
					// profile language and every notice falls back to the
					// deployment's, which is the whole of what this is for.
					Languages: queries,
					Logger:    slog.Default(),
				})

				// Wecom shares the engine.ChatSession (channel_type-keyed) so
				// /issue, dedup, and run-triggering behave identically across
				// platforms. Session titles use the wecom-flavored wording
				// (Chinese product voice — wecom deployments are China-only).
				wecomSession := engine.NewChatSession(queries, pool, wecom.TypeWecom, engine.SessionTitles{
					Group:    "企业微信群聊",
					Direct:   "企业微信单聊",
					Fallback: "企业微信会话",
				})

				wecom.RegisterWecom(channelRegistry, wecom.ChannelDeps{
					Credentials: credsResolver,
					Senders:     wecomSenders,
					Metrics:     wecomMetricsOrNil(opts.WecomMetrics),
					// Same store the Router claims on, so the receipt this
					// adapter sends before the Router sees the message cannot
					// also be answered there.
					Dedup: wecom.NewDeduper(wecomStore),
					// The receipt for a message the bot cannot read is written
					// in the sender's profile language in a 1:1.
					Languages: queries,
					Logger:    slog.Default(),
				})
				// Streaming replies: WeCom's smart-bot protocol has no
				// typing indicator, no reaction and no read receipt, so the
				// only way to say "working on it" is to open the reply early.
				// The typing indicator paints a stream bubble the moment a
				// message is ingested and the outbound subscriber replaces
				// that same bubble with the answer. The store is the seam
				// between them — it carries the inbound frame's req_id, which
				// only the read loop ever sees and every stream frame must
				// echo — so both sides are built with the one instance.
				wecomStreams := wecom.NewStreamStore()
				wecomTyping := wecom.NewTypingIndicator(wecom.TypingIndicatorConfig{
					Senders: wecomSenders,
					Streams: wecomStreams,
					// The origin gate. A failure notice is written into a
					// group chat, so before saying one the adapter reads the
					// run's input batch to establish the question was asked
					// over WeCom and not by the installer in their own
					// browser — both runs fail on this same bus carrying the
					// same session. Also backs the retry-clone lookup, and a
					// fallback read of the session off the task row for a
					// task:failed that carries none.
					Tasks: queries,
					// A run that fails after its bubble is gone — the process
					// restarted mid-run, or the opening frame was refused —
					// still gets its notice, addressed by the task's own
					// delivery row the way the answer is.
					Deliveries: queries,
					// The bubble's own words are written in the reader's
					// language, resolved when the round is opened and carried
					// on the handle to whichever closer gets there.
					Languages: queries,
					// Who is asking, which is what decides whether their
					// bubble may show the run's steps. Without it every
					// bubble falls to the closed tier and shows none.
					Identities: queries,
					Logger:     slog.Default(),
				})
				// Subscribes task:failed and task:cancelled — neither a failed
				// nor a cancelled run publishes chat:done, so this is the sole
				// path that stops the bubble spinning once a run ends without
				// an answer.
				wecomTyping.Register(bus)

				// Inbound media: a callback carries a pre-signed COS url and
				// a per-url key, so the resolver needs no WeCom credential —
				// only somewhere durable to put the bytes. Without an object
				// store there is nothing to point an attachment at, so the
				// resolver is left nil and attachments stay as their
				// placeholder text. Same nil-guard as DingTalk above.
				var wecomMedia engine.MediaResolver
				if store != nil {
					wecomMedia = wecom.NewMediaResolver(
						store,
						engine.NewDBMediaIntentLedger(queries),
						wecomSenders,
						queries,
						slog.Default(),
					)
				}
				wecomSet := wecom.NewResolverSet(wecomStore, wecomSession, wecomReplier, wecomMedia)
				// The bubble IS this platform's typing indicator, so the
				// notifier slot the other adapters leave empty is the one that
				// opens it. NewResolverSet does not take it: the set is shaped
				// by the engine, and the engine's own tests build a WeCom set
				// without one.
				wecomSet.Typing = wecomTyping
				channelRouter.Register(wecom.TypeWecom, wecomSet)

				// EventChatDone subscriber: pushes the agent's chat reply
				// back over the same aibot WebSocket the inbound loop owns —
				// into the open bubble when there is one, as a new message
				// when there is not. Mirrors slack.NewOutbound(...).Register(bus).
				// Without it the agent's reply lands only in Multica's web UI
				// — the user in WeCom sees no response.
				//
				// WithAttachments adds the second hop: the files the agent
				// bound to that reply are read back out of object storage and
				// sent into the chat behind it. Passed only when this
				// deployment configured storage — with none there is nothing
				// to read an attachment out of, and the option is what the
				// delivery path checks for.
				//
				// DeclareChannelFileDelivery is the same condition said to the
				// agent: a run only gets told it can send a file where this
				// branch actually built the hop that sends it. The two lines
				// sit together on purpose — a deployment that has the storage
				// and a deployment whose agents are promised delivery must be
				// the same deployment, and the only way to keep that true is
				// for one `if` to decide both.
				wecomOutboundOpts := []wecom.OutboundOption{}
				if store != nil {
					wecomOutboundOpts = append(wecomOutboundOpts, wecom.WithAttachments(store))
					h.DeclareChannelFileDelivery(string(wecom.TypeWecom))
				}
				// The outbound subscriber reports to the same sink the
				// connection path uses, so an operator reads "replies are
				// being dropped, and for which reason" off the same dashboard
				// as "the bot cannot connect".
				wecomOutboundOpts = append(wecomOutboundOpts,
					wecom.WithOutboundMetrics(wecomMetricsOrNil(opts.WecomMetrics)))
				// Cross-replica routing. Built here rather than in main
				// because the senders registry it guards is created here, and
				// registered back onto the relay so every node's read loop
				// reaches it. See wecom/relay_outbound.go.
				if opts.WecomRelayOutbound != nil {
					opts.WecomRelayOutbound.SetMetrics(wecomMetricsOrNil(opts.WecomMetrics))
					wecomOutboundOpts = append(wecomOutboundOpts, wecom.WithRelay(opts.WecomRelayOutbound))
					// The indicator routes too. A run's ending can be produced
					// on any replica while exactly one holds the socket, so
					// without this a failure notice is delivered only when the
					// two happen to coincide.
					wecomTyping.WithRelay(opts.WecomRelayOutbound)
					slog.Info("wecom integration: cross-replica outbound routing enabled")
				}
				// wecomStreams is the same store the typing indicator paints
				// into: the subscriber closes the bubble that indicator opened
				// by writing the answer into it, so both sides must hold the
				// one instance or the answer lands as a new message and the
				// bubble spins until the protocol's window runs out on it.
				wecomOutbound := wecom.NewOutbound(queries, wecomSenders, wecomStreams, slog.Default(), wecomOutboundOpts...)
				wecomOutbound.Register(bus)
				// The dispatcher has been consuming since before this router
				// existed; this is where it learns who performs a delivery.
				// Anything it read in the meantime is waiting in its queue.
				if opts.WecomRelayOutbound != nil {
					opts.WecomRelayOutbound.Attach(wecomOutbound)
				}

				// Ranges the media fetcher may dial despite looking reserved.
				// Empty by default, which leaves the SSRF guard exactly as
				// strict as it ships. A deployment behind a fake-IP proxy
				// needs it: there, every public hostname resolves into the
				// proxy's pool (198.18.0.0/15 is the common one), so WeCom's
				// own COS host is indistinguishable from a metadata endpoint
				// by address alone and every attachment is refused.
				if raw := strings.TrimSpace(os.Getenv("MULTICA_WECOM_MEDIA_ALLOW_CIDRS")); raw != "" {
					for _, err := range wecom.SetMediaAllowedPrefixes(strings.Split(raw, ",")) {
						slog.Error("wecom: ignoring malformed media allow cidr", "error", err)
					}
					slog.Warn("wecom: media guard has an operator allow-list; those ranges are reachable by a URL WeCom supplies",
						"cidrs", raw)
				}

				// Frame tracing: off unless an operator asks for it. It
				// records a bounded prefix of message text, so the fact that
				// it is on has to be visible in the log it is writing into —
				// otherwise a session gets left switched on and nobody
				// notices message content accumulating.
				if wecom.SetTrace(os.Getenv("MULTICA_WECOM_TRACE") == "1") {
					slog.Warn("wecom: frame tracing ON — records message text; unset MULTICA_WECOM_TRACE when done")
				}

				// Scan-code install: the admin scans a QR in WeCom and the bot is
				// created and bound without anyone handling its secret. The
				// worker drives the WeCom calls out of band and runs even when
				// the scan flow is off, so a session already in flight reaches a
				// terminal state instead of spinning in the admin's dialog.
				var wecomProvider wecom.Provider
				wecomSourceID := strings.TrimSpace(os.Getenv("MULTICA_WECOM_SOURCE_ID"))
				if wecomSourceID == "" {
					wecomSourceID = wecom.DefaultSourceID
				}
				if provider, provErr := wecom.NewHTTPProvider(wecom.HTTPProviderConfig{
					SourceID: wecomSourceID,
					Logger:   slog.Default(),
				}); provErr != nil {
					slog.Error("wecom: QR provider init failed; scan install disabled", "error", provErr)
				} else {
					wecomProvider = provider
				}
				// Assigned through the interface only when non-nil: a nil
				// *InstallationService in a BotBinder is a non-nil interface,
				// which would defeat Configured() and panic at finalize.
				var wecomBotBinder wecom.BotBinder
				if svc, instErr := wecom.NewInstallationService(queries, pool, box); instErr != nil {
					slog.Error("wecom: InstallationService init failed; scan install disabled", "error", instErr)
				} else {
					wecomBotBinder = svc
				}
				wecomInstall := wecom.NewInstallService(queries, pool, wecomBotBinder, wecom.InstallServiceConfig{
					Provider: wecomProvider,
					Box:      box,
					Logger:   slog.Default(),
				})
				// Same typed-nil hazard: the supervisor is nil when its lease
				// configuration is invalid, and a nil *Supervisor in the
				// Notifier interface would panic on the first scanned bot.
				var wecomInstallNotifier wecom.Notifier
				if h.ChannelSupervisor != nil {
					wecomInstallNotifier = h.ChannelSupervisor
				}
				h.WecomInstall = wecomInstall
				h.WecomInstallWorker = wecom.NewInstallWorker(wecomInstall, wecom.InstallWorkerConfig{
					Bus:        bus,
					Supervisor: wecomInstallNotifier,
				})

				slog.Info("wecom integration enabled (smart bot, long connection)")
				// REPLICA TOPOLOGY: WeCom outbound (agent replies + inbox
				// pushes) is written only by the replica holding each bot's
				// in-process WebSocket lease. With a sharded/dual realtime relay,
				// an EventChatDone/EventInboxNew published on another replica is
				// forwarded to the lease holder; without one (legacy relay mode,
				// or no Redis) it cannot reach the lease holder and is dropped,
				// so the backend has to run as a single replica. This is stated
				// conditionally rather than gated on a replica-count signal: the
				// server has no reliable count here, and REDIS_URL means "Redis
				// configured" (it also gates rate limiting), not "more than one
				// replica". See wecom/outbound.go and SELF_HOSTING.md.
				if opts.WecomRelayOutbound != nil {
					slog.Info("wecom integration: cross-replica outbound routing enabled — agent replies and inbox pushes produced on a replica that does not hold the bot's WebSocket lease are forwarded to the lease holder over the realtime relay. A reply produced while NO replica holds a live connection (every one mid-reconnect) is still lost; see wecom/relay_outbound.go.")
				} else {
					slog.Warn("wecom integration: WeCom agent replies and inbox pushes are delivered only by the replica holding each bot's WebSocket lease. If you run more than one backend replica, responses produced on a replica that does not hold the lease will be dropped — run the WeCom-enabled backend as a single replica, or run a sharded/dual realtime relay (REDIS_URL), which enables cross-replica outbound routing.")
				}
			}
		}
	} else {
		logSecretboxGateDisabled("wecom integration", "MULTICA_WECOM_SECRET_KEY", err)
	}

	// WeChat iLink needs only an at-rest key; users authorize their bot by QR.
	if key, err := secretbox.LoadKey("MULTICA_WEIXIN_SECRET_KEY"); err == nil {
		box, boxErr := newSecretBox("MULTICA_WEIXIN_SECRET_KEY", key)
		if boxErr != nil {
			slog.Error("weixin: encryption setup failed", "error", boxErr)
		} else if install, installErr := weixin.NewInstallService(queries, pool, box); installErr != nil {
			slog.Error("weixin: install service setup failed", "error", installErr)
		} else {
			outbound := weixin.NewOutbound(queries, box, slog.Default())
			media := weixin.NewMediaResolver(nil, nil)
			if store != nil {
				media = weixin.NewMediaResolver(store, engine.NewDBMediaIntentLedger(queries))
				outbound.EnableFileDelivery(store)
				h.DeclareChannelFileDelivery(string(weixin.TypeWeixin))
			}
			channelRouter.Register(weixin.TypeWeixin, weixin.NewWeixinResolverSet(queries, pool, outbound, outbound.Typing, media))
			weixin.RegisterWeixin(channelRegistry, weixin.ChannelDeps{Queries: queries, Box: box, Logger: slog.Default(), Typing: outbound.Typing, Bus: bus})
			outbound.Register(bus)
			h.WeixinInstall, h.WeixinOutbound = install, outbound
			slog.Info("weixin integration enabled (QR login and long polling)")
		}
	} else {
		logSecretboxGateDisabled("weixin integration", "MULTICA_WEIXIN_SECRET_KEY", err)
	}

	// ShareCRM (纷享销客) uses one outbound SSE connection per BYO installation.
	// The appSecret is encrypted at rest; the integration is inert unless
	// MULTICA_SHARECRM_SECRET_KEY is configured.
	if sharecrmKey, err := secretbox.LoadKey("MULTICA_SHARECRM_SECRET_KEY"); err == nil {
		box, err := newSecretBox("MULTICA_SHARECRM_SECRET_KEY", sharecrmKey)
		if err != nil {
			slog.Error("sharecrm: secretbox.New failed; integration disabled", "error", err)
		} else {
			sharecrmClient := sharecrm.NewClient(nil)
			bindingSvc := sharecrm.NewBindingTokenService(queries, pool)
			h.ShareCRMBindingTokens = bindingSvc
			replier := sharecrm.NewOutboundReplier(sharecrm.OutboundReplierConfig{
				Binding: bindingSvc,
				Decrypt: box.Open,
				Client:  sharecrmClient,
				AppURL:  appURLFromEnv(),
				Logger:  slog.Default(),
			})
			ack := sharecrm.NewAckNotifier(sharecrmClient, box.Open, slog.Default())
			var sharecrmMedia engine.MediaResolver
			if store != nil {
				sharecrmMedia = sharecrm.NewMediaResolver(store, engine.NewDBMediaIntentLedger(queries), slog.Default())
			}
			channelRouter.Register(sharecrm.TypeShareCRM, sharecrm.NewShareCRMResolverSet(queries, pool, replier, ack, sharecrmMedia))
			h.RegisterChannelExternalSessionIDResolver(string(sharecrm.TypeShareCRM), sharecrm.ExternalSessionIDFromBindingConfig)
			sharecrm.NewOutbound(queries, box.Open, sharecrmClient, slog.Default()).WithAppURL(appURLFromEnv()).Register(bus)
			sharecrm.RegisterShareCRM(channelRegistry, sharecrm.ChannelDeps{
				Decrypt: box.Open,
				Client:  sharecrmClient,
				Logger:  slog.Default(),
			})
			installSvc, installErr := sharecrm.NewInstallService(queries, pool, box, slog.Default())
			if installErr != nil {
				slog.Error("sharecrm: InstallService init failed; install disabled", "error", installErr)
			} else {
				h.ShareCRMInstall = installSvc
			}
			slog.Info("sharecrm integration enabled (BYO per-installation SSE mode)")
		}
	} else {
		logSecretboxGateDisabled("sharecrm integration", "MULTICA_SHARECRM_SECRET_KEY", err)
	}

	// Telegram integration. Same shape as Slack: BYO bot token pasted at
	// install, one getUpdates long-polling loop per active installation
	// supervised by the shared engine.Supervisor, resolvers on the generic
	// channel_* tables, outbound streaming via throttled editMessageText on
	// the event bus. Gated by MULTICA_TELEGRAM_SECRET_KEY (the at-rest token
	// encryption key); when unset the handlers return 503 and no Factory is
	// registered.
	if telegramKey, err := secretbox.LoadKey("MULTICA_TELEGRAM_SECRET_KEY"); err == nil {
		box, err := newSecretBox("MULTICA_TELEGRAM_SECRET_KEY", telegramKey)
		if err != nil {
			slog.Error("telegram: secretbox.New failed; telegram integration disabled", "error", err)
		} else {
			telegramBindingSvc := telegram.NewBindingTokenService(queries, pool)
			h.TelegramBindingTokens = telegramBindingSvc
			telegramReplier := telegram.NewOutboundReplier(telegram.OutboundReplierConfig{
				Binding: telegramBindingSvc,
				Decrypt: box.Open,
				// The bind link (/telegram/bind) is a web-app page: app URL, not
				// the API URL. Mirrors the Slack replier.
				AppURL: appURLFromEnv(),
				Logger: slog.Default(),
			})
			telegramTyping := telegram.NewTypingNotifier(box.Open, "", nil, slog.Default())
			// Media both ways needs object storage: inbound photos/files become
			// chat attachments only when there is somewhere to put the bytes,
			// and the agent is promised outbound file delivery only where the
			// same storage exists to read them back from. One `if` decides both
			// halves so the capability and the promise cannot drift (same rule
			// as WeCom above).
			var telegramMedia engine.MediaResolver
			telegramOutbound := telegram.NewOutbound(queries, box.Open, "", nil, slog.Default())
			// How much of a run's tool calls the streamed reply shows: auto
			// (default), off, summary or detail.
			progressMode, known := telegram.ParseProgressMode(os.Getenv("MULTICA_TELEGRAM_TOOL_PROGRESS"))
			if !known {
				slog.Warn("telegram: unknown MULTICA_TELEGRAM_TOOL_PROGRESS; using auto",
					"value", os.Getenv("MULTICA_TELEGRAM_TOOL_PROGRESS"))
			}
			telegramOutbound.SetProgressMode(progressMode)
			telegramOutbound.SetAppURL(appURLFromEnv())
			if store != nil {
				telegramMedia = telegram.NewMediaResolver(box.Open, store, engine.NewDBMediaIntentLedger(queries), "", nil, slog.Default())
				telegramOutbound.EnableFileDelivery(store)
				h.DeclareChannelFileDelivery(string(telegram.TypeTelegram))
			}
			channelRouter.Register(telegram.TypeTelegram, telegram.NewTelegramResolverSet(queries, pool, telegramReplier, telegramTyping, telegramMedia))
			telegramOutbound.Register(bus)
			h.TelegramOutbound = telegramOutbound

			// Per-installation inbound: the Supervisor builds + supervises one
			// long-polling loop per active Telegram installation.
			telegram.RegisterTelegram(channelRegistry, telegram.ChannelDeps{
				Decrypt:           box.Open,
				Logger:            slog.Default(),
				RecentContextSize: telegram.DefaultRecentContextSize,
				AcceptsMedia:      store != nil,
				MoveChat:          telegram.NewChatMover(queries),
				AlbumLedger:       telegram.NewAlbumLedger(queries),
			})

			installSvc, ierr := telegram.NewInstallService(queries, pool, box, slog.Default())
			if ierr != nil {
				slog.Error("telegram: InstallService init failed; install disabled", "error", ierr)
			} else {
				h.TelegramInstall = installSvc
			}
			slog.Info("telegram integration enabled (per-installation long polling)")
		}
	} else {
		logSecretboxGateDisabled("telegram integration", "MULTICA_TELEGRAM_SECRET_KEY", err)
	}

	// Composio integration (MUL-3720). Gated by COMPOSIO_API_KEY plus the
	// composio_mcp_apps feature flag. The env var is the project-scoped key the
	// standalone SDK authenticates Composio with (sent as x-api-key; the project
	// is resolved from the key, so NO project id is configured). When unset or
	// flag-disabled the whole block is skipped and the composio HTTP handlers
	// return 503; existing deployments are unaffected. An operator opts in by
	// setting COMPOSIO_API_KEY plus a callback base
	// (COMPOSIO_CALLBACK_BASE_URL, falling back to MULTICA_PUBLIC_URL). The
	// toolkit→auth-config mapping is NOT configured here — it is resolved
	// dynamically from the project's /auth_configs at request time, so enabling
	// a toolkit is a dashboard action, not a redeploy. State signing uses
	// COMPOSIO_STATE_SECRET, or a key derived from JWT_SECRET when that is unset.
	// COMPOSIO_BASE_URL replaces the Composio API root; local environments set
	// it to scripts/fake-composio.mjs. Unset means the real Composio API.
	if composioAPIKey := strings.TrimSpace(os.Getenv("COMPOSIO_API_KEY")); composioAPIKey != "" {
		if !featureflags.ComposioMCPAppsEnabled(context.Background(), opts.FeatureFlags) {
			slog.Info("composio integration disabled (feature flag off)")
		} else {
			composioBaseURL := strings.TrimSpace(os.Getenv("COMPOSIO_BASE_URL"))
			if composioBaseURL != "" {
				slog.Warn("composio: COMPOSIO_BASE_URL overrides the Composio API", "base_url", composioBaseURL)
			}
			sdkClient, err := composiosdk.NewClient(composiosdk.Options{APIKey: composioAPIKey, BaseURL: composioBaseURL})
			if err != nil {
				slog.Error("composio: SDK client init failed; composio integration disabled", "error", err)
			} else {
				stateSecret := composioStateSecret()
				callbackBase := composioCallbackBaseURL(signupConfig.PublicURL)
				switch {
				case len(stateSecret) == 0:
					slog.Error("composio: no state secret (set COMPOSIO_STATE_SECRET or JWT_SECRET); composio integration disabled")
				case callbackBase == "":
					slog.Error("composio: no callback base url (set COMPOSIO_CALLBACK_BASE_URL or MULTICA_PUBLIC_URL); composio integration disabled")
				default:
					svc, serr := composiointeg.NewService(sdkClient, queries, composiointeg.Config{
						StateSecret:     stateSecret,
						CallbackBaseURL: callbackBase,
						FrontendBaseURL: appURLFromEnv(),
					})
					if serr != nil {
						slog.Error("composio: service init failed; composio integration disabled", "error", serr)
					} else {
						h.Composio = svc
						// Team Apps accounts are a paid feature (MUL-9491): the
						// callback re-checks it right before writing an account.
						svc.SetTeamConnectGate(h.TeamAppConnectGate)
						// Connected Apps v2 (MUL-8516): runs reach their apps
						// through the Multica gateway, which holds the Composio
						// key and applies account rules and confirmations.
						appsCfg := connectedapps.Config{
							Queries:       queries,
							TxStarter:     pool,
							Composio:      svc,
							TokenSecret:   connectedapps.DeriveTokenSecret(stateSecret),
							PublicBaseURL: callbackBase,
							Bus:           bus,
						}
						// Monthly app calls (MUL-10047) are metered only
						// while Multica Cloud is connected.
						if h.Entitlements != nil {
							appsCfg.CallQuota = service.AppToolCallQuota{
								Queries: queries, Entitlements: h.Entitlements, TxStarter: pool, Bus: bus,
							}
						}
						// Remote MCP apps (MUL-9792) and native Feishu / Lark
						// CLI app (MUL-11014) store OAuth tokens and app
						// credentials at rest, so they share
						// MULTICA_APPS_SECRET_KEY; without it both stay off
						// and Composio apps work as before.
						if appsKey, kerr := secretbox.LoadKey("MULTICA_APPS_SECRET_KEY"); kerr == nil {
							if box, berr := newSecretBox("MULTICA_APPS_SECRET_KEY", appsKey); berr == nil {
								appsCfg.SecretBox, appsCfg.DB = box, pool
							} else {
								slog.Error("connected apps: secretbox.New failed; remote MCP and Feishu / Lark CLI apps disabled", "error", berr)
							}
						} else {
							logSecretboxGateDisabled("connected apps: remote MCP and Feishu / Lark CLI apps", "MULTICA_APPS_SECRET_KEY", kerr)
						}
						appsSvc, aerr := connectedapps.New(appsCfg)
						if aerr != nil {
							slog.Error("connected apps: init failed; agents run without apps", "error", aerr)
						} else {
							appsSvc.SetResumer(h)
							appsSvc.SetTeamConnectGate(h.TeamAppConnectGate)
							h.ConnectedApps = appsSvc
						}
						// Stage 3 (MUL-3721) hook: feed the per-task MCP
						// overlay builder into TaskService so every Enqueue*
						// path attaches the initiator user's Composio session
						// URL to the task row before the daemon claims it.
						// taskSvc already exists by this point — it was
						// constructed inside NewHandler — and exposes its
						// Composio field for exactly this kind of late wiring,
						// so no Handler-level mutation is needed.
						if h.TaskService != nil && h.ConnectedApps != nil {
							h.TaskService.Composio = h.ConnectedApps
						}
						slog.Info("composio integration enabled")
					}
				}
			}
		}
	} else {
		slog.Info("composio integration disabled (COMPOSIO_API_KEY not set)")
	}

	// VCS at-rest encryption: the box encrypts per-workspace access tokens and
	// webhook secrets for token-based providers (Forgejo / Gitea / GitLab).
	// Without it, connect/webhook handlers return 503 (so a misconfigured
	// self-host never stores plaintext secrets).
	if vcsKey, err := secretbox.LoadKey("MULTICA_VCS_SECRET_KEY"); err == nil {
		box, err := newSecretBox("MULTICA_VCS_SECRET_KEY", vcsKey)
		if err != nil {
			slog.Error("vcs: secretbox.New failed; vcs integration disabled", "error", err)
		} else {
			h.VCSSecretBox = box
			slog.Info("vcs integration enabled")
		}
	} else {
		logSecretboxGateDisabled("vcs integration", "MULTICA_VCS_SECRET_KEY", err)
	}

	// Two-step verification seals each account's authenticator secret with a
	// dedicated deployment key. Without it nobody can set two-step
	// verification up, so a secret is never stored in the clear.
	if twoFactorKey, err := secretbox.LoadKey(auth.TwoFactorSecretKeyEnv); err == nil {
		box, err := newSecretBox(auth.TwoFactorSecretKeyEnv, twoFactorKey)
		if err != nil {
			slog.Error("two-step verification: secretbox.New failed; setup disabled", "error", err)
		} else {
			h.TwoFactorSecretBox = box
			slog.Info("two-step verification key configured")
		}
	} else {
		logSecretboxGateDisabled("two-step verification setup", auth.TwoFactorSecretKeyEnv, err)
	}

	// Passkeys are bound to the domain the app is served from, over HTTPS
	// (or localhost). Where the app URL is not that, nobody can add or use
	// one and two-step verification keeps its other methods.
	if passkeys, err := auth.NewPasskeyRelyingParty(appURLFromEnv(), os.Getenv(auth.PasskeyRPIDEnv), allowedOrigins()); err == nil {
		h.Passkeys = passkeys
		slog.Info("two-step verification passkeys configured", "rp_id", passkeys.Config.RPID, "origins", passkeys.Config.RPOrigins)
	} else {
		slog.Info("two-step verification passkeys unavailable", "reason", err.Error())
	}

	// Plugin secrets use a dedicated deployment key. Keeping this separate from
	// VCS and channel secrets gives operators an isolated rotation and blast
	// radius; without it, saving a `secret` config field fails closed rather
	// than storing plaintext.
	if pluginKey, err := secretbox.LoadKey("MULTICA_PLUGIN_SECRET_KEY"); err == nil {
		box, err := secretbox.New(pluginKey)
		if err != nil {
			slog.Error("plugins: secretbox.New failed; Plugin secrets disabled", "error", err)
		} else if h.PluginService != nil {
			h.PluginService.Secrets = box
			// The same deployment key, kept raw as well. Sealing and signing
			// need different things from it: a secret config value is sealed
			// and later opened, while a hook signature must be REPRODUCED on
			// demand, which a box cannot do. Each installation's signing secret
			// is derived from this rather than stored, so no row holds a usable
			// one.
			h.PluginService.DeploymentKey = pluginKey
			h.PluginSurfaceTokens, err = handler.NewPluginSurfaceTokenBox(pluginKey)
			if err != nil {
				slog.Error("plugins: surface token key derivation failed; surfaces disabled", "error", err)
			}
			slog.Info("Plugin secret encryption enabled")
		}
	} else {
		logSecretboxGateDisabled("Plugin secrets", "MULTICA_PLUGIN_SECRET_KEY", err)
	}

	// Hook engine. Event-triggered hooks are dispatched off the bus onto a
	// worker pool: Bus.Publish runs listeners inline on the publishing request's
	// goroutine, so anything that dials a third-party endpoint from there would
	// put an outside server on the critical path of creating an issue.
	if h.PluginService != nil {
		h.PluginService.Callbacks = service.NewCallbackTokens()
		// Omitted rather than sent relative: a third-party hook server cannot
		// call a path-only URL, and a broken absolute URL is harder to diagnose
		// than an absent one.
		if baseURL := pluginActionBaseURL(signupConfig.PublicURL); baseURL != "" {
			h.PluginService.CallbackBaseURL = baseURL
		} else {
			slog.Warn("plugins: MULTICA_PLUGIN_API_URL and MULTICA_PUBLIC_URL are not set; hook callbacks will carry no callback_url")
		}
		// The flag reaches the event path only through the service: a worker has
		// no request to read it from.
		h.PluginService.FeatureFlags = h.FeatureFlags
		pluginEvents := service.NewPluginEventDispatcher(h.PluginService)
		service.SubscribePluginEvents(bus, pluginEvents)
	}

	if opts.HeartbeatScheduler != nil {
		h.HeartbeatScheduler = opts.HeartbeatScheduler
	}
	// Auth caches: PAT cache is shared between the regular Auth middleware,
	// the DaemonAuth fallback (mul_) path, and the revoke handler
	// (invalidate). DaemonTokenCache backs the DaemonAuth mdt_ path. Both
	// constructors return nil when cacheRedis is nil — every consumer handles
	// that as "no cache, always hit DB".
	patCache := auth.NewPATCache(cacheRedis)
	daemonTokenCache := auth.NewDaemonTokenCache(cacheRedis)
	h.PATCache = patCache
	h.DaemonTokenCache = daemonTokenCache
	h.MembershipCache = auth.NewMembershipCache(cacheRedis)

	// Empty-claim cache: lets the daemon poll path skip a Postgres
	// scan when a recent check confirmed the runtime had no queued
	// task. Returns nil when cacheRedis is nil — TaskService treats that
	// as "no cache, always hit DB" (existing behavior).
	h.TaskService.EmptyClaim = service.NewEmptyClaimCache(cacheRedis)
	// Stale-dispatch reclaim has a separate schedule because an empty queued
	// verdict cannot represent a claim response lost after commit. Missing or
	// failed Redis state keeps the historical PostgreSQL fallback.
	h.TaskService.ReclaimCheck = service.NewReclaimCheckCache(cacheRedis)

	// Wire WS heartbeat after stores are finalized so the WS path uses the
	// same (possibly Redis-backed) stores as the HTTP path.
	daemonHub.SetHeartbeatHandler(h.HandleDaemonWSHeartbeat)
	// WS-first claim (MUL-4257): route daemon:rpc_request frames (e.g.
	// tasks.claim) through the same handlers as the HTTP endpoints.
	daemonHub.SetRPCHandler(h.DaemonRPCHandler)
	health := newServerHealth(pool)

	r := chi.NewRouter()

	// One trusted-proxy list (MULTICA_TRUSTED_PROXIES) for every consumer of
	// the client address: RequestMetadata resolves it once per request, and
	// the rate limiters, webhooks, request log and WebSocket origin check
	// all read that result.
	trustedProxies := signupConfig.TrustedProxies

	// Global middleware
	r.Use(middleware.RequestMetadata(trustedProxies))
	r.Use(middleware.ClientMetadata)
	r.Use(middleware.RequestLogger)
	if opts.HTTPMetrics != nil {
		r.Use(opts.HTTPMetrics.Middleware)
	}
	r.Use(chimw.Recoverer)
	r.Use(h.PluginSurfaceHostBoundary)
	r.Use(middleware.ContentSecurityPolicy)
	r.Use(middleware.SecurityHeaders)

	// Share allowed origins with WebSocket origin checker.
	realtime.SetAllowedOrigins(origins)

	// The WebSocket origin check honors X-Forwarded-Host only from the same
	// trusted proxies.
	realtime.SetTrustedProxies(trustedProxies)

	r.Use(cors.Handler(cors.Options{
		AllowedOrigins:   origins,
		AllowedMethods:   []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowedHeaders:   corsAllowedHeaders,
		ExposedHeaders:   corsExposedHeaders,
		AllowCredentials: true,
		// Seconds a browser may reuse a preflight result for the same
		// (origin, URL, method/headers). 7200 is Chromium's cap (Firefox caps
		// at 86400, WebKit at 600); anything shorter re-preflights URLs the
		// web app revisits every few minutes, e.g. 60s fallback polls.
		MaxAge: 7200,
	}))

	// Health / readiness checks
	r.Get("/health", health.liveHandler)
	r.Get("/readyz", health.readyHandler)
	r.Get("/healthz", health.readyHandler)

	// Realtime subsystem metrics — connection counts, slow-client evictions,
	// and per-event-type send QPS counters. Exposed as JSON so it can be
	// scraped by ops or surfaced in the admin UI without adding a Prometheus
	// dependency. See MUL-1138 (Phase 0).
	//
	// Access is restricted (MUL-1342): when REALTIME_METRICS_TOKEN is set,
	// callers must present it via Authorization: Bearer <token>. When the
	// env var is unset the handler only serves loopback callers so local
	// dev keeps working without exposing the metrics on a public listener.
	r.Get("/health/realtime", realtimeMetricsHandler(os.Getenv("REALTIME_METRICS_TOKEN")))

	// WebSocket
	mc := &membershipChecker{queries: queries}
	hub.SetMembershipChecker(mc)
	pr := &patResolver{queries: queries, cache: patCache}
	slugResolver := realtime.SlugResolver(func(ctx context.Context, slug string) (string, error) {
		ws, err := queries.GetWorkspaceBySlug(ctx, slug)
		if err != nil {
			return "", err
		}
		return util.UUIDToString(ws.ID), nil
	})
	r.Get("/ws", func(w http.ResponseWriter, r *http.Request) {
		realtime.HandleWebSocket(hub, mc, pr, slugResolver, w, r)
	})

	// Live doc editing. Editors authenticate with a ticket from
	// POST /api/docs/{id}/collab-ticket. The service calls back on its own
	// listener (collabCallbackRouter), not this one.
	if h.Collab != nil {
		r.Get("/collab", h.Collab.Proxy(
			envPositiveInt("COLLAB_MAX_SOCKETS_PER_CLIENT", defaultCollabMaxSocketsPerClient),
			func(r *http.Request) string { return middleware.RateLimitKey(r, trustedProxies) },
		).ServeHTTP)
		// A service still pointed at this listener hears why, instead of a
		// 404 it would take for a deleted doc.
		r.HandleFunc("/internal/collab/*", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "collab callbacks are served on COLLAB_CALLBACK_ADDR, not the public listener", http.StatusForbidden)
		})
	}

	// Capability-authenticated attachment download (MUL-5292). Public by
	// necessity: a native download (Electron's webContents.downloadURL, a
	// cross-site webview <img>) carries neither Authorization nor a session
	// cookie, so there is nothing here for middleware.Auth to read. The
	// short-lived, single-attachment signature in the query is the credential,
	// and it is only ever minted by the AUTHENTICATED GET
	// /api/attachments/{id} after that request's membership check passed.
	// The authenticated /api/attachments/{id}/download route below is
	// unchanged — this one is purely additive.
	r.Get("/api/attachments/{id}/signed-download", h.DownloadAttachmentWithCapability)

	// Avatar serving. Public for the same reason as the capability download
	// above: the auth cookie is SameSite=Strict, so an auth-gated URL cannot
	// be a native <img src> from Desktop / mobile webview or a split-origin
	// self-hosted web app. The HMAC signature in the path is the credential.
	// It covers the storage key, only image keys resolve, and the object must
	// be avatar-class — see server/internal/handler/avatar.go (MUL-5393 /
	// #6024).
	r.Get("/api/avatars/{sig}/*", h.ServeAvatar)
	// Fixed public pixel art. The workspace-specific suggestion is authenticated below.
	r.Get(handler.RobotAvatarPath+"{robotPNG}", handler.ServeRobotAvatar)

	// Hosted plugin documents are capability-authenticated and intentionally
	// outside the session middleware: the configured content origin must stay
	// cookie-free. The encrypted path token binds the installation, immutable
	// version, surface and one bridge challenge.
	r.Get("/plugin-surfaces/{token}", h.ServePluginSurface)

	// Auth (public) — per-IP rate limiting (IPv6 aggregated by /64).
	// When Redis is configured (or REDIS_URL is set), auth routes fail closed
	// with 503 if Redis is unavailable so an outage cannot disable brute-force
	// protection. When REDIS_URL is unset (single-node self-host or local dev),
	// fall back to a bounded in-memory per-IP limiter instead of a no-op.
	redisConfigured := strings.TrimSpace(os.Getenv("REDIS_URL")) != ""
	if rdb == nil {
		if redisConfigured {
			slog.Error("auth rate limiting failing closed: REDIS_URL is set but Redis client is unavailable")
		} else {
			slog.Info("auth rate limiting using in-memory per-IP limiter: REDIS_URL not configured")
		}
	}
	authRateLimiter := func(limit int, window time.Duration) func(http.Handler) http.Handler {
		if rdb != nil {
			return middleware.RateLimitFailClosed(rdb, limit, window, trustedProxies)
		}
		if redisConfigured {
			return middleware.RateLimitFailClosed(nil, limit, window, trustedProxies)
		}
		return middleware.MemoryRateLimit(limit, window, trustedProxies)
	}
	authRL := authRateLimiter(envPositiveInt("RATE_LIMIT_AUTH", 5), time.Minute)
	authVerifyRL := authRateLimiter(envPositiveInt("RATE_LIMIT_AUTH_VERIFY", 20), time.Minute)
	contactSalesRL := middleware.RateLimit(rdb, envPositiveInt("RATE_LIMIT_CONTACT_SALES", 5), time.Hour, trustedProxies)
	siteStarReadRL := middleware.RateLimit(rdb, envPositiveInt("RATE_LIMIT_SITE_STAR_READ", 30), time.Minute, trustedProxies)
	siteStarSpinRL := middleware.RateLimit(rdb, envPositiveInt("RATE_LIMIT_SITE_STAR_SPIN", 40), time.Minute, trustedProxies)
	r.With(authRL).Post("/auth/send-code", h.SendCode)
	r.With(authVerifyRL).Post("/auth/verify-code", h.VerifyCode)
	r.With(authRL).Post("/auth/google", h.GoogleLogin)
	// Second step of a sign-in for an account with two-step verification.
	r.With(authVerifyRL).Post("/auth/two-factor", h.CompleteTwoFactorLogin)
	// Starts the passkey ceremony that step can be answered with.
	r.With(authVerifyRL).Post("/auth/two-factor/passkey", h.BeginPasskeySignIn)
	// Signing in with a passkey alone: it carries both factors.
	r.With(authVerifyRL).Post("/auth/passkey/begin", h.BeginDirectPasskeySignIn)
	r.With(authVerifyRL).Post("/auth/passkey/finish", h.CompleteDirectPasskeySignIn)
	// `multica login --remote` redeems its one-time code here (MUL-11130).
	// Public because the CLI has no credential yet; redeeming also needs the
	// PKCE verifier only that CLI holds.
	r.With(authVerifyRL).Post("/auth/cli-login", h.ExchangeCLILoginCode)
	r.Post("/auth/logout", h.Logout)

	// Public API
	r.Get("/api/config", h.GetConfig)
	r.With(contactSalesRL).Post("/api/contact-sales", h.CreateContactSales)
	// The marketing site's shared footer star. Reads and spins live on
	// separate paths because the limiter keys on path and IP.
	r.With(siteStarReadRL).Get("/api/site/star", h.GetSiteStar)
	r.With(siteStarSpinRL).Post("/api/site/star/turns", h.AddSiteStarTurns)
	// Public share-link preview — no auth: shows the workspace name/slug and
	// inviter so a not-yet-logged-in visitor can see what they're joining.
	r.Get("/api/share-links/{code}", h.GetShareLinkInfo)

	// Webhook ingress for autopilots. Outside the authenticated group on
	// purpose: the bearer token in the URL path IS the credential. Workspace
	// context is derived from the trigger row, never from request headers.
	r.Post("/api/webhooks/autopilots/{token}", h.HandleAutopilotWebhook)
	// GitHub App webhook (no Multica auth — requests are authenticated via
	// HMAC-SHA256 signature in the handler) and post-install setup callback.
	r.Post("/api/webhooks/github", h.HandleGitHubWebhook)
	r.Get("/api/github/setup", h.GitHubSetupCallback)
	// Slack OAuth callback (no Multica auth in the path — it is hit by Slack's
	// browser redirect; the workspace/agent/initiator are recovered from the
	// sealed state). It exchanges the code, upserts the install, then bounces
	// the browser back to Settings → Integrations.
	// VCS webhook for token-based providers (Forgejo / Gitea / GitLab). No Multica
	// auth — authenticated per-connection by the provider's signature scheme;
	// the connection id in the path selects the workspace, provider, and
	// decryption secret.
	r.Post("/api/webhooks/vcs/{connectionId}", h.HandleVCSWebhook)
	// Stripe webhook (no Multica auth — Stripe signs the raw body
	// with a shared secret, the multica-cloud upstream verifies. We
	// only forward the bytes + the Stripe-Signature header; see
	// HandleCloudBillingStripeWebhook for the rationale).
	r.Post("/api/webhooks/stripe", h.HandleCloudBillingStripeWebhook)

	// Composio OAuth callback (MUL-3843). NOT under the Auth group on purpose:
	// Composio 302-redirects the user's browser here at the end of the OAuth
	// flow, and the cookie session is frequently absent (expired session,
	// SameSite=Strict / Safari ITP stripping cross-site cookies, private
	// windows, self-hosted callbacks on a different subdomain). Identity is NOT
	// taken from the session — it comes from the HMAC-signed `state` query
	// param, which CompleteCallback verifies (signature, expiry, replay) before
	// doing anything. h.Composio == nil still returns 503. Keeping it inside the
	// Auth group made a missing cookie a hard 401, breaking the flow for exactly
	// the browsers above; the other four composio endpoints stay session-gated.
	r.Get("/api/integrations/composio/callback", h.ComposioCallback)
	// Apps MCP gateway (MUL-8516). Outside the Auth group: a run presents its
	// task-scoped bearer token, verified by the gateway itself.
	r.Post("/api/apps/mcp", h.AppsGateway)
	r.Post("/api/apps/mcp/{app}", h.AppsRemoteGateway)
	// Native Lark/Feishu CLI app proxy (MUL-11014). Authenticated by the
	// task-scoped run token presented by the daemon's local auth sidecar.
	r.Post("/api/apps/lark/proxy", h.AppsLarkProxy)
	// Remote MCP app OAuth callback (MUL-9792). Public for the same reason
	// as the Composio callback; the sealed state identifies the handshake.
	r.Get("/api/apps/oauth/callback", h.AppsOAuthCallback)

	// Daemon API routes (require daemon token or valid user token)
	r.Route("/api/daemon", func(r chi.Router) {
		r.Use(middleware.DaemonAuth(queries, patCache, daemonTokenCache))

		r.Post("/register", h.DaemonRegister)
		r.Post("/deregister", h.DaemonDeregister)
		r.Post("/heartbeat", h.DaemonHeartbeat)
		r.Get("/ws", h.DaemonWebSocket)
		r.Get("/workspaces", h.ListDaemonWorkspaces)
		r.Get("/workspaces/{workspaceId}/repos", h.GetDaemonWorkspaceRepos)
		r.Get("/workspaces/{workspaceId}/runtime-profiles", h.DaemonListRuntimeProfiles)

		// Agent-triggered plugin hooks. The daemon's local MCP server calls
		// this when an agent picks one of its tools; the server makes the
		// signed request so the daemon never holds the signing secret.
		r.Post("/tasks/{id}/plugin-hooks", h.InvokeAgentPluginHook)
		// The broker asks for an mcp hook's credential at connection time, so
		// a secret never sits in a task record.
		r.Get("/tasks/{id}/plugin-mcp/{contributionId}/credential", h.ResolvePluginMCPCredential)

		r.Post("/runtimes/{runtimeId}/tasks/claim", h.ClaimTaskByRuntime)
		// Canonical machine-level batch claim (MUL-4257). `/claim` is a
		// transitional alias; the daemon coordinator targets the canonical
		// path.
		r.Post("/tasks/claim", h.ClaimTasksByRuntime)
		r.Post("/claim", h.ClaimTasksByRuntime)
		r.Post("/runtimes/{runtimeId}/tasks/{taskId}/prepare-lease", h.ExtendTaskPrepareLease)
		r.Post("/runtimes/{runtimeId}/tasks/{taskId}/skill-bundles/resolve", h.ResolveTaskSkillBundles)
		r.Get("/runtimes/{runtimeId}/tasks/pending", h.ListPendingTasksByRuntime)
		r.Post("/runtimes/{runtimeId}/restart/{restartId}/result", h.ReportRestart)
		r.Post("/runtimes/{runtimeId}/update/{updateId}/result", h.ReportUpdateResult)
		r.Post("/runtimes/{runtimeId}/cli-tools", h.ReportDaemonCLITools)
		r.Post("/runtimes/{runtimeId}/rate-limits", h.ReportRuntimeRateLimits)
		r.Post("/runtimes/{runtimeId}/models/{requestId}/result", h.ReportModelListResult)
		r.Post("/runtimes/{runtimeId}/local-skills/{requestId}/result", h.ReportLocalSkillListResult)
		r.Post("/runtimes/{runtimeId}/local-skills/import/{requestId}/result", h.ReportLocalSkillImportResult)
		r.Post("/runtimes/{runtimeId}/environment-commands/claim", h.ClaimEnvironmentCommands)
		r.Post("/runtimes/{runtimeId}/environment-commands/{commandId}/result", h.ReportEnvironmentCommandResult)
		r.Post("/runtimes/{runtimeId}/github-star/claim", h.ClaimDaemonGithubStarRequest)
		r.Post("/runtimes/{runtimeId}/github-star/{requestId}/complete", h.CompleteDaemonGithubStarRequest)

		r.Get("/tasks/{taskId}/status", h.GetTaskStatus)
		r.Post("/tasks/{taskId}/start", h.StartTask)
		r.Post("/tasks/{taskId}/supplements/claim", h.ClaimTaskSupplement)
		r.Post("/tasks/{taskId}/supplements/{commentId}/ack", h.AckTaskSupplement)
		r.Post("/tasks/{taskId}/wait-local-directory", h.MarkTaskWaitingLocalDirectory)
		r.Post("/tasks/{taskId}/progress", h.ReportTaskProgress)
		r.Post("/tasks/{taskId}/complete", h.CompleteTask)
		r.Post("/tasks/{taskId}/fail", h.FailTask)
		r.Post("/tasks/{taskId}/usage", h.ReportTaskUsage)
		r.Post("/tasks/{taskId}/environments", h.ReportTaskEnvironments)
		r.Post("/tasks/{taskId}/environment-configs", h.ReportTaskEnvironmentConfigs)
		r.Post("/tasks/{taskId}/context-receipt", h.ReportTaskContextReceipt)
		r.Post("/tasks/{taskId}/rate-limits", h.ReportTaskRateLimits)
		r.Post("/tasks/{taskId}/messages", h.ReportTaskMessages)
		r.Get("/tasks/{taskId}/messages", h.ListTaskMessages)
		r.Post("/tasks/{taskId}/cancel-ack", h.AckTaskCancelled)
		r.Post("/tasks/{taskId}/process-cleanup-confirmed", h.ConfirmTaskProcessCleanup)

		r.Post("/workspaces/{workspaceId}/issues/gc-check", h.BatchIssueGCCheck)
		r.Post("/workspaces/{workspaceId}/gc-check", h.BatchWorkspaceGCCheck)
		r.Post("/workspaces/{workspaceId}/github/repo-token", h.IssueDaemonGitHubRepoToken)
		r.Post("/workspaces/{workspaceId}/github/sync-prs", h.SyncDaemonGitHubPRs)
		r.Get("/workspaces/{workspaceId}/github/local-prs", h.ListDaemonLocalGitHubPRs)
		r.Get("/issues/{issueId}/gc-check", h.GetIssueGCCheck)
		r.Get("/chat-sessions/{sessionId}/gc-check", h.GetChatSessionGCCheck)
		r.Get("/autopilot-runs/{runId}/gc-check", h.GetAutopilotRunGCCheck)
		r.Get("/tasks/{taskId}/gc-check", h.GetTaskGCCheck)

		r.Post("/runtimes/{runtimeId}/recover-orphans", h.RecoverOrphanedTasks)
		r.Post("/tasks/{taskId}/session", h.PinTaskSession)
	})

	// Public Multica MCP Gateway (Streamable HTTP JSON-RPC 2.0, MUL-10911)
	// and OAuth 2.1 Authorization Server (MUL-10948).
	// Accepts Bearer OAuth 2.1 access tokens (moa_) and personal access tokens
	// (mul_) — never cookies or mat_ task tokens — and dispatches solely to the
	// curated internal domain router below with X-Actor-Source: mcp stamped server-side.
	mcpPublicURL := strings.TrimRight(strings.TrimSpace(os.Getenv("MULTICA_PUBLIC_URL")), "/")
	mcpOAuthService := mcpoauth.New(mcpoauth.Config{
		Queries:      queries,
		Pool:         pool,
		AppURL:       appURLFromEnv(),
		PublicAPIURL: mcpPublicURL,
	})
	mcpOAuthDCRRL := middleware.RateLimit(rdb, envPositiveInt("RATE_LIMIT_MCP_OAUTH_DCR", 20), time.Hour, trustedProxies)
	r.Group(func(r chi.Router) {
		r.Use(mcpoauth.PublicCORS)
		r.Get("/.well-known/oauth-protected-resource", mcpOAuthService.HandleProtectedResourceMetadata)
		r.Get("/.well-known/oauth-protected-resource/*", mcpOAuthService.HandleProtectedResourceMetadata)
		r.Get("/.well-known/oauth-authorization-server", mcpOAuthService.HandleAuthorizationServerMetadata)
		r.Get("/.well-known/openid-configuration", mcpOAuthService.HandleAuthorizationServerMetadata)
		r.Options("/.well-known/oauth-protected-resource", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
		r.Options("/.well-known/oauth-protected-resource/*", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
		r.Options("/.well-known/oauth-authorization-server", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
		r.Options("/.well-known/openid-configuration", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
		r.Get("/oauth/authorize", mcpOAuthService.HandleAuthorizeRedirect)
		r.With(mcpOAuthDCRRL).Post("/oauth/register", mcpOAuthService.HandleRegister)
		r.Options("/oauth/register", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
		r.Post("/oauth/token", mcpOAuthService.HandleToken)
		r.Options("/oauth/token", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
		r.Post("/oauth/revoke", mcpOAuthService.HandleRevoke)
		r.Options("/oauth/revoke", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	})

	mcpService := publicmcp.New(publicmcp.Config{
		Backend: newPublicMCPBackendRouter(h, queries),
		AppURL:  appURLFromEnv(),
		Queries: queries,
	})
	r.Group(func(r chi.Router) {
		r.Use(mcpoauth.PublicCORS)
		r.Use(middleware.MCPAuthWithPublicURL(queries, patCache, mcpPublicURL))
		r.Use(middleware.MCPRateLimit(rdb, envPositiveInt("RATE_LIMIT_PUBLIC_MCP", 120), time.Minute))
		r.Handle("/mcp", mcpService)
		r.Handle("/w/{slug}/mcp", mcpService)
		r.Handle("/api/mcp", mcpService)
		r.Handle("/api/w/{slug}/mcp", mcpService)
	})

	// Public Plugin Action API. This is the stable, globally versioned contract
	// exposed on the Plugin API origin. It accepts only mpi_/mpc_ bearer tokens;
	// browser sessions use the bridge group below and cannot cross this trust
	// boundary even when both hostnames route to the same Go service.
	r.Group(func(r chi.Router) {
		r.Use(middleware.PluginBearerOnly)
		r.Use(middleware.PluginRateLimit(rdb, envPositiveInt("RATE_LIMIT_PLUGIN_API", 120), time.Minute))
		r.Route(publicapiv1.BasePath, func(r chi.Router) {
			registerPluginActionRoutes(r, h)
			r.NotFound(publicapiv1.NotFound)
			r.MethodNotAllowed(publicapiv1.MethodNotAllowed)
		})
	})

	// Per-caller limit on every authenticated REST route below (MUL-11336).
	// Mounted on each group, so a route added to one is limited without more
	// configuration; TestAPIRateLimitCoversRESTRoutes holds that.
	apiRateLimitRedis := opts.APIRateLimitRedis
	if apiRateLimitRedis == nil {
		apiRateLimitRedis = rdb
	}
	apiRateLimiter := newAPIRateLimiter(apiRateLimitConfigFromEnv(trustedProxies), apiRateLimitRedis, queries, entitlementClient, opts.BusinessMetrics)

	// Browser-session relay for sandboxed plugin surfaces. The iframe talks to
	// the host over MessagePort; the host calls this internal route with the
	// signed-in user's session and the installation header. Keeping it outside
	// /v1 prevents the Public API from accepting session cookies.
	r.Group(func(r chi.Router) {
		r.Use(apiRateLimiter.AuthFailures)
		r.Use(middleware.Auth(queries, patCache, cfSigner))
		r.Use(apiRateLimiter.Middleware)
		r.Route(pluginBridgePrefix, func(r chi.Router) {
			registerPluginActionRoutes(r, h)
			// ui / manual only. `event` is dispatched by the host off the event
			// bus; `agent` arrives over MCP rather than this HTTP endpoint.
			r.Post("/hooks/{key}", h.InvokePluginHook)
		})
	})

	r.Group(func(r chi.Router) {
		r.Use(apiRateLimiter.AuthFailures)
		r.Use(middleware.Auth(queries, patCache, cfSigner))
		r.Use(apiRateLimiter.Middleware)
		r.Use(middleware.RefreshCloudFrontCookies(cfSigner))

		// Plugin Action API. Called by the HOST PAGE on the signed-in user's
		// session after a surface asks for something over the postMessage
		// bridge — the iframe holds no credential and never reaches these
		// directly. Which installation is speaking arrives in a header the
		// host sets; the workspace is derived from that installation rather
		// than trusted from the client, and membership is then checked
		// against it. Sits in the user-scoped group for that reason: there is
		// no workspace in the path to gate on.
		// --- User-scoped routes (no workspace context required) ---
		r.Get("/api/theme-store/themes", h.ListStoreThemes)
		r.Get("/api/theme-store/themes/{themeId}/package", h.GetStoreThemePackage)
		r.Get("/api/theme-store/themes/{themeId}/screenshots/{mode}", h.GetStoreThemeScreenshot)
		r.Get("/api/me", h.GetMe)
		r.With(handler.RequireHumanActor).Post("/api/me/browser-push", h.BrowserPush)
		// A task token authenticates as its runtime owner whoever triggered
		// the run. The profile is who the person is, so changing it needs that
		// owner behind the run (RequireSelf) or a human credential; the other
		// account records follow the person who started a run of their own
		// agent (RequireTrigger).
		r.With(h.RequireSelf).Patch("/api/me", h.UpdateMe)
		r.With(handler.RequireHumanActor).Get("/api/me/github/connect", h.MyGitHubConnect)
		r.With(handler.RequireHumanActor).Delete("/api/me/github", h.DisconnectMyGitHub)
		r.With(h.RequireTrigger).Patch("/api/me/onboarding", h.PatchOnboarding)
		r.With(h.RequireTrigger).Post("/api/me/onboarding/complete", h.CompleteOnboarding)
		r.With(h.RequireTrigger).Post("/api/me/onboarding/cloud-waitlist", h.JoinCloudWaitlist)
		r.With(h.RequireTrigger).Post("/api/me/whats-new/seen", h.MarkWhatsNewSeen)
		r.With(handler.RequireHumanActor).Post("/api/me/layout-tour/seen", h.MarkLayoutTourSeen)
		r.With(handler.RequireHumanActor).Post("/api/me/star-prompt/claim", h.ClaimStarPromptShowing)
		r.With(handler.RequireHumanActor).Post("/api/me/star-prompt/starred", h.MarkStarPromptStarred)
		r.With(handler.RequireHumanActor).Post("/api/me/star-prompt/dismiss", h.DismissStarPrompt)
		r.With(handler.RequireHumanActor).Post("/api/me/star-prompt/github-star/check", h.CheckStarPromptGithubStar)
		r.With(handler.RequireHumanActor).Post("/api/me/star-prompt/github-star/star", h.StarStarPromptGithubStar)
		// Account deletion (MUL-10578) is for the person themselves, signed in
		// through a session: the handlers also refuse personal access tokens.
		r.With(handler.RequireHumanActor).Get("/api/me/deletion/preflight", h.GetAccountDeletionPreflight)
		r.With(handler.RequireHumanActor).Post("/api/me/deletion/code", h.SendAccountDeletionCode)
		r.With(handler.RequireHumanActor).Post("/api/me/deletion", h.DeleteAccount)
		// Two-step verification settings. The handlers also refuse personal
		// access tokens: only a signed-in session may change them.
		r.Route("/api/me/two-factor", func(r chi.Router) {
			r.Use(handler.RequireHumanActor)
			r.Get("/", h.GetTwoFactorStatus)
			r.With(authRL).Post("/email-code", h.SendTwoFactorEmailCode)
			r.With(authVerifyRL).Post("/totp/setup", h.StartTOTPSetup)
			r.With(authVerifyRL).Post("/totp/confirm", h.ConfirmTOTPSetup)
			r.With(authVerifyRL).Post("/totp/remove", h.RemoveTOTP)
			r.With(authVerifyRL).Post("/passkeys/register/begin", h.BeginPasskeyRegistration)
			r.With(authVerifyRL).Post("/passkeys/register/finish", h.FinishPasskeyRegistration)
			r.With(authVerifyRL).Post("/passkeys/verify/begin", h.BeginPasskeyVerification)
			r.Patch("/passkeys/{id}", h.RenamePasskey)
			r.With(authVerifyRL).Post("/passkeys/{id}/remove", h.RemovePasskey)
			r.With(authVerifyRL).Post("/recovery-codes", h.RegenerateRecoveryCodes)
			r.With(authVerifyRL).Post("/disable", h.DisableTwoFactor)
		})
		// Credential minting is human-only (MUL-8154): an agent task token
		// (mat_) authenticates as its owner, so
		// without this guard a prompt-injected agent could trade its scoped,
		// short-lived credential for a 30-day session JWT.
		r.With(handler.RequireHumanActor).Post("/api/cli-token", h.IssueCliToken)
		// The browser half of `multica login --remote`: mints the one-time
		// code the user pastes into the CLI (MUL-11130). Same human-only rule.
		r.With(handler.RequireHumanActor, authVerifyRL).Post("/api/cli-login-code", h.CreateCLILoginCode)
		// Sliding session renewal for clients that hold the session as a
		// string (Desktop, mobile). Browsers get theirs re-issued inline by
		// middleware.Auth and never call this (MUL-7436).
		r.Post("/api/auth/refresh", h.RefreshSession)
		r.Post("/api/upload-file", h.UploadFile)
		r.Post("/api/feedback", h.CreateFeedback)
		r.With(handler.RequireHumanActor).Post("/api/client-usage", h.UpsertClientUsage)
		r.With(handler.RequireHumanActor).Get("/api/me/desktop-clients", h.ListRecentDesktopClients)

		// Note (MUL-4309): the generic OpenAI-compatible passthrough endpoints
		// (POST /api/llm/v1/chat/completions[/stream]) were intentionally
		// removed. Exposing a general LLM proxy backed by the deployment's own
		// key let any logged-in user run arbitrary completions on our dime.
		// LLM access is now server-internal only (see pkg/llm); anything the
		// web/client needs must go through a purpose-built business endpoint
		// that fixes the prompt/model server-side (e.g. chat title generation).

		// Attachment download — user-scoped (auth-only), NOT
		// workspace-scoped. The handler self-resolves the workspace
		// from the attachment row and enforces membership inside, so
		// this route is callable as a native browser <img>/<video>
		// src that cannot attach X-Workspace-Slug / X-Workspace-ID
		// headers. Persisting `/api/attachments/<id>/download` into
		// comment markdown depends on this — see MUL-3130. The
		// metadata / delete endpoints below stay workspace-scoped
		// because they are JSON-API consumers that always have
		// workspace context.
		r.Get("/api/attachments/{id}/download", h.DownloadAttachment)
		// Same access shape as /download, for grid tiles' native <img> src.
		r.Get("/api/attachments/{id}/thumbnail", h.GetAttachmentThumbnail)
		// The original of a thumbnailed image, for copying it from a tile.
		r.Get("/api/attachments/{id}/original", h.GetAttachmentOriginal)
		// Markdown links may point to an attachment in a different workspace.
		// Resolve that workspace from the row and check membership before minting
		// a fresh URL; the workspace-scoped metadata route stays unchanged.
		r.Get("/api/attachments/{id}/download-metadata", h.GetAttachmentForDownload)

		r.Route("/api/workspaces", func(r chi.Router) {
			r.Get("/", h.ListWorkspaces)
			r.With(h.RequireSelf).Post("/", h.CreateWorkspace)
			r.Route("/{id}", func(r chi.Router) {
				// Member-level access
				r.Group(func(r chi.Router) {
					r.Use(middleware.RequireWorkspaceMemberFromURL(queries, "id"))
					r.Get("/", h.GetWorkspace)
					r.With(h.RequireTrigger).Put("/pin", h.SetWorkspacePinned)
					r.Get("/members", h.ListMembersWithUser)
					// Paid-feature states for read-only and upgrade UI; the
					// server enforces on every write regardless.
					r.Get("/features", h.GetWorkspaceFeatures)
					// The plan's member and guest limits for upgrade UI; every admission
					// is checked on the server regardless.
					r.Get("/member-limit", h.GetMemberLimit)
					r.Get("/guest-limit", h.GetGuestLimit)
					r.Get("/storage-usage", h.GetStorageUsage)
					r.Get("/app-call-usage", h.GetAppCallUsage)
					r.With(handler.RequireHumanActor).Post("/leave", h.LeaveWorkspace)
					r.Get("/invitations", h.ListWorkspaceInvitations)
					// Listing GitHub installations is member-visible so the
					// integrations tab no longer renders blank for non-admins;
					// the handler strips the management handle and adds a
					// can_manage hint so the UI can gate connect/disconnect.
					r.Get("/github/installations", h.ListGitHubInstallations)
					// VCS connections (Forgejo / Gitea / GitLab) — member-visible
					// for the same reason as GitHub installations; connect /
					// disconnect are admin-gated in the group below.
					r.Get("/vcs/connections", h.ListVCSConnections)
					r.Get("/qoder", h.GetQoderConnection)
					r.Get("/qoder/agents", h.ListQoderAgents)
					// Custom runtime profiles — listing/reading is member-visible
					// (the Runtime page renders for everyone; create/edit/delete
					// are admin-gated below).
					r.Get("/runtime-profiles", h.ListRuntimeProfiles)
					r.Get("/runtime-profiles/{profileId}", h.GetRuntimeProfile)
					// The workspace MCP library — member-visible so an agent
					// owner can see what is available to add to their agent.
					// The payload is names and transports only; the stored
					// entries are write-only.
					r.Get("/mcp-servers", h.ListWorkspaceMcpServers)
					// Installed Plugins are member-visible so a member can
					// see what is mounted in their workspace and which scopes
					// it holds; install / configure / remove stay admin-only.
					r.Get("/plugins", h.ListPlugins)
					// One short-lived hosted surface launch. Member-visible
					// because opening an issue is what asks for it; executable
					// bytes stay off the authenticated app/API origin.
					r.Get("/plugins/{installationId}/surfaces/{surfaceKey}/launch", h.GetPluginSurfaceLaunch)
				})
				// Admin-level access
				r.Group(func(r chi.Router) {
					r.Use(middleware.RequireWorkspaceRoleFromURL(queries, "id", "owner", "admin"))
					// Workspace settings, the shared MCP library and runtime
					// profiles decide what every agent runs, so only a human
					// changes them: a run of an admin's own agent may be
					// steered by the content it works on.
					r.With(handler.RequireHumanActor).Put("/", h.UpdateWorkspace)
					r.With(handler.RequireHumanActor).Patch("/", h.UpdateWorkspace)
					// Who belongs to the workspace, and with what role, is decided by a
					// human: an agent run would otherwise manage members with its
					// runtime owner's authority.
					r.With(handler.RequireHumanActor).Post("/members", h.CreateInvitation)
					r.Route("/members/{memberId}", func(r chi.Router) {
						r.Use(handler.RequireHumanActor)
						r.Patch("/", h.UpdateMember)
						r.Delete("/", h.DeleteMember)
						r.Put("/projects", h.SetMemberProjects)
					})
					r.With(handler.RequireHumanActor).Delete("/invitations/{invitationId}", h.RevokeInvitation)
					// Curating the shared MCP library is an admin action.
					// Creating an entry binds it to no agent; an agent owner
					// adds it to their own agent through the agent routes.
					r.With(handler.RequireHumanActor).Post("/mcp-servers", h.CreateWorkspaceMcpServer)
					r.With(handler.RequireHumanActor).Put("/mcp-servers/{serverId}", h.UpdateWorkspaceMcpServer)
					r.With(handler.RequireHumanActor).Delete("/mcp-servers/{serverId}", h.DeleteWorkspaceMcpServer)
					r.With(handler.RequireHumanActor).Post("/share-links", h.CreateShareLink)
					r.With(handler.RequireHumanActor).Delete("/share-links/{linkId}", h.RevokeShareLink)
					r.With(handler.RequireHumanActor).Get("/share-links", h.ListShareLinks)
					// Freeing attachment storage deletes files for the whole
					// workspace, so only a human admin does it (MUL-11338).
					r.With(handler.RequireHumanActor).Post("/storage-cleanup/preview", h.PreviewStorageCleanup)
					r.With(handler.RequireHumanActor).Post("/storage-cleanup", h.RunStorageCleanup)
					// Custom runtime profile mutations (admin-only).
					r.With(handler.RequireHumanActor).Post("/runtime-profiles", h.CreateRuntimeProfile)
					r.With(handler.RequireHumanActor).Patch("/runtime-profiles/{profileId}", h.UpdateRuntimeProfile)
					r.With(handler.RequireHumanActor).Put("/runtime-profiles/{profileId}", h.UpdateRuntimeProfile)
					r.With(handler.RequireHumanActor).Delete("/runtime-profiles/{profileId}", h.DeleteRuntimeProfile)
					// Publishing. The author uploads an artifact bundle and we
					// store it; a version is immutable once published, so
					// there is no update route here by design.
					r.Get("/plugins/packages", h.ListPluginPackages)
					// A run keeps the role of the people behind it, but
					// plugin consent also requires a human credential.
					r.With(handler.RequireHumanActor).Post("/plugins/packages", h.PublishPluginPackage)
					r.With(handler.RequireHumanActor).Post("/plugins/packages/local", h.PublishLocalPluginPackage)
					r.With(handler.RequireHumanActor).Delete("/plugins/packages/{packageId}", h.DeletePluginPackage)
					// Installing a Plugin is two steps on purpose: preview
					// reads the published version's manifest and returns the
					// scope list without writing anything, so the consent
					// screen has something to show before an installation
					// exists. Both steps name the same version id, which is
					// what makes the approved manifest and the running code
					// the same artifact.
					r.With(handler.RequireHumanActor).Post("/plugins/preview", h.PreviewPlugin)
					r.With(handler.RequireHumanActor).Post("/plugins", h.InstallPlugin)
					r.Get("/plugins/{installationId}/invocations", h.ListPluginInvocations)
					r.With(handler.RequireHumanActor).Post("/plugins/{installationId}/token", h.RotatePluginToken)
					r.With(handler.RequireHumanActor).Delete("/plugins/{installationId}/token", h.RevokePluginToken)
					// mcp-transport approval. Discovery adopts nothing; the PUT
					// is the grant, and it pins the tools by schema digest.
					r.Get("/plugins/{installationId}/mcp/{hookKey}/tools", h.ListPluginMCPTools)
					r.With(handler.RequireHumanActor).Put("/plugins/{installationId}/mcp/{hookKey}/tools", h.ApprovePluginMCPTools)
					r.With(handler.RequireHumanActor).Put("/plugins/{installationId}/config", h.ConfigurePlugin)
					r.With(handler.RequireHumanActor).Post("/plugins/{installationId}/enable", h.EnablePlugin)
					r.With(handler.RequireHumanActor).Post("/plugins/{installationId}/disable", h.DisablePlugin)
					r.With(handler.RequireHumanActor).Delete("/plugins/{installationId}", h.UninstallPlugin)
				})
				// Owner-only access
				r.With(middleware.RequireWorkspaceRoleFromURL(queries, "id", "owner")).Delete("/", h.DeleteWorkspace)

				// GitHub integration — connect / disconnect remain admin-only;
				// the read-only list endpoint lives in the member-level group
				// above so non-admins can see the workspace's connection state.
				r.Group(func(r chi.Router) {
					r.Use(middleware.RequireWorkspaceRoleFromURL(queries, "id", "owner", "admin"))
					// Connecting a code host hands the workspace its credentials
					// and webhooks; only a human does that.
					r.Use(handler.RequireHumanActor)
					r.Get("/github/connect", h.GitHubConnect)
					r.Post("/github/installations", h.BindGitHubInstallation)
					r.Get("/github/installations/{installationId}/repositories", h.ListGitHubInstallationRepositories)
					r.Delete("/github/installations/{installationId}", h.DeleteGitHubInstallation)
					// VCS management and repository discovery (admin-only).
					r.Post("/vcs/connections", h.ConnectVCS)
					r.Get("/vcs/connections/{connectionId}/repositories", h.ListVCSConnectionRepositories)
					r.Put("/qoder", h.SaveQoderConnection)
					r.Post("/qoder/check", h.CheckQoderConnection)
					r.Post("/qoder/environments", h.ListQoderEnvironments)
					r.Post("/qoder/stop", h.StopQoderConnection)
					r.Post("/qoder/resume", h.ResumeQoderConnection)
					r.Delete("/qoder", h.DisconnectQoderConnection)
					r.Post("/vcs/connections/{connectionId}/rotate-webhook", h.RotateVCSConnectionWebhook)
					r.Delete("/vcs/connections/{connectionId}", h.DeleteVCSConnection)
				})

				// Chat-platform bots (Lark through Telegram) are installed, bound and
				// revoked by people in the browser; agent runs never manage them.
				//
				// Lark integration. Every endpoint here only requires
				// workspace membership at the router; the real authorization
				// is per-agent and enforced inside each handler via
				// canManageAgent (agent owner OR workspace owner/admin), so an
				// agent's owner can bind/manage their own agent's Bot without
				// being a workspace admin (MUL-4213). The router can't make
				// that call itself: begin identifies the agent by an
				// `agent_id` query param and revoke by an installation id,
				// neither of which is a URL param the role middleware sees.
				//   - Listing stays member-visible (same rationale as GitHub:
				//     the Integrations tab must render for non-admins so they
				//     see "wired up by whom").
				//   - Begin / status / revoke each load the target agent and
				//     run canManageAgent (status gates on the session
				//     initiator or an admin) before doing anything.
				r.Group(func(r chi.Router) {
					r.Use(middleware.RequireWorkspaceMemberFromURL(queries, "id"))
					r.Use(handler.RequireHumanActor)
					r.Get("/lark/installations", h.ListLarkInstallations)
					r.Delete("/lark/installations/{installationId}", h.RevokeLarkInstallation)
					// Device-flow scan-to-install. Begin opens a new
					// registration session against Lark and returns
					// the QR-code URL; the frontend dialog then polls
					// /install/{sessionId}/status until success or
					// terminal failure.
					r.Post("/lark/install/begin", h.BeginLarkInstall)
					r.Get("/lark/install/{sessionId}/status", h.GetLarkInstallStatus)
				})

				// Slack integration (MUL-3666). Like Lark, DingTalk and WeChat,
				// every endpoint here requires workspace membership at the router;
				// install and revoke enforce per-agent canManageAgent (with an
				// owner/admin fallback for orphaned installations).
				r.Group(func(r chi.Router) {
					r.Use(middleware.RequireWorkspaceMemberFromURL(queries, "id"))
					r.Use(handler.RequireHumanActor)
					r.Get("/slack/installations", h.ListSlackInstallations)
					r.Delete("/slack/installations/{installationId}", h.RevokeSlackInstallation)
					r.Post("/slack/install/byo", h.RegisterSlackBYO)
					r.Get("/wecom/installations", h.ListWecomInstallations)
				})
				r.Group(func(r chi.Router) {
					r.Use(middleware.RequireWorkspaceRoleFromURL(queries, "id", "owner", "admin"))
					r.Use(handler.RequireHumanActor)
					r.Delete("/wecom/installations/{installationId}", h.RevokeWecomInstallation)
					r.Post("/wecom/install/byo", h.RegisterWecomBYO)
					// Scan-code install creates and binds a bot, so it sits with
					// the manual install and the revoke: whoever can connect a
					// bot this way can also disconnect it.
					r.Post("/wecom/install/begin", h.BeginWecomInstall)
					r.Get("/wecom/install/{sessionId}", h.GetWecomInstallStatus)
				})

				r.Group(func(r chi.Router) {
					r.Use(middleware.RequireWorkspaceMemberFromURL(queries, "id"))
					r.Use(handler.RequireHumanActor)
					r.Get("/dingtalk/installations", h.ListDingTalkInstallations)
					r.Get("/dingtalk/groups", h.ListDingTalkGroups)
					r.Delete("/dingtalk/installations/{installationId}/groups/{conversationId}", h.ForgetDingTalkGroup)
					r.Delete("/dingtalk/installations/{installationId}", h.RevokeDingTalkInstallation)
					r.Post("/dingtalk/install/byo", h.RegisterDingTalkBYO)
				})

				r.Group(func(r chi.Router) {
					r.Use(middleware.RequireWorkspaceMemberFromURL(queries, "id"))
					r.Use(handler.RequireHumanActor)
					r.Get("/weixin/installations", h.ListWeixinInstallations)
					r.Post("/weixin/logins", h.BeginWeixinLogin)
					r.Post("/weixin/logins/{loginId}/poll", h.PollWeixinLogin)
					r.Delete("/weixin/logins/{loginId}", h.CancelWeixinLogin)
					r.Delete("/weixin/installations/{installationId}", h.RevokeWeixinInstallation)
				})

				// Telegram integration. Same admin/member split as Slack:
				// listing is member-visible; install + revoke are admin-only.
				r.Group(func(r chi.Router) {
					r.Use(middleware.RequireWorkspaceMemberFromURL(queries, "id"))
					r.Use(handler.RequireHumanActor)
					r.Get("/telegram/installations", h.ListTelegramInstallations)
				})
				r.Group(func(r chi.Router) {
					r.Use(middleware.RequireWorkspaceRoleFromURL(queries, "id", "owner", "admin"))
					r.Use(handler.RequireHumanActor)
					r.Delete("/telegram/installations/{installationId}", h.RevokeTelegramInstallation)
					r.Post("/telegram/install", h.RegisterTelegramBot)
				})

				r.Group(func(r chi.Router) {
					r.Use(middleware.RequireWorkspaceMemberFromURL(queries, "id"))
					r.Get("/sharecrm/installations", h.ListShareCRMInstallations)
				})
				r.Group(func(r chi.Router) {
					r.Use(middleware.RequireWorkspaceRoleFromURL(queries, "id", "owner", "admin"))
					r.Delete("/sharecrm/installations/{installationId}", h.RevokeShareCRMInstallation)
					r.Post("/sharecrm/install/byo", h.RegisterShareCRMBYO)
				})
			})
		})

		// The caller's own chat-account links. Like two-step verification, the
		// handlers also refuse personal access tokens.
		r.With(handler.RequireHumanActor).Post("/api/channel-binding/preview", h.PreviewChannelBinding)
		r.With(handler.RequireHumanActor).Get("/api/me/channel-bindings", h.ListMyChannelBindings)
		r.With(handler.RequireHumanActor).Delete("/api/me/channel-bindings/{bindingId}", h.DeleteMyChannelBinding)

		// Binding redemption ties a chat-platform account to the caller, so only
		// the person may redeem; an agent run would bind it to its runtime owner.
		//
		// Lark binding-token redemption. NOT workspace-scoped because
		// the redeemer hits this BEFORE they have any workspace
		// context — the redemption itself is what mints their
		// lark_user_binding row. Identity comes from the session;
		// the token only proves "this open_id requested binding," and
		// is combined with the logged-in user to create the mapping.
		r.With(handler.RequireHumanActor).Post("/api/lark/binding/redeem", h.RedeemLarkBindingToken)
		// Slack binding-token redemption. Same rationale as Lark: NOT
		// workspace-scoped because the redeemer hits this before they have any
		// workspace context — the redemption itself mints their binding row. The
		// logged-in user (from the session) is bound to the Slack id the token
		// carries.
		r.With(handler.RequireHumanActor).Post("/api/slack/binding/redeem", h.RedeemSlackBindingToken)
		// DingTalk binding redemption is user-scoped for the same reason as
		// Slack: the token is redeemed before workspace context is selected.
		r.With(handler.RequireHumanActor).Post("/api/dingtalk/binding/redeem", h.RedeemDingTalkBindingToken)
		// WeCom smart-bot binding-token redemption. Same rationale as
		// Lark/Slack: the session is the source of truth for the redeemer's
		// Multica identity; the token only carries the WeCom userid to bind.
		r.With(handler.RequireHumanActor).Post("/api/wecom/binding/redeem", h.RedeemWecomBindingToken)
		// Telegram binding-token redemption. Same rationale: not
		// workspace-scoped, identity from the session, token proves only
		// "this Telegram user id requested binding".
		r.With(handler.RequireHumanActor).Post("/api/telegram/binding/redeem", h.RedeemTelegramBindingToken)
		// ShareCRM binding-token redemption. Same rationale: not
		// workspace-scoped, identity from the session, token proves only
		// "this ShareCRM user id requested binding".
		r.With(handler.RequireHumanActor).Post("/api/sharecrm/binding/redeem", h.RedeemShareCRMBindingToken)
		// Composio integration (MUL-3720). User-scoped (no workspace context):
		// a connection belongs to a user. These four require a logged-in
		// session; the OAuth callback is the outlier and lives outside the Auth
		// group (registered above with the other public OAuth/webhook routes —
		// see MUL-3843). All return 503 when COMPOSIO_API_KEY is unset.
		r.Route("/api/integrations/composio", func(r chi.Router) {
			r.Use(handler.RequireHumanActor)
			r.Post("/connect/init", h.ComposioConnectInit)
			r.Get("/toolkits", h.ListComposioToolkits)
			r.Get("/connections", h.ListComposioConnections)
			r.Delete("/connections/{id}", h.DeleteComposioConnection)
			r.Get("/connections/{id}/impact", h.GetComposioConnectionImpact)
		})

		// User-scoped invitation routes (no workspace context required).
		// Joining a workspace is the person's own decision, never an agent
		// run's: a task token is not bound to the workspace it would join.
		r.Group(func(r chi.Router) {
			r.Use(handler.RequireHumanActor)
			r.Get("/api/invitations", h.ListMyInvitations)
			r.Get("/api/invitations/{id}", h.GetMyInvitation)
			r.Post("/api/invitations/{id}/accept", h.AcceptInvitation)
			r.Post("/api/invitations/{id}/decline", h.DeclineInvitation)
			r.Post("/api/share-links/join", h.JoinByShareLink)
		})

		// PAT management is human-only (MUL-8154): a machine credential must
		// not mint a non-expiring PAT, enumerate the owner's PATs, or revoke
		// them. /current/renew already accepts only mul_ PATs, which are human
		// credentials, so the group-wide guard does not change its behavior.
		r.Route("/api/tokens", func(r chi.Router) {
			r.Use(handler.RequireHumanActor)
			r.Get("/", h.ListPersonalAccessTokens)
			r.Post("/", h.CreatePersonalAccessToken)
			r.Post("/current/renew", h.RenewCurrentPersonalAccessToken)
			r.Delete("/{id}", h.RevokePersonalAccessToken)
		})

		// Public MCP OAuth 2.1 consent & grant management is human-only:
		// machine credentials (agents, PATs with X-Actor-Source, MCP tokens)
		// must never approve OAuth clients or list/revoke a user's grants.
		r.Route("/api/oauth/mcp", func(r chi.Router) {
			r.Use(handler.RequireHumanActor)
			r.Get("/client", mcpOAuthService.HandleGetClientInfo)
			r.Post("/authorize", mcpOAuthService.HandleAuthorize)
			r.Get("/grants", mcpOAuthService.HandleListGrants)
			r.Delete("/grants/{id}", mcpOAuthService.HandleRevokeGrant)
		})

		// Cloud Billing proxy. multica-cloud serves billing on its
		// shared :8080 /api/v1 listener. All routes here forward
		// to /api/v1/billing/* with X-User-ID stamped from the
		// authenticated context.
		//
		// User-scoped (account-level), NOT workspace-scoped — sits
		// outside the RequireWorkspaceMember group so a user can
		// inspect their balance, top up, and open the Billing Portal
		// without an active workspace selected. The upstream owner
		// model is single-user; X-Workspace-ID would be ignored even
		// if we sent it. The Stripe webhook is the public outlier
		// and lives outside the entire Auth group (see above).
		//
		// IMPORTANT — task-token actors are blocked here. The Auth
		// middleware happily turns an mat_ task token into a normal
		// X-User-ID stamp (so agents can comment, claim issues, etc.
		// as their owner), but billing is account-level and a running
		// agent reading its owner's balance / opening a checkout
		// session is the kind of lateral-movement we're explicitly
		// trying to prevent. handler.RequireHumanActor checks the
		// authoritative server-set X-Actor-Source header and 403s
		// any task-token request. See actor_guards.go for the full
		// rationale.
		r.Route("/api/cloud-billing", func(r chi.Router) {
			r.Use(handler.RequireHumanActor)

			r.Get("/balance", h.GetCloudBillingBalance)
			r.Get("/transactions", h.ListCloudBillingTransactions)
			r.Get("/batches", h.ListCloudBillingBatches)
			r.Get("/topups", h.ListCloudBillingTopups)
			r.Get("/price-tiers", h.ListCloudBillingPriceTiers)
			r.Post("/checkout-sessions", h.CreateCloudBillingCheckoutSession)
			r.Get("/checkout-sessions/{sessionId}", h.GetCloudBillingCheckoutSession)
			r.Post("/portal-sessions", h.CreateCloudBillingPortalSession)
		})

		// Workspace subscriptions use the same cloud transport and Stripe
		// webhook as the existing owner-credit billing surface, but every request
		// is workspace-scoped. Summary and prices are member-readable. Local role
		// checks cheaply reject unauthorized writes; Cloud remains the final
		// authority and validates every mutation before external writes. Handlers
		// also enforce billing_workspace_subscriptions so a route refactor cannot
		// accidentally bypass the rollout flag.
		r.Route("/api/cloud-subscriptions", func(r chi.Router) {
			r.Use(handler.RequireHumanActor)
			r.Group(func(r chi.Router) {
				r.Use(middleware.RequireWorkspaceMember(queries))
				r.Get("/summary", h.GetCloudWorkspaceSubscriptionSummary)
				r.Get("/prices", h.GetCloudWorkspaceSubscriptionPrices)
			})
			r.Group(func(r chi.Router) {
				r.Use(middleware.RequireWorkspaceRole(queries, "owner", "admin"))
				r.Post("/checkout-sessions", h.CreateCloudWorkspaceSubscriptionCheckout)
				r.Post("/seats/purchase-preview", h.PreviewCloudWorkspaceSubscriptionSeatPurchase)
				r.Post("/seats/purchases", h.PurchaseCloudWorkspaceSubscriptionSeats)
				r.Post("/seats/reconcile", h.ReconcileCloudWorkspaceSubscriptionSeats)
				r.Post("/plan-changes/preview", h.PreviewCloudWorkspaceSubscriptionPlanChange)
				r.Post("/plan-changes", h.ChangeCloudWorkspaceSubscriptionPlan)
				r.Delete("/plan-changes/scheduled", h.CancelCloudWorkspaceScheduledPlanChange)
				r.Post("/portal-sessions", h.CreateCloudWorkspaceSubscriptionPortal)
				r.Post("/trial", h.StartCloudWorkspaceSubscriptionTrial)
				r.Post("/autopilot-addon/checkout-sessions", h.CreateCloudWorkspaceAutopilotAddonCheckout)
				r.Get("/autopilot-addon/checkout-sessions/{sessionId}", h.GetCloudWorkspaceAutopilotAddonCheckout)
			})
		})

		// --- Workspace-scoped routes (all require workspace membership) ---
		r.Group(func(r chi.Router) {
			r.Use(middleware.RequireWorkspaceMember(queries))

			// Assignee frequency
			r.Get("/api/assignee-frequency", h.GetAssigneeFrequency)

			// External Multica MCP call logs (member's own invocations in this workspace, MUL-10961).
			r.With(handler.RequireHumanActor).Get("/api/mcp/logs", h.ListMCPCallLogs)

			// Local search index sync for Web/Desktop (MUL-7754). Human clients
			// only: agents search through /api/issues/search.
			r.Route("/api/search-index", func(r chi.Router) {
				r.Use(handler.RequireHumanActor)
				r.Use(h.RequireLocalSearchIndex)
				r.Get("/manifest", h.GetSearchIndexManifest)
				r.Get("/snapshot", h.GetSearchIndexSnapshot)
				r.Post("/changes", h.ListSearchIndexChanges)
			})

			// Issues
			r.Route("/api/issues", func(r chi.Router) {
				r.Post("/table/groups", h.ListIssueTableGroups)
				r.Post("/table/rows", h.ListIssueTableRows)
				r.Post("/table/facets", h.ListIssueTableFacets)
				r.Get("/search", h.SearchIssues)
				r.Get("/child-progress", h.ChildIssueProgress)
				r.Get("/pull-requests", h.ListIssuePullRequestSummaries)
				r.Get("/children", h.ListChildrenByParents)
				r.Get("/grouped", h.ListGroupedIssues)
				// The caller's issues with an agent result they have not seen
				// yet; backs the sidebar's unread dot.
				r.Get("/unread", h.ListIssueUnread)
				// The caller's subscribed issue ids; backs the "subscribed"
				// relation filter on client-filtered surfaces.
				r.Get("/subscribed", h.ListSubscribedIssueIDs)
				r.Get("/", h.ListIssues)
				// POST twin of GET /api/issues for oversized filter sets
				// (agents-working ids facet) — see QueryIssues.
				r.Post("/query", h.QueryIssues)
				r.Post("/", h.CreateIssue)
				r.Post("/quick-create", h.QuickCreateIssue)
				r.Post("/preview-trigger", h.PreviewIssueTrigger)
				r.Post("/batch-update", h.BatchUpdateIssues)
				r.Post("/batch-delete", h.BatchDeleteIssues)
				r.Route("/{id}", func(r chi.Router) {
					r.Get("/", h.GetIssue)
					r.Put("/", h.UpdateIssue)
					r.Post("/description/edits", h.EditIssueDescription)
					r.Post("/collab-ticket", h.CreateIssueCollabTicket)
					r.Post("/move", h.MoveIssue)
					r.Delete("/", h.DeleteIssue)
					r.Post("/comments/trigger-preview", h.PreviewCommentTriggers)
					r.Post("/comments", h.CreateComment)
					r.Get("/comments/idempotent", h.LookupIdempotentComment)
					r.With(apiRateLimiter.HeavyCommentRead("id")).Get("/comments", h.ListComments)
					r.Get("/pinned-comments", h.ListPinnedComments)
					r.Get("/timeline", h.ListTimeline)
					r.Get("/workflow-handoff", h.PreviewWorkflowHandoff)
					r.Get("/subscribers", h.ListIssueSubscribers)
					r.Post("/subscribe", h.SubscribeToIssue)
					r.Post("/unsubscribe", h.UnsubscribeFromIssue)
					r.Post("/unsubscribe/subtree", h.UnsubscribeFromIssueSubtree)
					r.Post("/unsubscribe/undo", h.UndoUnsubscribeFromIssue)
					r.Post("/read", h.MarkIssueRead)
					r.Post("/unread", h.MarkIssueUnread)
					r.Get("/wakeups", h.ListIssueWakeups)
					r.Post("/wakeups", h.CreateIssueWakeup)
					r.Put("/wakeups/{wakeupID}", h.CreateIssueWakeup)
					r.Post("/wakeups/{wakeupID}/disable", h.DisableIssueWakeup)
					r.Post("/wakeups/{wakeupID}/enable", h.EnableIssueWakeup)
					r.Post("/wakeups/{wakeupID}/restore", h.RestoreIssueWakeup)
					r.Patch("/wakeups/{wakeupID}/instruction", h.EditIssueWakeupInstruction)
					r.Delete("/wakeups/{wakeupID}", h.DeleteIssueWakeup)
					r.Post("/wakeups/{wakeupID}/trigger", h.TriggerIssueWakeup)
					r.Post("/wakeups/{wakeupID}/checkin", h.CheckInIssueWakeup)
					r.Get("/wakeups/{wakeupID}/runs", h.ListIssueWakeupRuns)
					r.Get("/system-wakeups", h.ListIssueSystemWakeups)
					r.Put("/system-wakeups/{rule}", h.UpdateIssueSystemWakeup)
					r.Get("/active-task", h.GetActiveTaskForIssue)
					r.Post("/tasks/{taskId}/cancel", h.CancelTask)
					r.With(handler.RequireHumanActor).Post("/tasks/{taskId}/supplements", h.CreateTaskSupplement)
					r.With(handler.RequireHumanActor).Post("/tasks/{taskId}/supplements/{commentId}/retry", h.RetryTaskSupplement)
					r.Post("/rerun", h.RerunIssue)
					r.Post("/quick-actions/{quickActionId}/run", h.RunQuickAction)
					r.Post("/quick-actions/{quickActionId}/render", h.RenderQuickAction)
					r.Get("/task-runs", h.ListTasksByIssue)
					r.Get("/usage", h.GetIssueUsage)
					r.Post("/reactions", h.AddIssueReaction)
					r.Delete("/reactions", h.RemoveIssueReaction)
					r.Get("/attachments", h.ListAttachments)
					r.Get("/children", h.ListChildIssues)
					r.Get("/tree", h.GetIssueTree)
					r.Get("/duplicates", h.ListIssueDuplicates)
					r.Get("/labels", h.ListLabelsForIssue)
					r.Post("/labels", h.AttachLabel)
					r.Delete("/labels/{labelId}", h.DetachLabel)
					r.Get("/metadata", h.ListIssueMetadata)
					r.Put("/metadata/{key}", h.SetIssueMetadataKey)
					r.Delete("/metadata/{key}", h.DeleteIssueMetadataKey)
					r.Put("/properties/{propertyId}", h.SetIssueProperty)
					r.Delete("/properties/{propertyId}", h.DeleteIssueProperty)
					r.Get("/environments", h.ListIssueEnvironments)
					r.With(handler.RequireHumanActor).Post("/environments/start", h.StartIssueEnvironment)
					r.With(handler.RequireHumanActor).Post("/environments/{environmentId}/stop", h.StopIssueEnvironment)
					r.With(handler.RequireHumanActor).Post("/environments/{environmentId}/restart", h.RestartIssueEnvironment)
					r.Post("/environments/{environmentId}/logs", h.ReadIssueEnvironmentLogs)
					r.Get("/environment-commands/{commandId}", h.GetIssueEnvironmentCommand)
					r.Get("/pull-requests", h.ListPullRequestsForIssue)
					r.Post("/pull-requests", h.LinkIssuePullRequest)
					r.Delete("/pull-requests/{prId}", h.UnlinkIssuePullRequest)
					r.Put("/pr-auto-complete", h.SetIssuePRAutoComplete)
				})
			})

			// Task messages (user-facing, not daemon auth)
			r.Get("/api/tasks/{taskId}/messages", h.ListTaskMessagesByUser)
			r.With(handler.RequireHumanActor).Delete("/api/tasks/{taskId}/messages", h.PurgeTaskTranscript)
			r.Get("/api/tasks/{taskId}/context-receipt", h.GetTaskContextReceipt)
			r.Get("/api/tasks/{taskId}/usage", h.GetTaskUsageByUser)
			r.With(handler.RequireHumanActor).Post("/api/tasks/{taskId}/retry-source-context", h.RetrySourceContextQuickCreate)

			// Issue quick actions (definitions; running one lives under
			// /api/issues/{id}/quick-actions/{quickActionId}/run)
			r.Route("/api/quick-actions", func(r chi.Router) {
				r.Get("/", h.ListQuickActions)
				r.Post("/", h.CreateQuickAction)
				r.Route("/{id}", func(r chi.Router) {
					r.Patch("/", h.UpdateQuickAction)
					r.Delete("/", h.DeleteQuickAction)
				})
			})

			// Custom issue properties (definitions; values live under /api/issues/{id}/properties)
			r.Route("/api/properties", func(r chi.Router) {
				r.Get("/", h.ListProperties)
				r.Post("/", h.CreateProperty)
				r.Route("/{id}", func(r chi.Router) {
					r.Get("/", h.GetProperty)
					r.Patch("/", h.UpdateProperty)
				})
			})

			// Labels
			r.Route("/api/labels", func(r chi.Router) {
				r.Get("/", h.ListLabels)
				r.Post("/", h.CreateLabel)
				r.Route("/{id}", func(r chi.Router) {
					r.Get("/", h.GetLabel)
					r.Put("/", h.UpdateLabel)
					r.Delete("/", h.DeleteLabel)
				})
			})

			// Issue status catalog (MUL-6243). Reads are open to any member —
			// every client needs the catalog to render a status. Writes are
			// gated to workspace owner/admin inside the handlers.
			r.Route("/api/issue-statuses", func(r chi.Router) {
				r.Get("/", h.ListIssueStatuses)
				r.Post("/", h.CreateIssueStatus)
				r.Patch("/reorder", h.ReorderIssueStatuses)
				r.Route("/{id}", func(r chi.Router) {
					r.Patch("/", h.UpdateIssueStatus)
					r.Delete("/", h.ArchiveIssueStatus)
				})
			})

			// Project workflows (MUL-7420). Reads and creates are open to any
			// member; edits and deletes are gated inside the handlers to the
			// workflow's owner and workspace owners/admins (MUL-8120), and
			// switching a project's workflow to admins and the project's lead.
			r.Route("/api/issue-workflows", func(r chi.Router) {
				r.Get("/", h.ListIssueWorkflows)
				r.Post("/", h.CreateIssueWorkflow)
				r.Route("/{id}", func(r chi.Router) {
					r.Get("/", h.GetIssueWorkflow)
					r.Patch("/", h.UpdateIssueWorkflow)
					r.Delete("/", h.DeleteIssueWorkflow)
					r.Put("/handoffs/{status}", h.SetIssueWorkflowHandoff)
					r.Post("/brief", h.PreviewIssueWorkflowBrief)
				})
			})

			// Commercial (server/ee) workspace routes; none in an open-source build.
			extension.MountWorkspaceRoutes(r, h)

			// Docs (PreferTrigger lets a run of someone's own agent access that
			// person's private docs when requested; other runs see workspace docs only).
			r.Route("/api/docs", func(r chi.Router) {
				r.Use(h.PreferTrigger)
				r.Get("/", h.ListDocTree)
				r.Post("/", h.CreateDoc)
				r.Get("/search", h.SearchDocs)
				r.Post("/reorder", h.ReorderDocTree)
				r.Route("/{id}", func(r chi.Router) {
					r.Get("/", h.GetDoc)
					r.Patch("/", h.UpdateDoc)
					r.Post("/edits", h.EditDoc)
					r.Post("/collab-ticket", h.CreateDocCollabTicket)
					r.With(handler.RequireHumanActor).Delete("/", h.DeleteDoc)
					r.Post("/move", h.MoveDoc)
					r.Get("/versions", h.ListDocVersions)
					r.Get("/versions/{number}", h.GetDocVersion)
					r.Get("/task-runs", h.ListDocTaskRuns)
					r.Route("/comments", func(r chi.Router) {
						r.Get("/", h.ListDocComments)
						// Agents reply in discussions; the rest stays with people.
						r.Post("/", h.CreateDocComment)
						r.Group(func(r chi.Router) {
							r.Use(handler.RequireHumanActor)
							r.Post("/{docCommentId}/resolve", h.ResolveDocComment)
							r.Post("/{docCommentId}/reopen", h.ReopenDocComment)
							r.Delete("/{docCommentId}", h.DeleteDocComment)
						})
					})
				})
			})
			r.Route("/api/doc-folders", func(r chi.Router) {
				r.Use(h.PreferTrigger)
				r.Post("/", h.CreateDocFolder)
				r.Route("/{id}", func(r chi.Router) {
					r.Patch("/", h.UpdateDocFolder)
					r.With(handler.RequireHumanActor).Delete("/", h.DeleteDocFolder)
					r.Post("/move", h.MoveDocFolder)
				})
			})

			// Projects
			r.Route("/api/projects", func(r chi.Router) {
				r.Get("/search", h.SearchProjects)
				// Workspace owner only: every private project, joined or not.
				// Human-only: a machine credential carries its owner's user
				// id and must not use the owner's way into private projects.
				r.With(handler.RequireHumanActor).Get("/private", h.ListPrivateProjectsForOwner)
				r.Get("/", h.ListProjects)
				r.Post("/", h.CreateProject)
				r.Route("/{id}", func(r chi.Router) {
					r.Get("/", h.GetProject)
					r.Get("/progress", h.GetProjectProgress)
					r.Get("/activity", h.ListProjectActivity)
					r.Put("/", h.UpdateProject)
					r.Post("/description/edits", h.EditProjectDescription)
					r.With(handler.RequireHumanActor).Get("/checkin", h.ProjectCheckin)
					r.With(handler.RequireHumanActor).Post("/checkin/run", h.ProjectCheckin)
					r.Post("/checkin/silent", h.RecordProjectCheckinSilent)
					r.With(handler.RequireHumanActor).Post("/chat/compact", h.CompactProjectChat)
					r.Delete("/", h.DeleteProject)
					r.With(handler.RequireHumanActor).Post("/join", h.JoinPrivateProject)
					r.Post("/archive", h.ArchiveProject)
					r.Post("/restore", h.RestoreProject)
					r.Post("/workflow", h.SetProjectWorkflow)
					r.Get("/members", h.ListProjectMembers)
					r.Post("/members", h.AddProjectMembers)
					r.Delete("/members/{userId}", h.RemoveProjectMember)
					r.Get("/subscription", h.GetProjectSubscription)
					r.Put("/subscription", h.SubscribeToProject)
					r.Delete("/subscription", h.UnsubscribeFromProject)
					r.Get("/resources", h.ListProjectResources)
					r.Post("/resources", h.CreateProjectResource)
					r.Put("/resources/{resourceId}", h.UpdateProjectResource)
					r.Delete("/resources/{resourceId}", h.DeleteProjectResource)
				})
			})

			// Squads
			r.Route("/api/squads", func(r chi.Router) {
				r.Get("/", h.ListSquads)
				r.Post("/", h.CreateSquad)
				// The squads behind the caller's "my agents" relation; backs
				// that filter on client-filtered surfaces.
				r.Get("/involved", h.ListInvolvedSquadIDs)
				r.Route("/{id}", func(r chi.Router) {
					r.Get("/", h.GetSquad)
					r.Put("/", h.UpdateSquad)
					r.Delete("/", h.DeleteSquad)
					r.Get("/export-preview", h.GetSquadExportPreview)
					r.Post("/export", h.ExportSquad)
					r.Get("/members", h.ListSquadMembers)
					r.Get("/members/status", h.ListSquadMemberStatus)
					r.Get("/briefs", h.ListSquadBriefs)
					r.Post("/members", h.AddSquadMember)
					r.Delete("/members", h.RemoveSquadMember)
					r.Patch("/members/role", h.UpdateSquadMemberRole)
				})
			})

			// Squad leader evaluation (writes to activity_log)
			r.Post("/api/issues/{id}/squad-evaluated", h.RecordSquadLeaderEvaluation)

			// Autopilots
			r.Route("/api/autopilots", func(r chi.Router) {
				r.Get("/", h.ListAutopilots)
				r.Post("/", h.CreateAutopilot)
				r.Get("/cron-preview", h.CronPreview)
				r.Get("/usage", h.GetAutopilotQuotaUsage)
				r.Route("/{id}", func(r chi.Router) {
					r.Get("/", h.GetAutopilot)
					r.Patch("/", h.UpdateAutopilot)
					r.Delete("/", h.DeleteAutopilot)
					r.Post("/trigger", h.TriggerAutopilot)
					r.Get("/runs", h.ListAutopilotRuns)
					r.Get("/runs/{runId}", h.GetAutopilotRun)
					r.Get("/deliveries", h.ListAutopilotDeliveries)
					r.Get("/deliveries/{deliveryId}", h.GetAutopilotDelivery)
					r.Post("/deliveries/{deliveryId}/replay", h.ReplayAutopilotDelivery)
					r.Post("/triggers", h.CreateAutopilotTrigger)
					r.Route("/triggers/{triggerId}", func(r chi.Router) {
						r.Patch("/", h.UpdateAutopilotTrigger)
						r.Delete("/", h.DeleteAutopilotTrigger)
						r.Post("/rotate-webhook-token", h.RotateAutopilotTriggerWebhookToken)
						r.Put("/signing-secret", h.SetAutopilotTriggerSigningSecret)
					})
					r.Post("/collaborators", h.AddAutopilotCollaborator)
					r.Delete("/collaborators/{userId}", h.RemoveAutopilotCollaborator)
				})
			})

			// Pins
			r.Route("/api/pins", func(r chi.Router) {
				r.Use(h.RequireTrigger)
				r.Get("/", h.ListPins)
				r.Post("/", h.CreatePin)
				r.Put("/reorder", h.ReorderPins)
				r.Delete("/{itemType}/{itemId}", h.DeletePin)
			})

			// Saved issue views (MUL-4796). A run of someone's own agent reads
			// and manages that person's views (PreferTrigger); other runs see
			// shared views only.
			r.With(h.RequireTrigger).Get("/api/issue-view-preferences", h.GetIssueViewPreference)
			r.With(h.RequireTrigger).Put("/api/issue-view-preferences", h.PutIssueViewPreference)
			r.Route("/api/issue-views", func(r chi.Router) {
				r.Use(h.PreferTrigger)
				r.Get("/", h.ListIssueViews)
				r.With(h.RequireTrigger).Post("/", h.CreateIssueView)
				r.Route("/{id}", func(r chi.Router) {
					r.Get("/", h.GetIssueViewByID)
					r.Get("/issues", h.ListIssueViewIssues)
					r.Patch("/", h.UpdateIssueView)
					r.Delete("/", h.DeleteIssueView)
				})
			})

			// Attachments
			r.Get("/api/attachments/{id}", h.GetAttachmentByID)
			// /api/attachments/{id}/download is registered in the
			// outer Auth-only group above so it can be loaded as a
			// native <img>/<video> src without workspace headers
			// (MUL-3130). The handler self-resolves the workspace
			// from the attachment row.
			r.Get("/api/attachments/{id}/content", h.GetAttachmentContent)
			r.Get("/api/attachments/{id}/preview-binary", h.GetAttachmentBinaryPreview)
			r.Delete("/api/attachments/{id}", h.DeleteAttachment)

			// Comments
			r.Route("/api/comments/{commentId}", func(r chi.Router) {
				r.With(handler.RequireHumanActor).Get("/sub-issue-preview", h.PreviewCommentSubIssue)
				r.With(handler.RequireHumanActor).Post("/sub-issues", h.CreateCommentSubIssue)
				r.Put("/", h.UpdateComment)
				r.Delete("/", h.DeleteComment)
				// Same handler under a path servers from before #8296 do not
				// route. Clients that promise "replies are kept" call this one,
				// so a request that reaches an older server — mid-rollout, after
				// a rollback, or self-hosted — fails instead of deleting the
				// replies with the comment.
				r.Delete("/keep-replies", h.DeleteComment)
				r.Post("/resolve", h.ResolveComment)
				r.Delete("/resolve", h.UnresolveComment)
				r.Post("/pin", h.PinComment)
				// Agent questions (MUL-7067): a member answers the card.
				r.With(handler.RequireHumanActor).Post("/question-answer", h.AnswerCommentQuestion)
				// ...or closes it without answering (MUL-11760).
				r.With(handler.RequireHumanActor).Post("/question-dismiss", h.DismissCommentQuestion)
				r.Delete("/pin", h.UnpinComment)
				r.Post("/reactions", h.AddReaction)
				r.Delete("/reactions", h.RemoveReaction)
			})

			// Agents
			r.Get("/api/agent-avatars/suggestion", h.SuggestAgentAvatar)
			// Names of agents the caller cannot list but meets in content. Not
			// under /api/agents/{id}, where an older server reads it as an id.
			r.Get("/api/agent-names", h.ListAgentNames)
			r.Route("/api/agents", func(r chi.Router) {
				r.Get("/", h.ListAgents)
				r.Post("/", h.CreateAgent)
				// The workspace's built-in Chief of Staff. Server-owned: the
				// caller supplies only a runtime and a language, so a client
				// cannot mint an agent carrying `system_key` and thereby claim
				// the system instruction layer. Idempotent per workspace.
				r.Post("/mika", h.CreateMikaAgent)
				// Set or remove env keys on many agents at once from the
				// agents list. Same access rule as /{id}/env below, applied
				// per agent; never returns values. See
				// internal/handler/agent_env_batch.go (GH #8765).
				r.Post("/env/batch", h.BatchUpdateAgentEnv)
				r.Route("/{id}", func(r chi.Router) {
					r.Get("/", h.GetAgent)
					r.Put("/", h.UpdateAgent)
					r.Get("/apps", h.ListAgentApps)
					r.With(handler.RequireHumanActor).Put("/apps", h.UpdateAgentApps)
					r.Post("/archive", h.ArchiveAgent)
					r.Post("/restore", h.RestoreAgent)
					r.Post("/cancel-tasks", h.CancelAgentTasks)
					r.Get("/tasks", h.ListAgentTasks)
					r.Get("/dingtalk/groups", h.ListDingTalkGroupsForAgent)
					r.Get("/skills", h.ListAgentSkills)
					r.Put("/skills", h.SetAgentSkills)
					r.Post("/skills/add", h.AddAgentSkills)
					r.Get("/labels", h.ListLabelsForAgent)
					r.Post("/labels", h.AttachLabelToAgent)
					r.Delete("/labels/{labelId}", h.DetachLabelFromAgent)
					r.Put("/skills/{skillId}/enabled", h.SetAgentSkillEnabled)
					r.Put("/runtime-skills/enabled", h.SetAgentRuntimeSkillEnabled)
					r.Delete("/skills/{skillId}", h.RemoveAgentSkill)
					// Workspace MCP servers assigned to this agent. Mirrors
					// the skills routes above: a library entry does nothing
					// until it is added here, and the binding carries its own
					// enabled toggle.
					r.Get("/mcp-servers", h.ListAgentMcpServers)
					r.Post("/mcp-servers", h.AddAgentMcpServer)
					r.Put("/mcp-servers/{serverId}/enabled", h.SetAgentMcpServerEnabled)
					r.Delete("/mcp-servers/{serverId}", h.RemoveAgentMcpServer)
					// Dedicated env-management endpoint. Admits the agent
					// owner or a workspace owner/admin; agent actors are
					// denied. Every reveal / write is audited to
					// activity_log. See MUL-2600, MUL-5438 and
					// internal/handler/agent_env.go.
					r.Get("/env", h.GetAgentEnv)
					r.Put("/env", h.UpdateAgentEnv)
				})
			})

			r.Route("/api/agent-builder/sessions", func(r chi.Router) {
				// The creation studio's unfinished drafts. Builder sessions are
				// invisible to every chat list (their carrier is kind='system'),
				// so this is the only route back to one.
				r.Get("/", h.ListAgentBuilderSessions)
				r.Post("/", h.CreateAgentBuilderSession)
				r.Patch("/{sessionId}/runtime", h.SwitchAgentBuilderRuntime)
				// Autosaved configuration, including edits the user has typed
				// but not sent. Read back through the list above.
				r.Put("/{sessionId}/draft", h.SaveAgentBuilderDraft)
			})

			// Skills
			r.Route("/api/skills", func(r chi.Router) {
				r.Get("/", h.ListSkills)
				r.Post("/", h.CreateSkill)
				r.Get("/search", h.SearchSkills)
				r.Post("/import", h.ImportSkill)
				r.Route("/{id}", func(r chi.Router) {
					r.Get("/", h.GetSkill)
					r.Put("/", h.UpdateSkill)
					r.Delete("/", h.DeleteSkill)
					r.Post("/refresh", h.RefreshSkill)
					r.Get("/labels", h.ListLabelsForSkill)
					r.Post("/labels", h.AttachLabelToSkill)
					r.Delete("/labels/{labelId}", h.DetachLabelFromSkill)
					r.Get("/files", h.ListSkillFiles)
					r.Put("/files", h.UpsertSkillFile)
					r.Delete("/files/{fileId}", h.DeleteSkillFile)
					r.Get("/versions", h.ListSkillVersions)
					r.Get("/versions/{version}", h.GetSkillVersion)
					r.Post("/versions/{version}/restore", h.RestoreSkillVersion)
				})
			})

			// Dashboard — workspace-wide token + run-time rollups for the
			// "/{slug}/dashboard" page. Optional ?project_id filter scopes
			// the rollup to a single project.
			r.Route("/api/dashboard", func(r chi.Router) {
				r.Get("/usage/daily", h.GetDashboardUsageDaily)
				r.Get("/usage/by-agent", h.GetDashboardUsageByAgent)
				r.Get("/usage/by-squad", h.GetDashboardUsageBySquad)
				r.Get("/agent-runtime", h.GetDashboardAgentRunTime)
				r.Get("/squad-runtime", h.GetDashboardSquadRunTime)
				r.Get("/runtime/daily", h.GetDashboardRunTimeDaily)
				r.Get("/failures/daily", h.GetDashboardFailuresDaily)
				r.Get("/failures/by-agent", h.GetDashboardFailuresByAgent)
				r.Get("/failures/by-squad", h.GetDashboardFailuresBySquad)
			})

			// Runtimes
			r.With(handler.RequireHumanActor).Get("/api/run-verification", h.GetRunVerification)
			r.With(handler.RequireHumanActor, authVerifyRL).Post("/api/run-verification/release", h.ReleaseHeldRuns)
			r.With(handler.RequireHumanActor).Get("/api/instruction-changes/{id}", h.GetInstructionChange)
			r.With(handler.RequireHumanActor, authVerifyRL).Post("/api/instruction-changes/{id}/confirm", h.ConfirmInstructionChange)
			r.With(handler.RequireHumanActor).Post("/api/instruction-changes/{id}/reject", h.RejectInstructionChange)
			r.Route("/api/runtimes", func(r chi.Router) {
				r.Get("/", h.ListAgentRuntimes)
				r.Get("/rate-limits", h.ListRuntimeRateLimits)
				r.Route("/{runtimeId}", func(r chi.Router) {
					r.Patch("/", h.UpdateAgentRuntime)
					// Two-step verification for runs on the machine (MUL-12583).
					r.With(authVerifyRL).Put("/run-verification", h.SetRunVerification)
					r.Delete("/run-verification/grant", h.EndRunVerification)
					r.Get("/usage", h.GetRuntimeUsage)
					r.Get("/usage/by-agent", h.GetRuntimeUsageByAgent)
					r.Get("/usage/by-hour", h.GetRuntimeUsageByHour)
					r.Get("/rate-limits", h.GetRuntimeRateLimits)
					r.Get("/activity", h.GetRuntimeTaskActivity)
					r.Get("/restart", h.RuntimeRestart)
					r.Post("/restart", h.RuntimeRestart)
					r.Post("/restart/{restartId}/cancel", h.RuntimeRestart)
					r.Post("/update", h.InitiateUpdate)
					r.Get("/update", h.GetActiveUpdate)
					r.Get("/update/{updateId}", h.GetUpdate)
					r.Post("/update/{updateId}/cancel", h.CancelUpdate)
					r.Post("/cli-tools/{tool}/ensure", h.EnsureRuntimeCLITool)
					r.Post("/models", h.InitiateListModels)
					r.Get("/models/{requestId}", h.GetModelListRequest)
					r.Post("/local-skills", h.InitiateListLocalSkills)
					r.Get("/local-skills/{requestId}", h.GetLocalSkillListRequest)
					r.Post("/local-skills/import", h.InitiateImportLocalSkill)
					r.Get("/local-skills/import/{requestId}", h.GetLocalSkillImportRequest)
					r.Delete("/", h.DeleteAgentRuntime)
					// Confirmed variant of DELETE: unbind every agent bound to
					// this runtime (they keep their configuration and chats and
					// need a new runtime to run again), cancel their tasks,
					// detach their task history, then delete the runtime — all
					// in one transaction. Used by the DeleteRuntimeDialog when
					// the strict DELETE refused with
					// `runtime_has_active_agents` and the user confirmed.
					r.Post("/unbind-agents-and-delete", h.UnbindAgentsAndDeleteRuntime)
					// Confirmed public-to-private transition. The normal PATCH
					// returns a structured plan when teammates still have agents
					// or active work on the runtime; this route applies that plan
					// atomically after the owner reviews it.
					r.Post("/revoke-workspace-access", h.RevokeRuntimeWorkspaceAccess)
					// Legacy path for installed clients built against the
					// archive-and-delete contract (MUL-5559 renamed the
					// behaviour, not just the route). Same handler.
					r.Post("/archive-agents-and-delete", h.UnbindAgentsAndDeleteRuntime)
				})
			})

			// Tasks (user-facing, with ownership check)
			r.Post("/api/tasks/{taskId}/cancel", h.CancelTaskByUser)
			r.Post("/api/tasks/{taskId}/rerun", h.RerunTaskByUser)
			r.Post("/api/tasks/{taskId}/reassign", h.ReassignTaskByUser)

			// Workspace-wide agent task snapshot for presence derivation:
			// every active task + each agent's most recent terminal task.
			r.Get("/api/agent-task-snapshot", h.ListWorkspaceAgentTaskSnapshot)
			r.Get("/api/issue-wakeup-summaries", h.ListWorkspaceWakeupSummaries)
			r.Get("/api/issue-waiting-summaries", h.ListWorkspaceWaitingSummaries)
			r.Get("/api/issue-wakeups", h.ListWorkspaceWakeups)
			r.Get("/api/issue-wakeup-paused", h.ListPausedWakeups)
			r.Get("/api/system-wakeups", h.ListWorkspaceSystemWakeups)
			r.Put("/api/system-wakeups/{rule}", h.UpdateWorkspaceSystemWakeup)

			// Independent workspace-level list backing the issues-header
			// "agents working" chip and its assignee-id Table filter.
			r.Get("/api/working-agents", h.ListWorkspaceWorkingAgents)

			// Workspace-wide daily agent activity (last 30d, anchored on
			// completed_at). Backs the Agents-list sparkline (trailing 7d
			// slice) AND the agent detail "Last 30 days" panel.
			r.Get("/api/agent-activity-30d", h.GetWorkspaceAgentActivity30d)

			// Workspace-wide 30-day run counts per agent for the Agents-list RUNS column.
			r.Get("/api/agent-run-counts", h.GetWorkspaceAgentRunCounts)

			r.Get("/api/chat/project-activity", h.ProjectChatActivity)
			r.Route("/api/chat/sessions", func(r chi.Router) {
				r.Post("/", h.CreateChatSession)
				r.Get("/", h.ListChatSessions)
				r.Route("/{sessionId}", func(r chi.Router) {
					r.Get("/", h.GetChatSession)
					r.Patch("/", h.UpdateChatSession)
					r.Patch("/pin", h.SetChatSessionPinned)
					r.Patch("/archive", h.SetChatSessionArchived)
					r.Delete("/", h.DeleteChatSession)
					r.Post("/messages", h.SendChatMessage)
					r.Post("/onboarding", h.StartMikaOnboarding)
					// Explicit "refresh" of a turn's quick actions: re-runs the
					// daemon suggestion pass for the latest assistant reply (MUL-5149).
					r.Post("/quick-actions/regenerate", h.RegenerateChatQuickActions)
					r.Get("/messages", h.ListChatMessages)
					r.Get("/messages/page", h.ListChatMessagesPage)
					r.Get("/pending-task", h.GetPendingChatTask)
					r.Delete("/queued-tasks", h.ClearQueuedChatTasks)
					r.Post("/queued-tasks/reorder", h.ReorderQueuedChatTasks)
					r.Patch("/queued-tasks/{taskId}", h.UpdateQueuedChatTask)
					r.Post("/queued-tasks/{taskId}/prioritize", h.PrioritizeQueuedChatTask)
					r.Post("/read", h.MarkChatSessionRead)
					// Deferred-cancellation draft restores (#5219):
					// creator-only fetch + idempotent consume.
					r.Get("/draft-restores", h.ListChatDraftRestores)
					r.Delete("/draft-restores/{restoreId}", h.ConsumeChatDraftRestore)
					r.Get("/wakeups", h.ListChatSessionWakeups)
					r.Patch("/wakeups/{wakeupId}", h.RescheduleChatSessionWakeup)
					r.Post("/wakeups/{wakeupId}/cancel", h.CancelChatSessionWakeup)
					r.Post("/wakeups/{wakeupId}/restore", h.RestoreChatSessionWakeup)
					r.Post("/wakeups/{wakeupId}/retry", h.RetryChatSessionWakeup)
					r.Post("/wakeups/{wakeupId}/fire", h.FireChatSessionWakeup)
				})
			})
			r.Get("/api/chat/pending-tasks", h.ListPendingChatTasks)
			r.Get("/api/chat/pending-tasks/has-any", h.HasPendingChatTasks)
			r.Get("/api/chat/my-wakeups", h.ListMyChatWakeups)

			// Quick-agent bar: per-user pinned agents for one-tap new chats.
			r.With(h.RequireTrigger).Get("/api/chat/pinned-agents", h.ListChatPinnedAgents)
			r.With(h.RequireTrigger).Post("/api/chat/pinned-agents", h.PinChatAgent)
			r.With(h.RequireTrigger).Delete("/api/chat/pinned-agents/{agentId}", h.UnpinChatAgent)

			// Agent-facing channel reads (MUL-3871). The caller's task-scoped token
			// resolves to its own chat session; no session/channel id is passed, so
			// an agent can only read its own conversation. `history` is the channel
			// overview (top-level messages + thread metadata); `thread` reads one
			// thread (?id for a specific one, else the thread the session is in).
			r.Get("/api/chat/history", h.GetChatChannelHistory)
			r.Get("/api/chat/history/search", h.SearchChatHistory)
			r.Get("/api/chat/thread", h.GetChatThread)
			// Agent-facing chat wakeups: like history, scoped to the calling
			// turn's own conversation through its task token.
			r.Route("/api/chat/wakeups", func(r chi.Router) {
				r.Get("/", h.ListChatTurnWakeups)
				r.Post("/", h.CreateChatTurnWakeup)
				r.Put("/{wakeupId}", h.UpdateChatTurnWakeup)
				r.Post("/{wakeupId}/cancel", h.CancelChatTurnWakeup)
				r.Post("/{wakeupId}/finish", h.FinishChatTurnWakeup)
				r.Post("/{wakeupId}/checkin", h.CheckInChatTurnWakeup)
			})

			// Connected Apps (MUL-8516)
			// Connected Apps management and decisions are for people; runs
			// reach apps only through /api/apps/mcp.
			r.Route("/api/apps", func(r chi.Router) {
				r.Use(handler.RequireHumanActor)
				r.Get("/", h.GetAppsOverview)
				r.Get("/catalog", h.ListAppCatalog)
				r.Put("/settings", h.UpdateAppSettings)
				r.Post("/team/connect", h.ConnectTeamApp)
				r.Get("/team/impact", h.GetTeamAppImpact)
				r.Delete("/team/connections/{id}", h.DisconnectTeamApp)
				r.Post("/team/requests", h.RequestTeamApp)
				r.Delete("/team/requests", h.DismissTeamAppRequests)
				r.Post("/personal/connect", h.ConnectPersonalApp)
				r.Get("/rules", h.GetAppRules)
				r.Put("/rules", h.UpdateAppRules)
				r.Get("/activity", h.ListAppActivity)
				r.Get("/tools", h.ListAppTools)
				r.Put("/tools/class", h.UpdateAppToolClass)
				// Native Lark/Feishu CLI app connect flow (MUL-11014).
				r.Get("/lark/domains", h.ListLarkAppDomains)
				r.Post("/lark/register/begin", h.BeginLarkAppRegister)
				r.Post("/lark/register/poll", h.PollLarkAppRegister)
				r.Post("/lark/manual-app", h.SaveLarkManualApp)
				r.Post("/lark/auth/begin", h.BeginLarkAppAuth)
				r.Post("/lark/auth/poll", h.PollLarkAppAuth)
			})
			r.With(handler.RequireHumanActor).Get("/api/app-calls", h.ListIssueAppCalls)
			r.Route("/api/app-requests", func(r chi.Router) {
				r.Use(handler.RequireHumanActor)
				r.Get("/", h.ListAppRequests)
				r.Post("/{id}/approve", h.ApproveAppRequest)
				r.Post("/{id}/reject", h.RejectAppRequest)
			})

			// Inbox. Every handler here calls requireInboxOwnerAccess;
			// TestEveryInboxRouteDeniesMachineCredentialsWithoutOwnerTrigger
			// walks these routes and fails on one that skips it.
			r.Route("/api/inbox", func(r chi.Router) {
				r.Get("/", h.ListInbox)
				// Archived notifications, for the inbox's "Archived" sub-view.
				// Separate from "/" so the main list keeps its contract and
				// never carries the unbounded archive.
				r.Get("/archived", h.ListArchivedInbox)
				r.Get("/archived/page", h.ListArchivedInboxPage)
				r.Get("/archived/facets", h.GetArchivedInboxFacets)
				r.Get("/unread-count", h.CountUnreadInbox)
				// Cross-workspace unread summary: account-level, keyed on the
				// user. Backs the workspace-switcher dot for OTHER workspaces.
				r.Get("/unread-summary", h.UnreadInboxSummary)
				r.Post("/mark-all-read", h.MarkAllInboxRead)
				r.Post("/archive-all", h.ArchiveAllInbox)
				r.Post("/archive-all-read", h.ArchiveAllReadInbox)
				r.Post("/archive-completed", h.ArchiveCompletedInbox)
				// The caller's snoozed issues, for the Snoozed view (MUL-9333).
				r.Get("/snoozed", h.ListSnoozedInbox)
				// Every unread notification on one issue, for reading the issue
				// outside the inbox (MUL-8588).
				r.Post("/issues/{issueId}/read", h.MarkIssueInboxRead)
				// Issue-level snooze/unsnooze from outside the inbox (MUL-11141).
				r.Post("/issues/{issueId}/snooze", h.SnoozeInboxIssue)
				r.Post("/issues/{issueId}/unsnooze", h.UnsnoozeInboxIssue)
				r.Post("/{id}/read", h.MarkInboxRead)
				r.Post("/{id}/unread", h.MarkInboxUnread)
				r.Post("/{id}/archive", h.ArchiveInboxItem)
				r.Post("/{id}/unarchive", h.UnarchiveInboxItem)
				r.Post("/{id}/snooze", h.SnoozeInboxItem)
				r.Post("/{id}/unsnooze", h.UnsnoozeInboxItem)
				r.Delete("/{id}", h.DeleteInboxItem)
			})

			// Notification preferences
			r.Route("/api/notification-preferences", func(r chi.Router) {
				r.Use(h.RequireTrigger)
				r.Get("/", h.GetNotificationPreferences)
				r.Patch("/", h.PatchNotificationPreferences)
				r.Put("/", h.UpdateNotificationPreferences)
				r.Post("/auto-archive-prompt", h.ResolveAutoArchivePrompt)
			})
		})
	})

	return r, h
}

// buildLarkConnector wires the real WS long-conn connector that talks
// to /callback/ws/endpoint directly with app_id/app_secret. The
// connector wraps every read with a ctx-cancel watchdog so lease loss /
// shutdown breaks the blocking ReadMessage in bounded time — the
// invariant §4.4 leans on. A single connector instance serves every
// installation; its Run is parameterized by the installation, so the
// feishuChannel hands it the per-installation row.
//
// If the endpoint fetcher fails to initialize (typically a malformed
// MULTICA_LARK_CALLBACK_BASE_URL), we log and fall back to the
// NoopConnector so the lease / supervisor lifecycle still exercises
// against real DB rows. Inbound messages are silently dropped until
// the config is fixed; the boot log labels the mode "noop" so the
// degraded state is visible.
//
// Returns the connector plus a short label for the boot log:
// "ws-long-conn" in the healthy case, "noop" in the fallback case.
func buildLarkConnector(installSvc *lark.InstallationService, apiClient lark.APIClient) (lark.EventConnector, string) {
	endpointFetcher, err := lark.NewHTTPConnectionTokenFetcher(lark.HTTPConnectionTokenConfig{
		BaseURL: strings.TrimSpace(os.Getenv("MULTICA_LARK_CALLBACK_BASE_URL")),
		Logger:  slog.Default(),
	})
	if err != nil {
		slog.Error("lark ws: endpoint fetcher init failed; falling back to noop", "error", err)
		return lark.NewNoopConnector(slog.Default()), "noop"
	}
	decoder := lark.NewLarkJSONFrameDecoder()
	dialer := lark.NewGorillaDialer()
	if proxyURL := strings.TrimSpace(os.Getenv("MULTICA_LARK_WS_PROXY_URL")); proxyURL != "" {
		dialer.ProxyURL = proxyURL
	}
	credsProvider := lark.CredentialsProviderFunc(func(ctx context.Context, inst lark.Installation) (lark.InstallationCredentials, error) {
		secret, err := installSvc.DecryptAppSecret(inst)
		if err != nil {
			return lark.InstallationCredentials{}, err
		}
		creds := lark.InstallationCredentials{
			AppID:     inst.AppID,
			AppSecret: secret,
			Region:    lark.RegionOrDefault(inst.Region),
		}
		if inst.TenantKey.Valid {
			creds.TenantKey = inst.TenantKey.String
		}
		return creds, nil
	})
	// Inbound enricher: expands quoted replies / forwarded bundles AND
	// prefetches a window of surrounding group history (MUL-3084) into the
	// agent's body via the IM API before dispatch. It shares the
	// connector's resolved credentials and runs under the connector's
	// EnrichTimeout so it cannot overrun the Lark long-conn ACK budget.
	enricher := lark.NewInboundEnricher(apiClient, lark.InboundEnricherConfig{
		RecentContextSize: lark.DefaultRecentContextSize,
		Logger:            slog.Default(),
	})
	conn, err := lark.NewWSLongConnConnector(lark.WSConnectorConfig{
		Dialer:              dialer,
		EndpointFetcher:     endpointFetcher,
		FrameDecoder:        decoder,
		Enricher:            enricher,
		CredentialsProvider: credsProvider,
		InboundVerifier:     installSvc,
		Logger:              slog.Default(),
	})
	if err != nil {
		slog.Error("lark ws: connector init failed; falling back to noop", "error", err)
		return lark.NewNoopConnector(slog.Default()), "noop"
	}
	return conn, "ws-long-conn"
}

// membershipChecker implements realtime.MembershipChecker using database queries.
type membershipChecker struct {
	queries *db.Queries
}

// IsMember answers for realtime, which guests (MUL-9420) do not get: see
// GetRealtimeMemberships.
func (mc *membershipChecker) IsMember(ctx context.Context, userID, workspaceID string) (bool, error) {
	member, err := mc.queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{
		UserID:      parseUUID(userID),
		WorkspaceID: parseUUID(workspaceID),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return !projectaccess.IsGuestRole(member.Role), nil
}

func (mc *membershipChecker) Members(ctx context.Context, identities []realtime.MembershipIdentity) (map[realtime.MembershipIdentity]bool, error) {
	params := db.GetRealtimeMembershipsParams{}
	for _, identity := range identities {
		userID, err := util.ParseUUID(identity.UserID)
		if err != nil {
			return nil, err
		}
		workspaceID, err := util.ParseUUID(identity.WorkspaceID)
		if err != nil {
			return nil, err
		}
		params.UserIds = append(params.UserIds, userID)
		params.WorkspaceIds = append(params.WorkspaceIds, workspaceID)
	}
	rows, err := mc.queries.GetRealtimeMemberships(ctx, params)
	if err != nil {
		return nil, err
	}
	type pair struct{ workspaceID, userID pgtype.UUID }
	current := make(map[pair]bool, len(rows))
	for _, row := range rows {
		current[pair{row.WorkspaceID, row.UserID}] = true
	}
	// Return the exact request keys, including valid UUID spellings that are
	// different from the database's canonical lowercase rendering.
	members := make(map[realtime.MembershipIdentity]bool, len(rows))
	for i, identity := range identities {
		if current[pair{params.WorkspaceIds[i], params.UserIds[i]}] {
			members[identity] = true
		}
	}
	return members, nil
}

// patResolver implements realtime.PATResolver using database queries.
// newPublicMCPBackendRouter builds the strictly allowlisted in-process router
// invoked by the public MCP gateway. Sensitive routes (billing, PAT minting,
// agent secrets, member admin, destructive deletes) are intentionally absent.
func newPublicMCPBackendRouter(h *handler.Handler, queries *db.Queries) http.Handler {
	r := chi.NewRouter()
	r.Get("/api/workspaces", h.ListWorkspaces)
	r.With(middleware.RequireWorkspaceMemberFromURL(queries, "id")).Get("/api/workspaces/{id}/members", h.ListMembersWithUser)

	r.Group(func(r chi.Router) {
		r.Use(middleware.RequireWorkspaceMember(queries))

		r.Route("/api/issues", func(r chi.Router) {
			r.Get("/search", h.SearchIssues)
			r.Get("/", h.ListIssues)
			r.Post("/", h.CreateIssue)
			r.Route("/{id}", func(r chi.Router) {
				r.Get("/", h.GetIssue)
				r.Put("/", h.UpdateIssue)
				r.Post("/description/edits", h.EditIssueDescription)
				r.Get("/comments", h.ListComments)
				r.Get("/comments/{commentId}", h.GetIssueComment)
				r.Get("/pinned-comments", h.ListPinnedComments)
				r.Post("/comments", h.CreateComment)
			})
		})

		r.Route("/api/docs", func(r chi.Router) {
			r.Use(h.PreferTrigger)
			r.Get("/", h.ListDocTree)
			r.Get("/search", h.SearchDocs)
			r.Post("/", h.CreateDoc)
			r.Route("/{id}", func(r chi.Router) {
				r.Get("/", h.GetDoc)
				r.Patch("/", h.UpdateDoc)
				r.Post("/edits", h.EditDoc)
			})
		})

		r.Route("/api/projects", func(r chi.Router) {
			r.Get("/search", h.SearchProjects)
			r.Get("/", h.ListProjects)
			r.Route("/{id}", func(r chi.Router) {
				r.Get("/", h.GetProject)
				r.Get("/resources", h.ListProjectResources)
			})
		})

		r.Get("/api/agents", h.ListAgents)
		r.Get("/api/squads", h.ListSquads)
	})
	return r
}

// patCache is shared with the Auth and DaemonAuth middlewares so a token
// revoke through any path invalidates the cache for all of them. Nil
// cache is supported and degrades to direct DB lookups.
type patResolver struct {
	queries *db.Queries
	cache   *auth.PATCache
}

func (pr *patResolver) ResolveToken(ctx context.Context, token string) (string, bool) {
	return pr.ResolveTokenForWorkspace(ctx, token, "")
}

func (pr *patResolver) ResolveTokenForWorkspace(ctx context.Context, token, workspaceID string) (string, bool) {
	hash := auth.HashToken(token)

	if entry, ok := pr.cache.GetEntry(ctx, hash); ok {
		if !auth.PATAllowsREST(entry.Scopes) {
			return "", false
		}
		if entry.WorkspaceID != "" && (workspaceID == "" || entry.WorkspaceID != workspaceID) {
			return "", false
		}
		return entry.UserID, true
	}

	pat, err := pr.queries.GetPersonalAccessTokenByHash(ctx, hash)
	if err != nil {
		return "", false
	}

	userID := util.UUIDToString(pat.UserID)
	wsID := ""
	if pat.WorkspaceID.Valid {
		wsID = util.UUIDToString(pat.WorkspaceID)
	}
	entry := auth.CachedPAT{
		UserID:      userID,
		TokenPrefix: pat.TokenPrefix,
		Scopes:      pat.Scopes,
		WorkspaceID: wsID,
	}

	var expiresAt time.Time
	if pat.ExpiresAt.Valid {
		expiresAt = pat.ExpiresAt.Time
	}
	pr.cache.SetEntry(ctx, hash, entry, auth.TTLForExpiry(time.Now(), expiresAt))

	if !auth.PATAllowsREST(pat.Scopes) {
		return "", false
	}
	if wsID != "" && (workspaceID == "" || wsID != workspaceID) {
		return "", false
	}

	// Cache miss = first WS auth in this TTL window. Refresh last_used_at;
	// subsequent connects within the window skip the write.
	go pr.queries.UpdatePersonalAccessTokenLastUsed(context.Background(), pat.ID)

	return userID, true
}

// parseUUID is a thin alias for util.MustParseUUID. Call sites here are all
// internal round-trips of DB-sourced UUIDs (e.g. issue.ID, e.ActorID), so an
// invalid value indicates a programming error and should panic loudly.
func parseUUID(s string) pgtype.UUID {
	return util.MustParseUUID(s)
}

// optionalUUID returns a NULL pgtype.UUID for an empty string and otherwise
// behaves like parseUUID. Use this for actor IDs on events where the producer
// may legitimately be a "system" actor with no member/agent attribution
// (e.g. GitHub webhook auto-status sync) — the activity_log and inbox_item
// tables both allow actor_id to be NULL.
func optionalUUID(s string) pgtype.UUID {
	if s == "" {
		return pgtype.UUID{}
	}
	return util.MustParseUUID(s)
}

// themeStoreFromEnv builds the community theme store, which is always on.
// MULTICA_THEME_REGISTRY_URL points it at another registry's index.json. A
// URL that does not parse turns the store off rather than failing the boot.
func themeStoreFromEnv() *themestore.Store {
	store, err := themestore.New(themestore.Config{
		IndexURL: strings.TrimSpace(os.Getenv("MULTICA_THEME_REGISTRY_URL")),
	})
	if err != nil {
		slog.Error("theme store: turned off", "error", err)
		return nil
	}
	return store
}

func splitAndTrim(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	res := make([]string, 0, len(parts))
	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed != "" {
			res = append(res, trimmed)
		}
	}
	return res
}

// composioStateSecret resolves the HMAC key for the connect-state. Prefers an
// explicit COMPOSIO_STATE_SECRET; otherwise derives a composio-specific key
// from JWT_SECRET via SHA-256 so the two signing domains never share an
// identical key. Returns nil when neither is set (composio stays disabled).
func composioStateSecret() []byte {
	if v := strings.TrimSpace(os.Getenv("COMPOSIO_STATE_SECRET")); v != "" {
		return []byte(v)
	}
	if v := strings.TrimSpace(os.Getenv("JWT_SECRET")); v != "" {
		sum := sha256.Sum256([]byte("composio-state:" + v))
		return sum[:]
	}
	return nil
}

// composioCallbackBaseURL resolves the public API base used to build the
// Composio callback URL. Prefers COMPOSIO_CALLBACK_BASE_URL, then the
// already-resolved MULTICA_PUBLIC_URL, then the app URL.
func composioCallbackBaseURL(publicURL string) string {
	if v := strings.TrimRight(strings.TrimSpace(os.Getenv("COMPOSIO_CALLBACK_BASE_URL")), "/"); v != "" {
		return v
	}
	if publicURL != "" {
		return publicURL
	}
	return appURLFromEnv()
}

// WecomRelay is what the WeCom adapter needs from the realtime relay:
// publish under ScopeWecomOutbound, and register the consumer that acts on
// frames the other replicas publish. *realtime.ShardedStreamRelay and
// *realtime.RedisRelay both satisfy it.
type WecomRelay interface {
	PublishWithID(scopeType, scopeID, exclude string, frame []byte, id string) error
	SetWecomOutboundDeliverer(d realtime.WecomOutboundDeliverer)
}

// wecomMetricsOrNil keeps a typed nil out of the adapter's interface field.
// A *WecomMetrics that is nil still satisfies wecom.Metrics, so assigning it
// directly would give the adapter a non-nil interface holding a nil pointer —
// and the first counter call would panic on a deployment with /metrics off.
func wecomMetricsOrNil(m *obsmetrics.WecomMetrics) wecom.Metrics {
	if m == nil {
		return nil
	}
	return m
}
