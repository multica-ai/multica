package service

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestResolveEffectiveRuntimeConfigUserPreferencePriorityAndFallback(t *testing.T) {
	ctx := context.Background()
	f, ownerID := newPrincipalFixture(t)
	queries := f.q

	invokerIDStr := f.member(t, "invoker")
	invokerID := util.MustParseUUID(invokerIDStr)
	wsID := util.MustParseUUID(f.WorkspaceID)

	cursorRT := f.Runtime(t, fmt.Sprintf("pref-cursor-%d", principalSeq.Add(1)), testutil.Cols{
		"owner_id":     invokerIDStr,
		"provider":     "cursor",
		"runtime_mode": "local",
		"status":       "online",
		"last_seen_at": time.Now().Add(-time.Minute),
	})
	codexRT := f.Runtime(t, fmt.Sprintf("pref-codex-%d", principalSeq.Add(1)), testutil.Cols{
		"owner_id":     invokerIDStr,
		"provider":     "codex",
		"runtime_mode": "local",
		"status":       "online",
		"last_seen_at": time.Now(),
	})
	claudeRT := f.Runtime(t, fmt.Sprintf("pref-claude-%d", principalSeq.Add(1)), testutil.Cols{
		"owner_id":     invokerIDStr,
		"provider":     "claude",
		"runtime_mode": "local",
		"status":       "online",
		"last_seen_at": time.Now().Add(-2 * time.Minute),
	})
	ownerFixedRT := f.Runtime(t, fmt.Sprintf("pref-fixed-%d", principalSeq.Add(1)), testutil.Cols{
		"owner_id":     ownerID,
		"provider":     "claude",
		"runtime_mode": "local",
		"status":       "online",
	})

	agentID := f.Agent(t, fmt.Sprintf("pref-smart-%d", principalSeq.Add(1)), ownerFixedRT, testutil.Cols{
		"share_runtime":        false,
		"recommended_cli":      "cursor",
		"model":                "composer-2.5",
		"thinking_level":       "medium",
		"service_tier":         "",
		"max_concurrent_tasks": 2,
		"owner_id":             ownerID,
	})
	if _, err := f.Pool.Exec(ctx, `UPDATE agent SET runtime_id = NULL WHERE id = $1`, util.MustParseUUID(agentID)); err != nil {
		t.Fatalf("clear template runtime_id: %v", err)
	}
	agent, err := queries.GetAgent(ctx, util.MustParseUUID(agentID))
	if err != nil {
		t.Fatalf("get agent: %v", err)
	}
	svc := &TaskService{Queries: queries, TxStarter: f.Pool, Bus: events.New()}

	// 1. No preference row -> recommended_match wins unchanged.
	eff, err := svc.ResolveEffectiveRuntimeConfig(ctx, agent, invokerID)
	if err != nil {
		t.Fatalf("resolve without preference: %v", err)
	}
	if eff.Source != RuntimeConfigSourceRecommendedMatch || util.UUIDToString(eff.RuntimeID) != cursorRT || eff.Model != "composer-2.5" {
		t.Fatalf("without preference got %+v", eff)
	}

	// 2. Preference with prioritize_over_recommended = false:
	//    - recommended CLI matches Cursor -> recommended_match still wins.
	if _, err := queries.UpsertUserRuntimePreference(ctx, db.UpsertUserRuntimePreferenceParams{
		WorkspaceID:               wsID,
		UserID:                    invokerID,
		RuntimeID:                 util.MustParseUUID(codexRT),
		Model:                     "gpt-5.4",
		ThinkingLevel:             "high",
		ServiceTier:               "priority",
		MaxConcurrentTasks:        4,
		PrioritizeOverRecommended: false,
	}); err != nil {
		t.Fatalf("upsert preference off: %v", err)
	}
	eff, err = svc.ResolveEffectiveRuntimeConfig(ctx, agent, invokerID)
	if err != nil {
		t.Fatalf("resolve pref off + recommended match: %v", err)
	}
	if eff.Source != RuntimeConfigSourceRecommendedMatch || util.UUIDToString(eff.RuntimeID) != cursorRT || eff.Model != "composer-2.5" || eff.MaxConcurrentTasks != 2 {
		t.Fatalf("pref off should yield recommended_match, got %+v", eff)
	}

	// 3. Preference with prioritize_over_recommended = false + unmatched recommended CLI:
	//    -> user_preference wins over default_user_runtime with full preference bundle.
	if _, err := f.Pool.Exec(ctx, `UPDATE agent SET recommended_cli = 'opencode' WHERE id = $1`, agentID); err != nil {
		t.Fatalf("set unmatched recommended_cli: %v", err)
	}
	unmatchedAgent, err := queries.GetAgent(ctx, util.MustParseUUID(agentID))
	if err != nil {
		t.Fatalf("get unmatched agent: %v", err)
	}
	eff, err = svc.ResolveEffectiveRuntimeConfig(ctx, unmatchedAgent, invokerID)
	if err != nil {
		t.Fatalf("resolve pref off + recommended miss: %v", err)
	}
	if eff.Source != RuntimeConfigSourceUserPreference ||
		util.UUIDToString(eff.RuntimeID) != codexRT ||
		eff.Model != "gpt-5.4" ||
		eff.ThinkingLevel != "high" ||
		eff.ServiceTier != "priority" ||
		eff.MaxConcurrentTasks != 4 {
		t.Fatalf("pref off fallback mismatch: got %+v", eff)
	}
	if eff.Hint == nil || eff.Hint.Source != RuntimeConfigHintSourcePreference || eff.Hint.ShouldShow {
		t.Fatalf("expected silent preference hint, got %+v", eff.Hint)
	}

	// Restore matching recommended_cli = 'cursor'.
	if _, err := f.Pool.Exec(ctx, `UPDATE agent SET recommended_cli = 'cursor' WHERE id = $1`, agentID); err != nil {
		t.Fatalf("restore recommended_cli: %v", err)
	}
	agent, err = queries.GetAgent(ctx, util.MustParseUUID(agentID))
	if err != nil {
		t.Fatalf("get agent: %v", err)
	}

	// 4. Preference with prioritize_over_recommended = true -> user_preference beats recommended_match.
	if _, err := queries.UpsertUserRuntimePreference(ctx, db.UpsertUserRuntimePreferenceParams{
		WorkspaceID:               wsID,
		UserID:                    invokerID,
		RuntimeID:                 util.MustParseUUID(codexRT),
		Model:                     "gpt-5.4",
		ThinkingLevel:             "high",
		ServiceTier:               "priority",
		MaxConcurrentTasks:        5,
		PrioritizeOverRecommended: true,
	}); err != nil {
		t.Fatalf("upsert preference on: %v", err)
	}
	eff, err = svc.ResolveEffectiveRuntimeConfig(ctx, agent, invokerID)
	if err != nil {
		t.Fatalf("resolve pref on: %v", err)
	}
	if eff.Source != RuntimeConfigSourceUserPreference ||
		util.UUIDToString(eff.RuntimeID) != codexRT ||
		eff.Model != "gpt-5.4" ||
		eff.ThinkingLevel != "high" ||
		eff.ServiceTier != "priority" ||
		eff.MaxConcurrentTasks != 5 {
		t.Fatalf("pref on mismatch: got %+v", eff)
	}

	// 5. Switch ON with runtime_id = NULL uses first available non-qoder runtime's default model.
	if _, err := queries.UpsertUserRuntimePreference(ctx, db.UpsertUserRuntimePreferenceParams{
		WorkspaceID:               wsID,
		UserID:                    invokerID,
		RuntimeID:                 pgtype.UUID{},
		Model:                     "",
		ThinkingLevel:             "",
		ServiceTier:               "",
		MaxConcurrentTasks:        3,
		PrioritizeOverRecommended: true,
	}); err != nil {
		t.Fatalf("upsert default-runtime pref on: %v", err)
	}
	eff, err = svc.ResolveEffectiveRuntimeConfig(ctx, agent, invokerID)
	if err != nil {
		t.Fatalf("resolve default-runtime pref on: %v", err)
	}
	if eff.Source != RuntimeConfigSourceUserPreference ||
		util.UUIDToString(eff.RuntimeID) != codexRT ||
		eff.Model != "" ||
		eff.MaxConcurrentTasks != 3 {
		t.Fatalf("default-runtime pref on mismatch: got %+v", eff)
	}

	// 6. Per-agent user_override still beats user_preference even when switch is ON.
	if _, err := queries.UpsertAgentUserRuntimeConfig(ctx, db.UpsertAgentUserRuntimeConfigParams{
		AgentID:            agent.ID,
		UserID:             invokerID,
		RuntimeID:          util.MustParseUUID(claudeRT),
		Model:              "claude-sonnet-4-6",
		ThinkingLevel:      "low",
		ServiceTier:        "",
		RuntimeConfig:      []byte("{}"),
		MaxConcurrentTasks: 7,
	}); err != nil {
		t.Fatalf("upsert per-agent override: %v", err)
	}
	eff, err = svc.ResolveEffectiveRuntimeConfig(ctx, agent, invokerID)
	if err != nil {
		t.Fatalf("resolve with override + pref on: %v", err)
	}
	if eff.Source != RuntimeConfigSourceUserOverride || util.UUIDToString(eff.RuntimeID) != claudeRT || eff.Model != "claude-sonnet-4-6" {
		t.Fatalf("user_override must beat preference, got %+v", eff)
	}

	// 7. Fixed-runtime agent is completely unaffected by user_preference.
	if _, err := f.Pool.Exec(ctx, `UPDATE agent SET share_runtime = true, runtime_id = $2, model = 'composer-2.5' WHERE id = $1`, agentID, ownerFixedRT); err != nil {
		t.Fatalf("switch agent to fixed: %v", err)
	}
	fixedAgent, err := queries.GetAgent(ctx, util.MustParseUUID(agentID))
	if err != nil {
		t.Fatalf("get fixed agent: %v", err)
	}
	eff, err = svc.ResolveEffectiveRuntimeConfig(ctx, fixedAgent, invokerID)
	if err != nil {
		t.Fatalf("resolve fixed agent: %v", err)
	}
	if eff.Source != RuntimeConfigSourceShared || util.UUIDToString(eff.RuntimeID) != ownerFixedRT {
		t.Fatalf("fixed agent must stay shared, got %+v", eff)
	}

	// 8. TeardownRuntime clears user_runtime_preference runtime_id/model/thinking/tier cleanly.
	if _, err := queries.UpsertUserRuntimePreference(ctx, db.UpsertUserRuntimePreferenceParams{
		WorkspaceID:               wsID,
		UserID:                    invokerID,
		RuntimeID:                 util.MustParseUUID(cursorRT),
		Model:                     "composer-2.5",
		ThinkingLevel:             "medium",
		MaxConcurrentTasks:        3,
		PrioritizeOverRecommended: true,
	}); err != nil {
		t.Fatalf("upsert cursor pref: %v", err)
	}
	tx, err := f.Pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	qtx := queries.WithTx(tx)
	target, err := LockRuntimeTeardown(ctx, qtx, util.MustParseUUID(cursorRT))
	if err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("LockRuntimeTeardown failed: %v", err)
	}
	if _, err := TeardownRuntime(ctx, qtx, target, RuntimeTeardownOptions{}); err != nil {
		_ = tx.Rollback(ctx)
		t.Fatalf("TeardownRuntime failed: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	prefAfter, err := queries.GetUserRuntimePreference(ctx, db.GetUserRuntimePreferenceParams{
		WorkspaceID: wsID,
		UserID:      invokerID,
	})
	if err != nil {
		t.Fatalf("get pref after teardown: %v", err)
	}
	if prefAfter.RuntimeID.Valid || prefAfter.Model != "" || prefAfter.ThinkingLevel != "" || prefAfter.ServiceTier != "" {
		t.Fatalf("expected teardown to clear runtime_id/model/thinking/tier, got %+v", prefAfter)
	}
	if !prefAfter.PrioritizeOverRecommended || prefAfter.MaxConcurrentTasks != 3 {
		t.Fatalf("expected teardown to preserve toggle and concurrency, got %+v", prefAfter)
	}
}
