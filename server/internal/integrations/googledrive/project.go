package googledrive

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
)

const ProjectResourceType = "google_drive_folder"

var (
	ErrNotConnected           = errors.New("connect Google Drive in Workspace Settings to use Drive files")
	ErrProjectRequestConflict = errors.New("this Google Drive project request is already associated with a different project or folder")
	ErrProvisionProjectFolder = errors.New("could not create the project folder in Google Drive. Try again")
)

type ProjectFolderRef struct {
	FolderID     string `json:"folder_id"`
	FolderName   string `json:"folder_name"`
	RootFolderID string `json:"root_folder_id"`
}

type projectFolderRequest struct {
	ProjectFolderRef
	actorID   pgtype.UUID
	projectID pgtype.UUID
}

// WorkspaceClient refreshes credentials on the server. Storage operations use
// the root and references selected by Multica.
func (s *WorkspaceService) WorkspaceClient(ctx context.Context, workspaceID pgtype.UUID) (*Client, string, error) {
	var rootID string
	var sealed []byte
	err := s.db.QueryRow(ctx, `
SELECT COALESCE(root_folder_id, ''), refresh_token FROM workspace_google_drive_connection
WHERE workspace_id = $1
`, workspaceID).Scan(&rootID, &sealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, "", ErrNotConnected
	}
	if err != nil {
		return nil, "", err
	}
	if len(sealed) == 0 {
		if rootID != "" {
			return nil, "", ErrReauthorizationRequired
		}
		return nil, "", ErrNotConnected
	}
	refreshToken, err := s.box.OpenWithAAD(sealed, credentialAAD(workspaceID, "refresh"))
	if err != nil {
		return nil, "", err
	}
	token, err := s.oauth.Refresh(ctx, s.httpClient, string(refreshToken))
	if errors.Is(err, ErrReauthorizationRequired) {
		// Compare with the rejected credential so an old in-flight refresh
		// cannot clear a new grant saved by another administrator.
		_, clearErr := s.db.Exec(ctx, `
UPDATE workspace_google_drive_connection SET refresh_token = NULL
WHERE workspace_id = $1 AND refresh_token = $2
`, workspaceID, sealed)
		if clearErr != nil {
			return nil, "", fmt.Errorf("clear invalid Google Drive credential: %w", clearErr)
		}
		return nil, "", ErrReauthorizationRequired
	}
	if err != nil {
		return nil, "", fmt.Errorf("%w: %w", ErrAuthorization, err)
	}
	return &Client{httpClient: s.httpClient, accessToken: token.AccessToken}, rootID, nil
}

// ReserveExistingProjectFolder keeps an ID per project and root so retries and
// reattachment can reuse the same folder, even after a title or user changes.
func (s *WorkspaceService) ReserveExistingProjectFolder(ctx context.Context, workspaceID, projectID, actorID pgtype.UUID, name string) (*Client, ProjectFolderRef, error) {
	client, rootID, err := s.WorkspaceClient(ctx, workspaceID)
	if err != nil {
		return nil, ProjectFolderRef{}, err
	}
	requestID := pgtype.UUID{Bytes: uuid.NewSHA1(projectID.Bytes, []byte("multica:attach-project-drive:"+rootID)), Valid: true}
	ref := ProjectFolderRef{RootFolderID: rootID}
	err = s.db.QueryRow(ctx, `
SELECT folder_id, folder_name FROM google_drive_project_request
WHERE workspace_id = $1 AND project_id = $2 AND root_folder_id = $3
ORDER BY request_id LIMIT 1
`, workspaceID, projectID, rootID).Scan(&ref.FolderID, &ref.FolderName)
	if !errors.Is(err, pgx.ErrNoRows) {
		return client, ref, err
	}

	id, err := client.ReserveID(ctx)
	if err != nil {
		return nil, ProjectFolderRef{}, fmt.Errorf("%w: %w", ErrProvisionProjectFolder, err)
	}
	err = s.db.QueryRow(ctx, `
WITH active_workspace AS (
	SELECT id FROM workspace WHERE id = $1 AND deletion_pending_at IS NULL FOR KEY SHARE
)
INSERT INTO google_drive_project_request (workspace_id, request_id, actor_id, root_folder_id, folder_id, folder_name, project_id)
SELECT id, $2, $3, $4, $5, $6, $7 FROM active_workspace
ON CONFLICT (workspace_id, request_id) DO UPDATE SET request_id = EXCLUDED.request_id
WHERE google_drive_project_request.project_id = EXCLUDED.project_id
  AND google_drive_project_request.root_folder_id = EXCLUDED.root_folder_id
RETURNING folder_id, folder_name
`, workspaceID, requestID, actorID, rootID, id, name, projectID).Scan(&ref.FolderID, &ref.FolderName)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ProjectFolderRef{}, ErrProjectRequestConflict
	}
	return client, ref, err
}

func (s *WorkspaceService) PrepareProjectFolder(ctx context.Context, workspaceID, requestID, actorID pgtype.UUID, name string) (ProjectFolderRef, error) {
	load := func() (projectFolderRequest, error) {
		var row projectFolderRequest
		err := s.db.QueryRow(ctx, `
SELECT actor_id, root_folder_id, folder_id, folder_name, project_id
FROM google_drive_project_request WHERE workspace_id = $1 AND request_id = $2
`, workspaceID, requestID).Scan(&row.actorID, &row.RootFolderID, &row.FolderID, &row.FolderName, &row.projectID)
		return row, err
	}
	row, err := load()
	missing := errors.Is(err, pgx.ErrNoRows)
	if err != nil && !missing {
		return ProjectFolderRef{}, err
	}
	if !missing && (row.actorID != actorID || row.FolderName != name) {
		return ProjectFolderRef{}, ErrProjectRequestConflict
	}
	if row.projectID.Valid {
		return row.ProjectFolderRef, nil
	}
	client, rootID, err := s.WorkspaceClient(ctx, workspaceID)
	if err != nil {
		return ProjectFolderRef{}, err
	}
	if missing {
		id, err := client.ReserveID(ctx)
		if err != nil {
			return ProjectFolderRef{}, fmt.Errorf("%w: %w", ErrProvisionProjectFolder, err)
		}
		_, err = s.db.Exec(ctx, `
WITH active_workspace AS (
	SELECT id FROM workspace WHERE id = $1 AND deletion_pending_at IS NULL FOR KEY SHARE
)
INSERT INTO google_drive_project_request (workspace_id, request_id, actor_id, root_folder_id, folder_id, folder_name)
SELECT id, $2, $3, $4, $5, $6 FROM active_workspace
ON CONFLICT (workspace_id, request_id) DO NOTHING
`, workspaceID, requestID, actorID, rootID, id, name)
		if err != nil {
			return ProjectFolderRef{}, err
		}
		row, err = load()
		if err != nil {
			return ProjectFolderRef{}, err
		}
	}
	if row.actorID != actorID || row.RootFolderID != rootID || row.FolderName != name {
		return ProjectFolderRef{}, ErrProjectRequestConflict
	}
	if !row.projectID.Valid {
		if _, err := client.CreateFolder(ctx, row.FolderID, row.RootFolderID, row.FolderName); err != nil {
			return ProjectFolderRef{}, fmt.Errorf("%w: %w", ErrProvisionProjectFolder, err)
		}
	}
	return row.ProjectFolderRef, nil
}

// LockProjectRequest serializes retries until the project and resource pointer
// commit together.
func LockProjectRequest(ctx context.Context, tx pgx.Tx, workspaceID, requestID, actorID pgtype.UUID) (pgtype.UUID, error) {
	var projectID pgtype.UUID
	err := tx.QueryRow(ctx, `
SELECT project_id FROM google_drive_project_request
WHERE workspace_id = $1 AND request_id = $2 AND actor_id = $3 FOR UPDATE
`, workspaceID, requestID, actorID).Scan(&projectID)
	return projectID, err
}

func AttachProjectRequest(ctx context.Context, tx pgx.Tx, workspaceID, requestID, projectID pgtype.UUID) error {
	tag, err := tx.Exec(ctx, `
UPDATE google_drive_project_request SET project_id = $3
WHERE workspace_id = $1 AND request_id = $2 AND project_id IS NULL
`, workspaceID, requestID, projectID)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrProjectRequestConflict
	}
	return err
}
