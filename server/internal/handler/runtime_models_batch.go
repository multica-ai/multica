package handler

import (
	"net/http"

	"github.com/multica-ai/multica/server/internal/util"
)

// BatchRuntimeModelsResponse is one enabled, online runtime's cached model
// catalog. The catalog is gathered on the daemon's heartbeat and cached
// server-side, so this endpoint reads only warm cache — it makes no daemon
// round trip and is safe to call repeatedly from an orchestrating agent.
type BatchRuntimeModelsResponse struct {
	RuntimeID string       `json:"runtime_id"`
	Name      string       `json:"name"`
	Provider  string       `json:"provider"`
	Status    string       `json:"status"`
	Models    []ModelEntry `json:"models"`
	// Refreshing is true when this runtime had no fresh cached catalog and a
	// background discovery was queued. The next call will carry the models.
	Refreshing bool `json:"refreshing"`
}

// ListAllRuntimeModels — GET /api/models
//
// Returns the model catalogs of every workspace runtime that is both enabled
// (user opt-in) and online (live daemon), in one call. Built for agents that
// need to pick a model for a task: one tool call instead of N runtime lookups
// plus N model round trips. Runtimes without a warm catalog are tagged
// refreshing and get an asynchronous cache revalidation so a later call sees
// them; a cold catalog never blocks the response.
func (h *Handler) ListAllRuntimeModels(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	if _, ok := requireUserID(w, r); !ok {
		return
	}
	if _, ok := h.requireWorkspaceMember(w, r, workspaceID, "workspace not found"); !ok {
		return
	}

	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace_id")
	if !ok {
		return
	}

	runtimes, err := h.Queries.ListEnabledOnlineAgentRuntimes(r.Context(), wsUUID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list runtimes")
		return
	}

	resp := make([]BatchRuntimeModelsResponse, 0, len(runtimes))
	for _, rt := range runtimes {
		rtID := util.UUIDToString(rt.ID)
		item := BatchRuntimeModelsResponse{
			RuntimeID: rtID,
			Name:      rt.Name,
			Provider:  rt.Provider,
			Status:    rt.Status,
			Models:    []ModelEntry{},
		}

		if snapshot := h.cachedModelCatalog(r.Context(), rtID); snapshot != nil {
			item.Models = snapshot.Models
		} else {
			// Cold or stale cache: queue a background refresh so a subsequent
			// call is warm, but never block this response on the daemon.
			h.revalidateModelCatalog(r.Context(), rtID)
			item.Refreshing = true
		}
		resp = append(resp, item)
	}

	writeJSON(w, http.StatusOK, resp)
}
