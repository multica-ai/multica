package handler

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/middleware"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// CurrentTaskUser identifies a person associated with the active task run.
type CurrentTaskUser struct {
	ID    string `json:"id"`
	Email string `json:"email"`
	Name  string `json:"name"`
}

// CurrentTaskResponse is returned by GET /api/tasks/current for task-token
// introspection so external services and skills can verify the bound task
// context and caller identity without relying on client-supplied task IDs.
type CurrentTaskResponse struct {
	TaskID       string           `json:"task_id"`
	WorkspaceID  string           `json:"workspace_id"`
	AgentID      string           `json:"agent_id"`
	Status       string           `json:"status"`
	Kind         string           `json:"kind"`
	RuntimeOwner *CurrentTaskUser `json:"runtime_owner"`
	AgentOwner   *CurrentTaskUser `json:"agent_owner"`
	Originator   *CurrentTaskUser `json:"originator"`
	Accountable  *CurrentTaskUser `json:"accountable"`
}

// GetCurrentTask returns server-verified identity and execution metadata for
// the task bound to the caller's mat_ task token. Non-task credentials (human
// session cookies and PATs) are rejected with 403.
func (h *Handler) GetCurrentTask(w http.ResponseWriter, r *http.Request) {
	run, ok := middleware.TaskRunFromContext(r.Context())
	if !ok || r.Header.Get("X-Actor-Source") != "task_token" {
		writeError(w, http.StatusForbidden, "task token required")
		return
	}

	taskID := r.Header.Get("X-Task-ID")
	workspaceID := r.Header.Get("X-Workspace-ID")
	agentID := r.Header.Get("X-Agent-ID")
	taskUUID := parseUUID(taskID)
	if !taskUUID.Valid || workspaceID == "" || agentID == "" {
		writeError(w, http.StatusUnauthorized, "invalid task token context")
		return
	}

	task, err := h.Queries.GetAgentTask(r.Context(), taskUUID)
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "task not found")
		return
	}
	if err != nil {
		slog.Warn("get current task failed", "task_id", taskID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to load task")
		return
	}

	userIDs := collectUniqueValidUUIDs(
		run.RuntimeOwnerID,
		run.AgentOwnerID,
		run.OriginatorID,
		run.AccountableID,
	)

	usersByID := make(map[string]db.GetUsersByIDsRow, len(userIDs))
	if len(userIDs) > 0 {
		rows, err := h.Queries.GetUsersByIDs(r.Context(), userIDs)
		if err != nil {
			slog.Warn("get current task users failed", "task_id", taskID, "error", err)
			writeError(w, http.StatusInternalServerError, "failed to load task users")
			return
		}
		for _, row := range rows {
			usersByID[uuidToString(row.ID)] = row
		}
	}

	lookupUser := func(id pgtype.UUID) *CurrentTaskUser {
		if !id.Valid {
			return nil
		}
		idStr := uuidToString(id)
		u := &CurrentTaskUser{ID: idStr}
		if row, found := usersByID[idStr]; found {
			u.Email = row.Email
			u.Name = row.Name
		}
		return u
	}

	writeJSON(w, http.StatusOK, CurrentTaskResponse{
		TaskID:       taskID,
		WorkspaceID:  workspaceID,
		AgentID:      agentID,
		Status:       task.Status,
		Kind:         computeTaskKind(task),
		RuntimeOwner: lookupUser(run.RuntimeOwnerID),
		AgentOwner:   lookupUser(run.AgentOwnerID),
		Originator:   lookupUser(run.OriginatorID),
		Accountable:  lookupUser(run.AccountableID),
	})
}

func collectUniqueValidUUIDs(ids ...pgtype.UUID) []pgtype.UUID {
	seen := make(map[string]struct{}, len(ids))
	out := make([]pgtype.UUID, 0, len(ids))
	for _, id := range ids {
		if !id.Valid {
			continue
		}
		key := uuidToString(id)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, id)
	}
	return out
}
