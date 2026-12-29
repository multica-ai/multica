package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/issueworkflow"
	"github.com/multica-ai/multica/server/internal/logger"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Project workflow bindings (MUL-12100).
//
// A project binds an ordered list of workflows; the first entry is the
// project's default workflow and project.workflow_id stays its alias. Writes
// are gated to workspace admins and the project's lead — the same gate the
// legacy single-workflow switch uses (canManageProjectWorkflow); reads are
// open to anyone who can see the project, because every view needs the list
// to render its workflow submenu.
//
// Binding writes never move an issue between workflows: removing a workflow
// that still holds issues is refused, and when a write moves the default role
// to another entry the project's default-following issues are stamped with
// the workflow they already belong to first, so they cannot silently follow
// the new default.

type ProjectWorkflowBindingsResponse struct {
	WorkflowIDs []string `json:"workflow_ids"`
}

type SetProjectWorkflowBindingsRequest struct {
	// WorkflowIDs is the project's whole binding list, in order. The first
	// entry becomes the default workflow. At least one entry is required and
	// duplicates are rejected.
	WorkflowIDs []string `json:"workflow_ids"`
}

// loadProjectForBindingRead resolves the {id} project and checks that the
// caller may see it.
func (h *Handler) loadProjectForBindingRead(w http.ResponseWriter, r *http.Request) (db.Project, bool) {
	workspaceID := h.resolveWorkspaceID(r)
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return db.Project{}, false
	}
	if _, ok := h.requireWorkspaceMember(w, r, workspaceID, "workspace not found"); !ok {
		return db.Project{}, false
	}
	projectUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "project id")
	if !ok {
		return db.Project{}, false
	}
	project, err := h.Queries.GetProjectInWorkspace(r.Context(), db.GetProjectInWorkspaceParams{ID: projectUUID, WorkspaceID: wsUUID})
	if err != nil {
		writeError(w, http.StatusNotFound, "project not found")
		return db.Project{}, false
	}
	if !h.requireProjectVisible(w, r, workspaceID, project.ID, http.StatusNotFound, "project not found") {
		return db.Project{}, false
	}
	return project, true
}

func bindingsToResponse(ids []pgtype.UUID) ProjectWorkflowBindingsResponse {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, uuidToString(id))
	}
	return ProjectWorkflowBindingsResponse{WorkflowIDs: out}
}

// effectiveDefaultWorkflowID resolves the workflow a project's
// default-following issues belong to right now: the first binding entry, else
// the legacy alias, else the workspace Default. Runs inside the caller's
// transaction, creating the Default row when this project has never had one.
func effectiveDefaultWorkflowID(ctx context.Context, qtx *db.Queries, project db.Project, bindings []db.ProjectWorkflow) (pgtype.UUID, error) {
	if len(bindings) > 0 {
		return bindings[0].WorkflowID, nil
	}
	if project.WorkflowID.Valid {
		return project.WorkflowID, nil
	}
	row, err := issueworkflow.EnsureDefault(ctx, qtx, project.WorkspaceID)
	if err != nil {
		return pgtype.UUID{}, err
	}
	return row.ID, nil
}

// ListProjectWorkflowBindings answers the project's ordered binding list.
func (h *Handler) ListProjectWorkflowBindings(w http.ResponseWriter, r *http.Request) {
	project, ok := h.loadProjectForBindingRead(w, r)
	if !ok {
		return
	}
	bindings, err := h.Queries.ListProjectWorkflowBindings(r.Context(), db.ListProjectWorkflowBindingsParams{
		ProjectID:   project.ID,
		WorkspaceID: project.WorkspaceID,
	})
	if err != nil {
		slog.Warn("ListProjectWorkflowBindings failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to list project workflows")
		return
	}
	ids := make([]pgtype.UUID, 0, len(bindings))
	for _, b := range bindings {
		ids = append(ids, b.WorkflowID)
	}
	if len(ids) == 0 {
		// A project that predates binding rows keeps its alias (or the
		// workspace Default) as its one entry, so the view submenu can render
		// before anyone has written a binding list.
		if project.WorkflowID.Valid {
			ids = append(ids, project.WorkflowID)
		} else if row, err := issueworkflow.EnsureDefault(r.Context(), h.Queries, project.WorkspaceID); err == nil {
			ids = append(ids, row.ID)
		}
	}
	writeJSON(w, http.StatusOK, bindingsToResponse(ids))
}

// SetProjectWorkflowBindings replaces the project's whole binding list.
func (h *Handler) SetProjectWorkflowBindings(w http.ResponseWriter, r *http.Request) {
	loaded, member, workspaceID, ok := h.loadProjectForWorkflowWrite(w, r)
	if !ok {
		return
	}
	var req SetProjectWorkflowBindingsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(req.WorkflowIDs) == 0 {
		writeErrorCode(w, http.StatusBadRequest, "workflow_bindings_empty", "a project must keep at least one workflow binding")
		return
	}
	ids := make([]pgtype.UUID, 0, len(req.WorkflowIDs))
	seen := make(map[pgtype.UUID]bool, len(req.WorkflowIDs))
	for _, raw := range req.WorkflowIDs {
		id, ok := parseUUIDOrBadRequest(w, raw, "workflow_ids")
		if !ok {
			return
		}
		if seen[id] {
			writeErrorCode(w, http.StatusBadRequest, "workflow_bindings_duplicate", "a workflow may be bound to a project only once")
			return
		}
		seen[id] = true
		ids = append(ids, id)
	}
	ctx := h.withWakeupActor(r).Context()
	tx, err := h.beginWakeupWrite(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to change project workflows")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	// Shared catalog lock: a workflow edit cannot remove a workflow (or change
	// what its statuses mean) while this write binds or unbinds it.
	if err := qtx.LockIssueStatusCatalogShared(ctx, loaded.WorkspaceID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to change project workflows")
		return
	}
	project, err := qtx.LockProjectForWorkflowChange(ctx, db.LockProjectForWorkflowChangeParams{ID: loaded.ID, WorkspaceID: loaded.WorkspaceID})
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "project not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to change project workflows")
		return
	}
	for _, id := range ids {
		if _, err := qtx.GetIssueWorkflow(ctx, db.GetIssueWorkflowParams{ID: id, WorkspaceID: loaded.WorkspaceID}); err != nil {
			writeError(w, http.StatusBadRequest, "workflow not found in this workspace")
			return
		}
	}
	current, err := qtx.ListProjectWorkflowBindings(ctx, db.ListProjectWorkflowBindingsParams{ProjectID: project.ID, WorkspaceID: loaded.WorkspaceID})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to change project workflows")
		return
	}
	oldDefault, err := effectiveDefaultWorkflowID(ctx, qtx, project, current)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to change project workflows")
		return
	}
	// Moving the default role to another entry re-homes the project's
	// default-following issues onto the workflow they already belong to, so
	// they cannot silently follow the new default. A write that keeps the
	// first entry touches nothing.
	if oldDefault != ids[0] {
		if _, err := qtx.MaterializeProjectDefaultIssues(ctx, db.MaterializeProjectDefaultIssuesParams{
			WorkspaceID: loaded.WorkspaceID,
			ProjectID:   project.ID,
			WorkflowID:  oldDefault,
		}); err != nil {
			slog.Warn("SetProjectWorkflowBindings materialize failed", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to change project workflows")
			return
		}
	}
	// Unbinding refuses while issues remain: the materialization above already
	// stamped the default-following rows when the default moved, so the
	// explicit census now sees every issue the write would strand.
	if len(current) > 0 {
		counts, err := qtx.CountProjectIssuesByWorkflowMembership(ctx, db.CountProjectIssuesByWorkflowMembershipParams{
			WorkspaceID: loaded.WorkspaceID,
			ProjectID:   project.ID,
		})
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to change project workflows")
			return
		}
		kept := make(map[pgtype.UUID]bool, len(ids))
		for _, id := range ids {
			kept[id] = true
		}
		for _, binding := range current {
			if kept[binding.WorkflowID] {
				continue
			}
			for _, c := range counts {
				if c.WorkflowID == binding.WorkflowID && c.IssueCount > 0 {
					writeJSON(w, http.StatusConflict, map[string]any{
						"error":       fmt.Sprintf("%d issue(s) still belong to this workflow; move or delete them before unbinding it", c.IssueCount),
						"code":        "workflow_in_use",
						"workflow_id": uuidToString(binding.WorkflowID),
						"issue_count": c.IssueCount,
					})
					return
				}
			}
		}
	}
	if err := qtx.DeleteProjectWorkflowBindings(ctx, db.DeleteProjectWorkflowBindingsParams{ProjectID: project.ID, WorkspaceID: loaded.WorkspaceID}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to change project workflows")
		return
	}
	for i, id := range ids {
		if err := qtx.AddProjectWorkflowBinding(ctx, db.AddProjectWorkflowBindingParams{
			WorkspaceID: loaded.WorkspaceID,
			ProjectID:   project.ID,
			WorkflowID:  id,
			Position:    int32(i),
		}); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to change project workflows")
			return
		}
	}
	// project.workflow_id stays the alias of the first binding; NULL keeps
	// meaning the workspace Default workflow.
	alias := pgtype.UUID{}
	if !defaultRowIsDefault(ctx, qtx, loaded.WorkspaceID, ids[0]) {
		alias = ids[0]
	}
	if err := qtx.SetProjectDefaultWorkflowAlias(ctx, db.SetProjectDefaultWorkflowAliasParams{ID: project.ID, WorkspaceID: loaded.WorkspaceID, WorkflowID: alias}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to change project workflows")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to change project workflows")
		return
	}
	h.publishIssueWorkflowChanged(workspaceID, member, "updated")
	h.publishProjectWorkflowUpdate(r, workspaceID, member, project)
	writeJSON(w, http.StatusOK, bindingsToResponse(ids))
}

// defaultRowIsDefault reports whether the workflow id names the workspace's
// Default row, whose alias stays NULL.
func defaultRowIsDefault(ctx context.Context, qtx *db.Queries, wsUUID, id pgtype.UUID) bool {
	row, err := qtx.GetIssueWorkflow(ctx, db.GetIssueWorkflowParams{ID: id, WorkspaceID: wsUUID})
	if err != nil {
		return false
	}
	return row.IsDefault
}
