package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// WorkspaceSettingRequireIssueProject is the workspace setting that makes a
// project mandatory on new issues. Absent or false keeps issues outside any
// project allowed, as before the setting existed.
const WorkspaceSettingRequireIssueProject = "require_issue_project"

// ErrProjectRequired signals that the workspace requires a project on new
// issues and the create had none, directly or through its parent. Callers
// translate it into 400 project_required.
var ErrProjectRequired = errors.New("this workspace requires a project on new issues")

// RequireIssueProject reports whether the workspace settings make a project
// mandatory on new issues. Only an explicit true turns it on.
func RequireIssueProject(settings []byte) bool {
	if len(settings) == 0 {
		return false
	}
	var values map[string]json.RawMessage
	if json.Unmarshal(settings, &values) != nil {
		return false
	}
	return string(values[WorkspaceSettingRequireIssueProject]) == "true"
}

// IssueProjectRequired reads the workspace's setting.
func IssueProjectRequired(ctx context.Context, q *db.Queries, workspaceID pgtype.UUID) (bool, error) {
	ws, err := q.GetWorkspace(ctx, workspaceID)
	if err != nil {
		return false, fmt.Errorf("load workspace settings: %w", err)
	}
	return RequireIssueProject(ws.Settings), nil
}
