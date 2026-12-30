package metrics

import (
	"math"
	"strconv"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

func TestBusinessMetricsLifecycleCountersAndGauge(t *testing.T) {
	m := NewBusinessMetrics()

	m.RecordTaskEnqueued("issue", "local")
	for i := 0; i < 100; i++ {
		m.RecordTaskDispatched("task-"+strconv.Itoa(i), "issue", "local", 2.5, 0.5)
	}
	m.RecordTaskStarted("issue", "local", "codex")
	m.RecordTaskTerminal("task-0", "issue", "local", "completed", 10, 20, 1)

	if got := testutil.ToFloat64(m.taskEnqueued.WithLabelValues("issue", "local")); got != 1 {
		t.Fatalf("enqueued counter = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.taskDispatched.WithLabelValues("issue", "local")); got != 100 {
		t.Fatalf("dispatched counter = %v, want 100", got)
	}
	if got := testutil.ToFloat64(m.taskStarted.WithLabelValues("issue", "local", "codex")); got != 1 {
		t.Fatalf("started counter = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.taskTerminal.WithLabelValues("issue", "local", "completed")); got != 1 {
		t.Fatalf("terminal counter = %v, want 1", got)
	}
	if got := testutil.CollectAndCount(m.taskInProgress); got != 1 {
		t.Fatalf("in_progress series count = %d, want 1 despite 100 task ids", got)
	}
	if got := testutil.ToFloat64(m.taskInProgress.WithLabelValues("issue", "local")); got != 99 {
		t.Fatalf("in_progress gauge = %v, want 99", got)
	}
	if got := testutil.CollectAndCount(m.taskQueueWait); got != 1 {
		t.Fatalf("queue wait series count = %d, want 1", got)
	}
	if got := testutil.CollectAndCount(m.taskClaimableWait); got != 1 {
		t.Fatalf("claimable wait series count = %d, want 1", got)
	}
	if got := testutil.CollectAndCount(m.taskRunSeconds); got != 1 {
		t.Fatalf("run seconds series count = %d, want 1", got)
	}
	if got := testutil.CollectAndCount(m.taskTotalSeconds); got != 1 {
		t.Fatalf("total seconds series count = %d, want 1", got)
	}
}

func TestBusinessMetricsFailureReasonUsesCanonicalClassifier(t *testing.T) {
	m := NewBusinessMetrics()

	rawError := `API Error: 429 {"error":"overloaded"}`
	m.RecordTaskFailed("issue", "local", rawError)

	wantReason := taskfailure.ReasonAgentProviderCapacityOrRateLimit.String()
	if got := testutil.ToFloat64(m.taskFailed.WithLabelValues("issue", "local", wantReason)); got != 1 {
		t.Fatalf("classified failure counter = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.taskFailed.WithLabelValues("issue", "local", taskfailure.ReasonAgentUnknown.String())); got != 0 {
		t.Fatalf("unknown failure counter = %v, want 0", got)
	}
}

func TestBusinessMetricsChatClaimResumeObservations(t *testing.T) {
	m := NewBusinessMetrics()

	m.RecordChatClaimSessionFallbackNeeded()
	m.RecordChatClaimSessionFallbackHit()
	m.RecordChatClaimSessionFallbackMiss()
	m.RecordChatClaimSessionFallbackError()
	m.ObserveChatClaimLastSessionQuery(0.01)
	m.ObserveChatClaimRolloutMissingQuery(0.02)

	if got := testutil.ToFloat64(m.chatClaimSessionFallbackNeeded); got != 1 {
		t.Errorf("chat claim fallback needed = %v, want 1", got)
	}
	for _, result := range []string{"hit", "miss", "error"} {
		if got := testutil.ToFloat64(m.chatClaimSessionFallbackResult.WithLabelValues(result)); got != 1 {
			t.Errorf("chat claim fallback %s = %v, want 1", result, got)
		}
	}
	if got := testutil.CollectAndCount(m.chatClaimResumeQueryDuration); got != 2 {
		t.Fatalf("chat claim resume query series = %d, want 2", got)
	}
}

func TestBusinessMetricsLLMPricingAndUnpricedTokens(t *testing.T) {
	m := NewBusinessMetrics()

	m.RecordLLMUsage("chat", "cloud", "codex", "gpt-5.4", 1_000_000, 2_000_000, 3_000_000, 4_000_000, 0)

	if got := testutil.ToFloat64(m.llmTokens.WithLabelValues("openai", "gpt-5.4", "input", "cloud", "chat")); got != 1_000_000 {
		t.Fatalf("priced input tokens = %v, want 1000000", got)
	}
	if got := testutil.ToFloat64(m.llmTokens.WithLabelValues("openai", "gpt-5.4", "output", "cloud", "chat")); got != 2_000_000 {
		t.Fatalf("priced output tokens = %v, want 2000000", got)
	}
	if got := testutil.ToFloat64(m.llmCostUSD.WithLabelValues("openai", "gpt-5.4", "input", "cloud", "chat")); got != 2.5 {
		t.Fatalf("priced input cost = %v, want 2.5", got)
	}
	if got := testutil.ToFloat64(m.llmCostUSD.WithLabelValues("openai", "gpt-5.4", "output", "cloud", "chat")); got != 30 {
		t.Fatalf("priced output cost = %v, want 30", got)
	}
	if got := testutil.ToFloat64(m.llmRequests.WithLabelValues("openai", "gpt-5.4", "cloud")); got != 1 {
		t.Fatalf("priced request counter = %v, want 1", got)
	}

	m.RecordLLMUsage("issue", "local", "custom-provider", "Free Model!!", 7, 0, 0, 0, 0)
	if got := testutil.ToFloat64(m.llmUnpricedTokens.WithLabelValues("other", "free_model_", "input")); got != 7 {
		t.Fatalf("unpriced input tokens = %v, want 7", got)
	}
	if got := testutil.ToFloat64(m.llmRequests.WithLabelValues("other", "unknown", "local")); got != 1 {
		t.Fatalf("unpriced request counter = %v, want 1", got)
	}
}

func TestBusinessMetricsLLMPricingCursorFastVariant(t *testing.T) {
	m := NewBusinessMetrics()

	m.RecordLLMUsage("issue", "local", "cursor", "claude-opus-4-7-thinking-high-fast", 1_000_000, 1_000_000, 0, 0, 0)

	if got := testutil.ToFloat64(m.llmCostUSD.WithLabelValues("cursor", "claude-opus-4-7-fast", "input", "local", "issue")); got != 30 {
		t.Fatalf("cursor fast input cost = %v, want 30", got)
	}
	if got := testutil.ToFloat64(m.llmCostUSD.WithLabelValues("cursor", "claude-opus-4-7-fast", "output", "local", "issue")); got != 150 {
		t.Fatalf("cursor fast output cost = %v, want 150", got)
	}
	if got := testutil.ToFloat64(m.llmRequests.WithLabelValues("cursor", "claude-opus-4-7-fast", "local")); got != 1 {
		t.Fatalf("cursor fast request counter = %v, want 1", got)
	}
}

func TestBusinessMetricsRegistryExposesAllFamilies(t *testing.T) {
	registry := prometheus.NewRegistry()
	m := NewBusinessMetrics()
	registry.MustRegister(m.Collectors()...)

	m.RecordTaskEnqueued("issue", "local")
	m.RecordTaskDispatched("task-1", "issue", "local", 1, 0.25)
	m.RecordTaskStarted("issue", "local", "codex")
	m.RecordTaskTerminal("task-1", "issue", "local", "completed", 2, 3, 1)
	m.RecordTaskFailed("issue", "local", taskfailure.ReasonTimeout.String())
	m.RecordTaskQueuedExpired("issue", "local")
	m.RecordTaskLeaseExpired("issue")
	m.RecordChatClaimSessionFallbackNeeded()
	m.RecordChatClaimSessionFallbackHit()
	m.ObserveChatClaimLastSessionQuery(0.01)
	m.ObserveChatClaimRolloutMissingQuery(0.01)
	m.RecordIssueMetadataMutation("set", "changed", 10*time.Millisecond)
	m.RecordTaskMessageBatch("v0.16.0", 150, 1)
	m.RecordTranscriptRead("web", time.Time{})
	m.RecordLateTaskMessageBatch(time.Minute)
	m.RecordDaemonHTTPHeartbeat("ws_disconnected", 4)
	m.RecordLLMUsage("issue", "local", "codex", "gpt-5.4", 1, 1, 1, 1, 0)
	m.RecordLLMUsage("issue", "local", "custom-provider", "custom-model", 1, 0, 0, 0, 0)

	// PR3 funnel / community / commercial events. Drive every counter
	// with one synthetic value so the gather loop below sees the family.
	exerciseEvent(m, analytics.EventSignup, map[string]any{"signup_source": "test"})
	exerciseEvent(m, analytics.EventWorkspaceCreated, map[string]any{"source": "manual"})
	exerciseEvent(m, analytics.EventTeamInviteSent, nil)
	exerciseEvent(m, analytics.EventTeamInviteAccepted, nil)
	exerciseEvent(m, analytics.EventOnboardingStarted, map[string]any{"platform": "web"})
	exerciseEvent(m, analytics.EventOnboardingQuestionnaireSubmit, nil)
	exerciseEvent(m, analytics.EventOnboardingSourceSubmit, nil)
	exerciseEvent(m, analytics.EventOnboardingCompleted, map[string]any{"completion_path": "full"})
	exerciseEvent(m, analytics.EventCloudWaitlistJoined, nil)
	exerciseEvent(m, analytics.EventIssueCreated, map[string]any{"source": "manual", "platform": "web"})
	exerciseEvent(m, analytics.EventChatMessageSent, map[string]any{"platform": "web"})
	exerciseEvent(m, analytics.EventAgentCreated, map[string]any{"runtime_mode": "local", "source": "manual"})
	exerciseEvent(m, analytics.EventSquadCreated, nil)
	exerciseEvent(m, analytics.EventAutopilotCreated, map[string]any{"cadence": "manual"})
	exerciseEvent(m, analytics.EventIssueExecuted, map[string]any{"source": "manual"})
	exerciseEvent(m, analytics.EventRuntimeRegistered, map[string]any{"runtime_mode": "local", "provider": "claude"})
	exerciseEvent(m, analytics.EventRuntimeReady, map[string]any{"runtime_mode": "local", "provider": "claude", "ready_duration_ms": int64(1000)})
	exerciseEvent(m, analytics.EventRuntimeFailed, map[string]any{"runtime_mode": "local", "provider": "claude", "failure_reason": "timeout", "recoverable": true})
	exerciseEvent(m, analytics.EventRuntimeOffline, map[string]any{"runtime_mode": "local", "provider": "claude"})
	exerciseEvent(m, analytics.EventAutopilotRunStarted, map[string]any{"cadence": "manual", "trigger_kind": "manual"})
	exerciseEvent(m, analytics.EventAutopilotRunCompleted, map[string]any{"cadence": "manual", "trigger_kind": "manual"})
	exerciseEvent(m, analytics.EventAutopilotRunFailed, map[string]any{"cadence": "manual", "trigger_kind": "manual"})
	exerciseEvent(m, analytics.EventFeedbackSubmitted, map[string]any{"kind": "general", "platform": "web"})
	exerciseEvent(m, analytics.EventContactSalesSubmitted, map[string]any{"form_source": "page"})
	exerciseEvent(m, analytics.EventTrialStarted, map[string]any{"trial_source": "new_workspace"})
	exerciseEvent(m, analytics.EventCheckoutStarted, map[string]any{"checkout_kind": "subscription", "plan": "pro", "interval": "year"})
	exerciseEvent(m, analytics.EventCheckoutCompleted, map[string]any{"checkout_kind": "subscription", "plan": "pro", "interval": "year"})

	// Direct Record* helpers (no PostHog event source).
	m.RecordAutopilotRunSkipped("manual", "throttled")
	m.RecordWebhookDelivery("github", "dispatched")
	m.RecordWebhookRateLimited("absolute_ip")
	m.RecordEmailRateLimited("workspace_invitation", "recipient")
	m.RecordGithubEventReceived("pull_request", "opened")
	m.RecordGithubPRReview("approved")
	m.ObserveGithubPRMergeSeconds(120)
	m.RecordCloudRequest("provision", "ok", 0.5)
	m.RecordDaemonWSMessageReceived("heartbeat")
	m.RecordChatOutputLocalPath("file_url")
	m.RecordEntitlementConfigError()
	m.RecordEntitlementCache("hit")
	m.RecordEntitlementRefresh("success", 0.01)
	m.RecordEntitlementDecision("autopilot_runs", "observe", "cache_fresh")
	m.RecordEntitlementVersionRegression()
	m.RecordAutopilotQuotaDecision("observe", "manual", "admitted")
	m.RecordStorageQuotaSum("upload", "ok", 0.002)
	m.RecordStorageQuotaDecision("enforce", "upload", "rejected")
	m.RecordAPIRateLimitDecision("pat", "reject")
	m.ObserveRuntimeSweepStage(RuntimeSweepStageLiveness, time.Second, 2, 1)

	families, err := registry.Gather()
	if err != nil {
		t.Fatalf("gather: %v", err)
	}
	seen := make(map[string]bool, len(families))
	for _, family := range families {
		seen[family.GetName()] = true
	}
	for metric := range businessMetricLabels {
		if !seen[metric] {
			t.Fatalf("registry did not expose metric family %s", metric)
		}
	}
	if !seen["multica_entitlement_config_error_total"] {
		t.Fatal("registry did not expose metric family multica_entitlement_config_error_total")
	}
}

func TestBusinessMetricsRuntimeGC(t *testing.T) {
	m := NewBusinessMetrics()
	m.RecordRuntimeGCDeleted()
	m.RecordRuntimeGCFailed()
	m.RecordRuntimeGCSkipped(RuntimeGCSkipNonTerminalTask)

	if got := testutil.ToFloat64(m.runtimeGCDeleted); got != 1 {
		t.Fatalf("runtime GC deleted = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.runtimeGCFailed); got != 1 {
		t.Fatalf("runtime GC failed = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.runtimeGCSkipped.WithLabelValues(RuntimeGCSkipNonTerminalTask)); got != 1 {
		t.Fatalf("runtime GC skipped = %v, want 1", got)
	}
}

func TestBusinessMetricsRuntimeSweepStage(t *testing.T) {
	m := NewBusinessMetrics()
	m.ObserveRuntimeSweepStage(RuntimeSweepStageLiveness, 250*time.Millisecond, 3, 1)
	m.ObserveRuntimeSweepStage("unbounded-user-value", time.Second, -1, -1)

	if got := testutil.ToFloat64(m.runtimeSweepCandidateRows.WithLabelValues(RuntimeSweepStageLiveness)); got != 3 {
		t.Fatalf("runtime liveness candidate rows = %v, want 3", got)
	}
	if got := testutil.ToFloat64(m.runtimeSweepRowsChanged.WithLabelValues(RuntimeSweepStageLiveness)); got != 1 {
		t.Fatalf("runtime liveness changed rows = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.runtimeSweepCandidateRows.WithLabelValues("other")); got != 0 {
		t.Fatalf("normalized other candidate rows = %v, want 0", got)
	}
	if got := testutil.CollectAndCount(m.runtimeSweepStageDuration); got != 2 {
		t.Fatalf("runtime sweep duration series = %d, want 2", got)
	}
}

func exerciseEvent(m *BusinessMetrics, name string, props map[string]any) {
	if props == nil {
		props = map[string]any{}
	}
	m.IncForEvent(analytics.Event{Name: name, Properties: props})
}

// TestBusinessMetricsPrefersProviderReportedCost pins the rule that a
// provider's own charge wins over the rate table. The table cannot express
// request-level pricing (xAI bills a Grok request at 2x above a 200K prompt),
// so for those turns the local estimate is structurally low and recording it
// would under-report real spend.
func TestBusinessMetricsPrefersProviderReportedCost(t *testing.T) {
	m := NewBusinessMetrics()

	// 1M input + 1M output on grok-4.5 estimates to $2 + $6 = $8 from the
	// table. The provider says the turn cost $16 — the long-context tier.
	const actualUSD = 16.0
	m.RecordLLMUsage("issue", "local", "grok", "grok-4.5",
		1_000_000, 1_000_000, 0, 0, int64(actualUSD*CostUSDTicksPerUSD))

	input := testutil.ToFloat64(m.llmCostUSD.WithLabelValues("xai", "grok-4.5", "input", "local", "issue"))
	output := testutil.ToFloat64(m.llmCostUSD.WithLabelValues("xai", "grok-4.5", "output", "local", "issue"))
	if total := input + output; math.Abs(total-actualUSD) > 1e-9 {
		t.Fatalf("recorded cost = %v, want %v (the provider's own charge)", total, actualUSD)
	}
	// The per-type split is presentation only, but it must follow the table's
	// own proportions ($2 input : $6 output) so the labels stay meaningful.
	if math.Abs(input-4) > 1e-9 {
		t.Errorf("input cost = %v, want 4 (a quarter of the charge)", input)
	}
	if math.Abs(output-12) > 1e-9 {
		t.Errorf("output cost = %v, want 12 (three quarters of the charge)", output)
	}
	// Token counters are unaffected by the cost source.
	if got := testutil.ToFloat64(m.llmTokens.WithLabelValues("xai", "grok-4.5", "input", "local", "issue")); got != 1_000_000 {
		t.Errorf("input tokens = %v, want 1000000", got)
	}
}

// TestBusinessMetricsFallsBackToRateTableWithoutProviderCost is the other half
// of the rule: every provider that reports no cost must keep being estimated.
func TestBusinessMetricsFallsBackToRateTableWithoutProviderCost(t *testing.T) {
	m := NewBusinessMetrics()

	m.RecordLLMUsage("issue", "local", "grok", "grok-4.5", 1_000_000, 1_000_000, 0, 0, 0)

	input := testutil.ToFloat64(m.llmCostUSD.WithLabelValues("xai", "grok-4.5", "input", "local", "issue"))
	output := testutil.ToFloat64(m.llmCostUSD.WithLabelValues("xai", "grok-4.5", "output", "local", "issue"))
	if math.Abs(input-2) > 1e-9 || math.Abs(output-6) > 1e-9 {
		t.Fatalf("estimated cost = (%v, %v), want (2, 6) from the rate table", input, output)
	}
}

func TestBusinessMetricsCostOnlyUsage(t *testing.T) {
	for _, tc := range []struct {
		name         string
		model        string
		provider     string
		requestModel string
	}{
		{"priced", "grok-4.6", "xai", "grok-4.6"},
		{"unpriced", "grok-composer-2.5-fast", "grok", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := NewBusinessMetrics()
			const actualUSD = 0.01
			m.RecordLLMUsage("issue", "local", "grok", tc.model,
				0, 0, 0, 0, int64(actualUSD*CostUSDTicksPerUSD))

			// Inspect collectors without creating zero-token series in the test.
			if got := testutil.CollectAndCount(m.llmTokens); got != 0 {
				t.Errorf("priced token series = %d, want 0", got)
			}
			if got := testutil.CollectAndCount(m.llmUnpricedTokens); got != 0 {
				t.Errorf("unpriced token series = %d, want 0", got)
			}
			if got := testutil.CollectAndCount(m.llmCostUSD); got != 1 {
				t.Errorf("cost series = %d, want 1", got)
			}
			got := testutil.ToFloat64(m.llmCostUSD.WithLabelValues(
				tc.provider, tc.model, "input", "local", "issue"))
			if math.Abs(got-actualUSD) > 1e-9 {
				t.Errorf("recorded cost = %v, want %v", got, actualUSD)
			}
			if got := testutil.ToFloat64(m.llmRequests.WithLabelValues(tc.provider, tc.requestModel, "local")); got != 1 {
				t.Errorf("request counter = %v, want 1", got)
			}
		})
	}
}

func TestBusinessMetricsEmptyPricedUsage(t *testing.T) {
	m := NewBusinessMetrics()
	m.RecordLLMUsage("issue", "local", "grok", "grok-4.6", 0, 0, 0, 0, 0)

	if got := testutil.CollectAndCount(m.llmTokens); got != 0 {
		t.Errorf("token series = %d, want 0", got)
	}
	if got := testutil.CollectAndCount(m.llmCostUSD); got != 0 {
		t.Errorf("cost series = %d, want 0", got)
	}
	if got := testutil.ToFloat64(m.llmRequests.WithLabelValues("xai", "grok-4.6", "local")); got != 1 {
		t.Errorf("request counter = %v, want 1", got)
	}
}

func TestDistributeAuthoritativeCost(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name      string
		actual    float64
		estimated [4]float64
		want      [4]float64
	}{
		{
			name:      "scales the estimate to the real charge",
			actual:    16,
			estimated: [4]float64{2, 6, 0, 0},
			want:      [4]float64{4, 12, 0, 0},
		},
		{
			name:      "scales down when the estimate was too high",
			actual:    4,
			estimated: [4]float64{2, 6, 0, 0},
			want:      [4]float64{1, 3, 0, 0},
		},
		{
			// No proportions to shape it with — the charge still has to land
			// somewhere, or real spend silently vanishes from the total.
			name:      "keeps the charge when there is nothing to scale",
			actual:    7,
			estimated: [4]float64{0, 0, 0, 0},
			want:      [4]float64{7, 0, 0, 0},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := distributeAuthoritativeCost(tc.actual, tc.estimated)
			var sum float64
			for i := range got {
				if math.Abs(got[i]-tc.want[i]) > 1e-9 {
					t.Errorf("bucket %d = %v, want %v", i, got[i], tc.want[i])
				}
				sum += got[i]
			}
			if math.Abs(sum-tc.actual) > 1e-9 {
				t.Errorf("buckets sum to %v, want the actual charge %v", sum, tc.actual)
			}
		})
	}
}

// TestBusinessMetricsRecordsProviderCostForUnpricedModel covers the gap where
// a model has no rate row but the provider priced the turn itself
// (`grok-composer-*` is in the Grok Build catalog and absent from xAI's price
// sheet). Returning early on "no rates" would drop real spend from
// llm_cost_usd for want of a rate the charge does not need.
func TestBusinessMetricsRecordsProviderCostForUnpricedModel(t *testing.T) {
	m := NewBusinessMetrics()

	const actualUSD = 1.23456789
	m.RecordLLMUsage("issue", "local", "grok", "grok-composer-2.5-fast",
		500, 100, 0, 0, int64(actualUSD*CostUSDTicksPerUSD))

	// No rates means no way to split by token type, so the whole charge lands
	// in one bucket — but it must be the whole charge.
	got := testutil.ToFloat64(m.llmCostUSD.WithLabelValues(
		"grok", "grok-composer-2.5-fast", "input", "local", "issue"))
	if math.Abs(got-actualUSD) > 1e-9 {
		t.Fatalf("recorded cost = %v, want %v", got, actualUSD)
	}
	// The tokens still have no rate, so they stay in the unpriced counter —
	// "unpriced" describes the rate table, not the money.
	if got := testutil.ToFloat64(m.llmUnpricedTokens.WithLabelValues("grok", "grok-composer-2.5-fast", "input")); got != 500 {
		t.Errorf("unpriced input tokens = %v, want 500", got)
	}
}

// TestBusinessMetricsUnpricedModelWithoutCostStaysAtZero is the control: no
// rates and no provider cost must record no spend, not a fabricated one.
func TestBusinessMetricsUnpricedModelWithoutCostStaysAtZero(t *testing.T) {
	m := NewBusinessMetrics()

	m.RecordLLMUsage("issue", "local", "grok", "grok-composer-2.5-fast", 500, 100, 0, 0, 0)

	if got := testutil.ToFloat64(m.llmCostUSD.WithLabelValues(
		"grok", "grok-composer-2.5-fast", "input", "local", "issue")); got != 0 {
		t.Fatalf("recorded cost = %v, want 0", got)
	}
}

func TestBusinessMetricsIssuePullRequestListAndSnapshotRefresh(t *testing.T) {
	m := NewBusinessMetrics()
	m.RecordIssuePullRequestList(true)
	m.RecordIssuePullRequestList(false)
	m.RecordIssuePullRequestList(false)
	m.RecordGitHubPRSnapshotViewRefresh()
	m.RecordGitHubPRSnapshotRefresh("unchanged")
	m.RecordGitHubPRSnapshotRefresh("unchanged")
	m.RecordGitHubPRSnapshotRefresh("changed")
	m.RecordGitHubPRSnapshotRefresh("not-a-result")

	if got := testutil.ToFloat64(m.issuePullRequestList.WithLabelValues(IssuePullRequestListEmpty)); got != 1 {
		t.Fatalf("empty list responses = %v, want 1", got)
	}
	if got := testutil.ToFloat64(m.issuePullRequestList.WithLabelValues(IssuePullRequestListNonEmpty)); got != 2 {
		t.Fatalf("non-empty list responses = %v, want 2", got)
	}
	if got := testutil.ToFloat64(m.githubPRSnapshotViewRefresh); got != 1 {
		t.Fatalf("view refreshes = %v, want 1", got)
	}
	want := map[string]float64{"changed": 1, "unchanged": 2, "head_mismatch": 0, "failed": 0}
	for result, n := range want {
		if got := testutil.ToFloat64(m.githubPRSnapshotRefresh.WithLabelValues(result)); got != n {
			t.Fatalf("refresh %s = %v, want %v", result, got, n)
		}
	}
	if got := testutil.CollectAndCount(m.githubPRSnapshotRefresh); got != len(want) {
		t.Fatalf("refresh series = %d, want %d (unknown results must be dropped)", got, len(want))
	}

	var disabled *BusinessMetrics
	disabled.RecordIssuePullRequestList(true)
	disabled.RecordGitHubPRSnapshotViewRefresh()
	disabled.RecordGitHubPRSnapshotRefresh("changed")
}

func TestDaemonVersionLabel(t *testing.T) {
	for raw, want := range map[string]string{
		"":                  "unknown",
		"v0.16.3":           "0.16",
		"0.12.0":            "0.12",
		"v0.16.0-5-gabc123": "0.16",
		"0.16.0-rc1":        "0.16",
		"v1.2":              "1.2",
		"1.99.0":            "1.99",
		"2.0.0":             "other",
		"0.100.0":           "other",
		"v99.999":           "other",
		"v0.016.0":          "0.16",
		"dev":               "other",
		"0.16abc":           "other",
		"123.4.5":           "other",
		"garbage 0.16.0":    "other",
	} {
		if got := daemonVersionLabel(raw); got != want {
			t.Errorf("daemonVersionLabel(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestBusinessMetricsTaskMessageBatch(t *testing.T) {
	m := NewBusinessMetrics()
	m.RecordTaskMessageBatch("v0.16.2", 0, 1)
	m.RecordTaskMessageBatch("0.16.0", 0, 3)
	m.RecordTaskMessageBatch("", 0, 2)
	m.RecordTaskMessageBatch("v0.17.0", 150, 1)
	m.RecordTaskMessageBatch("v0.17.0", 2000, 4)

	if got := testutil.CollectAndCount(m.taskMessageBatchRows); got != 4 {
		t.Fatalf("batch rows series = %d, want 4 (0.16/unknown, unknown/unknown, 0.17/fast, 0.17/slow)", got)
	}
	var disabled *BusinessMetrics
	disabled.RecordTaskMessageBatch("v0.16.2", 150, 1)
}

func TestBusinessMetricsTranscriptReads(t *testing.T) {
	now := time.Now()
	for want, endedAt := range map[string]time.Time{
		"running": {},
		"1h":      now.Add(-time.Minute),
		"1d":      now.Add(-2 * time.Hour),
		"7d":      now.Add(-3 * 24 * time.Hour),
		"14d":     now.Add(-8 * 24 * time.Hour),
		"older":   now.Add(-365 * 24 * time.Hour),
	} {
		if got := transcriptAgeLabel(endedAt, now); got != want {
			t.Errorf("transcriptAgeLabel(%v) = %q, want %q", endedAt, got, want)
		}
	}

	m := NewBusinessMetrics()
	m.RecordTranscriptRead("desktop", now.Add(-8*24*time.Hour))
	if got := testutil.ToFloat64(m.taskTranscriptReads.WithLabelValues("desktop", "14d")); got != 1 {
		t.Fatalf("desktop/14d reads = %v, want 1", got)
	}
	var disabled *BusinessMetrics
	disabled.RecordTranscriptRead("web", now)
}

func TestBusinessMetricsDaemonHTTPHeartbeat(t *testing.T) {
	m := NewBusinessMetrics()
	m.RecordDaemonHTTPHeartbeat("ws_disconnected", 12)
	m.RecordDaemonHTTPHeartbeat("ws_disconnected", 3)
	m.RecordDaemonHTTPHeartbeat("ws_ack_stale", 1)
	m.RecordDaemonHTTPHeartbeat("pending_work_hint", 1)
	m.RecordDaemonHTTPHeartbeat("", 1)
	m.RecordDaemonHTTPHeartbeat("spoofed-reason-123", 1)

	if got := testutil.CollectAndCount(m.daemonHTTPHeartbeatRuntimes); got != 5 {
		t.Fatalf("http heartbeat series = %d, want 5 (three reasons, unknown, other)", got)
	}
	for raw, want := range map[string]string{
		"ws_disconnected":    "ws_disconnected",
		"ws_ack_stale":       "ws_ack_stale",
		"pending_work_hint":  "pending_work_hint",
		"":                   "unknown",
		"spoofed-reason-123": "other",
	} {
		if got := daemonHTTPHeartbeatReasonLabel(raw); got != want {
			t.Errorf("daemonHTTPHeartbeatReasonLabel(%q) = %q, want %q", raw, got, want)
		}
	}
	var disabled *BusinessMetrics
	disabled.RecordDaemonHTTPHeartbeat("ws_disconnected", 1)
}

func TestFlushTierLabel(t *testing.T) {
	for ms, want := range map[int64]string{
		-1:   "unknown",
		0:    "unknown",
		100:  "fast",
		150:  "fast",
		151:  "slow",
		2000: "slow",
	} {
		if got := flushTierLabel(ms); got != want {
			t.Errorf("flushTierLabel(%d) = %q, want %q", ms, got, want)
		}
	}
}
