package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/pkg/agent"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type UserRuntimePreferenceResponse struct {
	RuntimeID                 *string                               `json:"runtime_id"`
	Model                     string                                `json:"model"`
	ThinkingLevel             string                                `json:"thinking_level"`
	ServiceTier               string                                `json:"service_tier"`
	MaxConcurrentTasks        int32                                 `json:"max_concurrent_tasks"`
	PrioritizeOverRecommended bool                                  `json:"prioritize_over_recommended"`
	Persisted                 bool                                  `json:"persisted"`
	Editable                  bool                                  `json:"editable"`
	ResolutionStatus          service.RuntimeConfigResolutionStatus `json:"resolution_status"`
	ResolutionMessage         string                                `json:"resolution_message,omitempty"`
}

type UpdateUserRuntimePreferenceRequest struct {
	RuntimeID                 *string `json:"runtime_id"`
	Model                     *string `json:"model"`
	ThinkingLevel             *string `json:"thinking_level"`
	ServiceTier               *string `json:"service_tier"`
	MaxConcurrentTasks        *int32  `json:"max_concurrent_tasks"`
	PrioritizeOverRecommended *bool   `json:"prioritize_over_recommended"`
}

func (h *Handler) GetUserRuntimePreference(w http.ResponseWriter, r *http.Request) {
	if isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, humanActorOnlyMessage)
		return
	}
	workspaceID := h.resolveWorkspaceID(r)
	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return
	}
	workspaceUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace_id")
	if !ok {
		return
	}

	resp, err := h.buildUserRuntimePreferenceResponse(r.Context(), workspaceUUID, member.UserID)
	if err != nil {
		slog.Warn("get user runtime preference failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to load runtime preference")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) UpdateUserRuntimePreference(w http.ResponseWriter, r *http.Request) {
	if isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, humanActorOnlyMessage)
		return
	}
	workspaceID := h.resolveWorkspaceID(r)
	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return
	}
	workspaceUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace_id")
	if !ok {
		return
	}

	var req UpdateUserRuntimePreferenceRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.MaxConcurrentTasks != nil && *req.MaxConcurrentTasks != 0 {
		if err := validateAgentMaxConcurrentTasks(*req.MaxConcurrentTasks); err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	var requestedRuntimeUUID pgtype.UUID
	if req.RuntimeID != nil && *req.RuntimeID != "" {
		parsedRT, ok := parseUUIDOrBadRequest(w, *req.RuntimeID, "runtime_id")
		if !ok {
			return
		}
		requestedRuntimeUUID = parsedRT
	}

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		slog.Warn("begin user runtime preference tx failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to save runtime preference")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	if err := qtx.LockUserRuntimePreference(r.Context(), db.LockUserRuntimePreferenceParams{
		WorkspaceID: workspaceUUID,
		UserID:      member.UserID,
	}); err != nil {
		slog.Warn("lock user runtime preference failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to save runtime preference")
		return
	}
	if _, err := qtx.LockActiveMember(r.Context(), db.LockActiveMemberParams{
		WorkspaceID: workspaceUUID,
		UserID:      member.UserID,
	}); err != nil {
		writeError(w, http.StatusForbidden, "workspace membership is required")
		return
	}

	existing, err := qtx.GetUserRuntimePreference(r.Context(), db.GetUserRuntimePreferenceParams{
		WorkspaceID: workspaceUUID,
		UserID:      member.UserID,
	})
	hasExisting := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		slog.Warn("load user runtime preference failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to load runtime preference")
		return
	}

	nextPrioritize := false
	nextMaxConcurrent := int32(0)
	nextRuntimeID := pgtype.UUID{}
	var nextModel, nextThinking, nextTier string
	if hasExisting {
		nextPrioritize = existing.PrioritizeOverRecommended
		nextMaxConcurrent = existing.MaxConcurrentTasks
		nextRuntimeID = existing.RuntimeID
		nextModel = existing.Model
		nextThinking = existing.ThinkingLevel
		nextTier = existing.ServiceTier
	}

	if req.PrioritizeOverRecommended != nil {
		nextPrioritize = *req.PrioritizeOverRecommended
	}
	if req.MaxConcurrentTasks != nil {
		nextMaxConcurrent = *req.MaxConcurrentTasks
	}

	var targetRT db.AgentRuntime
	hasTargetRT := false
	if req.RuntimeID != nil {
		if *req.RuntimeID == "" {
			nextRuntimeID = pgtype.UUID{}
			nextModel, nextThinking, nextTier = "", "", ""
		} else {
			rt, err := qtx.GetAgentRuntimeForWorkspace(r.Context(), db.GetAgentRuntimeForWorkspaceParams{
				ID:          requestedRuntimeUUID,
				WorkspaceID: workspaceUUID,
			})
			if err != nil {
				writeError(w, http.StatusBadRequest, "invalid runtime_id")
				return
			}
			if rt.Provider == "qoder_cloud" {
				writeError(w, http.StatusBadRequest, "qoder_cloud runtime cannot be set as workspace runtime preference")
				return
			}
			if !rt.OwnerID.Valid || rt.OwnerID != member.UserID {
				writeError(w, http.StatusForbidden, "runtime preference must use a runtime owned by the current user")
				return
			}
			runtimeChanged := !existing.RuntimeID.Valid || existing.RuntimeID.Bytes != rt.ID.Bytes
			if runtimeChanged {
				nextModel, nextThinking, nextTier = "", "", ""
			}
			nextRuntimeID = rt.ID
			targetRT = rt
			hasTargetRT = true
		}
	} else if nextRuntimeID.Valid {
		rt, err := qtx.GetAgentRuntimeForWorkspace(r.Context(), db.GetAgentRuntimeForWorkspaceParams{
			ID:          nextRuntimeID,
			WorkspaceID: workspaceUUID,
		})
		if err != nil || rt.Provider == "qoder_cloud" || !rt.OwnerID.Valid || rt.OwnerID != member.UserID {
			if req.Model != nil || req.ThinkingLevel != nil || req.ServiceTier != nil {
				writeError(w, http.StatusBadRequest, "saved preferred runtime is unavailable; please select a runtime first")
				return
			}
			nextRuntimeID = pgtype.UUID{}
			nextModel, nextThinking, nextTier = "", "", ""
		} else {
			targetRT = rt
			hasTargetRT = true
		}
	}

	if req.Model != nil {
		nextModel = *req.Model
	}
	if req.ThinkingLevel != nil {
		nextThinking = *req.ThinkingLevel
	}
	if req.ServiceTier != nil {
		nextTier = *req.ServiceTier
	}

	if !nextRuntimeID.Valid && (nextModel != "" || nextThinking != "" || nextTier != "") {
		selectable, err := h.listSelectablePreferenceRuntimesOn(r.Context(), qtx, workspaceUUID, member.UserID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to load available runtimes")
			return
		}
		defaultRT, ok := service.PickDefaultPreferenceRuntime(selectable)
		if !ok {
			writeError(w, http.StatusBadRequest, "no available runtime to pin model settings")
			return
		}
		nextRuntimeID = defaultRT.ID
		targetRT = defaultRT
		hasTargetRT = true
	}

	if hasTargetRT {
		if !agent.IsKnownThinkingValue(targetRT.Provider, nextThinking) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("thinking_level %q is not a recognised value for runtime %q", nextThinking, targetRT.Provider))
			return
		}
		if !agent.IsKnownServiceTier(targetRT.Provider, nextTier) {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("service_tier %q is not a recognised value for runtime %q", nextTier, targetRT.Provider))
			return
		}
		if catalog := h.liveRuntimeModels(); catalog != nil {
			liveIDs, liveKnown := catalog.LiveModelIDs(r.Context(), uuidToString(targetRT.ID))
			if service.ModelMissingFromLiveCatalog(nextModel, liveIDs, liveKnown) {
				writeRuntimeConfigResolutionStatus(
					w,
					service.RuntimeConfigResolutionModelUnavailable,
					service.ModelUnavailableMessage(nextModel),
				)
				return
			}
		}
	}

	if _, err := qtx.UpsertUserRuntimePreference(r.Context(), db.UpsertUserRuntimePreferenceParams{
		WorkspaceID:               workspaceUUID,
		UserID:                    member.UserID,
		RuntimeID:                 nextRuntimeID,
		Model:                     nextModel,
		ThinkingLevel:             nextThinking,
		ServiceTier:               nextTier,
		MaxConcurrentTasks:        nextMaxConcurrent,
		PrioritizeOverRecommended: nextPrioritize,
	}); err != nil {
		slog.Warn("upsert user runtime preference failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to save runtime preference")
		return
	}

	resp, err := h.buildUserRuntimePreferenceResponseOn(r.Context(), qtx, workspaceUUID, member.UserID)
	if err != nil {
		slog.Warn("reload user runtime preference failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to load runtime preference")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		slog.Warn("commit user runtime preference failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to save runtime preference")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) ResetUserRuntimePreference(w http.ResponseWriter, r *http.Request) {
	if isMachineCredentialActor(r) {
		writeError(w, http.StatusForbidden, humanActorOnlyMessage)
		return
	}
	workspaceID := h.resolveWorkspaceID(r)
	member, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return
	}
	workspaceUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace_id")
	if !ok {
		return
	}

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		slog.Warn("begin reset user runtime preference tx failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to reset runtime preference")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	if err := qtx.LockUserRuntimePreference(r.Context(), db.LockUserRuntimePreferenceParams{
		WorkspaceID: workspaceUUID,
		UserID:      member.UserID,
	}); err != nil {
		slog.Warn("lock reset user runtime preference failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to reset runtime preference")
		return
	}
	if _, err := qtx.LockActiveMember(r.Context(), db.LockActiveMemberParams{
		WorkspaceID: workspaceUUID,
		UserID:      member.UserID,
	}); err != nil {
		writeError(w, http.StatusForbidden, "workspace membership is required")
		return
	}

	if err := qtx.DeleteUserRuntimePreference(r.Context(), db.DeleteUserRuntimePreferenceParams{
		WorkspaceID: workspaceUUID,
		UserID:      member.UserID,
	}); err != nil {
		slog.Warn("delete user runtime preference failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to reset runtime preference")
		return
	}

	resp, err := h.buildUserRuntimePreferenceResponseOn(r.Context(), qtx, workspaceUUID, member.UserID)
	if err != nil {
		slog.Warn("reload user runtime preference after reset failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to load runtime preference")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		slog.Warn("commit reset user runtime preference failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to reset runtime preference")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) buildUserRuntimePreferenceResponse(
	ctx context.Context,
	workspaceUUID pgtype.UUID,
	userID pgtype.UUID,
) (UserRuntimePreferenceResponse, error) {
	return h.buildUserRuntimePreferenceResponseOn(ctx, h.Queries, workspaceUUID, userID)
}

func (h *Handler) buildUserRuntimePreferenceResponseOn(
	ctx context.Context,
	q *db.Queries,
	workspaceUUID pgtype.UUID,
	userID pgtype.UUID,
) (UserRuntimePreferenceResponse, error) {
	pref, err := q.GetUserRuntimePreference(ctx, db.GetUserRuntimePreferenceParams{
		WorkspaceID: workspaceUUID,
		UserID:      userID,
	})
	hasPref := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return UserRuntimePreferenceResponse{}, err
	}

	selectable, err := h.listSelectablePreferenceRuntimesOn(ctx, q, workspaceUUID, userID)
	if err != nil {
		return UserRuntimePreferenceResponse{}, err
	}
	editable := len(selectable) > 0

	resp := UserRuntimePreferenceResponse{
		Persisted: hasPref,
		Editable:  editable,
	}
	if hasPref {
		resp.Model = pref.Model
		resp.ThinkingLevel = pref.ThinkingLevel
		resp.ServiceTier = pref.ServiceTier
		resp.MaxConcurrentTasks = pref.MaxConcurrentTasks
		resp.PrioritizeOverRecommended = pref.PrioritizeOverRecommended
	}

	if hasPref && pref.RuntimeID.Valid {
		rt, rtErr := q.GetAgentRuntimeForWorkspace(ctx, db.GetAgentRuntimeForWorkspaceParams{
			ID:          pref.RuntimeID,
			WorkspaceID: workspaceUUID,
		})
		id := uuidToString(pref.RuntimeID)
		resp.RuntimeID = &id
		if rtErr != nil || rt.Provider == "qoder_cloud" || !rt.OwnerID.Valid || rt.OwnerID != userID {
			resp.ResolutionStatus = service.RuntimeConfigResolutionRuntimeUnavailable
			resp.ResolutionMessage = service.RuntimeConfigResolutionMessage(resp.ResolutionStatus)
			return resp, nil
		}
		if rt.Status != "online" {
			resp.ResolutionStatus = service.RuntimeConfigResolutionRuntimeOffline
			resp.ResolutionMessage = service.RuntimeConfigResolutionMessage(resp.ResolutionStatus)
			return resp, nil
		}
		if catalog := h.liveRuntimeModels(); catalog != nil {
			ids, known := catalog.LiveModelIDs(ctx, id)
			if service.ModelMissingFromLiveCatalog(pref.Model, ids, known) {
				resp.ResolutionStatus = service.RuntimeConfigResolutionModelUnavailable
				resp.ResolutionMessage = service.ModelUnavailableMessage(pref.Model)
				return resp, nil
			}
		}
		resp.ResolutionStatus = service.RuntimeConfigResolutionReady
		return resp, nil
	}

	if defaultRT, ok := service.PickDefaultPreferenceRuntime(selectable); ok {
		id := uuidToString(defaultRT.ID)
		resp.RuntimeID = &id
		if defaultRT.Status == "online" {
			resp.ResolutionStatus = service.RuntimeConfigResolutionReady
		} else {
			resp.ResolutionStatus = service.RuntimeConfigResolutionRuntimeOffline
			resp.ResolutionMessage = service.RuntimeConfigResolutionMessage(resp.ResolutionStatus)
		}
		return resp, nil
	}

	resp.ResolutionStatus = service.RuntimeConfigResolutionNoUserRuntime
	resp.ResolutionMessage = service.RuntimeConfigResolutionMessage(resp.ResolutionStatus)
	return resp, nil
}

func (h *Handler) listSelectablePreferenceRuntimesOn(
	ctx context.Context,
	q *db.Queries,
	workspaceUUID pgtype.UUID,
	userID pgtype.UUID,
) ([]db.AgentRuntime, error) {
	owned, err := q.ListAgentRuntimesByOwner(ctx, db.ListAgentRuntimesByOwnerParams{
		WorkspaceID: workspaceUUID,
		OwnerID:     userID,
	})
	if err != nil {
		return nil, err
	}
	selectable := make([]db.AgentRuntime, 0, len(owned))
	for _, rt := range owned {
		if rt.Provider == "qoder_cloud" {
			continue
		}
		selectable = append(selectable, rt)
	}
	return selectable, nil
}
