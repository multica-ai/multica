package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/analytics"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/middleware"
)

type spyAnalyticsClient struct {
	events []analytics.Event
}

func (s *spyAnalyticsClient) Capture(e analytics.Event) {
	s.events = append(s.events, e)
}

func (s *spyAnalyticsClient) Close() {}

func TestCloudBillingAnalyticsHandlers(t *testing.T) {
	spy := &spyAnalyticsClient{}
	m := obsmetrics.NewBusinessMetrics()
	h := &Handler{Analytics: spy, Metrics: m}

	wsID := uuid.NewString()
	userID := uuid.NewString()

	t.Run("manual trial started", func(t *testing.T) {
		spy.events = nil
		req := httptest.NewRequest(http.MethodPost, "/api/cloud-subscriptions/trial", nil)
		req = req.WithContext(middleware.SetClientMetadata(req.Context(), "desktop", "1.0.0", "darwin"))
		req.Header.Set("X-Billing-Trigger-Source", "launch_offer")
		h.recordManualTrialStarted(req.Context(), req, wsID, userID, []byte(`{"human_members":3,"trial":{"plan":"business","state":"active","started_at":"2026-12-11T10:00:00Z"}}`))

		if len(spy.events) != 1 {
			t.Fatalf("got %d events, want 1", len(spy.events))
		}
		ev := spy.events[0]
		if ev.Name != analytics.EventTrialStarted ||
			ev.Properties["trial_source"] != "existing_workspace" ||
			ev.Properties["client_type"] != "desktop" ||
			ev.Properties["trigger_source"] != "launch_offer" ||
			ev.Properties["human_member_bucket"] != "2-4" {
			t.Fatalf("unexpected event: %+v", ev)
		}
	})

	t.Run("manual trial started names its paywall in the query", func(t *testing.T) {
		spy.events = nil
		req := httptest.NewRequest(http.MethodPost, "/api/cloud-subscriptions/trial?trigger_source=storage_limit", nil)
		h.recordManualTrialStarted(req.Context(), req, wsID, userID, []byte(`{"human_members":1,"trial":{"plan":"business","state":"active"}}`))
		if len(spy.events) != 1 || spy.events[0].Properties["trigger_source"] != "storage_limit" {
			t.Fatalf("events = %+v; want trigger_source storage_limit", spy.events)
		}

		spy.events = nil
		req = httptest.NewRequest(http.MethodPost, "/api/cloud-subscriptions/trial?trigger_source=not_a_surface", nil)
		h.recordManualTrialStarted(req.Context(), req, wsID, userID, []byte(`{"human_members":1}`))
		if len(spy.events) != 1 || spy.events[0].Properties["trigger_source"] != "billing_tab" {
			t.Fatalf("events = %+v; an unknown source falls back to billing_tab", spy.events)
		}
	})

	t.Run("auto trial started deduplicates per workspace", func(t *testing.T) {
		spy.events = nil
		autoWS := uuid.NewString()
		req := httptest.NewRequest(http.MethodGet, "/api/cloud-subscriptions/summary", nil)
		req = req.WithContext(middleware.SetClientMetadata(req.Context(), "web", "1.0.0", "darwin"))
		started := time.Now().UTC().Format(time.RFC3339)
		body := []byte(`{"human_members":1,"trial":{"plan":"business","state":"active","started_at":"` + started + `"}}`)

		h.maybeRecordAutoTrialStarted(req.Context(), req, autoWS, userID, body)
		h.maybeRecordAutoTrialStarted(req.Context(), req, autoWS, userID, body)
		if len(spy.events) != 1 {
			t.Fatalf("got %d events, want 1 deduplicated event", len(spy.events))
		}
		if spy.events[0].Properties["trial_source"] != "new_workspace" || spy.events[0].Properties["human_member_bucket"] != "1" {
			t.Fatalf("unexpected auto trial event: %+v", spy.events[0])
		}
	})

	t.Run("subscription and add-on checkout started", func(t *testing.T) {
		spy.events = nil
		req := httptest.NewRequest(http.MethodPost, "/api/cloud-subscriptions/checkout-sessions", nil)
		req = req.WithContext(middleware.SetClientMetadata(req.Context(), "web", "1.0.0", "darwin"))

		h.recordSubscriptionCheckoutStarted(req.Context(), req, wsID, userID, cloudSubscriptionCheckoutRequest{
			Plan: "business", Interval: "year", AdditionalSeats: 1, TriggerSource: "not_allowed_value",
		})
		h.recordAutopilotAddonCheckoutStarted(req.Context(), req, wsID, userID, cloudSubscriptionAutopilotAddonCheckoutRequest{
			Packs: 2, ExpectedUnitAmount: 1000, Currency: "usd",
		})

		if len(spy.events) != 2 {
			t.Fatalf("got %d events, want 2", len(spy.events))
		}
		sub := spy.events[0]
		if sub.Name != analytics.EventCheckoutStarted || sub.Properties["checkout_kind"] != "subscription" ||
			sub.Properties["plan"] != "business" || sub.Properties["interval"] != "year" ||
			sub.Properties["trigger_source"] != "upgrade_invite" {
			t.Fatalf("unexpected subscription checkout_started: %+v", sub)
		}
		addon := spy.events[1]
		if addon.Name != analytics.EventCheckoutStarted || addon.Properties["checkout_kind"] != "autopilot_addon" ||
			addon.Properties["addon"] != "autopilot_runs" || addon.Properties["packs"] != 2 ||
			addon.Properties["trigger_source"] != "autopilot_addon" {
			t.Fatalf("unexpected addon checkout_started: %+v", addon)
		}
	})

	t.Run("stripe webhook checkout completed filters and extracts metadata", func(t *testing.T) {
		spy.events = nil
		ctx := context.Background()

		// Unattributed wallet top-up -> ignored
		h.recordStripeCheckoutCompleted(ctx, []byte(`{"id":"evt_topup","type":"checkout.session.completed","data":{"object":{"mode":"payment","metadata":{"order_id":"ord_1"}}}}`))
		// Non-checkout event -> ignored
		h.recordStripeCheckoutCompleted(ctx, []byte(`{"id":"evt_inv","type":"invoice.paid","data":{"object":{"mode":"subscription","metadata":{"workspace_id":"`+wsID+`"}}}}`))
		// Subscription checkout -> emitted
		h.recordStripeCheckoutCompleted(ctx, []byte(`{"id":"evt_sub_1","type":"checkout.session.completed","data":{"object":{"mode":"subscription","amount_total":20160,"currency":"usd","payment_status":"paid","metadata":{"workspace_id":"`+wsID+`","payer_user_id":"`+userID+`","plan":"business","interval":"year","seats":"2"}}}}`))
		// Autopilot add-on checkout -> emitted
		h.recordStripeCheckoutCompleted(ctx, []byte(`{"id":"evt_addon_1","type":"checkout.session.completed","data":{"object":{"mode":"payment","amount_total":2000,"currency":"usd","payment_status":"paid","metadata":{"kind":"autopilot_addon","workspace_id":"`+wsID+`","payer_user_id":"`+userID+`","packs":"2","runs":"2000"}}}}`))

		if len(spy.events) != 2 {
			t.Fatalf("got %d events, want 2: %+v", len(spy.events), spy.events)
		}
		if spy.events[0].Name != analytics.EventCheckoutCompleted ||
			spy.events[0].Properties["checkout_kind"] != "subscription" ||
			spy.events[0].Properties["$insert_id"] != "stripe:evt_sub_1" ||
			spy.events[0].Properties["plan"] != "business" ||
			spy.events[0].Properties["seats"] != 2 ||
			spy.events[0].Properties["amount_total"] != int64(20160) {
			t.Fatalf("unexpected subscription checkout_completed: %+v", spy.events[0])
		}
		if spy.events[1].Name != analytics.EventCheckoutCompleted ||
			spy.events[1].Properties["checkout_kind"] != "autopilot_addon" ||
			spy.events[1].Properties["$insert_id"] != "stripe:evt_addon_1" ||
			spy.events[1].Properties["packs"] != 2 ||
			spy.events[1].Properties["runs"] != 2000 {
			t.Fatalf("unexpected addon checkout_completed: %+v", spy.events[1])
		}
	})
}
