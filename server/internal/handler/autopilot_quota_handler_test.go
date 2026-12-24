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
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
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
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`autopilot_run_id IN (SELECT id FROM autopilot_run WHERE autopilot_id = $1)`), autopilotID)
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
			dbfx.Cleanup(t, testutil.DeleteTasksWhere(`autopilot_run_id IN (SELECT id FROM autopilot_run WHERE autopilot_id = $1)`), autopilotID)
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
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`autopilot_run_id IN (SELECT id FROM autopilot_run WHERE autopilot_id = $1)`), archiveAutopilotID)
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
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`autopilot_run_id IN (SELECT id FROM autopilot_run WHERE autopilot_id = $1)`), nonOwnerAutopilotID)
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
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`autopilot_run_id IN (SELECT id FROM autopilot_run WHERE autopilot_id = $1)`), ownerAutopilotID)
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

// TestRevokeAndRemoveMemberConcurrentCompletionNoDeadlock reproduces the
// cross-batch lock inversion in revokeAndRemoveMember:
//   - Departing member has metered task A on their own runtime (cancelled in
//     batch 1 by CancelAgentTasksByRuntimeOrAgent) and metered task B on a
//     colleague's runtime in the same billing period (cancelled in batch 2 by
//     RetireMemberAssets -> CancelAgentTasksStartedByMember), plus metered
//     task C cancelled in batch 2.
//   - A concurrent completion transaction holds the row lock on task B while
//     revokeAndRemoveMember cancels task A and blocks waiting for task B.
//   - Only after revokeAndRemoveMember is blocked on task B does the
//     completion transaction settle task B (locking autopilot_quota_period).
//
// If batch 1 had already locked autopilot_quota_period before batch 2 tried to
// lock task B, PostgreSQL would abort one transaction with SQLSTATE 40P01.
// Deferring SettleAutopilotRunsForTerminalTasks until all cancellation batches
// finish preserves the canonical agent_task_queue -> autopilot_quota_period
// lock order.
func TestRevokeAndRemoveMemberConcurrentCompletionNoDeadlock(t *testing.T) {
	ctx := t.Context()
	start := time.Now().UTC().Truncate(time.Second)
	end := start.Add(17 * time.Hour)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM autopilot_quota_reservation WHERE workspace_id = $1`, testWorkspaceID)
		testPool.Exec(context.Background(), `DELETE FROM autopilot_quota_period WHERE workspace_id = $1`, testWorkspaceID)
	})

	// Create departing member + colleague member.
	var departingUserID, departingMemberID, colleagueUserID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO "user" (name, email) VALUES ('Departing Deadlock User', $1) RETURNING id::text
	`, "departing-deadlock-"+uuid.NewString()+"@multica.test").Scan(&departingUserID); err != nil {
		t.Fatalf("create departing user: %v", err)
	}
	dbfx.Cleanup(t, testutil.DeleteUserByID, departingUserID)
	if err := testPool.QueryRow(ctx, `
		INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'member') RETURNING id::text
	`, testWorkspaceID, departingUserID).Scan(&departingMemberID); err != nil {
		t.Fatalf("create departing member: %v", err)
	}
	dbfx.Cleanup(t, `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, departingUserID)

	if err := testPool.QueryRow(ctx, `
		INSERT INTO "user" (name, email) VALUES ('Colleague Deadlock User', $1) RETURNING id::text
	`, "colleague-deadlock-"+uuid.NewString()+"@multica.test").Scan(&colleagueUserID); err != nil {
		t.Fatalf("create colleague user: %v", err)
	}
	dbfx.Cleanup(t, testutil.DeleteUserByID, colleagueUserID)
	if _, err := testPool.Exec(ctx, `
		INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'member')
	`, testWorkspaceID, colleagueUserID); err != nil {
		t.Fatalf("create colleague member: %v", err)
	}
	dbfx.Cleanup(t, `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, colleagueUserID)

	// Runtime 1 owned by departing member; Runtime 2 owned by colleague (public).
	var ownRuntimeID, colleagueRuntimeID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_runtime (workspace_id, name, runtime_mode, provider, status, owner_id, visibility, device_info, metadata, last_seen_at)
		VALUES ($1, 'Departing Own RT', 'local', 'claude', 'online', $2, 'private', '{}'::jsonb, '{}'::jsonb, now())
		RETURNING id::text
	`, testWorkspaceID, departingUserID).Scan(&ownRuntimeID); err != nil {
		t.Fatalf("create own runtime: %v", err)
	}
	dbfx.Cleanup(t, testutil.DeleteRuntimeByID, ownRuntimeID)

	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_runtime (workspace_id, name, runtime_mode, provider, status, owner_id, visibility, device_info, metadata, last_seen_at)
		VALUES ($1, 'Colleague Shared RT', 'local', 'claude', 'online', $2, 'public', '{}'::jsonb, '{}'::jsonb, now())
		RETURNING id::text
	`, testWorkspaceID, colleagueUserID).Scan(&colleagueRuntimeID); err != nil {
		t.Fatalf("create colleague runtime: %v", err)
	}
	dbfx.Cleanup(t, testutil.DeleteRuntimeByID, colleagueRuntimeID)

	var ownAgentID, colleagueAgentID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent (workspace_id, name, description, runtime_mode, runtime_config, runtime_id, visibility, max_concurrent_tasks, owner_id)
		VALUES ($1, $2, '', 'local', '{}'::jsonb, $3, 'workspace', 4, $4)
		RETURNING id::text
	`, testWorkspaceID, "Departing Own Agent "+uuid.NewString()[:8], ownRuntimeID, departingUserID).Scan(&ownAgentID); err != nil {
		t.Fatalf("create own agent: %v", err)
	}
	dbfx.Cleanup(t, testutil.DeleteAgentByID, ownAgentID)

	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent (workspace_id, name, description, runtime_mode, runtime_config, runtime_id, visibility, max_concurrent_tasks, owner_id)
		VALUES ($1, $2, '', 'local', '{}'::jsonb, $3, 'workspace', 4, $4)
		RETURNING id::text
	`, testWorkspaceID, "Colleague Agent "+uuid.NewString()[:8], colleagueRuntimeID, colleagueUserID).Scan(&colleagueAgentID); err != nil {
		t.Fatalf("create colleague agent: %v", err)
	}
	dbfx.Cleanup(t, testutil.DeleteAgentByID, colleagueAgentID)

	ownAPID := createWebhookTestAutopilot(t, ownAgentID, "active", "run_only")
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`autopilot_run_id IN (SELECT id FROM autopilot_run WHERE autopilot_id = $1)`), ownAPID)
	dbfx.Cleanup(t, `DELETE FROM autopilot_run WHERE autopilot_id = $1`, ownAPID)

	colleagueAPID := createWebhookTestAutopilot(t, colleagueAgentID, "active", "run_only")
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`autopilot_run_id IN (SELECT id FROM autopilot_run WHERE autopilot_id = $1)`), colleagueAPID)
	dbfx.Cleanup(t, `DELETE FROM autopilot_run WHERE autopilot_id = $1`, colleagueAPID)

	seedTask := func(autopilotID, agentID, runtimeID, originatorID, status, key string) (runID, taskID, resID string) {
		t.Helper()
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
				RETURNING id, task_id, quota_reservation_id
			),
			task_row AS (
				INSERT INTO agent_task_queue (
					id, agent_id, runtime_id, status, priority, autopilot_run_id, started_at,
					originator_user_id, accountable_user_id, originator_source,
					trigger_evidence_kind, trigger_evidence_ref_id
				)
				SELECT task_id, $6, $7, $8, 0, run_id,
				       CASE WHEN $8 = 'running' THEN now() ELSE NULL END,
				       $9, $9, 'direct_human', 'autopilot_run', run_id
				FROM ids
			)
			SELECT id::text, task_id::text, quota_reservation_id::text FROM run_row
		`, testWorkspaceID, start, end, key, autopilotID, agentID, runtimeID, status, originatorID).Scan(&runID, &taskID, &resID); err != nil {
			t.Fatalf("seed task %s: %v", key, err)
		}
		return runID, taskID, resID
	}

	// Task A on departing member's own runtime (batch 1).
	runA, _, resA := seedTask(ownAPID, ownAgentID, ownRuntimeID, departingUserID, "queued", "deadlock-task-A")
	// Task B started by departing member on colleague's runtime (batch 2), currently running.
	runB, taskB, resB := seedTask(colleagueAPID, colleagueAgentID, colleagueRuntimeID, departingUserID, "running", "deadlock-task-B")
	// Task C started by departing member on colleague's runtime (batch 2), queued.
	runC, _, resC := seedTask(colleagueAPID, colleagueAgentID, colleagueRuntimeID, departingUserID, "queued", "deadlock-task-C")

	// Start completion tx for task B and hold task B's row lock BEFORE
	// revokeAndRemoveMember starts.
	txB, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin txB: %v", err)
	}
	defer txB.Rollback(ctx)
	var txBPID int32
	if err := txB.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&txBPID); err != nil {
		t.Fatalf("txB backend pid: %v", err)
	}
	qtxB := testHandler.Queries.WithTx(txB)
	completedB, err := qtxB.CompleteAgentTask(ctx, db.CompleteAgentTaskParams{
		ID:     parseUUID(taskB),
		Result: []byte(`{"output":"done"}`),
	})
	if err != nil {
		t.Fatalf("txB CompleteAgentTask: %v", err)
	}

	// Launch revokeAndRemoveMember concurrently; it cancels task A (batch 1)
	// and then blocks in RetireMemberAssets waiting for txB's lock on task B.
	revokeErrCh := make(chan error, 1)
	go func() {
		_, rerr := testHandler.revokeAndRemoveMember(
			ctx, parseUUID(testWorkspaceID), parseUUID(departingUserID), parseUUID(departingMemberID), parseUUID(testUserID),
		)
		revokeErrCh <- rerr
	}()

	// Deterministic barrier: wait until revokeAndRemoveMember is actively
	// blocked by txBPID (proving batch 1 already ran and batch 2 is waiting on B).
	// Bounded by t.Context() / go test -timeout rather than a short wall-clock
	// deadline (AGENTS.md).
	for {
		select {
		case rerr := <-revokeErrCh:
			t.Fatalf("revokeAndRemoveMember returned before blocking on task B: err=%v", rerr)
		case <-ctx.Done():
			t.Fatalf("context ended waiting for revokeAndRemoveMember to block on task B: %v", ctx.Err())
		default:
		}
		var blocked bool
		if err := testPool.QueryRow(ctx, `
			SELECT EXISTS (
				SELECT 1 FROM pg_stat_activity
				WHERE datname = current_database()
				  AND $1 = ANY(pg_blocking_pids(pid))
			)
		`, txBPID).Scan(&blocked); err != nil {
			t.Fatalf("check pg_blocking_pids: %v", err)
		}
		if blocked {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Now txB settles task B (locking autopilot_quota_period) while
	// revokeAndRemoveMember is blocked on task B. Without deferred settlement,
	// this deadlocks (40P01).
	if err := service.SettleTerminalTaskState(ctx, qtxB, completedB); err != nil {
		t.Fatalf("txB SettleTerminalTaskState deadlocked or failed: %v", err)
	}
	if err := txB.Commit(ctx); err != nil {
		t.Fatalf("commit txB: %v", err)
	}

	select {
	case rerr := <-revokeErrCh:
		if rerr != nil {
			t.Fatalf("revokeAndRemoveMember deadlocked or failed: %v", rerr)
		}
	case <-ctx.Done():
		t.Fatalf("context ended waiting for revokeAndRemoveMember after txB committed: %v", ctx.Err())
	}

	// Verify final statuses and quota counters: A & C failed/released, B completed/consumed.
	checkRunAndRes := func(label, runID, wantRunStatus, resID, wantResState string) {
		t.Helper()
		var gotRunStatus, gotResState string
		if err := testPool.QueryRow(ctx, `SELECT status FROM autopilot_run WHERE id = $1`, runID).Scan(&gotRunStatus); err != nil {
			t.Fatalf("%s: load run: %v", label, err)
		}
		if gotRunStatus != wantRunStatus {
			t.Fatalf("%s: run status = %q, want %q", label, gotRunStatus, wantRunStatus)
		}
		if err := testPool.QueryRow(ctx, `SELECT state FROM autopilot_quota_reservation WHERE id = $1`, resID).Scan(&gotResState); err != nil {
			t.Fatalf("%s: load reservation: %v", label, err)
		}
		if gotResState != wantResState {
			t.Fatalf("%s: reservation state = %q, want %q", label, gotResState, wantResState)
		}
	}
	checkRunAndRes("task A (own runtime)", runA, "failed", resA, "released")
	checkRunAndRes("task B (completed concurrently)", runB, "completed", resB, "consumed")
	checkRunAndRes("task C (colleague runtime)", runC, "failed", resC, "released")

	var usedCount, reservedCount int64
	if err := testPool.QueryRow(ctx, `
		SELECT used_count, reserved_count FROM autopilot_quota_period
		WHERE workspace_id = $1 AND period_start = $2 AND period_end = $3
	`, testWorkspaceID, start, end).Scan(&usedCount, &reservedCount); err != nil {
		t.Fatalf("load quota period: %v", err)
	}
	if usedCount != 1 || reservedCount != 0 {
		t.Fatalf("quota period used=%d reserved=%d, want used=1 reserved=0", usedCount, reservedCount)
	}
}

// TestRevokeAndRemoveMemberAndRevokeRuntimeAccessNoDeadlock reproduces the
// autopilot <-> autopilot_quota_period lock inversion between concurrent
// member removal and standalone shared-runtime access revocation:
//   - Member removal cancels task A (period P), pauses sharedAutopilot via
//     PauseAutopilotsByCreator, and settles period P before commit.
//   - Standalone RevokeRuntimeWorkspaceAccess cancels task B (same period P),
//     unbinds nonOwnerAgent, pauses sharedAutopilot via
//     PauseAutopilotsByUnboundAgents, and settles period P after pausing.
//
// Holding a row lock on sharedAutopilot until both operations block on their
// respective autopilot pause statements deterministically reproduces the
// 40P01 cycle if standalone revocation locked autopilot_quota_period before
// PauseAutopilotsByUnboundAgents.
func TestRevokeAndRemoveMemberAndRevokeRuntimeAccessNoDeadlock(t *testing.T) {
	ctx := t.Context()
	start := time.Now().UTC().Truncate(time.Second)
	end := start.Add(17 * time.Hour)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM autopilot_quota_reservation WHERE workspace_id = $1`, testWorkspaceID)
		testPool.Exec(context.Background(), `DELETE FROM autopilot_quota_period WHERE workspace_id = $1`, testWorkspaceID)
	})

	createMember := func(prefix string) (userID, memberID string) {
		t.Helper()
		if err := testPool.QueryRow(ctx, `
			INSERT INTO "user" (name, email) VALUES ($1, $2) RETURNING id::text
		`, prefix, prefix+"-"+uuid.NewString()+"@multica.test").Scan(&userID); err != nil {
			t.Fatalf("create %s user: %v", prefix, err)
		}
		dbfx.Cleanup(t, testutil.DeleteUserByID, userID)
		if err := testPool.QueryRow(ctx, `
			INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'member') RETURNING id::text
		`, testWorkspaceID, userID).Scan(&memberID); err != nil {
			t.Fatalf("create %s member: %v", prefix, err)
		}
		dbfx.Cleanup(t, `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, userID)
		return userID, memberID
	}

	departingUserID, departingMemberID := createMember("departing-ap-deadlock")
	rtOwnerUserID, _ := createMember("rtowner-ap-deadlock")
	nonOwnerUserID, _ := createMember("nonowner-ap-deadlock")

	var ownRuntimeID, sharedRuntimeID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_runtime (workspace_id, name, runtime_mode, provider, status, owner_id, visibility, device_info, metadata, last_seen_at)
		VALUES ($1, 'Departing Own RT 2', 'local', 'claude', 'online', $2, 'private', '{}'::jsonb, '{}'::jsonb, now())
		RETURNING id::text
	`, testWorkspaceID, departingUserID).Scan(&ownRuntimeID); err != nil {
		t.Fatalf("create own runtime: %v", err)
	}
	dbfx.Cleanup(t, testutil.DeleteRuntimeByID, ownRuntimeID)

	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_runtime (workspace_id, name, runtime_mode, provider, status, owner_id, visibility, device_info, metadata, last_seen_at)
		VALUES ($1, 'Shared Public RT', 'local', 'claude', 'online', $2, 'public', '{}'::jsonb, '{}'::jsonb, now())
		RETURNING id::text
	`, testWorkspaceID, rtOwnerUserID).Scan(&sharedRuntimeID); err != nil {
		t.Fatalf("create shared runtime: %v", err)
	}
	dbfx.Cleanup(t, testutil.DeleteRuntimeByID, sharedRuntimeID)

	var ownAgentID, nonOwnerAgentID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent (workspace_id, name, description, runtime_mode, runtime_config, runtime_id, visibility, max_concurrent_tasks, owner_id)
		VALUES ($1, $2, '', 'local', '{}'::jsonb, $3, 'workspace', 4, $4)
		RETURNING id::text
	`, testWorkspaceID, "Departing Agent "+uuid.NewString()[:8], ownRuntimeID, departingUserID).Scan(&ownAgentID); err != nil {
		t.Fatalf("create own agent: %v", err)
	}
	dbfx.Cleanup(t, testutil.DeleteAgentByID, ownAgentID)

	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent (workspace_id, name, description, runtime_mode, runtime_config, runtime_id, visibility, max_concurrent_tasks, owner_id)
		VALUES ($1, $2, '', 'local', '{}'::jsonb, $3, 'workspace', 4, $4)
		RETURNING id::text
	`, testWorkspaceID, "NonOwner Agent "+uuid.NewString()[:8], sharedRuntimeID, nonOwnerUserID).Scan(&nonOwnerAgentID); err != nil {
		t.Fatalf("create non-owner agent: %v", err)
	}
	dbfx.Cleanup(t, testutil.DeleteAgentByID, nonOwnerAgentID)

	// sharedAutopilot is created by departingUser AND assigned to nonOwnerAgent
	// (which runs on sharedRuntime), so both member removal and standalone
	// runtime access revocation must pause it.
	var ownAPID, sharedAPID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO autopilot (workspace_id, title, assignee_type, assignee_id, status, execution_mode, created_by_type, created_by_id)
		VALUES ($1, 'Own AP', 'agent', $2, 'active', 'run_only', 'member', $3)
		RETURNING id::text
	`, testWorkspaceID, ownAgentID, departingUserID).Scan(&ownAPID); err != nil {
		t.Fatalf("create own autopilot: %v", err)
	}
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`autopilot_run_id IN (SELECT id FROM autopilot_run WHERE autopilot_id = $1)`), ownAPID)
	dbfx.Cleanup(t, `DELETE FROM autopilot_run WHERE autopilot_id = $1`, ownAPID)
	dbfx.Cleanup(t, testutil.DeleteAutopilotByID, ownAPID)

	if err := testPool.QueryRow(ctx, `
		INSERT INTO autopilot (workspace_id, title, assignee_type, assignee_id, status, execution_mode, created_by_type, created_by_id)
		VALUES ($1, 'Shared Contended AP', 'agent', $2, 'active', 'run_only', 'member', $3)
		RETURNING id::text
	`, testWorkspaceID, nonOwnerAgentID, departingUserID).Scan(&sharedAPID); err != nil {
		t.Fatalf("create shared autopilot: %v", err)
	}
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`autopilot_run_id IN (SELECT id FROM autopilot_run WHERE autopilot_id = $1)`), sharedAPID)
	dbfx.Cleanup(t, `DELETE FROM autopilot_run WHERE autopilot_id = $1`, sharedAPID)
	dbfx.Cleanup(t, testutil.DeleteAutopilotByID, sharedAPID)

	seedQueued := func(autopilotID, agentID, runtimeID, originatorID, key string) (runID, taskID, resID string) {
		t.Helper()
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
				RETURNING id, task_id, quota_reservation_id
			),
			task_row AS (
				INSERT INTO agent_task_queue (
					id, agent_id, runtime_id, status, priority, autopilot_run_id,
					originator_user_id, accountable_user_id, originator_source,
					trigger_evidence_kind, trigger_evidence_ref_id
				)
				SELECT task_id, $6, $7, 'queued', 0, run_id, $8, $8, 'direct_human', 'autopilot_run', run_id FROM ids
			)
			SELECT id::text, task_id::text, quota_reservation_id::text FROM run_row
		`, testWorkspaceID, start, end, key, autopilotID, agentID, runtimeID, originatorID).Scan(&runID, &taskID, &resID); err != nil {
			t.Fatalf("seed queued task %s: %v", key, err)
		}
		return runID, taskID, resID
	}

	// Task A cancelled by member removal; Task B cancelled by standalone runtime
	// access revocation (originator is nonOwnerUser so member removal does not
	// touch Task B). Both draw from the same quota period.
	runA, _, resA := seedQueued(ownAPID, ownAgentID, ownRuntimeID, departingUserID, "ap-deadlock-A")
	runB, taskB, resB := seedQueued(sharedAPID, nonOwnerAgentID, sharedRuntimeID, nonOwnerUserID, "ap-deadlock-B")

	// Hold a FOR UPDATE row lock on sharedAutopilot so both concurrent
	// operations deterministically reach their autopilot-pause step before
	// either can proceed.
	holdTx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin holdTx: %v", err)
	}
	defer holdTx.Rollback(ctx)
	var holdPID int32
	if err := holdTx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&holdPID); err != nil {
		t.Fatalf("holdTx pid: %v", err)
	}
	var lockedID string
	if err := holdTx.QueryRow(ctx, `SELECT id::text FROM autopilot WHERE id = $1 FOR UPDATE`, sharedAPID).Scan(&lockedID); err != nil {
		t.Fatalf("lock sharedAutopilot: %v", err)
	}

	memberErrCh := make(chan error, 1)
	go func() {
		_, rerr := testHandler.revokeAndRemoveMember(
			ctx, parseUUID(testWorkspaceID), parseUUID(departingUserID), parseUUID(departingMemberID), parseUUID(testUserID),
		)
		memberErrCh <- rerr
	}()

	waitBlockedCount := func(want int, label string) {
		t.Helper()
		for {
			select {
			case err := <-memberErrCh:
				t.Fatalf("revokeAndRemoveMember returned early while waiting for %s: err=%v", label, err)
			case <-ctx.Done():
				t.Fatalf("context ended waiting for %s: %v", label, ctx.Err())
			default:
			}
			var count int
			if err := testPool.QueryRow(ctx, `
				SELECT count(*) FROM pg_stat_activity
				WHERE datname = current_database()
				  AND $1 = ANY(pg_blocking_pids(pid))
			`, holdPID).Scan(&count); err != nil {
				t.Fatalf("check pg_blocking_pids (%s): %v", label, err)
			}
			if count >= want {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	// First let member removal block on PauseAutopilotsByCreator(sharedAutopilot).
	waitBlockedCount(1, "member removal to block on sharedAutopilot")

	// Now launch standalone RevokeRuntimeWorkspaceAccess and wait until it also
	// blocks on PauseAutopilotsByUnboundAgents(sharedAutopilot).
	type revokeHTTPRes struct {
		code int
		body string
	}
	revokeResCh := make(chan revokeHTTPRes, 1)
	go func() {
		req := newRequestAs(rtOwnerUserID, http.MethodPost, "/api/runtimes/"+sharedRuntimeID+"/revoke-workspace-access", map[string]any{
			"expected_nonowner_agent_ids": []string{nonOwnerAgentID},
			"expected_task_ids":           []string{taskB},
		})
		req = testutil.WithURLParams(req.WithContext(ctx), "runtimeId", sharedRuntimeID)
		w := httptest.NewRecorder()
		testHandler.RevokeRuntimeWorkspaceAccess(w, req)
		revokeResCh <- revokeHTTPRes{code: w.Code, body: w.Body.String()}
	}()

	for {
		select {
		case err := <-memberErrCh:
			t.Fatalf("revokeAndRemoveMember returned early before runtime revocation blocked: err=%v", err)
		case res := <-revokeResCh:
			t.Fatalf("RevokeRuntimeWorkspaceAccess returned early before blocking on sharedAutopilot: status=%d body=%s", res.code, res.body)
		case <-ctx.Done():
			t.Fatalf("context ended waiting for both operations to block on sharedAutopilot: %v", ctx.Err())
		default:
		}
		// Walk pg_blocking_pids transitively: in PostgreSQL, the first waiter on
		// a FOR UPDATE row blocks on holdPID's transactionid lock while the
		// second waiter blocks on the first waiter's tuple lock.
		var count int
		if err := testPool.QueryRow(ctx, `
			WITH RECURSIVE blocked AS (
				SELECT pid FROM pg_stat_activity
				WHERE datname = current_database()
				  AND $1 = ANY(pg_blocking_pids(pid))
				UNION
				SELECT a.pid FROM pg_stat_activity a
				JOIN blocked b ON b.pid = ANY(pg_blocking_pids(a.pid))
				WHERE a.datname = current_database()
			)
			SELECT count(*) FROM blocked
		`, holdPID).Scan(&count); err != nil {
			t.Fatalf("check pg_blocking_pids (both): %v", err)
		}
		if count >= 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Release sharedAutopilot; both transactions must complete cleanly with no 40P01.
	if err := holdTx.Rollback(ctx); err != nil {
		t.Fatalf("release holdTx: %v", err)
	}

	select {
	case err := <-memberErrCh:
		if err != nil {
			t.Fatalf("revokeAndRemoveMember deadlocked or failed: %v", err)
		}
	case <-ctx.Done():
		t.Fatalf("context ended waiting for revokeAndRemoveMember: %v", ctx.Err())
	}
	select {
	case res := <-revokeResCh:
		if res.code != http.StatusOK {
			t.Fatalf("RevokeRuntimeWorkspaceAccess deadlocked or failed: status=%d body=%s", res.code, res.body)
		}
	case <-ctx.Done():
		t.Fatalf("context ended waiting for RevokeRuntimeWorkspaceAccess: %v", ctx.Err())
	}

	for label, pair := range map[string][2]string{
		"task A (member removal)":     {runA, resA},
		"task B (runtime revocation)": {runB, resB},
	} {
		var runStatus, resState string
		if err := testPool.QueryRow(ctx, `SELECT status FROM autopilot_run WHERE id = $1`, pair[0]).Scan(&runStatus); err != nil {
			t.Fatalf("%s: load run: %v", label, err)
		}
		if err := testPool.QueryRow(ctx, `SELECT state FROM autopilot_quota_reservation WHERE id = $1`, pair[1]).Scan(&resState); err != nil {
			t.Fatalf("%s: load reservation: %v", label, err)
		}
		if runStatus != "failed" || resState != "released" {
			t.Fatalf("%s: run=%q res=%q, want failed/released", label, runStatus, resState)
		}
	}
	var apStatus string
	if err := testPool.QueryRow(ctx, `SELECT status FROM autopilot WHERE id = $1`, sharedAPID).Scan(&apStatus); err != nil {
		t.Fatalf("load sharedAutopilot status: %v", err)
	}
	if apStatus != "paused" {
		t.Fatalf("sharedAutopilot status = %q, want paused", apStatus)
	}
	var usedCount, reservedCount int64
	if err := testPool.QueryRow(ctx, `
		SELECT used_count, reserved_count FROM autopilot_quota_period
		WHERE workspace_id = $1 AND period_start = $2 AND period_end = $3
	`, testWorkspaceID, start, end).Scan(&usedCount, &reservedCount); err != nil {
		t.Fatalf("load quota period: %v", err)
	}
	if usedCount != 0 || reservedCount != 0 {
		t.Fatalf("quota period used=%d reserved=%d, want 0/0", usedCount, reservedCount)
	}
}

// One refused run is announced to the admins and to the autopilot's creator.
// Whoever catches it up, however many of them do, it runs once.
func TestAutopilotQuotaMissedRunIsCaughtUpOnceAcrossRecipients(t *testing.T) {
	ctx := context.Background()
	start := time.Now().UTC().Truncate(time.Second)
	end := start.Add(17 * time.Hour)
	limit := 0
	stub := entitlementtest.New()
	stub.Set(uuid.MustParse(testWorkspaceID), entitlement.GateAutopilotRuns, entitlement.Decision{
		Gate: entitlement.Gate{
			Action: entitlement.ActionEnforce, Limit: &limit,
			PeriodStart: &start, PeriodEnd: &end, ResetAt: &end,
			Notifications: &entitlement.NotificationPolicy{OnRejection: entitlement.NotificationFirstRejectionPerLimit},
		},
		PolicyRevision: 3, SubscriptionVersion: 5,
	})
	priorProvider := testHandler.AutopilotService.Entitlements
	testHandler.AutopilotService.Entitlements = stub
	t.Cleanup(func() {
		testHandler.AutopilotService.Entitlements = priorProvider
		testPool.Exec(ctx, `DELETE FROM inbox_item WHERE workspace_id = $1 AND type = 'autopilot_quota_exceeded'`, testWorkspaceID)
		testPool.Exec(ctx, `DELETE FROM autopilot_quota_period WHERE workspace_id = $1`, testWorkspaceID)
	})

	agentID := createWebhookTestAgent(t, "Quota Catch-up Agent")
	if _, err := testPool.Exec(ctx, `UPDATE agent SET visibility = 'workspace', permission_mode = 'public_to' WHERE id = $1`, agentID); err != nil {
		t.Fatalf("share agent: %v", err)
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO agent_invocation_target (agent_id, target_type, target_id) VALUES ($1, 'workspace', $2)`, agentID, testWorkspaceID); err != nil {
		t.Fatalf("let the workspace run the agent: %v", err)
	}
	autopilotID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	creatorID, _ := createEphemeralMember(t, testWorkspaceID, "quota-creator", "member")
	if _, err := testPool.Exec(ctx, `UPDATE autopilot SET created_by_id = $2 WHERE id = $1`, autopilotID, creatorID); err != nil {
		t.Fatalf("set creator: %v", err)
	}
	triggerID := dbfx.Insert(t, "autopilot_trigger", testutil.Cols{
		"autopilot_id": autopilotID, "kind": "schedule", "enabled": true, "cron_expression": "0 9 * * *",
		"created_by_type": "member", "created_by_id": creatorID,
	})
	dbfx.Cleanup(t, testutil.DeleteTasksWhere(`autopilot_run_id IN (SELECT id FROM autopilot_run WHERE autopilot_id = $1)`), autopilotID)
	dbfx.Cleanup(t, `DELETE FROM autopilot_run WHERE autopilot_id = $1`, autopilotID)

	autopilot, err := testHandler.Queries.GetAutopilot(ctx, parseUUID(autopilotID))
	if err != nil {
		t.Fatalf("load autopilot: %v", err)
	}
	missed, err := testHandler.AutopilotService.DispatchAutopilot(ctx, autopilot, parseUUID(triggerID), "schedule", nil)
	if err != nil || missed.ReasonCode.String != "quota_exceeded" {
		t.Fatalf("scheduled run = %+v, %v; want it refused by the quota", missed, err)
	}

	rejectionID := func(userID string) string {
		t.Helper()
		var id string
		if err := testPool.QueryRow(ctx, `
			SELECT COALESCE(details->>'rejection_id', '') FROM inbox_item
			WHERE recipient_id = $1 AND type = 'autopilot_quota_exceeded' AND details->>'autopilot_id' = $2`,
			userID, autopilotID).Scan(&id); err != nil {
			t.Fatalf("load notice of %s: %v", userID, err)
		}
		return id
	}
	runNow := func(userID, rejection string) AutopilotRunResponse {
		t.Helper()
		r := newRequestAs(userID, "POST", "/api/autopilots/"+autopilotID+"/trigger", nil)
		r.Header.Set("Idempotency-Key", "missed-run:"+rejection)
		r = withURLParam(r, "id", autopilotID)
		var run AutopilotRunResponse
		testutil.Call(t, testHandler.TriggerAutopilot, r).Want(http.StatusOK).JSON(&run)
		return run
	}

	adminNotice, creatorNotice := rejectionID(testUserID), rejectionID(creatorID)
	if adminNotice == "" || adminNotice != creatorNotice {
		t.Fatalf("rejection IDs = %q and %q, want one shared by every recipient", adminNotice, creatorNotice)
	}
	first := runNow(testUserID, adminNotice)
	if first.Status != "running" {
		t.Fatalf("catch-up = %s (%s), want running", first.Status, derefStr(first.ReasonCode))
	}
	if second := runNow(creatorID, creatorNotice); second.ID != first.ID {
		t.Fatalf("second recipient started run %s, want %s reused", second.ID, first.ID)
	}
	var tasks int
	if err := testPool.QueryRow(ctx, `
		SELECT count(*) FROM agent_task_queue
		WHERE autopilot_run_id IN (SELECT id FROM autopilot_run WHERE autopilot_id = $1)`, autopilotID).Scan(&tasks); err != nil {
		t.Fatalf("count tasks: %v", err)
	}
	if tasks != 1 {
		t.Fatalf("missed run created %d tasks, want 1", tasks)
	}
}

// Deleting the issue a run created clears the run's links and its tasks, but the
// request did run: repeating it must not file the issue again. A request that
// was refused may be repeated, and then runs.
func TestRunNowKeyOutlivesTheIssueItsRunCreated(t *testing.T) {
	ctx := context.Background()
	agentID := createWebhookTestAgent(t, "Run Key Agent")
	setup := func(t *testing.T) (press func(key string) AutopilotRunResponse, deleteIssue func(id *string), counts func() [3]int) {
		autopilotID := createWebhookTestAutopilot(t, agentID, "active", "create_issue")
		dbfx.Cleanup(t, `DELETE FROM autopilot_run WHERE autopilot_id = $1`, autopilotID)
		dbfx.Cleanup(t, `DELETE FROM issue WHERE origin_type = 'autopilot' AND origin_id = $1`, autopilotID)
		dbfx.Cleanup(t, testutil.DeleteTasksWhere(`issue_id IN (SELECT id FROM issue WHERE origin_type = 'autopilot' AND origin_id = $1)`), autopilotID)
		press = func(key string) AutopilotRunResponse {
			t.Helper()
			r := newRequest("POST", "/api/autopilots/"+autopilotID+"/trigger", nil)
			r.Header.Set("Idempotency-Key", key)
			r = withURLParam(r, "id", autopilotID)
			var run AutopilotRunResponse
			testutil.Call(t, testHandler.TriggerAutopilot, r).Want(http.StatusOK).JSON(&run)
			return run
		}
		deleteIssue = func(id *string) {
			t.Helper()
			if id == nil {
				t.Fatal("run created no issue")
			}
			r := withURLParam(newRequest("DELETE", "/api/issues/"+*id, nil), "id", *id)
			testutil.Call(t, testHandler.DeleteIssue, r).Want(http.StatusNoContent)
		}
		counts = func() (n [3]int) {
			t.Helper()
			if err := testPool.QueryRow(ctx, `
				SELECT (SELECT count(*) FROM autopilot_run WHERE autopilot_id = $1),
				       (SELECT count(*) FROM issue WHERE origin_type = 'autopilot' AND origin_id = $1),
				       (SELECT count(*) FROM agent_task_queue t JOIN issue i ON i.id = t.issue_id
				        WHERE i.origin_type = 'autopilot' AND i.origin_id = $1)`, autopilotID).Scan(&n[0], &n[1], &n[2]); err != nil {
				t.Fatalf("count runs, issues and tasks: %v", err)
			}
			return n
		}
		return press, deleteIssue, counts
	}

	for name, key := range map[string]string{"missed run": "missed-run:" + uuid.NewString(), "run now": uuid.NewString()} {
		t.Run(name, func(t *testing.T) {
			press, deleteIssue, counts := setup(t)
			first := press(key)
			if got := counts(); got != [3]int{1, 1, 1} {
				t.Fatalf("runs, issues, tasks after the press = %v, want one of each", got)
			}
			deleteIssue(first.IssueID)
			if again := press(key); again.ID != first.ID || again.Status != "failed" {
				t.Fatalf("repeated press = run %s (%s), want the original %s, failed by the deletion", again.ID, again.Status, first.ID)
			}
			if got := counts(); got != [3]int{1, 0, 0} {
				t.Fatalf("runs, issues, tasks after the repeat = %v, want only the original run", got)
			}
		})
	}

	t.Run("refused", func(t *testing.T) {
		press, deleteIssue, _ := setup(t)
		blocking := press(uuid.NewString())
		key := "missed-run:" + uuid.NewString()
		refused := press(key) // the first press just filed the same issue
		if refused.Status != "skipped" {
			t.Fatalf("second press = %s, want it refused as a duplicate", refused.Status)
		}
		deleteIssue(blocking.IssueID)
		retried := press(key)
		if retried.ID == refused.ID || retried.IssueID == nil {
			t.Fatalf("retry of a refused request = run %s (%s), want a new run with an issue", retried.ID, retried.Status)
		}
		if again := press(key); again.ID != retried.ID {
			t.Fatalf("repeat after the retry = run %s, want %s", again.ID, retried.ID)
		}
	})
}
