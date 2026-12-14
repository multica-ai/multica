package handler

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/integrations/googledrive"
	"github.com/multica-ai/multica/server/internal/middleware"
)

func (h *Handler) GoogleDriveStatus(w http.ResponseWriter, r *http.Request) {
	if h.GoogleDrive == nil {
		writeJSON(w, http.StatusOK, googledrive.WorkspaceConnection{})
		return
	}
	workspaceID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace ID")
	if !ok {
		return
	}
	connection, err := h.GoogleDrive.Status(r.Context(), workspaceID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "could not load the Google Drive connection")
		return
	}
	if member, ok := middleware.MemberFromContext(r.Context()); !ok || (member.Role != "owner" && member.Role != "admin") {
		connection.AccountEmail = ""
	}
	writeJSON(w, http.StatusOK, connection)
}

func (h *Handler) BeginGoogleDriveConnection(w http.ResponseWriter, r *http.Request) {
	if h.GoogleDrive == nil {
		writeError(w, http.StatusServiceUnavailable, "Google Drive is unavailable on this deployment")
		return
	}
	workspaceID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace ID")
	if !ok {
		return
	}
	userID, ok := parseUUIDOrBadRequest(w, requestUserID(r), "user ID")
	if !ok {
		return
	}
	var input struct {
		Folder string `json:"folder"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid Google Drive connection request")
		return
	}
	location, err := h.GoogleDrive.Begin(r.Context(), workspaceID, userID, input.Folder)
	if err != nil {
		writeGoogleDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"authorization_url": location})
}

func (h *Handler) CompleteGoogleDriveConnection(w http.ResponseWriter, r *http.Request) {
	if h.GoogleDrive == nil {
		writeError(w, http.StatusServiceUnavailable, "Google Drive is unavailable on this deployment")
		return
	}
	workspaceID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace ID")
	if !ok {
		return
	}
	userID, ok := parseUUIDOrBadRequest(w, requestUserID(r), "user ID")
	if !ok {
		return
	}
	var input struct {
		State string `json:"state"`
		Code  string `json:"code"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8192)).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid Google Drive authorization response")
		return
	}
	connection, err := h.GoogleDrive.Complete(r.Context(), workspaceID, userID, input.State, input.Code)
	if err != nil {
		writeGoogleDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, connection)
}

func (h *Handler) DisconnectGoogleDrive(w http.ResponseWriter, r *http.Request) {
	if h.GoogleDrive == nil {
		writeError(w, http.StatusServiceUnavailable, "Google Drive is unavailable on this deployment")
		return
	}
	workspaceID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace ID")
	if !ok {
		return
	}
	if err := h.GoogleDrive.Disconnect(r.Context(), workspaceID); err != nil {
		writeError(w, http.StatusInternalServerError, "could not disconnect Google Drive")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) ApplyGoogleDriveSharing(w http.ResponseWriter, r *http.Request) {
	if h.GoogleDrive == nil {
		writeError(w, http.StatusServiceUnavailable, "Google Drive is unavailable on this deployment")
		return
	}
	workspaceID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "id"), "workspace ID")
	if !ok {
		return
	}
	actorID, ok := parseUUIDOrBadRequest(w, requestUserID(r), "user ID")
	if !ok {
		return
	}
	var input struct {
		Mode   string `json:"mode"`
		RootID string `json:"root_folder_id"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&input); err != nil {
		writeError(w, http.StatusBadRequest, "invalid Google Drive sharing request")
		return
	}
	result, err := h.GoogleDrive.ApplySharing(r.Context(), workspaceID, actorID, input.RootID, input.Mode)
	if err != nil {
		writeGoogleDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func writeGoogleDriveError(w http.ResponseWriter, err error) {
	if errors.Is(err, googledrive.ErrProvisionProjectFolder) {
		writeError(w, http.StatusBadGateway, googledrive.ErrProvisionProjectFolder.Error())
		return
	}
	if errors.Is(err, googledrive.ErrProjectRequestConflict) || errors.Is(err, googledrive.ErrNotConnected) ||
		errors.Is(err, googledrive.ErrReauthorizationRequired) || errors.Is(err, googledrive.ErrShareConnection) ||
		errors.Is(err, googledrive.ErrShareBusy) {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	for _, inputError := range []error{googledrive.ErrInvalidFolderID, googledrive.ErrExpiredConnectionAttempt, googledrive.ErrAuthorization, googledrive.ErrFolderAccess, googledrive.ErrShareMode, googledrive.ErrSharePolicy} {
		if errors.Is(err, inputError) {
			writeError(w, http.StatusBadRequest, inputError.Error())
			return
		}
	}
	writeError(w, http.StatusInternalServerError, "could not connect Google Drive")
}
