package handler

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	maxSkillGroupNameLen        = 64
	maxSkillGroupDescriptionLen = 200
	maxSkillGroupAssignBatch    = 500

	skillGroupNameTakenMessage = "a skill group with that name already exists"
)

var errSkillGroupNotFound = errors.New("skill group not found")

type SkillGroupResponse struct {
	ID          string  `json:"id"`
	WorkspaceID string  `json:"workspace_id"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Position    int32   `json:"position"`
	CreatedBy   *string `json:"created_by"`
	CreatedAt   string  `json:"created_at"`
	UpdatedAt   string  `json:"updated_at"`
}

type SkillGroupListResponse struct {
	Groups []SkillGroupResponse `json:"groups"`
}

type CreateSkillGroupRequest struct {
	Name        string `json:"name"`
	Description string `json:"description"`
}

type UpdateSkillGroupRequest struct {
	Name        *string `json:"name,omitempty"`
	Description *string `json:"description,omitempty"`
}

type ReorderSkillGroupsRequest struct {
	GroupIDs []string `json:"group_ids"`
}

type AssignSkillGroupRequest struct {
	SkillIDs []string `json:"skill_ids"`
	GroupID  *string  `json:"group_id"`
}

type AssignSkillGroupResponse struct {
	GroupID         *string  `json:"group_id"`
	UpdatedSkillIDs []string `json:"updated_skill_ids"`
}

func skillGroupToResponse(g db.SkillGroup) SkillGroupResponse {
	return SkillGroupResponse{
		ID:          uuidToString(g.ID),
		WorkspaceID: uuidToString(g.WorkspaceID),
		Name:        g.Name,
		Description: g.Description,
		Position:    g.Position,
		CreatedBy:   uuidToPtr(g.CreatedBy),
		CreatedAt:   timestampToString(g.CreatedAt),
		UpdatedAt:   timestampToString(g.UpdatedAt),
	}
}

func skillGroupsToResponse(groups []db.SkillGroup) []SkillGroupResponse {
	out := make([]SkillGroupResponse, len(groups))
	for i, g := range groups {
		out[i] = skillGroupToResponse(g)
	}
	return out
}

func validateSkillGroupName(raw string) (string, error) {
	clean := sanitizeNullBytes(raw)
	for _, r := range clean {
		if unicode.IsControl(r) {
			return "", errors.New("name cannot contain tabs, newlines, or control characters")
		}
	}
	name := strings.TrimSpace(clean)
	if name == "" {
		return "", errors.New("name is required")
	}
	if utf8.RuneCountInString(name) > maxSkillGroupNameLen {
		return "", errors.New("name must be 64 characters or fewer")
	}
	return name, nil
}

func validateSkillGroupDescription(raw string) (string, error) {
	desc := strings.TrimSpace(sanitizeNullBytes(raw))
	if utf8.RuneCountInString(desc) > maxSkillGroupDescriptionLen {
		return "", errors.New("description must be 200 characters or fewer")
	}
	return desc, nil
}

func parseOptionalSkillGroupID(w http.ResponseWriter, raw *string) (pgtype.UUID, bool) {
	if raw == nil {
		return pgtype.UUID{}, true
	}
	trimmed := strings.TrimSpace(*raw)
	if trimmed == "" {
		return pgtype.UUID{}, true
	}
	return parseUUIDOrBadRequest(w, trimmed, "group_id")
}

// computeSkillGroupOrder returns the deterministic full ordering for a
// workspace's groups given a caller-supplied prefix of group IDs. Duplicate or
// unknown IDs in requested are ignored, and any existing group omitted from
// requested (such as one created concurrently) is appended in its existing order.
func computeSkillGroupOrder(existing []db.SkillGroup, requested []pgtype.UUID) []pgtype.UUID {
	existingByID := make(map[[16]byte]pgtype.UUID, len(existing))
	for _, g := range existing {
		existingByID[g.ID.Bytes] = g.ID
	}
	seen := make(map[[16]byte]bool, len(existing))
	ordered := make([]pgtype.UUID, 0, len(existing))
	for _, id := range requested {
		if !id.Valid || seen[id.Bytes] {
			continue
		}
		if _, ok := existingByID[id.Bytes]; !ok {
			continue
		}
		seen[id.Bytes] = true
		ordered = append(ordered, id)
	}
	for _, g := range existing {
		if seen[g.ID.Bytes] {
			continue
		}
		seen[g.ID.Bytes] = true
		ordered = append(ordered, g.ID)
	}
	return ordered
}

// ListSkillGroups returns all custom skill groups in the workspace ordered by
// position. Skill counts are intentionally omitted so restricted skills never
// leak through workspace-wide group metadata; clients derive counts from their
// own access-filtered skill list.
func (h *Handler) ListSkillGroups(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	if _, ok := h.requireWorkspaceRole(w, r, workspaceID, "workspace not found", "owner", "admin", "member"); !ok {
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace_id")
	if !ok {
		return
	}
	groups, err := h.Queries.ListSkillGroupsByWorkspace(r.Context(), wsUUID)
	if err != nil {
		slog.Warn("ListSkillGroups failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to list skill groups")
		return
	}
	writeJSON(w, http.StatusOK, SkillGroupListResponse{Groups: skillGroupsToResponse(groups)})
}

func (h *Handler) CreateSkillGroup(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	if _, ok := h.requireWorkspaceRole(w, r, workspaceID, "workspace not found", "owner", "admin", "member"); !ok {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace_id")
	if !ok {
		return
	}
	creatorUUID, ok := parseUUIDOrBadRequest(w, userID, "user_id")
	if !ok {
		return
	}

	var req CreateSkillGroupRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	name, err := validateSkillGroupName(req.Name)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	desc, err := validateSkillGroupDescription(req.Description)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	if err := qtx.LockSkillGroupOrder(r.Context(), workspaceID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create skill group")
		return
	}
	group, err := qtx.CreateSkillGroup(r.Context(), db.CreateSkillGroupParams{
		WorkspaceID: wsUUID,
		Name:        name,
		Description: desc,
		CreatedBy:   creatorUUID,
	})
	if err != nil {
		if isUniqueViolation(err) {
			writeError(w, http.StatusConflict, skillGroupNameTakenMessage)
			return
		}
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "workspace not found")
			return
		}
		slog.Warn("CreateSkillGroup failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to create skill group")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit skill group creation")
		return
	}

	resp := skillGroupToResponse(group)
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	h.publish(protocol.EventSkillGroupCreated, workspaceID, actorType, actorID, map[string]any{"group": resp})
	writeJSON(w, http.StatusCreated, resp)
}

func (h *Handler) UpdateSkillGroup(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	if _, ok := h.requireWorkspaceRole(w, r, workspaceID, "workspace not found", "owner", "admin", "member"); !ok {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace_id")
	if !ok {
		return
	}
	idUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "skill group id")
	if !ok {
		return
	}

	var req UpdateSkillGroupRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if req.Name == nil && req.Description == nil {
		writeError(w, http.StatusBadRequest, "at least one field must be provided")
		return
	}

	params := db.UpdateSkillGroupParams{
		ID:          idUUID,
		WorkspaceID: wsUUID,
	}
	if req.Name != nil {
		name, err := validateSkillGroupName(*req.Name)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		params.Name = pgtype.Text{String: name, Valid: true}
	}
	if req.Description != nil {
		desc, err := validateSkillGroupDescription(*req.Description)
		if err != nil {
			writeError(w, http.StatusBadRequest, err.Error())
			return
		}
		params.Description = pgtype.Text{String: desc, Valid: true}
	}

	group, err := h.Queries.UpdateSkillGroup(r.Context(), params)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "skill group not found")
			return
		}
		if isUniqueViolation(err) {
			writeError(w, http.StatusConflict, skillGroupNameTakenMessage)
			return
		}
		slog.Warn("UpdateSkillGroup failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to update skill group")
		return
	}

	resp := skillGroupToResponse(group)
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	h.publish(protocol.EventSkillGroupUpdated, workspaceID, actorType, actorID, map[string]any{"group": resp})
	writeJSON(w, http.StatusOK, resp)
}

func (h *Handler) DeleteSkillGroup(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	if _, ok := h.requireWorkspaceRole(w, r, workspaceID, "workspace not found", "owner", "admin", "member"); !ok {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace_id")
	if !ok {
		return
	}
	idUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "skill group id")
	if !ok {
		return
	}

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	if _, err := qtx.DeleteSkillGroup(r.Context(), db.DeleteSkillGroupParams{
		ID:          idUUID,
		WorkspaceID: wsUUID,
	}); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "skill group not found")
			return
		}
		slog.Warn("DeleteSkillGroup failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to delete skill group")
		return
	}
	if err := qtx.ClearSkillGroupFromSkills(r.Context(), db.ClearSkillGroupFromSkillsParams{
		WorkspaceID: wsUUID,
		GroupID:     idUUID,
	}); err != nil {
		slog.Warn("ClearSkillGroupFromSkills failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to unassign skills from deleted group")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit skill group deletion")
		return
	}

	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	h.publish(protocol.EventSkillGroupDeleted, workspaceID, actorType, actorID, map[string]any{
		"group_id": uuidToString(idUUID),
	})
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) ReorderSkillGroups(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	if _, ok := h.requireWorkspaceRole(w, r, workspaceID, "workspace not found", "owner", "admin", "member"); !ok {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace_id")
	if !ok {
		return
	}

	var req ReorderSkillGroupsRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	requested := make([]pgtype.UUID, 0, len(req.GroupIDs))
	for _, rawID := range req.GroupIDs {
		id, ok := parseUUIDOrBadRequest(w, strings.TrimSpace(rawID), "group_ids")
		if !ok {
			return
		}
		requested = append(requested, id)
	}

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	if err := qtx.LockSkillGroupOrder(r.Context(), workspaceID); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to reorder skill groups")
		return
	}
	existing, err := qtx.ListSkillGroupsByWorkspace(r.Context(), wsUUID)
	if err != nil {
		slog.Warn("ListSkillGroupsByWorkspace failed during reorder", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to reorder skill groups")
		return
	}
	ordered := computeSkillGroupOrder(existing, requested)
	for pos, id := range ordered {
		if err := qtx.UpdateSkillGroupPosition(r.Context(), db.UpdateSkillGroupPositionParams{
			ID:          id,
			WorkspaceID: wsUUID,
			Position:    int32(pos),
		}); err != nil {
			slog.Warn("UpdateSkillGroupPosition failed", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to reorder skill groups")
			return
		}
	}
	updated, err := qtx.ListSkillGroupsByWorkspace(r.Context(), wsUUID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to reload skill groups")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit skill group order")
		return
	}

	orderedIDs := make([]string, len(ordered))
	for i, id := range ordered {
		orderedIDs[i] = uuidToString(id)
	}
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	h.publish(protocol.EventSkillGroupReordered, workspaceID, actorType, actorID, map[string]any{
		"group_ids": orderedIDs,
	})
	writeJSON(w, http.StatusOK, SkillGroupListResponse{Groups: skillGroupsToResponse(updated)})
}

// AssignSkillGroup moves one or more visible skills into a skill group (or back
// to ungrouped when group_id is null). Grouping is collaborative metadata rather
// than a skill content edit, so any non-guest member may organize skills they
// can view without bumping skill revision or updated_at.
func (h *Handler) AssignSkillGroup(w http.ResponseWriter, r *http.Request) {
	workspaceID := h.resolveWorkspaceID(r)
	if _, ok := h.requireWorkspaceRole(w, r, workspaceID, "workspace not found", "owner", "admin", "member"); !ok {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace_id")
	if !ok {
		return
	}

	var req AssignSkillGroupRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(req.SkillIDs) == 0 {
		writeError(w, http.StatusBadRequest, "skill_ids is required")
		return
	}
	if len(req.SkillIDs) > maxSkillGroupAssignBatch {
		writeError(w, http.StatusBadRequest, "too many skill_ids in a single request")
		return
	}

	skillUUIDs := make([]pgtype.UUID, 0, len(req.SkillIDs))
	seen := make(map[[16]byte]bool, len(req.SkillIDs))
	for _, rawID := range req.SkillIDs {
		id, err := util.ParseUUID(strings.TrimSpace(rawID))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid skill_id: "+rawID)
			return
		}
		if seen[id.Bytes] {
			continue
		}
		seen[id.Bytes] = true
		skillUUIDs = append(skillUUIDs, id)
	}

	groupUUID, ok := parseOptionalSkillGroupID(w, req.GroupID)
	if !ok {
		return
	}

	viewer, err := h.skillViewerFor(r, wsUUID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to resolve skill access")
		return
	}

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	if groupUUID.Valid {
		if _, err := qtx.LockSkillGroupInWorkspaceForShare(r.Context(), db.LockSkillGroupInWorkspaceForShareParams{
			ID:          groupUUID,
			WorkspaceID: wsUUID,
		}); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				writeError(w, http.StatusNotFound, "skill group not found")
				return
			}
			slog.Warn("LockSkillGroupInWorkspaceForShare failed", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to verify skill group")
			return
		}
	}

	skills, err := qtx.ListSkillsByIDs(r.Context(), db.ListSkillsByIDsParams{
		WorkspaceID: wsUUID,
		SkillIds:    skillUUIDs,
	})
	if err != nil {
		slog.Warn("ListSkillsByIDs failed during group assign", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to load skills")
		return
	}
	if len(skills) != len(skillUUIDs) {
		writeError(w, http.StatusNotFound, "skill not found")
		return
	}
	for _, s := range skills {
		if !viewer.canViewSkill(skillAccessOf(s)) {
			writeSkillAccessDenied(w)
			return
		}
	}

	var updatedIDs []pgtype.UUID
	if groupUUID.Valid {
		updatedIDs, err = qtx.AssignSkillsToGroup(r.Context(), db.AssignSkillsToGroupParams{
			GroupID:     groupUUID,
			WorkspaceID: wsUUID,
			SkillIds:    skillUUIDs,
		})
	} else {
		updatedIDs, err = qtx.UnassignSkillsFromGroup(r.Context(), db.UnassignSkillsFromGroupParams{
			WorkspaceID: wsUUID,
			SkillIds:    skillUUIDs,
		})
	}
	if err != nil {
		slog.Warn("AssignSkillGroup update failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to assign skill group")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit skill group assignment")
		return
	}

	updatedStrings := make([]string, len(updatedIDs))
	for i, id := range updatedIDs {
		updatedStrings[i] = uuidToString(id)
	}
	groupIDPtr := uuidToPtr(groupUUID)

	// Broadcast only group_id so restricted (visibility = "members") skills are
	// never named in workspace-wide realtime payloads. Clients refetch through
	// their access-filtered GET /api/skills endpoint.
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	h.publish(protocol.EventSkillGroupAssigned, workspaceID, actorType, actorID, map[string]any{
		"group_id": groupIDPtr,
	})
	writeJSON(w, http.StatusOK, AssignSkillGroupResponse{
		GroupID:         groupIDPtr,
		UpdatedSkillIDs: updatedStrings,
	})
}
