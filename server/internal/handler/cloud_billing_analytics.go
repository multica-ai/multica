package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/internal/analytics"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/util"
)

const (
	// autoTrialAnalyticsWindow bounds how old an automatic new-workspace trial
	// may be when first observed on GET /summary so restarts never re-emit
	// historical trials to Prometheus.
	autoTrialAnalyticsWindow = 24 * time.Hour
	// autoTrialCreationSkew tolerates minor clock/rounding differences between
	// workspace.created_at and Cloud's automatic trial started_at timestamp.
	autoTrialCreationSkew = 5 * time.Second
	seenTrialCacheLimit   = 10_000
)

type boundedSeenSet struct {
	mu   sync.Mutex
	seen map[string]struct{}
}

func newBoundedSeenSet() *boundedSeenSet {
	return &boundedSeenSet{seen: make(map[string]struct{})}
}

func (s *boundedSeenSet) has(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.seen[key]
	return ok
}

func (s *boundedSeenSet) markIfAbsent(key string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.seen[key]; ok {
		return false
	}
	if len(s.seen) >= seenTrialCacheLimit {
		clear(s.seen)
	}
	s.seen[key] = struct{}{}
	return true
}

func (s *boundedSeenSet) mark(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.seen) >= seenTrialCacheLimit {
		clear(s.seen)
	}
	s.seen[key] = struct{}{}
}

var seenTrialStarts = newBoundedSeenSet()

var allowedBillingTriggerSources = map[string]string{
	"billing_tab":              "billing_tab",
	"pricing_page":             "pricing_page",
	"launch_offer":             "launch_offer",
	"trial_reminder":           "trial_reminder",
	"trial_ended":              "trial_ended",
	"trial_welcome":            "trial_welcome",
	"upgrade_invite":           "upgrade_invite",
	"member_limit":             "member_limit",
	"guest_limit":              "guest_limit",
	"storage_limit":            "storage_limit",
	"autopilot_addon":          "autopilot_addon",
	"private_projects":         "private_projects",
	"guests":                   "guests",
	"agent_invocation_members": "agent_invocation_members",
	"runtime_member_sharing":   "runtime_member_sharing",
	"skill_access_members":     "skill_access_members",
	"secret_scanning":          "secret_scanning",
	"team_app_accounts":        "team_app_accounts",
	"dashboard_history_days":   "dashboard_history_days",
}

func normalizeBillingTriggerSource(raw, fallback string) string {
	v := strings.ToLower(strings.TrimSpace(raw))
	if v == "" {
		return fallback
	}
	if allowed, ok := allowedBillingTriggerSources[v]; ok {
		return allowed
	}
	return fallback
}

func billingClientType(r *http.Request) string {
	if r == nil {
		return analytics.PlatformServer
	}
	platform, _, _ := middleware.ClientMetadataFromContext(r.Context())
	if strings.TrimSpace(platform) == "" {
		platform = r.Header.Get(middleware.HeaderClientPlatform)
	}
	normalized := obsmetrics.NormalizePlatform(platform)
	if normalized == "unknown" {
		return ""
	}
	return normalized
}

func (h *Handler) workspaceHumanMemberCount(ctx context.Context, workspaceID string) int {
	if h == nil || h.Queries == nil {
		return 0
	}
	wsUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		return 0
	}
	slots, err := h.Queries.CountWorkspaceMemberSlots(ctx, wsUUID)
	if err != nil {
		return 0
	}
	return int(slots.Members)
}

type cloudSummaryAnalyticsPayload struct {
	HumanMembers int `json:"human_members"`
	Trial        *struct {
		Plan      string `json:"plan"`
		State     string `json:"state"`
		StartedAt string `json:"started_at"`
	} `json:"trial"`
}

func (h *Handler) recordManualTrialStarted(ctx context.Context, r *http.Request, workspaceID, userID string, respBody []byte) {
	if h == nil || (h.Analytics == nil && h.Metrics == nil) {
		return
	}
	plan := "business"
	humanMembers := 0
	var payload cloudSummaryAnalyticsPayload
	if err := json.Unmarshal(respBody, &payload); err == nil {
		if payload.Trial != nil && strings.TrimSpace(payload.Trial.Plan) != "" {
			plan = payload.Trial.Plan
		}
		humanMembers = payload.HumanMembers
	}
	if humanMembers <= 0 {
		humanMembers = h.workspaceHumanMemberCount(ctx, workspaceID)
	}
	seenTrialStarts.mark(workspaceID)
	// Clients name the surface in the query; the header is the older spelling.
	rawSource := r.URL.Query().Get("trigger_source")
	if strings.TrimSpace(rawSource) == "" {
		rawSource = r.Header.Get("X-Billing-Trigger-Source")
	}
	triggerSource := normalizeBillingTriggerSource(rawSource, "billing_tab")
	obsmetrics.RecordEvent(h.Analytics, h.Metrics, analytics.TrialStarted(
		userID,
		workspaceID,
		plan,
		"existing_workspace",
		billingClientType(r),
		triggerSource,
		humanMembers,
	))
}

func (h *Handler) maybeRecordAutoTrialStarted(ctx context.Context, r *http.Request, workspaceID, userID string, respBody []byte) {
	if h == nil || (h.Analytics == nil && h.Metrics == nil) {
		return
	}
	if seenTrialStarts.has(workspaceID) {
		return
	}
	var payload cloudSummaryAnalyticsPayload
	if err := json.Unmarshal(respBody, &payload); err != nil || payload.Trial == nil || payload.Trial.State != "active" {
		return
	}
	startedAt, err := time.Parse(time.RFC3339, payload.Trial.StartedAt)
	if err != nil || time.Since(startedAt) > autoTrialAnalyticsWindow {
		return
	}
	// Distinguish automatic new-workspace trials (whose started_at equals
	// workspace.created_at) from manual trials on pre-launch workspaces.
	if h.Queries != nil {
		wsUUID, err := util.ParseUUID(workspaceID)
		if err != nil {
			return
		}
		ws, err := h.Queries.GetWorkspace(ctx, wsUUID)
		if err != nil || !ws.CreatedAt.Valid {
			return
		}
		diff := startedAt.Sub(ws.CreatedAt.Time)
		if diff < 0 {
			diff = -diff
		}
		if diff > autoTrialCreationSkew {
			seenTrialStarts.mark(workspaceID)
			return
		}
	}
	if !seenTrialStarts.markIfAbsent(workspaceID) {
		return
	}
	plan := strings.TrimSpace(payload.Trial.Plan)
	if plan == "" {
		plan = "business"
	}
	humanMembers := payload.HumanMembers
	if humanMembers <= 0 {
		humanMembers = h.workspaceHumanMemberCount(ctx, workspaceID)
	}
	obsmetrics.RecordEvent(h.Analytics, h.Metrics, analytics.TrialStarted(
		userID,
		workspaceID,
		plan,
		"new_workspace",
		billingClientType(r),
		"auto_trial",
		humanMembers,
	))
}

func (h *Handler) recordSubscriptionCheckoutStarted(ctx context.Context, r *http.Request, workspaceID, userID string, req cloudSubscriptionCheckoutRequest) {
	if h == nil || (h.Analytics == nil && h.Metrics == nil) {
		return
	}
	fallbackTrigger := "billing_tab"
	if req.AdditionalSeats > 0 {
		fallbackTrigger = "upgrade_invite"
	}
	triggerSource := normalizeBillingTriggerSource(req.TriggerSource, fallbackTrigger)
	humanMembers := h.workspaceHumanMemberCount(ctx, workspaceID)
	obsmetrics.RecordEvent(h.Analytics, h.Metrics, analytics.CheckoutStarted(
		userID,
		workspaceID,
		"subscription",
		req.Plan,
		req.Interval,
		"",
		billingClientType(r),
		triggerSource,
		humanMembers,
		0,
		req.AdditionalSeats,
	))
}

func (h *Handler) recordAutopilotAddonCheckoutStarted(ctx context.Context, r *http.Request, workspaceID, userID string, req cloudSubscriptionAutopilotAddonCheckoutRequest) {
	if h == nil || (h.Analytics == nil && h.Metrics == nil) {
		return
	}
	triggerSource := normalizeBillingTriggerSource(req.TriggerSource, "autopilot_addon")
	humanMembers := h.workspaceHumanMemberCount(ctx, workspaceID)
	obsmetrics.RecordEvent(h.Analytics, h.Metrics, analytics.CheckoutStarted(
		userID,
		workspaceID,
		"autopilot_addon",
		"",
		"",
		"autopilot_runs",
		billingClientType(r),
		triggerSource,
		humanMembers,
		req.Packs,
		0,
	))
}

type stripeWebhookAnalyticsEnvelope struct {
	ID   string `json:"id"`
	Type string `json:"type"`
	Data struct {
		Object struct {
			Mode          string            `json:"mode"`
			AmountTotal   int64             `json:"amount_total"`
			Currency      string            `json:"currency"`
			PaymentStatus string            `json:"payment_status"`
			Metadata      map[string]string `json:"metadata"`
		} `json:"object"`
	} `json:"data"`
}

func (h *Handler) recordStripeCheckoutCompleted(ctx context.Context, rawBody []byte) {
	if h == nil || (h.Analytics == nil && h.Metrics == nil) {
		return
	}
	var env stripeWebhookAnalyticsEnvelope
	if err := json.Unmarshal(rawBody, &env); err != nil {
		return
	}
	if env.Type != "checkout.session.completed" {
		return
	}
	obj := env.Data.Object
	workspaceID := strings.TrimSpace(obj.Metadata["workspace_id"])
	if workspaceID == "" {
		// Unattributed wallet top-up or foreign Stripe event.
		return
	}
	payerUserID := strings.TrimSpace(obj.Metadata["payer_user_id"])
	var checkoutKind, plan, interval, addon string
	var seats, packs, runs int
	if obj.Metadata["kind"] == "autopilot_addon" {
		checkoutKind = "autopilot_addon"
		addon = "autopilot_runs"
		packs, _ = strconv.Atoi(obj.Metadata["packs"])
		runs, _ = strconv.Atoi(obj.Metadata["runs"])
	} else if obj.Mode == "subscription" {
		checkoutKind = "subscription"
		plan = strings.TrimSpace(obj.Metadata["plan"])
		interval = strings.TrimSpace(obj.Metadata["interval"])
		seats, _ = strconv.Atoi(obj.Metadata["seats"])
	} else {
		return
	}
	humanMembers := h.workspaceHumanMemberCount(ctx, workspaceID)
	obsmetrics.RecordEvent(h.Analytics, h.Metrics, analytics.CheckoutCompleted(
		payerUserID,
		workspaceID,
		env.ID,
		checkoutKind,
		plan,
		interval,
		addon,
		obj.Currency,
		obj.PaymentStatus,
		humanMembers,
		seats,
		packs,
		runs,
		obj.AmountTotal,
	))
}
