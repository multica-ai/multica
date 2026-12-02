package entitlement

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestGuestCountGateIsAPeriodlessCeiling(t *testing.T) {
	for _, action := range []Action{ActionOff, ActionObserve, ActionEnforce} {
		t.Run(string(action), func(t *testing.T) {
			server := httptest.NewServer(policyHandler(func(p *wirePolicy) {
				p.Gates[string(GateGuestCount)] = membersGate(action, 10)
			}))
			defer server.Close()
			client := newTestClient(t, server.URL, nil)

			decision := client.Gate(context.Background(), uuid.New(), GateGuestCount)
			if decision.Gate.Action != action || decision.Reason != ReasonRefreshed {
				t.Fatalf("decision = %+v", decision)
			}
			if action == ActionOff {
				return
			}
			if decision.Gate.Limit == nil || *decision.Gate.Limit != 10 || decision.Gate.PeriodStart != nil {
				t.Fatalf("gate = %+v, want limit 10 without a period", decision.Gate)
			}
		})
	}
}

// Cloud and Multica deploy independently. A Cloud that does not send
// guest_count yet, or sends it malformed, leaves the gate off without
// touching the autopilot quota or the guests feature in the same policy.
func TestGuestCountGateFailsOpenAlone(t *testing.T) {
	limit, negative := 10, -1
	start := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		name   string
		mutate func(*wirePolicy)
		reason Reason
	}{
		{"missing", func(*wirePolicy) {}, ReasonGateMissing},
		{"unknown action", func(p *wirePolicy) {
			p.Gates[string(GateGuestCount)] = wireGate{Action: "block"}
		}, ReasonGateInvalid},
		{"enforce without limit", func(p *wirePolicy) {
			p.Gates[string(GateGuestCount)] = wireGate{Action: string(ActionEnforce)}
		}, ReasonGateInvalid},
		{"negative limit", func(p *wirePolicy) {
			p.Gates[string(GateGuestCount)] = wireGate{Action: string(ActionEnforce), Limit: &negative}
		}, ReasonGateInvalid},
		{"partial period", func(p *wirePolicy) {
			p.Gates[string(GateGuestCount)] = wireGate{Action: string(ActionEnforce), Limit: &limit, PeriodStart: &start}
		}, ReasonGateInvalid},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(policyHandler(func(p *wirePolicy) {
				p.Features = []byte(`{"guests": {"action": "enforce"}}`)
				tt.mutate(p)
			}))
			defer server.Close()
			client := newTestClient(t, server.URL, nil)
			workspaceID := uuid.New()

			guests := client.Gate(context.Background(), workspaceID, GateGuestCount)
			if guests.Gate.Action != ActionOff || guests.Reason != tt.reason {
				t.Fatalf("guest_count = %+v, want off/%s", guests, tt.reason)
			}
			if autopilot := client.Gate(context.Background(), workspaceID, GateAutopilotRuns); autopilot.Gate.Action != ActionEnforce {
				t.Fatalf("autopilot = %+v, want the enforced quota from the same policy", autopilot)
			}
			if feature := client.Feature(context.Background(), workspaceID, FeatureGuests); feature.Action != ActionEnforce {
				t.Fatalf("guests feature = %+v, want enforce from the same policy", feature)
			}
		})
	}
}
