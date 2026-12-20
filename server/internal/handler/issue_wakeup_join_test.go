package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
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
// 1. A member supplement bound to attempt 1 (delivered, undelivered, or after
//    an earlier check-in) must still forbid check-in and strip the check-in
//    offer on attempt 2 after a timeout retry, producing a fallback comment.
// 2. A once wakeup joined and consumed on attempt 1 must survive claim-time
//    JoinWaitingWakeups on attempt 2 after a timeout retry, keep its joined
//    instruction, forbid check-in, and produce a fallback comment.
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
		name           string
		checkinBefore  bool
		deliverBefore  bool
	}{
		{name: "supplement_delivered_before_timeout", deliverBefore: true},
		{name: "supplement_undelivered_before_timeout", deliverBefore: false},
		{name: "checkin_then_supplement_before_timeout", checkinBefore: true, deliverBefore: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			issueID := dbfx.Issue(t, "supplement retry "+tc.name)
			t.Cleanup(func() { cleanupChildDoneIssue(issueID) })
			agent := handlerTestAgentID(t)
			dbfx.Exec(t, `UPDATE agent_runtime SET provider = 'claude' WHERE id = (SELECT runtime_id FROM agent WHERE id = $1)`, agent)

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
