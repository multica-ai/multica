package handler

import (
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type projectSkillSummary struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// Use the same manager as project access. In particular, a member can
// nominate themselves as lead on a public project, so that role alone
// cannot grant permission to configure every agent running its issues.
func (h *Handler) projectSkillAccess(w http.ResponseWriter, r *http.Request) (db.Project, bool, bool) {
	project, ok := h.loadVisibleProject(w, r)
	if !ok {
		return db.Project{}, false, false
	}
	ws := uuidToString(project.WorkspaceID)
	m, ok := h.workspaceMember(w, r, ws)
	if !ok {
		return db.Project{}, false, false
	}
	if projectaccess.IsGuestRole(m.Role) {
		writeError(w, http.StatusForbidden, "guests cannot access workspace skills")
		return db.Project{}, false, false
	}
	actor, _ := h.resolveActor(r, requestUserID(r), ws)
	if actsAsAgent(r, actor) {
		return project, false, true
	}
	manage, err := h.canManageProjectAccess(r.Context(), m, project)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to check project access")
		return db.Project{}, false, false
	}
	return project, manage, true
}

func (h *Handler) ListProjectSkills(w http.ResponseWriter, r *http.Request) {
	project, manage, ok := h.projectSkillAccess(w, r)
	if !ok {
		return
	}
	viewer, err := h.skillViewerFor(r, project.WorkspaceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to check skill access")
		return
	}
	rows, err := h.Queries.ListProjectSkillSummaries(r.Context(), db.ListProjectSkillSummariesParams{WorkspaceID: project.WorkspaceID, ProjectID: project.ID})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list project skills")
		return
	}
	skills := make([]projectSkillSummary, 0, len(rows))
	for _, row := range rows {
		if viewer.canViewSkill(skillAccessOfSummary(row.ID, row.CreatedBy, row.Visibility, row.VisibleTo)) {
			skills = append(skills, projectSkillSummary{ID: uuidToString(row.ID), Name: row.Name, Description: row.Description})
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"skills": skills, "can_manage": manage})
}

func (h *Handler) SetProjectSkill(w http.ResponseWriter, r *http.Request) {
	project, manage, ok := h.projectSkillAccess(w, r)
	if !ok {
		return
	}
	if !manage {
		writeError(w, http.StatusForbidden, "only project access managers can change project skills")
		return
	}
	raw := chi.URLParam(r, "skillId")
	if r.Method == http.MethodDelete {
		id, ok := parseUUIDOrBadRequest(w, raw, "skill id")
		if !ok {
			return
		}
		n, err := h.Queries.RemoveProjectSkill(r.Context(), db.RemoveProjectSkillParams{WorkspaceID: project.WorkspaceID, ProjectID: project.ID, SkillID: id})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to remove project skill")
			return
		}
		if n == 0 {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	} else {
		if project.ArchivedAt.Valid {
			writeProjectArchived(w)
			return
		}
		skill, ok := h.loadSkillForUser(w, r, raw)
		if !ok {
			return
		}
		added, err := h.Queries.AddProjectSkill(r.Context(), db.AddProjectSkillParams{
			WorkspaceID: project.WorkspaceID, ProjectID: project.ID, SkillID: skill.ID,
			Revision: skill.Revision, Visibility: skill.Visibility, VisibleTo: skill.VisibleTo,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusConflict, "project or skill changed, refresh and try again")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to add project skill")
			return
		}
		if !added {
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	// Broadcast no skill metadata. Each viewer refetches their visible subset.
	h.publish(protocol.EventProjectSkillsChanged, uuidToString(project.WorkspaceID), "member", requestUserID(r), map[string]any{"project_id": uuidToString(project.ID)})
	w.WriteHeader(http.StatusNoContent)
}
