package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// projectRequiredCode is the error code for a create or move that would leave
// an issue outside any project in a workspace that requires one.
const projectRequiredCode = "project_required"

func writeProjectRequired(w http.ResponseWriter) {
	writeErrorCode(w, http.StatusBadRequest, projectRequiredCode, service.ErrProjectRequired.Error())
}

// requireIssueProjectAllowed answers project_required when the workspace
// requires a project and the issue would end up in none. projectID is the
// issue's project after the request, or for a sub-issue its parent's.
func (h *Handler) requireIssueProjectAllowed(w http.ResponseWriter, r *http.Request, workspaceID pgtype.UUID, projectID pgtype.UUID) bool {
	if projectID.Valid {
		return true
	}
	required, err := service.IssueProjectRequired(r.Context(), h.Queries, workspaceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load workspace settings")
		return false
	}
	if required {
		writeProjectRequired(w)
		return false
	}
	return true
}

// checkLockedIssueProjectRemoval validates the actual transition, not the snapshot read before the lock.
func checkLockedIssueProjectRemoval(ctx context.Context, q *db.Queries, current db.Issue, next pgtype.UUID, fields map[string]json.RawMessage) error {
	if _, explicit := fields["project_id"]; !explicit || next.Valid || !current.ProjectID.Valid {
		return nil
	}
	required, err := service.IssueProjectRequired(ctx, q, current.WorkspaceID)
	if err != nil {
		return fmt.Errorf("load workspace project requirement: %w", err)
	}
	if required {
		return service.ErrProjectRequired
	}
	return nil
}

// validateRequireIssueProjectSetting keeps the setting a boolean, so the
// server and every client read it the same way.
func validateRequireIssueProjectSetting(incoming map[string]any) error {
	raw, exists := incoming[service.WorkspaceSettingRequireIssueProject]
	if !exists || raw == nil {
		return nil
	}
	if _, ok := raw.(bool); !ok {
		return fmt.Errorf("%s must be true or false", service.WorkspaceSettingRequireIssueProject)
	}
	return nil
}
