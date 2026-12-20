package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/collab"
	"github.com/multica-ai/multica/server/internal/logger"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// EditProjectDescriptionRequest applies targeted old_string -> new_string edits
// to a project's description (Overview / Brief), preventing full-document
// overwrites when humans and Lead Agents co-edit (MUL-11612).
type EditProjectDescriptionRequest struct {
	Edits                       []collab.TextEdit `json:"edits"`
	ExpectedDescriptionRevision *int64            `json:"expected_description_revision,omitempty"`
}

func writeProjectDescriptionConflict(w http.ResponseWriter, expected, current int64, description string) {
	writeJSON(w, http.StatusConflict, map[string]any{
		"error":                        "project description revision conflict",
		"code":                         "revision_conflict",
		"expected_description_revision": expected,
		"current_description_revision": current,
		"current_description":          description,
	})
}

// validateProjectLeadAgent verifies that rawAgentID identifies a non-archived
// agent in the workspace that the caller is permitted to invoke.
func (h *Handler) validateProjectLeadAgent(
	w http.ResponseWriter,
	r *http.Request,
	wsUUID pgtype.UUID,
	workspaceID, userID, rawAgentID string,
) (db.Agent, bool) {
	agentUUID, ok := parseUUIDOrBadRequest(w, strings.TrimSpace(rawAgentID), "lead_agent_id")
	if !ok {
		return db.Agent{}, false
	}
	agent, err := h.Queries.GetAgentInWorkspace(r.Context(), db.GetAgentInWorkspaceParams{
		ID:          agentUUID,
		WorkspaceID: wsUUID,
	})
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "lead agent not found")
		} else {
			writeError(w, http.StatusInternalServerError, "failed to load lead agent")
		}
		return db.Agent{}, false
	}
	if agent.ArchivedAt.Valid {
		writeError(w, http.StatusBadRequest, "lead agent is archived")
		return db.Agent{}, false
	}
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	if !h.canInvokeAgent(r.Context(), agent, actorType, actorID, h.invokeOriginatorFromRequest(r, actorType, actorID), workspaceID) {
		writeError(w, http.StatusForbidden, "you do not have access to this agent")
		return db.Agent{}, false
	}
	return agent, true
}

type projectWorkbenchBindingResult struct {
	Project        db.Project
	Session        *db.ChatSession
	SessionCreated bool
	SessionUpdated bool
	NoticeMessage  *db.ChatMessage
}

// bindOrSwapProjectLeadAgentTx attaches or hot-swaps a Project's Lead Agent
// inside the caller's transaction while isolating CLI resume pointers per
// (chat_session_id, agent_id) so the new Lead never resumes the previous Lead's
// provider session.
func (h *Handler) bindOrSwapProjectLeadAgentTx(
	ctx context.Context,
	qtx *db.Queries,
	project db.Project,
	agent db.Agent,
	creatorUserID pgtype.UUID,
) (projectWorkbenchBindingResult, error) {
	var out projectWorkbenchBindingResult

	if !project.ChatSessionID.Valid {
		if _, err := qtx.LockWorkspaceForChatSessionCreate(ctx, project.WorkspaceID); err != nil {
			return out, fmt.Errorf("lock workspace for project chat: %w", err)
		}
		session, err := qtx.CreateProjectMainChatSession(ctx, db.CreateProjectMainChatSessionParams{
			WorkspaceID: project.WorkspaceID,
			AgentID:     agent.ID,
			CreatorID:   creatorUserID,
			Title:       project.Title,
			ProjectID:   project.ID,
		})
		if err != nil {
			return out, fmt.Errorf("create project main chat session: %w", err)
		}
		updated, err := qtx.SetProjectLeadAgentAndChatSession(ctx, db.SetProjectLeadAgentAndChatSessionParams{
			ID:            project.ID,
			WorkspaceID:   project.WorkspaceID,
			LeadAgentID:   agent.ID,
			ChatSessionID: session.ID,
		})
		if err != nil {
			return out, fmt.Errorf("bind project lead agent: %w", err)
		}
		out.Project = updated
		out.Session = &session
		out.SessionCreated = true
		return out, nil
	}

	if _, err := qtx.LockChatSessionForRuntimeBind(ctx, project.ChatSessionID); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// Prior session was deleted; create a fresh main chat session cleanly.
			project.ChatSessionID = pgtype.UUID{Valid: false}
			return h.bindOrSwapProjectLeadAgentTx(ctx, qtx, project, agent, creatorUserID)
		}
		return out, fmt.Errorf("lock project chat session: %w", err)
	}
	session, err := qtx.GetChatSession(ctx, project.ChatSessionID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			project.ChatSessionID = pgtype.UUID{Valid: false}
			return h.bindOrSwapProjectLeadAgentTx(ctx, qtx, project, agent, creatorUserID)
		}
		return out, fmt.Errorf("load project chat session: %w", err)
	}

	if session.AgentID != agent.ID {
		// Persist the outgoing agent's resume pointer before clearing/restoring
		// for the incoming agent.
		if err := qtx.UpsertChatSessionAgentState(ctx, db.UpsertChatSessionAgentStateParams{
			ChatSessionID: session.ID,
			AgentID:       session.AgentID,
			RuntimeID:     session.RuntimeID,
			SessionID:     session.SessionID,
			WorkDir:       session.WorkDir,
		}); err != nil {
			return out, fmt.Errorf("save outgoing agent session state: %w", err)
		}

		nextRuntimeID := agent.RuntimeID
		var nextSessionID pgtype.Text
		var nextWorkDir pgtype.Text
		if prior, err := qtx.GetChatSessionAgentState(ctx, db.GetChatSessionAgentStateParams{
			ChatSessionID: session.ID,
			AgentID:       agent.ID,
		}); err == nil {
			if prior.RuntimeID.Valid {
				nextRuntimeID = prior.RuntimeID
			}
			nextSessionID = prior.SessionID
			nextWorkDir = prior.WorkDir
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return out, fmt.Errorf("load incoming agent session state: %w", err)
		}

		updatedSession, err := qtx.UpdateChatSessionAgent(ctx, db.UpdateChatSessionAgentParams{
			ID:        session.ID,
			AgentID:   agent.ID,
			RuntimeID: nextRuntimeID,
			SessionID: nextSessionID,
			WorkDir:   nextWorkDir,
		})
		if err != nil {
			return out, fmt.Errorf("update project chat session agent: %w", err)
		}
		session = updatedSession
		out.SessionUpdated = true

		noticeText := fmt.Sprintf("Switched Lead Agent to %s. Chat history and Overview remain intact.", agent.Name)
		notice, err := qtx.CreateChatMessage(ctx, db.CreateChatMessageParams{
			ChatSessionID: session.ID,
			Role:          "assistant",
			Content:       noticeText,
			MessageKind:   pgtype.Text{String: protocol.ChatMessageKindProjectNotice, Valid: true},
		})
		if err != nil {
			return out, fmt.Errorf("insert lead swap notice: %w", err)
		}
		out.NoticeMessage = &notice
	}

	updated, err := qtx.SetProjectLeadAgentAndChatSession(ctx, db.SetProjectLeadAgentAndChatSessionParams{
		ID:            project.ID,
		WorkspaceID:   project.WorkspaceID,
		LeadAgentID:   agent.ID,
		ChatSessionID: session.ID,
	})
	if err != nil {
		return out, fmt.Errorf("update project lead agent: %w", err)
	}
	out.Project = updated
	out.Session = &session
	return out, nil
}

func (h *Handler) publishProjectWorkbenchBindingEvents(workspaceID, userID string, res projectWorkbenchBindingResult) {
	if res.Session == nil {
		return
	}
	sessResp := chatSessionToResponse(*res.Session)
	ownerID := uuidToString(res.Session.CreatorID)
	if ownerID == "" {
		ownerID = userID
	}
	if res.SessionCreated {
		h.publishChat(protocol.EventChatSessionCreated, workspaceID, "member", ownerID, sessResp.ID, map[string]any{
			"session": sessResp,
		})
	} else if res.SessionUpdated {
		h.publishChat(protocol.EventChatSessionUpdated, workspaceID, "member", ownerID, sessResp.ID, map[string]any{
			"session": sessResp,
		})
	}
	if res.NoticeMessage != nil {
		msgResp := chatMessageToResponse(*res.NoticeMessage, nil)
		h.publishChat(protocol.EventChatMessage, workspaceID, "agent", ownerID, sessResp.ID, map[string]any{
			"chat_session_id": sessResp.ID,
			"message":         msgResp,
		})
	}
}

// EditProjectDescription applies targeted old_string -> new_string edits to a
// project's Overview/Brief under row lock + optional description revision check.
func (h *Handler) EditProjectDescription(w http.ResponseWriter, r *http.Request) {
	id := chi.URLParam(r, "id")
	workspaceID := h.resolveWorkspaceID(r)
	idUUID, ok := parseUUIDOrBadRequest(w, id, "project id")
	if !ok {
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	project, err := h.Queries.GetProjectInWorkspace(r.Context(), db.GetProjectInWorkspaceParams{
		ID: idUUID, WorkspaceID: wsUUID,
	})
	if err != nil {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if !h.requireProjectVisible(w, r, workspaceID, project.ID, http.StatusNotFound, "project not found") {
		return
	}

	var req EditProjectDescriptionRequest
	r.Body = http.MaxBytesReader(w, r.Body, docBodyMaxBytes)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(req.Edits) == 0 || len(req.Edits) > docEditsMax {
		writeError(w, http.StatusBadRequest, "edits must contain between 1 and 100 edits")
		return
	}
	for i := range req.Edits {
		req.Edits[i].OldText = sanitizeNullBytes(req.Edits[i].OldText)
		req.Edits[i].NewText = sanitizeNullBytes(req.Edits[i].NewText)
		if !utf8.ValidString(req.Edits[i].OldText) || !utf8.ValidString(req.Edits[i].NewText) {
			writeError(w, http.StatusBadRequest, "edits must be valid UTF-8")
			return
		}
	}
	if req.ExpectedDescriptionRevision != nil && *req.ExpectedDescriptionRevision < 0 {
		writeError(w, http.StatusBadRequest, "expected_description_revision must be non-negative")
		return
	}

	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)

	current, err := qtx.LockProjectForDescriptionUpdate(ctx, db.LockProjectForDescriptionUpdateParams{
		ID:          project.ID,
		WorkspaceID: project.WorkspaceID,
	})
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "project not found")
		} else {
			writeError(w, http.StatusInternalServerError, "failed to lock project")
		}
		return
	}
	if req.ExpectedDescriptionRevision != nil && current.DescriptionRevision != *req.ExpectedDescriptionRevision {
		writeProjectDescriptionConflict(w, *req.ExpectedDescriptionRevision, current.DescriptionRevision, current.Description.String)
		return
	}

	content, failure, err := applyIssueDescriptionEdits(current.Description.String, req.Edits)
	if failure != nil {
		writeIssueDescriptionEditFailed(w, failure, current.DescriptionRevision, current.Description.String)
		return
	}
	if err != nil {
		slog.Error("project description edit failed", append(logger.RequestAttrs(r), "project_id", id, "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to edit project description")
		return
	}
	if len(content) > docBodyMaxBytes {
		writeError(w, http.StatusBadRequest, "project description exceeds maximum size")
		return
	}

	updated, err := qtx.UpdateProjectDescription(ctx, db.UpdateProjectDescriptionParams{
		ID:          current.ID,
		WorkspaceID: current.WorkspaceID,
		Description: pgtype.Text{String: content, Valid: content != ""},
	})
	if err != nil {
		h.writeProjectWriteError(w, r, err, "update")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit project description edit")
		return
	}

	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	resp := projectToResponse(updated)
	h.fillProjectIssueStats(ctx, &resp, updated)
	resp.ResourceCount = h.loadProjectResourceCount(ctx, updated.ID)
	h.publish(protocol.EventProjectUpdated, workspaceID, actorType, actorID, map[string]any{"project": resp})
	writeJSON(w, http.StatusOK, resp)
}

const (
	projectLeadHandoffMessageLimit = 12
	projectLeadHandoffMaxChars     = 6000
)

// buildProjectLeadHandoffPrefix builds a compact chronological digest of recent
// visible messages in a Project main chat when the active Lead Agent has no
// provider session to resume (e.g. immediately after hot-swapping Lead Agents).
func (h *Handler) buildProjectLeadHandoffPrefix(
	ctx context.Context,
	chatSessionID pgtype.UUID,
	excludeIDs []pgtype.UUID,
) string {
	rows, err := h.Queries.ListRecentChatMessagesForHandoff(ctx, db.ListRecentChatMessagesForHandoffParams{
		ChatSessionID: chatSessionID,
		Limit:         projectLeadHandoffMessageLimit + int32(len(excludeIDs)),
	})
	if err != nil || len(rows) == 0 {
		return ""
	}
	excluded := make(map[string]struct{}, len(excludeIDs))
	for _, id := range excludeIDs {
		if id.Valid {
			excluded[uuidToString(id)] = struct{}{}
		}
	}
	filtered := make([]db.ListRecentChatMessagesForHandoffRow, 0, len(rows))
	for _, row := range rows {
		if _, skip := excluded[uuidToString(row.ID)]; skip {
			continue
		}
		if strings.TrimSpace(row.Content) == "" {
			continue
		}
		filtered = append(filtered, row)
		if len(filtered) >= projectLeadHandoffMessageLimit {
			break
		}
	}
	if len(filtered) == 0 {
		return ""
	}
	// Rows came newest-first; reverse to chronological order.
	for i, j := 0, len(filtered)-1; i < j; i, j = i+1, j-1 {
		filtered[i], filtered[j] = filtered[j], filtered[i]
	}

	var b strings.Builder
	b.WriteString("[Project Lead Handoff Context — recent conversation in this Project before you took over]\n")
	for _, row := range filtered {
		label := "User"
		if row.MessageKind == protocol.ChatMessageKindProjectNotice {
			label = "System"
		} else if row.Role == "assistant" {
			label = "Previous Lead"
		}
		snippet := strings.TrimSpace(row.Content)
		if len(snippet) > 800 {
			snippet = snippet[:800] + "..."
		}
		line := fmt.Sprintf("- %s: %s\n", label, snippet)
		if b.Len()+len(line) > projectLeadHandoffMaxChars {
			break
		}
		b.WriteString(line)
	}
	b.WriteString("[End Handoff Context]")
	return b.String()
}
