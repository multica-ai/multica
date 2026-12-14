package handler

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/integrations/googledrive"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (h *Handler) attachGoogleDriveProjectFolder(w http.ResponseWriter, r *http.Request, project db.Project, userID string) {
	if isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, humanActorOnlyMessage)
		return
	}
	if project.Visibility != projectaccess.VisibilityWorkspace {
		writeError(w, http.StatusConflict, "choose workspace visibility to use the shared Google Drive folder")
		return
	}
	actorID, ok := parseUUIDOrBadRequest(w, userID, "user ID")
	if !ok {
		return
	}
	if h.GoogleDrive == nil {
		writeError(w, http.StatusServiceUnavailable, "Google Drive is unavailable on this deployment")
		return
	}

	ctx := r.Context()
	client, folder, err := h.GoogleDrive.ReserveExistingProjectFolder(ctx, project.WorkspaceID, project.ID, actorID, project.Title)
	if err != nil {
		writeGoogleDriveError(w, err)
		return
	}
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeGoogleDriveError(w, err)
		return
	}
	defer tx.Rollback(ctx)

	// Serialize two adds and the existing workspace-to-private transition.
	var visibility string
	err = tx.QueryRow(ctx, `
SELECT visibility FROM project WHERE id = $1 AND workspace_id = $2 FOR NO KEY UPDATE
`, project.ID, project.WorkspaceID).Scan(&visibility)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "project not found")
		return
	}
	if err != nil {
		writeGoogleDriveError(w, err)
		return
	}
	if visibility != projectaccess.VisibilityWorkspace {
		writeError(w, http.StatusConflict, "choose workspace visibility to use the shared Google Drive folder")
		return
	}
	queries := h.Queries.WithTx(tx)
	resources, err := queries.ListProjectResourcesInWorkspace(ctx, db.ListProjectResourcesInWorkspaceParams{
		ProjectID: project.ID, WorkspaceID: project.WorkspaceID,
	})
	if err != nil {
		writeGoogleDriveError(w, err)
		return
	}
	for _, resource := range resources {
		if resource.ResourceType == googledrive.ProjectResourceType {
			writeJSON(w, http.StatusOK, projectResourceToResponse(resource))
			return
		}
	}

	// Keep the selected root valid until its resource pointer commits.
	var root string
	err = tx.QueryRow(ctx, `
SELECT root_folder_id FROM workspace_google_drive_connection
WHERE workspace_id = $1 AND root_folder_id IS NOT NULL AND refresh_token IS NOT NULL
FOR SHARE
`, project.WorkspaceID).Scan(&root)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && root != folder.RootFolderID) {
		writeGoogleDriveError(w, googledrive.ErrNotConnected)
		return
	}
	if err != nil {
		writeGoogleDriveError(w, err)
		return
	}
	file, err := client.CreateFolder(ctx, folder.FolderID, folder.RootFolderID, folder.FolderName)
	if err != nil {
		writeGoogleDriveError(w, fmt.Errorf("%w: %w", googledrive.ErrProvisionProjectFolder, err))
		return
	}
	folder.FolderName = file.Name
	ref, err := json.Marshal(folder)
	if err != nil {
		writeGoogleDriveError(w, err)
		return
	}
	resource, err := queries.CreateProjectResource(ctx, db.CreateProjectResourceParams{
		ProjectID:    project.ID,
		WorkspaceID:  project.WorkspaceID,
		ResourceType: googledrive.ProjectResourceType,
		ResourceRef:  ref,
		Position:     int32(len(resources)),
		CreatedBy:    actorID,
	})
	if err != nil {
		writeGoogleDriveError(w, err)
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeGoogleDriveError(w, err)
		return
	}
	h.publishCreatedProjectResource(w, resource, project, userID)
}
