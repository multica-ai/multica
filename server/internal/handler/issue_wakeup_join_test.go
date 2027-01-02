package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// actAsRun makes a request come from an agent's run, as the CLI does inside a
// task.
func actAsRun(req *http.Request, agentID, taskID string) *http.Request {
	req.Header.Set("X-Agent-ID", agentID)
	req.Header.Set("X-Task-ID", taskID)
	req.Header.Set("X-Actor-Source", "task_token")
	return req
}

func setStatusAsRun(t *testing.T, issueID, status, agentID, taskID string) {
	t.Helper()
	w := httptest.NewRecorder()
	req := withURLParam(newRequest("PUT", "/api/issues/"+issueID, map[string]any{"status": status}), "id", issueID)
	if agentID != "" {
		req = actAsRun(req, agentID, taskID)
	}
	testHandler.UpdateIssue(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("set status %q: %d %s", status, w.Code, w.Body.String())
	}
}

func commentOn(t *testing.T, issueID, content, agentID, taskID string) {
	t.Helper()
	w := httptest.NewRecorder()
	req := withURLParam(newRequest("POST", "/api/issues/"+issueID+"/comments", map[string]any{"content": content}), "id", issueID)
	if agentID != "" {
		req = actAsRun(req, agentID, taskID)
	}
	testHandler.CreateComment(w, req)
	if w.Code != http.StatusCreated && w.Code != http.StatusOK {
		t.Fatalf("comment: %d %s", w.Code, w.Body.String())
	}
}

func wakeupRunsOf(t *testing.T, wakeupID string) int {
	t.Helper()
	return dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE context->>'wakeup_id' = $1`, wakeupID)
}

func lastWakeupOutcome(t *testing.T, issueID string) (outcome, taskID string) {
	t.Helper()
	var raw []byte
	dbfx.QueryRow(t, `SELECT details FROM activity_log WHERE issue_id = $1 AND action = 'wakeup_triggered'
		ORDER BY created_at DESC, id DESC LIMIT 1`, issueID).Scan(&raw)
	var details struct {
		Outcome string `json:"outcome"`
		TaskID  string `json:"task_id"`
	}
	_ = json.Unmarshal(raw, &details)
	return details.Outcome, details.TaskID
}

// claimRun claims a queued run as a daemon does and returns what its prompt
// gets from wakeups that joined it. Only a daemon that advertises
// joined-wakeups-v1 takes them along.
func claimRun(t *testing.T, taskID string, rendersJoined bool) string {
	t.Helper()
	ctx := context.Background()
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'dispatched', dispatched_at = clock_timestamp() WHERE id = $1`, taskID)
	task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := testHandler.Queries.GetAgentRuntime(ctx, task.RuntimeID)
	if err != nil {
		t.Fatal(err)
	}
	req := newOwnerDaemonRequest("POST", "/claim", nil)
	if rendersJoined {
		req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityJoinedWakeupsV1)
	}
	resp, _, _, _, _, failure := testHandler.buildClaimedTaskResponse(req, &task, runtime, uuidToString(task.RuntimeID), testWorkspaceID)
	if failure != nil {
		t.Fatalf("claim: %+v", failure)
	}
	return resp.WakeupJoined
}

// When another wakeup joins a continuous event wakeup at claim time, the
// claimed response strips the check-in offer from HandoffNote so the primary
// [WAKEUP] block never contradicts [WAKEUP — joined this run].
func TestClaimJoinedWakeupStripsCheckInOfferFromHandoffNote(t *testing.T) {
	ctx := context.Background()
	issueID := dbfx.Issue(t, "joined wakeup prompt consistency")
	t.Cleanup(func() { cleanupChildDoneIssue(issueID) })
	agent := handlerTestAgentID(t)

	// 1. Continuous raw-event rule fires first and creates a queued wakeup task
	// whose HandoffNote initially offers `wakeup checkin`.
	continuousID := createRule(t, issueID, agent, pgtype.UUID{}, service.WakeupInput{
		Kind: "event", Mode: "continuous",
		EventTypes:  []string{"issue.status_changed"},
		Instruction: "Check column exit criteria",
	})
	// 2. A once rule waits on a new comment on the same issue.
	onceID := createRule(t, issueID, agent, pgtype.UUID{}, service.WakeupInput{
		Kind: "event", Mode: "once",
		EventTypes:  []string{"comment.created"},
		Instruction: "Answer the person's comment",
	})

	setStatusAsRun(t, issueID, "in_progress", "", "")
	runWakeupTick(t)
	var taskID string
	dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE context->>'wakeup_id' = $1 AND status = 'queued'`, continuousID).Scan(&taskID)
	if taskID == "" {
		t.Fatal("expected queued task for continuous wakeup")
	}

	// While that task waits to be claimed, the once rule fires and stays waiting to join it.
	commentOn(t, issueID, "Please review this too", "", "")
	runWakeupTick(t)
	if n := wakeupRunsOf(t, onceID); n != 0 {
		t.Fatalf("once rule started %d runs instead of waiting to join", n)
	}

	// Claim the continuous wakeup run with joined-wakeups-v1 capability.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'dispatched', dispatched_at = clock_timestamp() WHERE id = $1`, taskID)
	task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(taskID))
	if err != nil {
		t.Fatal(err)
	}
	rt, err := testHandler.Queries.GetAgentRuntime(ctx, task.RuntimeID)
	if err != nil {
		t.Fatal(err)
	}
	req := newOwnerDaemonRequest("POST", "/claim", nil)
	req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityJoinedWakeupsV1)
	resp, _, _, _, _, failure := testHandler.buildClaimedTaskResponse(req, &task, rt, uuidToString(task.RuntimeID), testWorkspaceID)
	if failure != nil {
		t.Fatalf("claim failed: %+v", failure)
	}
	if !strings.Contains(resp.WakeupJoined, "Answer the person's comment") || !strings.Contains(resp.WakeupJoined, "rather than ending with a check-in") {
		t.Fatalf("WakeupJoined missing joined instruction or no-check-in guidance:\n%s", resp.WakeupJoined)
	}
	if strings.Contains(resp.HandoffNote, "wakeup checkin") {
		t.Fatalf("HandoffNote still offers wakeup checkin after another wakeup joined:\n%s", resp.HandoffNote)
	}
	if !strings.Contains(resp.HandoffNote, "Check column exit criteria") {
		t.Fatalf("HandoffNote lost primary instruction:\n%s", resp.HandoffNote)
	}
}

// End-to-end retry regression for P1 #1 & #2:
//  1. A member supplement bound to attempt 1 (delivered, undelivered, or after
//     an earlier check-in) must still forbid check-in and strip the check-in
//     offer on attempt 2 after a timeout retry, producing a fallback comment.
//  2. A once wakeup joined and consumed on attempt 1 must survive claim-time
//     JoinWaitingWakeups on attempt 2 after a timeout retry, keep its joined
//     instruction, forbid check-in, and produce a fallback comment.
func TestWakeupSupplementAndJoinedOnceSurviveTimeoutRetry(t *testing.T) {
	ctx := context.Background()
	svc := &service.IssueWakeupService{Tasks: testHandler.TaskService}
	claimWithJoined := func(t *testing.T, taskID string) AgentTaskResponse {
		t.Helper()
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'dispatched', dispatched_at = clock_timestamp() WHERE id = $1`, taskID)
		task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(taskID))
		if err != nil {
			t.Fatal(err)
		}
		rt, err := testHandler.Queries.GetAgentRuntime(ctx, task.RuntimeID)
		if err != nil {
			t.Fatal(err)
		}
		req := newOwnerDaemonRequest("POST", "/claim", nil)
		req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityJoinedWakeupsV1)
		resp, _, _, _, _, failure := testHandler.buildClaimedTaskResponse(req, &task, rt, uuidToString(task.RuntimeID), testWorkspaceID)
		if failure != nil {
			t.Fatalf("claim %s failed: %+v", taskID, failure)
		}
		return resp
	}
	failAndRetry := func(t *testing.T, taskID string) string {
		t.Helper()
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'failed', completed_at = now(), error = 'timeout', failure_reason = 'execution_timeout' WHERE id = $1`, taskID)
		if _, err := testHandler.Queries.SettleTerminalTaskSupplements(ctx, []pgtype.UUID{parseUUID(taskID)}); err != nil {
			t.Fatal(err)
		}
		retry, err := testHandler.Queries.CreateRetryTask(ctx, db.CreateRetryTaskParams{ID: parseUUID(taskID)})
		if err != nil {
			t.Fatalf("CreateRetryTask: %v", err)
		}
		return uuidToString(retry.ID)
	}

	for _, tc := range []struct {
		name          string
		checkinBefore bool
		deliverBefore bool
	}{
		{name: "supplement_delivered_before_timeout", deliverBefore: true},
		{name: "supplement_undelivered_before_timeout", deliverBefore: false},
		{name: "checkin_then_supplement_before_timeout", checkinBefore: true, deliverBefore: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := dbfx.Runtime(t, "supplement-retry-rt-"+tc.name, testutil.Cols{"provider": "claude"})
			agent := dbfx.Agent(t, "supplement-retry-agent-"+tc.name, rt)
			issueID := dbfx.Issue(t, "supplement retry "+tc.name)
			t.Cleanup(func() { cleanupChildDoneIssue(issueID) })

			ruleID := createRule(t, issueID, agent, pgtype.UUID{}, service.WakeupInput{
				Kind: "event", Mode: "continuous",
				EventTypes:  []string{"issue.status_changed"},
				Instruction: "Watch column changes",
			})
			setStatusAsRun(t, issueID, "in_progress", "", "")
			runWakeupTick(t)
			var attempt1 string
			dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE context->>'wakeup_id' = $1 AND status = 'queued'`, ruleID).Scan(&attempt1)
			if attempt1 == "" {
				t.Fatal("expected queued attempt 1")
			}
			_ = claimWithJoined(t, attempt1)
			startRun(t, attempt1)
			dbfx.Exec(t, `INSERT INTO task_supplement_capability (task_id, workspace_id, issue_id, capability) VALUES ($1,$2,$3,'task-supplement-v1')`, attempt1, testWorkspaceID, issueID)

			if tc.checkinBefore {
				if err := svc.CheckIn(ctx, parseUUID(issueID), parseUUID(ruleID), parseUUID(attempt1), agent, "checked early"); err != nil {
					t.Fatalf("initial check-in on attempt 1: %v", err)
				}
			}
			if _, err := testHandler.Queries.CreateTaskSupplement(ctx, db.CreateTaskSupplementParams{
				TaskID: parseUUID(attempt1), IssueID: parseUUID(issueID), WorkspaceID: parseUUID(testWorkspaceID),
				AuthorID: parseUUID(testUserID), Content: "Please also answer my question", ClientRequestID: parseUUID(dbfx.Comment(t, issueID, "anchor")),
			}); err != nil {
				t.Fatalf("CreateTaskSupplement: %v", err)
			}
			if tc.deliverBefore {
				dbfx.Exec(t, `UPDATE task_supplement SET status = 'delivered', delivered_at = now() WHERE task_id = $1`, attempt1)
			}

			attempt2 := failAndRetry(t, attempt1)
			resp2 := claimWithJoined(t, attempt2)
			if strings.Contains(resp2.HandoffNote, "wakeup checkin") {
				t.Fatalf("retry HandoffNote still offers wakeup checkin:\n%s", resp2.HandoffNote)
			}
			startRun(t, attempt2)
			if err := svc.CheckIn(ctx, parseUUID(issueID), parseUUID(ruleID), parseUUID(attempt2), agent, "try silent"); err == nil {
				t.Fatal("retry accepted check-in despite supplement on attempt 1")
			}
			out, _ := json.Marshal(protocol.TaskCompletedPayload{Output: "Answering the appended question."})
			if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(attempt2), out, "", "", "", false, "", ""); err != nil {
				t.Fatal(err)
			}
			if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id = $1 AND author_type = 'agent' AND source_task_id = $2`, issueID, attempt2); n != 1 {
				t.Fatalf("retry fallback comments = %d, want 1", n)
			}
		})
	}

	t.Run("joined_once_wakeup_preserved_across_timeout_retry", func(t *testing.T) {
		issueID := dbfx.Issue(t, "joined once retry")
		t.Cleanup(func() { cleanupChildDoneIssue(issueID) })
		agent := handlerTestAgentID(t)

		continuousID := createRule(t, issueID, agent, pgtype.UUID{}, service.WakeupInput{
			Kind: "event", Mode: "continuous",
			EventTypes:  []string{"issue.status_changed"},
			Instruction: "Watch column changes",
		})
		onceID := createRule(t, issueID, agent, pgtype.UUID{}, service.WakeupInput{
			Kind: "event", Mode: "once",
			EventTypes:  []string{"comment.created"},
			Instruction: "Must report this once rule",
		})
		setStatusAsRun(t, issueID, "in_progress", "", "")
		runWakeupTick(t)
		var attempt1 string
		dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE context->>'wakeup_id' = $1 AND status = 'queued'`, continuousID).Scan(&attempt1)
		if attempt1 == "" {
			t.Fatal("expected queued attempt 1")
		}
		commentOn(t, issueID, "Trigger the once rule while attempt 1 waits", "", "")
		runWakeupTick(t)

		resp1 := claimWithJoined(t, attempt1)
		if !strings.Contains(resp1.WakeupJoined, "Must report this once rule") {
			t.Fatalf("attempt 1 missing joined once rule:\n%s", resp1.WakeupJoined)
		}
		startRun(t, attempt1)
		// Tick consumes the joined once rule's receipts and disables the once rule.
		runWakeupTick(t)
		var onceEnabled bool
		dbfx.QueryRow(t, `SELECT enabled FROM issue_wakeup WHERE id = $1`, onceID).Scan(&onceEnabled)
		if onceEnabled {
			t.Fatal("expected once rule to be consumed and disabled after attempt 1 started")
		}

		// Attempt 1 times out and retries as attempt 2.
		attempt2 := failAndRetry(t, attempt1)
		resp2 := claimWithJoined(t, attempt2)
		if !strings.Contains(resp2.WakeupJoined, "Must report this once rule") {
			t.Fatalf("attempt 2 lost joined once instruction after retry claim:\n%s", resp2.WakeupJoined)
		}
		if strings.Contains(resp2.HandoffNote, "wakeup checkin") {
			t.Fatalf("attempt 2 HandoffNote offered check-in with inherited joined rule:\n%s", resp2.HandoffNote)
		}
		startRun(t, attempt2)
		if err := svc.CheckIn(ctx, parseUUID(issueID), parseUUID(continuousID), parseUUID(attempt2), agent, "try silent"); err == nil {
			t.Fatal("attempt 2 accepted check-in despite inherited joined once rule")
		}
		out, _ := json.Marshal(protocol.TaskCompletedPayload{Output: "Reporting the once wakeup on retry."})
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(attempt2), out, "", "", "", false, "", ""); err != nil {
			t.Fatal(err)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id = $1 AND author_type = 'agent' AND source_task_id = $2`, issueID, attempt2); n != 1 {
			t.Fatalf("joined once retry fallback comments = %d, want 1", n)
		}
	})
}

// Pre-start failure (e.g. skill_bundle_unavailable) releases a joined wakeup's
// reservation because the reserving attempt never started. Retries must
// re-validate unstarted reservations per entry (delivering valid once rules
// exactly once, and zero times once disabled) while preserving entries whose
// reserving ancestor actually started, across all scheduler/claim orderings
// and multi-round retries.
func TestWakeupJoinedOncePreStartFailureAndMultiRoundRetry(t *testing.T) {
	ctx := context.Background()
	svc := &service.IssueWakeupService{Tasks: testHandler.TaskService}
	claimWithJoined := func(t *testing.T, taskID string) AgentTaskResponse {
		t.Helper()
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'dispatched', dispatched_at = clock_timestamp() WHERE id = $1`, taskID)
		task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(taskID))
		if err != nil {
			t.Fatal(err)
		}
		rt, err := testHandler.Queries.GetAgentRuntime(ctx, task.RuntimeID)
		if err != nil {
			t.Fatal(err)
		}
		req := newOwnerDaemonRequest("POST", "/claim", nil)
		req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityJoinedWakeupsV1)
		resp, _, _, _, _, failure := testHandler.buildClaimedTaskResponse(req, &task, rt, uuidToString(task.RuntimeID), testWorkspaceID)
		if failure != nil {
			t.Fatalf("claim %s failed: %+v", taskID, failure)
		}
		return resp
	}
	failBeforeStart := func(t *testing.T, taskID string) string {
		t.Helper()
		_, transitioned, err := testHandler.TaskService.FailTaskWithTransition(ctx, parseUUID(taskID), protocol.TaskFailRequest{
			Error:         "skill bundle unavailable",
			FailureReason: string(taskfailure.ReasonSkillBundleUnavailable),
		})
		if err != nil || !transitioned {
			t.Fatalf("FailTaskWithTransition(%s): transitioned=%t err=%v", taskID, transitioned, err)
		}
		var retryID string
		dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE retry_of_task_id = $1`, taskID).Scan(&retryID)
		if retryID == "" {
			t.Fatalf("expected automatic retry child for pre-start failure of %s", taskID)
		}
		return retryID
	}
	setupJoinedAttempt1 := func(t *testing.T, label string) (issueID, agent, continuousID, onceID, attempt1 string) {
		t.Helper()
		rt := dbfx.Runtime(t, "prestart-rt-"+label, testutil.Cols{"provider": "claude"})
		agent = dbfx.Agent(t, "prestart-agent-"+label, rt)
		issueID = dbfx.Issue(t, "prestart retry "+label)
		t.Cleanup(func() { cleanupChildDoneIssue(issueID) })

		continuousID = createRule(t, issueID, agent, pgtype.UUID{}, service.WakeupInput{
			Kind: "event", Mode: "continuous",
			EventTypes:  []string{"issue.status_changed"},
			Instruction: "Watch column changes",
		})
		onceID = createRule(t, issueID, agent, pgtype.UUID{}, service.WakeupInput{
			Kind: "event", Mode: "once",
			EventTypes:  []string{"comment.created"},
			Instruction: "Once instruction alpha",
		})
		setStatusAsRun(t, issueID, "in_progress", "", "")
		runWakeupTick(t)
		dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE context->>'wakeup_id' = $1 AND status = 'queued'`, continuousID).Scan(&attempt1)
		if attempt1 == "" {
			t.Fatal("expected queued attempt 1")
		}
		dbfx.Exec(t, `UPDATE agent_task_queue SET max_attempts = 4 WHERE id = $1`, attempt1)
		commentOn(t, issueID, "Trigger once rule while attempt 1 waits", "", "")
		runWakeupTick(t)
		resp1 := claimWithJoined(t, attempt1)
		if strings.Count(resp1.WakeupJoined, "Once instruction alpha") != 1 {
			t.Fatalf("attempt 1 joined count != 1:\n%s", resp1.WakeupJoined)
		}
		return issueID, agent, continuousID, onceID, attempt1
	}

	t.Run("disable_rule_before_retry", func(t *testing.T) {
		issueID, agent, continuousID, onceID, attempt1 := setupJoinedAttempt1(t, "disable")
		attempt2 := failBeforeStart(t, attempt1)

		if _, err := svc.Disable(ctx, parseUUID(issueID), parseUUID(onceID), parseUUID(testUserID)); err != nil {
			t.Fatalf("Disable once rule: %v", err)
		}
		runWakeupTick(t)

		resp2 := claimWithJoined(t, attempt2)
		if strings.Contains(resp2.WakeupJoined, "Once instruction alpha") {
			t.Fatalf("disabled once rule still delivered on retry:\n%s", resp2.WakeupJoined)
		}
		if !strings.Contains(resp2.HandoffNote, "wakeup checkin") {
			t.Fatalf("retry HandoffNote should restore check-in offer once disabled rule dropped:\n%s", resp2.HandoffNote)
		}
		startRun(t, attempt2)
		runWakeupTick(t)
		if n := wakeupRunsOf(t, onceID); n != 0 {
			t.Fatalf("disabled once rule spawned %d runs, want 0", n)
		}
		if err := svc.CheckIn(ctx, parseUUID(issueID), parseUUID(continuousID), parseUUID(attempt2), agent, "nothing to do"); err != nil {
			t.Fatalf("check-in should succeed after disabled joined rule dropped: %v", err)
		}
	})

	t.Run("retry_claims_before_scheduler", func(t *testing.T) {
		issueID, agent, continuousID, onceID, attempt1 := setupJoinedAttempt1(t, "claim-first")
		attempt2 := failBeforeStart(t, attempt1)

		// Claim retry BEFORE the wakeup scheduler runs takenReceipts.
		resp2 := claimWithJoined(t, attempt2)
		if got := strings.Count(resp2.WakeupJoined, "Once instruction alpha"); got != 1 {
			t.Fatalf("retry claim-first joined count = %d, want 1:\n%s", got, resp2.WakeupJoined)
		}
		if strings.Contains(resp2.HandoffNote, "wakeup checkin") {
			t.Fatalf("retry HandoffNote offered check-in with re-reserved once rule:\n%s", resp2.HandoffNote)
		}
		// Scheduler runs while attempt2 is dispatched, then after attempt2 starts:
		// must never spawn a separate task for onceID.
		runWakeupTick(t)
		if n := wakeupRunsOf(t, onceID); n != 0 {
			t.Fatalf("once rule spawned %d extra runs while retry held reservation", n)
		}
		startRun(t, attempt2)
		runWakeupTick(t)
		if n := wakeupRunsOf(t, onceID); n != 0 {
			t.Fatalf("once rule spawned %d extra runs after retry started", n)
		}
		var onceEnabled bool
		dbfx.QueryRow(t, `SELECT enabled FROM issue_wakeup WHERE id = $1`, onceID).Scan(&onceEnabled)
		if onceEnabled {
			t.Fatal("expected once rule disabled after retry started with its reservation")
		}
		if err := svc.CheckIn(ctx, parseUUID(issueID), parseUUID(continuousID), parseUUID(attempt2), agent, "try silent"); err == nil {
			t.Fatal("retry accepted check-in despite joined once rule")
		}
		out, _ := json.Marshal(protocol.TaskCompletedPayload{Output: "Handled once rule on retry."})
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(attempt2), out, "", "", "", false, "", ""); err != nil {
			t.Fatal(err)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id = $1 AND author_type = 'agent' AND source_task_id = $2`, issueID, attempt2); n != 1 {
			t.Fatalf("retry fallback comments = %d, want 1", n)
		}
	})

	t.Run("scheduler_runs_before_retry_claims", func(t *testing.T) {
		issueID, agent, continuousID, onceID, attempt1 := setupJoinedAttempt1(t, "tick-first")
		attempt2 := failBeforeStart(t, attempt1)

		// Scheduler runs FIRST (releases attempt1's reservation; attempt2 is queued).
		runWakeupTick(t)
		if n := wakeupRunsOf(t, onceID); n != 0 {
			t.Fatalf("once rule spawned %d standalone runs while retry was queued", n)
		}
		// Then retry claims: must see the once instruction exactly once (never twice).
		resp2 := claimWithJoined(t, attempt2)
		if got := strings.Count(resp2.WakeupJoined, "Once instruction alpha"); got != 1 {
			t.Fatalf("retry tick-first joined count = %d, want 1:\n%s", got, resp2.WakeupJoined)
		}
		if strings.Contains(resp2.HandoffNote, "wakeup checkin") {
			t.Fatalf("retry HandoffNote offered check-in with joined once rule:\n%s", resp2.HandoffNote)
		}
		startRun(t, attempt2)
		runWakeupTick(t)
		if n := wakeupRunsOf(t, onceID); n != 0 {
			t.Fatalf("once rule spawned %d extra runs", n)
		}
		if err := svc.CheckIn(ctx, parseUUID(issueID), parseUUID(continuousID), parseUUID(attempt2), agent, "try silent"); err == nil {
			t.Fatal("retry accepted check-in despite joined once rule")
		}
	})

	t.Run("multi_round_unstarted_retries", func(t *testing.T) {
		for _, disableBeforeThird := range []bool{false, true} {
			name := "enabled_on_attempt3"
			if disableBeforeThird {
				name = "disabled_before_attempt3"
			}
			t.Run(name, func(t *testing.T) {
				issueID, agent, continuousID, onceID, attempt1 := setupJoinedAttempt1(t, "multi-"+name)
				// Round 1: pre-start failure.
				attempt2 := failBeforeStart(t, attempt1)
				resp2 := claimWithJoined(t, attempt2)
				if got := strings.Count(resp2.WakeupJoined, "Once instruction alpha"); got != 1 {
					t.Fatalf("attempt 2 joined count = %d, want 1", got)
				}
				// Round 2: pre-start failure again on attempt 2.
				attempt3 := failBeforeStart(t, attempt2)
				if disableBeforeThird {
					if _, err := svc.Disable(ctx, parseUUID(issueID), parseUUID(onceID), parseUUID(testUserID)); err != nil {
						t.Fatal(err)
					}
					runWakeupTick(t)
					resp3 := claimWithJoined(t, attempt3)
					if strings.Contains(resp3.WakeupJoined, "Once instruction alpha") {
						t.Fatalf("attempt 3 delivered disabled rule:\n%s", resp3.WakeupJoined)
					}
					if n := wakeupRunsOf(t, onceID); n != 0 {
						t.Fatalf("disabled once rule spawned %d runs", n)
					}
					startRun(t, attempt3)
					if err := svc.CheckIn(ctx, parseUUID(issueID), parseUUID(continuousID), parseUUID(attempt3), agent, "quiet"); err != nil {
						t.Fatalf("attempt 3 check-in failed: %v", err)
					}
					return
				}
				runWakeupTick(t)
				resp3 := claimWithJoined(t, attempt3)
				if got := strings.Count(resp3.WakeupJoined, "Once instruction alpha"); got != 1 {
					t.Fatalf("attempt 3 joined count = %d, want 1:\n%s", got, resp3.WakeupJoined)
				}
				startRun(t, attempt3)
				runWakeupTick(t)
				if n := wakeupRunsOf(t, onceID); n != 0 {
					t.Fatalf("once rule spawned %d extra runs on attempt 3", n)
				}
				if err := svc.CheckIn(ctx, parseUUID(issueID), parseUUID(continuousID), parseUUID(attempt3), agent, "try silent"); err == nil {
					t.Fatal("attempt 3 accepted check-in despite joined once rule")
				}
			})
		}
	})

	t.Run("mixed_started_and_unstarted_entries_across_retries", func(t *testing.T) {
		issueID, agent, continuousID, onceA, attempt1 := setupJoinedAttempt1(t, "mixed")
		// Attempt 1 STARTS (consuming onceA) and then times out.
		startRun(t, attempt1)
		runWakeupTick(t)
		_, transitioned, err := testHandler.TaskService.FailTaskWithTransition(ctx, parseUUID(attempt1), protocol.TaskFailRequest{
			Error:         "execution timeout",
			FailureReason: string(taskfailure.ReasonTimeout),
		})
		if err != nil || !transitioned {
			t.Fatalf("timeout attempt 1: transitioned=%t err=%v", transitioned, err)
		}
		var attempt2 string
		dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE retry_of_task_id = $1`, attempt1).Scan(&attempt2)
		if attempt2 == "" {
			t.Fatal("expected attempt 2 after timeout")
		}

		// While attempt 2 waits in queue, a second once rule (onceB) fires.
		onceB := createRule(t, issueID, agent, pgtype.UUID{}, service.WakeupInput{
			Kind: "event", Mode: "once",
			EventTypes:  []string{"comment.created"},
			Instruction: "Once instruction beta",
		})
		commentOn(t, issueID, "Trigger onceB while attempt 2 waits", "", "")
		runWakeupTick(t)

		// Attempt 2 claims: inherits onceA (started on attempt 1) AND reserves onceB.
		resp2 := claimWithJoined(t, attempt2)
		if strings.Count(resp2.WakeupJoined, "Once instruction alpha") != 1 || strings.Count(resp2.WakeupJoined, "Once instruction beta") != 1 {
			t.Fatalf("attempt 2 should carry onceA and onceB once each:\n%s", resp2.WakeupJoined)
		}

		// Attempt 2 fails BEFORE starting; onceB is disabled before attempt 3 claims.
		attempt3 := failBeforeStart(t, attempt2)
		if _, err := svc.Disable(ctx, parseUUID(issueID), parseUUID(onceB), parseUUID(testUserID)); err != nil {
			t.Fatal(err)
		}
		runWakeupTick(t)

		// Attempt 3 must keep onceA (started on attempt 1) and drop onceB (unstarted & disabled).
		resp3 := claimWithJoined(t, attempt3)
		if got := strings.Count(resp3.WakeupJoined, "Once instruction alpha"); got != 1 {
			t.Fatalf("attempt 3 lost inherited onceA (count=%d):\n%s", got, resp3.WakeupJoined)
		}
		if strings.Contains(resp3.WakeupJoined, "Once instruction beta") {
			t.Fatalf("attempt 3 leaked unstarted disabled onceB:\n%s", resp3.WakeupJoined)
		}
		if strings.Contains(resp3.HandoffNote, "wakeup checkin") {
			t.Fatalf("attempt 3 offered check-in despite inherited onceA:\n%s", resp3.HandoffNote)
		}
		if n := wakeupRunsOf(t, onceA); n != 0 {
			t.Fatalf("onceA spawned %d extra runs", n)
		}
		if n := wakeupRunsOf(t, onceB); n != 0 {
			t.Fatalf("disabled onceB spawned %d runs", n)
		}
		startRun(t, attempt3)
		if err := svc.CheckIn(ctx, parseUUID(issueID), parseUUID(continuousID), parseUUID(attempt3), agent, "try silent"); err == nil {
			t.Fatal("attempt 3 accepted check-in despite inherited onceA")
		}
		out, _ := json.Marshal(protocol.TaskCompletedPayload{Output: "Covered inherited onceA."})
		if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(attempt3), out, "", "", "", false, "", ""); err != nil {
			t.Fatal(err)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id = $1 AND author_type = 'agent' AND source_task_id = $2`, issueID, attempt3); n != 1 {
			t.Fatalf("attempt 3 fallback comments = %d, want 1", n)
		}
	})

	t.Run("stale_unstarted_entry_in_context_revalidated_per_entry", func(t *testing.T) {
		// Simulate a retry row that still carries an unstarted parent's
		// wakeup_joined entry in context (e.g. a row created before the SQL
		// cleanup) to verify JoinWaitingWakeups itself checks prev.StartedAt.
		issueID, _, _, onceID, attempt1 := setupJoinedAttempt1(t, "stale-ctx")
		var attempt1Ctx []byte
		dbfx.QueryRow(t, `SELECT context FROM agent_task_queue WHERE id = $1`, attempt1).Scan(&attempt1Ctx)
		attempt2 := failBeforeStart(t, attempt1)
		dbfx.Exec(t, `UPDATE agent_task_queue SET context = $2 WHERE id = $1`, attempt2, attempt1Ctx)

		// Scheduler runs first, then attempt 2 claims: must re-validate and keep 1x (not 2x).
		runWakeupTick(t)
		resp2 := claimWithJoined(t, attempt2)
		if got := strings.Count(resp2.WakeupJoined, "Once instruction alpha"); got != 1 {
			t.Fatalf("stale-context retry tick-first count = %d, want 1:\n%s", got, resp2.WakeupJoined)
		}
		// Now fail attempt 2 before start too, re-inject its unstarted context onto attempt 3,
		// disable the rule, and confirm JoinWaitingWakeups drops it cleanly (0x).
		var attempt2Ctx []byte
		dbfx.QueryRow(t, `SELECT context FROM agent_task_queue WHERE id = $1`, attempt2).Scan(&attempt2Ctx)
		attempt3 := failBeforeStart(t, attempt2)
		dbfx.Exec(t, `UPDATE agent_task_queue SET context = $2 WHERE id = $1`, attempt3, attempt2Ctx)
		if _, err := svc.Disable(ctx, parseUUID(issueID), parseUUID(onceID), parseUUID(testUserID)); err != nil {
			t.Fatal(err)
		}
		resp3 := claimWithJoined(t, attempt3)
		if strings.Contains(resp3.WakeupJoined, "Once instruction alpha") {
			t.Fatalf("stale-context retry leaked disabled unstarted rule:\n%s", resp3.WakeupJoined)
		}
	})
}

// P1 #1 regression: a continuous wakeup B (comment.created + task.completed)
// that joins a status wakeup and hits a pre-start retry (skill_bundle_unavailable)
// must appear only once in wakeup_chain on the retry under both scheduler/claim
// orderings so completing the retry does not falsely pause B as a loop, while
// a genuine subsequent loop is still caught.
func TestWakeupJoinedContinuousChainNotDuplicatedOnPreStartRetry(t *testing.T) {
	ctx := context.Background()
	claimWithJoined := func(t *testing.T, taskID string) AgentTaskResponse {
		t.Helper()
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'dispatched', dispatched_at = clock_timestamp() WHERE id = $1`, taskID)
		task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(taskID))
		if err != nil {
			t.Fatal(err)
		}
		rt, err := testHandler.Queries.GetAgentRuntime(ctx, task.RuntimeID)
		if err != nil {
			t.Fatal(err)
		}
		req := newOwnerDaemonRequest("POST", "/claim", nil)
		req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityJoinedWakeupsV1)
		resp, _, _, _, _, failure := testHandler.buildClaimedTaskResponse(req, &task, rt, uuidToString(task.RuntimeID), testWorkspaceID)
		if failure != nil {
			t.Fatalf("claim %s failed: %+v", taskID, failure)
		}
		return resp
	}

	for _, tickFirst := range []bool{false, true} {
		name := "retry_claims_before_scheduler"
		if tickFirst {
			name = "scheduler_runs_before_retry_claims"
		}
		t.Run(name, func(t *testing.T) {
			rt := dbfx.Runtime(t, "chain-retry-rt-"+name, testutil.Cols{"provider": "claude"})
			agent := dbfx.Agent(t, "chain-retry-agent-"+name, rt)
			issueID := dbfx.Issue(t, "chain retry "+name)
			t.Cleanup(func() { cleanupChildDoneIssue(issueID) })

			statusRuleID := createRule(t, issueID, agent, pgtype.UUID{}, service.WakeupInput{
				Kind: "event", Mode: "continuous",
				EventTypes:  []string{"issue.status_changed"},
				Instruction: "Watch status changes",
			})
			contRuleID := createRule(t, issueID, agent, pgtype.UUID{}, service.WakeupInput{
				Kind: "event", Mode: "continuous",
				EventTypes:  []string{"comment.created", "task.completed"},
				Instruction: "Continuous rule B",
			})
			setStatusAsRun(t, issueID, "in_progress", "", "")
			runWakeupTick(t)
			var attempt1 string
			dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE context->>'wakeup_id' = $1 AND status = 'queued'`, statusRuleID).Scan(&attempt1)
			if attempt1 == "" {
				t.Fatal("expected queued attempt 1")
			}

			commentOn(t, issueID, "Trigger continuous rule B while attempt 1 waits", "", "")
			runWakeupTick(t)
			resp1 := claimWithJoined(t, attempt1)
			if strings.Count(resp1.WakeupJoined, "Continuous rule B") != 1 {
				t.Fatalf("attempt 1 missing continuous rule B:\n%s", resp1.WakeupJoined)
			}

			// Pre-start failure triggers auto-retry.
			_, transitioned, err := testHandler.TaskService.FailTaskWithTransition(ctx, parseUUID(attempt1), protocol.TaskFailRequest{
				Error:         "skill bundle unavailable",
				FailureReason: string(taskfailure.ReasonSkillBundleUnavailable),
			})
			if err != nil || !transitioned {
				t.Fatalf("FailTaskWithTransition: transitioned=%t err=%v", transitioned, err)
			}
			var attempt2 string
			dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE retry_of_task_id = $1`, attempt1).Scan(&attempt2)
			if attempt2 == "" {
				t.Fatal("expected retry attempt 2")
			}

			if tickFirst {
				runWakeupTick(t)
			}
			resp2 := claimWithJoined(t, attempt2)
			if got := strings.Count(resp2.WakeupJoined, "Continuous rule B"); got != 1 {
				t.Fatalf("attempt 2 joined B count = %d, want 1:\n%s", got, resp2.WakeupJoined)
			}

			var ctxPayload struct {
				Chain []string `json:"wakeup_chain"`
			}
			var rawCtx []byte
			dbfx.QueryRow(t, `SELECT context FROM agent_task_queue WHERE id = $1`, attempt2).Scan(&rawCtx)
			_ = json.Unmarshal(rawCtx, &ctxPayload)
			bCount := 0
			for _, id := range ctxPayload.Chain {
				if id == contRuleID {
					bCount++
				}
			}
			if bCount != 1 {
				t.Fatalf("attempt 2 wakeup_chain = %v (B appears %d times, want 1)", ctxPayload.Chain, bCount)
			}

			startRun(t, attempt2)
			runWakeupTick(t)
			out, _ := json.Marshal(protocol.TaskCompletedPayload{Output: "Done on retry."})
			if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(attempt2), out, "", "", "", false, "", ""); err != nil {
				t.Fatal(err)
			}
			// Completing attempt 2 fires task.completed for B: B must NOT be falsely paused as loop.
			runWakeupTick(t)
			var bEnabled bool
			var bPaused pgtype.Text
			dbfx.QueryRow(t, `SELECT enabled, paused_reason FROM issue_wakeup WHERE id = $1`, contRuleID).Scan(&bEnabled, &bPaused)
			if !bEnabled || bPaused.String != "" {
				t.Fatalf("continuous rule B was falsely paused after retry completion: enabled=%t paused=%q", bEnabled, bPaused.String)
			}
			var followUpID string
			dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE context->>'wakeup_id' = $1 AND status = 'queued'`, contRuleID).Scan(&followUpID)
			if followUpID == "" {
				t.Fatal("expected continuous rule B to start a normal follow-up run on task.completed")
			}

			// Genuine cross-rule loop MUST still be caught: B's follow-up run
			// (wakeup_chain=[A, B, B]) comments -> wakes another agent's rule C
			// (wakeup_chain=[A, B, B, C]) -> C's run completing fires task.completed
			// for B with count(B)=2 >= wakeupLoopRepeats -> B pauses with reason=loop.
			otherAgent := dbfx.Agent(t, "chain-retry-other-"+name, rt)
			otherRuleID := createRule(t, issueID, otherAgent, pgtype.UUID{}, service.WakeupInput{
				Kind: "event", Mode: "continuous",
				EventTypes:  []string{"comment.created"},
				Instruction: "Other agent watches comments",
			})
			_ = claimWithJoined(t, followUpID)
			startRun(t, followUpID)
			commentOn(t, issueID, "Follow-up reply from B", agent, followUpID)
			out2, _ := json.Marshal(protocol.TaskCompletedPayload{Output: "Done."})
			if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(followUpID), out2, "", "", "", false, "", ""); err != nil {
				t.Fatal(err)
			}
			runWakeupTick(t)
			var otherTaskID string
			dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE context->>'wakeup_id' = $1 AND status = 'queued'`, otherRuleID).Scan(&otherTaskID)
			if otherTaskID == "" {
				t.Fatal("expected otherRule to wake on B's comment")
			}
			_ = claimWithJoined(t, otherTaskID)
			startRun(t, otherTaskID)
			out3, _ := json.Marshal(protocol.TaskCompletedPayload{Output: "Other agent done."})
			if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(otherTaskID), out3, "", "", "", false, "", ""); err != nil {
				t.Fatal(err)
			}
			runWakeupTick(t)
			dbfx.QueryRow(t, `SELECT enabled, paused_reason FROM issue_wakeup WHERE id = $1`, contRuleID).Scan(&bEnabled, &bPaused)
			if bEnabled || bPaused.String != "loop" {
				t.Fatalf("genuine loop on B was not paused: enabled=%t paused=%q", bEnabled, bPaused.String)
			}
		})
	}
}

// P1 #2 regression: a multi-event once rule (comment.created + task.failed)
// joined onto a started run that then fails with provider_network before the
// scheduler ticks must only be inherited once on the retry, with the later
// task.failed receipt discarded by the scheduler (fire_count=1, 1 merged log).
func TestWakeupJoinedOnceMultiEventNotDuplicatedOnStartedRetry(t *testing.T) {
	ctx := context.Background()
	svc := &service.IssueWakeupService{Tasks: testHandler.TaskService}
	rt := dbfx.Runtime(t, "once-multievent-rt", testutil.Cols{"provider": "claude"})
	agent := dbfx.Agent(t, "once-multievent-agent", rt)
	issueID := dbfx.Issue(t, "once multievent started retry")
	t.Cleanup(func() { cleanupChildDoneIssue(issueID) })

	claimWithJoined := func(t *testing.T, taskID string) AgentTaskResponse {
		t.Helper()
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'dispatched', dispatched_at = clock_timestamp() WHERE id = $1`, taskID)
		task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(taskID))
		if err != nil {
			t.Fatal(err)
		}
		runtime, err := testHandler.Queries.GetAgentRuntime(ctx, task.RuntimeID)
		if err != nil {
			t.Fatal(err)
		}
		req := newOwnerDaemonRequest("POST", "/claim", nil)
		req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityJoinedWakeupsV1)
		resp, _, _, _, _, failure := testHandler.buildClaimedTaskResponse(req, &task, runtime, uuidToString(task.RuntimeID), testWorkspaceID)
		if failure != nil {
			t.Fatalf("claim %s failed: %+v", taskID, failure)
		}
		return resp
	}

	statusRuleID := createRule(t, issueID, agent, pgtype.UUID{}, service.WakeupInput{
		Kind: "event", Mode: "continuous",
		EventTypes:  []string{"issue.status_changed"},
		Instruction: "Watch status changes",
	})
	onceID := createRule(t, issueID, agent, pgtype.UUID{}, service.WakeupInput{
		Kind: "event", Mode: "once",
		EventTypes:  []string{"comment.created", "task.failed"},
		Instruction: "Multi-event once instruction",
	})

	setStatusAsRun(t, issueID, "in_progress", "", "")
	runWakeupTick(t)
	var attempt1 string
	dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE context->>'wakeup_id' = $1 AND status = 'queued'`, statusRuleID).Scan(&attempt1)
	if attempt1 == "" {
		t.Fatal("expected queued attempt 1")
	}

	// Comment triggers the once rule while attempt 1 waits.
	commentOn(t, issueID, "Trigger once rule via comment", "", "")
	runWakeupTick(t)
	resp1 := claimWithJoined(t, attempt1)
	if got := strings.Count(resp1.WakeupJoined, "Multi-event once instruction"); got != 1 {
		t.Fatalf("attempt 1 joined count = %d, want 1", got)
	}
	// Attempt 1 STARTS and then fails with provider_network BEFORE the scheduler ticks.
	// This records a second pending receipt (task.failed) on onceID while onceID is still enabled.
	startRun(t, attempt1)
	_, transitioned, err := testHandler.TaskService.FailTaskWithTransition(ctx, parseUUID(attempt1), protocol.TaskFailRequest{
		Error:         "connection closed mid-response",
		FailureReason: string(taskfailure.ReasonAgentProviderNetwork),
	})
	if err != nil || !transitioned {
		t.Fatalf("FailTaskWithTransition: transitioned=%t err=%v", transitioned, err)
	}
	var attempt2 string
	dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE retry_of_task_id = $1`, attempt1).Scan(&attempt2)
	if attempt2 == "" {
		t.Fatal("expected immediate retry attempt 2 for provider_network")
	}

	// Retry claims BEFORE scheduler ticks: must inherit onceID exactly ONCE (not twice).
	resp2 := claimWithJoined(t, attempt2)
	if got := strings.Count(resp2.WakeupJoined, "Multi-event once instruction"); got != 1 {
		t.Fatalf("attempt 2 joined once count = %d, want 1:\n%s", got, resp2.WakeupJoined)
	}
	if strings.Contains(resp2.HandoffNote, "wakeup checkin") {
		t.Fatalf("attempt 2 offered check-in despite inherited once rule:\n%s", resp2.HandoffNote)
	}

	startRun(t, attempt2)
	runWakeupTick(t)

	var onceEnabled bool
	var fireCount int32
	dbfx.QueryRow(t, `SELECT enabled, fire_count FROM issue_wakeup WHERE id = $1`, onceID).Scan(&onceEnabled, &fireCount)
	if onceEnabled || fireCount != 1 {
		t.Fatalf("once rule after tick: enabled=%t fire_count=%d, want false/1", onceEnabled, fireCount)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM activity_log WHERE issue_id = $1 AND action = 'wakeup_triggered' AND details->'wakeup'->>'id' = $2`, issueID, onceID); n != 1 {
		t.Fatalf("once rule wakeup_triggered history count = %d, want 1", n)
	}
	if n := wakeupRunsOf(t, onceID); n != 0 {
		t.Fatalf("once rule spawned %d extra runs, want 0", n)
	}
	if err := svc.CheckIn(ctx, parseUUID(issueID), parseUUID(statusRuleID), parseUUID(attempt2), agent, "try silent"); err == nil {
		t.Fatal("attempt 2 accepted check-in despite inherited once rule")
	}
	out, _ := json.Marshal(protocol.TaskCompletedPayload{Output: "Handled once rule on retry."})
	if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(attempt2), out, "", "", "", false, "", ""); err != nil {
		t.Fatal(err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id = $1 AND author_type = 'agent' AND source_task_id = $2`, issueID, attempt2); n != 1 {
		t.Fatalf("attempt 2 fallback comments = %d, want 1", n)
	}
}

// P1 #3 regression: legacy wakeup_joined entries without task_id must
// (a) be kept during a same-task reclaim when the rule row is busy and this
// task still holds its pending receipt, and
// (b) never be misclassified as inherited merely because an earlier ancestor
// started before that rule ever joined.
func TestWakeupJoinedLegacyEntriesWithoutTaskID(t *testing.T) {
	ctx := context.Background()
	svc := &service.IssueWakeupService{Tasks: testHandler.TaskService}
	claimWithJoined := func(t *testing.T, taskID string) AgentTaskResponse {
		t.Helper()
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'dispatched', dispatched_at = clock_timestamp() WHERE id = $1`, taskID)
		task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(taskID))
		if err != nil {
			t.Fatal(err)
		}
		rt, err := testHandler.Queries.GetAgentRuntime(ctx, task.RuntimeID)
		if err != nil {
			t.Fatal(err)
		}
		req := newOwnerDaemonRequest("POST", "/claim", nil)
		req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityJoinedWakeupsV1)
		resp, _, _, _, _, failure := testHandler.buildClaimedTaskResponse(req, &task, rt, uuidToString(task.RuntimeID), testWorkspaceID)
		if failure != nil {
			t.Fatalf("claim %s failed: %+v", taskID, failure)
		}
		return resp
	}
	stripTaskIDFromJoined := func(t *testing.T, taskID string) {
		t.Helper()
		dbfx.Exec(t, `
			UPDATE agent_task_queue
			SET context = jsonb_set(
				context,
				'{wakeup_joined}',
				COALESCE((SELECT jsonb_agg(e - 'task_id') FROM jsonb_array_elements(context->'wakeup_joined') AS e), '[]'::jsonb)
			)
			WHERE id = $1
		`, taskID)
	}

	t.Run("same_task_reclaim_while_rule_locked_keeps_legacy_entry", func(t *testing.T) {
		rt := dbfx.Runtime(t, "legacy-lock-rt", testutil.Cols{"provider": "claude"})
		agent := dbfx.Agent(t, "legacy-lock-agent", rt)
		issueID := dbfx.Issue(t, "legacy lock reclaim")
		t.Cleanup(func() { cleanupChildDoneIssue(issueID) })

		statusRuleID := createRule(t, issueID, agent, pgtype.UUID{}, service.WakeupInput{
			Kind: "event", Mode: "continuous",
			EventTypes:  []string{"issue.status_changed"},
			Instruction: "Watch status changes",
		})
		onceID := createRule(t, issueID, agent, pgtype.UUID{}, service.WakeupInput{
			Kind: "event", Mode: "once",
			EventTypes:  []string{"comment.created"},
			Instruction: "Legacy locked once rule",
		})
		setStatusAsRun(t, issueID, "in_progress", "", "")
		runWakeupTick(t)
		var taskID string
		dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE context->>'wakeup_id' = $1 AND status = 'queued'`, statusRuleID).Scan(&taskID)
		commentOn(t, issueID, "Trigger once rule", "", "")
		runWakeupTick(t)

		// First claim reserves onceID; strip task_id to simulate a pre-upgrade row.
		_ = claimWithJoined(t, taskID)
		stripTaskIDFromJoined(t, taskID)

		// Hold a FOR UPDATE lock on onceID while the SAME task is reclaimed.
		lockTx, err := testPool.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer lockTx.Rollback(ctx)
		var lockedID string
		if err := lockTx.QueryRow(ctx, `SELECT id::text FROM issue_wakeup WHERE id = $1 FOR UPDATE`, onceID).Scan(&lockedID); err != nil {
			t.Fatalf("lock issue_wakeup: %v", err)
		}

		resp := claimWithJoined(t, taskID)
		_ = lockTx.Rollback(ctx)

		if got := strings.Count(resp.WakeupJoined, "Legacy locked once rule"); got != 1 {
			t.Fatalf("reclaim under row lock dropped legacy joined entry (count=%d):\n%s", got, resp.WakeupJoined)
		}
		if strings.Contains(resp.HandoffNote, "wakeup checkin") {
			t.Fatalf("reclaim under row lock restored check-in offer despite held receipt:\n%s", resp.HandoffNote)
		}
		startRun(t, taskID)
		if err := svc.CheckIn(ctx, parseUUID(issueID), parseUUID(statusRuleID), parseUUID(taskID), agent, "try silent"); err == nil {
			t.Fatal("check-in accepted despite legacy joined entry held on reclaim")
		}
		runWakeupTick(t)
		if n := wakeupRunsOf(t, onceID); n != 0 {
			t.Fatalf("once rule spawned %d extra runs", n)
		}
	})

	t.Run("started_attempt1_without_B_then_attempt2_legacy_B_fails_before_start", func(t *testing.T) {
		for _, injectStaleCtx := range []bool{false, true} {
			name := "via_create_retry_task"
			if injectStaleCtx {
				name = "via_stale_context_in_join"
			}
			t.Run(name, func(t *testing.T) {
				rt := dbfx.Runtime(t, "legacy-anc-rt-"+name, testutil.Cols{"provider": "claude"})
				agent := dbfx.Agent(t, "legacy-anc-agent-"+name, rt)
				issueID := dbfx.Issue(t, "legacy ancestor "+name)
				t.Cleanup(func() { cleanupChildDoneIssue(issueID) })

				statusRuleID := createRule(t, issueID, agent, pgtype.UUID{}, service.WakeupInput{
					Kind: "event", Mode: "continuous",
					EventTypes:  []string{"issue.status_changed"},
					Instruction: "Watch status changes",
				})
				setStatusAsRun(t, issueID, "in_progress", "", "")
				runWakeupTick(t)
				var attempt1 string
				dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE context->>'wakeup_id' = $1 AND status = 'queued'`, statusRuleID).Scan(&attempt1)
				dbfx.Exec(t, `UPDATE agent_task_queue SET max_attempts = 4 WHERE id = $1`, attempt1)

				// Attempt 1 starts WITHOUT rule B and times out -> attempt 2.
				_ = claimWithJoined(t, attempt1)
				startRun(t, attempt1)
				_, transitioned, err := testHandler.TaskService.FailTaskWithTransition(ctx, parseUUID(attempt1), protocol.TaskFailRequest{
					Error:         "execution timeout",
					FailureReason: string(taskfailure.ReasonTimeout),
				})
				if err != nil || !transitioned {
					t.Fatalf("timeout attempt 1: transitioned=%t err=%v", transitioned, err)
				}
				var attempt2 string
				dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE retry_of_task_id = $1`, attempt1).Scan(&attempt2)

				// Rule B joins attempt 2 as a legacy entry (without task_id), then attempt 2 fails BEFORE starting.
				ruleB := createRule(t, issueID, agent, pgtype.UUID{}, service.WakeupInput{
					Kind: "event", Mode: "once",
					EventTypes:  []string{"comment.created"},
					Instruction: "Legacy rule B on attempt 2",
				})
				commentOn(t, issueID, "Trigger B for attempt 2", "", "")
				runWakeupTick(t)
				resp2 := claimWithJoined(t, attempt2)
				if strings.Count(resp2.WakeupJoined, "Legacy rule B on attempt 2") != 1 {
					t.Fatalf("attempt 2 missing B:\n%s", resp2.WakeupJoined)
				}
				stripTaskIDFromJoined(t, attempt2)
				var attempt2LegacyCtx []byte
				dbfx.QueryRow(t, `SELECT context FROM agent_task_queue WHERE id = $1`, attempt2).Scan(&attempt2LegacyCtx)

				_, transitioned, err = testHandler.TaskService.FailTaskWithTransition(ctx, parseUUID(attempt2), protocol.TaskFailRequest{
					Error:         "skill bundle unavailable",
					FailureReason: string(taskfailure.ReasonSkillBundleUnavailable),
				})
				if err != nil || !transitioned {
					t.Fatalf("pre-start fail attempt 2: transitioned=%t err=%v", transitioned, err)
				}
				var attempt3 string
				dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE retry_of_task_id = $1`, attempt2).Scan(&attempt3)
				if injectStaleCtx {
					dbfx.Exec(t, `UPDATE agent_task_queue SET context = $2 WHERE id = $1`, attempt3, attempt2LegacyCtx)
				}

				// Disable B before attempt 3 claims: attempt 3 must NOT receive B.
				if _, err := svc.Disable(ctx, parseUUID(issueID), parseUUID(ruleB), parseUUID(testUserID)); err != nil {
					t.Fatal(err)
				}
				runWakeupTick(t)

				resp3 := claimWithJoined(t, attempt3)
				if strings.Contains(resp3.WakeupJoined, "Legacy rule B on attempt 2") {
					t.Fatalf("attempt 3 leaked disabled unstarted legacy rule B:\n%s", resp3.WakeupJoined)
				}
				if !strings.Contains(resp3.HandoffNote, "wakeup checkin") {
					t.Fatalf("attempt 3 HandoffNote should restore check-in offer:\n%s", resp3.HandoffNote)
				}
				startRun(t, attempt3)
				if err := svc.CheckIn(ctx, parseUUID(issueID), parseUUID(statusRuleID), parseUUID(attempt3), agent, "quiet"); err != nil {
					t.Fatalf("attempt 3 check-in should succeed after disabled legacy B dropped: %v", err)
				}
			})
		}
	})
}

// Nit regression: when a joined rule is disabled before a same-task reclaim,
// the reclaim response must recompute HandoffNote from the raw DB handoff note
// so the check-in offer is restored alongside check-in eligibility.
func TestWakeupSameTaskReclaimRestoresCheckInOfferWhenJoinedRuleDisabled(t *testing.T) {
	ctx := context.Background()
	svc := &service.IssueWakeupService{Tasks: testHandler.TaskService}
	rt := dbfx.Runtime(t, "reclaim-offer-rt", testutil.Cols{"provider": "claude"})
	agent := dbfx.Agent(t, "reclaim-offer-agent", rt)
	issueID := dbfx.Issue(t, "reclaim restores checkin offer")
	t.Cleanup(func() { cleanupChildDoneIssue(issueID) })

	claimWithJoined := func(t *testing.T, taskID string) AgentTaskResponse {
		t.Helper()
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'dispatched', dispatched_at = clock_timestamp() WHERE id = $1`, taskID)
		task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(taskID))
		if err != nil {
			t.Fatal(err)
		}
		runtime, err := testHandler.Queries.GetAgentRuntime(ctx, task.RuntimeID)
		if err != nil {
			t.Fatal(err)
		}
		req := newOwnerDaemonRequest("POST", "/claim", nil)
		req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityJoinedWakeupsV1)
		resp, _, _, _, _, failure := testHandler.buildClaimedTaskResponse(req, &task, runtime, uuidToString(task.RuntimeID), testWorkspaceID)
		if failure != nil {
			t.Fatalf("claim %s failed: %+v", taskID, failure)
		}
		return resp
	}

	statusRuleID := createRule(t, issueID, agent, pgtype.UUID{}, service.WakeupInput{
		Kind: "event", Mode: "continuous",
		EventTypes:  []string{"issue.status_changed"},
		Instruction: "Watch status changes",
	})
	onceID := createRule(t, issueID, agent, pgtype.UUID{}, service.WakeupInput{
		Kind: "event", Mode: "once",
		EventTypes:  []string{"comment.created"},
		Instruction: "Temporary once rule",
	})
	setStatusAsRun(t, issueID, "in_progress", "", "")
	runWakeupTick(t)
	var taskID string
	dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE context->>'wakeup_id' = $1 AND status = 'queued'`, statusRuleID).Scan(&taskID)
	commentOn(t, issueID, "Trigger temporary once rule", "", "")
	runWakeupTick(t)

	// Claim 1 joins onceID -> strips check-in offer.
	resp1 := claimWithJoined(t, taskID)
	if !strings.Contains(resp1.WakeupJoined, "Temporary once rule") {
		t.Fatalf("claim 1 missing joined rule:\n%s", resp1.WakeupJoined)
	}
	if strings.Contains(resp1.HandoffNote, "wakeup checkin") {
		t.Fatalf("claim 1 should strip check-in offer:\n%s", resp1.HandoffNote)
	}

	// Disable onceID before same-task reclaim.
	if _, err := svc.Disable(ctx, parseUUID(issueID), parseUUID(onceID), parseUUID(testUserID)); err != nil {
		t.Fatal(err)
	}
	resp2 := claimWithJoined(t, taskID)
	if resp2.WakeupJoined != "" {
		t.Fatalf("reclaim should drop disabled joined rule, got:\n%s", resp2.WakeupJoined)
	}
	if !strings.Contains(resp2.HandoffNote, "wakeup checkin") {
		t.Fatalf("reclaim failed to restore check-in offer in HandoffNote:\n%s", resp2.HandoffNote)
	}
	startRun(t, taskID)
	if err := svc.CheckIn(ctx, parseUUID(issueID), parseUUID(statusRuleID), parseUUID(taskID), agent, "checked cleanly"); err != nil {
		t.Fatalf("check-in should succeed after reclaim dropped disabled rule: %v", err)
	}
}

// Rolling-upgrade regression: when attempt 1 was claimed by an older server
// binary (context has no wakeup_base_chain and wakeup_joined entries have no
// task_id or chain), and attempt 1 fails before starting with
// skill_bundle_unavailable under the new binary, attempt 2 must count the
// re-reserved continuous rule B only once in wakeup_chain (under both
// scheduler/claim orderings) so completing attempt 2 does not falsely pause B
// as a loop, while a genuine subsequent loop is still caught.
func TestWakeupJoinedLegacyUpgradeContinuousChainNotDuplicated(t *testing.T) {
	ctx := context.Background()
	claimWithJoined := func(t *testing.T, taskID string) AgentTaskResponse {
		t.Helper()
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'dispatched', dispatched_at = clock_timestamp() WHERE id = $1`, taskID)
		task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(taskID))
		if err != nil {
			t.Fatal(err)
		}
		rt, err := testHandler.Queries.GetAgentRuntime(ctx, task.RuntimeID)
		if err != nil {
			t.Fatal(err)
		}
		req := newOwnerDaemonRequest("POST", "/claim", nil)
		req.Header.Set("X-Client-Capabilities", protocol.DaemonCapabilityJoinedWakeupsV1)
		resp, _, _, _, _, failure := testHandler.buildClaimedTaskResponse(req, &task, rt, uuidToString(task.RuntimeID), testWorkspaceID)
		if failure != nil {
			t.Fatalf("claim %s failed: %+v", taskID, failure)
		}
		return resp
	}
	stripNewJoinFieldsToSimulateMain := func(t *testing.T, taskID string) {
		t.Helper()
		dbfx.Exec(t, `
			UPDATE agent_task_queue
			SET context = jsonb_set(
				context - 'wakeup_base_chain',
				'{wakeup_joined}',
				COALESCE((SELECT jsonb_agg(e - 'task_id' - 'chain') FROM jsonb_array_elements(context->'wakeup_joined') AS e), '[]'::jsonb)
			)
			WHERE id = $1
		`, taskID)
	}

	for _, tickFirst := range []bool{false, true} {
		name := "retry_claims_before_scheduler"
		if tickFirst {
			name = "scheduler_runs_before_retry_claims"
		}
		t.Run(name, func(t *testing.T) {
			rt := dbfx.Runtime(t, "upgrade-chain-rt-"+name, testutil.Cols{"provider": "claude"})
			agent := dbfx.Agent(t, "upgrade-chain-agent-"+name, rt)
			issueID := dbfx.Issue(t, "upgrade chain "+name)
			t.Cleanup(func() { cleanupChildDoneIssue(issueID) })

			statusRuleID := createRule(t, issueID, agent, pgtype.UUID{}, service.WakeupInput{
				Kind: "event", Mode: "continuous",
				EventTypes:  []string{"issue.status_changed"},
				Instruction: "Watch status changes",
			})
			contRuleID := createRule(t, issueID, agent, pgtype.UUID{}, service.WakeupInput{
				Kind: "event", Mode: "continuous",
				EventTypes:  []string{"comment.created", "task.completed"},
				Instruction: "Upgrade continuous rule B",
			})
			setStatusAsRun(t, issueID, "in_progress", "", "")
			runWakeupTick(t)
			var attempt1 string
			dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE context->>'wakeup_id' = $1 AND status = 'queued'`, statusRuleID).Scan(&attempt1)
			commentOn(t, issueID, "Trigger B before upgrade", "", "")
			runWakeupTick(t)

			resp1 := claimWithJoined(t, attempt1)
			if strings.Count(resp1.WakeupJoined, "Upgrade continuous rule B") != 1 {
				t.Fatalf("attempt 1 missing B:\n%s", resp1.WakeupJoined)
			}
			// Simulate main's claim payload: no wakeup_base_chain, no entry task_id, no entry chain.
			stripNewJoinFieldsToSimulateMain(t, attempt1)

			// New binary handles pre-start failure and auto-retry.
			_, transitioned, err := testHandler.TaskService.FailTaskWithTransition(ctx, parseUUID(attempt1), protocol.TaskFailRequest{
				Error:         "skill bundle unavailable",
				FailureReason: string(taskfailure.ReasonSkillBundleUnavailable),
			})
			if err != nil || !transitioned {
				t.Fatalf("FailTaskWithTransition: transitioned=%t err=%v", transitioned, err)
			}
			var attempt2 string
			dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE retry_of_task_id = $1`, attempt1).Scan(&attempt2)
			if attempt2 == "" {
				t.Fatal("expected retry attempt 2")
			}

			if tickFirst {
				runWakeupTick(t)
			}
			resp2 := claimWithJoined(t, attempt2)
			if got := strings.Count(resp2.WakeupJoined, "Upgrade continuous rule B"); got != 1 {
				t.Fatalf("attempt 2 joined B count = %d, want 1:\n%s", got, resp2.WakeupJoined)
			}

			var ctxPayload struct {
				Chain []string `json:"wakeup_chain"`
			}
			var rawCtx []byte
			dbfx.QueryRow(t, `SELECT context FROM agent_task_queue WHERE id = $1`, attempt2).Scan(&rawCtx)
			_ = json.Unmarshal(rawCtx, &ctxPayload)
			bCount := 0
			for _, id := range ctxPayload.Chain {
				if id == contRuleID {
					bCount++
				}
			}
			if bCount != 1 {
				t.Fatalf("attempt 2 wakeup_chain = %v (B appears %d times, want 1)", ctxPayload.Chain, bCount)
			}

			startRun(t, attempt2)
			runWakeupTick(t)
			out, _ := json.Marshal(protocol.TaskCompletedPayload{Output: "Done on upgrade retry."})
			if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(attempt2), out, "", "", "", false, "", ""); err != nil {
				t.Fatal(err)
			}
			runWakeupTick(t)

			var bEnabled bool
			var bPaused pgtype.Text
			dbfx.QueryRow(t, `SELECT enabled, paused_reason FROM issue_wakeup WHERE id = $1`, contRuleID).Scan(&bEnabled, &bPaused)
			if !bEnabled || bPaused.String != "" {
				t.Fatalf("B was falsely paused after upgrade retry: enabled=%t paused=%q", bEnabled, bPaused.String)
			}
			var followUpID string
			dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE context->>'wakeup_id' = $1 AND status = 'queued'`, contRuleID).Scan(&followUpID)
			if followUpID == "" {
				t.Fatal("expected B to enqueue a normal follow-up run")
			}

			// Verify genuine cross-rule loop is still caught.
			otherAgent := dbfx.Agent(t, "upgrade-chain-other-"+name, rt)
			otherRuleID := createRule(t, issueID, otherAgent, pgtype.UUID{}, service.WakeupInput{
				Kind: "event", Mode: "continuous",
				EventTypes:  []string{"comment.created"},
				Instruction: "Other agent watches comments",
			})
			_ = claimWithJoined(t, followUpID)
			startRun(t, followUpID)
			commentOn(t, issueID, "B follow-up comment", agent, followUpID)
			out2, _ := json.Marshal(protocol.TaskCompletedPayload{Output: "Follow-up done."})
			if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(followUpID), out2, "", "", "", false, "", ""); err != nil {
				t.Fatal(err)
			}
			runWakeupTick(t)
			var otherTaskID string
			dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE context->>'wakeup_id' = $1 AND status = 'queued'`, otherRuleID).Scan(&otherTaskID)
			if otherTaskID == "" {
				t.Fatal("expected otherRule to wake on B's comment")
			}
			_ = claimWithJoined(t, otherTaskID)
			startRun(t, otherTaskID)
			out3, _ := json.Marshal(protocol.TaskCompletedPayload{Output: "Other done."})
			if _, err := testHandler.TaskService.CompleteTask(ctx, parseUUID(otherTaskID), out3, "", "", "", false, "", ""); err != nil {
				t.Fatal(err)
			}
			runWakeupTick(t)
			dbfx.QueryRow(t, `SELECT enabled, paused_reason FROM issue_wakeup WHERE id = $1`, contRuleID).Scan(&bEnabled, &bPaused)
			if bEnabled || bPaused.String != "loop" {
				t.Fatalf("genuine loop on B was not paused: enabled=%t paused=%q", bEnabled, bPaused.String)
			}
		})
	}
}

// Nit regression: rebuilding wakeup_chain in CreateRetryTask on a pre-start
// failure must cap the rebuilt array to the trailing 32 entries (matching
// wakeupChainLimit), even when inherited joined entries plus base_chain exceed 32.
func TestWakeupJoinedRetryChainRebuiltCappedAtLimit(t *testing.T) {
	ctx := context.Background()
	rt := dbfx.Runtime(t, "chain-cap-rt", testutil.Cols{"provider": "claude"})
	agent := dbfx.Agent(t, "chain-cap-agent", rt)
	issueID := dbfx.Issue(t, "chain cap retry")
	t.Cleanup(func() { cleanupChildDoneIssue(issueID) })

	baseRuleID := createRule(t, issueID, agent, pgtype.UUID{}, service.WakeupInput{
		Kind: "event", Mode: "continuous",
		EventTypes:  []string{"issue.status_changed"},
		Instruction: "Base rule",
	})
	attempt1 := dbfx.Task(t, agent, testutil.Cols{
		"issue_id":            issueID,
		"runtime_id":          rt,
		"status":              "running",
		"started_at":          testutil.Raw("clock_timestamp()"),
		"max_attempts":        4,
		"originator_user_id":  testUserID,
		"accountable_user_id": testUserID,
	})
	joined := make([]map[string]any, 0, 16)
	fullChain := []string{baseRuleID}
	for i := range 16 {
		up := fmt.Sprintf("upstream-%02d", i)
		wid := fmt.Sprintf("rule-%02d", i)
		joined = append(joined, map[string]any{
			"wakeup_id":       wid,
			"wakeup_revision": 1,
			"note":            "note",
			"task_id":         attempt1,
			"chain":           []string{up, wid},
		})
		fullChain = append(fullChain, up, wid)
	}
	// Total base (1) + 16*2 (32) = 33 entries; attempt 1 keeps trailing 32.
	// Production dispatch stamps wakeup_revision alongside wakeup_id
	// (IssueWakeupService.Create); CheckClaim refuses tasks without it, so the
	// retry-time gate may rely on the pair.
	ctxJSON, _ := json.Marshal(map[string]any{
		"wakeup_id":         baseRuleID,
		"wakeup_revision":   1,
		"wakeup_base_chain": []string{baseRuleID},
		"wakeup_joined":     joined,
		"wakeup_chain":      fullChain[len(fullChain)-32:],
	})
	dbfx.Exec(t, `UPDATE agent_task_queue SET context = $2 WHERE id = $1`, attempt1, ctxJSON)

	// Attempt 1 (started) fails with provider_network -> attempt 2 inherits 32.
	_, transitioned, err := testHandler.TaskService.FailTaskWithTransition(ctx, parseUUID(attempt1), protocol.TaskFailRequest{
		Error:         "provider network blip",
		FailureReason: string(taskfailure.ReasonAgentProviderNetwork),
	})
	if err != nil || !transitioned {
		t.Fatalf("fail attempt 1: transitioned=%t err=%v", transitioned, err)
	}
	var attempt2 string
	dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE retry_of_task_id = $1`, attempt1).Scan(&attempt2)
	chainLen := func(taskID string) int {
		var raw []byte
		dbfx.QueryRow(t, `SELECT context FROM agent_task_queue WHERE id = $1`, taskID).Scan(&raw)
		var p struct {
			Chain []string `json:"wakeup_chain"`
		}
		_ = json.Unmarshal(raw, &p)
		return len(p.Chain)
	}
	if n := chainLen(attempt2); n != 32 {
		t.Fatalf("attempt 2 wakeup_chain len = %d, want 32", n)
	}

	// Attempt 2 fails BEFORE starting (skill_bundle_unavailable) -> CreateRetryTask
	// rebuilds wakeup_chain from base_chain (1) + 16 inherited entries (32) = 33,
	// and must cap to the trailing 32.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'dispatched', dispatched_at = clock_timestamp() WHERE id = $1`, attempt2)
	_, transitioned, err = testHandler.TaskService.FailTaskWithTransition(ctx, parseUUID(attempt2), protocol.TaskFailRequest{
		Error:         "skill bundle unavailable",
		FailureReason: string(taskfailure.ReasonSkillBundleUnavailable),
	})
	if err != nil || !transitioned {
		t.Fatalf("fail attempt 2: transitioned=%t err=%v", transitioned, err)
	}
	var attempt3 string
	dbfx.QueryRow(t, `SELECT id::text FROM agent_task_queue WHERE retry_of_task_id = $1`, attempt2).Scan(&attempt3)
	if n := chainLen(attempt3); n != 32 {
		t.Fatalf("attempt 3 rebuilt wakeup_chain len = %d, want 32", n)
	}
}

// startRun marks a claimed run started, as the daemon's start call does.
func startRun(t *testing.T, taskID string) {
	t.Helper()
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'running', started_at = clock_timestamp() WHERE id = $1`, taskID)
}

func createRule(t *testing.T, issueID, agentID string, source pgtype.UUID, in service.WakeupInput) string {
	t.Helper()
	in.AgentID = agentID
	w, err := (&service.IssueWakeupService{Tasks: testHandler.TaskService}).Create(context.Background(), parseUUID(issueID), parseUUID(testUserID), source, in)
	if err != nil {
		t.Fatal(err)
	}
	return uuidToString(w.ID)
}

// #8849: the parent's agent closes the last sub-issue of a stage from its own
// run on the parent. That run knows, so the rule records the stage without
// queuing a second run; once that run has ended, or when someone else closes
// the stage, the agent is woken as before.
func TestChildDoneDoesNotWakeTheRunThatClosedTheStage(t *testing.T) {
	cases := []struct {
		name      string
		runStatus string
		byAgent   bool
		wantRuns  int
		wantEntry string
	}{
		{"own run still going", "running", true, 0, "acknowledged"},
		{"own run already ended", "completed", true, 1, "woke"},
		{"someone else closed it", "running", false, 1, "woke"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fx := newChildDoneFixture(t, "in_progress")
			agentID := handlerTestAgentID(t)
			setIssueAssigneeDirect(t, fx.parent.ID, "agent", agentID)
			run := dbfx.Task(t, agentID, testutil.Cols{"issue_id": fx.parent.ID, "runtime_id": testRuntimeID, "status": tc.runStatus})
			if tc.byAgent {
				setStatusAsRun(t, fx.child.ID, "done", agentID, run)
			} else {
				updateChildStatus(t, fx.child.ID, "done")
			}
			if runs := childDoneRuns(t, fx.parent.ID); len(runs) != tc.wantRuns {
				t.Fatalf("runs = %+v, want %d", runs, tc.wantRuns)
			}
			if entries := childDoneEntries(t, fx.parent.ID); len(entries) != 1 || entries[0].Outcome != tc.wantEntry {
				t.Fatalf("entries = %+v, want %s", entries, tc.wantEntry)
			}
		})
	}
}

// A comment from the agent itself never wakes it; a member's comment does.
func TestWakeupSkipsTheAgentsOwnComment(t *testing.T) {
	issue := dbfx.Issue(t, "own comment")
	t.Cleanup(func() { cleanupChildDoneIssue(issue) })
	agentID := handlerTestAgentID(t)
	rule := createRule(t, issue, agentID, pgtype.UUID{}, service.WakeupInput{Instruction: "Reply to new comments", Kind: "event", Mode: "continuous", EventTypes: []string{"comment.created"}})
	run := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issue, "runtime_id": testRuntimeID, "status": "running"})

	commentOn(t, issue, "Deployed the fix.", agentID, run)
	runWakeupTick(t)
	if n := wakeupRunsOf(t, rule); n != 0 {
		t.Fatalf("the agent's own comment started %d runs", n)
	}
	if outcome, _ := lastWakeupOutcome(t, issue); outcome != "acknowledged" {
		t.Fatalf("outcome = %q, want acknowledged", outcome)
	}

	commentOn(t, issue, "Can you double-check staging?", "", "")
	runWakeupTick(t)
	if n := wakeupRunsOf(t, rule); n != 1 {
		t.Fatalf("a member's comment started %d runs, want 1", n)
	}
}

// A rule that fires while its agent already has a run waiting on the issue
// keeps its inputs for that run: no second run, and the run carries the
// instruction and every fact once it is claimed.
func TestWakeupJoinsTheAgentsWaitingRun(t *testing.T) {
	issue := dbfx.Issue(t, "join waiting run")
	t.Cleanup(func() { cleanupChildDoneIssue(issue) })
	agentID := handlerTestAgentID(t)
	setIssueAssigneeDirect(t, issue, "agent", agentID)
	waiting := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issue, "runtime_id": testRuntimeID, "status": "queued", "originator_user_id": testUserID, "accountable_user_id": testUserID})
	rule := createRule(t, issue, agentID, pgtype.UUID{}, service.WakeupInput{Instruction: "Summarize the discussion", Kind: "event", Mode: "continuous", EventTypes: []string{"comment.created"}})

	commentOn(t, issue, "Here is more context.", "", "")
	runWakeupTick(t)
	commentOn(t, issue, "One more thing.", "", "")
	runWakeupTick(t)
	if n := wakeupRunsOf(t, rule); n != 0 {
		t.Fatalf("the rule queued %d runs of its own", n)
	}

	notes := claimRun(t, waiting, true)
	if strings.Count(notes, "Wakeup "+rule) != 1 || !strings.Contains(notes, "Summarize the discussion") || strings.Count(notes, "comment.created") != 2 {
		t.Fatalf("joined notes = %q", notes)
	}
	startRun(t, waiting)
	runWakeupTick(t)
	outcome, taskID := lastWakeupOutcome(t, issue)
	if outcome != "merged" || taskID != waiting {
		t.Fatalf("outcome = %q task = %q, want merged into %s", outcome, taskID, waiting)
	}
	if n := wakeupRunsOf(t, rule); n != 0 {
		t.Fatalf("the rule queued %d runs of its own", n)
	}
}

// A daemon that cannot render joined wakeups claims the waiting run without
// them; the rule then starts its own run.
func TestWakeupRunsOnItsOwnAfterAnOlderDaemonsClaim(t *testing.T) {
	issue := dbfx.Issue(t, "older daemon")
	t.Cleanup(func() { cleanupChildDoneIssue(issue) })
	agentID := handlerTestAgentID(t)
	waiting := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issue, "runtime_id": testRuntimeID, "status": "queued", "originator_user_id": testUserID, "accountable_user_id": testUserID})
	rule := createRule(t, issue, agentID, pgtype.UUID{}, service.WakeupInput{Instruction: "Summarize the discussion", Kind: "event", EventTypes: []string{"comment.created"}})

	commentOn(t, issue, "Here is more context.", "", "")
	runWakeupTick(t)
	if notes := claimRun(t, waiting, false); notes != "" {
		t.Fatalf("an older daemon's claim got %q", notes)
	}
	runWakeupTick(t)
	if n := wakeupRunsOf(t, rule); n != 1 {
		t.Fatalf("runs of the rule = %d, want 1", n)
	}
}

// A condition the agent's own unfinished run satisfied does not wake it when
// the agent set up the rule; a person's rule still does, because the running
// agent does not have that instruction.
func TestConditionRuleAndTheAgentsOwnChange(t *testing.T) {
	cases := []struct {
		name     string
		ownRule  bool
		wantRuns int
	}{
		{"rule the agent set up", true, 0},
		{"rule a person set up", false, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			issue := dbfx.Issue(t, "own condition", testutil.Cols{"status": "in_progress"})
			t.Cleanup(func() { cleanupChildDoneIssue(issue) })
			agentID := handlerTestAgentID(t)
			var source pgtype.UUID
			if tc.ownRule {
				earlier := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issue, "runtime_id": testRuntimeID, "status": "completed"})
				source = parseUUID(earlier)
			}
			rule := createRule(t, issue, agentID, source, service.WakeupInput{Instruction: "Run the release checklist", Kind: "event",
				Condition: json.RawMessage(`{"type":"issue_field","field":"status","value":"in_review"}`)})
			runWakeupTick(t) // records the starting state
			run := dbfx.Task(t, agentID, testutil.Cols{"issue_id": issue, "runtime_id": testRuntimeID, "status": "running"})
			setStatusAsRun(t, issue, "in_review", agentID, run)
			runWakeupTick(t)
			if n := wakeupRunsOf(t, rule); n != tc.wantRuns {
				t.Fatalf("runs = %d, want %d", n, tc.wantRuns)
			}
		})
	}
}
