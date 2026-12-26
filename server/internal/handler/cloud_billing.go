package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/cloudclient"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/util"
)

// Cloud billing endpoints proxy to multica-cloud's shared `:8080` listener
// through proxyCloud (cloud_proxy.go). All paths here forward verbatim to
// /api/v1/billing/* on the cloud side:
//
//   - Owner-credit endpoints sit under /api/cloud-billing/* in our router.
//     Workspace subscription endpoints sit under /api/cloud-subscriptions/*
//     and add membership / role checks plus an authoritative workspace ID.
//     Both require regular Auth and inject the resolved user_id as `X-User-ID`.
//
//   - The Stripe webhook is the one outlier: it lives at
//     /api/webhooks/stripe (outside the Auth group), takes the raw
//     request body byte-for-byte, and forwards `Stripe-Signature` for
//     the cloud side to verify against its STRIPE_WEBHOOK_SECRET. The
//     upstream contract is explicit about this:
//     "webhook 使用原始请求体进行签名校验，不要在反向代理里改写 body."
//
// Owner-credit paths share `proxyCloud`. Workspace subscriptions use a
// small stricter wrapper to inject workspace_id and allowlist Idempotency-Key;
// the webhook remains the only raw-body forwarder.

// maxStripeWebhookBodySize bounds the raw body we'll forward upstream.
// Stripe's documented event payload upper bound is well under this;
// the cap exists to keep a malicious sender from making us read
// arbitrary memory before the upstream gets to reject the signature.
const maxStripeWebhookBodySize = 1 << 20 // 1 MiB

// stripeSignatureHeader is the canonical name of the header Stripe
// uses to ship its HMAC over the raw body. We forward whatever the
// client sent verbatim; the cloud side is the one that knows the
// shared secret and rejects on mismatch.
const stripeSignatureHeader = "Stripe-Signature"

const idempotencyKeyHeader = "Idempotency-Key"
const maxCloudSubscriptionIdempotencyKeyLength = 255
const maxCloudSubscriptionSeatPurchaseIdempotencyKeyLength = 200
const maxCloudSubscriptionPlanChangeIdempotencyKeyLength = 200

// isCloudSubscriptionPaidPlan reports whether plan names a plan a workspace can
// check out or switch to. Free is never purchased: it is what a workspace falls
// back to without an active subscription.
func isCloudSubscriptionPaidPlan(plan string) bool {
	return plan == "pro" || plan == "business" || plan == "scale"
}

type cloudSubscriptionCheckoutRequest struct {
	Plan           string `json:"plan"`
	Interval       string `json:"interval"`
	IdempotencyKey string `json:"idempotency_key,omitempty"`
	// AdditionalSeats buys seats beyond the current members and pending
	// invitations, so an invitation the Free member limit held back fits
	// right after checkout (MUL-9488).
	AdditionalSeats      int   `json:"additional_seats,omitempty"`
	ExpectedStorageBytes int64 `json:"expected_storage_bytes,omitempty"`
	// TriggerSource is optional client-supplied funnel attribution (not
	// forwarded to Cloud).
	TriggerSource string `json:"trigger_source,omitempty"`
}

// maxCheckoutAdditionalSeats bounds the extra seats one checkout may add. The
// invite dialog sends one invitation at a time; Cloud enforces its own total.
const maxCheckoutAdditionalSeats = 100

// This is an intentional allowlist: additive cloud fields are not forwarded
// until the main repository explicitly reviews and adds them here.
type cloudSubscriptionCheckoutUpstreamRequest struct {
	WorkspaceID          string `json:"workspace_id"`
	Plan                 string `json:"plan"`
	Interval             string `json:"interval"`
	IdempotencyKey       string `json:"idempotency_key,omitempty"`
	CustomerEmail        string `json:"customer_email,omitempty"`
	AdditionalSeats      int    `json:"additional_seats,omitempty"`
	ExpectedStorageBytes int64  `json:"expected_storage_bytes,omitempty"`
}

type cloudSubscriptionPlanChangePreviewRequest struct {
	Plan string `json:"plan"`
	// Sent by clients that can show a downgrade waiting for the period to end.
	AcceptPeriodEnd bool `json:"accept_period_end,omitempty"`
}

type cloudSubscriptionPlanChangeRequest struct {
	Plan                        string    `json:"plan"`
	ExpectedSubscriptionVersion int64     `json:"expected_subscription_version"`
	QuotedAt                    time.Time `json:"quoted_at"`
	AcceptedProrationAmount     int64     `json:"accepted_proration_amount"`
	Currency                    string    `json:"currency"`
	IdempotencyKey              string    `json:"idempotency_key,omitempty"`
	// Set when the quote was for the end of the paid period.
	EffectiveAt *time.Time `json:"effective_at,omitempty"`
}

type cloudSubscriptionSeatPurchasePreviewRequest struct {
	AdditionalSeats int `json:"additional_seats"`
}

type cloudSubscriptionSeatPurchaseRequest struct {
	AdditionalSeats         int    `json:"additional_seats"`
	ExpectedCurrentSeats    int    `json:"expected_current_seats"`
	ExpectedPurchaseVersion int64  `json:"expected_purchase_version"`
	AcceptedProrationAmount int64  `json:"accepted_proration_amount"`
	Currency                string `json:"currency"`
	IdempotencyKey          string `json:"idempotency_key,omitempty"`
}

// requireCloudSubscriptionWorkspace is the handler-level backstop behind the
// router's membership and role middleware. Local roles are a cheap
// defense-in-depth guard; Cloud still performs the authoritative authorization
// before every billing mutation.
func (h *Handler) requireCloudSubscriptionWorkspace(w http.ResponseWriter, r *http.Request, roles ...string) (string, string, bool) {
	if isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, humanActorOnlyMessage)
		return "", "", false
	}
	if !featureflags.BillingWorkspaceSubscriptionsEnabled(r.Context(), h.FeatureFlags) {
		writeFeatureDisabled(w, "workspace_subscriptions_disabled", "workspace subscriptions are not enabled")
		return "", "", false
	}

	workspaceID := ctxWorkspaceID(r.Context())
	workspaceUUID, err := util.ParseUUID(workspaceID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "workspace_id or workspace_slug is required")
		return "", "", false
	}
	member, ok := ctxMember(r.Context())
	if !ok {
		writeError(w, http.StatusForbidden, "workspace membership required")
		return "", "", false
	}
	if len(roles) > 0 && !roleAllowed(member.Role, roles...) {
		writeError(w, http.StatusForbidden, "insufficient permissions")
		return "", "", false
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return "", "", false
	}
	return util.UUIDToString(workspaceUUID), userID, true
}

func (h *Handler) proxyCloudSubscription(w http.ResponseWriter, r *http.Request, method, path, userID string, body []byte, headers http.Header) *cloudclient.Response {
	resp := h.callCloudSubscription(w, r, method, path, userID, body, headers)
	if resp != nil {
		writeCloudUserResponse(w, r, resp)
	}
	return resp
}

// callCloudSubscription sends the request to Cloud without writing Cloud's
// answer, for a handler with work to finish before the client hears back. It
// writes the failure itself and returns nil when Cloud could not answer.
func (h *Handler) callCloudSubscription(w http.ResponseWriter, r *http.Request, method, path, userID string, body []byte, headers http.Header) *cloudclient.Response {
	if h.CloudClient == nil || !h.CloudClient.Enabled() {
		writeFeatureDisabled(w, "cloud_runtime_not_configured", "Multica Cloud is not configured")
		return nil
	}
	resp, err := h.CloudClient.Do(r.Context(), cloudclient.Request{
		Method:    method,
		Path:      path,
		Body:      body,
		UserID:    userID,
		RequestID: cloudRequestID(r),
		Op:        "billing",
		Headers:   headers,
	})
	if err != nil {
		writeCloudError(w, r, err)
		return nil
	}
	return resp
}

func cloudSubscriptionIdempotencyHeaders(r *http.Request) http.Header {
	key := strings.TrimSpace(r.Header.Get(idempotencyKeyHeader))
	if key == "" {
		return nil
	}
	return http.Header{idempotencyKeyHeader: []string{key}}
}

func requireCloudSubscriptionIdempotencyKey(w http.ResponseWriter, r *http.Request, bodyKey string) (string, bool) {
	key := strings.TrimSpace(bodyKey)
	if key == "" {
		key = strings.TrimSpace(r.Header.Get(idempotencyKeyHeader))
	}
	if key == "" {
		writeError(w, http.StatusBadRequest, "Idempotency-Key or idempotency_key is required")
		return "", false
	}
	if len(key) > maxCloudSubscriptionIdempotencyKeyLength {
		writeError(w, http.StatusBadRequest, "idempotency key must be at most 255 bytes")
		return "", false
	}
	return key, true
}

// GetCloudWorkspaceSubscriptionSummary forwards cloud's Billing-page read:
// the resolved entitlement plus local subscription facts (seats, interval,
// cancellation and grace state, Portal availability). Member-readable like
// entitlements; cloud re-verifies membership against its product database.
//
// Cloud serves this from its own database without calling Stripe, so this stays
// available while Stripe is degraded. A cloud that predates the endpoint
// answers 404 and the client treats the page as unavailable — never as Free.
func (h *Handler) GetCloudWorkspaceSubscriptionSummary(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := h.requireCloudSubscriptionWorkspace(w, r)
	if !ok {
		return
	}
	if resp := h.proxyCloudSubscription(w, r, http.MethodGet, "/api/v1/subscriptions/"+workspaceID+"/summary", userID, nil, nil); resp != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		h.maybeRecordAutoTrialStarted(r.Context(), r, workspaceID, userID, resp.Body)
	}
}

// GetCloudWorkspaceSubscriptionPrices forwards cloud's validated per-seat price
// read so the client never hardcodes an amount that Stripe can change.
//
// Member-readable: seeing what a plan costs is not a privileged action, and cloud
// scopes the read to a workspace this caller belongs to. Cloud returns only
// currency, minor-unit amount and interval — Price and Product IDs stay server
// side — and answers 503 when a configured Price cannot be validated, which the
// client renders as "price confirmed at Checkout" rather than a guessed number.
func (h *Handler) GetCloudWorkspaceSubscriptionPrices(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := h.requireCloudSubscriptionWorkspace(w, r)
	if !ok {
		return
	}
	h.proxyCloudSubscription(w, r, http.MethodGet, "/api/v1/subscriptions/"+workspaceID+"/prices", userID, nil, nil)
}

// CreateCloudWorkspaceSubscriptionCheckout injects the middleware-resolved
// workspace and authenticated user's stored email into the upstream body. A
// caller cannot smuggle a different workspace or Stripe payer identity through
// JSON; Cloud remains authoritative for the price, quantity, and Checkout.
func (h *Handler) CreateCloudWorkspaceSubscriptionCheckout(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := h.requireCloudSubscriptionWorkspace(w, r, "owner", "admin")
	if !ok {
		return
	}
	body, ok := readCloudJSONBody(w, r)
	if !ok {
		return
	}
	var in cloudSubscriptionCheckoutRequest
	if err := json.Unmarshal(body, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if !isCloudSubscriptionPaidPlan(in.Plan) {
		writeError(w, http.StatusBadRequest, "plan must be pro, business, or scale")
		return
	}
	if in.Interval != "month" && in.Interval != "year" {
		writeError(w, http.StatusBadRequest, "interval must be month or year")
		return
	}
	if in.ExpectedStorageBytes < 0 {
		writeError(w, http.StatusBadRequest, "expected_storage_bytes cannot be negative")
		return
	}
	if in.AdditionalSeats < 0 || in.AdditionalSeats > maxCheckoutAdditionalSeats {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("additional_seats must be between 0 and %d", maxCheckoutAdditionalSeats))
		return
	}
	idempotencyKey, ok := requireCloudSubscriptionIdempotencyKey(w, r, in.IdempotencyKey)
	if !ok {
		return
	}
	payerUserID, ok := parseUUIDOrBadRequest(w, userID, "user id")
	if !ok {
		return
	}
	user, err := h.Queries.GetUser(r.Context(), payerUserID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to resolve checkout payer")
		return
	}
	customerEmail := strings.TrimSpace(user.Email)
	if customerEmail == "" {
		writeError(w, http.StatusInternalServerError, "checkout payer email is unavailable")
		return
	}
	upstreamBody, err := json.Marshal(cloudSubscriptionCheckoutUpstreamRequest{
		WorkspaceID:          workspaceID,
		Plan:                 in.Plan,
		Interval:             in.Interval,
		IdempotencyKey:       idempotencyKey,
		CustomerEmail:        customerEmail,
		AdditionalSeats:      in.AdditionalSeats,
		ExpectedStorageBytes: in.ExpectedStorageBytes,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to build subscription request")
		return
	}
	if resp := h.proxyCloudSubscription(w, r, http.MethodPost, "/api/v1/subscriptions/checkout-sessions", userID, upstreamBody, cloudSubscriptionIdempotencyHeaders(r)); resp != nil && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		h.recordSubscriptionCheckoutStarted(r.Context(), r, workspaceID, userID, in)
	}
}

// ReconcileCloudWorkspaceSubscriptionSeats is a hint only: neither this
// handler nor its caller supplies a seat quantity. Cloud re-counts human
// members from its least-privilege product-database connection. It also settles
// a plan change that is still confirming, so the plan may differ afterwards.
func (h *Handler) ReconcileCloudWorkspaceSubscriptionSeats(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := h.requireCloudSubscriptionWorkspace(w, r, "owner", "admin")
	if !ok {
		return
	}
	h.proxyCloudPlanWrite(w, r, "/api/v1/subscriptions/"+workspaceID+"/seats/reconcile", workspaceID, userID, nil, nil)
}

// StartCloudWorkspaceSubscriptionTrial starts the Business trial of a
// workspace created before automatic trials launched, from the launch popup,
// the Billing page, or a member-limit or storage-limit paywall. Nothing is
// sent: Cloud decides whether the workspace may start one (once, never after
// paying) and answers with the summary, or 409 trial_unavailable.
//
// A paywall starts the trial to retry what the limit just refused (send the
// invitation, upload the file). That refusal re-read Cloud's policy moments
// ago, and a gate reuses a policy that recent instead of fetching it again, so
// the started trial's policy is fetched here before the client hears back.
func (h *Handler) StartCloudWorkspaceSubscriptionTrial(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := h.requireCloudSubscriptionWorkspace(w, r, "owner", "admin")
	if !ok {
		return
	}
	resp := h.callCloudSubscription(w, r, http.MethodPost, "/api/v1/subscriptions/"+workspaceID+"/trial", userID, nil, nil)
	if resp == nil {
		return
	}
	started := resp.StatusCode >= 200 && resp.StatusCode < 300
	if started {
		h.refreshCloudPolicy(r.Context(), workspaceID)
	}
	writeCloudUserResponse(w, r, resp)
	if started {
		h.recordManualTrialStarted(r.Context(), r, workspaceID, userID, resp.Body)
	}
}

// PreviewCloudWorkspaceSubscriptionSeatPurchase accepts only an additive seat
// count. Cloud reads the authoritative current quantity and returns Stripe's
// estimated proration plus the next full recurring invoice.
func (h *Handler) PreviewCloudWorkspaceSubscriptionSeatPurchase(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := h.requireCloudSubscriptionWorkspace(w, r, "owner", "admin")
	if !ok {
		return
	}
	body, ok := readCloudJSONBody(w, r)
	if !ok {
		return
	}
	var in cloudSubscriptionSeatPurchasePreviewRequest
	if err := json.Unmarshal(body, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if in.AdditionalSeats < 1 {
		writeError(w, http.StatusBadRequest, "additional_seats must be positive")
		return
	}
	upstreamBody, err := json.Marshal(in)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to build seat purchase preview")
		return
	}
	h.proxyCloudSubscription(w, r, http.MethodPost,
		"/api/v1/subscriptions/"+workspaceID+"/seats/purchase-preview", userID, upstreamBody, nil)
}

// PurchaseCloudWorkspaceSubscriptionSeats forwards a user-confirmed quote.
// The allowlisted body omits any client workspace or absolute target quantity;
// Cloud repeats the quote and owns concurrency, idempotency, and Stripe writes.
func (h *Handler) PurchaseCloudWorkspaceSubscriptionSeats(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := h.requireCloudSubscriptionWorkspace(w, r, "owner", "admin")
	if !ok {
		return
	}
	body, ok := readCloudJSONBody(w, r)
	if !ok {
		return
	}
	var in cloudSubscriptionSeatPurchaseRequest
	if err := json.Unmarshal(body, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if in.AdditionalSeats < 1 || in.ExpectedCurrentSeats < 1 ||
		in.ExpectedPurchaseVersion < 1 || in.AcceptedProrationAmount < 0 || !isASCIICurrency(in.Currency) {
		writeError(w, http.StatusBadRequest, "invalid seat purchase confirmation")
		return
	}
	key, ok := requireCloudSubscriptionIdempotencyKey(w, r, in.IdempotencyKey)
	if !ok {
		return
	}
	if len(key) > maxCloudSubscriptionSeatPurchaseIdempotencyKeyLength {
		writeError(w, http.StatusBadRequest, "seat purchase idempotency key must be at most 200 bytes")
		return
	}
	in.Currency = strings.ToLower(in.Currency)
	in.IdempotencyKey = key
	upstreamBody, err := json.Marshal(in)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to build seat purchase request")
		return
	}
	h.proxyCloudSubscription(w, r, http.MethodPost,
		"/api/v1/subscriptions/"+workspaceID+"/seats/purchases", userID, upstreamBody,
		http.Header{idempotencyKeyHeader: []string{key}})
}

// PreviewCloudWorkspaceSubscriptionPlanChange accepts only the target plan.
// Cloud reads the current plan, interval and seats itself and returns Stripe's
// proration for switching the subscription to the target plan's Price.
func (h *Handler) PreviewCloudWorkspaceSubscriptionPlanChange(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := h.requireCloudSubscriptionWorkspace(w, r, "owner", "admin")
	if !ok {
		return
	}
	body, ok := readCloudJSONBody(w, r)
	if !ok {
		return
	}
	var in cloudSubscriptionPlanChangePreviewRequest
	if err := json.Unmarshal(body, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if !isCloudSubscriptionPaidPlan(in.Plan) {
		writeError(w, http.StatusBadRequest, "plan must be pro, business, or scale")
		return
	}
	upstreamBody, err := json.Marshal(in)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to build plan change preview")
		return
	}
	h.proxyCloudSubscription(w, r, http.MethodPost,
		"/api/v1/subscriptions/"+workspaceID+"/plan-changes/preview", userID, upstreamBody, nil)
}

// ChangeCloudWorkspaceSubscriptionPlan forwards a user-confirmed plan change
// quote. A downgrade's proration is a credit, so the accepted amount may be
// negative. Cloud repeats the quote and owns concurrency, idempotency, and the
// Stripe write.
func (h *Handler) ChangeCloudWorkspaceSubscriptionPlan(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := h.requireCloudSubscriptionWorkspace(w, r, "owner", "admin")
	if !ok {
		return
	}
	body, ok := readCloudJSONBody(w, r)
	if !ok {
		return
	}
	var in cloudSubscriptionPlanChangeRequest
	if err := json.Unmarshal(body, &in); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if !isCloudSubscriptionPaidPlan(in.Plan) || in.ExpectedSubscriptionVersion < 1 ||
		in.QuotedAt.IsZero() || !isASCIICurrency(in.Currency) {
		writeError(w, http.StatusBadRequest, "invalid plan change confirmation")
		return
	}
	key, ok := requireCloudSubscriptionIdempotencyKey(w, r, in.IdempotencyKey)
	if !ok {
		return
	}
	if len(key) > maxCloudSubscriptionPlanChangeIdempotencyKeyLength {
		writeError(w, http.StatusBadRequest, "plan change idempotency key must be at most 200 bytes")
		return
	}
	in.Currency = strings.ToLower(in.Currency)
	in.IdempotencyKey = key
	upstreamBody, err := json.Marshal(in)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to build plan change request")
		return
	}
	h.proxyCloudPlanWrite(w, r, "/api/v1/subscriptions/"+workspaceID+"/plan-changes",
		workspaceID, userID, upstreamBody, http.Header{idempotencyKeyHeader: []string{key}})
}

// proxyCloudPlanWrite forwards a POST that can change the workspace's plan and,
// when Cloud accepts it, refreshes the cached policy before answering.
func (h *Handler) proxyCloudPlanWrite(w http.ResponseWriter, r *http.Request, path, workspaceID, userID string, body []byte, headers http.Header) {
	resp := h.callCloudSubscription(w, r, http.MethodPost, path, userID, body, headers)
	if resp == nil {
		return
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		h.refreshCloudPolicy(r.Context(), workspaceID)
	}
	writeCloudUserResponse(w, r, resp)
}

// refreshCloudPolicy re-reads the workspace's policy after a request that
// changed its plan. Call it before answering: the client refetches its limits
// and paid features as soon as it hears back.
func (h *Handler) refreshCloudPolicy(ctx context.Context, workspaceID string) {
	refresher, ok := h.Entitlements.(entitlement.PolicyRefresher)
	if !ok {
		return
	}
	wsUUID, err := uuid.Parse(workspaceID)
	if err != nil {
		return
	}
	refresher.RefreshPolicy(ctx, wsUUID)
}

// CancelCloudWorkspaceScheduledPlanChange keeps the workspace on its current
// plan when the paid period ends. Cloud answers 204, also when nothing is
// scheduled.
func (h *Handler) CancelCloudWorkspaceScheduledPlanChange(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := h.requireCloudSubscriptionWorkspace(w, r, "owner", "admin")
	if !ok {
		return
	}
	h.proxyCloudSubscription(w, r, http.MethodDelete,
		"/api/v1/subscriptions/"+workspaceID+"/plan-changes/scheduled", userID, nil, nil)
}

func isASCIICurrency(value string) bool {
	if len(value) != 3 {
		return false
	}
	for _, char := range value {
		if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') {
			return false
		}
	}
	return true
}

func (h *Handler) CreateCloudWorkspaceSubscriptionPortal(w http.ResponseWriter, r *http.Request) {
	workspaceID, userID, ok := h.requireCloudSubscriptionWorkspace(w, r, "owner", "admin")
	if !ok {
		return
	}
	if _, ok := requireCloudSubscriptionIdempotencyKey(w, r, ""); !ok {
		return
	}
	h.proxyCloudSubscription(w, r, http.MethodPost, "/api/v1/subscriptions/"+workspaceID+"/portal-sessions", userID, nil, cloudSubscriptionIdempotencyHeaders(r))
}

// GetCloudBillingBalance forwards GET /api/v1/billing/balance.
//
// Returns the caller's wallet balance. Cloud reads `X-User-ID`; we
// stamp it from the authenticated context.
func (h *Handler) GetCloudBillingBalance(w http.ResponseWriter, r *http.Request) {
	h.proxyCloud(w, r, http.MethodGet, "/api/v1/billing/balance", cloudProxyOptions{
		withUserID: true,
	})
}

// ListCloudBillingTransactions forwards GET /api/v1/billing/transactions.
//
// The upstream supports `page` / `page_size`; we forward the query
// string unchanged.
func (h *Handler) ListCloudBillingTransactions(w http.ResponseWriter, r *http.Request) {
	h.proxyCloud(w, r, http.MethodGet, "/api/v1/billing/transactions", cloudProxyOptions{
		withUserID: true,
		withQuery:  true,
	})
}

// ListCloudBillingBatches forwards GET /api/v1/billing/batches.
//
// Returns paginated topup / bonus batches for the owner; same query
// shape as transactions.
func (h *Handler) ListCloudBillingBatches(w http.ResponseWriter, r *http.Request) {
	h.proxyCloud(w, r, http.MethodGet, "/api/v1/billing/batches", cloudProxyOptions{
		withUserID: true,
		withQuery:  true,
	})
}

// ListCloudBillingTopups forwards GET /api/v1/billing/topups.
func (h *Handler) ListCloudBillingTopups(w http.ResponseWriter, r *http.Request) {
	h.proxyCloud(w, r, http.MethodGet, "/api/v1/billing/topups", cloudProxyOptions{
		withUserID: true,
		withQuery:  true,
	})
}

// ListCloudBillingPriceTiers forwards GET /api/v1/billing/price-tiers.
//
// Per the upstream doc, this endpoint requires `X-User-ID` (it sits
// under the same auth fence as the rest of /api/v1/billing/*), even
// though the response is the same for every owner today. We stamp the
// header so cloud can audit who's listing tiers — and so the contract
// stays uniform if pricing later differentiates per-customer.
func (h *Handler) ListCloudBillingPriceTiers(w http.ResponseWriter, r *http.Request) {
	h.proxyCloud(w, r, http.MethodGet, "/api/v1/billing/price-tiers", cloudProxyOptions{
		withUserID: true,
	})
}

// CreateCloudBillingCheckoutSession forwards POST /api/v1/billing/checkout-sessions.
//
// Body shape (per upstream): `{tier_id, customer_email?}`. We don't
// care about its contents — proxyCloud validates only that
// it's syntactically JSON and forwards the bytes.
func (h *Handler) CreateCloudBillingCheckoutSession(w http.ResponseWriter, r *http.Request) {
	h.proxyCloud(w, r, http.MethodPost, "/api/v1/billing/checkout-sessions", cloudProxyOptions{
		withUserID: true,
		withBody:   true,
	})
}

// GetCloudBillingCheckoutSession forwards GET /api/v1/billing/checkout-sessions/{session_id}.
//
// The path param goes into the upstream URL; if missing we return 400
// before doing any network work.
func (h *Handler) GetCloudBillingCheckoutSession(w http.ResponseWriter, r *http.Request) {
	sessionID := chi.URLParam(r, "sessionId")
	if sessionID == "" {
		writeError(w, http.StatusBadRequest, "session_id is required")
		return
	}
	// Stripe Checkout session IDs are `cs_<base62>` by construction —
	// alphanumeric plus underscore, nothing else. We splice the value
	// straight into the upstream URL path, so anything outside that
	// alphabet could in principle introduce path / query / fragment
	// segments that re-target the request. Allow-list rather than
	// deny-list: a future Stripe-format bump cannot quietly slip a
	// new "harmful" character past us, it just rejects until we
	// widen the rule consciously.
	if !isValidStripeSessionID(sessionID) {
		writeError(w, http.StatusBadRequest, "invalid session_id")
		return
	}
	h.proxyCloud(w, r, http.MethodGet, "/api/v1/billing/checkout-sessions/"+sessionID, cloudProxyOptions{
		withUserID: true,
	})
}

// isValidStripeSessionID reports whether s is a syntactically
// plausible Stripe Checkout session id: a non-empty string of
// `[A-Za-z0-9_]`. Stripe's own format is `cs_<base62>`, but we
// accept the broader alphanumeric+underscore set because (a) it
// covers every Stripe ID variant that might ever route here and
// (b) it stays in lockstep with Stripe's own ID grammar without
// hard-coding the `cs_` prefix.
func isValidStripeSessionID(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		switch {
		case c >= 'a' && c <= 'z':
		case c >= 'A' && c <= 'Z':
		case c >= '0' && c <= '9':
		case c == '_':
		default:
			return false
		}
	}
	return true
}

// CreateCloudBillingPortalSession forwards POST /api/v1/billing/portal-sessions.
//
// Body shape is upstream-defined; can be empty. We treat it as
// optional JSON: proxyCloud rejects empty bodies on
// withBody=true, so for portal-sessions we explicitly do NOT mark
// withBody and also send no body upstream. If the upstream contract
// later requires a body, switch this to withBody and let cloud
// validate.
func (h *Handler) CreateCloudBillingPortalSession(w http.ResponseWriter, r *http.Request) {
	h.proxyCloud(w, r, http.MethodPost, "/api/v1/billing/portal-sessions", cloudProxyOptions{
		withUserID: true,
	})
}

// HandleCloudBillingStripeWebhook is the public ingress for Stripe
// webhook deliveries. Three things are critical here and are *not*
// shared with the standard proxyCloud path:
//
//  1. NO authentication. Stripe POSTs from its own infrastructure;
//     we don't have a user context and don't try to invent one.
//     Application-layer auth is replaced by Stripe's HMAC signature,
//     which the upstream cloud service verifies. This route therefore
//     sits OUTSIDE the Auth group in router.go.
//
//  2. The body is forwarded byte-for-byte. Stripe's signature is
//     computed over the exact bytes it sent. We must NOT json.Unmarshal
//     /re-marshal, trim whitespace, or otherwise touch the payload —
//     even a single byte difference fails verification.
//
//  3. The `Stripe-Signature` header is forwarded verbatim. That's
//     the entire authentication channel from Stripe to the upstream.
//
// We DO bound the read with MaxBytesReader so a malicious or
// misconfigured sender can't make us buffer arbitrary memory before
// the upstream rejects on signature.
//
// Two pre-checks happen BEFORE we read the body:
//
//   - Per-IP rate limits (mirrors HandleAutopilotWebhook). Every
//     request consumes the high absolute ceiling. The low per-IP
//     limiter only tracks bad-credential debt: a request is charged
//     to it when the signature header is missing or the upstream
//     rejects the signature (401), and the pre-check here never
//     consumes it. Real Stripe deliveries share a handful of egress
//     IPs — or, without MULTICA_TRUSTED_PROXIES, the load balancer's
//     single IP — so charging every delivery would throttle real
//     payments after a few checkouts a minute, while a spray of bad
//     signatures still trips the fast-path 429.
//
//   - Mandatory `Stripe-Signature` header. Real Stripe deliveries
//     always include it; absence ≡ not from Stripe. Returning 401
//     locally saves an upstream RTT on the most common kind of
//     unauthorized poke (curl from a script kiddie). This is a strict
//     superset of what the upstream would do — Cloud also rejects
//     missing-signature with 401 — so it does not change Stripe's
//     own delivery dashboard view.
func (h *Handler) HandleCloudBillingStripeWebhook(w http.ResponseWriter, r *http.Request) {
	if h.CloudClient == nil || !h.CloudClient.Enabled() {
		writeFeatureDisabled(w, "cloud_runtime_not_configured", "Multica Cloud is not configured")
		return
	}

	// Per-IP rate limits BEFORE reading the body or hitting upstream.
	// We deliberately reuse the autopilot webhook's limiters: both are
	// public unauthenticated ingress with the same abuse profile, and
	// budgeting them together gives a single knob to tune.
	ip := h.clientIPForRateLimit(r)
	if ip != "" && h.WebhookAbsoluteIPRateLimiter != nil && !h.WebhookAbsoluteIPRateLimiter.Allow(r.Context(), ip) {
		writeWebhookRateLimit(w, r, h.WebhookAbsoluteIPRateLimiter, ip, "absolute_ip", h.Metrics)
		return
	}
	if ip != "" && h.WebhookIPRateLimiter != nil && !slidingWindowLimiterCheck(r.Context(), h.WebhookIPRateLimiter, ip) {
		writeWebhookRateLimit(w, r, h.WebhookIPRateLimiter, ip, "bad_credential_ip", h.Metrics)
		return
	}
	chargeBadCredential := func() {
		if ip != "" && h.WebhookIPRateLimiter != nil {
			h.WebhookIPRateLimiter.Allow(r.Context(), ip)
		}
	}

	// Real Stripe deliveries always include Stripe-Signature; the
	// absence is a confident "not from Stripe" signal. Reject locally
	// to save the upstream RTT. NOTE: we use Header.Values to detect
	// presence rather than Get, so a header explicitly set to "" still
	// counts as missing (matches the upstream's interpretation).
	if len(r.Header.Values(stripeSignatureHeader)) == 0 {
		chargeBadCredential()
		writeError(w, http.StatusUnauthorized, "missing Stripe-Signature header")
		return
	}

	// Body cap matches the JSON proxy. Stripe's documented payload
	// ceiling is much smaller; the limit is defense, not contract.
	r.Body = http.MaxBytesReader(w, r.Body, maxStripeWebhookBodySize)
	// io.ReadAll is appropriate here because the webhook body is
	// fully consumed before forwarding (Stripe signs the bytes; we
	// can't stream). Unlike the JSON proxy we deliberately do NOT
	// trim whitespace or json-validate — the upstream signature
	// check is computed over exactly what we received, so any
	// transformation here would silently break verification.
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "request body is too large")
			return
		}
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	// Forward Stripe-Signature verbatim, plus Stripe's original
	// Content-Type (so the upstream sees the exact same header set
	// it would if Stripe were calling it directly). The cloud client's
	// default Content-Type would override `application/json;
	// charset=utf-8` to plain `application/json`; signature
	// verification doesn't care (HMAC is over the body), but
	// preserving the exact header is cheap and removes a debug-time
	// "why does this header look different?" surprise. Caller-
	// supplied Headers in cloudclient.Request override defaults, so
	// putting Content-Type here is enough.
	headers := http.Header{}
	if sigs := r.Header.Values(stripeSignatureHeader); len(sigs) > 0 {
		headers[stripeSignatureHeader] = sigs
	}
	if cts := r.Header.Values("Content-Type"); len(cts) > 0 {
		headers["Content-Type"] = cts
	}

	resp, err := h.CloudClient.Do(r.Context(), cloudclient.Request{
		Method:    http.MethodPost,
		Path:      "/api/v1/webhooks/stripe",
		Body:      body,
		Headers:   headers,
		RequestID: cloudRequestID(r),
		Op:        "billing",
		// Intentionally no UserID — webhook is unauthenticated by
		// design; injecting an empty header would still be harmless,
		// but staying explicit makes the contract obvious to readers.
	})
	if err != nil {
		writeCloudError(w, r, err)
		return
	}
	// Cloud answers 401 only when Stripe-Signature fails verification.
	if resp.StatusCode == http.StatusUnauthorized {
		chargeBadCredential()
	}
	writeCloudResponse(w, resp)
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		h.recordStripeCheckoutCompleted(r.Context(), body)
	}
}
