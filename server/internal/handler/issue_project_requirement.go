package handler

import (
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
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
