package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type issueChatSessionBindingResponse struct {
	IssueID   string `json:"issue_id"`
	SessionID string `json:"session_id"`
	Title     string `json:"title"`
}

// ListIssueChatSessionBindings returns the workspace's issue -> chat session
// bindings so task detail property rows and list-row icons can link straight to
// the conversation without an N+1 request per issue. Visibility follows the
// bound issue's project (14A).
func (h *Handler) ListIssueChatSessionBindings(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	workspaceID := ctxWorkspaceID(r.Context())
	if !h.requireChatOwnerAccess(w, r, userID, workspaceID) {
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	rows, err := h.Queries.ListIssueChatSessionBindings(r.Context(), wsUUID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list issue chat session bindings")
		return
	}
	out := make([]issueChatSessionBindingResponse, 0, len(rows))
	for _, row := range rows {
		if err := h.sourceContextProjectVisible(r, wsUUID, row.ProjectID); err != nil {
			continue
		}
		out = append(out, issueChatSessionBindingResponse{
			IssueID:   uuidToString(row.IssueID),
			SessionID: uuidToString(row.SessionID),
			Title:     row.Title,
		})
	}
	writeJSON(w, http.StatusOK, out)
}

type setChatSessionModelRequest struct {
	Model *string `json:"model"`
}

// SetChatSessionModel sets a session-only model override. Changing the model
// cancels the active issue and chat executions bound to this session and
// re-enqueues them with the same trigger input so the new model takes effect
// immediately (11B/16A). Queued tasks read the session model at claim time.
func (h *Handler) SetChatSessionModel(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	workspaceID := ctxWorkspaceID(r.Context())
	sessionID := chi.URLParam(r, "sessionId")
	session, ok := h.gateChatSessionForUser(w, r, userID, workspaceID, sessionID)
	if !ok {
		return
	}
	var req setChatSessionModelRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	model := pgtype.Text{Valid: false}
	if req.Model != nil {
		trimmed := strings.TrimSpace(*req.Model)
		if trimmed != "" {
			model = pgtype.Text{String: trimmed, Valid: true}
		}
	}
	updated, err := h.Queries.SetChatSessionModel(r.Context(), db.SetChatSessionModelParams{
		ID:    session.ID,
		Model: model,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update chat session model")
		return
	}
	if err := h.rerunActiveIssueTasksForChatSession(r.Context(), session); err != nil {
		slog.Warn("set chat session model: failed to rerun active tasks",
			"chat_session_id", uuidToString(session.ID), "error", err)
	}
	h.publishChat(protocol.EventChatSessionUpdated, workspaceID, "member", userID, uuidToString(session.ID),
		protocol.ChatSessionUpdatedPayload{ChatSessionID: uuidToString(session.ID)})
	writeJSON(w, http.StatusOK, chatSessionToResponse(updated))
}

// SetChatSessionPermissionMode switches the conversation's agent-autonomy
// mode. Unlike a model switch it does not rerun in-flight tasks: the mode is
// read at claim time, so it governs the next turn and leaves a running turn
// untouched.
func (h *Handler) SetChatSessionPermissionMode(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	workspaceID := ctxWorkspaceID(r.Context())
	sessionID := chi.URLParam(r, "sessionId")
	session, ok := h.gateChatSessionForUser(w, r, userID, workspaceID, sessionID)
	if !ok {
		return
	}
	var req struct {
		Mode string `json:"mode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	mode, ok := protocol.NormalizeChatPermissionMode(req.Mode)
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid permission mode")
		return
	}
	updated, err := h.Queries.SetChatSessionPermissionMode(r.Context(), db.SetChatSessionPermissionModeParams{
		ID:             session.ID,
		PermissionMode: mode,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update chat session permission mode")
		return
	}
	h.publishChat(protocol.EventChatSessionUpdated, workspaceID, "member", userID, uuidToString(session.ID),
		protocol.ChatSessionUpdatedPayload{ChatSessionID: uuidToString(session.ID), PermissionMode: &mode})
	writeJSON(w, http.StatusOK, chatSessionToResponse(updated))
}

// rerunActiveIssueTasksForChatSession cancels the in-flight task(s) bound to
// this session — issue tasks via issue_chat_session_id and chat-message tasks
// via chat_session_id — and re-enqueues each one with the same trigger input so
// it starts fresh under the session's current model. Chat tasks must re-enqueue
// through CreateChatTask: CreateAgentTask writes no chat_session_id, so the
// new task would lose its transcript binding.
func (h *Handler) rerunActiveIssueTasksForChatSession(ctx context.Context, session db.ChatSession) error {
	active, err := h.Queries.ListActiveTasksByChatSession(ctx, session.ID)
	if err != nil {
		return err
	}
	for _, task := range active {
		if _, cancelErr := h.TaskService.CancelTask(ctx, task.ID); cancelErr != nil {
			slog.Warn("model switch: cancel active issue task failed", "task_id", uuidToString(task.ID), "error", cancelErr)
			continue
		}
		if task.IssueID.Valid {
			if err := h.rerunIssueTaskForModelSwitch(ctx, task); err != nil {
				slog.Warn("model switch: re-enqueue issue task failed", "task_id", uuidToString(task.ID), "error", err)
			}
			continue
		}
		// Chat-message task: issue_id is NULL and the transcript binding lives
		// in chat_session_id.
		chatParams := db.CreateChatTaskParams{
			ID:                     dbid.NewV7(),
			AgentID:                task.AgentID,
			Priority:               task.Priority,
			ChatSessionID:          task.ChatSessionID,
			InitiatorUserID:        task.InitiatorUserID,
			OriginatorUserID:       task.OriginatorUserID,
			AccountableUserID:      task.AccountableUserID,
			ForceFreshSession:      pgtype.Bool{Bool: true, Valid: true},
			RuntimeMcpOverlay:      task.RuntimeMcpOverlay,
			RuntimeConnectedApps:   task.RuntimeConnectedApps,
			OriginatorSource:       task.OriginatorSource,
			TriggerEvidenceKind:    task.TriggerEvidenceKind,
			TriggerEvidenceRefID:   task.TriggerEvidenceRefID,
			ChannelContextRevision: task.ChannelContextRevision,
			Context:                task.Context,
			AutopilotRunID:         task.AutopilotRunID,
			RuntimeID:              task.RuntimeID,
		}
		if _, enqueueErr := h.Queries.CreateChatTask(ctx, chatParams); enqueueErr != nil {
			slog.Warn("model switch: re-enqueue chat task failed", "task_id", uuidToString(task.ID), "error", enqueueErr)
		}
	}
	return nil
}

// rerunIssueTaskForModelSwitch re-enqueues a cancelled issue task with the same
// trigger input, forcing a fresh agent session so the switched model applies.
func (h *Handler) rerunIssueTaskForModelSwitch(ctx context.Context, task db.AgentTaskQueue) error {
	params := db.CreateAgentTaskParams{
		ID:                   dbid.NewV7(),
		AgentID:              task.AgentID,
		IssueID:              task.IssueID,
		Priority:             task.Priority,
		TriggerCommentID:     task.TriggerCommentID,
		CoalescedCommentIds:  task.CoalescedCommentIds,
		TriggerSummary:       task.TriggerSummary,
		ForceFreshSession:    pgtype.Bool{Bool: true, Valid: true},
		IsLeaderTask:         pgtype.Bool{Bool: task.IsLeaderTask, Valid: true},
		HandoffNote:          task.HandoffNote,
		SquadID:              task.SquadID,
		UsageSquadID:         task.UsageSquadID,
		OriginatorUserID:     task.OriginatorUserID,
		AccountableUserID:    task.AccountableUserID,
		RuntimeMcpOverlay:    task.RuntimeMcpOverlay,
		RuntimeConnectedApps: task.RuntimeConnectedApps,
		OriginatorSource:     task.OriginatorSource,
		DelegatedFromTaskID:  task.DelegatedFromTaskID,
		RuleVersionID:        task.RuleVersionID,
		RerunOfTaskID:        task.ID,
		TriggerEvidenceKind:  task.TriggerEvidenceKind,
		TriggerEvidenceRefID: task.TriggerEvidenceRefID,
		WorkflowStep:         task.WorkflowStep,
		RuntimeID:            task.RuntimeID,
		FreshRerun:           pgtype.Bool{Bool: true, Valid: true},
	}
	_, err := h.Queries.CreateAgentTask(ctx, params)
	return err
}

// ensureIssueChatSession creates the unique chat session bound to an issue when
// the issue is assigned to an agent at creation. It is idempotent: an existing
// binding is kept (8B/13A, no rebinding). A non-empty model seeds the session's
// model override so the enqueued task claims it (session override > agent model).
func (h *Handler) ensureIssueChatSession(ctx context.Context, issue db.Issue, creatorID pgtype.UUID, model string) (db.ChatSession, error) {
	if !issue.AssigneeType.Valid || issue.AssigneeType.String != "agent" || !issue.AssigneeID.Valid {
		return db.ChatSession{}, nil
	}
	return h.createIssueChatSession(ctx, issue, creatorID, model)
}

// createIssueChatSession is the single writer for issue-bound conversations.
// Callers have already verified that the creator can invoke the agent.
func (h *Handler) createIssueChatSession(ctx context.Context, issue db.Issue, creatorID pgtype.UUID, model string) (db.ChatSession, error) {
	if existing, err := h.Queries.GetChatSessionByIssue(ctx, issue.ID); err == nil {
		if model != "" {
			updated, mErr := h.Queries.SetChatSessionModel(ctx, db.SetChatSessionModelParams{
				ID:    existing.ID,
				Model: pgtype.Text{String: model, Valid: true},
			})
			if mErr != nil {
				return db.ChatSession{}, mErr
			}
			existing = updated
		}
		return existing, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return db.ChatSession{}, err
	}
	title := issue.Title
	if len([]rune(title)) > 200 {
		title = string([]rune(title)[:200])
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return db.ChatSession{}, err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	if _, err := qtx.LockWorkspaceForChatSessionCreate(ctx, issue.WorkspaceID); err != nil {
		return db.ChatSession{}, err
	}
	if _, err := qtx.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{
		ID:          issue.AssigneeID,
		WorkspaceID: issue.WorkspaceID,
	}); err != nil {
		return db.ChatSession{}, err
	}
	session, err := qtx.CreateChatSession(ctx, db.CreateChatSessionParams{
		ID:          dbid.NewV7(),
		WorkspaceID: issue.WorkspaceID,
		AgentID:     issue.AssigneeID,
		CreatorID:   creatorID,
		Title:       title,
		IssueID:     issue.ID,
	})
	if err != nil {
		return db.ChatSession{}, err
	}
	// Mark explicitly created so the empty conversation passes the public-chat
	// gate before the first mirrored message arrives.
	session, err = qtx.MarkChatSessionExplicitlyCreated(ctx, session.ID)
	if err != nil {
		return db.ChatSession{}, err
	}
	// Seed the model override in the same transaction so the daemon cannot
	// claim the enqueued task before the override it should run on is durable.
	if model != "" {
		session, err = qtx.SetChatSessionModel(ctx, db.SetChatSessionModelParams{
			ID:    session.ID,
			Model: pgtype.Text{String: model, Valid: true},
		})
		if err != nil {
			return db.ChatSession{}, err
		}
	}
	// Stamp any already-enqueued issue tasks for this issue with the binding.
	if _, err := qtx.SetIssueChatSessionIDForIssueTasks(ctx, db.SetIssueChatSessionIDForIssueTasksParams{
		IssueChatSessionID: session.ID,
		IssueID:            issue.ID,
	}); err != nil {
		return db.ChatSession{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return db.ChatSession{}, err
	}
	// Tell the creator's other tabs/devices so their session lists and the
	// issue->session binding cache refresh now; without this the issue detail
	// page keeps a stale "no conversation" binding cache (staleTime: Infinity)
	// and renders no entry point into the session.
	h.publishChat(protocol.EventChatSessionCreated, uuidToString(issue.WorkspaceID), "member", uuidToString(creatorID), uuidToString(session.ID), protocol.ChatSessionCreatedPayload{
		WorkspaceID:   uuidToString(issue.WorkspaceID),
		ChatSessionID: uuidToString(session.ID),
		AgentID:       uuidToString(session.AgentID),
		CreatorID:     uuidToString(creatorID),
		Title:         session.Title,
		IssueID:       uuidToString(issue.ID),
	})
	return session, nil
}

// issueChatSessionModel returns the session override for an issue task's claim
// payload, falling back to the agent's own model when unset.
func (h *Handler) issueChatSessionModel(ctx context.Context, issueID, workspaceID pgtype.UUID) (string, bool) {
	if !issueID.Valid || !workspaceID.Valid {
		return "", false
	}
	model, err := h.Queries.GetIssueChatSessionModel(ctx, db.GetIssueChatSessionModelParams{
		IssueID:     issueID,
		WorkspaceID: workspaceID,
	})
	if err != nil || !model.Valid || strings.TrimSpace(model.String) == "" {
		return "", false
	}
	return model.String, true
}

// chatSessionModelForClaim returns the session model override for a claimed
// task. Issue tasks look it up through the bound issue; chat-message tasks
// (CreateChatTask writes issue_id = NULL) through their own chat_session_id,
// so the model picked in the conversation applies to every turn in it.
func (h *Handler) chatSessionModelForClaim(ctx context.Context, task *db.AgentTaskQueue, workspaceID pgtype.UUID) (string, bool) {
	if task.IssueID.Valid {
		return h.issueChatSessionModel(ctx, task.IssueID, workspaceID)
	}
	if !task.ChatSessionID.Valid {
		return "", false
	}
	session, err := h.Queries.GetChatSession(ctx, task.ChatSessionID)
	if err != nil || !session.Model.Valid || strings.TrimSpace(session.Model.String) == "" {
		return "", false
	}
	return session.Model.String, true
}

// chatSessionPermissionModeForClaim returns the session's permission mode for
// a claimed task, resolving the two session bindings exactly like
// chatSessionModelForClaim. The empty mode (agent default) is returned as
// ("", true) so callers can distinguish "row says agent default" from "no
// bound session" if needed.
func (h *Handler) chatSessionPermissionModeForClaim(ctx context.Context, task *db.AgentTaskQueue, workspaceID pgtype.UUID) (string, bool) {
	if task.IssueID.Valid {
		mode, err := h.Queries.GetIssueChatSessionPermissionMode(ctx, db.GetIssueChatSessionPermissionModeParams{
			IssueID:     task.IssueID,
			WorkspaceID: workspaceID,
		})
		if err != nil {
			return "", false
		}
		return mode, true
	}
	if !task.ChatSessionID.Valid {
		return "", false
	}
	session, err := h.Queries.GetChatSession(ctx, task.ChatSessionID)
	if err != nil {
		return "", false
	}
	return session.PermissionMode, true
}

// mirrorCommentToChatSession mirrors an ordinary issue comment into the bound
// conversation transcript. No bound session (or a system comment) is a normal
// no-op (pgx.ErrNoRows), not a failure.
func (h *Handler) mirrorCommentToChatSession(ctx context.Context, q *db.Queries, commentID pgtype.UUID) error {
	if !commentID.Valid {
		return nil
	}
	_, err := q.MirrorCommentToChatSession(ctx, db.MirrorCommentToChatSessionParams{CommentID: commentID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	return err
}
