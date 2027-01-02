package handler

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/featureflags"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Per-user view-bar preferences (hidden items + order) for one surface
// container. The prefs document is client-owned and opaque here beyond
// being a JSON object; item ids inside are "builtin:<key>" / "view:<uuid>".

// resolvePreferenceScope validates scope params and backfills scope_id so
// the composite key never carries NULL: workspace scope uses the workspace
// id, my, both sidebar scopes and the All Projects page the user id, project
// scope the project id (validated).
func (h *Handler) resolvePreferenceScope(
	w http.ResponseWriter, r *http.Request,
	wsUUID pgtype.UUID, userID string, scopeType, rawScopeID string,
) (pgtype.UUID, bool) {
	switch scopeType {
	case sidebarProjects:
		// Installed clients still render the sidebar on multica_v1 alone,
		// even after a new_layout rollback. Keep their own list writable.
		flags := h.evaluateWorkspaceFeatureFlags(r.Context(), uuidToString(wsUUID), userID)
		if !flags[featureflags.NewLayout] && !flags[featureflags.MulticaV1] {
			writeErrorCode(w, http.StatusForbidden, "feature_disabled", "the project sidebar is not enabled for this workspace")
			return pgtype.UUID{}, false
		}
		member, err := h.getWorkspaceMember(r.Context(), userID, uuidToString(wsUUID))
		if err != nil || member.Role == "guest" {
			writeError(w, http.StatusForbidden, "members only")
			return pgtype.UUID{}, false
		}
		return parseUUID(userID), true
	case "workspace":
		return wsUUID, true
	case "my", "sidebar", "sidebar_projects", "projects_page", "v1_sidebar":
		return parseUUID(userID), true
	case "project":
		if rawScopeID == "" {
			writeError(w, http.StatusBadRequest, "scope_id is required for project scope")
			return pgtype.UUID{}, false
		}
		projUUID, ok := parseUUIDOrBadRequest(w, rawScopeID, "scope_id")
		if !ok {
			return pgtype.UUID{}, false
		}
		if _, err := h.Queries.GetProjectInWorkspace(r.Context(), db.GetProjectInWorkspaceParams{
			ID: projUUID, WorkspaceID: wsUUID,
		}); err != nil {
			writeError(w, http.StatusNotFound, "project not found")
			return pgtype.UUID{}, false
		}
		if !h.requireProjectVisible(w, r, uuidToString(wsUUID), projUUID, http.StatusNotFound, "project not found") {
			return pgtype.UUID{}, false
		}
		return projUUID, true
	default:
		writeError(w, http.StatusBadRequest, "invalid scope_type")
		return pgtype.UUID{}, false
	}
}

type IssueViewPreferenceResponse struct {
	ScopeType string          `json:"scope_type"`
	ScopeID   *string         `json:"scope_id"`
	Prefs     json.RawMessage `json:"prefs"`
	UpdatedAt string          `json:"updated_at"`
}

func (h *Handler) GetIssueViewPreference(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, h.resolveWorkspaceID(r), "workspace id")
	if !ok {
		return
	}
	scopeType := r.URL.Query().Get("scope_type")
	scopeID, ok := h.resolvePreferenceScope(w, r, wsUUID, userID, scopeType, r.URL.Query().Get("scope_id"))
	if !ok {
		return
	}

	pref, err := h.Queries.GetIssueViewPreference(r.Context(), db.GetIssueViewPreferenceParams{
		WorkspaceID: wsUUID,
		UserID:      parseUUID(userID),
		ScopeType:   scopeType,
		ScopeID:     scopeID,
	})
	if scopeType == sidebarProjects && errors.Is(err, pgx.ErrNoRows) {
		pref, err = h.writeSidebar(r.Context(), wsUUID, scopeID, nil)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to initialize project sidebar")
			return
		}
	}
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			// No row yet — an empty document, not an error.
			writeJSON(w, http.StatusOK, IssueViewPreferenceResponse{
				ScopeType: scopeType,
				ScopeID:   uuidToPtr(scopeID),
				Prefs:     json.RawMessage("{}"),
			})
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load preference")
		return
	}
	writeJSON(w, http.StatusOK, IssueViewPreferenceResponse{
		ScopeType: pref.ScopeType,
		ScopeID:   uuidToPtr(pref.ScopeID),
		Prefs:     json.RawMessage(pref.Prefs),
		UpdatedAt: timestampToString(pref.UpdatedAt),
	})
}

type PutIssueViewPreferenceRequest struct {
	ScopeType string          `json:"scope_type"`
	ScopeID   *string         `json:"scope_id"`
	Prefs     json.RawMessage `json:"prefs"`
	// ChangedKeys names the top-level keys this write changed; the rest of the
	// saved document stays. Absent (older clients), Prefs replaces all of it.
	// The project list merges by its own rule and ignores it.
	ChangedKeys []string `json:"changed_keys"`
}

func (h *Handler) PutIssueViewPreference(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	wsUUID, ok := parseUUIDOrBadRequest(w, h.resolveWorkspaceID(r), "workspace id")
	if !ok {
		return
	}
	var req PutIssueViewPreferenceRequest
	r.Body = http.MaxBytesReader(w, r.Body, issueViewBodyMaxBytes)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	rawScopeID := ""
	if req.ScopeID != nil {
		rawScopeID = *req.ScopeID
	}
	scopeID, ok := h.resolvePreferenceScope(w, r, wsUUID, userID, req.ScopeType, rawScopeID)
	if !ok {
		return
	}
	if len(req.Prefs) == 0 {
		req.Prefs = json.RawMessage("{}")
	}
	if !isJSONObject(req.Prefs) {
		writeError(w, http.StatusBadRequest, "prefs must be a JSON object")
		return
	}

	var pref db.IssueViewPreference
	var err error
	if req.ScopeType == sidebarProjects {
		pref, err = h.writeSidebar(r.Context(), wsUUID, scopeID, req.Prefs)
	} else {
		pref, err = h.Queries.UpsertIssueViewPreference(r.Context(), db.UpsertIssueViewPreferenceParams{
			WorkspaceID: wsUUID,
			UserID:      parseUUID(userID),
			ScopeType:   req.ScopeType,
			ScopeID:     scopeID,
			Prefs:       req.Prefs,
			ChangedKeys: req.ChangedKeys,
		})
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to save preference")
		return
	}
	h.publishPreference(wsUUID, userID, pref.ScopeType, pref.ScopeID)
	writeJSON(w, http.StatusOK, IssueViewPreferenceResponse{
		ScopeType: pref.ScopeType,
		ScopeID:   uuidToPtr(pref.ScopeID),
		Prefs:     json.RawMessage(pref.Prefs),
		UpdatedAt: timestampToString(pref.UpdatedAt),
	})
}

func (h *Handler) publishPreference(wsUUID pgtype.UUID, userID, scope string, id pgtype.UUID) {
	h.Bus.Publish(events.Event{
		Type:                protocol.EventIssueViewPreferenceChanged,
		WorkspaceID:         uuidToString(wsUUID),
		ActorType:           "member",
		ActorID:             userID,
		MemberPrivateUserID: userID,
		Payload: map[string]any{
			"scope_type": scope,
			"scope_id":   uuidToPtr(id),
		},
	})
}
