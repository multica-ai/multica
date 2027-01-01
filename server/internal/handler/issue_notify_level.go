package handler

import (
	"encoding/json"
	"io"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// The owner is always the authenticated human, including for an authorized
// task token. Never take a recipient from the request body or the assignee.
func (h *Handler) validateIssueNotifyLevel(w http.ResponseWriter, r *http.Request, workspaceID pgtype.UUID, level *string) bool {
	if level == nil {
		return true
	}
	if !protocol.ValidIssueNotifyLevel(*level) {
		writeError(w, http.StatusBadRequest, "notify_level must be default, all, mentions or mute")
		return false
	}
	return h.requireInboxOwnerAccess(w, r, requestUserID(r), workspaceID)
}

func (h *Handler) IssueNotifyLevel(w http.ResponseWriter, r *http.Request) {
	issue, ok := h.loadIssueForUserWithDescription(w, r, chi.URLParam(r, "id"), false)
	if !ok {
		return
	}
	userID := requestUserID(r)
	if !h.requireInboxOwnerAccess(w, r, userID, issue.WorkspaceID) {
		return
	}
	uid, ok := parseUUIDOrBadRequest(w, userID, "user_id")
	if !ok {
		return
	}
	var body struct {
		Level string `json:"notify_level"`
	}
	var err error
	if r.Method == http.MethodGet {
		body.Level, err = h.Queries.GetIssueNotificationLevel(r.Context(), db.GetIssueNotificationLevelParams{
			WorkspaceID: issue.WorkspaceID, IssueID: issue.ID, UserID: uid,
		})
	} else {
		data, readErr := io.ReadAll(http.MaxBytesReader(w, r.Body, 1024))
		var fields map[string]string
		if readErr != nil || rejectDuplicateJSONKeys(data) != nil || json.Unmarshal(data, &fields) != nil ||
			len(fields) != 1 || !protocol.ValidIssueNotifyLevel(fields["notify_level"]) {
			writeError(w, http.StatusBadRequest, "notify_level must be default, all, mentions or mute")
			return
		}
		body.Level = fields["notify_level"]
		if body.Level == "default" {
			err = h.Queries.ResetIssueNotificationLevel(r.Context(), db.ResetIssueNotificationLevelParams{
				WorkspaceID: issue.WorkspaceID, IssueID: issue.ID, UserID: uid,
			})
		} else {
			var count int64
			count, err = h.Queries.SetIssueNotificationLevel(r.Context(), db.SetIssueNotificationLevelParams{
				WorkspaceID: issue.WorkspaceID, IssueID: issue.ID, UserID: uid, Level: body.Level,
			})
			if count == 0 && err == nil {
				writeError(w, http.StatusNotFound, "issue not found")
				return
			}
		}
		if err == nil {
			logAgentInboxWrite(r, "issue_notify_level", "issue_id", uuidToString(issue.ID), "notify_level", body.Level)
		}
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not access issue notification level")
		return
	}
	writeJSON(w, http.StatusOK, body)
}
