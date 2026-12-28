package handler

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/plugincontract"
	publicapiv1 "github.com/multica-ai/multica/server/pkg/publicapi/v1"
)

// Plugin extensions Action API: host-managed entity data and the minimal
// cross-resource read/write set. All endpoints go through pluginCaller, so the
// same three checks (enabled installation, granted scope, signed-in member's
// own permissions) apply as to every other /v1 route.

const pluginActionMaxBodyBytes = 64 << 10

func decodePluginActionJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	decoder := json.NewDecoder(io.LimitReader(r.Body, pluginActionMaxBodyBytes+1))
	if err := decoder.Decode(dst); err != nil {
		publicapiv1.WriteProblem(w, r, http.StatusBadRequest, "invalid_request", "request body must be valid JSON")
		return false
	}
	var trailing any
	if err := decoder.Decode(&trailing); err == nil {
		publicapiv1.WriteProblem(w, r, http.StatusBadRequest, "invalid_request", "request body contains trailing JSON")
		return false
	}
	return true
}

func writePluginExtensionError(w http.ResponseWriter, r *http.Request, err error, fallback string) {
	writePluginActionError(w, r, err, fallback)
}

// ListPluginData — GET /v1/data/{entity}
func (h *Handler) ListPluginData(w http.ResponseWriter, r *http.Request) {
	caller, _, ok := h.pluginCaller(w, r, plugincontract.ScopeDataRead)
	if !ok {
		return
	}
	filters := map[string]string{}
	for key, values := range r.URL.Query() {
		if key == "limit" || key == "cursor" || len(values) == 0 {
			continue
		}
		filters[key] = values[0]
	}
	limit := 0
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if _, err := fmtPluginLimit(raw, &limit); err != nil {
			publicapiv1.WriteProblem(w, r, http.StatusBadRequest, "invalid_request", "limit must be a positive integer")
			return
		}
	}
	result, err := h.PluginService.ListPluginEntityRecords(r.Context(), caller, chi.URLParam(r, "entity"), filters, r.URL.Query().Get("cursor"), limit)
	if err != nil {
		writePluginExtensionError(w, r, err, "failed to list plugin records")
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// GetPluginData — GET /v1/data/{entity}/{record_id}
func (h *Handler) GetPluginData(w http.ResponseWriter, r *http.Request) {
	caller, _, ok := h.pluginCaller(w, r, plugincontract.ScopeDataRead)
	if !ok {
		return
	}
	item, err := h.PluginService.GetPluginEntityRecord(r.Context(), caller, chi.URLParam(r, "entity"), chi.URLParam(r, "record_id"))
	if err != nil {
		writePluginExtensionError(w, r, err, "failed to load plugin record")
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// CreatePluginData — POST /v1/data/{entity}
func (h *Handler) CreatePluginData(w http.ResponseWriter, r *http.Request) {
	caller, _, ok := h.pluginCaller(w, r, plugincontract.ScopeDataWrite)
	if !ok {
		return
	}
	var input map[string]any
	if !decodePluginActionJSON(w, r, &input) {
		return
	}
	item, err := h.PluginService.CreatePluginEntityRecord(r.Context(), caller, chi.URLParam(r, "entity"), input)
	if err != nil {
		writePluginExtensionError(w, r, err, "failed to create plugin record")
		return
	}
	writeJSON(w, http.StatusCreated, item)
}

// PatchPluginData — PATCH /v1/data/{entity}/{record_id}
func (h *Handler) PatchPluginData(w http.ResponseWriter, r *http.Request) {
	caller, _, ok := h.pluginCaller(w, r, plugincontract.ScopeDataWrite)
	if !ok {
		return
	}
	var input map[string]any
	if !decodePluginActionJSON(w, r, &input) {
		return
	}
	item, err := h.PluginService.PatchPluginEntityRecord(r.Context(), caller, chi.URLParam(r, "entity"), chi.URLParam(r, "record_id"), input)
	if err != nil {
		writePluginExtensionError(w, r, err, "failed to update plugin record")
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// DeletePluginData — DELETE /v1/data/{entity}/{record_id}
func (h *Handler) DeletePluginData(w http.ResponseWriter, r *http.Request) {
	caller, _, ok := h.pluginCaller(w, r, plugincontract.ScopeDataWrite)
	if !ok {
		return
	}
	if err := h.PluginService.DeletePluginEntityRecord(r.Context(), caller, chi.URLParam(r, "entity"), chi.URLParam(r, "record_id")); err != nil {
		writePluginExtensionError(w, r, err, "failed to delete plugin record")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func fmtPluginLimit(raw string, out *int) (int, error) {
	parsed, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || parsed < 1 || parsed > 100 {
		return 0, http.ErrBodyNotAllowed
	}
	*out = parsed
	return parsed, nil
}

// ListPluginTasks — GET /v1/tasks
func (h *Handler) ListPluginTasks(w http.ResponseWriter, r *http.Request) {
	caller, _, ok := h.pluginCaller(w, r, plugincontract.ScopeTasksRead)
	if !ok {
		return
	}
	tasks, err := h.PluginService.ListPluginTasks(r.Context(), caller, r.URL.Query().Get("issue_id"))
	if err != nil {
		writePluginExtensionError(w, r, err, "failed to list tasks")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tasks": tasks})
}

// CreatePluginTask — POST /v1/tasks
//
// Creates one task on an existing issue through the ordinary enqueue path, so
// the plugin never writes task state directly. Status transitions and comments
// stay in the native Multica UI.
func (h *Handler) CreatePluginTask(w http.ResponseWriter, r *http.Request) {
	caller, actor, ok := h.pluginCaller(w, r, plugincontract.ScopeTasksWrite)
	if !ok || !actor.requireMember(w, r) {
		return
	}
	var req service.PluginTaskCreateRequest
	if !decodePluginActionJSON(w, r, &req) {
		return
	}
	issue, ok := h.pluginIssueForUser(w, r, caller, actor, strings.TrimSpace(req.IssueID))
	if !ok {
		return
	}
	var task db.AgentTaskQueue
	var err error
	if agentID := strings.TrimSpace(req.AgentID); agentID != "" {
		parsed, parseErr := util.ParseUUID(agentID)
		if parseErr != nil {
			publicapiv1.WriteProblem(w, r, http.StatusBadRequest, "invalid_request", "agent_id must be a UUID")
			return
		}
		agent, getErr := h.Queries.GetAgentInWorkspace(r.Context(), db.GetAgentInWorkspaceParams{ID: parsed, WorkspaceID: caller.WorkspaceID})
		if getErr != nil {
			publicapiv1.WriteProblem(w, r, http.StatusNotFound, "not_found", "agent not found")
			return
		}
		allowed, allowErr := h.TaskService.MemberMayInvokeAgent(r.Context(), agent.ID, actor.Member.UserID)
		if allowErr != nil || !allowed {
			publicapiv1.WriteProblem(w, r, http.StatusForbidden, "forbidden", "you cannot invoke this agent")
			return
		}
		task, err = h.TaskService.EnqueueTaskForMention(r.Context(), issue, agent.ID, pgtype.UUID{}, service.OriginNamed)
	} else {
		task, err = h.TaskService.EnqueueTaskForIssueByActor(r.Context(), issue, actor.Member.UserID)
	}
	if err != nil {
		publicapiv1.WriteProblem(w, r, http.StatusConflict, "task_enqueue_failed", "failed to create a task for this issue")
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"id":       uuidToString(task.ID),
		"issue_id": uuidToString(task.IssueID),
		"agent_id": uuidToString(task.AgentID),
		"status":   task.Status,
	})
}

// ListPluginAgents — GET /v1/agents
func (h *Handler) ListPluginAgents(w http.ResponseWriter, r *http.Request) {
	caller, _, ok := h.pluginCaller(w, r, plugincontract.ScopeAgentsRead)
	if !ok {
		return
	}
	agents, err := h.Queries.ListAgents(r.Context(), caller.WorkspaceID)
	if err != nil {
		publicapiv1.WriteProblem(w, r, http.StatusInternalServerError, "internal_error", "failed to list agents")
		return
	}
	items := make([]map[string]any, 0, len(agents))
	for _, agent := range agents {
		items = append(items, map[string]any{
			"id":          uuidToString(agent.ID),
			"name":        agent.Name,
			"description": agent.Description,
			"system_key":  agent.SystemKey.String,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"agents": items})
}

// ListPluginMembers — GET /v1/members
func (h *Handler) ListPluginMembers(w http.ResponseWriter, r *http.Request) {
	caller, _, ok := h.pluginCaller(w, r, plugincontract.ScopeMembersRead)
	if !ok {
		return
	}
	members, err := h.Queries.ListMembersWithUser(r.Context(), caller.WorkspaceID)
	if err != nil {
		publicapiv1.WriteProblem(w, r, http.StatusInternalServerError, "internal_error", "failed to list members")
		return
	}
	items := make([]map[string]any, 0, len(members))
	for _, member := range members {
		// Email is deliberately absent: a surface identifies a member by opaque
		// id only, matching PluginContextUser.
		items = append(items, map[string]any{
			"id":   uuidToString(member.UserID),
			"name": member.UserName,
			"role": member.Role,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"members": items})
}
