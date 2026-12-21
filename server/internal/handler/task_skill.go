package handler

import (
	"net/http"

	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/skillbundle"
)

func (h *Handler) DownloadTaskSkill(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("X-Actor-Source") != "task_token" {
		writeError(w, http.StatusForbidden, "skill download requires a task token")
		return
	}
	if r.URL.Query().Get("task_id") != r.Header.Get("X-Task-ID") {
		writeError(w, http.StatusForbidden, "skill download requires the current task ID")
		return
	}
	h.GetSkill(w, r)
}

// Auth stamps all three identity headers from the validated token row.
func (h *Handler) loadBoundTaskSkill(w http.ResponseWriter, r *http.Request, id string) (db.Skill, bool) {
	w.Header().Set("Cache-Control", "no-store")
	taskID, ok := parseUUIDOrBadRequest(w, r.Header.Get("X-Task-ID"), "task id")
	if !ok {
		return db.Skill{}, false
	}
	skillID, ok := parseUUIDOrBadRequest(w, id, "skill id")
	if !ok {
		return db.Skill{}, false
	}
	ctx := r.Context()
	task, err := h.Queries.GetAgentTask(ctx, taskID)
	if isNotFound(err) {
		writeError(w, http.StatusForbidden, "skill download task no longer exists")
		return db.Skill{}, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load task")
		return db.Skill{}, false
	}
	if task.Status != "running" || uuidToString(task.AgentID) != r.Header.Get("X-Agent-ID") {
		writeError(w, http.StatusForbidden, "skill access requires the agent's running task")
		return db.Skill{}, false
	}
	wsID, err := h.TaskService.ResolveTaskWorkspaceIDChecked(ctx, task)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to resolve task workspace")
		return db.Skill{}, false
	}
	if wsID == "" || wsID != r.Header.Get("X-Workspace-ID") {
		writeError(w, http.StatusForbidden, "task workspace mismatch")
		return db.Skill{}, false
	}
	if _, err := h.Queries.GetAgentInWorkspace(ctx, db.GetAgentInWorkspaceParams{ID: task.AgentID, WorkspaceID: parseUUID(wsID)}); err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusForbidden, "task agent is not in this workspace")
		} else {
			writeError(w, http.StatusInternalServerError, "failed to load task agent")
		}
		return db.Skill{}, false
	}
	rows, err := h.Queries.ListAgentSkillsByIDs(ctx, db.ListAgentSkillsByIDsParams{
		AgentID: task.AgentID, SkillIds: []pgtype.UUID{skillID},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to read task skill binding")
		return db.Skill{}, false
	}
	if len(rows) != 1 || uuidToString(rows[0].WorkspaceID) != wsID {
		writeError(w, http.StatusForbidden, "skill is not enabled for this task's agent")
		return db.Skill{}, false
	}
	return rows[0], true
}

func checkTaskSkillHash(w http.ResponseWriter, r *http.Request, skill db.Skill, files []db.SkillFile) bool {
	expected := r.URL.Query().Get("hash")
	if expected == "" {
		writeError(w, http.StatusBadRequest, "task skill read requires the bundle hash")
		return false
	}
	bundle := skillbundle.Skill{
		ID: uuidToString(skill.ID), Source: skillbundle.SourceWorkspace,
		Name: skill.Name, Description: skill.Description, Content: skill.Content,
	}
	for _, file := range files {
		bundle.Files = append(bundle.Files, skillbundle.File{Path: file.Path, Content: file.Content})
	}
	if skillbundle.BuildManifest(bundle).Hash != expected {
		writeError(w, http.StatusConflict, "skill version changed")
		return false
	}
	return true
}
