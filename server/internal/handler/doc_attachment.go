package handler

import (
	"context"
	"errors"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/projectaccess"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Draft uploads gain a document owner in CreateDoc's transaction. Uploads to
// an existing document are owned immediately, including if a later edit fails.
func (h *Handler) UploadDocAttachment(w http.ResponseWriter, r *http.Request) {
	userID, _, workspaceID, ok := h.docWorkspace(w, r)
	if !ok {
		return
	}
	member, err := h.getWorkspaceMember(r.Context(), userID, workspaceID)
	if err != nil || projectaccess.IsGuestRole(member.Role) {
		writeError(w, http.StatusForbidden, "doc files require workspace membership")
		return
	}
	err = parseUploadForm(w, r)
	if r.MultipartForm != nil {
		defer r.MultipartForm.RemoveAll()
	}
	if err != nil {
		var sizeErr *http.MaxBytesError
		if errors.As(err, &sizeErr) {
			writeError(w, http.StatusRequestEntityTooLarge, "file exceeds the 100 MiB upload limit")
		} else {
			writeError(w, http.StatusBadRequest, "invalid multipart form")
		}
		return
	}
	for _, field := range []string{"doc_id", "issue_id", "comment_id", "chat_session_id", "task_id"} {
		if r.FormValue(field) != "" {
			writeError(w, http.StatusBadRequest, "doc uploads cannot specify another attachment owner")
			return
		}
	}
	if id := chi.URLParam(r, "id"); id != "" {
		r.Form.Set("doc_id", id)
	}
	h.UploadFile(w, r)
}

// Serialize uploads with document deletion; the storage upload happens before
// this lock, so a document deleted in the meantime must refuse the row write.
func (h *Handler) withDocAttachmentLock(ctx context.Context, docID, workspaceID pgtype.UUID, write func(*db.Queries) error) error {
	tx, err := h.beginWakeupWrite(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	q := h.Queries.WithTx(tx)
	if _, err := q.GetDocForUpdate(ctx, db.GetDocForUpdateParams{ID: docID, WorkspaceID: workspaceID}); err != nil {
		return err
	}
	if err := write(q); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
