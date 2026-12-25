package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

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
			name: "no_hint_wakes_leader",
			body: map[string]any{"title": "fe-no-hint", "assignee_type": "squad", "assignee_id": f.squadID},
			wantStatus: http.StatusCreated, wantAgentID: f.leaderID, wantIsLeader: true,
		},
		{
			name: "leader_id_as_hint_wakes_leader_as_leader",
			body: map[string]any{"title": "fe-leader-hint", "assignee_type": "squad", "assignee_id": f.squadID, "first_executor_id": f.leaderID},
			wantStatus: http.StatusCreated, wantAgentID: f.leaderID, wantIsLeader: true,
		},
		{
			name: "non_member_falls_back_to_leader",
			body: map[string]any{"title": "fe-non-member", "assignee_type": "squad", "assignee_id": f.squadID, "first_executor_id": f.outsider},
			wantStatus: http.StatusCreated, wantAgentID: f.leaderID, wantIsLeader: true,
		},
		{
			name: "offline_member_falls_back_to_leader",
			body: map[string]any{"title": "fe-offline", "assignee_type": "squad", "assignee_id": f.squadID, "first_executor_id": f.offlineMember},
			wantStatus: http.StatusCreated, wantAgentID: f.leaderID, wantIsLeader: true,
		},
		{
			name: "archived_member_falls_back_to_leader",
			body: map[string]any{"title": "fe-archived", "assignee_type": "squad", "assignee_id": f.squadID, "first_executor_id": f.archivedMem},
			wantStatus: http.StatusCreated, wantAgentID: f.leaderID, wantIsLeader: true,
		},
		{
			name: "leader_mode_squad_falls_back_to_leader",
			body: map[string]any{"title": "fe-leader-mode", "assignee_type": "squad", "assignee_id": f.leaderSquadID, "first_executor_id": f.memberA},
			wantStatus: http.StatusCreated, wantAgentID: f.leaderID, wantIsLeader: true,
		},
		{
			name: "private_member_silent_fallback_without_disclosure",
			body: map[string]any{"title": "fe-private-member", "assignee_type": "squad", "assignee_id": f.squadID, "first_executor_id": privateMember},
			wantStatus: http.StatusCreated, wantAgentID: f.leaderID, wantIsLeader: true,
		},
		{
			name: "member_without_private_project_access_falls_back_to_leader",
			body: map[string]any{"title": "fe-proj-denied", "project_id": privateProject, "assignee_type": "squad", "assignee_id": f.squadID, "first_executor_id": otherWorkspaceAgent},
			wantStatus: http.StatusCreated, wantAgentID: f.leaderID, wantIsLeader: true,
		},
		{
			name: "unauthorized_squad_still_rejected_403",
			body: map[string]any{"title": "fe-unauth-squad", "assignee_type": "squad", "assignee_id": privateSquad, "first_executor_id": f.memberA},
			wantStatus: http.StatusForbidden,
		},
		{
			name: "malformed_uuid_returns_400",
			body: map[string]any{"title": "fe-bad-uuid", "assignee_type": "squad", "assignee_id": f.squadID, "first_executor_id": "not-a-uuid"},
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
