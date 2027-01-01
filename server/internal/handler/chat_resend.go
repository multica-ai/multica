package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/storage"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// copyChatResendAttachments stores a copy of every file on the message being
// resent. An attachment belongs to one message, so the new message needs its
// own. Only the objects are written here: the send transaction creates the
// rows, so a send that fails leaves nothing that counts toward storage.
//
// The caller has already gated the session. On failure the response is
// written and every object stored so far is removed.
func (h *Handler) copyChatResendAttachments(w http.ResponseWriter, r *http.Request, session db.ChatSession, userID, messageID string) ([]service.ChatAttachmentCopy, bool) {
	sourceID, ok := parseUUIDOrBadRequest(w, messageID, "resend_message_id")
	if !ok {
		return nil, false
	}
	source, err := h.Queries.GetVisibleChatMessageInSession(r.Context(), db.GetVisibleChatMessageInSessionParams{
		ID: sourceID, ChatSessionID: session.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && source.Role != "user") {
		writeErrorCode(w, http.StatusConflict, "resend_message_unavailable", "the message to resend is not available in this chat")
		return nil, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load the message to resend")
		return nil, false
	}
	files, err := h.Queries.ListAttachmentsByChatMessage(r.Context(), db.ListAttachmentsByChatMessageParams{
		ChatMessageID: source.ID, WorkspaceID: session.WorkspaceID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load the files to resend")
		return nil, false
	}
	if len(files) == 0 {
		return nil, true
	}

	uploader, ok := h.Storage.(sourceContextStreamUploader)
	if !ok {
		writeFeatureDisabled(w, "file_upload_not_configured", "file upload not configured")
		return nil, false
	}
	var size int64
	for _, file := range files {
		size += file.SizeBytes
	}
	if err := h.storageQuota().Admit(r.Context(), session.WorkspaceID, size, service.StorageSourceUpload); err != nil {
		workspaceID := uuidToString(session.WorkspaceID)
		if !writeStorageLimitReached(w, err, !h.isGuest(r, workspaceID, userID)) {
			writeError(w, http.StatusInternalServerError, "failed to check attachment storage")
		}
		return nil, false
	}

	copies := make([]service.ChatAttachmentCopy, 0, len(files))
	for _, file := range files {
		id := dbid.NewV7()
		key := fmt.Sprintf("workspaces/%s/%s%s", uuidToString(session.WorkspaceID), uuidToString(id), storage.KeyExt(file.Filename))
		// Recorded before the upload, so a failed one is cleaned up too.
		copies = append(copies, service.ChatAttachmentCopy{Source: file, ID: id, URL: h.Storage.ObjectURL(key)})
		if err := h.copyStoredAttachment(r.Context(), uploader, file, key); err != nil {
			h.discardUnusedChatCopies(r.Context(), session.WorkspaceID, copies)
			slog.Warn("chat resend: copy attachment failed", append(logger.RequestAttrs(r), "attachment_id", uuidToString(file.ID), "error", err)...)
			writeErrorCode(w, http.StatusBadGateway, "resend_attachment_copy_failed", "failed to copy the files to resend")
			return nil, false
		}
	}
	return copies, true
}

func (h *Handler) copyStoredAttachment(ctx context.Context, uploader sourceContextStreamUploader, file db.Attachment, key string) error {
	reader, err := h.Storage.GetReader(ctx, h.Storage.KeyFromURL(file.Url))
	if err != nil {
		return err
	}
	defer reader.Close()
	_, err = uploader.UploadStream(ctx, key, reader, file.SizeBytes, file.ContentType, file.Filename)
	return err
}

// discardUnusedChatCopies removes the copies no attachment row refers to. A
// failed commit can still have gone through, so the row decides, and a copy
// whose row cannot be read is kept.
func (h *Handler) discardUnusedChatCopies(ctx context.Context, workspaceID pgtype.UUID, copies []service.ChatAttachmentCopy) {
	// The request may have been cancelled, which is when this matters most.
	ctx = context.WithoutCancel(ctx)
	var unused []string
	for _, c := range copies {
		_, err := h.Queries.GetAttachment(ctx, db.GetAttachmentParams{ID: c.ID, WorkspaceID: workspaceID})
		if errors.Is(err, pgx.ErrNoRows) {
			unused = append(unused, c.URL)
		}
	}
	if err := h.deleteStoredObjects(ctx, h.storedObjectKeys(unused)); err != nil {
		slog.Error("chat resend: stored copies left behind", "error", err)
	}
}
