package handler

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// RecoverOrphanedTasks is called by the daemon at startup for each runtime
// it owns. It atomically fails any dispatched/running tasks the server still
// believes belong to that runtime — those are the tasks the previous daemon
// process was running when it died — and triggers MaybeRetryFailedTask for
// each so retry-safe work gets a fresh attempt. Started Muse executions retain
// a cleanup fence because their workers can survive the daemon process.
//
// This is the targeted fix for "issue stuck at in_progress when daemon
// restarts mid-task": the runtime heartbeat sweeper takes up to 75s + the
// in-process task timeout (2.5h) to notice such tasks; the daemon itself
// knows the moment it comes back up, so we let it report orphan recovery.
func (h *Handler) RecoverOrphanedTasks(w http.ResponseWriter, r *http.Request) {
	runtimeID := chi.URLParam(r, "runtimeId")
	if _, ok := h.requireDaemonRuntimeAccess(w, r, runtimeID); !ok {
		return
	}

	rows, err := h.TaskService.RecoverOrphanedTasksForRuntime(r.Context(), parseUUID(runtimeID))
	if err != nil {
		slog.Warn("recover-orphans failed", "runtime_id", runtimeID, "error", err)
		writeError(w, http.StatusInternalServerError, "recover orphans failed")
		return
	}

	// Funnel through the shared post-failure pipeline so we get the same
	// task:failed events, agent reconcile, issue rollback, and auto-retry
	// behaviour as the runtime sweeper. This was previously a fast-path
	// that bypassed those side effects, leaving the UI stale when no retry
	// was created (max_attempts exhausted, autopilot, non-retryable reason).
	retried := h.TaskService.HandleFailedTasks(r.Context(), rows)

	if len(rows) > 0 {
		slog.Info("recover-orphans completed",
			"runtime_id", runtimeID,
			"orphaned", len(rows),
			"retried", retried,
		)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"orphaned": len(rows),
		"retried":  retried,
	})
}

// PinTaskSession lets the daemon persist the agent's session_id and
// work_dir as soon as they're known — typically right after the agent
// emits its first system message — so a crash mid-run doesn't lose the
// resume pointer needed to continue the conversation on the next attempt.
type PinTaskSessionRequest struct {
	SessionID string `json:"session_id,omitempty"`
	WorkDir   string `json:"work_dir,omitempty"`
}

func (h *Handler) PinTaskSession(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "taskId")
	if _, ok := h.requireDaemonTaskAccess(w, r, taskID); !ok {
		return
	}

	var req PinTaskSessionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.SessionID == "" && req.WorkDir == "" {
		writeError(w, http.StatusBadRequest, "session_id or work_dir required")
		return
	}

	params := db.UpdateAgentTaskSessionParams{ID: parseUUID(taskID)}
	if req.SessionID != "" {
		params.SessionID = pgtype.Text{String: req.SessionID, Valid: true}
	}
	if req.WorkDir != "" {
		params.WorkDir = pgtype.Text{String: req.WorkDir, Valid: true}
	}
	// The pin can arrive after the user has already cancelled the run — it is
	// asynchronous, and for Codex it waits for the rollout to reach the store.
	// The cancel transaction then found no session to publish, so the chat's
	// resume pointer is still on the previous turn and would shadow the session
	// this pin is about to record (the claim handler reads the pointer before
	// the GetLastChatTaskSession fallback). Advancing it here closes that half
	// of GH #6340.
	//
	// Both writes commit together. Landing the session on the task row first and
	// the pointer second leaves the same window the cancel path had: the row
	// already names the new session while the pointer still names the previous
	// turn, and a follow-up claimed in between resumes the older one. The lock
	// comes first for the same reason it does in CancelTaskWithResult —
	// chat_session -> agent_task_queue is the global order, and ErrNoRows simply
	// means there is no session to lock or advance.
	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		slog.Warn("pin-session failed to start tx", "task_id", taskID, "error", err)
		writeError(w, http.StatusInternalServerError, "pin session failed")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	if _, err := qtx.LockChatSessionForTask(r.Context(), params.ID); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		slog.Warn("pin-session failed to lock chat session", "task_id", taskID, "error", err)
		writeError(w, http.StatusInternalServerError, "pin session failed")
		return
	}
	if err := qtx.UpdateAgentTaskSession(r.Context(), params); err != nil {
		slog.Warn("pin-session failed", "task_id", taskID, "error", err)
		writeError(w, http.StatusInternalServerError, "pin session failed")
		return
	}
	// The statement re-reads the row, ignores anything that is not a cancelled
	// chat task, and refuses to move the pointer when a newer turn already owns
	// a session — so a straggler pin cannot drag the conversation backwards.
	if err := qtx.AdvanceCancelledChatSessionPointer(r.Context(), params.ID); err != nil {
		slog.Warn("advance cancelled chat session pointer failed", "task_id", taskID, "error", err)
		writeError(w, http.StatusInternalServerError, "pin session failed")
		return
	}
	if err := qtx.AdvanceCancelledChatSessionAgentState(r.Context(), params.ID); err != nil {
		slog.Warn("advance cancelled chat session agent state failed", "task_id", taskID, "error", err)
		writeError(w, http.StatusInternalServerError, "pin session failed")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		slog.Warn("pin-session commit failed", "task_id", taskID, "error", err)
		writeError(w, http.StatusInternalServerError, "pin session failed")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// RerunIssueRequest is the optional body of POST /api/issues/{id}/rerun.
// All fields are optional; an empty body keeps the legacy "rerun the issue's
// current assignee" behaviour used by the CLI.
type RerunIssueRequest struct {
	// TaskID identifies the execution-log row the user clicked retry on.
	// When set, the rerun targets the agent that ran that specific task
	// (and reuses its leader/worker role) rather than the issue's current
	// assignee — so clicking retry on row that belonged to a now-displaced
	// agent re-fires that same agent, not the new assignee.
	TaskID string `json:"task_id,omitempty"`
	// Fresh discards continuity: the rerun starts a new session and a new
	// working directory instead of continuing the source run's. This is the
	// user's explicit judgement that the prior conversation is no longer
	// worth carrying — the server does not decide that on its own.
	Fresh bool `json:"fresh,omitempty"`
}

// RerunIssue preserves the issue-scoped API used by installed clients. A
// task_id repeats that run; an empty body targets the current assignee.
func (h *Handler) RerunIssue(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	issue, ok := h.loadIssueForUser(w, r, id)
	if !ok {
		return
	}

	// Body is optional. A zero-length body or `{}` keeps the legacy
	// assignee-driven rerun behaviour the CLI relies on.
	var req RerunIssueRequest
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}

	var sourceTaskID pgtype.UUID
	if req.TaskID != "" {
		parsed, ok := parseUUIDOrBadRequest(w, req.TaskID, "task_id")
		if !ok {
			return
		}
		sourceTaskID = parsed
	}
	h.rerunIssue(w, r, issue, sourceTaskID, req.Fresh)
}

// RerunTaskByUser repeats an issue-linked run without requiring its issue ID.
func (h *Handler) RerunTaskByUser(w http.ResponseWriter, r *http.Request) {
	if _, ok := requireUserID(w, r); !ok {
		return
	}
	workspaceID, ok := parseUUIDOrBadRequest(w, ctxWorkspaceID(r.Context()), "workspace id")
	if !ok {
		return
	}
	taskID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "taskId"), "task id")
	if !ok {
		return
	}
	source, err := h.Queries.GetAgentTaskInWorkspace(r.Context(), db.GetAgentTaskInWorkspaceParams{
		ID: taskID, WorkspaceID: workspaceID,
	})
	if err != nil {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	// A run in a private project the caller cannot see is a missing run
	// (MUL-8472), before its issue's own lookup can answer for it.
	if !h.requireTaskVisible(w, r, uuidToString(workspaceID), source, http.StatusNotFound, "task not found") {
		return
	}
	if !source.IssueID.Valid {
		writeError(w, http.StatusBadRequest, "only issue-linked runs can be rerun with this endpoint")
		return
	}
	issue, ok := h.loadIssueForUser(w, r, uuidToString(source.IssueID))
	if !ok {
		return
	}
	var req struct {
		Fresh bool `json:"fresh"`
	}
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}
	h.rerunIssue(w, r, issue, source.ID, req.Fresh)
}

func (h *Handler) rerunIssue(w http.ResponseWriter, r *http.Request, issue db.Issue, sourceTaskID pgtype.UUID, fresh bool) {
	// A manual rerun is a direct human action: attribute the new run to the
	// rerunning member (MUL-4302 §5). Resolve the actor the same way assign/promote
	// does; an agent A2A actor is not a human and threads an invalid actor.
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	workspaceID := uuidToString(issue.WorkspaceID)
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	actorUserID := memberActorUserID(actorType, actorID)

	// Re-validate the operator's invoke permission on the resolved target agent
	// before cancelling / creating anything (MUL-4525). Issue visibility does not
	// grant the right to trigger a private agent — a task_id rerun must gate the
	// historical agent, not the (possibly reassigned) current assignee.
	originatorUserID := h.invokeOriginatorFromRequest(r, actorType, actorID)
	canInvoke := func(agent db.Agent) bool {
		return h.canInvokeAgent(r.Context(), agent, actorType, actorID, originatorUserID, workspaceID)
	}

	actedAt := h.agentTriggerTime(r.Context())
	task, err := h.TaskService.RerunIssue(r.Context(), issue.ID, sourceTaskID, pgtype.UUID{}, actorUserID, fresh, canInvoke)
	if errors.Is(err, service.ErrRerunInvokeNotAllowed) {
		h.writeDispatchBlocked(w, http.StatusForbidden, ReasonInvocationNotAllowed)
		return
	}
	if errors.Is(err, service.ErrIssueInTriage) {
		h.writeDispatchBlocked(w, http.StatusForbidden, ReasonIssueInTriage)
		return
	}
	if errors.Is(err, service.ErrProjectAccessDenied) {
		h.writeDispatchBlocked(w, http.StatusForbidden, ReasonProjectAccessBlocked)
		return
	}
	// Not a dispatch refusal: the issue may well be runnable, and only the named
	// source is ineligible. It falls through to the 400 below with the
	// sentinel's own sentence, like the sibling "does not belong to this issue".
	if err != nil {
		slog.Warn("issue rerun failed", "issue_id", uuidToString(issue.ID), "error", err)
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	h.archiveActorInboxOnAgentTrigger(r.Context(), workspaceID, uuidToString(issue.ID), actorType, actorID, actedAt)
	freshStr := "false"
	if fresh {
		freshStr = "true"
	}
	h.recordIssueActivity(r.Context(), issue.WorkspaceID, issue.ID, actorType, actorID, "task_rerun", map[string]string{
		"task_id":  uuidToString(task.ID),
		"agent_id": uuidToString(task.AgentID),
		"fresh":    freshStr,
	})
	resp := taskToResponse(*task, uuidToString(issue.WorkspaceID))
	h.hydrateTaskAttributions(r.Context(), []*TaskAttribution{resp.Attribution})
	writeJSON(w, http.StatusAccepted, resp)
}

// RetrySourceContextQuickCreate manually re-enqueues a failed issue-less
// quick-create while atomically moving its pending immutable source context to
// the new task. The workspace middleware supplies tenancy; the service also
// requires the original requester and the normal private-agent invoke gate.
func (h *Handler) RetrySourceContextQuickCreate(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	workspaceID, ok := parseUUIDOrBadRequest(w, ctxWorkspaceID(r.Context()), "workspace id")
	if !ok {
		return
	}
	requesterID, ok := parseUUIDOrBadRequest(w, userID, "user id")
	if !ok {
		return
	}
	taskID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "taskId"), "task id")
	if !ok {
		return
	}
	canInvoke := func(agent db.Agent) bool {
		return h.canInvokeAgent(r.Context(), agent, "member", userID, userID, uuidToString(workspaceID))
	}
	var task *db.AgentTaskQueue
	hidden, err := h.taskInHiddenProject(r, workspaceID, taskID)
	if err == nil {
		if hidden {
			// The requester may have lost access to the project the context
			// was captured from since (MUL-8472); the run is gone for them.
			err = service.ErrSourceContextRetryUnavailable
		} else {
			task, err = h.TaskService.RetrySourceContextQuickCreate(r.Context(), workspaceID, requesterID, taskID, canInvoke)
		}
	}
	if errors.Is(err, service.ErrRerunInvokeNotAllowed) {
		h.writeDispatchBlocked(w, http.StatusForbidden, ReasonInvocationNotAllowed)
		return
	}
	if errors.Is(err, service.ErrSourceContextRetryUnavailable) {
		writeJSON(w, http.StatusConflict, map[string]any{
			"code":  "source_context_retry_unavailable",
			"error": "This context can no longer be retried. Start again from the branch point.",
		})
		return
	}
	if err != nil {
		slog.Warn("source context quick-create retry failed", "task_id", uuidToString(taskID), "error", err)
		writeError(w, http.StatusInternalServerError, "retry source context quick create")
		return
	}
	resp := taskToResponse(*task, uuidToString(workspaceID))
	h.hydrateTaskAttributions(r.Context(), []*TaskAttribution{resp.Attribution})
	writeJSON(w, http.StatusAccepted, resp)
}

// ReassignTaskRequest is the body of POST /api/tasks/{taskId}/reassign.
type ReassignTaskRequest struct {
	AgentID string `json:"agent_id"`
}

// ReassignTaskResponse returns both the cancelled source task and the
// replacement (or coalesced) task for the newly chosen agent.
type ReassignTaskResponse struct {
	CancelledTask   AgentTaskResponse `json:"cancelled_task"`
	Task            AgentTaskResponse `json:"task"`
	Coalesced       bool              `json:"coalesced"`
	AssigneeUpdated bool              `json:"assignee_updated"`
}

// ReassignTaskByUser atomically switches a still-queued issue task to another
// agent the caller is allowed to invoke.
func (h *Handler) ReassignTaskByUser(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	workspaceIDStr := ctxWorkspaceID(r.Context())
	workspaceID, ok := parseUUIDOrBadRequest(w, workspaceIDStr, "workspace id")
	if !ok {
		return
	}
	taskID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "taskId"), "task id")
	if !ok {
		return
	}

	var req ReassignTaskRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	targetAgentID, ok := parseUUIDOrBadRequest(w, req.AgentID, "agent_id")
	if !ok {
		return
	}

	source, err := h.Queries.GetAgentTaskInWorkspace(r.Context(), db.GetAgentTaskInWorkspaceParams{
		ID:          taskID,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if !h.requireTaskVisible(w, r, workspaceIDStr, source, http.StatusNotFound, "task not found") {
		return
	}
	if !source.IssueID.Valid || source.ChatSessionID.Valid || source.AutopilotRunID.Valid || source.DocID.Valid || computeTaskKind(source) == "quick_create" {
		writeError(w, http.StatusBadRequest, "only queued issue tasks can be reassigned")
		return
	}

	actorType, actorID := h.resolveActor(r, userID, workspaceIDStr)
	// Caller must be able to act on the source agent (mirrors CancelTaskByUser).
	sourceAgent, err := h.Queries.GetAgentInWorkspace(r.Context(), db.GetAgentInWorkspaceParams{
		ID:          source.AgentID,
		WorkspaceID: workspaceID,
	})
	if err != nil {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if !h.canAccessPrivateAgent(r.Context(), sourceAgent, actorType, actorID, workspaceIDStr) {
		writeError(w, http.StatusForbidden, "you do not have access to this agent")
		return
	}

	issue, ok := h.loadIssueForUser(w, r, uuidToString(source.IssueID))
	if !ok {
		return
	}

	actorUserID := memberActorUserID(actorType, actorID)
	originatorUserID := h.invokeOriginatorFromRequest(r, actorType, actorID)
	canInvoke := func(agent db.Agent) bool {
		return h.canInvokeAgent(r.Context(), agent, actorType, actorID, originatorUserID, workspaceIDStr)
	}
	cancelledBy := h.taskCancellationActor(r.Context(), actorType, actorID)

	actedAt := h.agentTriggerTime(r.Context())
	res, err := h.TaskService.ReassignQueuedIssueTask(
		r.Context(),
		issue,
		source.ID,
		targetAgentID,
		actorUserID,
		cancelledBy,
		canInvoke,
	)
	switch {
	case errors.Is(err, service.ErrTaskNoLongerQueued):
		writeJSON(w, http.StatusConflict, map[string]any{
			"code":  "task_no_longer_queued",
			"error": err.Error(),
		})
		return
	case errors.Is(err, service.ErrReassignTargetPendingSlotTaken):
		writeJSON(w, http.StatusConflict, map[string]any{
			"code":  "target_already_pending",
			"error": err.Error(),
		})
		return
	case errors.Is(err, service.ErrRerunInvokeNotAllowed):
		h.writeDispatchBlocked(w, http.StatusForbidden, ReasonInvocationNotAllowed)
		return
	case errors.Is(err, service.ErrIssueInTriage):
		h.writeDispatchBlocked(w, http.StatusForbidden, ReasonIssueInTriage)
		return
	case errors.Is(err, service.ErrProjectAccessDenied):
		h.writeDispatchBlocked(w, http.StatusForbidden, ReasonProjectAccessBlocked)
		return
	case errors.Is(err, service.ErrReassignSameAgent),
		errors.Is(err, service.ErrReassignUnsupportedTask),
		errors.Is(err, service.ErrReassignTargetUnavailable):
		writeError(w, http.StatusBadRequest, err.Error())
		return
	case err != nil:
		slog.Warn("queued task reassign failed", "task_id", uuidToString(source.ID), "error", err)
		writeError(w, http.StatusInternalServerError, "reassign queued task failed")
		return
	}

	if res.AssigneeUpdated && res.UpdatedIssue != nil && res.PrevIssue != nil {
		prev := *res.PrevIssue
		updated := *res.UpdatedIssue
		issueResp := issueToResponse(updated, h.getIssuePrefix(r.Context(), updated.WorkspaceID))
		h.fillStatusCategory(r.Context(), updated.WorkspaceID, projectaccess.Hidden{}, &issueResp)
		h.publish(protocol.EventIssueUpdated, workspaceIDStr, actorType, actorID, map[string]any{
			"issue":                      issueResp,
			"assignee_changed":           true,
			"status_changed":             false,
			"priority_changed":           false,
			"project_changed":            false,
			"start_date_changed":         false,
			"due_date_changed":           false,
			"description_changed":        false,
			"title_changed":              false,
			"parent_changed":             false,
			"stage_changed":              false,
			"prev_parent_issue_id":       uuidToPtr(prev.ParentIssueID),
			"prev_title":                 prev.Title,
			"prev_assignee_type":         textToPtr(prev.AssigneeType),
			"prev_assignee_id":           uuidToPtr(prev.AssigneeID),
			"prev_status":                prev.Status,
			"prev_priority":              prev.Priority,
			"prev_start_date":            dateToPtr(prev.StartDate),
			"prev_due_date":              dateToPtr(prev.DueDate),
			"prev_description":           textToPtr(prev.Description),
			"creator_type":               prev.CreatorType,
			"creator_id":                 uuidToString(prev.CreatorID),
			"duplicate_of_issue_id":      liveDuplicateMark(updated.Status, updated.DuplicateOfIssueID),
			"prev_duplicate_of_issue_id": liveDuplicateMark(prev.Status, prev.DuplicateOfIssueID),
		})
	} else {
		h.recordIssueActivity(r.Context(), issue.WorkspaceID, issue.ID, actorType, actorID, "task_reassigned", map[string]string{
			"task_id":       uuidToString(res.Task.ID),
			"from_agent_id": uuidToString(res.CancelledTask.AgentID),
			"to_agent_id":   uuidToString(res.Task.AgentID),
		})
	}
	h.archiveActorInboxOnAgentTrigger(r.Context(), workspaceIDStr, uuidToString(issue.ID), actorType, actorID, actedAt)

	cancelledResp := taskToResponse(res.CancelledTask, workspaceIDStr)
	newResp := taskToResponse(res.Task, workspaceIDStr)
	h.hydrateTaskAttributions(r.Context(), []*TaskAttribution{cancelledResp.Attribution, newResp.Attribution})

	writeJSON(w, http.StatusOK, ReassignTaskResponse{
		CancelledTask:   cancelledResp,
		Task:            newResp,
		Coalesced:       res.Coalesced,
		AssigneeUpdated: res.AssigneeUpdated,
	})
}
