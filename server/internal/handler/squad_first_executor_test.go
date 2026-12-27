package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type firstExecutorFixture struct {
	squadID       string
	leaderSquadID string
	leaderID      string
	memberA       string
	memberB       string
	outsider      string
	offlineMember string
	archivedMem   string
	leaderRT      string
	rtA           string
	rtB           string
	offlineRT     string
}

func newFirstExecutorFixture(t *testing.T) firstExecutorFixture {
	t.Helper()
	var f firstExecutorFixture
	f.leaderRT = dbfx.Runtime(t, "FE Leader RT")
	f.leaderID = dbfx.Agent(t, "FE Leader", f.leaderRT)
	f.rtA = dbfx.Runtime(t, "FE MemberA RT")
	f.memberA = dbfx.Agent(t, "FE Builder", f.rtA)
	f.rtB = dbfx.Runtime(t, "FE MemberB RT")
	f.memberB = dbfx.Agent(t, "FE Reviewer", f.rtB)
	f.outsider = dbfx.Agent(t, "FE Outsider", f.rtA)
	f.offlineRT = dbfx.Runtime(t, "FE Offline RT", testutil.Cols{"status": "offline"})
	f.offlineMember = dbfx.Agent(t, "FE Offline", f.offlineRT)
	f.archivedMem = dbfx.Agent(t, "FE Archived", f.rtA)
	dbfx.Exec(t, `UPDATE agent SET archived_at = now() WHERE id = $1`, f.archivedMem)

	f.squadID = dbfx.Squad(t, "FE Direct Squad", f.leaderID, testutil.Cols{
		"handoff_mode": service.SquadHandoffModeDirect,
		"instructions": "Builder implements and @mentions Reviewer.",
	})
	for _, m := range []string{f.memberA, f.memberB, f.offlineMember, f.archivedMem} {
		dbfx.SquadMember(t, f.squadID, "agent", m)
	}

	f.leaderSquadID = dbfx.Squad(t, "FE Leader Squad", f.leaderID, testutil.Cols{
		"handoff_mode": service.SquadHandoffModeLeader,
	})
	dbfx.SquadMember(t, f.leaderSquadID, "agent", f.memberA)
	return f
}

type queuedTaskRow struct {
	ID           string
	AgentID      string
	IsLeaderTask bool
	SquadID      string
	UsageSquadID string
	Status       string
}

func loadIssueTasks(t *testing.T, issueID string) []queuedTaskRow {
	t.Helper()
	rows, err := testPool.Query(t.Context(), `
		SELECT id::text, agent_id::text, is_leader_task,
		       COALESCE(squad_id::text, ''), COALESCE(usage_squad_id::text, ''), status
		FROM agent_task_queue
		WHERE issue_id = $1
		ORDER BY created_at ASC, id ASC`, issueID)
	if err != nil {
		t.Fatalf("query tasks: %v", err)
	}
	defer rows.Close()
	var out []queuedTaskRow
	for rows.Next() {
		var r queuedTaskRow
		if err := rows.Scan(&r.ID, &r.AgentID, &r.IsLeaderTask, &r.SquadID, &r.UsageSquadID, &r.Status); err != nil {
			t.Fatalf("scan task: %v", err)
		}
		out = append(out, r)
	}
	return out
}

func TestCreateIssueDirectSquadFirstExecutorHappyPathAndClaimBrief(t *testing.T) {
	f := newFirstExecutorFixture(t)

	req := newRequest(http.MethodPost, "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
		"title":             "Direct first executor happy path",
		"description":       "Implement and hand off to reviewer.",
		"status":            "todo",
		"assignee_type":     "squad",
		"assignee_id":       f.squadID,
		"first_executor_id": f.memberA,
	})
	var created CreateIssueResponse
	testutil.Call(t, testHandler.CreateIssue, req).Want(http.StatusCreated).JSON(&created)
	t.Cleanup(func() {
		del := withURLParam(newRequest(http.MethodDelete, "/api/issues/"+created.ID, nil), "id", created.ID)
		testHandler.DeleteIssue(httptest.NewRecorder(), del)
	})

	if created.AssigneeType == nil || *created.AssigneeType != "squad" || created.AssigneeID == nil || *created.AssigneeID != f.squadID {
		t.Fatalf("issue assignee = %v/%v, want squad/%s", created.AssigneeType, created.AssigneeID, f.squadID)
	}
	if created.RunOutcome == nil || created.RunOutcome.TargetType != "squad" || created.RunOutcome.TargetID != f.squadID || created.RunOutcome.Status != DispatchQueued {
		t.Fatalf("unexpected run_outcome: %#v", created.RunOutcome)
	}

	tasks := loadIssueTasks(t, created.ID)
	if len(tasks) != 1 {
		t.Fatalf("expected exactly 1 queued task, got %d: %#v", len(tasks), tasks)
	}
	task := tasks[0]
	if task.AgentID != f.memberA || task.IsLeaderTask || task.SquadID != "" || task.UsageSquadID != f.squadID {
		t.Fatalf("task = %#v, want agent=%s is_leader=false squad_id='' usage_squad_id=%s", task, f.memberA, f.squadID)
	}

	// Verify squad_handoff dispatch activity recorded.
	handoffs, err := testHandler.Queries.ListRecentSquadHandoffs(t.Context(), db.ListRecentSquadHandoffsParams{
		IssueID: parseUUID(created.ID), RowLimit: 10,
	})
	if err != nil {
		t.Fatalf("list squad handoffs: %v", err)
	}
	if len(handoffs) != 1 {
		t.Fatalf("expected 1 squad_handoff activity, got %d", len(handoffs))
	}
	var hd map[string]string
	if err := json.Unmarshal(handoffs[0].Details, &hd); err != nil {
		t.Fatalf("unmarshal handoff details: %v", err)
	}
	if hd["kind"] != "dispatch" || hd["to_id"] != f.memberA || hd["squad_id"] != f.squadID {
		t.Fatalf("handoff details = %#v", hd)
	}

	// Claim the task on memberA's runtime and verify Squad Member Brief + Direct rules are injected.
	claimReq := withURLParam(newRequest(http.MethodPost, "/api/daemon/runtimes/"+f.rtA+"/tasks/claim", map[string]any{}), "runtimeId", f.rtA)
	var claimResp struct {
		Task *AgentTaskResponse `json:"task"`
	}
	testutil.Call(t, testHandler.ClaimTaskByRuntime, claimReq).Want(http.StatusOK).JSON(&claimResp)
	if claimResp.Task == nil || claimResp.Task.ID != task.ID {
		t.Fatalf("claimed task = %#v, want %s", claimResp.Task, task.ID)
	}
	if claimResp.Task.IsLeaderTask || claimResp.Task.SquadID != "" {
		t.Fatalf("claimed wire role is_leader=%v squad_id=%q, want false/''", claimResp.Task.IsLeaderTask, claimResp.Task.SquadID)
	}
	instr := claimResp.Task.Agent.Instructions
	if !strings.Contains(instr, "## Squad Member Brief") || !strings.Contains(instr, "hand the issue to each other directly") {
		t.Fatalf("claimed instructions missing squad member brief/direct handoff:\n%s", instr)
	}
	if strings.Contains(instr, "## Squad Operating Protocol") {
		t.Fatalf("non-leader member claim must not contain Squad Operating Protocol")
	}

	// MemberA hands off to MemberB via @mention — leader must NOT be woken.
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'running' WHERE id = $1`, task.ID)
	commentReq := withURLParam(newRequest(http.MethodPost, "/api/issues/"+created.ID+"/comments", map[string]any{
		"content": "Implemented. Passing to [@FE Reviewer](mention://agent/" + f.memberB + ") for review.",
	}), "id", created.ID)
	commentReq.Header.Set("X-Agent-ID", f.memberA)
	commentReq.Header.Set("X-Task-ID", task.ID)
	testutil.Call(t, testHandler.CreateComment, commentReq).Want(http.StatusCreated)

	tasksAfter := loadIssueTasks(t, created.ID)
	var leaderCount, reviewerCount int
	for _, row := range tasksAfter {
		if row.AgentID == f.leaderID {
			leaderCount++
		}
		if row.AgentID == f.memberB && row.Status == "queued" {
			reviewerCount++
		}
	}
	if leaderCount != 0 || reviewerCount != 1 {
		t.Fatalf("after memberA->memberB handoff: leader=%d reviewer=%d (want 0, 1)", leaderCount, reviewerCount)
	}
}

func TestCreateIssueFirstExecutorFallbacksAndPermissions(t *testing.T) {
	f := newFirstExecutorFixture(t)

	// Create a second user who owns a private member in f.squadID and a private-leader squad.
	otherUserID := dbfx.User(t, "FE Private Owner", "fe-private-owner@example.test")
	dbfx.Member(t, testWorkspaceID, otherUserID, "member")
	otherRT := dbfx.Runtime(t, "FE Other RT", testutil.Cols{"owner_id": otherUserID})
	privateMember := dbfx.Agent(t, "FE Private Member", otherRT, testutil.Cols{"owner_id": otherUserID, "visibility": "private"})
	dbfx.SquadMember(t, f.squadID, "agent", privateMember)

	privateLeader := dbfx.Agent(t, "FE Private Leader", otherRT, testutil.Cols{"owner_id": otherUserID, "visibility": "private"})
	privateSquad := dbfx.Squad(t, "FE Private Squad", privateLeader, testutil.Cols{
		"creator_id":   otherUserID,
		"handoff_mode": service.SquadHandoffModeDirect,
	})
	dbfx.SquadMember(t, privateSquad, "agent", f.memberA)

	// Private project accessible to testUserID (owner of leader & memberA), NOT accessible to otherUserID.
	privateProject := dbfx.Project(t, "FE Private Project", testutil.Cols{"visibility": projectaccess.VisibilityPrivate})
	dbfx.Exec(t, `INSERT INTO project_member (project_id, workspace_id, user_id) VALUES ($1, $2, $3)`, privateProject, testWorkspaceID, testUserID)
	otherWorkspaceAgent := dbfx.Agent(t, "FE OtherOwner WorkspaceAgent", otherRT, testutil.Cols{"owner_id": otherUserID, "visibility": "workspace"})
	dbfx.SquadMember(t, f.squadID, "agent", otherWorkspaceAgent)

	cases := []struct {
		name         string
		body         map[string]any
		wantStatus   int
		wantAgentID  string
		wantIsLeader bool
	}{
		{
			name:       "no_hint_wakes_leader",
			body:       map[string]any{"title": "fe-no-hint", "assignee_type": "squad", "assignee_id": f.squadID},
			wantStatus: http.StatusCreated, wantAgentID: f.leaderID, wantIsLeader: true,
		},
		{
			name:       "leader_id_as_hint_wakes_leader_as_leader",
			body:       map[string]any{"title": "fe-leader-hint", "assignee_type": "squad", "assignee_id": f.squadID, "first_executor_id": f.leaderID},
			wantStatus: http.StatusCreated, wantAgentID: f.leaderID, wantIsLeader: true,
		},
		{
			name:       "non_member_falls_back_to_leader",
			body:       map[string]any{"title": "fe-non-member", "assignee_type": "squad", "assignee_id": f.squadID, "first_executor_id": f.outsider},
			wantStatus: http.StatusCreated, wantAgentID: f.leaderID, wantIsLeader: true,
		},
		{
			name:       "offline_member_falls_back_to_leader",
			body:       map[string]any{"title": "fe-offline", "assignee_type": "squad", "assignee_id": f.squadID, "first_executor_id": f.offlineMember},
			wantStatus: http.StatusCreated, wantAgentID: f.leaderID, wantIsLeader: true,
		},
		{
			name:       "archived_member_falls_back_to_leader",
			body:       map[string]any{"title": "fe-archived", "assignee_type": "squad", "assignee_id": f.squadID, "first_executor_id": f.archivedMem},
			wantStatus: http.StatusCreated, wantAgentID: f.leaderID, wantIsLeader: true,
		},
		{
			name:       "leader_mode_squad_falls_back_to_leader",
			body:       map[string]any{"title": "fe-leader-mode", "assignee_type": "squad", "assignee_id": f.leaderSquadID, "first_executor_id": f.memberA},
			wantStatus: http.StatusCreated, wantAgentID: f.leaderID, wantIsLeader: true,
		},
		{
			name:       "private_member_silent_fallback_without_disclosure",
			body:       map[string]any{"title": "fe-private-member", "assignee_type": "squad", "assignee_id": f.squadID, "first_executor_id": privateMember},
			wantStatus: http.StatusCreated, wantAgentID: f.leaderID, wantIsLeader: true,
		},
		{
			name:       "member_without_private_project_access_falls_back_to_leader",
			body:       map[string]any{"title": "fe-proj-denied", "project_id": privateProject, "assignee_type": "squad", "assignee_id": f.squadID, "first_executor_id": otherWorkspaceAgent},
			wantStatus: http.StatusCreated, wantAgentID: f.leaderID, wantIsLeader: true,
		},
		{
			name:       "unauthorized_squad_still_rejected_403",
			body:       map[string]any{"title": "fe-unauth-squad", "assignee_type": "squad", "assignee_id": privateSquad, "first_executor_id": f.memberA},
			wantStatus: http.StatusForbidden,
		},
		{
			name:       "malformed_uuid_returns_400",
			body:       map[string]any{"title": "fe-bad-uuid", "assignee_type": "squad", "assignee_id": f.squadID, "first_executor_id": "not-a-uuid"},
			wantStatus: http.StatusBadRequest,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := newRequest(http.MethodPost, "/api/issues?workspace_id="+testWorkspaceID, tc.body)
			res := testutil.Call(t, testHandler.CreateIssue, req).Want(tc.wantStatus)
			if tc.wantStatus != http.StatusCreated {
				return
			}
			var created CreateIssueResponse
			res.JSON(&created)
			t.Cleanup(func() {
				del := withURLParam(newRequest(http.MethodDelete, "/api/issues/"+created.ID, nil), "id", created.ID)
				testHandler.DeleteIssue(httptest.NewRecorder(), del)
			})
			tasks := loadIssueTasks(t, created.ID)
			if len(tasks) != 1 {
				t.Fatalf("expected 1 queued task, got %d: %#v", len(tasks), tasks)
			}
			if tasks[0].AgentID != tc.wantAgentID || tasks[0].IsLeaderTask != tc.wantIsLeader {
				t.Fatalf("task = %#v, want agent=%s is_leader=%v", tasks[0], tc.wantAgentID, tc.wantIsLeader)
			}
		})
	}
}

func TestFirstExecutorPreservesLifecycleSemanticsAndUpdatePaths(t *testing.T) {
	f := newFirstExecutorFixture(t)

	// 1. Parked status (backlog) does not start a run.
	backlogReq := newRequest(http.MethodPost, "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
		"title":             "fe-backlog",
		"status":            "backlog",
		"assignee_type":     "squad",
		"assignee_id":       f.squadID,
		"first_executor_id": f.memberA,
	})
	var backlogIssue CreateIssueResponse
	testutil.Call(t, testHandler.CreateIssue, backlogReq).Want(http.StatusCreated).JSON(&backlogIssue)
	t.Cleanup(func() {
		del := withURLParam(newRequest(http.MethodDelete, "/api/issues/"+backlogIssue.ID, nil), "id", backlogIssue.ID)
		testHandler.DeleteIssue(httptest.NewRecorder(), del)
	})
	if tasks := loadIssueTasks(t, backlogIssue.ID); len(tasks) != 0 {
		t.Fatalf("backlog create must not enqueue, got %#v", tasks)
	}

	// Promoting from backlog -> todo with first_executor_id dispatches directly to memberA.
	promoteReq := withURLParam(newRequest(http.MethodPut, "/api/issues/"+backlogIssue.ID, map[string]any{
		"status":            "todo",
		"first_executor_id": f.memberA,
	}), "id", backlogIssue.ID)
	testutil.Call(t, testHandler.UpdateIssue, promoteReq).Want(http.StatusOK)
	tasks := loadIssueTasks(t, backlogIssue.ID)
	if len(tasks) != 1 || tasks[0].AgentID != f.memberA || tasks[0].IsLeaderTask || tasks[0].UsageSquadID != f.squadID {
		t.Fatalf("promoted tasks = %#v, want single direct task for %s", tasks, f.memberA)
	}

	// 2. --no-start (suppress_run: true) does not enqueue.
	noStartReq := newRequest(http.MethodPost, "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
		"title":             "fe-no-start",
		"status":            "todo",
		"assignee_type":     "squad",
		"assignee_id":       f.squadID,
		"first_executor_id": f.memberA,
		"suppress_run":      true,
	})
	var noStartIssue CreateIssueResponse
	testutil.Call(t, testHandler.CreateIssue, noStartReq).Want(http.StatusCreated).JSON(&noStartIssue)
	t.Cleanup(func() {
		del := withURLParam(newRequest(http.MethodDelete, "/api/issues/"+noStartIssue.ID, nil), "id", noStartIssue.ID)
		testHandler.DeleteIssue(httptest.NewRecorder(), del)
	})
	if tasks := loadIssueTasks(t, noStartIssue.ID); len(tasks) != 0 {
		t.Fatalf("suppress_run create must not enqueue, got %#v", tasks)
	}
	if noStartIssue.RunOutcome == nil || noStartIssue.RunOutcome.ReasonCode != ReasonRunSuppressed {
		t.Fatalf("suppress_run outcome = %#v, want run_suppressed", noStartIssue.RunOutcome)
	}

	// 3. Blocked issue (--blocked-by) does not start immediately.
	blockerID := dbfx.Issue(t, "fe-open-blocker", testutil.Cols{"status": "todo"})
	blockedReq := newRequest(http.MethodPost, "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
		"title":             "fe-blocked",
		"status":            "todo",
		"assignee_type":     "squad",
		"assignee_id":       f.squadID,
		"first_executor_id": f.memberA,
		"blocked_by":        []string{blockerID},
	})
	var blockedIssue CreateIssueResponse
	testutil.Call(t, testHandler.CreateIssue, blockedReq).Want(http.StatusCreated).JSON(&blockedIssue)
	t.Cleanup(func() {
		del := withURLParam(newRequest(http.MethodDelete, "/api/issues/"+blockedIssue.ID, nil), "id", blockedIssue.ID)
		testHandler.DeleteIssue(httptest.NewRecorder(), del)
	})
	if tasks := loadIssueTasks(t, blockedIssue.ID); len(tasks) != 0 {
		t.Fatalf("blocked create must not enqueue, got %#v", tasks)
	}

	// 4. UpdateIssue assign to squad with first_executor_id + dedup on duplicate pending task.
	unassignedID := dbfx.Issue(t, "fe-assign-update", testutil.Cols{"status": "todo"})
	assignReq := withURLParam(newRequest(http.MethodPut, "/api/issues/"+unassignedID, map[string]any{
		"assignee_type":     "squad",
		"assignee_id":       f.squadID,
		"first_executor_id": f.memberA,
	}), "id", unassignedID)
	testutil.Call(t, testHandler.UpdateIssue, assignReq).Want(http.StatusOK)
	assignedTasks := loadIssueTasks(t, unassignedID)
	if len(assignedTasks) != 1 || assignedTasks[0].AgentID != f.memberA || assignedTasks[0].IsLeaderTask {
		t.Fatalf("assigned tasks = %#v, want 1 direct task for %s", assignedTasks, f.memberA)
	}

	// Reassigning back to backlog and promoting again while memberA already holds a pending task must coalesce (no double dispatch).
	dbfx.Exec(t, `UPDATE issue SET status = 'backlog' WHERE id = $1`, unassignedID)
	repromoteReq := withURLParam(newRequest(http.MethodPut, "/api/issues/"+unassignedID, map[string]any{
		"status":            "todo",
		"first_executor_id": f.memberA,
	}), "id", unassignedID)
	var repromoted IssueResponse
	testutil.Call(t, testHandler.UpdateIssue, repromoteReq).Want(http.StatusOK).JSON(&repromoted)
	if repromoted.RunOutcome == nil || repromoted.RunOutcome.Status != DispatchCoalesced {
		t.Fatalf("repromote run_outcome = %#v, want coalesced", repromoted.RunOutcome)
	}
	if after := loadIssueTasks(t, unassignedID); len(after) != 1 {
		t.Fatalf("expected still 1 task after repromote dedup, got %d: %#v", len(after), after)
	}

	// Active self-assignment suppression: when memberA is already running on the same issue,
	// memberA assigning the issue to the squad with first_executor_id = memberA must not double-dispatch.
	selfIssueID := dbfx.Issue(t, "fe-self-assign", testutil.Cols{"status": "in_progress"})
	selfTaskID := dbfx.Task(t, f.memberA, testutil.Cols{
		"runtime_id": f.rtA, "issue_id": selfIssueID, "status": "running",
		"originator_user_id": testUserID, "accountable_user_id": testUserID,
	})
	selfAssignReq := withURLParam(newRequest(http.MethodPut, "/api/issues/"+selfIssueID, map[string]any{
		"assignee_type":     "squad",
		"assignee_id":       f.squadID,
		"first_executor_id": f.memberA,
	}), "id", selfIssueID)
	selfAssignReq.Header.Set("X-Agent-ID", f.memberA)
	selfAssignReq.Header.Set("X-Task-ID", selfTaskID)
	var selfResp IssueResponse
	testutil.Call(t, testHandler.UpdateIssue, selfAssignReq).Want(http.StatusOK).JSON(&selfResp)
	if selfResp.RunOutcome == nil || selfResp.RunOutcome.ReasonCode != ReasonAlreadyActive {
		t.Fatalf("self-assign run_outcome = %#v, want already_active", selfResp.RunOutcome)
	}
	if after := loadIssueTasks(t, selfIssueID); len(after) != 1 {
		t.Fatalf("expected no duplicate task on active self-assign, got %d: %#v", len(after), after)
	}

	// PreviewIssueTrigger reflects first_executor_id when eligible and falls back to leader when ineligible.
	previewReq := newRequest(http.MethodPost, "/api/issues/preview-trigger?workspace_id="+testWorkspaceID, map[string]any{
		"is_create":         true,
		"status":            "todo",
		"assignee_type":     "squad",
		"assignee_id":       f.squadID,
		"first_executor_id": f.memberA,
	})
	var preview IssueTriggerPreviewResponse
	testutil.Call(t, testHandler.PreviewIssueTrigger, previewReq).Want(http.StatusOK).JSON(&preview)
	if preview.TotalCount != 1 || preview.Triggers[0].AgentID != f.memberA {
		t.Fatalf("preview eligible = %#v, want agent=%s", preview, f.memberA)
	}

	previewFallbackReq := newRequest(http.MethodPost, "/api/issues/preview-trigger?workspace_id="+testWorkspaceID, map[string]any{
		"is_create":         true,
		"status":            "todo",
		"assignee_type":     "squad",
		"assignee_id":       f.squadID,
		"first_executor_id": f.outsider,
	})
	var previewFallback IssueTriggerPreviewResponse
	testutil.Call(t, testHandler.PreviewIssueTrigger, previewFallbackReq).Want(http.StatusOK).JSON(&previewFallback)
	if previewFallback.TotalCount != 1 || previewFallback.Triggers[0].AgentID != f.leaderID {
		t.Fatalf("preview fallback = %#v, want leader=%s", previewFallback, f.leaderID)
	}
}

func TestSquadFirstExecutorAtomicDedupAcrossBacklogResumeAndConcurrency(t *testing.T) {
	f := newFirstExecutorFixture(t)

	// Create issue directly dispatched to memberA (unclaimed).
	req := newRequest(http.MethodPost, "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
		"title":             "fe-backlog-dedup",
		"status":            "todo",
		"assignee_type":     "squad",
		"assignee_id":       f.squadID,
		"first_executor_id": f.memberA,
	})
	var created CreateIssueResponse
	testutil.Call(t, testHandler.CreateIssue, req).Want(http.StatusCreated).JSON(&created)
	t.Cleanup(func() {
		del := withURLParam(newRequest(http.MethodDelete, "/api/issues/"+created.ID, nil), "id", created.ID)
		testHandler.DeleteIssue(httptest.NewRecorder(), del)
	})

	// Move to backlog and resume with: (1) omitted first_executor_id (leader),
	// (2) different first_executor_id (memberB), and (3) same first_executor_id (memberA).
	// All three must coalesce onto memberA's existing unstarted squad assignment run.
	resumePayloads := []struct {
		name string
		body map[string]any
	}{
		{name: "omitted_hint_leader", body: map[string]any{"status": "todo"}},
		{name: "switched_hint_memberB", body: map[string]any{"status": "todo", "first_executor_id": f.memberB}},
		{name: "same_hint_memberA", body: map[string]any{"status": "todo", "first_executor_id": f.memberA}},
	}
	for _, tc := range resumePayloads {
		t.Run(tc.name, func(t *testing.T) {
			dbfx.Exec(t, `UPDATE issue SET status = 'backlog' WHERE id = $1`, created.ID)

			// Preview must also predict 0 new runs.
			previewBody := map[string]any{
				"issue_ids": []string{created.ID},
				"status":    "todo",
			}
			if fe, ok := tc.body["first_executor_id"]; ok {
				previewBody["first_executor_id"] = fe
			}
			var preview IssueTriggerPreviewResponse
			testutil.Call(t, testHandler.PreviewIssueTrigger, newRequest(http.MethodPost, "/api/issues/preview-trigger?workspace_id="+testWorkspaceID, previewBody)).Want(http.StatusOK).JSON(&preview)
			if preview.TotalCount != 0 {
				t.Fatalf("preview %s = %#v, want 0 triggers (coalesced)", tc.name, preview)
			}

			var updated IssueResponse
			testutil.Call(t, testHandler.UpdateIssue, withURLParam(newRequest(http.MethodPut, "/api/issues/"+created.ID, tc.body), "id", created.ID)).Want(http.StatusOK).JSON(&updated)
			if updated.RunOutcome == nil || updated.RunOutcome.Status != DispatchCoalesced {
				t.Fatalf("resume %s run_outcome = %#v, want coalesced", tc.name, updated.RunOutcome)
			}
			tasks := loadIssueTasks(t, created.ID)
			if len(tasks) != 1 || tasks[0].AgentID != f.memberA || tasks[0].Status != "queued" {
				t.Fatalf("resume %s tasks = %#v, want single queued task for %s", tc.name, tasks, f.memberA)
			}
		})
	}

	// Normal comment handoff (@memberB) MUST remain unaffected by the assignment slot.
	commentReq := withURLParam(newRequest(http.MethodPost, "/api/issues/"+created.ID+"/comments", map[string]any{
		"content": "Looping in [@FE Reviewer](mention://agent/" + f.memberB + ") for input.",
	}), "id", created.ID)
	testutil.Call(t, testHandler.CreateComment, commentReq).Want(http.StatusCreated)
	tasksAfterComment := loadIssueTasks(t, created.ID)
	var memberBCommentTasks int
	for _, row := range tasksAfterComment {
		if row.AgentID == f.memberB && row.Status == "queued" {
			memberBCommentTasks++
		}
	}
	if memberBCommentTasks != 1 {
		t.Fatalf("comment handoff after squad assignment dedup = %d tasks for memberB, want 1", memberBCommentTasks)
	}

	// Concurrent initial squad dispatches (memberA, memberB, leader) must serialize atomically to 1 task.
	raceIssueID := dbfx.Issue(t, "fe-concurrent-race", testutil.Cols{
		"status":        "todo",
		"assignee_type": "squad",
		"assignee_id":   f.squadID,
	})
	raceIssue, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(raceIssueID))
	if err != nil {
		t.Fatalf("load race issue: %v", err)
	}
	hints := []string{f.memberA, f.memberB, "", f.memberA, f.memberB}
	var wg sync.WaitGroup
	var queuedCount, coalescedCount int
	var mu sync.Mutex
	start := make(chan struct{})
	for _, hint := range hints {
		wg.Add(1)
		go func(h string) {
			defer wg.Done()
			<-start
			var fe pgtype.UUID
			if h != "" {
				fe = parseUUID(h)
			}
			res, rerr := testHandler.IssueService.EnqueueSquadInitialDispatch(t.Context(), service.SquadInitialDispatchInput{
				Issue:           raceIssue,
				FirstExecutorID: fe,
				ActorType:       "member",
				ActorID:         testUserID,
			})
			if rerr != nil {
				t.Errorf("concurrent EnqueueSquadInitialDispatch(%s): %v", h, rerr)
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if res.Task.ID.Valid {
				queuedCount++
			} else if res.Coalesced {
				coalescedCount++
			}
		}(hint)
	}
	close(start)
	wg.Wait()
	if queuedCount != 1 || coalescedCount != len(hints)-1 {
		t.Fatalf("concurrent dispatch outcomes: queued=%d coalesced=%d, want 1/%d", queuedCount, coalescedCount, len(hints)-1)
	}
	if raceTasks := loadIssueTasks(t, raceIssueID); len(raceTasks) != 1 {
		t.Fatalf("concurrent race created %d tasks, want exactly 1: %#v", len(raceTasks), raceTasks)
	}
}

func TestSquadFirstExecutorPreClaimInvalidationAndReassignment(t *testing.T) {
	f := newFirstExecutorFixture(t)

	createDirectIssue := func(t *testing.T, title, memberID string) CreateIssueResponse {
		t.Helper()
		req := newRequest(http.MethodPost, "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
			"title":             title,
			"status":            "todo",
			"assignee_type":     "squad",
			"assignee_id":       f.squadID,
			"first_executor_id": memberID,
		})
		var created CreateIssueResponse
		testutil.Call(t, testHandler.CreateIssue, req).Want(http.StatusCreated).JSON(&created)
		t.Cleanup(func() {
			del := withURLParam(newRequest(http.MethodDelete, "/api/issues/"+created.ID, nil), "id", created.ID)
			testHandler.DeleteIssue(httptest.NewRecorder(), del)
		})
		return created
	}

	t.Run("removed_from_squad_before_claim_cancels_and_wakes_leader_once", func(t *testing.T) {
		remMember := dbfx.Agent(t, "FE Removable", f.rtA)
		dbfx.SquadMember(t, f.squadID, "agent", remMember)
		created := createDirectIssue(t, "fe-remove-before-claim", remMember)

		// Remove member from squad before its runtime claims the task.
		dbfx.Exec(t, `DELETE FROM squad_member WHERE squad_id = $1 AND member_type = 'agent' AND member_id = $2`, f.squadID, remMember)

		claimReq := withURLParam(newRequest(http.MethodPost, "/api/daemon/runtimes/"+f.rtA+"/tasks/claim", map[string]any{}), "runtimeId", f.rtA)
		var claimResp struct {
			Task *AgentTaskResponse `json:"task"`
		}
		testutil.Call(t, testHandler.ClaimTaskByRuntime, claimReq).Want(http.StatusOK).JSON(&claimResp)
		if claimResp.Task != nil {
			t.Fatalf("removed member must not receive task without squad rules, got %#v", claimResp.Task)
		}

		tasks := loadIssueTasks(t, created.ID)
		if len(tasks) != 2 {
			t.Fatalf("expected cancelled member task + 1 leader takeover task, got %#v", tasks)
		}
		if tasks[0].AgentID != remMember || tasks[0].Status != "cancelled" {
			t.Fatalf("task[0] = %#v, want cancelled task for removed member %s", tasks[0], remMember)
		}
		if tasks[1].AgentID != f.leaderID || !tasks[1].IsLeaderTask || tasks[1].SquadID != f.squadID || tasks[1].Status != "queued" {
			t.Fatalf("task[1] = %#v, want queued leader takeover task for %s", tasks[1], f.leaderID)
		}
	})

	t.Run("archived_before_claim_wakes_leader_once", func(t *testing.T) {
		archRT := dbfx.Runtime(t, "FE Arch RT")
		archMember := dbfx.Agent(t, "FE Archivable", archRT)
		dbfx.SquadMember(t, f.squadID, "agent", archMember)
		created := createDirectIssue(t, "fe-archive-before-claim", archMember)

		// Archive member while its direct first-executor task is still unclaimed.
		if _, err := testHandler.TaskService.CancelTasksForArchivedAgent(t.Context(), parseUUID(archMember)); err != nil {
			t.Fatalf("CancelTasksForArchivedAgent: %v", err)
		}
		tasks := loadIssueTasks(t, created.ID)
		if len(tasks) != 2 {
			t.Fatalf("expected cancelled archived task + 1 leader takeover task, got %#v", tasks)
		}
		if tasks[0].AgentID != archMember || tasks[0].Status != "cancelled" {
			t.Fatalf("task[0] = %#v, want cancelled task for archived member", tasks[0])
		}
		if tasks[1].AgentID != f.leaderID || !tasks[1].IsLeaderTask || tasks[1].Status != "queued" {
			t.Fatalf("task[1] = %#v, want queued leader takeover task", tasks[1])
		}
	})

	t.Run("manual_cancel_does_not_wake_leader", func(t *testing.T) {
		created := createDirectIssue(t, "fe-manual-cancel", f.memberA)
		tasks := loadIssueTasks(t, created.ID)
		if len(tasks) != 1 {
			t.Fatalf("expected 1 queued task, got %#v", tasks)
		}
		if _, err := testHandler.TaskService.CancelTaskByUser(t.Context(), parseUUID(tasks[0].ID), service.TaskCancellationActor{
			Type: "member",
			ID:   parseUUID(testUserID),
			Name: "Test User",
		}); err != nil {
			t.Fatalf("CancelTaskByUser: %v", err)
		}
		after := loadIssueTasks(t, created.ID)
		if len(after) != 1 || after[0].Status != "cancelled" {
			t.Fatalf("manual cancel must not trigger leader takeover, got %#v", after)
		}
	})

	t.Run("reassign_to_personal_agent_cancels_unclaimed_first_executor_only", func(t *testing.T) {
		created := createDirectIssue(t, "fe-reassign-unclaimed", f.memberA)
		reassignReq := withURLParam(newRequest(http.MethodPut, "/api/issues/"+created.ID, map[string]any{
			"assignee_type": "agent",
			"assignee_id":   f.memberB,
		}), "id", created.ID)
		testutil.Call(t, testHandler.UpdateIssue, reassignReq).Want(http.StatusOK)

		tasks := loadIssueTasks(t, created.ID)
		if len(tasks) != 2 {
			t.Fatalf("expected cancelled memberA + queued memberB, got %#v", tasks)
		}
		if tasks[0].AgentID != f.memberA || tasks[0].Status != "cancelled" {
			t.Fatalf("task[0] = %#v, want cancelled unclaimed memberA", tasks[0])
		}
		if tasks[1].AgentID != f.memberB || tasks[1].Status != "queued" {
			t.Fatalf("task[1] = %#v, want queued memberB", tasks[1])
		}
		// MemberA's runtime must NOT claim anything.
		claimReq := withURLParam(newRequest(http.MethodPost, "/api/daemon/runtimes/"+f.rtA+"/tasks/claim", map[string]any{}), "runtimeId", f.rtA)
		var claimResp struct {
			Task *AgentTaskResponse `json:"task"`
		}
		testutil.Call(t, testHandler.ClaimTaskByRuntime, claimReq).Want(http.StatusOK).JSON(&claimResp)
		if claimResp.Task != nil {
			t.Fatalf("reassigned unclaimed memberA must not claim, got %#v", claimResp.Task)
		}
	})

	t.Run("reassign_preserves_already_started_first_executor_run", func(t *testing.T) {
		created := createDirectIssue(t, "fe-reassign-started", f.memberA)
		tasks := loadIssueTasks(t, created.ID)
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'running', started_at = now() WHERE id = $1`, tasks[0].ID)

		reassignReq := withURLParam(newRequest(http.MethodPut, "/api/issues/"+created.ID, map[string]any{
			"assignee_type": "agent",
			"assignee_id":   f.memberB,
		}), "id", created.ID)
		testutil.Call(t, testHandler.UpdateIssue, reassignReq).Want(http.StatusOK)

		after := loadIssueTasks(t, created.ID)
		if len(after) != 2 {
			t.Fatalf("expected running memberA + queued memberB, got %#v", after)
		}
		if after[0].AgentID != f.memberA || after[0].Status != "running" {
			t.Fatalf("started run must be preserved, got %#v", after[0])
		}
		if after[1].AgentID != f.memberB || after[1].Status != "queued" {
			t.Fatalf("new assignee must be queued, got %#v", after[1])
		}
	})

	t.Run("personal_subissues_from_squad_runs_keep_usage_squad_and_launch_normally", func(t *testing.T) {
		// 1. Squad leader creates a personal sub-issue (no first_executor_id).
		parentLeaderIssue := dbfx.Issue(t, "fe-parent-leader", testutil.Cols{
			"status": "in_progress", "assignee_type": "squad", "assignee_id": f.squadID,
		})
		leaderTaskID := dbfx.Task(t, f.leaderID, testutil.Cols{
			"runtime_id": f.leaderRT, "issue_id": parentLeaderIssue, "status": "running",
			"is_leader_task": true, "squad_id": f.squadID, "usage_squad_id": f.squadID,
			"originator_user_id": testUserID, "accountable_user_id": testUserID,
		})

		// 2. Direct first-executor member creates a personal sub-issue (no first_executor_id).
		parentDirect := createDirectIssue(t, "fe-parent-direct", f.memberA)
		parentDirectTasks := loadIssueTasks(t, parentDirect.ID)
		if len(parentDirectTasks) != 1 {
			t.Fatalf("expected 1 direct task, got %#v", parentDirectTasks)
		}
		dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'running', started_at = now() WHERE id = $1`, parentDirectTasks[0].ID)

		origins := []struct {
			name     string
			parentID string
			agentID  string
			taskID   string
		}{
			{name: "from_leader_run", parentID: parentLeaderIssue, agentID: f.leaderID, taskID: leaderTaskID},
			{name: "from_direct_first_executor_run", parentID: parentDirect.ID, agentID: f.memberA, taskID: parentDirectTasks[0].ID},
		}
		for _, tc := range origins {
			t.Run(tc.name, func(t *testing.T) {
				childRT := dbfx.Runtime(t, "FE Child RT "+tc.name)
				childAgent := dbfx.Agent(t, "FE Child Agent "+tc.name, childRT)

				childReq := newRequest(http.MethodPost, "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
					"title":           "fe-personal-child-" + tc.name,
					"status":          "todo",
					"parent_issue_id": tc.parentID,
					"assignee_type":   "agent",
					"assignee_id":     childAgent,
				})
				childReq.Header.Set("X-Agent-ID", tc.agentID)
				childReq.Header.Set("X-Task-ID", tc.taskID)
				var child CreateIssueResponse
				testutil.Call(t, testHandler.CreateIssue, childReq).Want(http.StatusCreated).JSON(&child)
				t.Cleanup(func() {
					del := withURLParam(newRequest(http.MethodDelete, "/api/issues/"+child.ID, nil), "id", child.ID)
					testHandler.DeleteIssue(httptest.NewRecorder(), del)
				})

				tasks := loadIssueTasks(t, child.ID)
				if len(tasks) != 1 || tasks[0].AgentID != childAgent || tasks[0].Status != "queued" {
					t.Fatalf("child tasks = %#v, want 1 queued task for %s", tasks, childAgent)
				}
				if tasks[0].UsageSquadID != f.squadID {
					t.Fatalf("child task usage_squad_id = %q, want inherited squad %s", tasks[0].UsageSquadID, f.squadID)
				}

				// Claiming the personal sub-issue must deliver it normally — NEVER cancel as squad first-executor.
				claimReq := withURLParam(newRequest(http.MethodPost, "/api/daemon/runtimes/"+childRT+"/tasks/claim", map[string]any{}), "runtimeId", childRT)
				var claimResp struct {
					Task *AgentTaskResponse `json:"task"`
				}
				testutil.Call(t, testHandler.ClaimTaskByRuntime, claimReq).Want(http.StatusOK).JSON(&claimResp)
				if claimResp.Task == nil || claimResp.Task.ID != tasks[0].ID {
					t.Fatalf("personal sub-issue claim = %#v, want task %s delivered", claimResp.Task, tasks[0].ID)
				}
				if after := loadIssueTasks(t, child.ID); len(after) != 1 || after[0].Status != "dispatched" {
					t.Fatalf("after claim child tasks = %#v, want single dispatched task", after)
				}
			})
		}
	})

	t.Run("promoted_to_leader_before_claim_takes_over_once_as_leader", func(t *testing.T) {
		promoRT := dbfx.Runtime(t, "FE Promo RT")
		promoMember := dbfx.Agent(t, "FE Promotable", promoRT)
		promoSquad := dbfx.Squad(t, "FE Promo Squad", f.leaderID, testutil.Cols{
			"handoff_mode": service.SquadHandoffModeDirect,
		})
		dbfx.SquadMember(t, promoSquad, "agent", promoMember)

		req := newRequest(http.MethodPost, "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
			"title":             "fe-promoted-to-leader",
			"status":            "todo",
			"assignee_type":     "squad",
			"assignee_id":       promoSquad,
			"first_executor_id": promoMember,
		})
		var created CreateIssueResponse
		testutil.Call(t, testHandler.CreateIssue, req).Want(http.StatusCreated).JSON(&created)
		t.Cleanup(func() {
			del := withURLParam(newRequest(http.MethodDelete, "/api/issues/"+created.ID, nil), "id", created.ID)
			testHandler.DeleteIssue(httptest.NewRecorder(), del)
		})

		// Promote promoMember to squad leader before claim.
		dbfx.Exec(t, `UPDATE squad SET leader_id = $2 WHERE id = $1`, promoSquad, promoMember)

		// First claim cancels the non-leader member run and queues ONE leader run for promoMember.
		claim1Req := withURLParam(newRequest(http.MethodPost, "/api/daemon/runtimes/"+promoRT+"/tasks/claim", map[string]any{}), "runtimeId", promoRT)
		var claim1 struct {
			Task *AgentTaskResponse `json:"task"`
		}
		testutil.Call(t, testHandler.ClaimTaskByRuntime, claim1Req).Want(http.StatusOK).JSON(&claim1)
		if claim1.Task != nil {
			t.Fatalf("first claim after promotion must cancel member run, got %#v", claim1.Task)
		}

		tasks := loadIssueTasks(t, created.ID)
		if len(tasks) != 2 {
			t.Fatalf("expected cancelled member task + 1 leader task, got %#v", tasks)
		}
		if tasks[0].AgentID != promoMember || tasks[0].IsLeaderTask || tasks[0].Status != "cancelled" {
			t.Fatalf("task[0] = %#v, want cancelled member task", tasks[0])
		}
		if tasks[1].AgentID != promoMember || !tasks[1].IsLeaderTask || tasks[1].SquadID != promoSquad || tasks[1].Status != "queued" {
			t.Fatalf("task[1] = %#v, want queued leader task for promoted %s", tasks[1], promoMember)
		}

		// Second claim delivers the leader run with Squad Operating Protocol.
		claim2Req := withURLParam(newRequest(http.MethodPost, "/api/daemon/runtimes/"+promoRT+"/tasks/claim", map[string]any{}), "runtimeId", promoRT)
		var claim2 struct {
			Task *AgentTaskResponse `json:"task"`
		}
		testutil.Call(t, testHandler.ClaimTaskByRuntime, claim2Req).Want(http.StatusOK).JSON(&claim2)
		if claim2.Task == nil || claim2.Task.ID != tasks[1].ID || !claim2.Task.IsLeaderTask {
			t.Fatalf("second claim = %#v, want leader task %s", claim2.Task, tasks[1].ID)
		}
		if !strings.Contains(claim2.Task.Agent.Instructions, "## Squad Operating Protocol") {
			t.Fatalf("promoted leader claim missing Squad Operating Protocol")
		}
	})

	t.Run("promoted_to_leader_with_revoked_permission_does_not_enqueue", func(t *testing.T) {
		otherUserID := dbfx.User(t, "FE Promo Revoke User", "fe-promo-revoke@example.test")
		dbfx.Member(t, testWorkspaceID, otherUserID, "member")
		promoRT := dbfx.Runtime(t, "FE Promo Revoke RT", testutil.Cols{"owner_id": otherUserID})
		promoMember := dbfx.Agent(t, "FE Promo Revokable", promoRT, testutil.Cols{
			"owner_id":        otherUserID,
			"visibility":      "workspace",
			"permission_mode": "public_to",
		})
		dbfx.Exec(t, `INSERT INTO agent_invocation_target (agent_id, target_type, target_id) VALUES ($1, 'workspace', $2)`, promoMember, testWorkspaceID)
		promoSquad := dbfx.Squad(t, "FE Promo Revoke Squad", f.leaderID, testutil.Cols{
			"handoff_mode": service.SquadHandoffModeDirect,
		})
		dbfx.SquadMember(t, promoSquad, "agent", promoMember)

		req := newRequest(http.MethodPost, "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
			"title":             "fe-promoted-revoked",
			"status":            "todo",
			"assignee_type":     "squad",
			"assignee_id":       promoSquad,
			"first_executor_id": promoMember,
		})
		var created CreateIssueResponse
		testutil.Call(t, testHandler.CreateIssue, req).Want(http.StatusCreated).JSON(&created)
		t.Cleanup(func() {
			del := withURLParam(newRequest(http.MethodDelete, "/api/issues/"+created.ID, nil), "id", created.ID)
			testHandler.DeleteIssue(httptest.NewRecorder(), del)
		})
		initialTasks := loadIssueTasks(t, created.ID)
		if len(initialTasks) != 1 || initialTasks[0].AgentID != promoMember || initialTasks[0].IsLeaderTask {
			t.Fatalf("initial tasks = %#v, want direct task for %s", initialTasks, promoMember)
		}

		// Promote promoMember to leader AND revoke testUserID's invocation permission.
		dbfx.Exec(t, `UPDATE squad SET leader_id = $2 WHERE id = $1`, promoSquad, promoMember)
		dbfx.Exec(t, `UPDATE agent SET visibility = 'private', permission_mode = 'private' WHERE id = $1`, promoMember)
		dbfx.Exec(t, `DELETE FROM agent_invocation_target WHERE agent_id = $1`, promoMember)

		claimReq := withURLParam(newRequestAs(otherUserID, http.MethodPost, "/api/daemon/runtimes/"+promoRT+"/tasks/claim", map[string]any{}), "runtimeId", promoRT)
		var claimResp struct {
			Task *AgentTaskResponse `json:"task"`
		}
		testutil.Call(t, testHandler.ClaimTaskByRuntime, claimReq).Want(http.StatusOK).JSON(&claimResp)
		if claimResp.Task != nil {
			t.Fatalf("claim must cancel invalidated member task, got %#v", claimResp.Task)
		}
		tasks := loadIssueTasks(t, created.ID)
		if len(tasks) != 1 || tasks[0].Status != "cancelled" {
			t.Fatalf("revoked promoted leader must not enqueue takeover task, got %#v", tasks)
		}
	})
}

func TestPreviewIssueTriggerCreatePrivateProjectAccessFallback(t *testing.T) {
	f := newFirstExecutorFixture(t)

	otherUserID := dbfx.User(t, "FE Preview Other", "fe-preview-other@example.test")
	dbfx.Member(t, testWorkspaceID, otherUserID, "member")
	otherRT := dbfx.Runtime(t, "FE Preview Other RT", testutil.Cols{"owner_id": otherUserID})
	otherMember := dbfx.Agent(t, "FE Preview Member", otherRT, testutil.Cols{"owner_id": otherUserID, "visibility": "workspace"})
	dbfx.SquadMember(t, f.squadID, "agent", otherMember)

	privateProject := dbfx.Project(t, "FE Preview Private Project", testutil.Cols{"visibility": projectaccess.VisibilityPrivate})
	dbfx.Exec(t, `INSERT INTO project_member (project_id, workspace_id, user_id) VALUES ($1, $2, $3)`, privateProject, testWorkspaceID, testUserID)

	previewReq := newRequest(http.MethodPost, "/api/issues/preview-trigger?workspace_id="+testWorkspaceID, map[string]any{
		"is_create":         true,
		"project_id":        privateProject,
		"status":            "todo",
		"assignee_type":     "squad",
		"assignee_id":       f.squadID,
		"first_executor_id": otherMember,
	})
	var preview IssueTriggerPreviewResponse
	testutil.Call(t, testHandler.PreviewIssueTrigger, previewReq).Want(http.StatusOK).JSON(&preview)
	if preview.TotalCount != 1 || preview.Triggers[0].AgentID != f.leaderID {
		t.Fatalf("private project create preview = %#v, want fallback to leader %s", preview, f.leaderID)
	}
}
