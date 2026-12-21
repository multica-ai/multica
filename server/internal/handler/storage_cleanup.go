package handler

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/storage"
	"github.com/multica-ai/multica/server/internal/thumbnail"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Storage cleanup (MUL-11338). Until now the only way to free attachment
// storage was to delete the issues holding it. An admin can instead delete,
// in one action, the attachments uploaded before a cutoff to issues that are
// done or closed. Work still in progress, Docs images, avatars, chat files and
// captured source-context copies are never touched: they have no closed issue
// of their own, or are excluded by the query.
//
// The cutoff is chosen as an age in days. The preview turns it into a
// timestamp and returns it, and the cleanup deletes against that timestamp,
// so what is deleted is exactly what the admin saw, not a set that grew while
// the dialog was open.

// Ages the preview accepts, in days.
const (
	storageCleanupMinDays = 1
	storageCleanupMaxDays = 3650
)

// storageCleanupBatchSize is how many attachments one delete statement takes.
// storageCleanupBudget bounds one cleanup request: it stops starting batches
// after this long and reports has_more, and the client calls again, so a
// workspace with a large backlog never holds one request open for minutes.
const (
	storageCleanupBatchSize = 500
	storageCleanupBudget    = 10 * time.Second
)

// StorageCleanupPreviewResponse is what a cleanup before created_before
// would delete.
type StorageCleanupPreviewResponse struct {
	CreatedBefore   string `json:"created_before"`
	AttachmentCount int64  `json:"attachment_count"`
	IssueCount      int64  `json:"issue_count"`
	TotalBytes      int64  `json:"total_bytes"`
}

// StorageCleanupRequest names the cutoff a preview returned.
type StorageCleanupRequest struct {
	CreatedBefore string `json:"created_before"`
}

// StorageCleanupResponse reports one cleanup request. has_more is set when
// the request stopped at its time budget with attachments left to delete.
type StorageCleanupResponse struct {
	DeletedCount int64 `json:"deleted_count"`
	FreedBytes   int64 `json:"freed_bytes"`
	HasMore      bool  `json:"has_more"`
}

// PreviewStorageCleanup — GET /api/workspaces/{id}/storage-cleanup?older_than_days=N
func (h *Handler) PreviewStorageCleanup(w http.ResponseWriter, r *http.Request) {
	wsID := workspaceIDFromURL(r, "id")
	if _, ok := h.requireWorkspaceRole(w, r, wsID, "workspace not found", "owner", "admin"); !ok {
		return
	}
	workspaceID, ok := parseUUIDOrBadRequest(w, wsID, "workspace id")
	if !ok {
		return
	}
	days, err := strconv.Atoi(r.URL.Query().Get("older_than_days"))
	if err != nil || days < storageCleanupMinDays || days > storageCleanupMaxDays {
		writeError(w, http.StatusBadRequest, "older_than_days must be a whole number of days between 1 and 3650")
		return
	}
	// Microseconds are what Postgres keeps, so the timestamp the client sends
	// back compares exactly as it did here.
	createdBefore := time.Now().UTC().AddDate(0, 0, -days).Truncate(time.Microsecond)
	summary, err := h.Queries.SummarizeClosedIssueAttachmentsBefore(r.Context(), db.SummarizeClosedIssueAttachmentsBeforeParams{
		WorkspaceID:   workspaceID,
		CreatedBefore: pgtype.Timestamptz{Time: createdBefore, Valid: true},
	})
	if err != nil {
		slog.ErrorContext(r.Context(), "storage cleanup preview failed", "workspace_id", wsID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to read storage cleanup preview")
		return
	}
	writeJSON(w, http.StatusOK, StorageCleanupPreviewResponse{
		CreatedBefore:   createdBefore.Format(time.RFC3339Nano),
		AttachmentCount: summary.AttachmentCount,
		IssueCount:      summary.IssueCount,
		TotalBytes:      summary.TotalBytes,
	})
}

// RunStorageCleanup — POST /api/workspaces/{id}/storage-cleanup
//
// Deletes, batch by batch, the attachments the preview for created_before
// counted, then their stored files. A batch's rows are gone, and its bytes no
// longer count against the storage limit, as soon as it commits; its files
// are deleted right after, best-effort, as every other attachment delete
// does.
func (h *Handler) RunStorageCleanup(w http.ResponseWriter, r *http.Request) {
	wsID := workspaceIDFromURL(r, "id")
	member, ok := h.requireWorkspaceRole(w, r, wsID, "workspace not found", "owner", "admin")
	if !ok {
		return
	}
	workspaceID, ok := parseUUIDOrBadRequest(w, wsID, "workspace id")
	if !ok {
		return
	}
	var req StorageCleanupRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	createdBefore, err := time.Parse(time.RFC3339Nano, req.CreatedBefore)
	if err != nil {
		writeError(w, http.StatusBadRequest, "created_before must be an RFC 3339 timestamp")
		return
	}
	if createdBefore.After(time.Now()) {
		writeError(w, http.StatusBadRequest, "created_before must not be in the future")
		return
	}

	// A batch that has committed must still have its files deleted when the
	// client goes away, so the work runs detached from the request and the
	// request only decides whether another batch starts.
	ctx := context.WithoutCancel(r.Context())
	deadline := time.Now().Add(storageCleanupBudget)
	var out StorageCleanupResponse
	for {
		rows, err := h.Queries.DeleteClosedIssueAttachmentsBefore(ctx, db.DeleteClosedIssueAttachmentsBeforeParams{
			WorkspaceID:   workspaceID,
			CreatedBefore: pgtype.Timestamptz{Time: createdBefore, Valid: true},
			BatchSize:     storageCleanupBatchSize,
		})
		if err != nil {
			slog.ErrorContext(ctx, "storage cleanup batch failed",
				"workspace_id", wsID, "deleted_count", out.DeletedCount, "error", err)
			if out.DeletedCount == 0 {
				writeError(w, http.StatusInternalServerError, "failed to clean up storage")
				return
			}
			// Earlier batches are committed: report them, and let the client
			// call again for the rest.
			out.HasMore = true
			break
		}
		urls := make([]string, len(rows))
		for i, row := range rows {
			urls[i] = row.Url
			out.FreedBytes += row.SizeBytes
		}
		out.DeletedCount += int64(len(rows))
		h.deleteStoredFiles(ctx, urls)
		if len(rows) < storageCleanupBatchSize {
			break
		}
		if r.Context().Err() != nil || time.Now().After(deadline) {
			out.HasMore = true
			break
		}
	}
	slog.InfoContext(ctx, "storage cleanup",
		"workspace_id", wsID, "user_id", uuidToString(member.UserID),
		"created_before", createdBefore, "deleted_count", out.DeletedCount,
		"freed_bytes", out.FreedBytes, "has_more", out.HasMore)
	writeJSON(w, http.StatusOK, out)
}

// deleteStoredFiles removes files, and their thumbnails, by URL. A store that
// can delete many keys per request does so; otherwise this falls back to the
// per-key delete every other attachment path uses. Failures are logged: the
// rows are already gone, so a file left behind is unreachable, not visible.
func (h *Handler) deleteStoredFiles(ctx context.Context, urls []string) {
	if h.Storage == nil || len(urls) == 0 {
		return
	}
	bulk, ok := h.Storage.(storage.PrefixStorage)
	if !ok {
		h.deleteS3Objects(ctx, urls)
		return
	}
	keys := make([]string, 0, 2*len(urls))
	for _, u := range urls {
		key := h.Storage.KeyFromURL(u)
		if key == "" {
			continue
		}
		keys = append(keys, key)
		if thumbKey, ok := thumbnail.StorageKey(key); ok {
			keys = append(keys, thumbKey)
		}
	}
	if err := bulk.DeleteObjects(ctx, keys); err != nil {
		slog.WarnContext(ctx, "storage cleanup: deleting stored files failed", "keys", len(keys), "error", err)
	}
}
