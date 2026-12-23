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
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/collab"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/featureflag"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

var (
	errLeadAgentProjectAccessDenied = errors.New("lead agent owner cannot access private project")
)

func (h *Handler) projectWorkbenchEnabledForRequest(r *http.Request) bool {
	ctx := r.Context()
	if ec := featureflag.EvalContextFrom(ctx); ec.WorkspaceID == "" {
		if wsID := h.resolveWorkspaceID(r); wsID != "" {
			ctx = featureflag.WithEvalContext(ctx, featureflag.EvalContext{
				WorkspaceID: wsID,
				UserID:      r.Header.Get("X-User-ID"),
			})
		}
	}
	return featureflags.MulticaV1Enabled(ctx, h.FeatureFlags)
}

func (h *Handler) requireProjectWorkbenchEnabled(w http.ResponseWriter, r *http.Request) bool {
	if !h.projectWorkbenchEnabledForRequest(r) {
		writeErrorCode(w, http.StatusForbidden, "feature_disabled", "project workbench is not enabled for this workspace")
		return false
	}
	return true
}

func (h *Handler) fillProjectChatOwner(ctx context.Context, resp *ProjectResponse, project db.Project) {
	if !project.ChatSessionID.Valid {
		return
	}
	rows, err := h.Queries.ListChatSessionCreators(ctx, []pgtype.UUID{project.ChatSessionID})
	if err != nil || len(rows) == 0 {
		return
	}
	owner := uuidToString(rows[0].CreatorID)
	if owner != "" {
		resp.ChatSessionOwnerID = &owner
		resp.ChatSessionAgentID = uuidToPtr(rows[0].AgentID)
	}
}

func (h *Handler) fillProjectChatOwners(ctx context.Context, resps []ProjectResponse, projects []db.Project) {
	sessionIDs := make([]pgtype.UUID, 0, len(projects))
	for _, p := range projects {
		if p.ChatSessionID.Valid {
			sessionIDs = append(sessionIDs, p.ChatSessionID)
		}
	}
	if len(sessionIDs) == 0 {
		return
	}
	rows, err := h.Queries.ListChatSessionCreators(ctx, sessionIDs)
	if err != nil {
		return
	}
	ownerBySession := make(map[string]db.ListChatSessionCreatorsRow, len(rows))
	for _, row := range rows {
		if owner := uuidToString(row.CreatorID); owner != "" {
			ownerBySession[uuidToString(row.ID)] = row
		}
	}
	for i := range resps {
		if resps[i].ChatSessionID == nil {
			continue
		}
		if owner, ok := ownerBySession[*resps[i].ChatSessionID]; ok {
			o := uuidToString(owner.CreatorID)
			resps[i].ChatSessionAgentID = uuidToPtr(owner.AgentID)
			resps[i].ChatSessionOwnerID = &o
		}
	}
}

// truncateRunesWithEllipsis clips s to at most maxRunes Unicode code points so
// multi-byte UTF-8 text (e.g. CJK) is never split mid-sequence.
func truncateRunesWithEllipsis(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes]) + "..."
}

// EditProjectDescriptionRequest applies targeted old_string -> new_string edits
// to a project's description (Overview / Brief), preventing full-document
// overwrites when humans and Lead Agents co-edit (MUL-11612).
type EditProjectDescriptionRequest struct {
	Edits                       []collab.TextEdit `json:"edits"`
	ExpectedDescriptionRevision *int64            `json:"expected_description_revision,omitempty"`
}

func writeProjectDescriptionConflict(w http.ResponseWriter, expected, current int64, description string) {
	writeJSON(w, http.StatusConflict, map[string]any{
		"error":                         "project description revision conflict",
		"code":                          "revision_conflict",
		"expected_description_revision": expected,
		"current_description_revision":  current,
		"current_description":           description,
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
}

// Keep the compatibility chat pinned to its original agent. A new lead
// receives only shared project discussions, never a private handoff.
func (h *Handler) bindOrSwapProjectLeadAgentTx(
	ctx context.Context,
	qtx *db.Queries,
	project db.Project,
	agent db.Agent,
	creatorUserID pgtype.UUID,
) (projectWorkbenchBindingResult, error) {
	var out projectWorkbenchBindingResult

	// Private-project scope check: the Lead Agent's owner must be able to see
	// the private project (evaluated against the in-tx member list so a
	// simultaneous visibility/member update is honored).
	if project.Visibility == projectaccess.VisibilityPrivate && agent.OwnerID.Valid {
		hidden, err := projectaccess.ForPrincipals(ctx, qtx, project.WorkspaceID, agent.OwnerID)
		if err != nil {
			return out, fmt.Errorf("check lead agent project access: %w", err)
		}
		if !hidden.CanSeeProject(project.ID) {
			return out, errLeadAgentProjectAccessDenied
		}
	}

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

	// Clearing an assignment may have archived the legacy room. Only
	// restore the same room, never replace its agent or resume its wakeups.
	if !project.LeadAgentID.Valid {
		if _, err := qtx.SetChatSessionArchived(ctx, db.SetChatSessionArchivedParams{ID: project.ChatSessionID, Archived: false}); err != nil {
			return out, err
		}
	}
	updated, err := qtx.SetProjectLeadAgentAndChatSession(ctx, db.SetProjectLeadAgentAndChatSessionParams{
		ID: project.ID, WorkspaceID: project.WorkspaceID, LeadAgentID: agent.ID,
	})
	out.Project = updated
	return out, err
}

// EditProjectDescription applies targeted old_string -> new_string edits to a
// project's Overview/Brief under row lock + optional description revision check.
func (h *Handler) EditProjectDescription(w http.ResponseWriter, r *http.Request) {
	if !h.requireProjectWorkbenchEnabled(w, r) || !h.allowCheckinWrite(w, r) {
		return
	}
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
	h.fillProjectChatOwner(ctx, &resp, updated)
	h.publish(protocol.EventProjectUpdated, workspaceID, actorType, actorID, map[string]any{"project": resp})
	writeJSON(w, http.StatusOK, resp)
}

// A project check-in authorizes advice only. A subsequent confirmation is a
// separate chat turn with its own task token. Inspect the authenticated task,
// never a project ID or an agent-supplied flag in the write payload.
func (h *Handler) allowCheckinWrite(w http.ResponseWriter, r *http.Request) bool {
	if !isTaskTokenRequest(r) {
		return true
	}
	taskID, ok := parseUUIDOrBadRequest(w, r.Header.Get("X-Task-ID"), "task id")
	if !ok {
		return false
	}
	advisory, err := h.Queries.IsProjectCheckinTask(r.Context(), taskID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not verify check-in task")
		return false
	}
	if advisory {
		writeErrorCode(w, http.StatusForbidden, "checkin_advisory_only", "Propose this change in the check-in brief and wait for the user to confirm it.")
		return false
	}
	return true
}

// ProjectCheckin serves the owner's private status and the explicit Run now action.
func (h *Handler) ProjectCheckin(w http.ResponseWriter, r *http.Request) {
	if !h.requireProjectWorkbenchEnabled(w, r) {
		return
	}
	workspaceID := h.resolveWorkspaceID(r)
	ws, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "project id")
	if !ok {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	user, ok := parseUUIDOrBadRequest(w, userID, "user id")
	if !ok {
		return
	}
	_, err := h.Queries.GetProjectInWorkspace(r.Context(), db.GetProjectInWorkspaceParams{ID: id, WorkspaceID: ws})
	if err != nil {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if !h.requireProjectVisible(w, r, workspaceID, id, http.StatusNotFound, "project not found") {
		return
	}
	svc := service.ProjectCheckinService{Tasks: h.TaskService, FeatureFlags: h.FeatureFlags}
	status, err := svc.ProjectCheckin(r.Context(), ws, id, user, r.Header.Get("Accept-Language"), r.Method == http.MethodPost)
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, status)
	case errors.Is(err, service.ErrCheckinForbidden):
		writeErrorCode(w, http.StatusForbidden, "checkin_forbidden", err.Error())
	case errors.Is(err, service.ErrCheckinBusy):
		writeErrorCode(w, http.StatusConflict, "chat_busy", err.Error())
	case errors.Is(err, service.ErrCheckinOffline):
		writeErrorCode(w, http.StatusConflict, "lead_offline", err.Error())
	case errors.Is(err, service.ErrCheckinUnavailable):
		writeErrorCode(w, http.StatusConflict, "checkin_unavailable", err.Error())
	default:
		slog.Error("project check-in failed", "project_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "project check-in failed")
	}
}

// CompactProjectChatResponse is returned by POST /api/projects/{id}/chat/compact.
type CompactProjectChatResponse struct {
	Compacted      bool                 `json:"compacted"`
	AlreadyCompact bool                 `json:"already_compact"`
	SummaryUpdated bool                 `json:"summary_updated"`
	NoticeMessage  *ChatMessageResponse `json:"notice_message,omitempty"`
}

// CompactProjectChat lets the project chat owner manually fold earlier settled
// conversation into the rolling summary and rotate to a fresh underlying model
// session without breaking the visible chat timeline (MUL-11913).
func (h *Handler) CompactProjectChat(w http.ResponseWriter, r *http.Request) {
	if !h.requireProjectWorkbenchEnabled(w, r) {
		return
	}
	workspaceID := h.resolveWorkspaceID(r)
	ws, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "project id")
	if !ok {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	user, ok := parseUUIDOrBadRequest(w, userID, "user id")
	if !ok {
		return
	}
	project, err := h.Queries.GetProjectInWorkspace(r.Context(), db.GetProjectInWorkspaceParams{ID: id, WorkspaceID: ws})
	if err != nil {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if !h.requireProjectVisible(w, r, workspaceID, project.ID, http.StatusNotFound, "project not found") {
		return
	}
	if project.ArchivedAt.Valid || !project.ChatSessionID.Valid {
		writeErrorCode(w, http.StatusConflict, "chat_unavailable", "project chat is not active")
		return
	}
	session, err := h.Queries.GetChatSession(r.Context(), project.ChatSessionID)
	if err != nil || session.WorkspaceID != ws || !session.IsProjectMain || session.Status != "active" {
		writeErrorCode(w, http.StatusConflict, "chat_unavailable", "project chat is not active")
		return
	}
	if session.CreatorID != user {
		writeErrorCode(w, http.StatusForbidden, "chat_forbidden", "only the project chat owner can organize context")
		return
	}

	res, err := h.TaskService.CompactProjectChat(r.Context(), session.ID)
	switch {
	case err == nil:
		resp := CompactProjectChatResponse{
			Compacted:      res.Compacted,
			AlreadyCompact: res.AlreadyCompact,
			SummaryUpdated: res.SummaryUpdated,
		}
		if res.NoticeMessage != nil {
			msgResp := chatMessageToResponse(*res.NoticeMessage, nil)
			resp.NoticeMessage = &msgResp
		}
		writeJSON(w, http.StatusOK, resp)
	case errors.Is(err, service.ErrProjectChatBusy):
		writeErrorCode(w, http.StatusConflict, "chat_busy", err.Error())
	case errors.Is(err, service.ErrProjectChatUnavailable):
		writeErrorCode(w, http.StatusConflict, "chat_unavailable", err.Error())
	case errors.Is(err, service.ErrProjectChatSummaryIncomplete):
		writeErrorCode(w, http.StatusServiceUnavailable, "summary_incomplete", err.Error())
	default:
		slog.Error("project chat compact failed", "project_id", id, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to organize project chat context")
	}
}

// RecordProjectCheckinSilent lets the Lead Agent running a
// project check-in exit silently when nothing needs the user's attention.
func (h *Handler) RecordProjectCheckinSilent(w http.ResponseWriter, r *http.Request) {
	task, ok := h.chatTurnTask(w, r)
	if !ok {
		return
	}
	projectID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "project id")
	if !ok {
		return
	}
	var body struct {
		Note string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	svc := &service.ProjectCheckinService{Tasks: h.TaskService, FeatureFlags: h.FeatureFlags}
	updated, err := svc.RecordSilentCheckin(r.Context(), task, projectID, body.Note)
	if err != nil {
		if errors.Is(err, service.ErrProjectCheckinInput) {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to record silent project check-in")
		return
	}
	resp := projectToResponse(updated)
	resp.CheckinLastNote = textToPtr(updated.CheckinLastNote)
	h.fillProjectChatOwner(r.Context(), &resp, updated)
	writeJSON(w, http.StatusOK, resp)
}

const (
	projectLeadHandoffMessageLimit       = 12
	projectLeadHandoffMaxChars           = 6000
	projectLeadHandoffMsgMaxRunes        = 800
	projectLeadRollingRecentMessageLimit = 6
	projectLeadRollingRecentMaxChars     = 12500
	projectLeadRollingRecentMsgMaxRunes  = 2000
	projectIsolatedCheckinMsgMaxRunes    = 1500
)

// buildProjectLeadHandoffPrefix builds the cold-start continuity context for a
// Project main chat whenever the claiming turn starts a fresh provider session
// (automatic idle rollover, manual context compaction, context-overflow
// recovery, Lead Agent hot-swap, or isolated Project check-in).
//
// When a platform rolling summary exists, it combines:
//  1. the rolling summary (earlier decisions & constraints), and
//  2. the latest settled turns verbatim with generous per-message budget.
//
// Otherwise it falls back cleanly to a compact chronological digest of recent
// visible messages.
func (h *Handler) buildProjectLeadHandoffPrefix(
	ctx context.Context,
	cs db.ChatSession,
	excludeIDs []pgtype.UUID,
) string {
	rollingSummary := strings.TrimSpace(cs.RollingSummary.String)
	hasRollingSummary := cs.RollingSummary.Valid && rollingSummary != ""

	msgLimit := projectLeadHandoffMessageLimit
	perMsgMax := projectLeadHandoffMsgMaxRunes
	recentMaxChars := projectLeadHandoffMaxChars
	if hasRollingSummary {
		msgLimit = projectLeadRollingRecentMessageLimit
		perMsgMax = projectLeadRollingRecentMsgMaxRunes
		recentMaxChars = projectLeadRollingRecentMaxChars
	}

	rows, err := h.Queries.ListRecentChatMessagesForHandoff(ctx, db.ListRecentChatMessagesForHandoffParams{
		ChatSessionID: cs.ID,
		Limit:         int32(msgLimit + len(excludeIDs) + 6),
	})
	if err != nil {
		rows = nil
	}
	excluded := make(map[string]struct{}, len(excludeIDs))
	for _, id := range excludeIDs {
		if id.Valid {
			excluded[uuidToString(id)] = struct{}{}
		}
	}
	filtered := make([]db.ListRecentChatMessagesForHandoffRow, 0, msgLimit)
	for _, row := range rows {
		if _, skip := excluded[uuidToString(row.ID)]; skip {
			continue
		}
		trimmed := strings.TrimSpace(row.Content)
		if trimmed == "" {
			continue
		}
		if row.MessageKind == protocol.ChatMessageKindProjectNotice && trimmed == protocol.ChatContextCompactedNoticeText {
			continue
		}
		filtered = append(filtered, row)
		if len(filtered) >= msgLimit {
			break
		}
	}
	if !hasRollingSummary && len(filtered) == 0 {
		return ""
	}

	// Build candidate lines newest-first so character budgets always preserve
	// the latest turns (the immediate follow-up context) rather than keeping
	// older turns and dropping the most recent ones (MUL-11913 review #1).
	selectedLines := make([]string, 0, len(filtered))
	totalRunes := 0
	for _, row := range filtered {
		label := "User"
		if row.MessageKind == protocol.ChatMessageKindProjectNotice {
			label = "System"
		} else if row.Role == "assistant" {
			label = "Lead Agent"
			if !hasRollingSummary {
				label = "Previous Lead"
			}
		}
		snippet := truncateRunesWithEllipsis(strings.TrimSpace(row.Content), perMsgMax)
		line := fmt.Sprintf("- %s: %s\n", label, snippet)
		lineRunes := utf8.RuneCountInString(line)
		if len(selectedLines) > 0 && totalRunes+lineRunes > recentMaxChars {
			break
		}
		selectedLines = append(selectedLines, line)
		totalRunes += lineRunes
	}
	// Reverse selected lines to chronological order.
	for i, j := 0, len(selectedLines)-1; i < j; i, j = i+1, j-1 {
		selectedLines[i], selectedLines[j] = selectedLines[j], selectedLines[i]
	}

	var b strings.Builder
	if hasRollingSummary {
		b.WriteString("[Project Conversation Rolling Summary — earlier decisions and context]\n")
		b.WriteString(rollingSummary)
		b.WriteString("\n[Note: Full earlier messages remain stored in this session. If you need an exact detail omitted from this summary, search them with `multica chat search \"<keywords>\"` and inspect surrounding turns with `multica chat history --around <message_id>`.]\n[End Rolling Summary]")
		if len(selectedLines) > 0 {
			b.WriteString("\n\n")
		}
	}
	if len(selectedLines) > 0 {
		if hasRollingSummary {
			b.WriteString("[Recent Conversation — latest turns verbatim]\n")
		} else {
			b.WriteString("[Project Lead Handoff Context — recent conversation in this Project before you took over]\n")
		}
		for _, line := range selectedLines {
			b.WriteString(line)
		}
		if hasRollingSummary {
			b.WriteString("[End Recent Conversation]")
		} else {
			b.WriteString("[End Handoff Context]")
		}
	}
	return b.String()
}

// buildProjectIsolatedCheckinPrefix returns a concise digest of any visible
// check-in briefs posted by isolated check-in runs since the Lead Agent's last
// main-session turn, so resuming the warm provider session never misses an
// actionable brief the user saw and may now be replying to (MUL-11913).
func (h *Handler) buildProjectIsolatedCheckinPrefix(
	ctx context.Context,
	chatSessionID pgtype.UUID,
	agentID pgtype.UUID,
) string {
	rows, err := h.Queries.ListIsolatedCheckinMessagesSinceLastMainTask(ctx, db.ListIsolatedCheckinMessagesSinceLastMainTaskParams{
		ChatSessionID: chatSessionID,
		AgentID:       agentID,
	})
	if err != nil || len(rows) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("[Recent Project Check-in Updates — posted to the user since your last turn]\n")
	wrote := false
	for _, row := range rows {
		trimmed := strings.TrimSpace(row.Content)
		if trimmed == "" {
			continue
		}
		fmt.Fprintf(&b, "- Lead (Check-in): %s\n", truncateRunesWithEllipsis(trimmed, projectIsolatedCheckinMsgMaxRunes))
		wrote = true
	}
	if !wrote {
		return ""
	}
	b.WriteString("[End Check-in Updates]")
	return b.String()
}

type projectKickoffTaskContext struct {
	ProjectKickoff bool   `json:"project_kickoff"`
	ProjectID      string `json:"project_id"`
}

// tryEnqueueProjectLeadKickoff best-effort enqueues a single, hidden,
// context-aware opening turn for a Project's newly bound Lead Agent (MUL-11612).
// Runs in its own short transaction after project commit so kickoff eligibility
// or transient errors can never fail or roll back project creation.
func (h *Handler) tryEnqueueProjectLeadKickoff(
	ctx context.Context,
	project db.Project,
	leadAgent db.Agent,
	session db.ChatSession,
	createdResources []db.ProjectResource,
) {
	if h.TaskService == nil || !leadAgent.RuntimeID.Valid || project.ArchivedAt.Valid {
		return
	}
	wsCtx := featureflag.WithEvalContext(ctx, featureflag.EvalContext{
		WorkspaceID: uuidToString(project.WorkspaceID),
	})
	if !featureflags.MulticaV1Enabled(wsCtx, h.FeatureFlags) {
		return
	}
	// Verify Lead Agent invocation permission AND private-project scope for
	// both the session creator and the Lead Agent's owner BEFORE reading any
	// private resources or issues into the opening prompt.
	allowed, err := h.TaskService.MemberMayInvokeAgent(ctx, leadAgent.ID, session.CreatorID)
	if err != nil || !allowed {
		return
	}
	if project.Visibility == projectaccess.VisibilityPrivate {
		principals := []pgtype.UUID{session.CreatorID}
		if leadAgent.OwnerID.Valid {
			principals = append(principals, leadAgent.OwnerID)
		}
		hidden, herr := projectaccess.ForPrincipals(ctx, h.Queries, project.WorkspaceID, principals...)
		if herr != nil || !hidden.CanSeeProject(project.ID) {
			return
		}
	}
	// Online-only gate: if the Lead Agent's runtime is offline, silently skip
	// kickoff so the workbench stays clean and no stale greeting fires hours later.
	rt, err := h.Queries.GetAgentRuntime(ctx, leadAgent.RuntimeID)
	if err != nil || rt.Status != "online" {
		return
	}

	prompt := buildProjectLeadKickoffPrompt(project, createdResources, nil, "", false)
	ctxJSON, _ := json.Marshal(projectKickoffTaskContext{
		ProjectKickoff: true,
		ProjectID:      uuidToString(project.ID),
	})

	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		slog.Warn("project lead kickoff: failed to begin tx", "project_id", uuidToString(project.ID), "error", err)
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)

	// The opening is a new public topic with an isolated execution session.
	current, err := qtx.LockProjectForCheckin(ctx, project.ID)
	if err != nil || current.ArchivedAt.Valid || current.LeadAgentID != leadAgent.ID {
		return
	}
	room, err := service.NewProjectTopic(ctx, qtx, current, session.CreatorID)
	if err != nil {
		slog.Warn("project opening topic failed", "error", err)
		return
	}

	task, err := h.TaskService.EnqueueAutomatedChatTurnTx(ctx, qtx, service.AutomatedChatTurnParams{
		ChatSessionID: room.ID, ForceFreshSession: true,
		RequesterID: session.CreatorID,
		Content:     prompt,
		MessageKind: protocol.ChatMessageKindProjectKickoff,
		TaskContext: ctxJSON,
		// Match direct chat priority. A message sent before claim must stay
		// behind the opening turn just as it does after claim.
		Priority: 2,
	})
	if err != nil {
		slog.Warn("project lead kickoff skipped", "project_id", uuidToString(project.ID), "error", err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		slog.Warn("project lead kickoff commit failed", "project_id", uuidToString(project.ID), "error", err)
		return
	}
	h.TaskService.FinalizeAutomatedChatTurnEnqueue(ctx, task)
}

func formatProjectResourceSummary(res db.ProjectResource) string {
	var ref map[string]any
	_ = json.Unmarshal(res.ResourceRef, &ref)
	label := strings.TrimSpace(res.Label.String)
	switch res.ResourceType {
	case "github_repo":
		url, _ := ref["url"].(string)
		branch, _ := ref["ref"].(string)
		if label != "" && url != "" {
			if branch != "" {
				return fmt.Sprintf("GitHub repo: %s (%s, ref: %s)", label, url, branch)
			}
			return fmt.Sprintf("GitHub repo: %s (%s)", label, url)
		}
		if url != "" {
			if branch != "" {
				return fmt.Sprintf("GitHub repo: %s (ref: %s)", url, branch)
			}
			return fmt.Sprintf("GitHub repo: %s", url)
		}
	case "local_directory":
		localPath, _ := ref["path"].(string)
		if label != "" && localPath != "" {
			return fmt.Sprintf("Local directory: %s (%s)", label, localPath)
		}
		if localPath != "" {
			return fmt.Sprintf("Local directory: %s", localPath)
		}
	}
	if label != "" {
		return fmt.Sprintf("%s: %s", res.ResourceType, label)
	}
	return res.ResourceType
}

// buildProjectLeadKickoffPrompt constructs a context-aware opening instruction
// covering all three scenarios:
//   - Legacy project first-time adoption with existing issues (status brief)
//   - New project with initial description and/or attached resources
//   - Title-only new project (ultra-concise warm icebreaker, Option A1)
func buildProjectLeadKickoffPrompt(
	project db.Project,
	resources []db.ProjectResource,
	existingIssues []db.ListIssuesRow,
	issuePrefix string,
	isLegacyAdoption bool,
) string {
	desc := strings.TrimSpace(project.Description.String)
	hasDesc := desc != ""
	hasResources := len(resources) > 0
	hasIssues := len(existingIssues) > 0

	var b strings.Builder
	fmt.Fprintf(&b, "[Project Lead Kickoff — %q]\n", project.Title)
	b.WriteString("You have just been assigned as the Lead Agent for this Project. Speak first to welcome the user proactively.\n\n")

	b.WriteString("Project Snapshot:\n")
	fmt.Fprintf(&b, "- Title: %s\n", project.Title)
	if hasDesc {
		clipped := truncateRunesWithEllipsis(desc, 2000)
		fmt.Fprintf(&b, "- Initial Overview / Context:\n%s\n", clipped)
	} else {
		b.WriteString("- Initial Overview / Context: (none provided yet)\n")
	}
	if hasResources {
		b.WriteString("- Attached Resources:\n")
		for _, res := range resources {
			fmt.Fprintf(&b, "  - %s\n", formatProjectResourceSummary(res))
		}
	}
	if hasIssues {
		fmt.Fprintf(&b, "- Existing Issues (%d shown):\n", len(existingIssues))
		for _, iss := range existingIssues {
			ident := fmt.Sprintf("#%d", iss.Number)
			if issuePrefix != "" {
				ident = fmt.Sprintf("%s-%d", issuePrefix, iss.Number)
			}
			fmt.Fprintf(&b, "  - [%s](mention://issue/%s) %s [%s]\n",
				ident, uuidToString(iss.ID), iss.Title, iss.Status)
		}
	}

	b.WriteString("\nOpening Discipline (strictly follow):\n")
	b.WriteString("1. Respond in the same language as the project title/context (e.g. Chinese if the project uses Chinese, otherwise English).\n")
	b.WriteString("2. READ-ONLY opening turn: do NOT create, update, or dispatch any issues, and do NOT modify the Project Overview yet. Wait for the user to confirm before taking write actions.\n")
	b.WriteString("3. Stay fast and lightweight: do NOT run deep repository scans or heavy shell commands during this opening greeting.\n")

	switch {
	case isLegacyAdoption && hasIssues:
		b.WriteString("4. Scenario (Existing Project Handover): Deliver a crisp status brief summarizing the current issues (in-progress, pending, or blocked — linking key issues via `[ID](mention://issue/<id>)`) and propose 2-3 prioritized next steps. Keep it scannable and concise.\n")
	case hasDesc || hasResources:
		b.WriteString("4. Scenario (New Project With Context): (a) Briefly reflect your understanding of the goal in 1-2 sentences; (b) propose 2-3 concrete next-step options (e.g. refining the Overview, breaking down the first batch of issues, or inspecting the attached repository); (c) ask at most 1 sharp clarifying question if a key prerequisite is unclear. Keep it crisp and natural — no boilerplate.\n")
	default:
		b.WriteString("4. Scenario (Title-Only New Project): Keep it ultra-concise (2-3 sentences max). Do NOT invent requirements or deliver generic capability lists. Anchor briefly on the project title and ask 1 focused opening question (e.g. the main outcome they want to achieve, or whether there is a repo/context to attach).\n")
	}
	return b.String()
}
