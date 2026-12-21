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
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Storage cleanup (MUL-11338). Until now the only way to free attachment
// storage was to delete the issues holding it. An admin can instead delete,
// in one action, the attachments uploaded before a cutoff to issues that are
// done or closed. Work still in progress, Docs images, avatars, chat files and
// captured source-context copies are never touched: they have no closed issue
// of their own, or are excluded by the query.
//
// The cutoff is chosen as an age in days. The preview turns it into a
// timestamp and returns it with as_of, the moment it was read, and the cleanup
// deletes against both: an attachment qualifies only through an issue that
// was already closed, and unchanged since, at as_of. So the set deleted never
// grows past what the admin saw while the dialog was open; it only shrinks
// when an issue is reopened or edited meanwhile.
//
// Private projects are not filtered: the cleanup is for workspace owners and
// admins, who may delete any attachment in the workspace one by one already.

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
	AsOf            string `json:"as_of"`
	AttachmentCount int64  `json:"attachment_count"`
	IssueCount      int64  `json:"issue_count"`
	TotalBytes      int64  `json:"total_bytes"`
}

// StorageCleanupRequest names the cutoff and as_of a preview returned.
type StorageCleanupRequest struct {
	CreatedBefore string `json:"created_before"`
	AsOf          string `json:"as_of"`
}

// StorageCleanupResponse reports one cleanup request. has_more asks the
// client to call again: the request stopped at its time budget, or failed
// after some batches committed. remaining_count is how many attachments the
// preview's set still holds once the request is done — rows another writer
// had locked, which this skipped rather than waited for — so a cleanup that
// left some behind is reported as partial, never as complete.
type StorageCleanupResponse struct {
	DeletedCount   int64 `json:"deleted_count"`
	FreedBytes     int64 `json:"freed_bytes"`
	HasMore        bool  `json:"has_more"`
	RemainingCount int64 `json:"remaining_count"`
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
	asOf := time.Now().UTC().Truncate(time.Microsecond)
	createdBefore := asOf.AddDate(0, 0, -days)
	summary, err := h.Queries.SummarizeClosedIssueAttachmentsBefore(r.Context(), db.SummarizeClosedIssueAttachmentsBeforeParams{
		WorkspaceID:   workspaceID,
		AsOf:          pgtype.Timestamptz{Time: asOf, Valid: true},
		CreatedBefore: pgtype.Timestamptz{Time: createdBefore, Valid: true},
	})
	if err != nil {
		slog.ErrorContext(r.Context(), "storage cleanup preview failed", "workspace_id", wsID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to read storage cleanup preview")
		return
	}
	writeJSON(w, http.StatusOK, StorageCleanupPreviewResponse{
		CreatedBefore:   createdBefore.Format(time.RFC3339Nano),
		AsOf:            asOf.Format(time.RFC3339Nano),
		AttachmentCount: summary.AttachmentCount,
		IssueCount:      summary.IssueCount,
		TotalBytes:      summary.TotalBytes,
	})
}

// RunStorageCleanup — POST /api/workspaces/{id}/storage-cleanup
//
// Deletes, batch by batch, the attachments the preview for created_before and
// as_of counted, then their stored files. A batch's rows are gone, and its
// bytes no longer count against the storage limit, as soon as it commits;
// right after, the issues and comments it touched move to a new revision and
// open clients are told, as a single attachment delete does, and the files
// are deleted best-effort.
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
	asOf, err := time.Parse(time.RFC3339Nano, req.AsOf)
	if err != nil {
		writeError(w, http.StatusBadRequest, "as_of must be an RFC 3339 timestamp")
		return
	}
	if asOf.After(time.Now()) {
		writeError(w, http.StatusBadRequest, "as_of must not be in the future")
		return
	}
	if !createdBefore.Before(asOf) {
		writeError(w, http.StatusBadRequest, "created_before must be before as_of")
		return
	}
	actorID := uuidToString(member.UserID)
	asOfTS := pgtype.Timestamptz{Time: asOf, Valid: true}
	createdBeforeTS := pgtype.Timestamptz{Time: createdBefore, Valid: true}

	// A batch that has committed must still have its files deleted when the
	// client goes away, so the work runs detached from the request and the
	// request only decides whether another batch starts.
	ctx := context.WithoutCancel(r.Context())
	detached := r.WithContext(ctx)
	deadline := time.Now().Add(storageCleanupBudget)
	var out StorageCleanupResponse
	for {
		rows, err := h.Queries.DeleteClosedIssueAttachmentsBefore(ctx, db.DeleteClosedIssueAttachmentsBeforeParams{
			WorkspaceID:   workspaceID,
			AsOf:          asOfTS,
			CreatedBefore: createdBeforeTS,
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
		h.refreshCleanedOwners(detached, workspaceID, wsID, actorID, rows)
		h.deleteStoredFiles(ctx, urls)
		if len(rows) < storageCleanupBatchSize {
			break
		}
		if r.Context().Err() != nil || time.Now().After(deadline) {
			out.HasMore = true
			break
		}
	}
	if !out.HasMore {
		// A short batch means nothing was left that this could lock, not that
		// nothing was left: rows another writer held were skipped. Count them.
		left, err := h.Queries.SummarizeClosedIssueAttachmentsBefore(ctx, db.SummarizeClosedIssueAttachmentsBeforeParams{
			WorkspaceID:   workspaceID,
			AsOf:          asOfTS,
			CreatedBefore: createdBeforeTS,
		})
		if err != nil {
			slog.WarnContext(ctx, "storage cleanup: counting what is left failed", "workspace_id", wsID, "error", err)
			// Unknown is not done: have the client check again.
			out.HasMore = true
		} else {
			out.RemainingCount = left.AttachmentCount
		}
	}
	slog.InfoContext(ctx, "storage cleanup",
		"workspace_id", wsID, "user_id", actorID,
		"created_before", createdBefore, "as_of", asOf, "deleted_count", out.DeletedCount,
		"freed_bytes", out.FreedBytes, "has_more", out.HasMore, "remaining_count", out.RemainingCount)
	writeJSON(w, http.StatusOK, out)
}

// refreshCleanedOwners does for one committed batch what DeleteAttachment does
// for one attachment: it moves every issue and comment that lost attachments
// to a new revision, then publishes issue_attachments:changed per issue and
// comment:updated per live comment, so open pages drop the deleted files
// instead of showing them until a reload.
//
// It runs after the delete committed, in its own transaction that locks the
// issues and then the comments, each in id order — the owner-first order — so
// it never holds an attachment lock while waiting on an owner. A failure here
// is logged and the cleanup goes on: the rows are gone either way, and a
// client that missed the event catches up on its next fetch.
//
// r carries the cleanup's detached context, so a client that goes away does
// not cut this short.
func (h *Handler) refreshCleanedOwners(r *http.Request, workspaceID pgtype.UUID, wsID, actorID string, rows []db.DeleteClosedIssueAttachmentsBeforeRow) {
	ctx := r.Context()
	var issueIDs, commentIDs []pgtype.UUID
	seen := make(map[pgtype.UUID]struct{}, 2*len(rows))
	add := func(ids []pgtype.UUID, id pgtype.UUID) []pgtype.UUID {
		if _, dup := seen[id]; dup || !id.Valid {
			return ids
		}
		seen[id] = struct{}{}
		return append(ids, id)
	}
	for _, row := range rows {
		issueIDs = add(issueIDs, row.IssueID)
		commentIDs = add(commentIDs, row.CommentID)
	}
	if len(issueIDs) == 0 && len(commentIDs) == 0 {
		return
	}

	var issues []db.BumpIssueRevisionsRow
	var comments []db.Comment
	err := func() error {
		tx, err := h.TxStarter.Begin(ctx)
		if err != nil {
			return err
		}
		defer tx.Rollback(ctx)
		qtx := h.Queries.WithTx(tx)
		if len(issueIDs) > 0 {
			if _, err := qtx.LockIssuesForRevisionBump(ctx, db.LockIssuesForRevisionBumpParams{WorkspaceID: workspaceID, IssueIds: issueIDs}); err != nil {
				return err
			}
			if issues, err = qtx.BumpIssueRevisions(ctx, db.BumpIssueRevisionsParams{WorkspaceID: workspaceID, IssueIds: issueIDs}); err != nil {
				return err
			}
		}
		if len(commentIDs) > 0 {
			if _, err := qtx.LockCommentsForRevisionBump(ctx, db.LockCommentsForRevisionBumpParams{WorkspaceID: workspaceID, CommentIds: commentIDs}); err != nil {
				return err
			}
			if comments, err = qtx.BumpCommentRevisions(ctx, db.BumpCommentRevisionsParams{WorkspaceID: workspaceID, CommentIds: commentIDs}); err != nil {
				return err
			}
		}
		return tx.Commit(ctx)
	}()
	if err != nil {
		slog.WarnContext(ctx, "storage cleanup: refreshing issues and comments failed",
			"workspace_id", wsID, "issues", len(issueIDs), "comments", len(commentIDs), "error", err)
		return
	}

	for _, issue := range issues {
		h.publish(protocol.EventIssueAttachmentsChanged, wsID, "member", actorID, map[string]any{
			"issue_id":       uuidToString(issue.ID),
			"issue_revision": issue.Revision,
		})
	}
	live := make([]db.Comment, 0, len(comments))
	liveIDs := make([]pgtype.UUID, 0, len(comments))
	for _, c := range comments {
		if c.DeletedAt.Valid {
			continue
		}
		live = append(live, c)
		liveIDs = append(liveIDs, c.ID)
	}
	if len(live) == 0 {
		return
	}
	reactions := h.groupReactions(r, liveIDs)
	attachments := h.groupAttachments(r, liveIDs)
	for _, c := range live {
		id := uuidToString(c.ID)
		h.publish(protocol.EventCommentUpdated, wsID, "member", actorID, map[string]any{
			"comment": commentToResponse(c, reactions[id], attachments[id]),
		})
	}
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
