package handler

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// projectArchivedCode is the machine-readable code for writes that try to
// put new work into an archived project. Clients key their "restore it
// first" copy off it.
const projectArchivedCode = "project_archived"

func writeProjectArchived(w http.ResponseWriter) {
	writeErrorCode(w, http.StatusConflict, projectArchivedCode, "project is archived; restore it before adding issues")
}

// Lock the destination inside the save transaction, before any autopilot
// row lock. ArchiveProject takes the project and autopilot in that order.
func lockAutopilotProject(w http.ResponseWriter, r *http.Request, q *db.Queries, projectID, workspaceID pgtype.UUID) bool {
	if !projectID.Valid {
		return true
	}
	archived, err := q.LockAutopilotProject(r.Context(), db.LockAutopilotProjectParams{ID: projectID, WorkspaceID: workspaceID})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusBadRequest, "project_id must reference a project in this workspace")
		return false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to check autopilot project")
		return false
	}
	if archived.Valid {
		writeProjectArchived(w)
		return false
	}
	return true
}

// ArchiveProjectResponse is the archived project plus the autopilots the
// archive paused, so callers can tell the user what stopped.
type ArchiveProjectResponse struct {
	ProjectResponse
	PausedAutopilotIDs []string `json:"paused_autopilot_ids"`
}

// loadArchivableProject runs the gate shared by archive and restore: the
// same visibility and member gate as UpdateProject, so anyone who can edit
// the project can archive or restore it.
func (h *Handler) loadArchivableProject(w http.ResponseWriter, r *http.Request) (db.Project, string, bool) {
	workspaceID := h.resolveWorkspaceID(r)
	idUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "project id")
	if !ok {
		return db.Project{}, "", false
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return db.Project{}, "", false
	}
	project, err := h.Queries.GetProjectInWorkspace(r.Context(), db.GetProjectInWorkspaceParams{
		ID: idUUID, WorkspaceID: wsUUID,
	})
	if err != nil {
		writeError(w, http.StatusNotFound, "project not found")
		return db.Project{}, "", false
	}
	if !h.requireProjectVisible(w, r, workspaceID, project.ID, http.StatusNotFound, "project not found") {
		return db.Project{}, "", false
	}
	if _, ok := requireUserID(w, r); !ok {
		return db.Project{}, "", false
	}
	return project, workspaceID, true
}

func (h *Handler) projectResponseWithCounts(r *http.Request, project db.Project) ProjectResponse {
	ctx := r.Context()
	resp := projectToResponse(project)
	h.fillProjectIssueStats(ctx, &resp, project)
	resp.ResourceCount = h.loadProjectResourceCount(ctx, project.ID)
	h.fillProjectChat(r, &resp, project)
	return resp
}

func (h *Handler) ArchiveProject(w http.ResponseWriter, r *http.Request) {
	project, workspaceID, ok := h.loadArchivableProject(w, r)
	if !ok {
		return
	}
	if project.ArchivedAt.Valid {
		writeError(w, http.StatusConflict, "project is already archived")
		return
	}
	actorType, actorID := h.resolveActor(r, requestUserID(r), workspaceID)
	actorUUID, err := util.ParseUUID(actorID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to resolve actor")
		return
	}

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to archive project")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	archived, err := qtx.ArchiveProject(r.Context(), db.ArchiveProjectParams{
		ID:             project.ID,
		WorkspaceID:    project.WorkspaceID,
		ArchivedByType: pgtype.Text{String: actorType, Valid: true},
		ArchivedByID:   actorUUID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusConflict, "project is already archived")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to archive project")
		return
	}
	paused, err := qtx.PauseAutopilotsByArchivedProject(r.Context(), db.PauseAutopilotsByArchivedProjectParams{
		WorkspaceID: project.WorkspaceID,
		ProjectID:   project.ID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to pause project autopilots")
		return
	}
	var cancelledCheckins []db.AgentTaskQueue
	// Every member's own chat may have a check-in waiting.
	chatIDs, err := service.ProjectChatSessionIDs(r.Context(), qtx, archived)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load project chats")
		return
	}
	for _, chatID := range chatIDs {
		if _, err := qtx.LockChatSessionForDelete(r.Context(), chatID); errors.Is(err, pgx.ErrNoRows) {
			continue
		} else if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to lock project chat")
			return
		}
		sess, err := qtx.GetChatSession(r.Context(), chatID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load project chat")
			return
		}
		if _, err := qtx.GetAgentForClaimUpdate(r.Context(), sess.AgentID); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusInternalServerError, "failed to lock project chat agent")
			return
		}
		cancelled, err := qtx.CancelPendingProjectCheckinTasksForSession(r.Context(), sess.ID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to cancel pending project check-ins")
			return
		}
		for _, t := range cancelled {
			_ = qtx.DeleteHiddenSystemChatInputsForTask(r.Context(), t.ID)
		}
		if err := service.SettleTerminalTaskState(r.Context(), qtx, cancelled...); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to settle cancelled check-ins")
			return
		}
		cancelledCheckins = append(cancelledCheckins, cancelled...)
	}
	// Chat deletion locks the session and agent before deleting the member
	// binding. Take the member rows last here to keep the same lock order.
	if err := qtx.DisableArchivedProjectMemberCheckins(r.Context(), db.DisableArchivedProjectMemberCheckinsParams{
		ProjectID: project.ID, WorkspaceID: project.WorkspaceID,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to disable project member check-ins")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to archive project")
		return
	}
	for _, t := range cancelledCheckins {
		h.TaskService.ReconcileAgentStatus(r.Context(), t.AgentID)
		h.publish(protocol.EventTaskCancelled, workspaceID, "system", "", map[string]any{
			"task_id": uuidToString(t.ID),
		})
	}

	resp := ArchiveProjectResponse{
		ProjectResponse:    h.projectResponseWithCounts(r, archived),
		PausedAutopilotIDs: make([]string, 0, len(paused)),
	}
	h.publish(protocol.EventProjectUpdated, workspaceID, actorType, actorID, map[string]any{"project": h.broadcastProject(r.Context(), resp.ProjectResponse, archived)})
	for _, autopilot := range paused {
		resp.PausedAutopilotIDs = append(resp.PausedAutopilotIDs, uuidToString(autopilot.ID))
		h.publish(protocol.EventAutopilotUpdated, workspaceID, actorType, actorID, map[string]any{
			"autopilot": autopilotToResponse(autopilot, nil),
		})
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) RestoreProject(w http.ResponseWriter, r *http.Request) {
	project, workspaceID, ok := h.loadArchivableProject(w, r)
	if !ok {
		return
	}
	if !project.ArchivedAt.Valid {
		writeError(w, http.StatusConflict, "project is not archived")
		return
	}
	actorType, actorID := h.resolveActor(r, requestUserID(r), workspaceID)

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to restore project")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	// Keep the archive timestamp for the member cleanup. Restore clears it
	// and leaves the project's paused autopilots alone.
	restored, err := qtx.RestoreProject(r.Context(), db.RestoreProjectParams{
		ID:          project.ID,
		WorkspaceID: project.WorkspaceID,
		ArchivedAt:  project.ArchivedAt,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusConflict, "project archive state changed, please retry")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to restore project")
		return
	}
	if err := qtx.DisableArchivedProjectMemberCheckins(r.Context(), db.DisableArchivedProjectMemberCheckinsParams{
		ProjectID:       project.ID,
		WorkspaceID:     project.WorkspaceID,
		ActivityThrough: project.ArchivedAt,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to disable project member check-ins")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to restore project")
		return
	}
	resp := h.projectResponseWithCounts(r, restored)
	h.publish(protocol.EventProjectUpdated, workspaceID, actorType, actorID, map[string]any{"project": h.broadcastProject(r.Context(), resp, restored)})
	writeJSON(w, http.StatusOK, resp)
}
