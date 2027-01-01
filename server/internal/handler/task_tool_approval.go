package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/agentsapiruntime"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (h *Handler) TaskToolApprovals(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	ws := ctxWorkspaceID(ctx)
	member, ok := h.requireWorkspaceMember(w, r, ws, "task not found")
	if !ok {
		return
	}
	taskID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "taskId"), "task_id")
	if !ok {
		return
	}
	task, err := h.Queries.GetAgentTaskInWorkspace(ctx, db.GetAgentTaskInWorkspaceParams{ID: taskID, WorkspaceID: member.WorkspaceID})
	if err != nil || (!task.ChatSessionID.Valid && !task.IssueID.Valid) {
		writeError(w, 404, "task not found")
		return
	}
	if !h.requireTaskVisible(w, r, ws, task, http.StatusNotFound, "task not found") {
		return
	}
	user := uuidToString(member.UserID)
	if task.ChatSessionID.Valid {
		chat, err := h.Queries.GetChatSessionInWorkspace(ctx, db.GetChatSessionInWorkspaceParams{ID: task.ChatSessionID, WorkspaceID: member.WorkspaceID})
		if err != nil || uuidToString(chat.CreatorID) != user {
			writeError(w, 404, "task not found")
			return
		}
	}
	agent, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: task.AgentID, WorkspaceID: member.WorkspaceID})
	if err != nil || !h.canAccessPrivateAgent(ctx, agent, "member", user, ws) {
		writeError(w, 404, "task not found")
		return
	}
	canDecide := !agent.ArchivedAt.Valid && h.canInvokeAgent(ctx, agent, "member", user, user, ws)
	var input struct {
		CallID   string `json:"call_id"`
		Decision string `json:"decision"`
	}
	query := dbExecutor(h.DB)
	const target = `SELECT c.journal_encrypted,c.revision FROM cloud_agent_connection c
		JOIN member m ON m.workspace_id=c.workspace_id AND m.user_id=c.owner_id AND m.role IN ('owner','admin')
		JOIN agent_runtime rt ON rt.workspace_id=c.workspace_id AND rt.provider=c.provider
		JOIN agent_task_queue t ON t.runtime_id=rt.id
		WHERE c.workspace_id=$1 AND c.provider='agents_api' AND c.enabled
		AND t.id=$2 AND t.status='running' AND t.session_id=$3 AND t.runtime_id=$4`
	sql := target
	if r.Method == http.MethodPost {
		if !canDecide || isMachineCredentialActor(r) {
			writeError(w, 403, "tool approval is not permitted")
			return
		}
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&input) != nil ||
			input.CallID == "" || (input.Decision != "allow" && input.Decision != "deny") {
			writeError(w, 400, "invalid tool approval")
			return
		}
		tx, err := h.TxStarter.Begin(ctx)
		if err != nil {
			writeError(w, 503, "could not check tool approval")
			return
		}
		defer tx.Rollback(context.Background())
		// Serialize simultaneous local clicks. The remote call ID and
		// idempotency key also cover external clients and lost replies.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 83))`, uuidToString(taskID)+":"+input.CallID); err != nil {
			writeError(w, 503, "could not check tool approval")
			return
		}
		query = tx
		sql += " FOR SHARE OF t,c"
	}
	var journal string
	var revision int64
	err = query.QueryRow(ctx, sql, member.WorkspaceID, task.ID, task.SessionID, task.RuntimeID).Scan(&journal, &revision)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 503, "could not load tool approvals")
		return
	}
	if journal != "" {
		journal, err = h.openVCSSecret(journal)
		if err != nil {
			writeError(w, 503, "could not read tool approvals")
			return
		}
	}
	pending, err := agentsapiruntime.PendingToolApprovals(journal, uuidToString(task.RuntimeID), uuidToString(task.ID), task.SessionID.String)
	if err != nil {
		writeError(w, 503, "could not read tool approvals")
		return
	}
	if r.Method == http.MethodGet {
		writeJSON(w, 200, map[string]any{"pending": pending, "can_decide": canDecide})
		return
	}
	if !slices.Contains(pending, input.CallID) {
		writeError(w, 409, "tool approval is no longer pending")
		return
	}
	client, _, err := h.chatSteerClient(ctx, query, member.WorkspaceID, revision)
	if err == nil {
		err = client.ConfirmTool(ctx, task.SessionID.String, input.CallID, input.Decision)
	}
	if errors.Is(err, agentsapiruntime.ErrApprovalClosed) {
		writeError(w, 409, "tool approval is no longer pending")
	} else if err != nil {
		writeError(w, 503, "could not confirm the tool decision")
	} else {
		w.WriteHeader(http.StatusNoContent)
	}
}
