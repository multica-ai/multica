package service

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

func mustTestUUID(s string) pgtype.UUID {
	u, err := util.ParseUUID(s)
	if err != nil {
		panic(err)
	}
	return u
}

func TestClassifyFallbackAction(t *testing.T) {
	cases := []struct {
		reason string
		want   FallbackAction
	}{
		{"", FallbackNone},
		{"manual", FallbackNone},
		{string(taskfailure.ReasonAgentBlocked), FallbackNone},
		{string(taskfailure.ReasonIterationLimit), FallbackNone},
		{string(taskfailure.ReasonAPIInvalidRequest), FallbackNone},
		{string(taskfailure.ReasonInvalidTaskIdentity), FallbackNone},
		{string(taskfailure.ReasonAgentContextOverflow), FallbackNone},
		{string(taskfailure.ReasonRuntimeAccessRevoked), FallbackNone},
		{string(taskfailure.ReasonAgentProviderContentFilter), FallbackNone},
		{string(taskfailure.ReasonAgentProviderServerError), FallbackAfterRetryOnce},
		{string(taskfailure.ReasonAgentProviderNetwork), FallbackAfterRetryOnce},
		{string(taskfailure.ReasonRuntimeOffline), FallbackImmediate},
		{string(taskfailure.ReasonAgentProviderAuthOrAccess), FallbackImmediate},
		{string(taskfailure.ReasonAgentProviderQuotaLimit), FallbackImmediate},
		{string(taskfailure.ReasonAgentProviderCapacityOrRateLimit), FallbackImmediate},
		{string(taskfailure.ReasonAgentProcessFailure), FallbackImmediate},
		{string(taskfailure.ReasonAgentModelNotFoundOrUnavailable), FallbackImmediate},
		{string(taskfailure.ReasonEnvironmentPrepareFailed), FallbackImmediate},
		{string(taskfailure.ReasonTimeout), FallbackImmediate},
	}
	for _, tc := range cases {
		if got := ClassifyFallbackAction(tc.reason); got != tc.want {
			t.Errorf("ClassifyFallbackAction(%q) = %v, want %v", tc.reason, got, tc.want)
		}
	}
}

func TestFallbackCircuitBreakerCooldownAndRecovery(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	b := NewFallbackCircuitBreaker()
	b.nowFn = func() time.Time { return now }

	agentID := "00000000-0000-0000-0000-000000000001"
	rtID := "00000000-0000-0000-0000-000000000010"
	model := "claude-opus-4-6"

	b.RecordFailure(agentID, rtID, model, string(taskfailure.ReasonAgentProviderQuotaLimit))
	if !b.IsCoolingDown(agentID, rtID, model, now.Add(14*time.Minute)) {
		t.Fatal("expected 15m cooldown to be active at 14m")
	}
	if b.IsCoolingDown(agentID, rtID, model, now.Add(15*time.Minute)) {
		t.Fatal("expected 15m cooldown to expire at 15m (half-open recovery)")
	}

	b.RecordFailure(agentID, rtID, model, string(taskfailure.ReasonAgentProviderServerError))
	if !b.IsCoolingDown(agentID, rtID, model, now.Add(2*time.Minute)) {
		t.Fatal("expected 3m cooldown to be active at 2m")
	}
	b.RecordSuccess(agentID, rtID, model)
	if b.IsCoolingDown(agentID, rtID, model, now.Add(time.Second)) {
		t.Fatal("expected RecordSuccess to clear active cooldown immediately")
	}
}

func TestAgentPermitsRuntimeAndEffectiveModel(t *testing.T) {
	primaryRT := mustTestUUID("00000000-0000-0000-0000-000000000010")
	fbRT := mustTestUUID("00000000-0000-0000-0000-000000000020")
	otherRT := mustTestUUID("00000000-0000-0000-0000-000000000030")

	agent := db.Agent{
		RuntimeID:        primaryRT,
		Model:            pgtype.Text{String: "claude-opus-4-6", Valid: true},
		FallbackRuntimes: []byte(`[{"runtime_id":"00000000-0000-0000-0000-000000000020","model":"gpt-5"}]`),
	}
	if !AgentPermitsRuntime(agent, primaryRT) {
		t.Fatal("expected primary runtime to be permitted")
	}
	if !AgentPermitsRuntime(agent, fbRT) {
		t.Fatal("expected fallback runtime to be permitted")
	}
	if AgentPermitsRuntime(agent, otherRT) {
		t.Fatal("expected unrelated runtime to be rejected")
	}

	// Fallback task with empty model uses runtime default (empty string), not primary agent model.
	fbDefaultTask := db.AgentTaskQueue{FallbackIndex: 1}
	if got := EffectiveTaskModel(fbDefaultTask, agent); got != "" {
		t.Fatalf("EffectiveTaskModel(fbDefaultTask) = %q, want empty string", got)
	}
	primaryTask := db.AgentTaskQueue{FallbackIndex: 0}
	if got := EffectiveTaskModel(primaryTask, agent); got != "claude-opus-4-6" {
		t.Fatalf("EffectiveTaskModel(primaryTask) = %q, want claude-opus-4-6", got)
	}
}

func TestSelectEnqueueAndFailoverCandidates(t *testing.T) {
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)
	owner := mustTestUUID("00000000-0000-0000-0000-0000000000aa")
	rtPrimary := mustTestUUID("00000000-0000-0000-0000-000000000010")
	rtFallback1 := mustTestUUID("00000000-0000-0000-0000-000000000020")
	rtFallback2 := mustTestUUID("00000000-0000-0000-0000-000000000030")

	agent := db.Agent{
		ID:        mustTestUUID("00000000-0000-0000-0000-000000000001"),
		OwnerID:   owner,
		RuntimeID: rtPrimary,
		Model:     pgtype.Text{String: "primary-model", Valid: true},
		FallbackRuntimes: []byte(`[
			{"runtime_id":"00000000-0000-0000-0000-000000000020","model":"fb1-model"},
			{"runtime_id":"00000000-0000-0000-0000-000000000030","model":"fb2-model"}
		]`),
	}

	onlineRT := func(id pgtype.UUID) db.AgentRuntime {
		return db.AgentRuntime{
			ID:         id,
			Status:     "online",
			Visibility: "public",
			OwnerID:    owner,
			LastSeenAt: pgtype.Timestamptz{Time: now.Add(-10 * time.Second), Valid: true},
		}
	}
	offlineRT := func(id pgtype.UUID) db.AgentRuntime {
		rt := onlineRT(id)
		rt.Status = "offline"
		return rt
	}

	b := NewFallbackCircuitBreaker()
	b.nowFn = func() time.Time { return now }

	// 1. All online & healthy -> selects primary.
	runtimes := map[string]db.AgentRuntime{
		util.UUIDToString(rtPrimary):   onlineRT(rtPrimary),
		util.UUIDToString(rtFallback1): onlineRT(rtFallback1),
		util.UUIDToString(rtFallback2): onlineRT(rtFallback2),
	}
	cand, reason := SelectEnqueueCandidateFromMap(agent, runtimes, b, now)
	if cand.Index != 0 || cand.RuntimeID != rtPrimary || reason != "" {
		t.Fatalf("healthy primary: got (%+v, %q), want index 0", cand, reason)
	}

	// 2. Primary offline -> routes straight to fallback #1.
	runtimes[util.UUIDToString(rtPrimary)] = offlineRT(rtPrimary)
	cand, reason = SelectEnqueueCandidateFromMap(agent, runtimes, b, now)
	if cand.Index != 1 || cand.RuntimeID != rtFallback1 || reason != "primary_unavailable" {
		t.Fatalf("offline primary: got (%+v, %q), want index 1 primary_unavailable", cand, reason)
	}

	// 3. Primary back online, but cooling down -> routes to fallback #1 with primary_cooling_down.
	runtimes[util.UUIDToString(rtPrimary)] = onlineRT(rtPrimary)
	b.RecordFailure(util.UUIDToString(agent.ID), util.UUIDToString(rtPrimary), "primary-model", string(taskfailure.ReasonAgentProviderCapacityOrRateLimit))
	cand, reason = SelectEnqueueCandidateFromMap(agent, runtimes, b, now.Add(time.Minute))
	if cand.Index != 1 || cand.RuntimeID != rtFallback1 || reason != "primary_cooling_down" {
		t.Fatalf("cooling primary: got (%+v, %q), want index 1 primary_cooling_down", cand, reason)
	}

	// 4. All online candidates cooling down -> still selects primary instead of starving.
	b.RecordFailure(util.UUIDToString(agent.ID), util.UUIDToString(rtFallback1), "fb1-model", string(taskfailure.ReasonAgentProviderCapacityOrRateLimit))
	b.RecordFailure(util.UUIDToString(agent.ID), util.UUIDToString(rtFallback2), "fb2-model", string(taskfailure.ReasonAgentProviderCapacityOrRateLimit))
	cand, _ = SelectEnqueueCandidateFromMap(agent, runtimes, b, now.Add(time.Minute))
	if cand.Index != 0 || cand.RuntimeID != rtPrimary {
		t.Fatalf("all cooling: got %+v, want primary index 0", cand)
	}

	// 5. Failover from index 0 skips offline fallback #1 and lands on fallback #2.
	b2 := NewFallbackCircuitBreaker()
	runtimes[util.UUIDToString(rtFallback1)] = offlineRT(rtFallback1)
	next, ok := SelectNextFailoverCandidateFromMap(agent, runtimes, b2, 0, now)
	if !ok || next.Index != 2 || next.RuntimeID != rtFallback2 {
		t.Fatalf("failover skip offline fb1: got (%+v, %v), want index 2", next, ok)
	}

	// 6. Failover from last index -> exhausted.
	if _, ok := SelectNextFailoverCandidateFromMap(agent, runtimes, b2, 2, now); ok {
		t.Fatal("expected failover exhaustion after last index")
	}
}
