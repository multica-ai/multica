package analytics

import "testing"

func TestRuntimeReadyOmitsUnmeasuredDuration(t *testing.T) {
	ev := RuntimeReady("user-1", "workspace-1", "runtime-1", "daemon-1", "codex", 0)
	if _, ok := ev.Properties["ready_duration_ms"]; ok {
		t.Fatalf("ready_duration_ms should be omitted until it is measured")
	}

	ev = RuntimeReady("user-1", "workspace-1", "runtime-1", "daemon-1", "codex", 123)
	if got := ev.Properties["ready_duration_ms"]; got != int64(123) {
		t.Fatalf("ready_duration_ms = %v, want 123", got)
	}
}

func TestFailedEventsUseWillRetry(t *testing.T) {
	runEv := AutopilotRunFailed("user-1", "workspace-1", "autopilot-1", "run-1", "manual", AutopilotAssignee{AgentID: "agent-1", AssigneeType: "agent"}, "manual", "task failed", "task_error", false, 10)
	if got := runEv.Properties["will_retry"]; got != false {
		t.Fatalf("autopilot will_retry = %v, want false", got)
	}
	if _, ok := runEv.Properties["recoverable"]; ok {
		t.Fatalf("autopilot failure should not emit recoverable")
	}
}

func TestOnboardingSourceSubmittedSetOnlyWhenAnswered(t *testing.T) {
	answered := OnboardingSourceSubmitted("u1", []string{"search"}, false, false)
	if answered.Properties["source_skipped"] != false {
		t.Fatalf("answered: source_skipped = %v, want false", answered.Properties["source_skipped"])
	}
	if answered.Set == nil || answered.Set["source"] == nil {
		t.Fatalf("answered: expected $set source, got %v", answered.Set)
	}

	declined := OnboardingSourceSubmitted("u1", nil, true, false)
	if declined.Properties["source_skipped"] != true {
		t.Fatalf("declined: source_skipped = %v, want true", declined.Properties["source_skipped"])
	}
	if declined.Set != nil {
		t.Fatalf("declined: a skip has nothing to mirror — expected nil Set, got %v", declined.Set)
	}
	// nil slice must normalize to [] so property types stay stable.
	// (Key is acquisition_source — plain "source" is the event-source
	// dimension stamped by core properties.)
	if src, ok := declined.Properties["acquisition_source"].([]string); !ok || src == nil {
		t.Fatalf("declined: acquisition_source property = %#v, want empty []string", declined.Properties["acquisition_source"])
	}
}

func TestCommercializationEventsShapeAndPostHogEligibility(t *testing.T) {
	for _, tc := range []struct {
		count int
		want  string
	}{
		{0, ""},
		{1, "1"},
		{2, "2-4"},
		{4, "2-4"},
		{5, "5+"},
		{12, "5+"},
	} {
		if got := HumanMemberBucket(tc.count); got != tc.want {
			t.Fatalf("HumanMemberBucket(%d) = %q, want %q", tc.count, got, tc.want)
		}
	}

	for _, name := range []string{EventSignup, EventTrialStarted, EventCheckoutStarted, EventCheckoutCompleted} {
		if IsMetricsOnly(name) {
			t.Fatalf("%s must ship to PostHog, not be metrics-only", name)
		}
	}

	signup := Signup("user-42", "alice@example.com", `{"utm_source":"github"}`)
	if signup.Name != EventSignup || signup.DistinctID != "user-42" || signup.Properties["$insert_id"] != "signup:user-42" {
		t.Fatalf("unexpected signup event: %+v", signup)
	}

	trial := TrialStarted("user-1", "ws-1", "business", "existing_workspace", "web", "launch_offer", 3)
	if trial.Name != EventTrialStarted || trial.DistinctID != "user-1" || trial.WorkspaceID != "ws-1" ||
		trial.Properties["plan"] != "business" || trial.Properties["trial_source"] != "existing_workspace" ||
		trial.Properties["human_member_bucket"] != "2-4" || trial.Properties["$insert_id"] != "trial_started:ws-1" {
		t.Fatalf("unexpected trial_started event: %+v", trial)
	}

	started := CheckoutStarted("user-1", "ws-1", "subscription", "pro", "year", "", "desktop", "member_limit", 5, 0, 1)
	if started.Name != EventCheckoutStarted || started.Properties["plan"] != "pro" ||
		started.Properties["interval"] != "year" || started.Properties["additional_seats"] != 1 ||
		started.Properties["human_member_bucket"] != "5+" || started.Properties["client_type"] != "desktop" ||
		started.Properties["trigger_source"] != "member_limit" {
		t.Fatalf("unexpected checkout_started event: %+v", started)
	}

	completed := CheckoutCompleted("", "ws-1", "evt_123", "autopilot_addon", "", "", "autopilot_runs", "USD", "paid", 1, 0, 2, 2000, 2000)
	if completed.Name != EventCheckoutCompleted || completed.DistinctID != "workspace:ws-1" ||
		completed.Properties["$insert_id"] != "stripe:evt_123" || completed.Properties["addon"] != "autopilot_runs" ||
		completed.Properties["currency"] != "usd" || completed.Properties["human_member_bucket"] != "1" ||
		completed.Properties["packs"] != 2 || completed.Properties["runs"] != 2000 {
		t.Fatalf("unexpected checkout_completed event: %+v", completed)
	}
}
