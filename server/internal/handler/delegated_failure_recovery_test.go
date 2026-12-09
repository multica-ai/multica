package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestUpdateComment_RequeuesDelegatedFailureRecoverySurvivor(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	runtimeID := createClaimReclaimRuntime(t, ctx, "delegated recovery cancellation runtime")
	coordinatorID, sourceIssueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "delegated recovery coordinator")
	if _, err := testPool.Exec(ctx, `
		UPDATE issue SET assignee_type = 'agent', assignee_id = $2 WHERE id = $1`, sourceIssueID, coordinatorID); err != nil {
		t.Fatalf("assign source issue: %v", err)
	}

	var workerID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent (
			workspace_id, name, description, runtime_mode, runtime_config,
			runtime_id, visibility, max_concurrent_tasks, owner_id
		)
		VALUES ($1, 'delegated recovery worker', '', 'cloud', '{}'::jsonb, $2, 'private', 1, $3)
		RETURNING id`, testWorkspaceID, runtimeID, testUserID).Scan(&workerID); err != nil {
		t.Fatalf("create worker agent: %v", err)
	}
	t.Cleanup(func() { testPool.Exec(ctx, `DELETE FROM agent WHERE id = $1`, workerID) })

	var workerIssueID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO issue (workspace_id, title, status, priority, creator_id, creator_type, number, position)
		VALUES (
			$1, 'delegated recovery worker issue', 'in_progress', 'none', $2, 'member',
			(SELECT COALESCE(MAX(number), 82649) + 1 FROM issue WHERE workspace_id = $1),
			0
		)
		RETURNING id`, testWorkspaceID, testUserID).Scan(&workerIssueID); err != nil {
		t.Fatalf("create worker issue: %v", err)
	}
	t.Cleanup(func() { testPool.Exec(ctx, `DELETE FROM issue WHERE id = $1`, workerIssueID) })

	var sourceTaskID, failedTaskID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority,
			originator_user_id, accountable_user_id, originator_source
		)
		VALUES ($1, $2, $3, 'completed', 0, $4, $4, 'direct_human')
		RETURNING id`, coordinatorID, runtimeID, sourceIssueID, testUserID).Scan(&sourceTaskID); err != nil {
		t.Fatalf("create source task: %v", err)
	}
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority,
			originator_user_id, accountable_user_id, originator_source,
			delegated_from_task_id, trigger_evidence_kind, failure_reason, error, completed_at
		)
		VALUES ($1, $2, $3, 'failed', 0, $4, $4, 'delegation', $5, 'comment',
		        'agent_error.process_failure', 'worker exited', now())
		RETURNING id`, workerID, runtimeID, workerIssueID, testUserID, sourceTaskID).Scan(&failedTaskID); err != nil {
		t.Fatalf("create failed delegated task: %v", err)
	}

	var humanCommentID, recoveryCommentID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, type, created_at)
		VALUES ($1, $2, 'member', $3, 'original instruction', 'comment', now() - interval '1 second')
		RETURNING id`, sourceIssueID, testWorkspaceID, testUserID).Scan(&humanCommentID); err != nil {
		t.Fatalf("create human comment: %v", err)
	}
	if err := testPool.QueryRow(ctx, `
		INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, type, source_task_id)
		VALUES ($1, $2, 'system', $3, 'resume delegated coordination', 'progress_update', $4)
		RETURNING id`, sourceIssueID, testWorkspaceID, testUserID, failedTaskID).Scan(&recoveryCommentID); err != nil {
		t.Fatalf("create recovery comment: %v", err)
	}

	var cancelledTaskID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority, trigger_comment_id,
			coalesced_comment_ids, delivered_comment_ids, originator_user_id,
			accountable_user_id, originator_source
		)
		VALUES ($1, $2, $3, 'queued', 0, $4, ARRAY[$5::uuid], '{}', $6, $6, 'direct_human')
		RETURNING id`, coordinatorID, runtimeID, sourceIssueID, recoveryCommentID, humanCommentID, testUserID).Scan(&cancelledTaskID); err != nil {
		t.Fatalf("create queued coordinator batch: %v", err)
	}
	w := httptest.NewRecorder()
	req := newRequest(http.MethodPut, "/api/comments/"+humanCommentID, map[string]any{
		"content": "edited instruction",
	})
	req = withURLParam(req, "commentId", humanCommentID)
	testHandler.UpdateComment(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("UpdateComment: got %d: %s", w.Code, w.Body.String())
	}

	var cancelledStatus string
	if err := testPool.QueryRow(ctx, `SELECT status FROM agent_task_queue WHERE id = $1`, cancelledTaskID).Scan(&cancelledStatus); err != nil {
		t.Fatalf("read cancelled task: %v", err)
	}
	if cancelledStatus != "cancelled" {
		t.Fatalf("original batch status = %q, want cancelled", cancelledStatus)
	}
	var activeTasks int
	var recoveryCovered bool
	if err := testPool.QueryRow(ctx, `
		SELECT count(*), COALESCE(bool_or(trigger_comment_id = $3::uuid OR $3::uuid = ANY(coalesced_comment_ids)), false)
		FROM agent_task_queue
		WHERE agent_id = $1 AND issue_id = $2
		  AND status IN ('queued', 'dispatched', 'running', 'waiting_local_directory')`, coordinatorID, sourceIssueID, recoveryCommentID).
		Scan(&activeTasks, &recoveryCovered); err != nil {
		t.Fatalf("read rebuilt coordinator task: %v", err)
	}
	// Rebuilding an old cross-thread batch preserves both independent runs.
	if activeTasks != 2 || !recoveryCovered {
		t.Fatalf("rebuilt active tasks/recovery coverage = %d/%v, want 2/true", activeTasks, recoveryCovered)
	}
}

func TestDelegatedFailureRecoveryClaimDynamicPromptAndListFiltering(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	runtimeID := createClaimReclaimRuntime(t, ctx, "delegated failure claim runtime")
	coordinatorID, sourceIssueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "Xeon Coord")

	var workerID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent (
			workspace_id, name, description, runtime_mode, runtime_config,
			runtime_id, visibility, max_concurrent_tasks, owner_id
		)
		VALUES ($1, 'Lambda Worker', '', 'cloud', '{}'::jsonb, $2, 'private', 1, $3)
		RETURNING id`, testWorkspaceID, runtimeID, testUserID).Scan(&workerID); err != nil {
		t.Fatalf("create worker agent: %v", err)
	}
	t.Cleanup(func() { testPool.Exec(ctx, `DELETE FROM agent WHERE id = $1`, workerID) })

	var rootCommentID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, type)
		VALUES ($1, $2, 'agent', $3, '@Lambda please handle Phase 1', 'comment')
		RETURNING id`, sourceIssueID, testWorkspaceID, coordinatorID).Scan(&rootCommentID); err != nil {
		t.Fatalf("create delegation comment: %v", err)
	}

	var sourceTaskID, failedTaskID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority,
			originator_user_id, accountable_user_id, originator_source
		)
		VALUES ($1, $2, $3, 'completed', 0, $4, $4, 'direct_human')
		RETURNING id`, coordinatorID, runtimeID, sourceIssueID, testUserID).Scan(&sourceTaskID); err != nil {
		t.Fatalf("create source task: %v", err)
	}
	secret := "sk-" + strings.Repeat("b", 24)
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority, trigger_comment_id,
			originator_user_id, accountable_user_id, originator_source,
			delegated_from_task_id, trigger_evidence_kind, failure_reason, error, completed_at
		)
		VALUES ($1, $2, $3, 'failed', 0, $4, $5, $5, 'delegation', $6, 'comment',
		        'agent_error.unknown', $7, now())
		RETURNING id`, workerID, runtimeID, sourceIssueID, rootCommentID, testUserID, sourceTaskID,
		"NOT_FOUND (code 404): entity missing "+secret+"; agy stderr: trace").Scan(&failedTaskID); err != nil {
		t.Fatalf("create failed same-issue delegated task: %v", err)
	}

	var recoveryCommentID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, type, parent_id, source_task_id)
		VALUES ($1, $2, 'system', '00000000-0000-0000-0000-000000000000',
		        'Lambda Worker''s delegated run failed; Xeon Coord was notified to resume.',
		        'progress_update', $3, $4)
		RETURNING id`, sourceIssueID, testWorkspaceID, rootCommentID, failedTaskID).Scan(&recoveryCommentID); err != nil {
		t.Fatalf("create recovery comment: %v", err)
	}

	var recoveryTaskID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority, trigger_comment_id,
			originator_user_id, accountable_user_id, originator_source,
			delegated_from_task_id, trigger_evidence_kind, trigger_evidence_ref_id
		)
		VALUES ($1, $2, $3, 'queued', 0, $4, $5, $5, 'delegation', $6, 'delegated_failure', $6)
		RETURNING id`, coordinatorID, runtimeID, sourceIssueID, recoveryCommentID, testUserID, failedTaskID).Scan(&recoveryTaskID); err != nil {
		t.Fatalf("create recovery task: %v", err)
	}

	// 1. ListComments omits childless recovery signals (CLI parity).
	listW := httptest.NewRecorder()
	listReq := newRequest(http.MethodGet, "/api/issues/"+sourceIssueID+"/comments", nil)
	listReq = withURLParam(listReq, "id", sourceIssueID)
	testHandler.ListComments(listW, listReq)
	if listW.Code != http.StatusOK {
		t.Fatalf("ListComments: got %d: %s", listW.Code, listW.Body.String())
	}
	var listed []CommentResponse
	if err := json.Unmarshal(listW.Body.Bytes(), &listed); err != nil {
		t.Fatalf("decode ListComments: %v", err)
	}
	for _, c := range listed {
		if c.ID == recoveryCommentID {
			t.Fatalf("ListComments included childless recovery outbox row %s", recoveryCommentID)
		}
	}

	// 2. ListTimeline hydrates display-safe delegated_failure metadata.
	tlW := httptest.NewRecorder()
	tlReq := newRequest(http.MethodGet, "/api/issues/"+sourceIssueID+"/timeline", nil)
	tlReq = withURLParam(tlReq, "id", sourceIssueID)
	testHandler.ListTimeline(tlW, tlReq)
	if tlW.Code != http.StatusOK {
		t.Fatalf("ListTimeline: got %d: %s", tlW.Code, tlW.Body.String())
	}
	var timeline []TimelineEntry
	if err := json.Unmarshal(tlW.Body.Bytes(), &timeline); err != nil {
		t.Fatalf("decode ListTimeline: %v", err)
	}
	var foundTimelineEntry *TimelineEntry
	for i := range timeline {
		if timeline[i].ID == recoveryCommentID {
			foundTimelineEntry = &timeline[i]
			break
		}
	}
	if foundTimelineEntry == nil || foundTimelineEntry.DelegatedFailure == nil {
		t.Fatalf("ListTimeline did not hydrate delegated_failure on recovery entry")
	}
	if !foundTimelineEntry.DelegatedFailure.SameIssue || foundTimelineEntry.DelegatedFailure.FailedAgentName != "Lambda Worker" {
		t.Fatalf("unexpected timeline delegated_failure: %+v", foundTimelineEntry.DelegatedFailure)
	}
	if strings.Contains(foundTimelineEntry.DelegatedFailure.ErrorSummary, secret) || strings.Contains(foundTimelineEntry.DelegatedFailure.ErrorSummary, "agy stderr") {
		t.Fatalf("timeline error_summary was not sanitized: %q", foundTimelineEntry.DelegatedFailure.ErrorSummary)
	}

	// 3. ListTasksByIssue hydrates delegated_failure on the coordinator recovery task.
	tasksW := httptest.NewRecorder()
	tasksReq := newRequest(http.MethodGet, "/api/issues/"+sourceIssueID+"/tasks", nil)
	tasksReq = withURLParam(tasksReq, "id", sourceIssueID)
	testHandler.ListTasksByIssue(tasksW, tasksReq)
	if tasksW.Code != http.StatusOK {
		t.Fatalf("ListTasksByIssue: got %d: %s", tasksW.Code, tasksW.Body.String())
	}
	var tasksResp []AgentTaskResponse
	if err := json.Unmarshal(tasksW.Body.Bytes(), &tasksResp); err != nil {
		t.Fatalf("decode ListTasksByIssue: %v", err)
	}
	var foundTask *AgentTaskResponse
	for i := range tasksResp {
		if tasksResp[i].ID == recoveryTaskID {
			foundTask = &tasksResp[i]
			break
		}
	}
	if foundTask == nil || foundTask.DelegatedFailure == nil || foundTask.DelegatedFailure.FailedAgentName != "Lambda Worker" {
		t.Fatalf("ListTasksByIssue did not hydrate delegated_failure on recovery task: %+v", foundTask)
	}

	// 4. ClaimTaskByRuntime builds the full LLM recovery prompt dynamically and
	// sets TriggerReplyOverride + TriggerReplyParentID to the original thread.
	claimW := httptest.NewRecorder()
	claimReq := newRequest(http.MethodPost, "/api/daemon/runtimes/"+runtimeID+"/claim", nil)
	claimReq = withURLParam(claimReq, "runtimeId", runtimeID)
	testHandler.ClaimTaskByRuntime(claimW, claimReq)
	if claimW.Code != http.StatusOK {
		t.Fatalf("ClaimTaskByRuntime: got %d: %s", claimW.Code, claimW.Body.String())
	}
	var claimed struct {
		Task AgentTaskResponse `json:"task"`
	}
	if err := json.Unmarshal(claimW.Body.Bytes(), &claimed); err != nil {
		t.Fatalf("decode ClaimTaskByRuntime: %v", err)
	}
	if !claimed.Task.TriggerReplyOverride || claimed.Task.TriggerReplyParentID != rootCommentID {
		t.Fatalf("claim reply routing = override:%v parent:%q, want true/%q",
			claimed.Task.TriggerReplyOverride, claimed.Task.TriggerReplyParentID, rootCommentID)
	}
	if claimed.Task.TriggerThreadID != rootCommentID {
		t.Fatalf("claim trigger_thread_id = %q, want %q", claimed.Task.TriggerThreadID, rootCommentID)
	}
	if !strings.Contains(claimed.Task.TriggerCommentContent, "Resume coordination:") ||
		!strings.Contains(claimed.Task.TriggerCommentContent, failedTaskID) ||
		!strings.Contains(claimed.Task.TriggerCommentContent, "[REDACTED API KEY]") ||
		strings.Contains(claimed.Task.TriggerCommentContent, secret) {
		t.Fatalf("claim dynamic recovery prompt unexpected: %q", claimed.Task.TriggerCommentContent)
	}
}
