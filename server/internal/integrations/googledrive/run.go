package googledrive

import (
	"archive/tar"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const publicationTimeout = 5 * time.Minute

var (
	ErrInvalidArchive     = errors.New("the Google Drive archive contains an unsupported path or exceeds the transfer limits")
	ErrUpstreamPending    = errors.New("the upstream run has not published its Google Drive files")
	ErrPublicationPending = errors.New("another attempt is publishing this run's Google Drive files")
)

// RunScope is resolved from the authorized task, its current Issue and its
// workspace project resource. It never comes from a transfer request body.
type RunScope struct {
	WorkspaceID pgtype.UUID
	ProjectID   pgtype.UUID
	IssueID     pgtype.UUID
	RunID       pgtype.UUID
	IssueKey    string
	Project     ProjectFolderRef
	UpstreamID  pgtype.UUID
}

type RunPublication struct {
	RunID          pgtype.UUID     `json:"run_id"`
	RunNumber      int64           `json:"run_number,omitempty"`
	IssueFolderID  string          `json:"issue_folder_id"`
	RunFolderID    string          `json:"run_folder_id"`
	State          string          `json:"state"`
	Files          []PublishedFile `json:"files"`
	RetryRequested bool            `json:"retry_requested"`
}

type PublishedFile struct {
	Path     string `json:"path"`
	DriveID  string `json:"drive_id"`
	Size     int64  `json:"size"`
	Checksum string `json:"sha256"`
}

func (s *WorkspaceService) LatestPublishedID(ctx context.Context, scope RunScope) (pgtype.UUID, error) {
	var id pgtype.UUID
	err := s.db.QueryRow(ctx, `
SELECT run_id FROM google_drive_run_publication
WHERE workspace_id = $1 AND project_id = $2 AND issue_id = $3
	AND run_id <> $4 AND state = 'published'
ORDER BY updated_at DESC, run_id DESC LIMIT 1
`, scope.WorkspaceID, scope.ProjectID, scope.IssueID, scope.RunID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		err = nil
	}
	return id, err
}

func (s *WorkspaceService) Publication(ctx context.Context, scope RunScope) (RunPublication, error) {
	result := RunPublication{RunID: scope.RunID}
	var manifest []byte
	err := s.db.QueryRow(ctx, `
SELECT issue_folder_id, run_folder_id, state, manifest, retry_requested_at IS NOT NULL, run_number FROM google_drive_run_publication
WHERE workspace_id = $1 AND project_id = $2 AND issue_id = $3 AND run_id = $4
`, scope.WorkspaceID, scope.ProjectID, scope.IssueID, scope.RunID).Scan(
		&result.IssueFolderID, &result.RunFolderID, &result.State, &manifest, &result.RetryRequested, &result.RunNumber,
	)
	if err != nil {
		return RunPublication{}, err
	}
	return result, json.Unmarshal(manifest, &result.Files)
}

func (s *WorkspaceService) IssuePublications(ctx context.Context, scope RunScope) ([]RunPublication, error) {
	rows, err := s.db.Query(ctx, `
SELECT run_id, issue_folder_id, run_folder_id,
	CASE WHEN state = 'publishing' AND updated_at < now() - interval '6 minutes' THEN 'failed' ELSE state END,
	manifest, retry_requested_at IS NOT NULL, run_number
FROM google_drive_run_publication
WHERE workspace_id = $1 AND project_id = $2 AND issue_id = $3
ORDER BY updated_at DESC, run_id DESC LIMIT 50
`, scope.WorkspaceID, scope.ProjectID, scope.IssueID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]RunPublication, 0)
	for rows.Next() {
		var item RunPublication
		var manifest []byte
		if err := rows.Scan(&item.RunID, &item.IssueFolderID, &item.RunFolderID, &item.State, &manifest, &item.RetryRequested, &item.RunNumber); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(manifest, &item.Files); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

func (s *WorkspaceService) runClient(ctx context.Context, scope RunScope) (*Client, File, error) {
	client, rootID, err := s.WorkspaceClient(ctx, scope.WorkspaceID)
	if err != nil {
		return nil, File{}, err
	}
	if rootID != scope.Project.RootFolderID || scope.Project.FolderID == "" {
		return nil, File{}, ErrFolderAccess
	}
	folder, err := client.WritableFolder(ctx, scope.Project.FolderID)
	if err != nil || !containsParent(folder, rootID) {
		return nil, File{}, ErrFolderAccess
	}
	return client, folder, nil
}

func containsParent(file File, id string) bool {
	for _, parent := range file.Parents {
		if parent == id {
			return true
		}
	}
	return false
}

// Reserve the Drive ID before writing. If the Drive create succeeds but its
// response is lost, the next attempt reuses the ID and verifies its parent.
func (s *WorkspaceService) objectID(ctx context.Context, client *Client, workspaceID pgtype.UUID, kind string, ownerID pgtype.UUID, relativePath, parent string) (string, error) {
	load := func() (string, error) {
		var storedParent, driveID string
		err := s.db.QueryRow(ctx, `
SELECT parent_id, drive_id FROM google_drive_object
WHERE workspace_id = $1 AND scope = $2 AND owner_id = $3 AND relative_path = $4
`, workspaceID, kind, ownerID, relativePath).Scan(&storedParent, &driveID)
		if err == nil && storedParent != parent {
			return "", ErrFolderAccess
		}
		return driveID, err
	}
	id, err := load()
	if !errors.Is(err, pgx.ErrNoRows) {
		return id, err
	}
	id, err = client.ReserveID(ctx)
	if err != nil {
		return "", err
	}
	_, err = s.db.Exec(ctx, `
INSERT INTO google_drive_object (workspace_id, scope, owner_id, relative_path, parent_id, drive_id)
VALUES ($1, $2, $3, $4, $5, $6)
ON CONFLICT (workspace_id, scope, owner_id, relative_path) DO NOTHING
`, workspaceID, kind, ownerID, relativePath, parent, id)
	if err != nil {
		return "", err
	}
	return load()
}

func (s *WorkspaceService) Publish(ctx context.Context, scope RunScope, archive io.Reader) (RunPublication, error) {
	ctx, cancel := context.WithTimeout(ctx, publicationTimeout)
	defer cancel()
	if previous, err := s.Publication(ctx, scope); err == nil && previous.State == "published" {
		return previous, nil
	} else if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return RunPublication{}, err
	}
	attempt := pgtype.UUID{Bytes: uuid.New(), Valid: true}
	var runNumber int64
	err := s.db.QueryRow(ctx, `
INSERT INTO google_drive_run_publication
	(run_id, workspace_id, project_id, issue_id, issue_folder_id, run_folder_id, state, attempt_id)
VALUES ($1, $2, $3, $4, '', '', 'publishing', $5)
ON CONFLICT (run_id) DO UPDATE
SET state = 'publishing', attempt_id = EXCLUDED.attempt_id, updated_at = now(), retry_requested_at = NULL
WHERE google_drive_run_publication.workspace_id = EXCLUDED.workspace_id
	AND google_drive_run_publication.project_id = EXCLUDED.project_id
	AND google_drive_run_publication.issue_id = EXCLUDED.issue_id
	AND (google_drive_run_publication.state = 'failed' OR
		(google_drive_run_publication.state = 'publishing' AND google_drive_run_publication.updated_at < now() - interval '6 minutes'))
RETURNING run_number
`, scope.RunID, scope.WorkspaceID, scope.ProjectID, scope.IssueID, attempt).Scan(&runNumber)
	if errors.Is(err, pgx.ErrNoRows) {
		if previous, err := s.Publication(ctx, scope); err == nil && previous.State == "published" {
			return previous, nil
		}
		return RunPublication{}, ErrPublicationPending
	}
	if err != nil {
		return RunPublication{}, err
	}

	finished := false
	defer func() {
		if !finished {
			finishCtx, stop := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer stop()
			_, _ = s.db.Exec(finishCtx, `
UPDATE google_drive_run_publication SET state = 'failed', updated_at = now()
WHERE run_id = $1 AND attempt_id = $2 AND state = 'publishing'
`, scope.RunID, attempt)
		}
	}()

	client, project, err := s.runClient(ctx, scope)
	if err != nil {
		return RunPublication{}, err
	}
	issueFolderID, err := s.objectID(ctx, client, scope.WorkspaceID, "issue", scope.IssueID, "", project.ID)
	if err != nil {
		return RunPublication{}, err
	}
	if _, err := client.CreateFolder(ctx, issueFolderID, project.ID, scope.IssueKey); err != nil {
		return RunPublication{}, err
	}
	runFolderID, err := s.objectID(ctx, client, scope.WorkspaceID, "run", scope.RunID, "", issueFolderID)
	if err != nil {
		return RunPublication{}, err
	}
	runID := uuid.UUID(scope.RunID.Bytes).String()
	if _, err := client.CreateFolderWithDescription(ctx, runFolderID, issueFolderID, fmt.Sprintf("Run - %d", runNumber), "Multica run ID: "+runID); err != nil {
		return RunPublication{}, err
	}
	if _, err := s.db.Exec(ctx, `
UPDATE google_drive_run_publication SET issue_folder_id = $3, run_folder_id = $4
WHERE run_id = $1 AND attempt_id = $2
`, scope.RunID, attempt, issueFolderID, runFolderID); err != nil {
		return RunPublication{}, err
	}

	files, err := s.uploadArchive(ctx, client, scope, runFolderID, archive)
	if err != nil {
		return RunPublication{}, err
	}
	manifest, err := json.Marshal(files)
	if err != nil {
		return RunPublication{}, err
	}
	tag, err := s.db.Exec(ctx, `
UPDATE google_drive_run_publication SET state = 'published', manifest = $3, updated_at = now()
WHERE run_id = $1 AND attempt_id = $2 AND state = 'publishing'
`, scope.RunID, attempt, manifest)
	if err != nil {
		return RunPublication{}, err
	}
	if tag.RowsAffected() != 1 {
		return RunPublication{}, ErrPublicationPending
	}
	finished = true
	return RunPublication{RunID: scope.RunID, RunNumber: runNumber, IssueFolderID: issueFolderID, RunFolderID: runFolderID, State: "published", Files: files}, nil
}

func (s *WorkspaceService) uploadArchive(ctx context.Context, client *Client, scope RunScope, folder string, archive io.Reader) ([]PublishedFile, error) {
	reader := tar.NewReader(archive)
	files := make([]PublishedFile, 0)
	folders := map[string]string{".": folder}
	seen := make(map[string]bool)
	var total int64
	for {
		header, err := reader.Next()
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidArchive, err)
		}
		if header.Name == protocol.GoogleDriveArchiveEnd {
			if header.Typeflag == tar.TypeReg && header.Size == 0 {
				if _, err := reader.Next(); errors.Is(err, io.EOF) {
					return files, nil
				}
			}
			return nil, ErrInvalidArchive
		}
		checksum := header.PAXRecords[protocol.GoogleDriveSHA256]
		foldedName := strings.ToLower(header.Name)
		if header.Typeflag != tar.TypeReg || !protocol.ValidGoogleDrivePath(header.Name) ||
			seen[foldedName] || header.Size < 0 || header.Size > protocol.GoogleDriveFileLimit ||
			total+header.Size > protocol.GoogleDriveRunLimit || len(files) >= protocol.GoogleDriveFileCount ||
			len(checksum) != 64 {
			return nil, ErrInvalidArchive
		}
		parent, err := s.outputFolder(ctx, client, scope, folders, path.Dir(header.Name))
		if err != nil {
			return nil, err
		}
		fileID, err := s.objectID(ctx, client, scope.WorkspaceID, "output", scope.RunID, header.Name, parent)
		if err != nil {
			return nil, err
		}
		file, err := client.Upload(ctx, fileID, parent, path.Base(header.Name), checksum, header.Size, reader)
		if err != nil {
			return nil, err
		}
		files = append(files, PublishedFile{Path: header.Name, DriveID: file.ID, Size: header.Size, Checksum: checksum})
		seen[foldedName] = true
		total += header.Size
	}
}

func (s *WorkspaceService) outputFolder(ctx context.Context, client *Client, scope RunScope, folders map[string]string, name string) (string, error) {
	if id, ok := folders[name]; ok {
		return id, nil
	}
	parent, err := s.outputFolder(ctx, client, scope, folders, path.Dir(name))
	if err != nil {
		return "", err
	}
	id, err := s.objectID(ctx, client, scope.WorkspaceID, "output_folder", scope.RunID, name, parent)
	if err != nil {
		return "", err
	}
	if _, err := client.CreateFolder(ctx, id, parent, path.Base(name)); err != nil {
		return "", err
	}
	folders[name] = id
	return id, nil
}
