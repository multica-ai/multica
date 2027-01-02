package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func seedRuntimeOwnerSmartAgent(t *testing.T, ownerID string, runtimeID *string, name string) string {
	t.Helper()
	ctx := context.Background()
	var agentID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent (
			workspace_id, name, runtime_mode, runtime_config, runtime_id, recommended_cli,
			visibility, permission_mode, max_concurrent_tasks, owner_id,
			instructions, custom_env, custom_args, share_runtime
		)
		VALUES ($1, $2, 'local', '{}'::jsonb, $3, 'claude',
		        'workspace', 'public_to', 1, $4, '', '{}'::jsonb, '[]'::jsonb, false)
		RETURNING id
	`, testWorkspaceID, name, runtimeID, ownerID).Scan(&agentID); err != nil {
		t.Fatalf("seed smart agent %s: %v", name, err)
	}
	if _, err := testPool.Exec(ctx, `
		INSERT INTO agent_invocation_target (agent_id, target_type, target_id, created_by)
		VALUES ($1, 'workspace', $2, $3)
	`, agentID, testWorkspaceID, ownerID); err != nil {
		t.Fatalf("allow workspace invocation for %s: %v", name, err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM agent WHERE id = $1`, agentID)
	})
	return agentID
}

func seedRuntimeOwnerUserConfig(t *testing.T, agentID, userID, runtimeID string) {
	t.Helper()
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO agent_user_runtime_config (
			agent_id, user_id, runtime_id, runtime_config, max_concurrent_tasks
		)
		VALUES ($1, $2, $3, '{}'::jsonb, 1)
		ON CONFLICT (agent_id, user_id) DO UPDATE SET runtime_id = EXCLUDED.runtime_id
	`, agentID, userID, runtimeID); err != nil {
		t.Fatalf("seed user runtime config: %v", err)
	}
}

func seedRuntimeOwnerIssue(t *testing.T, creatorID, assigneeAgentID, status string) string {
	t.Helper()
	var issueID string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO issue (
			workspace_id, number, title, description, status, priority,
			creator_type, creator_id, assignee_type, assignee_id
		)
		VALUES ($1, (SELECT COALESCE(MAX(number), 0) + 1 FROM issue WHERE workspace_id = $1),
		        'runtime owner test issue', '', $2, 'none',
		        'member', $3, NULLIF($4, '')::text, NULLIF($5, '')::uuid)
		RETURNING id
	`, testWorkspaceID, status, creatorID, map[bool]string{true: "agent", false: ""}[assigneeAgentID != ""], assigneeAgentID).Scan(&issueID); err != nil {
		t.Fatalf("seed issue: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), testutil.DeleteIssueByID, issueID)
	})
	return issueID
}

func answerQuestionAsMember(t *testing.T, userID, commentID string, answers []map[string]any) *testutil.Response {
	t.Helper()
	req := newRequestAsUser(userID, http.MethodPost, "/api/comments/"+commentID+"/question-answer", map[string]any{
		"answers": answers,
	})
	return testutil.Call(t, testHandler.AnswerCommentQuestion, withURLParam(req, "commentId", commentID))
}

func TestQuestionAnswerKeepsCreatorRuntimeAndFailsClosedWhenUnusable(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	creator := createRuntimeLocalSkillTestMember(t, "member")
	creatorRuntime := createRuntimeLocalSkillTestRuntime(t, creator)
	collaborator := createRuntimeLocalSkillTestMember(t, "member")
	collabRuntime := createRuntimeLocalSkillTestRuntime(t, collaborator)
	// NULL template runtime_id proves smart agents bound only per-user can still answer questions.
	agentID := seedRuntimeOwnerSmartAgent(t, creator, nil, "Question Smart Agent")
	seedRuntimeOwnerUserConfig(t, agentID, creator, creatorRuntime)
	seedRuntimeOwnerUserConfig(t, agentID, collaborator, collabRuntime)

	issueID := seedRuntimeOwnerIssue(t, creator, agentID, "todo")
	triggerComment := dbfx.Comment(t, issueID, "creator trigger")

	var priorTaskID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority, trigger_comment_id,
			originator_user_id, accountable_user_id, runtime_config_source,
			context, completed_at
		)
		VALUES ($1, $2, $3, 'completed', 0, $4,
		        $5::uuid, $5::uuid, 'user_override',
		        jsonb_build_object('execution_member_user_id', $5::text, 'runtime_override_user_id', $5::text),
		        now())
		RETURNING id
	`, agentID, collabRuntime, issueID, triggerComment, collaborator).Scan(&priorTaskID); err != nil {
		t.Fatalf("seed prior collaborator task: %v", err)
	}

	question := postAgentComment(t, issueID, agentID, priorTaskID, exportQuestionBody(triggerComment))

	var answered AnswerCommentQuestionResponse
	answerQuestionAsMember(t, collaborator, question.ID, []map[string]any{
		{"question_id": "scope", "option_ids": []string{"filtered"}},
	}).Want(http.StatusCreated).JSON(&answered)

	var gotRuntime, gotOriginator string
	if err := testPool.QueryRow(ctx, `
		SELECT runtime_id::text, originator_user_id::text
		FROM agent_task_queue
		WHERE issue_id = $1 AND trigger_comment_id = $2
	`, issueID, answered.Answer.ID).Scan(&gotRuntime, &gotOriginator); err != nil {
		t.Fatalf("load answer follow-up task: %v", err)
	}
	if gotRuntime != creatorRuntime {
		t.Fatalf("answer follow-up runtime = %s, want creator runtime %s", gotRuntime, creatorRuntime)
	}
	if gotOriginator != collaborator {
		t.Fatalf("answer follow-up originator = %s, want collaborator %s", gotOriginator, collaborator)
	}

	// Complete the first follow-up and unbind creator's runtime -> fail closed with 409.
	if _, err := testPool.Exec(ctx, `
		UPDATE agent_task_queue SET status = 'completed', completed_at = now()
		WHERE issue_id = $1 AND trigger_comment_id = $2
	`, issueID, answered.Answer.ID); err != nil {
		t.Fatalf("complete first answer task: %v", err)
	}
	if _, err := testPool.Exec(ctx, `DELETE FROM agent_user_runtime_config WHERE agent_id = $1 AND user_id = $2`, agentID, creator); err != nil {
		t.Fatalf("remove creator runtime config: %v", err)
	}
	if _, err := testPool.Exec(ctx, `DELETE FROM agent_runtime WHERE id = $1`, creatorRuntime); err != nil {
		t.Fatalf("delete creator runtime: %v", err)
	}
	question2 := postAgentComment(t, issueID, agentID, priorTaskID, exportQuestionBody(triggerComment))
	resp := answerQuestionAsMember(t, collaborator, question2.ID, []map[string]any{
		{"question_id": "scope", "option_ids": []string{"all"}},
	}).Want(http.StatusConflict)
	if !strings.Contains(resp.Body.String(), string(ReasonAgentRuntimeRequired)) {
		t.Fatalf("expected agent_runtime_required 409, got %s", resp.Body.String())
	}
}

func TestCollaboratorStatusPromotionAndHandoffKeepCreatorRuntime(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	creator := createRuntimeLocalSkillTestMember(t, "member")
	creatorRuntime := createRuntimeLocalSkillTestRuntime(t, creator)
	collaborator := createRuntimeLocalSkillTestMember(t, "member")
	collabRuntime := createRuntimeLocalSkillTestRuntime(t, collaborator)
	agentA := seedRuntimeOwnerSmartAgent(t, creator, nil, "Promo Agent A")
	agentB := seedRuntimeOwnerSmartAgent(t, creator, nil, "Promo Agent B")
	for _, ag := range []string{agentA, agentB} {
		seedRuntimeOwnerUserConfig(t, ag, creator, creatorRuntime)
		seedRuntimeOwnerUserConfig(t, ag, collaborator, collabRuntime)
	}

	issueID := seedRuntimeOwnerIssue(t, creator, agentA, "backlog")

	promoteReq := newRequestAsUser(collaborator, http.MethodPut, "/api/issues/"+issueID, map[string]any{
		"status": "todo",
	})
	testutil.Call(t, testHandler.UpdateIssue, withURLParam(promoteReq, "id", issueID)).Want(http.StatusOK)

	var gotRuntime, gotOriginator string
	if err := testPool.QueryRow(ctx, `
		SELECT runtime_id::text, originator_user_id::text
		FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2
		ORDER BY created_at DESC LIMIT 1
	`, issueID, agentA).Scan(&gotRuntime, &gotOriginator); err != nil {
		t.Fatalf("load promotion task: %v", err)
	}
	if gotRuntime != creatorRuntime {
		t.Fatalf("promotion runtime = %s, want creator runtime %s", gotRuntime, creatorRuntime)
	}
	if gotOriginator != collaborator {
		t.Fatalf("promotion originator = %s, want collaborator %s", gotOriginator, collaborator)
	}

	handoffReq := newRequestAsUser(collaborator, http.MethodPut, "/api/issues/"+issueID, map[string]any{
		"assignee_type": "agent",
		"assignee_id":   agentB,
	})
	testutil.Call(t, testHandler.UpdateIssue, withURLParam(handoffReq, "id", issueID)).Want(http.StatusOK)

	if err := testPool.QueryRow(ctx, `
		SELECT runtime_id::text, originator_user_id::text
		FROM agent_task_queue
		WHERE issue_id = $1 AND agent_id = $2
		ORDER BY created_at DESC LIMIT 1
	`, issueID, agentB).Scan(&gotRuntime, &gotOriginator); err != nil {
		t.Fatalf("load handoff task: %v", err)
	}
	if gotRuntime != creatorRuntime {
		t.Fatalf("handoff runtime = %s, want creator runtime %s", gotRuntime, creatorRuntime)
	}
	if gotOriginator != collaborator {
		t.Fatalf("handoff originator = %s, want collaborator %s", gotOriginator, collaborator)
	}
}

func TestUpdateIssueRuntimeOwnerValidationAuditAndFieldProjection(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	creator := createRuntimeLocalSkillTestMember(t, "member")
	participant := createRuntimeLocalSkillTestMember(t, "member")
	participantRuntime := createRuntimeLocalSkillTestRuntime(t, participant)
	bystander := createRuntimeLocalSkillTestMember(t, "member")
	guest := createRuntimeLocalSkillTestMember(t, "guest")
	agentID := seedRuntimeOwnerSmartAgent(t, creator, nil, "Owner Update Agent")
	issueID := seedRuntimeOwnerIssue(t, creator, agentID, "todo")
	triggerComment := dbfx.Comment(t, issueID, "seed comment")

	var activeTaskID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority, trigger_comment_id,
			originator_user_id, accountable_user_id, runtime_config_source
		)
		VALUES ($1, $2, $3, 'running', 0, $4, $5, $5, 'user_override')
		RETURNING id
	`, agentID, participantRuntime, issueID, triggerComment, participant).Scan(&activeTaskID); err != nil {
		t.Fatalf("seed participant task: %v", err)
	}

	guestReq := newRequestAsUser(guest, http.MethodPut, "/api/issues/"+issueID, map[string]any{
		"runtime_owner_user_id": "me",
	})
	if code := testutil.Call(t, testHandler.UpdateIssue, withURLParam(guestReq, "id", issueID)).Code; code != http.StatusForbidden && code != http.StatusNotFound {
		t.Fatalf("guest actor update status = %d, want 403 or 404", code)
	}

	guestTargetReq := newRequestAsUser(creator, http.MethodPut, "/api/issues/"+issueID, map[string]any{
		"runtime_owner_user_id": guest,
	})
	testutil.Call(t, testHandler.UpdateIssue, withURLParam(guestTargetReq, "id", issueID)).Want(http.StatusForbidden)

	nonMemberReq := newRequestAsUser(creator, http.MethodPut, "/api/issues/"+issueID, map[string]any{
		"runtime_owner_user_id": "99999999-9999-4999-8999-999999999999",
	})
	testutil.Call(t, testHandler.UpdateIssue, withURLParam(nonMemberReq, "id", issueID)).Want(http.StatusBadRequest)

	bystanderReq := newRequestAsUser(creator, http.MethodPut, "/api/issues/"+issueID, map[string]any{
		"runtime_owner_user_id": bystander,
	})
	testutil.Call(t, testHandler.UpdateIssue, withURLParam(bystanderReq, "id", issueID)).Want(http.StatusForbidden)

	unattributedAgent := newRequestAsUser(creator, http.MethodPut, "/api/issues/"+issueID, map[string]any{
		"runtime_owner_user_id": "me",
	})
	unattributedAgent.Header.Set("X-Actor-Source", "task_token")
	unattributedAgent.Header.Set("X-Agent-ID", agentID)
	testutil.Call(t, testHandler.UpdateIssue, withURLParam(unattributedAgent, "id", issueID)).Want(http.StatusForbidden)

	// Agent acting on behalf of participant ("me") sets runtime_owner_user_id.
	agentMeReq := agentRequest(http.MethodPut, "/api/issues/"+issueID, map[string]any{
		"runtime_owner_user_id": "me",
	}, agentID, activeTaskID)
	var updated IssueResponse
	testutil.Call(t, testHandler.UpdateIssue, withURLParam(agentMeReq, "id", issueID)).Want(http.StatusOK).JSON(&updated)
	if updated.RuntimeOwnerUserID == nil || *updated.RuntimeOwnerUserID != participant {
		t.Fatalf("after agent me update: runtime_owner_user_id = %v, want %s", updated.RuntimeOwnerUserID, participant)
	}

	// Verify GET ?fields=id,runtime_owner_user_id (exercises WithoutDescription copy).
	var projected map[string]any
	getProjected := newRequestAsUser(creator, http.MethodGet, "/api/issues/"+issueID+"?fields=id,runtime_owner_user_id", nil)
	raw := testutil.Call(t, testHandler.GetIssue, withURLParam(getProjected, "id", issueID)).Want(http.StatusOK).Body.Bytes()
	if err := json.Unmarshal(raw, &projected); err != nil {
		t.Fatalf("decode projected issue: %v", err)
	}
	if projected["runtime_owner_user_id"] != participant {
		t.Fatalf("projected GET runtime_owner_user_id = %v, want %s", projected["runtime_owner_user_id"], participant)
	}

	clearReq := newRequestAsUser(creator, http.MethodPut, "/api/issues/"+issueID, map[string]any{
		"runtime_owner_user_id": "default",
	})
	testutil.Call(t, testHandler.UpdateIssue, withURLParam(clearReq, "id", issueID)).Want(http.StatusOK)

	setParticipantReq := newRequestAsUser(creator, http.MethodPut, "/api/issues/"+issueID, map[string]any{
		"runtime_owner_user_id": participant,
	})
	testutil.Call(t, testHandler.UpdateIssue, withURLParam(setParticipantReq, "id", issueID)).Want(http.StatusOK)

	var activityCount int
	if err := testPool.QueryRow(ctx, `
		SELECT count(*) FROM activity_log
		WHERE issue_id = $1 AND action = 'runtime_owner_changed'
	`, issueID).Scan(&activityCount); err != nil {
		t.Fatalf("count runtime_owner_changed activity logs: %v", err)
	}
	if activityCount < 3 {
		t.Fatalf("expected at least 3 runtime_owner_changed activity logs, got %d", activityCount)
	}
}

func TestRuntimeSourceTaskIDsValidationRejectsInaccessibleDepartedAndMachineActors(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	creator := createRuntimeLocalSkillTestMember(t, "member")
	creatorRuntime := createRuntimeLocalSkillTestRuntime(t, creator)
	removed := createRuntimeLocalSkillTestMember(t, "member")
	removedRuntime := createRuntimeLocalSkillTestRuntime(t, removed)
	departed := createRuntimeLocalSkillTestMember(t, "member")
	departedRuntime := createRuntimeLocalSkillTestRuntime(t, departed)
	agentID := seedRuntimeOwnerSmartAgent(t, creator, nil, "Source Task Agent")
	seedRuntimeOwnerUserConfig(t, agentID, creator, creatorRuntime)
	seedRuntimeOwnerUserConfig(t, agentID, removed, removedRuntime)
	seedRuntimeOwnerUserConfig(t, agentID, departed, departedRuntime)

	var projectID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO project (workspace_id, title, visibility, lead_type, lead_id, creator_type, creator_id)
		VALUES ($1, 'private runtime owner proj', 'private', 'member', $2, 'member', $2)
		RETURNING id
	`, testWorkspaceID, creator).Scan(&projectID); err != nil {
		t.Fatalf("seed private project: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM project WHERE id = $1`, projectID)
	})
	if _, err := testPool.Exec(ctx, `
		INSERT INTO project_member (workspace_id, project_id, user_id, added_by)
		VALUES ($1, $2, $3, $3)
	`, testWorkspaceID, projectID, creator); err != nil {
		t.Fatalf("add creator to private project: %v", err)
	}

	issueID := seedRuntimeOwnerIssue(t, creator, agentID, "todo")
	if _, err := testPool.Exec(ctx, `UPDATE issue SET project_id = $2 WHERE id = $1`, issueID, projectID); err != nil {
		t.Fatalf("attach issue to private project: %v", err)
	}
	seedComment := dbfx.Comment(t, issueID, "seed comment")

	seedDispatchedTask := func(userID, runtimeID string) string {
		var taskID string
		if err := testPool.QueryRow(ctx, `
			INSERT INTO agent_task_queue (
				agent_id, runtime_id, issue_id, status, priority, trigger_comment_id,
				originator_user_id, accountable_user_id, runtime_config_source,
				dispatched_at, completed_at
			)
			VALUES ($1, $2, $3, 'completed', 0, $4, $5, $5, 'user_override', now(), now())
			RETURNING id
		`, agentID, runtimeID, issueID, seedComment, userID).Scan(&taskID); err != nil {
			t.Fatalf("seed dispatched task: %v", err)
		}
		return taskID
	}
	removedTaskID := seedDispatchedTask(removed, removedRuntime)
	departedTaskID := seedDispatchedTask(departed, departedRuntime)
	creatorTaskID := seedDispatchedTask(creator, creatorRuntime)

	if _, err := testPool.Exec(ctx, `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, departed); err != nil {
		t.Fatalf("remove departed member: %v", err)
	}

	bodyFor := func(taskID string) map[string]any {
		return map[string]any{
			"content":                 "[@Agent](mention://agent/" + agentID + ") continue",
			"runtime_source_task_ids": map[string]string{agentID: taskID},
		}
	}

	// Machine credential rejected -> 403.
	machineReq := newRequestAsUser(creator, http.MethodPost, "/api/issues/"+issueID+"/comments", bodyFor(creatorTaskID))
	machineReq.Header.Set("X-Actor-Source", "mcp")
	testutil.Call(t, testHandler.CreateComment, withURLParam(machineReq, "id", issueID)).Want(http.StatusForbidden)

	// Removed private-project member -> 403.
	removedReq := newRequestAsUser(creator, http.MethodPost, "/api/issues/"+issueID+"/comments", bodyFor(removedTaskID))
	testutil.Call(t, testHandler.CreateComment, withURLParam(removedReq, "id", issueID)).Want(http.StatusForbidden)

	// Departed workspace member -> 409 agent_runtime_required.
	departedReq := newRequestAsUser(creator, http.MethodPost, "/api/issues/"+issueID+"/comments", bodyFor(departedTaskID))
	depResp := testutil.Call(t, testHandler.CreateComment, withURLParam(departedReq, "id", issueID)).Want(http.StatusConflict)
	if !strings.Contains(depResp.Body.String(), string(ReasonAgentRuntimeRequired)) {
		t.Fatalf("expected agent_runtime_required for departed source owner, got %s", depResp.Body.String())
	}
}

func TestDepartedDefaultOwnerFailsClosedOnDirectCommentAndRerun(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	creator := createRuntimeLocalSkillTestMember(t, "member")
	creatorRuntime := createRuntimeLocalSkillTestRuntime(t, creator)
	collab := createRuntimeLocalSkillTestMember(t, "member")
	collabRuntime := createRuntimeLocalSkillTestRuntime(t, collab)
	agentID := seedRuntimeOwnerSmartAgent(t, collab, nil, "Departed Default Agent")
	seedRuntimeOwnerUserConfig(t, agentID, creator, creatorRuntime)
	seedRuntimeOwnerUserConfig(t, agentID, collab, collabRuntime)

	issueID := seedRuntimeOwnerIssue(t, creator, agentID, "todo")
	if _, err := testPool.Exec(ctx, `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, creator); err != nil {
		t.Fatalf("remove creator membership: %v", err)
	}

	var direct CommentResponse
	directReq := newRequestAsUser(collab, http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
		"content": "plain comment after creator left",
	})
	testutil.Call(t, testHandler.CreateComment, withURLParam(directReq, "id", issueID)).Want(http.StatusCreated).JSON(&direct)
	foundBlocked := false
	for _, outcome := range direct.TriggerOutcomes {
		if outcome.TargetID == agentID && outcome.Status == DispatchBlocked && outcome.ReasonCode == ReasonAgentRuntimeRequired && outcome.Source == commentTriggerSourceIssueAssignee {
			foundBlocked = true
		}
	}
	if !foundBlocked {
		t.Fatalf("expected blocked agent_runtime_required issue_assignee outcome, got %+v", direct.TriggerOutcomes)
	}

	rerunReq := newRequestAsUser(collab, http.MethodPost, "/api/issues/"+issueID+"/rerun", map[string]any{})
	rerunResp := testutil.Call(t, testHandler.RerunIssue, withURLParam(rerunReq, "id", issueID)).Want(http.StatusConflict)
	if !strings.Contains(rerunResp.Body.String(), string(ReasonAgentRuntimeRequired)) {
		t.Fatalf("rerun departed owner reason = %s, want %s", rerunResp.Body.String(), ReasonAgentRuntimeRequired)
	}

	if got := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issueID); got != 0 {
		t.Fatalf("expected 0 tasks queued for departed default owner, got %d", got)
	}
}

func TestResetNullRuntimeOwnerToDefaultAdvancesUpdatedAt(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	creator := createRuntimeLocalSkillTestMember(t, "member")
	agentID := seedRuntimeOwnerSmartAgent(t, creator, nil, "Reset Timestamp Agent")
	issueID := seedRuntimeOwnerIssue(t, creator, agentID, "todo")

	var beforeIsNull bool
	if err := testPool.QueryRow(ctx, `SELECT runtime_owner_updated_at IS NULL FROM issue WHERE id = $1`, issueID).Scan(&beforeIsNull); err != nil {
		t.Fatalf("check initial runtime_owner_updated_at: %v", err)
	}
	if !beforeIsNull {
		t.Fatal("expected initial runtime_owner_updated_at to be NULL")
	}

	req := newRequestAsUser(creator, http.MethodPut, "/api/issues/"+issueID, map[string]any{
		"runtime_owner_user_id": "default",
	})
	testutil.Call(t, testHandler.UpdateIssue, withURLParam(req, "id", issueID)).Want(http.StatusOK)

	var afterIsNull bool
	if err := testPool.QueryRow(ctx, `SELECT runtime_owner_updated_at IS NULL FROM issue WHERE id = $1`, issueID).Scan(&afterIsNull); err != nil {
		t.Fatalf("check updated runtime_owner_updated_at: %v", err)
	}
	if afterIsNull {
		t.Fatal("expected explicit NULL -> default reset to advance runtime_owner_updated_at")
	}
}

func TestRevokedPrivateProjectDefaultRuntimeOwnerBlockedAcrossAllPaths(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()

	alice := createRuntimeLocalSkillTestMember(t, "member")
	aliceRuntime := createRuntimeLocalSkillTestRuntime(t, alice)
	bob := createRuntimeLocalSkillTestMember(t, "member")
	bobRuntime := createRuntimeLocalSkillTestRuntime(t, bob)
	agentID := seedRuntimeOwnerSmartAgent(t, alice, nil, "Private Revoke Agent")
	seedRuntimeOwnerUserConfig(t, agentID, alice, aliceRuntime)
	seedRuntimeOwnerUserConfig(t, agentID, bob, bobRuntime)

	var projectID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO project (workspace_id, title, visibility, lead_type, lead_id, creator_type, creator_id)
		VALUES ($1, 'private runtime revoke proj', 'private', 'member', $2, 'member', $2)
		RETURNING id
	`, testWorkspaceID, alice).Scan(&projectID); err != nil {
		t.Fatalf("seed private project: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM project WHERE id = $1`, projectID)
	})
	for _, memberID := range []string{alice, bob} {
		if _, err := testPool.Exec(ctx, `
			INSERT INTO project_member (workspace_id, project_id, user_id, added_by)
			VALUES ($1, $2, $3, $4)
		`, testWorkspaceID, projectID, memberID, alice); err != nil {
			t.Fatalf("add %s to private project: %v", memberID, err)
		}
	}

	assertBlockedOutcome := func(t *testing.T, label string, outcomes []CommentTriggerOutcome) {
		t.Helper()
		for _, o := range outcomes {
			if o.TargetID == agentID && o.Status == DispatchBlocked && o.ReasonCode == ReasonProjectAccessBlocked && o.Source == commentTriggerSourceIssueAssignee {
				return
			}
		}
		t.Fatalf("%s: expected blocked/%s issue_assignee outcome, got %+v", label, ReasonProjectAccessBlocked, outcomes)
	}

	// Case 1: no prior task history — Bob sets runtime_owner_user_id="me", then Alice removes Bob from project.
	issueNoHist := seedRuntimeOwnerIssue(t, alice, agentID, "todo")
	if _, err := testPool.Exec(ctx, `UPDATE issue SET project_id = $2 WHERE id = $1`, issueNoHist, projectID); err != nil {
		t.Fatalf("attach no-history issue to private project: %v", err)
	}
	setBobReq := newRequestAsUser(bob, http.MethodPut, "/api/issues/"+issueNoHist, map[string]any{
		"runtime_owner_user_id": "me",
	})
	testutil.Call(t, testHandler.UpdateIssue, withURLParam(setBobReq, "id", issueNoHist)).Want(http.StatusOK)

	// Case 2: with prior completed Bob history + open question.
	issueWithHist := seedRuntimeOwnerIssue(t, alice, agentID, "todo")
	if _, err := testPool.Exec(ctx, `UPDATE issue SET project_id = $2 WHERE id = $1`, issueWithHist, projectID); err != nil {
		t.Fatalf("attach history issue to private project: %v", err)
	}
	setBobHistReq := newRequestAsUser(bob, http.MethodPut, "/api/issues/"+issueWithHist, map[string]any{
		"runtime_owner_user_id": "me",
	})
	testutil.Call(t, testHandler.UpdateIssue, withURLParam(setBobHistReq, "id", issueWithHist)).Want(http.StatusOK)
	histTrigger := dbfx.Comment(t, issueWithHist, "initial comment")
	var priorBobTaskID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority, trigger_comment_id,
			originator_user_id, accountable_user_id, runtime_config_source,
			dispatched_at, completed_at
		) VALUES ($1, $2, $3, 'completed', 0, $4, $5, $5, 'user_override', now(), now())
		RETURNING id
	`, agentID, bobRuntime, issueWithHist, histTrigger, bob).Scan(&priorBobTaskID); err != nil {
		t.Fatalf("seed prior bob task: %v", err)
	}
	question := postAgentComment(t, issueWithHist, agentID, priorBobTaskID, exportQuestionBody(histTrigger))

	// Case 3: pre-existing queued task on Bob's machine and pending obligation.
	issueQueued := seedRuntimeOwnerIssue(t, alice, agentID, "todo")
	if _, err := testPool.Exec(ctx, `UPDATE issue SET project_id = $2 WHERE id = $1`, issueQueued, projectID); err != nil {
		t.Fatalf("attach queued issue to private project: %v", err)
	}
	setBobQueuedReq := newRequestAsUser(bob, http.MethodPut, "/api/issues/"+issueQueued, map[string]any{
		"runtime_owner_user_id": "me",
	})
	testutil.Call(t, testHandler.UpdateIssue, withURLParam(setBobQueuedReq, "id", issueQueued)).Want(http.StatusOK)
	queuedTrigger := dbfx.Comment(t, issueQueued, "before revoke")
	var preQueuedTaskID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority, trigger_comment_id,
			originator_user_id, accountable_user_id, runtime_config_source, context
		) VALUES (
			$1, $2, $3, 'queued', 0, $4, $5::uuid, $5::uuid, 'user_override',
			jsonb_build_object('execution_member_user_id', $6::text)
		) RETURNING id
	`, agentID, bobRuntime, issueQueued, queuedTrigger, alice, bob).Scan(&preQueuedTaskID); err != nil {
		t.Fatalf("seed pre-existing bob queued task: %v", err)
	}
	replayComment := dbfx.Comment(t, issueQueued, "pending replay after revoke")
	if _, err := testPool.Exec(ctx, `
		INSERT INTO comment_delivery_obligation (
			workspace_id, issue_id, comment_id, agent_id, comment_revision, comment_content,
			input_updated_at, actor_type, actor_id, originator_user_id, next_attempt_at
		) VALUES (
			$1, $2, $3, $4, 1, 'pending replay after revoke',
			(SELECT updated_at FROM comment WHERE id = $3), 'member', $5, $5, now() - interval '1 second'
		)
	`, testWorkspaceID, issueQueued, replayComment, agentID, alice); err != nil {
		t.Fatalf("seed pending obligation: %v", err)
	}

	// Alice removes Bob from the private project; Bob stays in the workspace.
	if _, err := testPool.Exec(ctx, `
		DELETE FROM project_member WHERE workspace_id = $1 AND project_id = $2 AND user_id = $3
	`, testWorkspaceID, projectID, bob); err != nil {
		t.Fatalf("remove bob from private project: %v", err)
	}

	// Plain comment without history -> 201 with blocked outcome, 0 tasks queued.
	var noHistComment CommentResponse
	noHistReq := newRequestAsUser(alice, http.MethodPost, "/api/issues/"+issueNoHist+"/comments", map[string]any{
		"content": "plain comment without history",
	})
	testutil.Call(t, testHandler.CreateComment, withURLParam(noHistReq, "id", issueNoHist)).Want(http.StatusCreated).JSON(&noHistComment)
	assertBlockedOutcome(t, "no-history plain comment", noHistComment.TriggerOutcomes)
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1`, issueNoHist); n != 0 {
		t.Fatalf("no-history issue queued %d tasks after revoke, want 0", n)
	}

	// Plain comment with prior history -> 201 with blocked outcome, 0 new tasks queued.
	var withHistComment CommentResponse
	withHistReq := newRequestAsUser(alice, http.MethodPost, "/api/issues/"+issueWithHist+"/comments", map[string]any{
		"content": "plain comment with history",
	})
	testutil.Call(t, testHandler.CreateComment, withURLParam(withHistReq, "id", issueWithHist)).Want(http.StatusCreated).JSON(&withHistComment)
	assertBlockedOutcome(t, "with-history plain comment", withHistComment.TriggerOutcomes)
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND id <> $2`, issueWithHist, priorBobTaskID); n != 0 {
		t.Fatalf("history issue queued %d new tasks after revoke, want 0", n)
	}

	// Question answer -> 403 project_access_blocked, question remains unanswered, 0 new tasks.
	qResp := answerQuestionAsMember(t, alice, question.ID, []map[string]any{
		{"question_id": "scope", "option_ids": []string{"filtered"}},
	}).Want(http.StatusForbidden)
	if !strings.Contains(qResp.Body.String(), string(ReasonProjectAccessBlocked)) {
		t.Fatalf("question answer body = %s, want %s", qResp.Body.String(), ReasonProjectAccessBlocked)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE id = $1 AND question_answered_at IS NULL`, question.ID); n != 1 {
		t.Fatal("refused question answer must leave question open")
	}

	// Rerun -> 403 project_access_blocked, 0 new tasks.
	rerunReq := newRequestAsUser(alice, http.MethodPost, "/api/issues/"+issueWithHist+"/rerun", map[string]any{})
	rerunResp := testutil.Call(t, testHandler.RerunIssue, withURLParam(rerunReq, "id", issueWithHist)).Want(http.StatusForbidden)
	if !strings.Contains(rerunResp.Body.String(), string(ReasonProjectAccessBlocked)) {
		t.Fatalf("rerun body = %s, want %s", rerunResp.Body.String(), ReasonProjectAccessBlocked)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND id <> $2`, issueWithHist, priorBobTaskID); n != 0 {
		t.Fatalf("rerun created tasks after revoke: %d", n)
	}

	// Plain comment on issue with pre-existing queued Bob task must NOT merge into it.
	var queuedFollowup CommentResponse
	queuedCommentReq := newRequestAsUser(alice, http.MethodPost, "/api/issues/"+issueQueued+"/comments", map[string]any{
		"content": "should not merge into bob queued task",
	})
	testutil.Call(t, testHandler.CreateComment, withURLParam(queuedCommentReq, "id", issueQueued)).Want(http.StatusCreated).JSON(&queuedFollowup)
	assertBlockedOutcome(t, "pre-queued merge plain comment", queuedFollowup.TriggerOutcomes)
	var preQueuedTrigger string
	if err := testPool.QueryRow(ctx, `SELECT trigger_comment_id::text FROM agent_task_queue WHERE id = $1`, preQueuedTaskID).Scan(&preQueuedTrigger); err != nil {
		t.Fatalf("read pre-queued trigger: %v", err)
	}
	if preQueuedTrigger != queuedTrigger {
		t.Fatalf("unauthorized comment merged into bob queued task: trigger=%s, want %s", preQueuedTrigger, queuedTrigger)
	}

	// Drain replay obligation -> terminally refused, 0 new tasks.
	if err := testHandler.DrainCommentDeliveryObligations(ctx, 50); err != nil {
		t.Fatalf("drain obligations: %v", err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment_delivery_obligation WHERE comment_id = $1`, replayComment); n != 0 {
		t.Fatalf("expected revoked replay obligation settled, still has %d", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND id <> $2`, issueQueued, preQueuedTaskID); n != 0 {
		t.Fatalf("drain queued %d tasks after revoke, want 0", n)
	}

	// Claim on Bob's runtime must refuse delivery of pre-existing queued task (error_project_access_revoked).
	if claimed := claimTaskByRuntimeAsUser(t, bob, bobRuntime); claimed != nil {
		t.Fatalf("bob runtime must not claim revoked private-project task %s", claimed.ID)
	}
	var preQueuedStatus, preQueuedReason string
	if err := testPool.QueryRow(ctx, `SELECT status, COALESCE(failure_reason, '') FROM agent_task_queue WHERE id = $1`, preQueuedTaskID).Scan(&preQueuedStatus, &preQueuedReason); err != nil {
		t.Fatalf("read pre-queued final status: %v", err)
	}
	if preQueuedStatus == "running" || preQueuedStatus == "dispatched" {
		t.Fatalf("revoked pre-queued task unexpectedly advanced to %s (reason=%s)", preQueuedStatus, preQueuedReason)
	}
}
