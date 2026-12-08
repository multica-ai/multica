package handler

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func (h *Handler) chatFolderScope(w http.ResponseWriter, r *http.Request) (workspace, owner pgtype.UUID, ok bool) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return workspace, owner, false
	}
	workspaceID := ctxWorkspaceID(r.Context())
	if !h.requireChatOwnerAccess(w, r, userID, workspaceID) {
		return workspace, owner, false
	}
	workspace, ok = parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	return workspace, parseUUID(userID), ok
}

func (h *Handler) ListChatFolders(w http.ResponseWriter, r *http.Request) {
	workspace, owner, ok := h.chatFolderScope(w, r)
	if !ok {
		return
	}
	folders, err := h.Queries.ListChatFolders(r.Context(), db.ListChatFoldersParams{WorkspaceID: workspace, CreatorID: owner})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list chat folders")
		return
	}
	writeJSON(w, http.StatusOK, folders)
}

func readChatFolderName(w http.ResponseWriter, r *http.Request) (string, bool) {
	var request struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return "", false
	}
	name := strings.TrimSpace(request.Name)
	if name == "" || utf8.RuneCountInString(name) > 100 {
		writeError(w, http.StatusBadRequest, "folder name must contain 1 to 100 characters")
		return "", false
	}
	return name, true
}

func (h *Handler) CreateChatFolder(w http.ResponseWriter, r *http.Request) {
	workspace, owner, ok := h.chatFolderScope(w, r)
	if !ok {
		return
	}
	name, ok := readChatFolderName(w, r)
	if !ok {
		return
	}
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback(ctx)
	queries := h.Queries.WithTx(tx)
	if _, err := queries.LockActiveChatFolderCreator(ctx, owner); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, http.StatusNotFound, "account not found")
		} else {
			writeError(w, http.StatusInternalServerError, "failed to lock account")
		}
		return
	}
	if !lockChatFolderWorkspace(w, r, queries, workspace) {
		return
	}
	folder, err := queries.CreateChatFolder(ctx, db.CreateChatFolderParams{WorkspaceID: workspace, CreatorID: owner, Name: name})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create chat folder")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit chat folder")
		return
	}
	writeJSON(w, http.StatusCreated, folder)
}

func (h *Handler) RenameChatFolder(w http.ResponseWriter, r *http.Request) {
	workspace, owner, ok := h.chatFolderScope(w, r)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "folderId"), "folder_id")
	if !ok {
		return
	}
	name, ok := readChatFolderName(w, r)
	if !ok {
		return
	}
	folder, err := h.Queries.RenameChatFolder(r.Context(), db.RenameChatFolderParams{ID: id, WorkspaceID: workspace, CreatorID: owner, Name: name})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		writeError(w, http.StatusNotFound, "chat folder not found")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "failed to rename chat folder")
	default:
		writeJSON(w, http.StatusOK, folder)
	}
}

func (h *Handler) DeleteChatFolder(w http.ResponseWriter, r *http.Request) {
	workspace, owner, ok := h.chatFolderScope(w, r)
	if !ok {
		return
	}
	id, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "folderId"), "folder_id")
	if !ok {
		return
	}
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback(ctx)
	queries := h.Queries.WithTx(tx)
	if !lockChatFolderWorkspace(w, r, queries, workspace) {
		return
	}
	// Delete conflicts with assignment's key share. The next statement
	// sees any assignments that committed before the folder was deleted.
	count, err := queries.DeleteChatFolder(ctx, db.DeleteChatFolderParams{ID: id, WorkspaceID: workspace, CreatorID: owner})
	switch {
	case err != nil:
		writeError(w, http.StatusInternalServerError, "failed to delete chat folder")
		return
	case count == 0:
		writeError(w, http.StatusNotFound, "chat folder not found")
		return
	}
	if err := queries.UnassignChatFolderSessions(ctx, db.UnassignChatFolderSessionsParams{
		FolderID: id, WorkspaceID: workspace, CreatorID: owner,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to unassign chat folder sessions")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit chat folder deletion")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func lockChatFolderWorkspace(w http.ResponseWriter, r *http.Request, queries *db.Queries, workspace pgtype.UUID) bool {
	_, err := queries.LockWorkspaceForChatSessionCreate(r.Context(), workspace)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		writeError(w, http.StatusNotFound, "workspace not found")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "failed to lock workspace")
	default:
		return true
	}
	return false
}

func lockChatFolder(w http.ResponseWriter, r *http.Request, queries *db.Queries, id, workspace, owner pgtype.UUID) bool {
	if !id.Valid {
		return true
	}
	_, err := queries.LockChatFolderForAssignment(r.Context(), db.LockChatFolderForAssignmentParams{
		ID: id, WorkspaceID: workspace, CreatorID: owner,
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		writeError(w, http.StatusNotFound, "chat folder not found")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "failed to lock chat folder")
	}
	return err == nil
}

func (h *Handler) SetChatSessionFolder(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	workspaceID := ctxWorkspaceID(r.Context())
	session, ok := h.gatePublicChatSessionForUser(w, r, userID, workspaceID, chi.URLParam(r, "sessionId"))
	if !ok {
		return
	}

	var request struct {
		FolderID json.RawMessage `json:"folder_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil || request.FolderID == nil {
		writeError(w, http.StatusBadRequest, "folder_id is required")
		return
	}
	var folder *string
	if err := json.Unmarshal(request.FolderID, &folder); err != nil {
		writeError(w, http.StatusBadRequest, "invalid folder_id")
		return
	}
	var folderID pgtype.UUID
	if folder != nil {
		folderID, ok = parseUUIDOrBadRequest(w, *folder, "folder_id")
		if !ok {
			return
		}
	}

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback(r.Context())
	queries := h.Queries.WithTx(tx)
	owner := parseUUID(userID)
	if !lockChatFolderWorkspace(w, r, queries, session.WorkspaceID) {
		return
	}
	if !lockChatFolder(w, r, queries, folderID, session.WorkspaceID, owner) {
		return
	}
	_, err = queries.AssignChatSessionFolder(r.Context(), db.AssignChatSessionFolderParams{
		ID: session.ID, WorkspaceID: session.WorkspaceID, CreatorID: owner, FolderID: folderID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "chat session not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to assign chat folder")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit chat folder assignment")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
