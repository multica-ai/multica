package googledrive

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

var ErrRetryUnavailable = errors.New("there is no failed publication with local output available to retry")

func (s *WorkspaceService) RequestPublicationRetry(ctx context.Context, scope RunScope) error {
	tag, err := s.db.Exec(ctx, `
UPDATE google_drive_run_publication AS publication
SET state = 'failed', retry_requested_at = COALESCE(retry_requested_at, now())
FROM agent_task_queue AS task
WHERE publication.workspace_id = $1 AND publication.project_id = $2 AND publication.issue_id = $3
	AND publication.run_id = $4
	AND (publication.state = 'failed' OR
		(publication.state = 'publishing' AND publication.updated_at < now() - interval '6 minutes'))
	AND task.id = publication.run_id AND task.status = 'completed' AND task.issue_id = publication.issue_id
	AND task.runtime_id IS NOT NULL AND COALESCE(task.work_dir, '') <> ''
`, scope.WorkspaceID, scope.ProjectID, scope.IssueID, scope.RunID)
	if err == nil && tag.RowsAffected() != 1 {
		return ErrRetryUnavailable
	}
	return err
}

func (s *WorkspaceService) NextPublicationRetry(ctx context.Context, workspaceID, runtimeID pgtype.UUID) (*protocol.GoogleDriveRetry, error) {
	var retry protocol.GoogleDriveRetry
	var taskID pgtype.UUID
	err := s.db.QueryRow(ctx, `
SELECT task.id, task.work_dir
FROM google_drive_run_publication AS publication
JOIN agent_task_queue AS task ON task.id = publication.run_id AND task.issue_id = publication.issue_id
WHERE publication.workspace_id = $1 AND task.runtime_id = $2 AND task.status = 'completed'
	AND publication.state = 'failed' AND publication.retry_requested_at IS NOT NULL
	AND COALESCE(task.work_dir, '') <> ''
ORDER BY publication.retry_requested_at, publication.run_id LIMIT 1
`, workspaceID, runtimeID).Scan(&taskID, &retry.WorkDir)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	retry.RunID = uuid.UUID(taskID.Bytes).String()
	return &retry, nil
}

// A local failure can happen before the daemon reaches the upload endpoint,
// for example when the workdir has already been cleaned up.
func (s *WorkspaceService) RecordPublicationFailure(ctx context.Context, scope RunScope) error {
	_, err := s.db.Exec(ctx, `
INSERT INTO google_drive_run_publication
	(run_id, workspace_id, project_id, issue_id, issue_folder_id, run_folder_id, state, attempt_id)
VALUES ($1, $2, $3, $4, '', '', 'failed', $5)
ON CONFLICT (run_id) DO UPDATE
SET retry_requested_at = NULL, updated_at = now()
WHERE google_drive_run_publication.workspace_id = EXCLUDED.workspace_id
	AND google_drive_run_publication.project_id = EXCLUDED.project_id
	AND google_drive_run_publication.issue_id = EXCLUDED.issue_id
	AND google_drive_run_publication.state = 'failed'
`, scope.RunID, scope.WorkspaceID, scope.ProjectID, scope.IssueID, pgtype.UUID{Bytes: uuid.New(), Valid: true})
	return err
}
