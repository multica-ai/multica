package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/entitlement/entitlementtest"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// A member pressing "Run now" is a run a person started, which is never
// metered. The same press made by an agent on a member's behalf, and every
// webhook delivery, count and are refused once the period is full.
func TestAutopilotQuotaManualAndWebhookEnforcement(t *testing.T) {
	workspaceUUID := uuid.MustParse(testWorkspaceID)
	start := time.Now().UTC().Truncate(time.Second)
	end := start.Add(17 * time.Hour)
	limit := 0
	stub := entitlementtest.New()
	stub.Set(workspaceUUID, entitlement.GateAutopilotRuns, entitlement.Decision{
		Gate: entitlement.Gate{
			Action: entitlement.ActionEnforce, Limit: &limit,
			PeriodStart: &start, PeriodEnd: &end, ResetAt: &end,
		},
		PolicyRevision: 3, SubscriptionVersion: 5,
	})
	priorProvider := testHandler.AutopilotService.Entitlements
	testHandler.AutopilotService.Entitlements = stub
	t.Cleanup(func() {
		testHandler.AutopilotService.Entitlements = priorProvider
		testPool.Exec(context.Background(), `DELETE FROM autopilot_quota_reservation WHERE workspace_id = $1`, testWorkspaceID)
		testPool.Exec(context.Background(), `DELETE FROM autopilot_quota_period WHERE workspace_id = $1`, testWorkspaceID)
	})

	agentID := createWebhookTestAgent(t, "Quota Handler Agent")
	autopilotID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE autopilot_run_id IN (SELECT id FROM autopilot_run WHERE autopilot_id = $1)`, autopilotID)
	dbfx.Cleanup(t, `DELETE FROM autopilot_run WHERE autopilot_id = $1`, autopilotID)

	memberReq := newRequest("POST", "/api/autopilots/"+autopilotID+"/trigger", nil)
	memberReq.Header.Set("Idempotency-Key", "member-over-limit")
	memberReq = withURLParam(memberReq, "id", autopilotID)
	var memberRun AutopilotRunResponse
	testutil.Call(t, testHandler.TriggerAutopilot, memberReq).Want(http.StatusOK).JSON(&memberRun)
	if memberRun.Status == "skipped" {
		t.Fatalf("member run now was skipped (reason_code %v), want it admitted past a full quota", derefStr(memberRun.ReasonCode))
	}
	var reservationID pgtype.UUID
	if err := testPool.QueryRow(context.Background(), `SELECT quota_reservation_id FROM autopilot_run WHERE id = $1`, memberRun.ID).Scan(&reservationID); err != nil {
		t.Fatalf("load member run: %v", err)
	}
	if reservationID.Valid {
		t.Fatal("member run now reserved quota, want an unmetered run")
	}
	// Retrying the same request reuses the run instead of executing twice.
	retryReq := newRequest("POST", "/api/autopilots/"+autopilotID+"/trigger", nil)
	retryReq.Header.Set("Idempotency-Key", "member-over-limit")
	retryReq = withURLParam(retryReq, "id", autopilotID)
	var retriedRun AutopilotRunResponse
	testutil.Call(t, testHandler.TriggerAutopilot, retryReq).Want(http.StatusOK).JSON(&retriedRun)
	if retriedRun.ID != memberRun.ID {
		t.Fatalf("retried run now = %s, want the original run %s", retriedRun.ID, memberRun.ID)
	}
	var taskCount int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM agent_task_queue WHERE autopilot_run_id = $1`, memberRun.ID).Scan(&taskCount); err != nil {
		t.Fatalf("count member run tasks: %v", err)
	}
	if taskCount != 1 {
		t.Fatalf("member run has %d tasks after a retry, want 1", taskCount)
	}

	agentResp := triggerAsAgent(t, autopilotID, agentID, callerTask(t, agentID, testUserID))
	agentResp.Want(http.StatusTooManyRequests)
	if agentResp.Header().Get("Retry-After") == "" {
		t.Fatal("agent quota refusal must include Retry-After")
	}
	var agentBody map[string]any
	agentResp.JSON(&agentBody)
	if agentBody["reason_code"] != "quota_exceeded" {
		t.Fatalf("agent body = %#v, want quota_exceeded", agentBody)
	}

	trigger := createWebhookTriggerViaHandler(t, autopilotID)
	webhook := postWebhook(t, *trigger.WebhookToken, map[string]any{"event": "quota.test"}, nil)
	if webhook.Code != http.StatusOK {
		t.Fatalf("webhook status = %d body=%s, want 200 ignored", webhook.Code, webhook.Body.String())
	}
	var webhookBody map[string]any
	if err := json.Unmarshal(webhook.Body.Bytes(), &webhookBody); err != nil ||
		webhookBody["status"] != "ignored" || webhookBody["reason_code"] != "quota_exceeded" {
		t.Fatalf("webhook body = %#v, err=%v", webhookBody, err)
	}
	var runCount int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM autopilot_run WHERE autopilot_id = $1`, autopilotID).Scan(&runCount); err != nil {
		t.Fatalf("count runs: %v", err)
	}
	if runCount != 1 {
		t.Fatalf("autopilot has %d runs, want only the member's unmetered run", runCount)
	}

	usageRecorder := httptest.NewRecorder()
	usageReq := newRequest("GET", "/api/autopilots/usage", nil)
	testHandler.GetAutopilotQuotaUsage(usageRecorder, usageReq)
	if usageRecorder.Code != http.StatusOK {
		t.Fatalf("usage status = %d body=%s, want 200", usageRecorder.Code, usageRecorder.Body.String())
	}
	var usage AutopilotQuotaUsageResponse
	if err := json.Unmarshal(usageRecorder.Body.Bytes(), &usage); err != nil {
		t.Fatalf("decode usage response: %v", err)
	}
	if usage.BlockedCounts["manual"] != 1 || usage.BlockedCounts["webhook"] != 1 {
		t.Fatalf("blocked counts = %#v, want the agent's manual run and one webhook", usage.BlockedCounts)
	}
	if usage.Used == nil || usage.Reserved == nil || *usage.Used != 0 || *usage.Reserved != 0 {
		t.Fatalf("usage used=%v reserved=%v, want nothing counted", usage.Used, usage.Reserved)
	}
}

// A request key is one request whichever path admitted it. Before member presses
// were unmetered, every "Run now" went through the metered path and kept its key
// only on the quota reservation, so a retry that reaches an upgraded server must
// still find it. The reverse holds too: an agent retry of a key a member's
// unmetered run already used must not start a second run.
func TestAutopilotQuotaRequestKeySharedAcrossMeteredAndUnmeteredRuns(t *testing.T) {
	for _, action := range []entitlement.Action{entitlement.ActionObserve, entitlement.ActionEnforce} {
		t.Run(string(action), func(t *testing.T) {
			workspaceUUID := uuid.MustParse(testWorkspaceID)
			start := time.Now().UTC().Truncate(time.Second)
			end := start.Add(17 * time.Hour)
			limit := 5
			stub := entitlementtest.New()
			stub.Set(workspaceUUID, entitlement.GateAutopilotRuns, entitlement.Decision{
				Gate: entitlement.Gate{
					Action: action, Limit: &limit,
					PeriodStart: &start, PeriodEnd: &end, ResetAt: &end,
				},
				PolicyRevision: 3, SubscriptionVersion: 5,
			})
			priorProvider := testHandler.AutopilotService.Entitlements
			testHandler.AutopilotService.Entitlements = stub
			t.Cleanup(func() {
				testHandler.AutopilotService.Entitlements = priorProvider
				testPool.Exec(context.Background(), `DELETE FROM autopilot_quota_reservation WHERE workspace_id = $1`, testWorkspaceID)
				testPool.Exec(context.Background(), `DELETE FROM autopilot_quota_period WHERE workspace_id = $1`, testWorkspaceID)
			})

			agentID := createWebhookTestAgent(t, "Quota Key Agent "+string(action))
			autopilotID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
			dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE autopilot_run_id IN (SELECT id FROM autopilot_run WHERE autopilot_id = $1)`, autopilotID)
			dbfx.Cleanup(t, `DELETE FROM autopilot_run WHERE autopilot_id = $1`, autopilotID)
			taskID := callerTask(t, agentID, testUserID)

			asMember := func(key string) AutopilotRunResponse {
				t.Helper()
				r := newRequest("POST", "/api/autopilots/"+autopilotID+"/trigger", nil)
				r.Header.Set("Idempotency-Key", key)
				r = withURLParam(r, "id", autopilotID)
				var run AutopilotRunResponse
				testutil.Call(t, testHandler.TriggerAutopilot, r).Want(http.StatusOK).JSON(&run)
				return run
			}
			asAgent := func(key string) AutopilotRunResponse {
				t.Helper()
				r := newRequest("POST", "/api/autopilots/"+autopilotID+"/trigger?workspace_id="+testWorkspaceID, nil)
				r.Header.Set("Idempotency-Key", key)
				r.Header.Set("X-Actor-Source", "task_token")
				r.Header.Set("X-Agent-ID", agentID)
				r.Header.Set("X-Task-ID", taskID)
				r = withURLParam(r, "id", autopilotID)
				var run AutopilotRunResponse
				testutil.Call(t, testHandler.TriggerAutopilot, r).Want(http.StatusOK).JSON(&run)
				return run
			}
			tasksFor := func(runID string) int {
				t.Helper()
				var n int
				if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM agent_task_queue WHERE autopilot_run_id = $1`, runID).Scan(&n); err != nil {
					t.Fatalf("count tasks: %v", err)
				}
				return n
			}

			metered := asAgent("metered-first")
			if retried := asMember("metered-first"); retried.ID != metered.ID {
				t.Fatalf("member retry of a metered request = run %s, want the original run %s", retried.ID, metered.ID)
			}
			if n := tasksFor(metered.ID); n != 1 {
				t.Fatalf("metered request has %d tasks after a member retry, want 1", n)
			}

			unmetered := asMember("unmetered-first")
			if retried := asAgent("unmetered-first"); retried.ID != unmetered.ID {
				t.Fatalf("agent retry of an unmetered request = run %s, want the original run %s", retried.ID, unmetered.ID)
			}
			if n := tasksFor(unmetered.ID); n != 1 {
				t.Fatalf("unmetered request has %d tasks after an agent retry, want 1", n)
			}

			var runs int
			if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM autopilot_run WHERE autopilot_id = $1`, autopilotID).Scan(&runs); err != nil {
				t.Fatalf("count runs: %v", err)
			}
			if runs != 2 {
				t.Fatalf("autopilot has %d runs, want 2", runs)
			}
			var reserved int
			if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM autopilot_quota_reservation WHERE workspace_id = $1 AND state <> 'released'`, testWorkspaceID).Scan(&reserved); err != nil {
				t.Fatalf("count reservations: %v", err)
			}
			if reserved != 1 {
				t.Fatalf("workspace holds %d reservations, want only the agent's metered run", reserved)
			}
		})
	}
}

// TestAutopilotQuotaArchiveAndRuntimeRevocationReleaseReservations verifies the
// HTTP/handler paths for archiving an agent, revoking a member's shared runtime
// access (CancelNonOwnerTasksByRuntime), and removing a member from a workspace
// (CancelAgentTasksByRuntimeOrAgent / RetireMemberAssets): all three must mark
// linked run_only autopilot runs failed and release their quota reservations
// without relying on post-commit event listeners.
func TestAutopilotQuotaArchiveAndRuntimeRevocationReleaseReservations(t *testing.T) {
	ctx := context.Background()
	workspaceUUID := uuid.MustParse(testWorkspaceID)
	start := time.Now().UTC().Truncate(time.Second)
	end := start.Add(17 * time.Hour)
	limit := 20
	stub := entitlementtest.New()
	stub.Set(workspaceUUID, entitlement.GateAutopilotRuns, entitlement.Decision{
		Gate: entitlement.Gate{
			Action: entitlement.ActionEnforce, Limit: &limit,
			PeriodStart: &start, PeriodEnd: &end, ResetAt: &end,
		},
		PolicyRevision: 3, SubscriptionVersion: 5,
	})
	priorProvider := testHandler.AutopilotService.Entitlements
	testHandler.AutopilotService.Entitlements = stub
	t.Cleanup(func() {
		testHandler.AutopilotService.Entitlements = priorProvider
		testPool.Exec(context.Background(), `DELETE FROM autopilot_quota_reservation WHERE workspace_id = $1`, testWorkspaceID)
		testPool.Exec(context.Background(), `DELETE FROM autopilot_quota_period WHERE workspace_id = $1`, testWorkspaceID)
	})

	seedActiveMeteredRun := func(t *testing.T, autopilotID, agentID, runtimeID, originatorID, key string) (string, string) {
		t.Helper()
		var runID, taskID string
		if err := testPool.QueryRow(ctx, `
			WITH ids AS (
				SELECT gen_random_uuid() AS res_id, gen_random_uuid() AS run_id, gen_random_uuid() AS task_id
			),
			period AS (
				INSERT INTO autopilot_quota_period (workspace_id, period_start, period_end, reserved_count)
				VALUES ($1, $2, $3, 1)
				ON CONFLICT (workspace_id, period_start, period_end)
				DO UPDATE SET reserved_count = autopilot_quota_period.reserved_count + 1
			),
			res AS (
				INSERT INTO autopilot_quota_reservation (
					id, workspace_id, period_start, period_end, policy_revision,
					subscription_version, source, idempotency_key, state
				)
				SELECT res_id, $1, $2, $3, 3, 5, 'webhook', $4, 'reserved' FROM ids
			),
			run_row AS (
				INSERT INTO autopilot_run (id, autopilot_id, source, status, task_id, quota_reservation_id)
				SELECT run_id, $5, 'webhook', 'running', task_id, res_id FROM ids
				RETURNING id, task_id
			),
			task_row AS (
				INSERT INTO agent_task_queue (
					id, agent_id, runtime_id, status, priority, autopilot_run_id,
					originator_user_id, accountable_user_id, originator_source,
					trigger_evidence_kind, trigger_evidence_ref_id
				)
				SELECT task_id, $6, $7, 'queued', 0, run_id, $8, $8, 'direct_human', 'autopilot_run', run_id FROM ids
			)
			SELECT id::text, task_id::text FROM run_row
		`, testWorkspaceID, start, end, key, autopilotID, agentID, runtimeID, originatorID).Scan(&runID, &taskID); err != nil {
			t.Fatalf("seed active metered run (%s): %v", key, err)
		}
		return runID, taskID
	}

	assertRunFailedAndZeroReserved := func(t *testing.T, label, runID string) {
		t.Helper()
		var status string
		if err := testPool.QueryRow(ctx, `SELECT status FROM autopilot_run WHERE id = $1`, runID).Scan(&status); err != nil {
			t.Fatalf("%s: load run: %v", label, err)
		}
		if status != "failed" {
			t.Fatalf("%s: autopilot_run status = %q, want failed", label, status)
		}
		var reserved int64
		if err := testPool.QueryRow(ctx, `
			SELECT reserved_count FROM autopilot_quota_period
			WHERE workspace_id = $1 AND period_start = $2 AND period_end = $3
		`, testWorkspaceID, start, end).Scan(&reserved); err != nil {
			t.Fatalf("%s: load quota period: %v", label, err)
		}
		if reserved != 0 {
			t.Fatalf("%s: reserved_count = %d, want 0", label, reserved)
		}
	}

	// 1. ArchiveAgent cancels active tasks via CancelTasksForArchivedAgent (no task:cancelled for run_only).
	archiveAgentID := createWebhookTestAgent(t, "Quota Archive Agent")
	var archiveRuntimeID string
	if err := testPool.QueryRow(ctx, `SELECT runtime_id::text FROM agent WHERE id = $1`, archiveAgentID).Scan(&archiveRuntimeID); err != nil {
		t.Fatalf("load archive agent runtime: %v", err)
	}
	archiveAutopilotID := createWebhookTestAutopilot(t, archiveAgentID, "active", "run_only")
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE autopilot_run_id IN (SELECT id FROM autopilot_run WHERE autopilot_id = $1)`, archiveAutopilotID)
	dbfx.Cleanup(t, `DELETE FROM autopilot_run WHERE autopilot_id = $1`, archiveAutopilotID)
	archiveRunID, _ := seedActiveMeteredRun(t, archiveAutopilotID, archiveAgentID, archiveRuntimeID, testUserID, "handler-archive")

	archiveW := httptest.NewRecorder()
	testHandler.ArchiveAgent(archiveW, withURLParam(newRequest(http.MethodPost, "/api/agents/"+archiveAgentID+"/archive", nil), "id", archiveAgentID))
	if archiveW.Code != http.StatusOK {
		t.Fatalf("ArchiveAgent status = %d body=%s", archiveW.Code, archiveW.Body.String())
	}
	assertRunFailedAndZeroReserved(t, "ArchiveAgent", archiveRunID)

	// 2. Revoking shared runtime visibility cancels non-owner agent tasks via CancelNonOwnerTasksByRuntime.
	sharedRuntimeID, runtimeOwnerID, otherMemberID := runtimeVisibilityFixture(t)
	if _, err := testPool.Exec(ctx, `UPDATE agent_runtime SET visibility = 'public' WHERE id = $1`, sharedRuntimeID); err != nil {
		t.Fatalf("set runtime public: %v", err)
	}
	var nonOwnerAgentID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent (workspace_id, name, description, runtime_mode, runtime_config, runtime_id, visibility, max_concurrent_tasks, owner_id)
		VALUES ($1, 'Quota NonOwner Agent', '', 'local', '{}'::jsonb, $2, 'workspace', 1, $3)
		RETURNING id::text
	`, testWorkspaceID, sharedRuntimeID, otherMemberID).Scan(&nonOwnerAgentID); err != nil {
		t.Fatalf("create non-owner agent: %v", err)
	}
	dbfx.Cleanup(t, testutil.DeleteAgentByID, nonOwnerAgentID)
	nonOwnerAutopilotID := createWebhookTestAutopilot(t, nonOwnerAgentID, "active", "run_only")
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE autopilot_run_id IN (SELECT id FROM autopilot_run WHERE autopilot_id = $1)`, nonOwnerAutopilotID)
	dbfx.Cleanup(t, `DELETE FROM autopilot_run WHERE autopilot_id = $1`, nonOwnerAutopilotID)
	revokeRunID, revokeTaskID := seedActiveMeteredRun(t, nonOwnerAutopilotID, nonOwnerAgentID, sharedRuntimeID, otherMemberID, "handler-runtime-revoke")

	runtimePrivacyRequest(t, sharedRuntimeID, runtimeOwnerID, map[string]any{
		"expected_nonowner_agent_ids": []string{nonOwnerAgentID},
		"expected_task_ids":           []string{revokeTaskID},
	}).Want(http.StatusOK)
	assertRunFailedAndZeroReserved(t, "RevokeRuntimeWorkspaceAccess", revokeRunID)

	// 3. Removing a workspace member revokes their runtime via revokeAndRemoveMember (CancelAgentTasksByRuntimeOrAgent).
	var ownerAgentID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent (workspace_id, name, description, runtime_mode, runtime_config, runtime_id, visibility, max_concurrent_tasks, owner_id)
		VALUES ($1, 'Quota Member Owner Agent', '', 'local', '{}'::jsonb, $2, 'workspace', 1, $3)
		RETURNING id::text
	`, testWorkspaceID, sharedRuntimeID, runtimeOwnerID).Scan(&ownerAgentID); err != nil {
		t.Fatalf("create runtime owner agent: %v", err)
	}
	dbfx.Cleanup(t, testutil.DeleteAgentByID, ownerAgentID)
	ownerAutopilotID := createWebhookTestAutopilot(t, ownerAgentID, "active", "run_only")
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE autopilot_run_id IN (SELECT id FROM autopilot_run WHERE autopilot_id = $1)`, ownerAutopilotID)
	dbfx.Cleanup(t, `DELETE FROM autopilot_run WHERE autopilot_id = $1`, ownerAutopilotID)
	memberRevokeRunID, _ := seedActiveMeteredRun(t, ownerAutopilotID, ownerAgentID, sharedRuntimeID, runtimeOwnerID, "handler-member-revoke")

	var runtimeOwnerMemberID string
	if err := testPool.QueryRow(ctx, `SELECT id::text FROM member WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, runtimeOwnerID).Scan(&runtimeOwnerMemberID); err != nil {
		t.Fatalf("load runtime owner member id: %v", err)
	}
	if _, err := testHandler.revokeAndRemoveMember(ctx, parseUUID(testWorkspaceID), parseUUID(runtimeOwnerID), parseUUID(runtimeOwnerMemberID), parseUUID(testUserID)); err != nil {
		t.Fatalf("revokeAndRemoveMember: %v", err)
	}
	assertRunFailedAndZeroReserved(t, "revokeAndRemoveMember", memberRevokeRunID)
}
