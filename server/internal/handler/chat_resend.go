package handler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/storage"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// chatResendCopyTimeout bounds the copying a send waits for. It must stay well
// under the hour after which recorded copies are reclaimed.
var chatResendCopyTimeout = 5 * time.Minute

// copyChatResendAttachments stores a copy of every file on the message being
// resent. An attachment belongs to one message, so the new message needs its
// own. Only the objects are written here: the send transaction creates the
// rows, so a send that fails leaves nothing that counts toward storage.
//
// Each object is recorded before it is stored, in the same table sub-issue
// captures use, and the send transaction removes the records when it creates
// the rows. Whatever keeps that transaction from committing, the records
// outlive it and CleanupSourceContextObjectIntents deletes the objects. Nothing
// is deleted here, because a commit that returned an error may have succeeded.
//
// The caller has already gated the session. On failure the response is written.
func (h *Handler) copyChatResendAttachments(w http.ResponseWriter, r *http.Request, session db.ChatSession, userID, messageID string) (service.ChatResendCopies, bool) {
	var none service.ChatResendCopies
	sourceID, ok := parseUUIDOrBadRequest(w, messageID, "resend_message_id")
	if !ok {
		return none, false
	}
	source, err := h.Queries.GetVisibleChatMessageInSession(r.Context(), db.GetVisibleChatMessageInSessionParams{
		ID: sourceID, ChatSessionID: session.ID,
	})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && source.Role != "user") {
		writeErrorCode(w, http.StatusConflict, "resend_message_unavailable", "the message to resend is not available in this chat")
		return none, false
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load the message to resend")
		return none, false
	}
	files, err := h.Queries.ListAttachmentsByChatMessage(r.Context(), db.ListAttachmentsByChatMessageParams{
		ChatMessageID: source.ID, WorkspaceID: session.WorkspaceID,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load the files to resend")
		return none, false
	}
	if len(files) == 0 {
		return none, true
	}

	workspaceID := uuidToString(session.WorkspaceID)
	var size int64
	for _, file := range files {
		// A file can also belong to an issue the sender has since lost access
		// to. The copy would not carry that restriction.
		if !h.requireAttachmentVisible(w, r, workspaceID, file) {
			return none, false
		}
		size += file.SizeBytes
	}
	uploader, ok := h.Storage.(sourceContextStreamUploader)
	if !ok {
		writeFeatureDisabled(w, "file_upload_not_configured", "file upload not configured")
		return none, false
	}
	if err := h.storageQuota().Admit(r.Context(), session.WorkspaceID, size, service.StorageSourceUpload); err != nil {
		if !writeStorageLimitReached(w, err, !h.isGuest(r, workspaceID, userID)) {
			writeError(w, http.StatusInternalServerError, "failed to check attachment storage")
		}
		return none, false
	}

	ctx, cancel := context.WithTimeout(r.Context(), chatResendCopyTimeout)
	defer cancel()
	copies := service.ChatResendCopies{BatchID: dbid.NewV7()}
	for _, file := range files {
		c, err := h.copyStoredAttachment(ctx, uploader, session.WorkspaceID, copies.BatchID, file)
		if err != nil {
			slog.Warn("chat resend: copy attachment failed", append(logger.RequestAttrs(r), "attachment_id", uuidToString(file.ID), "error", err)...)
			writeErrorCode(w, http.StatusBadGateway, "resend_attachment_copy_failed", "failed to copy the files to resend")
			return none, false
		}
		copies.Files = append(copies.Files, c)
	}
	return copies, true
}

func (h *Handler) copyStoredAttachment(ctx context.Context, uploader sourceContextStreamUploader, workspaceID, batchID pgtype.UUID, file db.Attachment) (service.ChatAttachmentCopy, error) {
	id := dbid.NewV7()
	key := fmt.Sprintf("workspaces/%s/%s%s", uuidToString(workspaceID), uuidToString(id), storage.KeyExt(file.Filename))
	c := service.ChatAttachmentCopy{Source: file, ID: id, URL: h.Storage.ObjectURL(key)}
	reader, err := h.Storage.GetReader(ctx, h.Storage.KeyFromURL(file.Url))
	if err != nil {
		return c, err
	}
	defer reader.Close()
	if _, err := h.Queries.RecordSourceContextObjectIntent(ctx, db.RecordSourceContextObjectIntentParams{
		StorageKey: key, WorkspaceID: workspaceID, SourceContextID: batchID, AttachmentID: id, ObjectUrl: c.URL,
	}); err != nil {
		return c, fmt.Errorf("record stored copy: %w", err)
	}
	if _, err := uploader.UploadStream(ctx, key, reader, file.SizeBytes, file.ContentType, file.Filename); err != nil {
		return c, err
	}
	// An upload that finished late is still late: the send that follows uses
	// the request's own context and would go through.
	return c, ctx.Err()
}
