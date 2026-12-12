package handler

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/integrations/googledrive"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func hasGoogleDriveResource(resources []ProjectResourceData) bool {
	return slices.ContainsFunc(resources, func(resource ProjectResourceData) bool {
		return resource.ResourceType == googledrive.ProjectResourceType
	})
}

func googleDriveTaskSquadID(task db.AgentTaskQueue) pgtype.UUID {
	if task.SquadID.Valid {
		return task.SquadID
	}
	// Explicit member mentions inherit the squad without running as its leader.
	return task.UsageSquadID
}

func (h *Handler) googleDriveDaemonScope(w http.ResponseWriter, r *http.Request) (googledrive.RunScope, db.AgentTaskQueue, bool) {
	task, workspace, ok := h.requireDaemonTaskAccessWithWorkspace(w, r, chi.URLParam(r, "taskId"))
	if !ok {
		return googledrive.RunScope{}, task, false
	}
	workspaceID, ok := parseUUIDOrBadRequest(w, workspace, "workspace ID")
	if !ok {
		return googledrive.RunScope{}, task, false
	}
	if h.GoogleDrive == nil {
		writeError(w, http.StatusServiceUnavailable, "Google Drive is unavailable on this deployment")
		return googledrive.RunScope{}, task, false
	}
	if !task.IssueID.Valid {
		writeError(w, http.StatusNotFound, "Google Drive is available for issue runs")
		return googledrive.RunScope{}, task, false
	}
	ctx := r.Context()
	issue, err := h.Queries.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: task.IssueID, WorkspaceID: workspaceID})
	if err != nil || !issue.ProjectID.Valid {
		if err == nil || errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "issue project not found")
		} else {
			writeGoogleDriveError(w, err)
		}
		return googledrive.RunScope{}, task, false
	}
	project, err := h.Queries.GetProjectInWorkspace(ctx, db.GetProjectInWorkspaceParams{ID: issue.ProjectID, WorkspaceID: workspaceID})
	if err != nil || project.Visibility == projectaccess.VisibilityPrivate {
		if err == nil || errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "shared Google Drive project not found")
		} else {
			writeGoogleDriveError(w, err)
		}
		return googledrive.RunScope{}, task, false
	}
	resources, err := h.Queries.ListProjectResourcesInWorkspace(ctx, db.ListProjectResourcesInWorkspaceParams{
		ProjectID: issue.ProjectID, WorkspaceID: workspaceID,
	})
	if err != nil {
		writeGoogleDriveError(w, err)
		return googledrive.RunScope{}, task, false
	}
	for _, resource := range resources {
		if resource.ResourceType != googledrive.ProjectResourceType {
			continue
		}
		var folder googledrive.ProjectFolderRef
		if err := json.Unmarshal(resource.ResourceRef, &folder); err != nil || folder.FolderID == "" {
			writeError(w, http.StatusConflict, "the project has an invalid Google Drive folder")
			return googledrive.RunScope{}, task, false
		}
		ws, err := h.Queries.GetWorkspace(ctx, workspaceID)
		if err != nil {
			writeGoogleDriveError(w, err)
			return googledrive.RunScope{}, task, false
		}
		return googledrive.RunScope{
			WorkspaceID: workspaceID, IssueID: issue.ID, ProjectID: project.ID, RunID: task.ID,
			IssueKey: service.IssueIdentifier(ws.IssuePrefix, issue.Number), Project: folder,
		}, task, true
	}
	writeError(w, http.StatusNotFound, "the project has no Google Drive folder")
	return googledrive.RunScope{}, task, false
}

func (h *Handler) DownloadGoogleDriveRunInputs(w http.ResponseWriter, r *http.Request) {
	scope, task, ok := h.googleDriveDaemonScope(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	if task.RerunOfTaskID.Valid {
		source := scope
		source.RunID = task.RerunOfTaskID
		publication, err := h.GoogleDrive.Publication(ctx, source)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			writeGoogleDriveError(w, err)
			return
		}
		if err == nil && publication.State == "published" {
			scope.UpstreamID = task.RerunOfTaskID
		}
	}
	squadID := googleDriveTaskSquadID(task)
	if !scope.UpstreamID.Valid && task.TriggerCommentID.Valid && squadID.Valid {
		comment, err := h.Queries.GetCommentInWorkspace(ctx, db.GetCommentInWorkspaceParams{
			ID: task.TriggerCommentID, WorkspaceID: scope.WorkspaceID,
		})
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			writeGoogleDriveError(w, err)
			return
		}
		if err == nil && comment.IssueID == scope.IssueID && comment.SourceTaskID.Valid && comment.SourceTaskID != task.ID {
			producer, err := h.Queries.GetAgentTask(ctx, comment.SourceTaskID)
			if err != nil && !errors.Is(err, pgx.ErrNoRows) {
				writeGoogleDriveError(w, err)
				return
			}
			if err == nil && producer.IssueID == scope.IssueID && googleDriveTaskSquadID(producer) == squadID {
				scope.UpstreamID = producer.ID
			}
		}
	}
	if !scope.UpstreamID.Valid {
		selected, err := h.GoogleDrive.LatestPublishedID(ctx, scope)
		if err != nil {
			writeGoogleDriveError(w, err)
			return
		}
		scope.UpstreamID = selected
	}
	client, files, err := h.GoogleDrive.RunInputs(ctx, scope)
	if err != nil {
		switch {
		case errors.Is(err, googledrive.ErrUpstreamPending):
			writeError(w, http.StatusTooEarly, err.Error())
		case errors.Is(err, googledrive.ErrReauthorizationRequired), errors.Is(err, googledrive.ErrNotConnected):
			writeError(w, http.StatusConflict, err.Error())
		default:
			slog.Warn("Google Drive run input preparation failed", "run_id", uuidToString(task.ID), "error", err)
			writeError(w, http.StatusBadGateway, "could not prepare Google Drive files for this run")
		}
		return
	}
	w.Header().Set("Content-Type", "application/x-tar")
	if err := googledrive.WriteRunInputs(ctx, w, client, files); err != nil {
		slog.Warn("Google Drive run input stream interrupted", "run_id", uuidToString(task.ID), "error", err)
	}
}

func (h *Handler) PublishGoogleDriveRun(w http.ResponseWriter, r *http.Request) {
	scope, task, ok := h.googleDriveDaemonScope(w, r)
	if !ok {
		return
	}
	if task.Status != "running" && task.Status != "completed" {
		writeError(w, http.StatusConflict, "only a running or completed task can publish Google Drive files")
		return
	}
	publication, err := h.GoogleDrive.Publish(r.Context(), scope, http.MaxBytesReader(w, r.Body, protocol.GoogleDriveArchiveLimit))
	if err != nil {
		switch {
		case errors.Is(err, googledrive.ErrInvalidArchive):
			writeError(w, http.StatusBadRequest, googledrive.ErrInvalidArchive.Error())
		case errors.Is(err, googledrive.ErrPublicationPending), errors.Is(err, googledrive.ErrReauthorizationRequired),
			errors.Is(err, googledrive.ErrNotConnected):
			writeError(w, http.StatusConflict, err.Error())
		default:
			slog.Warn("Google Drive run publication failed", "run_id", uuidToString(task.ID), "error", err)
			writeError(w, http.StatusBadGateway, "could not publish this run's Google Drive files")
		}
		return
	}
	writeJSON(w, http.StatusOK, publication)
}

func (h *Handler) ListIssueGoogleDrivePublications(w http.ResponseWriter, r *http.Request) {
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	response := struct {
		Attached     bool                         `json:"attached"`
		Publications []googledrive.RunPublication `json:"publications"`
	}{Publications: []googledrive.RunPublication{}}
	if h.GoogleDrive == nil || !issue.ProjectID.Valid {
		writeJSON(w, http.StatusOK, response)
		return
	}
	ctx := r.Context()
	resources, err := h.Queries.ListProjectResourcesInWorkspace(ctx, db.ListProjectResourcesInWorkspaceParams{
		ProjectID: issue.ProjectID, WorkspaceID: issue.WorkspaceID,
	})
	if err != nil {
		writeGoogleDriveError(w, err)
		return
	}
	for _, resource := range resources {
		if resource.ResourceType == googledrive.ProjectResourceType {
			response.Attached = true
			break
		}
	}
	if response.Attached {
		response.Publications, err = h.GoogleDrive.IssuePublications(ctx, googledrive.RunScope{
			WorkspaceID: issue.WorkspaceID, ProjectID: issue.ProjectID, IssueID: issue.ID,
		})
		if err != nil {
			writeGoogleDriveError(w, err)
			return
		}
	}
	writeJSON(w, http.StatusOK, response)
}

func (h *Handler) RequestGoogleDrivePublicationRetry(w http.ResponseWriter, r *http.Request) {
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	runID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "runId"), "run ID")
	if !ok {
		return
	}
	if h.GoogleDrive == nil || !issue.ProjectID.Valid {
		writeError(w, http.StatusConflict, googledrive.ErrRetryUnavailable.Error())
		return
	}
	err := h.GoogleDrive.RequestPublicationRetry(r.Context(), googledrive.RunScope{
		WorkspaceID: issue.WorkspaceID, ProjectID: issue.ProjectID, IssueID: issue.ID, RunID: runID,
	})
	if errors.Is(err, googledrive.ErrRetryUnavailable) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err != nil {
		writeGoogleDriveError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) NextGoogleDrivePublicationRetry(w http.ResponseWriter, r *http.Request) {
	if h.GoogleDrive == nil {
		writeJSON(w, http.StatusOK, map[string]bool{"available": false})
		return
	}
	runtime, ok := h.requireDaemonRuntimeAccess(w, r, chi.URLParam(r, "runtimeId"))
	if !ok {
		return
	}
	retry, err := h.GoogleDrive.NextPublicationRetry(r.Context(), runtime.WorkspaceID, runtime.ID)
	if err != nil {
		writeGoogleDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, struct {
		Available bool                       `json:"available"`
		Retry     *protocol.GoogleDriveRetry `json:"retry,omitempty"`
	}{true, retry})
}

func (h *Handler) FailGoogleDrivePublication(w http.ResponseWriter, r *http.Request) {
	scope, task, ok := h.googleDriveDaemonScope(w, r)
	if !ok {
		return
	}
	if task.Status != "running" && task.Status != "completed" {
		writeError(w, http.StatusConflict, "only a running or completed task can report publication failure")
		return
	}
	if err := h.GoogleDrive.RecordPublicationFailure(r.Context(), scope); err != nil {
		writeGoogleDriveError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
