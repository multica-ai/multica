package entitlement

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestAPIRequestsGateIsAPeriodlessRate(t *testing.T) {
	for _, action := range []Action{ActionOff, ActionObserve, ActionEnforce} {
		t.Run(string(action), func(t *testing.T) {
			server := httptest.NewServer(policyHandler(func(p *wirePolicy) {
				p.Gates[string(GateAPIRequests)] = membersGate(action, 5000)
			}))
			defer server.Close()
			client := newTestClient(t, server.URL, nil)

			decision := client.Gate(context.Background(), uuid.New(), GateAPIRequests)
			if decision.Gate.Action != action || decision.Reason != ReasonRefreshed {
				t.Fatalf("decision = %+v", decision)
			}
			if action == ActionOff {
				return
			}
			if decision.Gate.Limit == nil || *decision.Gate.Limit != 5000 || decision.Gate.PeriodStart != nil {
				t.Fatalf("gate = %+v, want limit 5000 without a period", decision.Gate)
			}
		})
	}
}

// A Cloud that does not send api_requests yet, or sends it malformed, leaves
// the gate off without touching the rest of the policy.
func TestAPIRequestsGateFailsOpenAlone(t *testing.T) {
	zero, limit := 0, 2500
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	end := start.AddDate(0, 1, 0)
	for _, tt := range []struct {
		name   string
		mutate func(*wirePolicy)
		reason Reason
	}{
		{"missing", func(*wirePolicy) {}, ReasonGateMissing},
		{"zero limit", func(p *wirePolicy) {
			p.Gates[string(GateAPIRequests)] = wireGate{Action: string(ActionEnforce), Limit: &zero}
		}, ReasonGateInvalid},
		{"with a period", func(p *wirePolicy) {
			p.Gates[string(GateAPIRequests)] = wireGate{
				Action: string(ActionEnforce), Limit: &limit,
				PeriodStart: &start, PeriodEnd: &end, ResetAt: &end,
			}
		}, ReasonGateInvalid},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(policyHandler(tt.mutate))
			defer server.Close()
			client := newTestClient(t, server.URL, nil)
			workspaceID := uuid.New()

			gate := client.Gate(context.Background(), workspaceID, GateAPIRequests)
			if gate.Gate.Action != ActionOff || gate.Reason != tt.reason {
				t.Fatalf("api_requests = %+v, want off/%s", gate, tt.reason)
			}
			if autopilot := client.Gate(context.Background(), workspaceID, GateAutopilotRuns); autopilot.Gate.Action != ActionEnforce {
				t.Fatalf("autopilot = %+v, want the enforced quota from the same policy", autopilot)
			}
		})
	}
}
