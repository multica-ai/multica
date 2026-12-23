package handler

import (
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/logger"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Agent and squad metadata follow the issue metadata contract
// (issue_metadata.go): same key format, limits, primitive values and single-key
// writes. Reading needs access to the resource, writing the right to edit it.

func (h *Handler) ListAgentMetadata(w http.ResponseWriter, r *http.Request) {
	agent, ok := h.loadAgentForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	workspaceID := uuidToString(agent.WorkspaceID)
	actorType, actorID := h.resolveActor(r, requestUserID(r), workspaceID)
	if !h.canAccessPrivateAgent(r.Context(), agent, actorType, actorID, workspaceID) {
		writeError(w, http.StatusForbidden, "you do not have access to this agent")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"metadata": parseIssueMetadata(agent.Metadata)})
}

func (h *Handler) SetAgentMetadataKey(w http.ResponseWriter, r *http.Request) {
	key, value, ok := decodeMetadataSet(w, r)
	if !ok {
		return
	}
	agent, ok := h.loadManagedAgent(w, r)
	if !ok || !requireMetadataCapacity(w, agent.Metadata, key) {
		return
	}
	updated, err := h.Queries.SetAgentMetadataKey(r.Context(), db.SetAgentMetadataKeyParams{
		ID: agent.ID, WorkspaceID: agent.WorkspaceID, Key: key, Value: value,
	})
	h.finishAgentMetadataWrite(w, r, agent, updated, err)
}

func (h *Handler) DeleteAgentMetadataKey(w http.ResponseWriter, r *http.Request) {
	key, ok := metadataKeyFromURL(w, r)
	if !ok {
		return
	}
	agent, ok := h.loadManagedAgent(w, r)
	if !ok {
		return
	}
	updated, err := h.Queries.DeleteAgentMetadataKey(r.Context(), db.DeleteAgentMetadataKeyParams{
		ID: agent.ID, WorkspaceID: agent.WorkspaceID, Key: key,
	})
	h.finishAgentMetadataWrite(w, r, agent, updated, err)
}

func (h *Handler) loadManagedAgent(w http.ResponseWriter, r *http.Request) (db.Agent, bool) {
	agent, ok := h.loadAgentForUser(w, r, chi.URLParam(r, "id"))
	if !ok || !h.canManageAgent(w, r, agent) {
		return db.Agent{}, false
	}
	return agent, true
}

func (h *Handler) finishAgentMetadataWrite(w http.ResponseWriter, r *http.Request, agent, updated db.Agent, err error) {
	id := uuidToString(agent.ID)
	if err != nil {
		writeMetadataMutationError(w, r, err, "agent", id)
		return
	}
	// The write is committed, so a failure to build the broadcast must not
	// report it as failed.
	resp := h.agentToResponse(updated)
	if err := h.enrichAgentResponseWithTargets(r.Context(), &resp, updated.ID); err != nil {
		slog.Warn("load invocation targets after agent metadata write failed", append(logger.RequestAttrs(r), "error", err, "agent_id", id)...)
	} else if err := h.attachAgentSkills(r, &resp, updated.ID); err != nil {
		slog.Warn("load agent skills after metadata write failed", append(logger.RequestAttrs(r), "error", err, "agent_id", id)...)
	} else {
		workspaceID := uuidToString(updated.WorkspaceID)
		actorType, actorID := h.resolveActor(r, requestUserID(r), workspaceID)
		h.publish(protocol.EventAgentStatus, workspaceID, actorType, actorID, map[string]any{"agent": broadcastAgentResponse(resp)})
	}
	writeJSON(w, http.StatusOK, map[string]any{"metadata": resp.Metadata})
}

func (h *Handler) ListSquadMetadata(w http.ResponseWriter, r *http.Request) {
	squad, _, ok := h.loadSquadInWorkspace(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"metadata": parseIssueMetadata(squad.Metadata)})
}

func (h *Handler) SetSquadMetadataKey(w http.ResponseWriter, r *http.Request) {
	key, value, ok := decodeMetadataSet(w, r)
	if !ok {
		return
	}
	squad, ok := h.loadManagedSquad(w, r)
	if !ok || !requireMetadataCapacity(w, squad.Metadata, key) {
		return
	}
	updated, err := h.Queries.SetSquadMetadataKey(r.Context(), db.SetSquadMetadataKeyParams{
		ID: squad.ID, WorkspaceID: squad.WorkspaceID, Key: key, Value: value,
	})
	h.finishSquadMetadataWrite(w, r, squad, updated, err)
}

func (h *Handler) DeleteSquadMetadataKey(w http.ResponseWriter, r *http.Request) {
	key, ok := metadataKeyFromURL(w, r)
	if !ok {
		return
	}
	squad, ok := h.loadManagedSquad(w, r)
	if !ok {
		return
	}
	updated, err := h.Queries.DeleteSquadMetadataKey(r.Context(), db.DeleteSquadMetadataKeyParams{
		ID: squad.ID, WorkspaceID: squad.WorkspaceID, Key: key,
	})
	h.finishSquadMetadataWrite(w, r, squad, updated, err)
}

func (h *Handler) loadManagedSquad(w http.ResponseWriter, r *http.Request) (db.Squad, bool) {
	member, ok := h.requireWorkspaceMember(w, r, workspaceIDFromURL(r, "workspaceId"), "workspace not found")
	if !ok {
		return db.Squad{}, false
	}
	squad, _, ok := h.loadSquadInWorkspace(w, r)
	if !ok {
		return db.Squad{}, false
	}
	if !h.canManageSquad(r, member, squad) {
		writeError(w, http.StatusForbidden, "insufficient permissions")
		return db.Squad{}, false
	}
	return squad, true
}

func (h *Handler) finishSquadMetadataWrite(w http.ResponseWriter, r *http.Request, squad, updated db.Squad, err error) {
	id := uuidToString(squad.ID)
	if err != nil {
		writeMetadataMutationError(w, r, err, "squad", id)
		return
	}
	resp, err := h.squadToResponseWithPreview(r.Context(), updated)
	if err != nil {
		slog.Warn("load squad preview after metadata write failed", append(logger.RequestAttrs(r), "error", err, "squad_id", id)...)
	} else {
		h.publish(protocol.EventSquadUpdated, uuidToString(updated.WorkspaceID), "member", requestUserID(r), map[string]any{"squad": resp})
	}
	writeJSON(w, http.StatusOK, map[string]any{"metadata": parseIssueMetadata(updated.Metadata)})
}
