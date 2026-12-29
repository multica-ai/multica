package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/storage"
	"github.com/multica-ai/multica/server/internal/thumbnail"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Storage cleanup (MUL-11338). An admin deletes, in one action, the
// attachments uploaded more than N days ago that belong to issues that are
// done or closed, or that nothing in the workspace uses (MUL-12548), such as
// an upload whose comment was never posted. Those unused files count toward
// the storage limit but appear on no page, so this is the only place to clear
// them. Files in use by open issues, Docs, avatars or anything else, chat
// files and captured source-context copies are never touched (see
// storage_cleanup.sql for the exact rule).
//
// The preview pins what it shows. It lists every attachment that qualifies
// for the youngest age asked about, stores their IDs with the issue_id and
// comment_id each has and why it qualified, and reports per age what that set
// holds. The cleanup deletes only pinned attachments, measured from the
// preview's own time, that still have their pinned owner and still qualify for
// the pinned reason. So it never deletes an attachment the admin was not
// shown: an issue closed, a draft linked, or an attachment moved to another
// issue after the preview is left alone, and one whose issue was reopened, or
// that something started using, meanwhile is skipped.
//
// Private projects are included on purpose. Deleting one attachment checks
// that the caller can see it; this bulk action is a workspace-wide storage
// operation, granted to owners and admins as an explicit exception to that
// check, so it covers attachments in projects they have not joined too.

// Ages a preview accepts, in days, and how many it takes at once.
const (
	storageCleanupMinDays = 1
	storageCleanupMaxDays = 3650
	storageCleanupMaxAges = 8
)

// storageCleanupPreviewTTL is how long a preview can be run. Creating a
// preview deletes the ones older than this.
const storageCleanupPreviewTTL = 24 * time.Hour

// storageCleanupUnusedPrefix starts the ID of a preview that lists unused
// attachments. A server from before those can read the pinned rows but not why
// each is listed, so it would delete one shown as unused whose issue has closed
// since, whatever uses it now. It takes only a bare UUID, so it refuses this ID
// and the admin previews again. Clients send the ID back as they got it.
const storageCleanupUnusedPrefix = "unused:"

// storageCleanupBatchSize is how many attachments one delete statement takes.
// storageCleanupBudget bounds one cleanup request: it stops starting batches
// after this long and reports has_more, and the client calls again, so a
// workspace with a large backlog never holds one request open for minutes.
const (
	storageCleanupBatchSize = 500
	storageCleanupBudget    = 10 * time.Second
)

// storageCleanupScanTimeout bounds the read of the workspace's text that tells
// unused attachments from used ones. A workspace too large to read in this
// time still gets its closed issues cleaned up.
const storageCleanupScanTimeout = 15 * time.Second

// StorageCleanupPreviewRequest lists the ages, in days, to report on.
type StorageCleanupPreviewRequest struct {
	OlderThanDays []int `json:"older_than_days"`
}

// StorageCleanupPreviewOption is what a cleanup of attachments older than
// older_than_days would delete. attachment_count is all of them: those of the
// issue_count done or closed issues, and the unused_count that nothing uses.
type StorageCleanupPreviewOption struct {
	OlderThanDays   int   `json:"older_than_days"`
	AttachmentCount int64 `json:"attachment_count"`
	IssueCount      int64 `json:"issue_count"`
	UnusedCount     int64 `json:"unused_count"`
	TotalBytes      int64 `json:"total_bytes"`
}

// StorageCleanupPreviewResponse names the pinned preview and reports each
// age asked about, in the order asked. unused_check_failed says that unused
// attachments could not be looked for, so an unused_count of 0 means unknown,
// not none, and a cleanup of this preview deletes only those of done or closed
// issues.
type StorageCleanupPreviewResponse struct {
	PreviewID         string                        `json:"preview_id"`
	Options           []StorageCleanupPreviewOption `json:"options"`
	UnusedCheckFailed bool                          `json:"unused_check_failed"`
}

// StorageCleanupRequest runs one age of a preview.
type StorageCleanupRequest struct {
	PreviewID     string `json:"preview_id"`
	OlderThanDays int    `json:"older_than_days"`
}

// StorageCleanupResponse reports one cleanup request. has_more asks the
// client to call again: the request stopped at its time budget, failed after
// some batches committed, or could not check that the attachments pinned as
// unused still are. remaining_count is how many attachments the previewed set
// still holds once the request is done — rows another writer had locked, which
// this skipped rather than waited for — so a cleanup that left some behind is
// reported as partial, never as complete.
type StorageCleanupResponse struct {
	DeletedCount   int64 `json:"deleted_count"`
	FreedBytes     int64 `json:"freed_bytes"`
	HasMore        bool  `json:"has_more"`
	RemainingCount int64 `json:"remaining_count"`
}

func validStorageCleanupDays(days int) bool {
	return days >= storageCleanupMinDays && days <= storageCleanupMaxDays
}

// listUnusedAttachments returns the attachments uploaded before createdBefore
// that nothing in the workspace uses. Any error means unknown, and the caller
// must keep them all.
func (h *Handler) listUnusedAttachments(ctx context.Context, workspaceID pgtype.UUID, createdBefore pgtype.Timestamptz) ([]db.ListUnboundAttachmentsRow, error) {
	ctx, cancel := context.WithTimeout(ctx, storageCleanupScanTimeout)
	defer cancel()
	unbound, err := h.Queries.ListUnboundAttachments(ctx, db.ListUnboundAttachmentsParams{
		WorkspaceID:   workspaceID,
		CreatedBefore: createdBefore,
	})
	if err != nil || len(unbound) == 0 {
		return nil, err
	}
	ids := make([]pgtype.UUID, len(unbound))
	for i, a := range unbound {
		ids[i] = a.ID
	}
	used, err := h.referencedAttachments(ctx, workspaceID, ids)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(unbound, func(a db.ListUnboundAttachmentsRow) bool { return used[a.ID] }), nil
}

// recheckUnusedAttachments returns the attachments a preview pinned as unused
// that nothing has started mentioning since; the delete checks for itself that
// they still have no owner. Any error means unknown, and the caller must keep
// them all.
func (h *Handler) recheckUnusedAttachments(ctx context.Context, workspaceID, previewID pgtype.UUID, createdBefore pgtype.Timestamptz) ([]pgtype.UUID, error) {
	ctx, cancel := context.WithTimeout(ctx, storageCleanupScanTimeout)
	defer cancel()
	pinned, err := h.Queries.ListPinnedUnusedAttachments(ctx, db.ListPinnedUnusedAttachmentsParams{
		WorkspaceID:   workspaceID,
		PreviewID:     previewID,
		CreatedBefore: createdBefore,
	})
	if err != nil || len(pinned) == 0 {
		return nil, err
	}
	used, err := h.referencedAttachments(ctx, workspaceID, pinned)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(pinned, func(id pgtype.UUID) bool { return used[id] }), nil
}

// referencedAttachments tells which of ids the workspace's text mentions.
func (h *Handler) referencedAttachments(ctx context.Context, workspaceID pgtype.UUID, ids []pgtype.UUID) (map[pgtype.UUID]bool, error) {
	referenced, err := h.Queries.ListReferencedAttachments(ctx, db.ListReferencedAttachmentsParams{
		WorkspaceID:   workspaceID,
		AttachmentIds: ids,
	})
	if err != nil {
		return nil, err
	}
	used := make(map[pgtype.UUID]bool, len(referenced))
	for _, id := range referenced {
		used[id] = true
	}
	return used, nil
}

// PreviewStorageCleanup — POST /api/workspaces/{id}/storage-cleanup/preview
func (h *Handler) PreviewStorageCleanup(w http.ResponseWriter, r *http.Request) {
	wsID := workspaceIDFromURL(r, "id")
	member, ok := h.requireWorkspaceRole(w, r, wsID, "workspace not found", "owner", "admin")
	if !ok {
		return
	}
	workspaceID, ok := parseUUIDOrBadRequest(w, wsID, "workspace id")
	if !ok {
		return
	}
	var req StorageCleanupPreviewRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if len(req.OlderThanDays) == 0 || len(req.OlderThanDays) > storageCleanupMaxAges ||
		slices.ContainsFunc(req.OlderThanDays, func(d int) bool { return !validStorageCleanupDays(d) }) {
		writeError(w, http.StatusBadRequest, "older_than_days must list 1 to 8 whole numbers of days between 1 and 3650")
		return
	}

	// Microseconds are what Postgres keeps, so the stored time measures the
	// ages exactly as they were measured here.
	asOf := time.Now().UTC().Truncate(time.Microsecond)
	youngest := slices.Min(req.OlderThanDays)
	createdBefore := pgtype.Timestamptz{Time: asOf.AddDate(0, 0, -youngest), Valid: true}
	candidates, err := h.Queries.ListStorageCleanupCandidates(r.Context(), db.ListStorageCleanupCandidatesParams{
		WorkspaceID:   workspaceID,
		CreatedBefore: createdBefore,
	})
	if err != nil {
		slog.ErrorContext(r.Context(), "storage cleanup preview failed", "workspace_id", wsID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to read storage cleanup preview")
		return
	}
	unused, scanErr := h.listUnusedAttachments(r.Context(), workspaceID, createdBefore)
	if scanErr != nil {
		// Not shown, so not pinned and not deleted. The response says so.
		slog.WarnContext(r.Context(), "storage cleanup: finding unused attachments failed", "workspace_id", wsID, "error", scanErr)
	}
	// An unused file on a closed issue is already a candidate. The others
	// have no owner issue, which is how the pinned reason and the figures below
	// tell them apart.
	listed := make(map[pgtype.UUID]struct{}, len(candidates))
	for _, c := range candidates {
		listed[c.ID] = struct{}{}
	}
	for _, a := range unused {
		if _, dup := listed[a.ID]; !dup {
			candidates = append(candidates, db.ListStorageCleanupCandidatesRow{
				ID: a.ID, SizeBytes: a.SizeBytes, CreatedAt: a.CreatedAt, IssueID: a.IssueID, CommentID: a.CommentID,
			})
		}
	}

	previewID := pgtype.UUID{Bytes: uuid.Must(uuid.NewV7()), Valid: true}
	if err := h.Queries.DeleteExpiredStorageCleanupPreviews(r.Context(),
		pgtype.Timestamptz{Time: asOf.Add(-storageCleanupPreviewTTL), Valid: true}); err != nil {
		slog.WarnContext(r.Context(), "storage cleanup: deleting expired previews failed", "error", err)
	}
	saved, err := h.saveStorageCleanupPreview(r.Context(), workspaceID, previewID, member.UserID, asOf, candidates)
	if err != nil {
		slog.ErrorContext(r.Context(), "storage cleanup: saving preview failed", "workspace_id", wsID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to read storage cleanup preview")
		return
	}
	if !saved {
		// The workspace was deleted while this read: there is nothing to run.
		writeError(w, http.StatusNotFound, "workspace not found")
		return
	}

	out := StorageCleanupPreviewResponse{
		PreviewID:         uuidToString(previewID),
		Options:           make([]StorageCleanupPreviewOption, len(req.OlderThanDays)),
		UnusedCheckFailed: scanErr != nil,
	}
	if slices.ContainsFunc(candidates, func(c db.ListStorageCleanupCandidatesRow) bool { return !c.OwnerIssueID.Valid }) {
		out.PreviewID = storageCleanupUnusedPrefix + out.PreviewID
	}
	for i, days := range req.OlderThanDays {
		cutoff := asOf.AddDate(0, 0, -days)
		option := StorageCleanupPreviewOption{OlderThanDays: days}
		issues := map[pgtype.UUID]struct{}{}
		for _, c := range candidates {
			if !c.CreatedAt.Time.Before(cutoff) {
				continue
			}
			option.AttachmentCount++
			option.TotalBytes += c.SizeBytes
			if c.OwnerIssueID.Valid {
				issues[c.OwnerIssueID] = struct{}{}
			} else {
				option.UnusedCount++
			}
		}
		option.IssueCount = int64(len(issues))
		out.Options[i] = option
	}
	writeJSON(w, http.StatusOK, out)
}

// saveStorageCleanupPreview pins a preview's attachments, each with the
// issue_id and comment_id it has now and why it is listed. Both inserts take
// the workspace write fence in one transaction, so a preview racing workspace
// deletion either commits first and is deleted with the workspace, or writes
// nothing and reports false.
func (h *Handler) saveStorageCleanupPreview(ctx context.Context, workspaceID, previewID, createdBy pgtype.UUID, asOf time.Time, candidates []db.ListStorageCleanupCandidatesRow) (bool, error) {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	created, err := qtx.CreateStorageCleanupPreview(ctx, db.CreateStorageCleanupPreviewParams{
		WorkspaceID: workspaceID,
		ID:          previewID,
		CreatedBy:   createdBy,
		CreatedAt:   pgtype.Timestamptz{Time: asOf, Valid: true},
	})
	if err != nil || created == 0 {
		return false, err
	}
	if len(candidates) > 0 {
		pinned := db.AddStorageCleanupPreviewAttachmentsParams{
			WorkspaceID:   workspaceID,
			PreviewID:     previewID,
			AttachmentIds: make([]pgtype.UUID, len(candidates)),
			IssueIds:      make([]pgtype.UUID, len(candidates)),
			CommentIds:    make([]pgtype.UUID, len(candidates)),
			Unused:        make([]bool, len(candidates)),
		}
		for i, c := range candidates {
			pinned.AttachmentIds[i] = c.ID
			pinned.IssueIds[i] = c.IssueID
			pinned.CommentIds[i] = c.CommentID
			pinned.Unused[i] = !c.OwnerIssueID.Valid
		}
		if err := qtx.AddStorageCleanupPreviewAttachments(ctx, pinned); err != nil {
			return false, err
		}
	}
	return true, tx.Commit(ctx)
}

// RunStorageCleanup — POST /api/workspaces/{id}/storage-cleanup
//
// Deletes, batch by batch, the attachments a preview pinned for one of its
// ages, then their stored files. A batch's rows are gone, and its bytes no
// longer count against the storage limit, as soon as it commits; right after,
// the issues and comments it touched move to a new revision and open clients
// are told, as a single attachment delete does, and the files are deleted
// best-effort.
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
	previewID, ok := parseUUIDOrBadRequest(w, strings.TrimPrefix(req.PreviewID, storageCleanupUnusedPrefix), "preview_id")
	if !ok {
		return
	}
	if !validStorageCleanupDays(req.OlderThanDays) {
		writeError(w, http.StatusBadRequest, "older_than_days must be a whole number of days between 1 and 3650")
		return
	}
	previewedAt, err := h.Queries.GetStorageCleanupPreviewTime(r.Context(), db.GetStorageCleanupPreviewTimeParams{
		WorkspaceID: workspaceID,
		ID:          previewID,
	})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && time.Since(previewedAt.Time) > storageCleanupPreviewTTL) {
		writeError(w, http.StatusNotFound, "storage cleanup preview not found or expired")
		return
	}
	if err != nil {
		slog.ErrorContext(r.Context(), "storage cleanup: reading preview failed", "workspace_id", wsID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to clean up storage")
		return
	}
	actorID := uuidToString(member.UserID)
	// Measured in UTC, as the preview measured it: AddDate on a local time
	// would move the cutoff by an hour across a daylight saving change.
	createdBefore := pgtype.Timestamptz{Time: previewedAt.Time.UTC().AddDate(0, 0, -req.OlderThanDays), Valid: true}

	// A batch that has committed must still have its files deleted when the
	// client goes away, so the work runs detached from the request and the
	// request only decides whether another batch starts.
	ctx := context.WithoutCancel(r.Context())
	detached := r.WithContext(ctx)
	deadline := time.Now().Add(storageCleanupBudget)
	var out StorageCleanupResponse
	// Checked again now: something may have started using a pinned file since
	// the preview. If that cannot be told, those files stay.
	unusedIDs, scanErr := h.recheckUnusedAttachments(ctx, workspaceID, previewID, createdBefore)
	if scanErr != nil {
		slog.WarnContext(ctx, "storage cleanup: rechecking unused attachments failed", "workspace_id", wsID, "error", scanErr)
	}
	for {
		rows, err := h.Queries.DeleteStorageCleanupBatch(ctx, db.DeleteStorageCleanupBatchParams{
			WorkspaceID:   workspaceID,
			PreviewID:     previewID,
			CreatedBefore: createdBefore,
			UnusedIds:     unusedIDs,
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
	if scanErr != nil {
		out.HasMore = true
	}
	if !out.HasMore {
		// A short batch means nothing was left that this could lock, not that
		// nothing was left: rows another writer held were skipped. Count them.
		left, err := h.Queries.CountStorageCleanupRemaining(ctx, db.CountStorageCleanupRemainingParams{
			WorkspaceID:   workspaceID,
			PreviewID:     previewID,
			CreatedBefore: createdBefore,
			UnusedIds:     unusedIDs,
		})
		if err != nil {
			slog.WarnContext(ctx, "storage cleanup: counting what is left failed", "workspace_id", wsID, "error", err)
			// Unknown is not done: have the client check again.
			out.HasMore = true
		} else {
			out.RemainingCount = left
		}
	}
	slog.InfoContext(ctx, "storage cleanup",
		"workspace_id", wsID, "user_id", actorID, "preview_id", req.PreviewID,
		"older_than_days", req.OlderThanDays, "deleted_count", out.DeletedCount,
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
func (h *Handler) refreshCleanedOwners(r *http.Request, workspaceID pgtype.UUID, wsID, actorID string, rows []db.DeleteStorageCleanupBatchRow) {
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
		issueIDs = add(issueIDs, row.OwnerIssueID)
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
