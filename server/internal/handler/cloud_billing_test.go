package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/cloudclient"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/entitlement/entitlementtest"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/middleware"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// proxyExpectation captures the assertions every standard
// cloud-billing endpoint shares: it must call the cloud proxy with a
// specific method/path, must stamp X-User-ID from the authenticated
// context, and must return the upstream response untouched.
//
// Reusing this table-driven helper keeps the per-endpoint tests small
// — the interesting per-endpoint logic lives in `withQuery` /
// `withBody` / dynamic-path-param branches.
type billingProxyCase struct {
	name   string
	method string
	path   string // path on OUR router, e.g. /api/cloud-billing/balance
	body   any    // nil for GET; map / struct for POST bodies
	wantPx string // expected upstream path
	wantQ  string // expected upstream query (encoded form), "" if none
	invoke func(t *testing.T, w http.ResponseWriter, r *http.Request)
}

// TestCloudBillingProxiesForwardCorrectly walks every standard
// endpoint at once: each one must hit the right upstream path with
// the right method and the caller's user id. Single test = single
// stub configuration; we just rotate which handler we invoke. This
// is the cheapest way to keep all 7 standard endpoints covered
// without duplicating the proxy plumbing per test.
func TestCloudBillingProxiesForwardCorrectly(t *testing.T) {
	cases := []billingProxyCase{
		{
			name:   "balance",
			method: http.MethodGet,
			path:   "/api/cloud-billing/balance",
			wantPx: "/api/v1/billing/balance",
			invoke: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				testHandler.GetCloudBillingBalance(w, r)
			},
		},
		{
			name:   "transactions list with paging",
			method: http.MethodGet,
			path:   "/api/cloud-billing/transactions?page=2&page_size=50",
			wantPx: "/api/v1/billing/transactions",
			wantQ:  "page=2&page_size=50",
			invoke: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				testHandler.ListCloudBillingTransactions(w, r)
			},
		},
		{
			name:   "batches list",
			method: http.MethodGet,
			path:   "/api/cloud-billing/batches?page_size=10",
			wantPx: "/api/v1/billing/batches",
			wantQ:  "page_size=10",
			invoke: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				testHandler.ListCloudBillingBatches(w, r)
			},
		},
		{
			name:   "topups list",
			method: http.MethodGet,
			path:   "/api/cloud-billing/topups",
			wantPx: "/api/v1/billing/topups",
			invoke: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				testHandler.ListCloudBillingTopups(w, r)
			},
		},
		{
			name:   "price tiers",
			method: http.MethodGet,
			path:   "/api/cloud-billing/price-tiers",
			wantPx: "/api/v1/billing/price-tiers",
			invoke: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				testHandler.ListCloudBillingPriceTiers(w, r)
			},
		},
		{
			name:   "create checkout session",
			method: http.MethodPost,
			path:   "/api/cloud-billing/checkout-sessions",
			body:   map[string]any{"tier_id": "starter"},
			wantPx: "/api/v1/billing/checkout-sessions",
			invoke: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				testHandler.CreateCloudBillingCheckoutSession(w, r)
			},
		},
		{
			name:   "create portal session",
			method: http.MethodPost,
			path:   "/api/cloud-billing/portal-sessions",
			wantPx: "/api/v1/billing/portal-sessions",
			invoke: func(t *testing.T, w http.ResponseWriter, r *http.Request) {
				testHandler.CreateCloudBillingPortalSession(w, r)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			proxy := &fakeCloudProxy{
				enabled: true,
				resp: &cloudclient.Response{
					StatusCode: http.StatusOK,
					Body:       []byte(`{"ok":true}`),
				},
			}
			useCloudProxy(t, proxy)

			req := newRequest(tc.method, tc.path, tc.body)
			w := httptest.NewRecorder()
			tc.invoke(t, w, req)

			if w.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
			}
			if !proxy.called {
				t.Fatal("expected cloud proxy to be called")
			}
			if proxy.req.Method != tc.method {
				t.Errorf("upstream method = %s, want %s", proxy.req.Method, tc.method)
			}
			if proxy.req.Path != tc.wantPx {
				t.Errorf("upstream path = %s, want %s", proxy.req.Path, tc.wantPx)
			}
			if proxy.req.UserID != testUserID {
				t.Errorf("upstream user_id = %q, want %q", proxy.req.UserID, testUserID)
			}
			if got := proxy.req.Query.Encode(); got != tc.wantQ {
				t.Errorf("upstream query = %q, want %q", got, tc.wantQ)
			}
			// Body should be present on POST cases and absent on GET.
			if tc.method == http.MethodPost && tc.body != nil && len(proxy.req.Body) == 0 {
				t.Error("expected upstream body on POST, got empty")
			}
			if tc.method == http.MethodGet && len(proxy.req.Body) > 0 {
				t.Errorf("upstream body should be empty on GET, got %s", proxy.req.Body)
			}
		})
	}
}

// TestGetCloudBillingCheckoutSession_AppendsSessionIDToPath pins the
// dynamic-path handler. The session id flows from chi URL param into
// the upstream URL, and the upstream therefore sees a different path
// than every other billing endpoint — easy to break by accident.
func TestGetCloudBillingCheckoutSession_AppendsSessionIDToPath(t *testing.T) {
	proxy := &fakeCloudProxy{
		enabled: true,
		resp: &cloudclient.Response{
			StatusCode: http.StatusOK,
			Body:       []byte(`{"order_id":"o","status":"credited"}`),
		},
	}
	useCloudProxy(t, proxy)

	req := newRequest(http.MethodGet, "/api/cloud-billing/checkout-sessions/cs_test_abc", nil)
	req = withURLParam(req, "sessionId", "cs_test_abc")
	w := httptest.NewRecorder()

	testHandler.GetCloudBillingCheckoutSession(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if proxy.req.Path != "/api/v1/billing/checkout-sessions/cs_test_abc" {
		t.Errorf("upstream path = %s, want /api/v1/billing/checkout-sessions/cs_test_abc", proxy.req.Path)
	}
	if proxy.req.UserID != testUserID {
		t.Errorf("upstream user_id = %q", proxy.req.UserID)
	}
}

// TestGetCloudBillingCheckoutSession_RejectsPathTraversal pins the
// defensive bail when the session_id contains characters that would
// alter URL semantics. The cloud client rejects paths missing
// the leading slash but does not otherwise sanitize, so a stray `/`
// here would re-target the upstream request.
func TestGetCloudBillingCheckoutSession_RejectsPathTraversal(t *testing.T) {
	proxy := &fakeCloudProxy{enabled: true}
	useCloudProxy(t, proxy)

	for _, sessionID := range []string{
		"cs_test/../admin",
		"cs?inject=1",
		"cs#frag",
	} {
		t.Run(sessionID, func(t *testing.T) {
			req := newRequest(http.MethodGet, "/api/cloud-billing/checkout-sessions/x", nil)
			req = withURLParam(req, "sessionId", sessionID)
			w := httptest.NewRecorder()
			testHandler.GetCloudBillingCheckoutSession(w, req)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
			}
			if proxy.called {
				t.Fatal("upstream must not be called for invalid session_id")
			}
		})
	}
}

// TestGetCloudBillingCheckoutSession_MissingPathParamReturns400 pins
// the no-id branch (defensive — chi shouldn't route to us without a
// param, but we guard anyway).
func TestGetCloudBillingCheckoutSession_MissingPathParamReturns400(t *testing.T) {
	proxy := &fakeCloudProxy{enabled: true}
	useCloudProxy(t, proxy)

	req := newRequest(http.MethodGet, "/api/cloud-billing/checkout-sessions/", nil)
	// No URL param injected.
	w := httptest.NewRecorder()
	testHandler.GetCloudBillingCheckoutSession(w, req)

	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if proxy.called {
		t.Fatal("upstream must not be called when session_id is missing")
	}
}

// TestCloudBillingDisabledReturnsForbidden confirms self-hosted
// deployments (no cloud URL configured) get a non-retryable 403 rather than
// a cryptic upstream error.
func TestCloudBillingDisabledReturnsForbidden(t *testing.T) {
	useCloudProxy(t, &fakeCloudProxy{enabled: false})

	req := newRequest(http.MethodGet, "/api/cloud-billing/balance", nil)
	w := httptest.NewRecorder()
	testHandler.GetCloudBillingBalance(w, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
}

func withCloudSubscriptionWorkspace(req *http.Request, role string) *http.Request {
	ctx := middleware.SetMemberContext(req.Context(), testWorkspaceID, db.Member{Role: role})
	return req.WithContext(ctx)
}

func TestCloudWorkspaceSubscriptionsDisabledByDefault(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, false)

	reads := map[string]func(http.ResponseWriter, *http.Request){
		"/api/cloud-subscriptions/summary": testHandler.GetCloudWorkspaceSubscriptionSummary,
		"/api/cloud-subscriptions/prices":  testHandler.GetCloudWorkspaceSubscriptionPrices,
	}
	for path, invoke := range reads {
		t.Run(path, func(t *testing.T) {
			proxy := &fakeCloudProxy{enabled: true}
			useCloudProxy(t, proxy)

			req := withCloudSubscriptionWorkspace(newRequest(http.MethodGet, path, nil), "member")
			w := httptest.NewRecorder()
			invoke(w, req)

			if w.Code != http.StatusForbidden {
				t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
			}
			if proxy.called {
				t.Fatal("upstream must not be called while the feature flag is off")
			}
		})
	}

	t.Run("/api/cloud-subscriptions/trial", func(t *testing.T) {
		proxy := &fakeCloudProxy{enabled: true}
		useCloudProxy(t, proxy)

		req := withCloudSubscriptionWorkspace(newRequest(http.MethodPost, "/api/cloud-subscriptions/trial", nil), "owner")
		w := httptest.NewRecorder()
		testHandler.StartCloudWorkspaceSubscriptionTrial(w, req)

		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "workspace_subscriptions_disabled") {
			t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
		}
		if proxy.called {
			t.Fatal("a trial must not start while the feature flag is off")
		}
	})
}

func TestCloudWorkspaceSubscriptionReadAndWritesUseScopedPaths(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, true)

	cases := []struct {
		name       string
		method     string
		path       string
		role       string
		wantStatus int
		wantPath   string
		invoke     func(http.ResponseWriter, *http.Request)
	}{
		{
			name:       "member reads billing summary",
			method:     http.MethodGet,
			path:       "/api/cloud-subscriptions/summary",
			role:       "member",
			wantStatus: http.StatusOK,
			wantPath:   "/api/v1/subscriptions/" + testWorkspaceID + "/summary",
			invoke:     testHandler.GetCloudWorkspaceSubscriptionSummary,
		},
		{
			name:       "member reads seat prices",
			method:     http.MethodGet,
			path:       "/api/cloud-subscriptions/prices",
			role:       "member",
			wantStatus: http.StatusOK,
			wantPath:   "/api/v1/subscriptions/" + testWorkspaceID + "/prices",
			invoke:     testHandler.GetCloudWorkspaceSubscriptionPrices,
		},
		{
			name:       "admin reconciles seats",
			method:     http.MethodPost,
			path:       "/api/cloud-subscriptions/seats/reconcile",
			role:       "admin",
			wantStatus: http.StatusOK,
			wantPath:   "/api/v1/subscriptions/" + testWorkspaceID + "/seats/reconcile",
			invoke:     testHandler.ReconcileCloudWorkspaceSubscriptionSeats,
		},
		{
			name:       "admin starts a trial",
			method:     http.MethodPost,
			path:       "/api/cloud-subscriptions/trial",
			role:       "admin",
			wantStatus: http.StatusOK,
			wantPath:   "/api/v1/subscriptions/" + testWorkspaceID + "/trial",
			invoke:     testHandler.StartCloudWorkspaceSubscriptionTrial,
		},
		{
			name:       "owner opens portal",
			method:     http.MethodPost,
			path:       "/api/cloud-subscriptions/portal-sessions",
			role:       "owner",
			wantStatus: http.StatusOK,
			wantPath:   "/api/v1/subscriptions/" + testWorkspaceID + "/portal-sessions",
			invoke:     testHandler.CreateCloudWorkspaceSubscriptionPortal,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			proxy := &fakeCloudProxy{
				enabled: true,
				resp: &cloudclient.Response{
					StatusCode: tc.wantStatus,
					Body:       []byte(`{"ok":true}`),
				},
			}
			useCloudProxy(t, proxy)

			req := withCloudSubscriptionWorkspace(newRequest(tc.method, tc.path, nil), tc.role)
			if strings.Contains(tc.path, "portal-sessions") {
				req.Header.Set(idempotencyKeyHeader, "portal-request-1")
			}
			w := httptest.NewRecorder()
			tc.invoke(w, req)

			if w.Code != tc.wantStatus {
				t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
			}
			if proxy.req.Method != tc.method || proxy.req.Path != tc.wantPath {
				t.Fatalf("upstream = %s %s, want %s %s", proxy.req.Method, proxy.req.Path, tc.method, tc.wantPath)
			}
			if proxy.req.UserID != testUserID {
				t.Fatalf("upstream user_id = %q, want %q", proxy.req.UserID, testUserID)
			}
			if proxy.req.Op != "billing" {
				t.Fatalf("upstream op = %q, want billing", proxy.req.Op)
			}
			if strings.Contains(tc.path, "portal-sessions") && proxy.req.Headers.Get(idempotencyKeyHeader) != "portal-request-1" {
				t.Fatalf("upstream idempotency key = %q", proxy.req.Headers.Get(idempotencyKeyHeader))
			}
		})
	}
}

func TestCreateCloudWorkspaceSubscriptionCheckoutInjectsAuthoritativeWorkspaceAndEmail(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, true)
	proxy := &fakeCloudProxy{
		enabled: true,
		resp: &cloudclient.Response{
			StatusCode: http.StatusCreated,
			Body:       []byte(`{"url":"https://checkout.stripe.test/session"}`),
		},
	}
	useCloudProxy(t, proxy)

	req := newRequest(http.MethodPost, "/api/cloud-subscriptions/checkout-sessions", map[string]any{
		"workspace_id":    "00000000-0000-0000-0000-000000000001",
		"plan":            "business",
		"interval":        "year",
		"idempotency_key": "checkout-request-1",
		"customer_email":  "attacker@example.com",
	})
	req.Header.Set(idempotencyKeyHeader, "checkout-header-1")
	req = withCloudSubscriptionWorkspace(req, "owner")
	w := httptest.NewRecorder()
	testHandler.CreateCloudWorkspaceSubscriptionCheckout(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if proxy.req.Path != "/api/v1/subscriptions/checkout-sessions" || proxy.req.Method != http.MethodPost {
		t.Fatalf("upstream = %s %s", proxy.req.Method, proxy.req.Path)
	}
	var body cloudSubscriptionCheckoutUpstreamRequest
	if err := json.Unmarshal(proxy.req.Body, &body); err != nil {
		t.Fatalf("decode upstream body: %v", err)
	}
	if body.WorkspaceID != testWorkspaceID {
		t.Fatalf("upstream workspace_id = %q, want middleware workspace %q", body.WorkspaceID, testWorkspaceID)
	}
	if body.Plan != "business" || body.Interval != "year" || body.IdempotencyKey != "checkout-request-1" || body.CustomerEmail != handlerTestEmail {
		t.Fatalf("upstream body = %+v", body)
	}
	if got := proxy.req.Headers.Get(idempotencyKeyHeader); got != "checkout-header-1" {
		t.Fatalf("upstream idempotency key = %q", got)
	}
}

func TestCreateCloudWorkspaceSubscriptionCheckoutAllowsScale(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, true)
	proxy := &fakeCloudProxy{
		enabled: true,
		resp: &cloudclient.Response{
			StatusCode: http.StatusCreated,
			Body:       []byte(`{"url":"https://checkout.stripe.test/scale-session"}`),
		},
	}
	useCloudProxy(t, proxy)

	req := withCloudSubscriptionWorkspace(newRequest(http.MethodPost, "/api/cloud-subscriptions/checkout-sessions", map[string]any{
		"plan":            "scale",
		"interval":        "year",
		"idempotency_key": "checkout-scale-1",
	}), "owner")
	w := httptest.NewRecorder()
	testHandler.CreateCloudWorkspaceSubscriptionCheckout(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var body cloudSubscriptionCheckoutUpstreamRequest
	if err := json.Unmarshal(proxy.req.Body, &body); err != nil {
		t.Fatalf("decode upstream body: %v", err)
	}
	if body.Plan != "scale" || body.Interval != "year" || body.WorkspaceID != testWorkspaceID {
		t.Fatalf("upstream body = %+v", body)
	}
}

// An upgrade started from a full invite dialog buys a seat for the invitation
// it holds back (MUL-9488). The count is forwarded within bounds; a plain
// checkout sends none.
func TestCreateCloudWorkspaceSubscriptionCheckoutForwardsAdditionalSeats(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, true)
	checkout := func(body map[string]any) (*httptest.ResponseRecorder, *fakeCloudProxy) {
		proxy := &fakeCloudProxy{
			enabled: true,
			resp: &cloudclient.Response{
				StatusCode: http.StatusCreated,
				Body:       []byte(`{"url":"https://checkout.stripe.test/session"}`),
			},
		}
		useCloudProxy(t, proxy)
		req := withCloudSubscriptionWorkspace(newRequest(http.MethodPost, "/api/cloud-subscriptions/checkout-sessions", body), "owner")
		w := httptest.NewRecorder()
		testHandler.CreateCloudWorkspaceSubscriptionCheckout(w, req)
		return w, proxy
	}
	base := func(extra map[string]any) map[string]any {
		body := map[string]any{"plan": "pro", "interval": "year", "idempotency_key": "checkout-seats-" + uuid.NewString()}
		for key, value := range extra {
			body[key] = value
		}
		return body
	}

	w, proxy := checkout(base(map[string]any{"additional_seats": 1, "expected_storage_bytes": 20_000_000_000}))
	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var upstream map[string]any
	if err := json.Unmarshal(proxy.req.Body, &upstream); err != nil {
		t.Fatalf("decode upstream body: %v", err)
	}
	if upstream["expected_storage_bytes"] != float64(20_000_000_000) {
		t.Fatalf("storage precondition missing: %v", upstream)
	}
	if upstream["additional_seats"] != float64(1) {
		t.Fatalf("upstream additional_seats = %v, want 1", upstream["additional_seats"])
	}

	w, proxy = checkout(base(nil))
	if w.Code != http.StatusCreated {
		t.Fatalf("plain checkout status = %d", w.Code)
	}
	upstream = nil
	if err := json.Unmarshal(proxy.req.Body, &upstream); err != nil {
		t.Fatalf("decode upstream body: %v", err)
	}
	if _, ok := upstream["additional_seats"]; ok {
		t.Fatalf("plain checkout forwarded additional_seats: %v", upstream)
	}

	for _, seats := range []int{-1, maxCheckoutAdditionalSeats + 1} {
		w, proxy = checkout(base(map[string]any{"additional_seats": seats}))
		if w.Code != http.StatusBadRequest || proxy.called {
			t.Fatalf("additional_seats %d: status = %d, upstream = %q; want 400 without a Cloud call", seats, w.Code, proxy.req.Path)
		}
	}
}

func TestCreateCloudWorkspaceSubscriptionCheckoutFailsWhenPayerCannotBeResolved(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, true)
	proxy := &fakeCloudProxy{enabled: true}
	useCloudProxy(t, proxy)

	req := newRequest(http.MethodPost, "/api/cloud-subscriptions/checkout-sessions", map[string]any{
		"plan":            "pro",
		"interval":        "month",
		"idempotency_key": "checkout-request-missing-payer",
	})
	req.Header.Set("X-User-ID", "00000000-0000-0000-0000-000000000099")
	req = withCloudSubscriptionWorkspace(req, "owner")
	w := httptest.NewRecorder()
	testHandler.CreateCloudWorkspaceSubscriptionCheckout(w, req)

	if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "failed to resolve checkout payer") {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if proxy.called {
		t.Fatal("upstream must not be called without an authoritative payer email")
	}
}

func TestCreateCloudWorkspaceSubscriptionCheckoutRejectsInvalidPayerID(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, true)
	proxy := &fakeCloudProxy{enabled: true}
	useCloudProxy(t, proxy)

	req := newRequest(http.MethodPost, "/api/cloud-subscriptions/checkout-sessions", map[string]any{
		"plan":            "pro",
		"interval":        "month",
		"idempotency_key": "checkout-request-invalid-payer",
	})
	req.Header.Set("X-User-ID", "not-a-uuid")
	req = withCloudSubscriptionWorkspace(req, "owner")
	w := httptest.NewRecorder()
	testHandler.CreateCloudWorkspaceSubscriptionCheckout(w, req)

	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid user id") {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if proxy.called {
		t.Fatal("upstream must not be called with an invalid payer id")
	}
}

func TestCreateCloudWorkspaceSubscriptionCheckoutRejectsEmptyPayerEmail(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, true)
	proxy := &fakeCloudProxy{enabled: true}
	useCloudProxy(t, proxy)
	emptyEmailUserID := dbfx.User(t, "Empty Checkout Email", "   ")
	dbfx.Member(t, testWorkspaceID, emptyEmailUserID, "owner")

	req := newRequest(http.MethodPost, "/api/cloud-subscriptions/checkout-sessions", map[string]any{
		"plan":            "pro",
		"interval":        "month",
		"idempotency_key": "checkout-request-empty-email",
	})
	req.Header.Set("X-User-ID", emptyEmailUserID)
	req = withCloudSubscriptionWorkspace(req, "owner")
	w := httptest.NewRecorder()
	testHandler.CreateCloudWorkspaceSubscriptionCheckout(w, req)

	if w.Code != http.StatusInternalServerError || !strings.Contains(w.Body.String(), "checkout payer email is unavailable") {
		t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
	}
	if proxy.called {
		t.Fatal("upstream must not be called without a payer email")
	}
}

func TestCreateCloudWorkspaceSubscriptionCheckoutAcceptsHeaderIdempotencyKey(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, true)
	proxy := &fakeCloudProxy{
		enabled: true,
		resp: &cloudclient.Response{
			StatusCode: http.StatusCreated,
			Body:       []byte(`{"url":"https://checkout.stripe.test/session"}`),
		},
	}
	useCloudProxy(t, proxy)

	req := withCloudSubscriptionWorkspace(
		newRequest(http.MethodPost, "/api/cloud-subscriptions/checkout-sessions", map[string]any{"plan": "pro", "interval": "month"}),
		"admin",
	)
	req.Header.Set(idempotencyKeyHeader, "checkout-header-only")
	w := httptest.NewRecorder()
	testHandler.CreateCloudWorkspaceSubscriptionCheckout(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	var body cloudSubscriptionCheckoutUpstreamRequest
	if err := json.Unmarshal(proxy.req.Body, &body); err != nil {
		t.Fatalf("decode upstream body: %v", err)
	}
	if body.IdempotencyKey != "checkout-header-only" {
		t.Fatalf("upstream body idempotency_key = %q", body.IdempotencyKey)
	}
}

func TestCloudWorkspaceSeatPurchaseForwardsOnlyAdditiveConfirmation(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, true)
	proxy := &fakeCloudProxy{enabled: true, resp: &cloudclient.Response{StatusCode: http.StatusAccepted, Body: []byte(`{"status":"submitted"}`)}}
	useCloudProxy(t, proxy)
	req := withCloudSubscriptionWorkspace(newRequest(http.MethodPost, "/api/cloud-subscriptions/seats/purchases", map[string]any{
		"workspace_id":              "00000000-0000-0000-0000-000000000001",
		"target_seats":              999,
		"additional_seats":          2,
		"expected_current_seats":    5,
		"expected_purchase_version": 9,
		"accepted_proration_amount": 425,
		"currency":                  "USD",
		"idempotency_key":           "seat-request-1",
	}), "admin")
	w := httptest.NewRecorder()
	testHandler.PurchaseCloudWorkspaceSubscriptionSeats(w, req)

	if w.Code != http.StatusAccepted || proxy.req.Path != "/api/v1/subscriptions/"+testWorkspaceID+"/seats/purchases" {
		t.Fatalf("status=%d path=%s body=%s", w.Code, proxy.req.Path, w.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(proxy.req.Body, &body); err != nil {
		t.Fatal(err)
	}
	if _, ok := body["workspace_id"]; ok {
		t.Fatalf("client workspace leaked upstream: %v", body)
	}
	if _, ok := body["target_seats"]; ok {
		t.Fatalf("absolute target leaked upstream: %v", body)
	}
	if body["additional_seats"] != float64(2) || body["currency"] != "usd" || body["idempotency_key"] != "seat-request-1" {
		t.Fatalf("upstream body=%v", body)
	}
	if proxy.req.Headers.Get(idempotencyKeyHeader) != "seat-request-1" {
		t.Fatalf("upstream idempotency=%q", proxy.req.Headers.Get(idempotencyKeyHeader))
	}
}

func TestCloudWorkspaceSeatPurchasePreviewUsesAuthoritativePath(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, true)
	proxy := &fakeCloudProxy{enabled: true, resp: &cloudclient.Response{StatusCode: http.StatusOK, Body: []byte(`{"resulting_seats":7}`)}}
	useCloudProxy(t, proxy)
	req := withCloudSubscriptionWorkspace(newRequest(http.MethodPost, "/api/cloud-subscriptions/seats/purchase-preview", map[string]any{
		"additional_seats": 10_001, "workspace_id": "00000000-0000-0000-0000-000000000002", "target_seats": 999,
	}), "owner")
	w := httptest.NewRecorder()
	testHandler.PreviewCloudWorkspaceSubscriptionSeatPurchase(w, req)

	if w.Code != http.StatusOK || proxy.req.Path != "/api/v1/subscriptions/"+testWorkspaceID+"/seats/purchase-preview" {
		t.Fatalf("status=%d path=%s body=%s", w.Code, proxy.req.Path, w.Body.String())
	}
	if string(proxy.req.Body) != `{"additional_seats":10001}` {
		t.Fatalf("upstream body=%s", proxy.req.Body)
	}
}

func TestCloudWorkspaceSeatPurchaseRejectsInvalidRequests(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, true)
	tests := []struct {
		name   string
		role   string
		body   map[string]any
		header string
	}{
		{name: "missing confirmation fields", role: "owner", body: map[string]any{"additional_seats": 1}},
		{name: "non-positive current seats", role: "owner", body: map[string]any{"additional_seats": 2, "expected_current_seats": 0, "expected_purchase_version": 1, "accepted_proration_amount": 0, "currency": "usd", "idempotency_key": "key"}},
		{name: "bad currency", role: "owner", body: map[string]any{"additional_seats": 1, "expected_current_seats": 5, "expected_purchase_version": 1, "accepted_proration_amount": 0, "currency": "u$d", "idempotency_key": "key"}},
		{name: "long key", role: "owner", body: map[string]any{"additional_seats": 1, "expected_current_seats": 5, "expected_purchase_version": 1, "accepted_proration_amount": 0, "currency": "usd"}, header: strings.Repeat("a", 201)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			proxy := &fakeCloudProxy{enabled: true}
			useCloudProxy(t, proxy)
			req := withCloudSubscriptionWorkspace(newRequest(http.MethodPost, "/api/cloud-subscriptions/seats/purchases", tc.body), tc.role)
			if tc.header != "" {
				req.Header.Set(idempotencyKeyHeader, tc.header)
			}
			w := httptest.NewRecorder()
			testHandler.PurchaseCloudWorkspaceSubscriptionSeats(w, req)
			if w.Code != http.StatusBadRequest {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			if proxy.called {
				t.Fatal("invalid request reached upstream")
			}
		})
	}
}

func TestCloudWorkspacePlanChangePreviewForwardsOnlyTargetPlan(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, true)
	proxy := &fakeCloudProxy{enabled: true, resp: &cloudclient.Response{StatusCode: http.StatusOK, Body: []byte(`{"target_plan":"business"}`)}}
	useCloudProxy(t, proxy)
	req := withCloudSubscriptionWorkspace(newRequest(http.MethodPost, "/api/cloud-subscriptions/plan-changes/preview", map[string]any{
		"plan": "business", "workspace_id": "00000000-0000-0000-0000-000000000002", "interval": "year",
	}), "admin")
	w := httptest.NewRecorder()
	testHandler.PreviewCloudWorkspaceSubscriptionPlanChange(w, req)

	if w.Code != http.StatusOK || proxy.req.Path != "/api/v1/subscriptions/"+testWorkspaceID+"/plan-changes/preview" {
		t.Fatalf("status=%d path=%s body=%s", w.Code, proxy.req.Path, w.Body.String())
	}
	if string(proxy.req.Body) != `{"plan":"business"}` {
		t.Fatalf("upstream body=%s", proxy.req.Body)
	}

	proxy.called = false
	proxy.resp = &cloudclient.Response{StatusCode: http.StatusOK, Body: []byte(`{"target_plan":"scale"}`)}
	req = withCloudSubscriptionWorkspace(newRequest(http.MethodPost, "/api/cloud-subscriptions/plan-changes/preview", map[string]any{
		"plan": "scale",
	}), "owner")
	w = httptest.NewRecorder()
	testHandler.PreviewCloudWorkspaceSubscriptionPlanChange(w, req)
	if w.Code != http.StatusOK || string(proxy.req.Body) != `{"plan":"scale"}` {
		t.Fatalf("scale preview: status=%d body=%s upstream=%s", w.Code, w.Body.String(), proxy.req.Body)
	}
}

func TestCloudWorkspacePlanChangeForwardsOnlyConfirmedQuote(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, true)
	proxy := &fakeCloudProxy{enabled: true, resp: &cloudclient.Response{StatusCode: http.StatusOK, Body: []byte(`{"plan":"pro"}`)}}
	useCloudProxy(t, proxy)
	req := withCloudSubscriptionWorkspace(newRequest(http.MethodPost, "/api/cloud-subscriptions/plan-changes", map[string]any{
		"workspace_id":                  "00000000-0000-0000-0000-000000000002",
		"interval":                      "year",
		"plan":                          "pro",
		"expected_subscription_version": 7,
		"quoted_at":                     "2026-11-18T08:00:00Z",
		// A downgrade's proration is a credit, so a negative amount is valid.
		"accepted_proration_amount": -4500,
		"currency":                  "USD",
		"idempotency_key":           "plan-change-1",
	}), "owner")
	w := httptest.NewRecorder()
	testHandler.ChangeCloudWorkspaceSubscriptionPlan(w, req)

	if w.Code != http.StatusOK || proxy.req.Path != "/api/v1/subscriptions/"+testWorkspaceID+"/plan-changes" {
		t.Fatalf("status=%d path=%s body=%s", w.Code, proxy.req.Path, w.Body.String())
	}
	var body map[string]any
	if err := json.Unmarshal(proxy.req.Body, &body); err != nil {
		t.Fatal(err)
	}
	for _, leaked := range []string{"workspace_id", "interval"} {
		if _, ok := body[leaked]; ok {
			t.Fatalf("%s leaked upstream: %v", leaked, body)
		}
	}
	if body["plan"] != "pro" || body["expected_subscription_version"] != float64(7) ||
		body["quoted_at"] != "2026-11-18T08:00:00Z" || body["accepted_proration_amount"] != float64(-4500) ||
		body["currency"] != "usd" || body["idempotency_key"] != "plan-change-1" {
		t.Fatalf("upstream body=%v", body)
	}
	if proxy.req.Headers.Get(idempotencyKeyHeader) != "plan-change-1" {
		t.Fatalf("upstream idempotency=%q", proxy.req.Headers.Get(idempotencyKeyHeader))
	}
}

func TestCloudWorkspacePeriodEndPlanChange(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, true)
	proxy := &fakeCloudProxy{enabled: true, resp: &cloudclient.Response{StatusCode: http.StatusOK, Body: []byte(`{"plan":"pro"}`)}}
	useCloudProxy(t, proxy)

	w := httptest.NewRecorder()
	testHandler.PreviewCloudWorkspaceSubscriptionPlanChange(w, withCloudSubscriptionWorkspace(newRequest(http.MethodPost,
		"/api/cloud-subscriptions/plan-changes/preview", map[string]any{"plan": "pro", "accept_period_end": true}), "owner"))
	if w.Code != http.StatusOK || string(proxy.req.Body) != `{"plan":"pro","accept_period_end":true}` {
		t.Fatalf("preview: status=%d upstream=%s", w.Code, proxy.req.Body)
	}

	w = httptest.NewRecorder()
	testHandler.ChangeCloudWorkspaceSubscriptionPlan(w, withCloudSubscriptionWorkspace(newRequest(http.MethodPost,
		"/api/cloud-subscriptions/plan-changes", map[string]any{
			"plan": "pro", "expected_subscription_version": 7, "quoted_at": "2026-11-18T08:00:00Z",
			"accepted_proration_amount": 0, "currency": "usd", "idempotency_key": "key",
			"effective_at": "2026-12-01T00:00:00Z",
		}), "owner"))
	var body map[string]any
	if err := json.Unmarshal(proxy.req.Body, &body); err != nil {
		t.Fatal(err)
	}
	if w.Code != http.StatusOK || body["effective_at"] != "2026-12-01T00:00:00Z" {
		t.Fatalf("change: status=%d upstream=%v", w.Code, body)
	}

	proxy.resp = &cloudclient.Response{StatusCode: http.StatusNoContent}
	w = httptest.NewRecorder()
	testHandler.CancelCloudWorkspaceScheduledPlanChange(w, withCloudSubscriptionWorkspace(newRequest(http.MethodDelete,
		"/api/cloud-subscriptions/plan-changes/scheduled", nil), "admin"))
	if w.Code != http.StatusNoContent || w.Body.Len() != 0 || proxy.req.Method != http.MethodDelete ||
		proxy.req.Path != "/api/v1/subscriptions/"+testWorkspaceID+"/plan-changes/scheduled" {
		t.Fatalf("cancel: status=%d %s %s body=%s", w.Code, proxy.req.Method, proxy.req.Path, w.Body.String())
	}

	proxy.called = false
	w = httptest.NewRecorder()
	testHandler.CancelCloudWorkspaceScheduledPlanChange(w, withCloudSubscriptionWorkspace(newRequest(http.MethodDelete,
		"/api/cloud-subscriptions/plan-changes/scheduled", nil), "member"))
	if w.Code != http.StatusForbidden || proxy.called {
		t.Fatalf("member cancel: status=%d upstream called=%v", w.Code, proxy.called)
	}
}

func TestCloudWorkspacePlanChangeRejectsInvalidRequests(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, true)
	valid := func() map[string]any {
		return map[string]any{
			"plan": "business", "expected_subscription_version": 3, "quoted_at": "2026-11-18T08:00:00Z",
			"accepted_proration_amount": 100, "currency": "usd", "idempotency_key": "key",
		}
	}
	tests := []struct {
		name   string
		role   string
		mutate func(map[string]any)
		header string
	}{
		{name: "member", role: "member", mutate: func(map[string]any) {}},
		{name: "free plan", role: "owner", mutate: func(b map[string]any) { b["plan"] = "free" }},
		{name: "missing version", role: "owner", mutate: func(b map[string]any) { delete(b, "expected_subscription_version") }},
		{name: "missing quote time", role: "owner", mutate: func(b map[string]any) { delete(b, "quoted_at") }},
		{name: "bad currency", role: "owner", mutate: func(b map[string]any) { b["currency"] = "u$d" }},
		{name: "missing key", role: "owner", mutate: func(b map[string]any) { delete(b, "idempotency_key") }},
		{name: "long key", role: "owner", mutate: func(b map[string]any) { delete(b, "idempotency_key") }, header: strings.Repeat("a", 201)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			proxy := &fakeCloudProxy{enabled: true}
			useCloudProxy(t, proxy)
			body := valid()
			tc.mutate(body)
			req := withCloudSubscriptionWorkspace(newRequest(http.MethodPost, "/api/cloud-subscriptions/plan-changes", body), tc.role)
			if tc.header != "" {
				req.Header.Set(idempotencyKeyHeader, tc.header)
			}
			w := httptest.NewRecorder()
			testHandler.ChangeCloudWorkspaceSubscriptionPlan(w, req)
			if w.Code != http.StatusBadRequest && w.Code != http.StatusForbidden {
				t.Fatalf("status=%d body=%s", w.Code, w.Body.String())
			}
			if proxy.called {
				t.Fatal("invalid request reached upstream")
			}
		})
	}
}

func TestCloudWorkspaceSubscriptionWritesRequireManagerRole(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, true)
	proxy := &fakeCloudProxy{enabled: true}
	useCloudProxy(t, proxy)

	req := withCloudSubscriptionWorkspace(
		newRequest(http.MethodPost, "/api/cloud-subscriptions/portal-sessions", nil),
		"member",
	)
	w := httptest.NewRecorder()
	testHandler.CreateCloudWorkspaceSubscriptionPortal(w, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if proxy.called {
		t.Fatal("upstream must not be called for a non-manager member")
	}
}

func TestCloudWorkspaceSubscriptionTrialRequiresManagerAndPassesCloudRefusalThrough(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, true)
	proxy := &fakeCloudProxy{enabled: true}
	useCloudProxy(t, proxy)

	req := withCloudSubscriptionWorkspace(newRequest(http.MethodPost, "/api/cloud-subscriptions/trial", nil), "member")
	w := httptest.NewRecorder()
	testHandler.StartCloudWorkspaceSubscriptionTrial(w, req)
	if w.Code != http.StatusForbidden || proxy.called {
		t.Fatalf("member: status = %d, upstream called = %v", w.Code, proxy.called)
	}

	refusal := `{"error":"this workspace cannot start a trial","code":"trial_unavailable"}`
	proxy.resp = &cloudclient.Response{
		StatusCode: http.StatusConflict,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       []byte(refusal),
	}
	req = withCloudSubscriptionWorkspace(newRequest(http.MethodPost, "/api/cloud-subscriptions/trial", nil), "owner")
	w = httptest.NewRecorder()
	testHandler.StartCloudWorkspaceSubscriptionTrial(w, req)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"trial_unavailable"`) {
		t.Fatalf("refusal: status = %d, body = %s", w.Code, w.Body.String())
	}
	if proxy.req.Method != http.MethodPost || proxy.req.Body != nil || proxy.req.UserID == "" {
		t.Fatalf("upstream request = %+v", proxy.req)
	}
}

// policyRefreshSpy records RefreshPolicy calls, and whether the client had
// already been answered when each one ran.
type policyRefreshSpy struct {
	entitlement.Provider
	w         *httptest.ResponseRecorder
	refreshed []uuid.UUID
	answered  []bool
}

func (s *policyRefreshSpy) RefreshPolicy(_ context.Context, workspaceID uuid.UUID) {
	s.refreshed = append(s.refreshed, workspaceID)
	s.answered = append(s.answered, s.w.Code != http.StatusOK || s.w.Body.Len() > 0)
}

func TestCloudWorkspaceSubscriptionTrialRefreshesPolicyBeforeAnswering(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, true)
	spy := &policyRefreshSpy{Provider: entitlementtest.New()}
	prior := testHandler.Entitlements
	testHandler.Entitlements = spy
	t.Cleanup(func() { testHandler.Entitlements = prior })

	refusal := `{"error":"this workspace cannot start a trial","code":"trial_unavailable"}`
	proxy := &fakeCloudProxy{enabled: true, resp: &cloudclient.Response{
		StatusCode: http.StatusConflict,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       []byte(refusal),
	}}
	useCloudProxy(t, proxy)
	spy.w = httptest.NewRecorder()
	req := withCloudSubscriptionWorkspace(newRequest(http.MethodPost, "/api/cloud-subscriptions/trial", nil), "owner")
	testHandler.StartCloudWorkspaceSubscriptionTrial(spy.w, req)
	if spy.w.Code != http.StatusConflict || len(spy.refreshed) != 0 {
		t.Fatalf("refusal: status = %d, refreshed = %v; a refused trial changes no plan", spy.w.Code, spy.refreshed)
	}

	proxy.resp = &cloudclient.Response{
		StatusCode: http.StatusCreated,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       []byte(`{"trial":{"plan":"business","state":"active"}}`),
	}
	spy.w = httptest.NewRecorder()
	req = withCloudSubscriptionWorkspace(newRequest(http.MethodPost, "/api/cloud-subscriptions/trial?trigger_source=member_limit", nil), "owner")
	testHandler.StartCloudWorkspaceSubscriptionTrial(spy.w, req)
	if spy.w.Code != http.StatusCreated || !strings.Contains(spy.w.Body.String(), `"state":"active"`) {
		t.Fatalf("started: status = %d, body = %s", spy.w.Code, spy.w.Body.String())
	}
	if len(spy.refreshed) != 1 || spy.refreshed[0] != uuid.MustParse(testWorkspaceID) || spy.answered[0] {
		t.Fatalf("refreshed = %v, answered first = %v; want one refresh of the workspace before the answer", spy.refreshed, spy.answered)
	}
	if proxy.req.Path != "/api/v1/subscriptions/"+testWorkspaceID+"/trial" {
		t.Fatalf("upstream path = %q; the trigger source stays in Multica", proxy.req.Path)
	}
}

func TestCloudWorkspacePlanWritesRefreshPolicyBeforeAnswering(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, true)
	for _, tc := range []struct {
		name   string
		path   string
		body   any
		invoke http.HandlerFunc
	}{
		{
			name: "plan change",
			path: "/api/cloud-subscriptions/plan-changes",
			body: map[string]any{
				"plan": "scale", "expected_subscription_version": 3, "quoted_at": "2026-11-18T08:00:00Z",
				"accepted_proration_amount": 100, "currency": "usd", "idempotency_key": "key",
			},
			invoke: testHandler.ChangeCloudWorkspaceSubscriptionPlan,
		},
		{
			name:   "reconcile",
			path:   "/api/cloud-subscriptions/seats/reconcile",
			invoke: testHandler.ReconcileCloudWorkspaceSubscriptionSeats,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spy := &policyRefreshSpy{Provider: entitlementtest.New()}
			prior := testHandler.Entitlements
			testHandler.Entitlements = spy
			t.Cleanup(func() { testHandler.Entitlements = prior })

			proxy := &fakeCloudProxy{enabled: true, resp: &cloudclient.Response{
				StatusCode: http.StatusConflict, Body: []byte(`{"code":"plan_change_in_progress"}`),
			}}
			useCloudProxy(t, proxy)
			spy.w = httptest.NewRecorder()
			tc.invoke(spy.w, withCloudSubscriptionWorkspace(newRequest(http.MethodPost, tc.path, tc.body), "owner"))
			if spy.w.Code != http.StatusConflict || len(spy.refreshed) != 0 {
				t.Fatalf("refusal: status = %d, refreshed = %v; a refused write changes no plan", spy.w.Code, spy.refreshed)
			}

			proxy.resp = &cloudclient.Response{StatusCode: http.StatusOK, Body: []byte(`{"plan":"scale"}`)}
			spy.w = httptest.NewRecorder()
			tc.invoke(spy.w, withCloudSubscriptionWorkspace(newRequest(http.MethodPost, tc.path, tc.body), "owner"))
			if spy.w.Code != http.StatusOK || spy.w.Body.String() != `{"plan":"scale"}` {
				t.Fatalf("accepted: status = %d, body = %s", spy.w.Code, spy.w.Body.String())
			}
			if len(spy.refreshed) != 1 || spy.refreshed[0] != uuid.MustParse(testWorkspaceID) || spy.answered[0] {
				t.Fatalf("refreshed = %v, answered first = %v; want one refresh of the workspace before the answer", spy.refreshed, spy.answered)
			}
		})
	}
}

func TestCloudWorkspaceSubscriptionsRejectMachineActorsAtHandler(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, true)

	for _, actorSource := range []string{"task_token"} {
		t.Run(actorSource, func(t *testing.T) {
			proxy := &fakeCloudProxy{enabled: true}
			useCloudProxy(t, proxy)

			req := withCloudSubscriptionWorkspace(
				newRequest(http.MethodPost, "/api/cloud-subscriptions/portal-sessions", nil),
				"owner",
			)
			req.Header.Set("X-Actor-Source", actorSource)
			req.Header.Set(idempotencyKeyHeader, "portal-request-1")
			w := httptest.NewRecorder()
			testHandler.CreateCloudWorkspaceSubscriptionPortal(w, req)

			if w.Code != http.StatusForbidden {
				t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
			}
			if proxy.called {
				t.Fatal("upstream must not be called for a machine actor")
			}
		})
	}
}

func TestCloudWorkspaceSubscriptionMutationsValidateLocally(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BillingWorkspaceSubscriptions, true)

	cases := []struct {
		name      string
		path      string
		body      any
		header    string
		wantError string
		invoke    func(http.ResponseWriter, *http.Request)
	}{
		{
			name:      "checkout missing idempotency key",
			path:      "/api/cloud-subscriptions/checkout-sessions",
			body:      map[string]any{"plan": "pro", "interval": "month"},
			wantError: "Idempotency-Key or idempotency_key is required",
			invoke:    testHandler.CreateCloudWorkspaceSubscriptionCheckout,
		},
		{
			name:      "checkout invalid interval",
			path:      "/api/cloud-subscriptions/checkout-sessions",
			body:      map[string]any{"plan": "pro", "interval": "weekly", "idempotency_key": "checkout-request-1"},
			wantError: "interval must be month or year",
			invoke:    testHandler.CreateCloudWorkspaceSubscriptionCheckout,
		},
		{
			name:      "checkout missing plan",
			path:      "/api/cloud-subscriptions/checkout-sessions",
			body:      map[string]any{"interval": "month", "idempotency_key": "checkout-request-1"},
			wantError: "plan must be pro, business, or scale",
			invoke:    testHandler.CreateCloudWorkspaceSubscriptionCheckout,
		},
		{
			name:      "checkout cannot buy free",
			path:      "/api/cloud-subscriptions/checkout-sessions",
			body:      map[string]any{"plan": "free", "interval": "month", "idempotency_key": "checkout-request-1"},
			wantError: "plan must be pro, business, or scale",
			invoke:    testHandler.CreateCloudWorkspaceSubscriptionCheckout,
		},
		{
			name:      "plan change preview invalid plan",
			path:      "/api/cloud-subscriptions/plan-changes/preview",
			body:      map[string]any{"plan": "enterprise"},
			wantError: "plan must be pro, business, or scale",
			invoke:    testHandler.PreviewCloudWorkspaceSubscriptionPlanChange,
		},
		{
			name:      "portal missing idempotency key",
			path:      "/api/cloud-subscriptions/portal-sessions",
			wantError: "Idempotency-Key or idempotency_key is required",
			invoke:    testHandler.CreateCloudWorkspaceSubscriptionPortal,
		},
		{
			name:      "portal oversized idempotency key",
			path:      "/api/cloud-subscriptions/portal-sessions",
			header:    strings.Repeat("a", maxCloudSubscriptionIdempotencyKeyLength+1),
			wantError: "idempotency key must be at most 255 bytes",
			invoke:    testHandler.CreateCloudWorkspaceSubscriptionPortal,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			proxy := &fakeCloudProxy{enabled: true}
			useCloudProxy(t, proxy)

			req := withCloudSubscriptionWorkspace(newRequest(http.MethodPost, tc.path, tc.body), "owner")
			if tc.header != "" {
				req.Header.Set(idempotencyKeyHeader, tc.header)
			}
			w := httptest.NewRecorder()
			tc.invoke(w, req)

			if w.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
			}
			if !strings.Contains(w.Body.String(), tc.wantError) {
				t.Fatalf("body = %s, want error containing %q", w.Body.String(), tc.wantError)
			}
			if proxy.called {
				t.Fatal("upstream must not be called for a locally invalid request")
			}
		})
	}
}

// --- Stripe webhook ---

// TestStripeWebhookForwardsRawBodyAndSignature is the critical
// invariant for the webhook proxy: bytes go upstream byte-for-byte,
// and the Stripe-Signature header rides along. Even one stray
// transformation breaks Stripe's HMAC verification on the cloud side
// and leaves topups stuck in `pending` forever.
//
// We deliberately use a body that includes leading whitespace, a
// trailing newline, and unusual key ordering to catch any
// json.Unmarshal/Marshal round-trip the JSON proxy might
// inadvertently apply.
func TestStripeWebhookForwardsRawBodyAndSignature(t *testing.T) {
	rawBody := "  \n{\"id\":\"evt_test\",\"type\":\"checkout.session.completed\"}\n"
	const sig = "t=1700000000,v1=deadbeef0000aaaa"
	const ct = "application/json; charset=utf-8"

	proxy := &fakeCloudProxy{
		enabled: true,
		resp: &cloudclient.Response{
			StatusCode: http.StatusOK,
			Body:       []byte(`{"received":true}`),
		},
	}
	useCloudProxy(t, proxy)

	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/stripe", strings.NewReader(rawBody))
	req.Header.Set("Stripe-Signature", sig)
	req.Header.Set("Content-Type", ct)
	// Deliberately NO X-User-ID — the webhook must work without auth.
	w := httptest.NewRecorder()

	testHandler.HandleCloudBillingStripeWebhook(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if !proxy.called {
		t.Fatal("upstream proxy must be called")
	}
	if proxy.req.Method != http.MethodPost || proxy.req.Path != "/api/v1/webhooks/stripe" {
		t.Fatalf("upstream %s %s", proxy.req.Method, proxy.req.Path)
	}
	if string(proxy.req.Body) != rawBody {
		t.Fatalf("upstream body = %q, want %q (byte-perfect)", proxy.req.Body, rawBody)
	}
	if got := proxy.req.Headers.Get("Stripe-Signature"); got != sig {
		t.Fatalf("upstream Stripe-Signature = %q, want %q", got, sig)
	}
	// Content-Type must arrive verbatim — preserving the
	// `; charset=utf-8` suffix Stripe always sends. The cloud client's
	// default would otherwise strip it to plain `application/json`.
	if got := proxy.req.Headers.Get("Content-Type"); got != ct {
		t.Fatalf("upstream Content-Type = %q, want %q", got, ct)
	}
	if proxy.req.UserID != "" {
		t.Errorf("upstream user_id should be empty for webhook, got %q", proxy.req.UserID)
	}
	if proxy.req.Op != "billing" {
		t.Errorf("upstream op = %q, want billing", proxy.req.Op)
	}
}

// TestStripeWebhookMissingSignatureRejectedLocally pins the early
// 401 we now return when Stripe-Signature is absent. Real Stripe
// deliveries ALWAYS include the header; absence ≡ not from Stripe.
// Rejecting locally saves the upstream RTT (and prevents using us
// as a DoS amplifier against the cloud Billing service).
//
// The contract is documented in HandleCloudBillingStripeWebhook:
// our local 401 is a strict superset of what the upstream would do
// in this case, so Stripe's delivery dashboard sees the same
// outcome it would have if the request had reached cloud.
func TestStripeWebhookMissingSignatureRejectedLocally(t *testing.T) {
	proxy := &fakeCloudProxy{enabled: true}
	useCloudProxy(t, proxy)

	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/stripe",
		strings.NewReader(`{"id":"evt"}`))
	w := httptest.NewRecorder()
	testHandler.HandleCloudBillingStripeWebhook(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if proxy.called {
		t.Fatal("upstream must NOT be called when Stripe-Signature is missing")
	}
}

// TestStripeWebhookForwardsEmptyBody confirms we don't pre-reject an
// empty body — Stripe's webhook tester sometimes sends pings, and the
// upstream is the source of truth for what's an acceptable payload.
// (We do still cap large bodies; that's a separate test.) The
// signature header is set because, post-fix, the absence of it is
// itself a 401 — see TestStripeWebhookMissingSignatureRejectedLocally.
func TestStripeWebhookForwardsEmptyBody(t *testing.T) {
	proxy := &fakeCloudProxy{
		enabled: true,
		resp: &cloudclient.Response{
			StatusCode: http.StatusBadRequest,
			Body:       []byte(`{"error":"empty body"}`),
		},
	}
	useCloudProxy(t, proxy)

	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/stripe", http.NoBody)
	req.Header.Set("Stripe-Signature", "t=1,v1=deadbeef")
	w := httptest.NewRecorder()
	testHandler.HandleCloudBillingStripeWebhook(w, req)

	if !proxy.called {
		t.Fatal("upstream must be called even on empty body")
	}
	if len(proxy.req.Body) != 0 {
		t.Errorf("upstream body = %q, want empty", proxy.req.Body)
	}
}

// TestStripeWebhookRejectsLargeBody pins the body cap. Stripe's
// real payloads are well under 1 MiB; an attacker (or a misconfigured
// sender) flooding us with multi-MB bodies must be cut off before we
// buffer the whole thing in memory, and before we spend a Cloud
// upstream round-trip on a doomed verification.
func TestStripeWebhookRejectsLargeBody(t *testing.T) {
	proxy := &fakeCloudProxy{enabled: true}
	useCloudProxy(t, proxy)

	body := bytes.NewReader(bytes.Repeat([]byte("a"), maxStripeWebhookBodySize+1))
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/stripe", body)
	req.Header.Set("Stripe-Signature", "t=1,v1=deadbeef")
	w := httptest.NewRecorder()
	testHandler.HandleCloudBillingStripeWebhook(w, req)

	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if proxy.called {
		t.Fatal("upstream must not be called for oversized webhook body")
	}
}

// TestStripeWebhookDisabledReturnsForbidden mirrors the
// cloud proxy disabled test but for the webhook path. Self-hosted
// deployments without a cloud URL must return a non-retryable 403, not crash.
func TestStripeWebhookDisabledReturnsForbidden(t *testing.T) {
	useCloudProxy(t, &fakeCloudProxy{enabled: false})

	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/stripe",
		strings.NewReader(`{"id":"evt"}`))
	req.Header.Set("Stripe-Signature", "t=1,v1=deadbeef")
	w := httptest.NewRecorder()
	testHandler.HandleCloudBillingStripeWebhook(w, req)

	if w.Code != http.StatusForbidden {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
}

// useStripeWebhookLimiters installs fresh per-test limiters so budgets
// don't leak between tests sharing testHandler.
func useStripeWebhookLimiters(t *testing.T, badCredential, absolute int) {
	t.Helper()
	prevIP := testHandler.WebhookIPRateLimiter
	prevAbs := testHandler.WebhookAbsoluteIPRateLimiter
	testHandler.WebhookIPRateLimiter = NewMemoryWebhookIPRateLimiter(WebhookRateLimit{Limit: badCredential, Window: time.Minute})
	testHandler.WebhookAbsoluteIPRateLimiter = NewMemoryWebhookAbsoluteIPRateLimiter(WebhookRateLimit{Limit: absolute, Window: time.Minute})
	t.Cleanup(func() {
		testHandler.WebhookIPRateLimiter = prevIP
		testHandler.WebhookAbsoluteIPRateLimiter = prevAbs
	})
}

func postStripeWebhook(sig string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/webhooks/stripe",
		strings.NewReader(`{"id":"evt"}`))
	if sig != "" {
		req.Header.Set("Stripe-Signature", sig)
	}
	req.RemoteAddr = "203.0.113.7:1234"
	w := httptest.NewRecorder()
	testHandler.HandleCloudBillingStripeWebhook(w, req)
	return w
}

// TestStripeWebhookValidDeliveriesSkipBadCredentialLimit pins that real
// Stripe deliveries never consume the low per-IP budget. Without
// MULTICA_TRUSTED_PROXIES every delivery shares the load balancer's IP,
// so charging valid deliveries would 429 real payments after a few
// checkouts a minute.
func TestStripeWebhookValidDeliveriesSkipBadCredentialLimit(t *testing.T) {
	proxy := &fakeCloudProxy{
		enabled: true,
		resp:    &cloudclient.Response{StatusCode: http.StatusOK, Body: []byte(`{"received":true}`)},
	}
	useCloudProxy(t, proxy)
	useStripeWebhookLimiters(t, 2, 1000)

	for i := 0; i < 10; i++ {
		if w := postStripeWebhook("t=1,v1=deadbeef"); w.Code != http.StatusOK {
			t.Fatalf("delivery %d: status = %d, body = %s", i, w.Code, w.Body.String())
		}
	}
}

// TestStripeWebhookBadSignaturesTripRateLimit pins the bad-credential
// fast path: missing signatures and upstream 401s are charged to the
// per-IP limiter, and once it is exhausted the handler 429s BEFORE
// consulting upstream — even for a request that carries a signature.
func TestStripeWebhookBadSignaturesTripRateLimit(t *testing.T) {
	proxy := &fakeCloudProxy{
		enabled: true,
		resp:    &cloudclient.Response{StatusCode: http.StatusUnauthorized, Body: []byte(`{"error":"invalid stripe signature"}`)},
	}
	useCloudProxy(t, proxy)
	useStripeWebhookLimiters(t, 2, 1000)

	if w := postStripeWebhook(""); w.Code != http.StatusUnauthorized {
		t.Fatalf("missing signature: status = %d, body = %s", w.Code, w.Body.String())
	}
	if w := postStripeWebhook("t=1,v1=bad"); w.Code != http.StatusUnauthorized {
		t.Fatalf("bad signature: status = %d, body = %s", w.Code, w.Body.String())
	}

	proxy.called = false
	w := postStripeWebhook("t=1,v1=bad")
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if w.Header().Get("Retry-After") == "" {
		t.Error("429 must carry Retry-After")
	}
	if proxy.called {
		t.Fatal("upstream must not be called when rate limited")
	}
}

// TestStripeWebhookAbsoluteCeiling pins the emergency ceiling that every
// request consumes, valid or not.
func TestStripeWebhookAbsoluteCeiling(t *testing.T) {
	proxy := &fakeCloudProxy{
		enabled: true,
		resp:    &cloudclient.Response{StatusCode: http.StatusOK, Body: []byte(`{"received":true}`)},
	}
	useCloudProxy(t, proxy)
	useStripeWebhookLimiters(t, 1000, 1)

	if w := postStripeWebhook("t=1,v1=deadbeef"); w.Code != http.StatusOK {
		t.Fatalf("first delivery: status = %d, body = %s", w.Code, w.Body.String())
	}
	proxy.called = false
	if w := postStripeWebhook("t=1,v1=deadbeef"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, body = %s", w.Code, w.Body.String())
	}
	if proxy.called {
		t.Fatal("upstream must not be called when rate limited")
	}
}
