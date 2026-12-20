package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/inbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// SnoozedInboxResponse is one snoozed issue in the caller's inbox.
type SnoozedInboxResponse struct {
	IssueID string `json:"issue_id"`
	// The identifier (MUL-123) the row links to; see InboxItemResponse.
	IssueIdentifier *string `json:"issue_identifier"`
	// The issue's title and status, so the row renders without fetching it.
	IssueTitle   *string `json:"issue_title"`
	IssueStatus  *string `json:"issue_status"`
	ItemID       string  `json:"item_id"`
	SnoozedUntil string  `json:"snoozed_until"`
	SnoozedAt    string  `json:"snoozed_at"`
	// Rows that arrived on the issue while it was snoozed.
	Updates int64 `json:"updates"`
	// True when the only active row(s) on the issue are synthetic standalone
	// snooze reminders created outside the inbox (MUL-11141).
	Standalone bool `json:"standalone"`
}

// ListSnoozedInbox returns the caller's snoozed issues, soonest back first,
// for the Snoozed view (MUL-9333). An issue whose time has passed is back in
// the main list and no longer here.
func (h *Handler) ListSnoozedInbox(w http.ResponseWriter, r *http.Request) {
	r, cancel := h.inboxReadRequest(r)
	defer cancel()
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	workspaceID := ctxWorkspaceID(r.Context())
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	if !h.requireInboxOwnerAccess(w, r, userID, wsUUID) {
		return
	}
	hidden, ok := h.requestInboxHiddenProjects(w, r, workspaceID)
	if !ok {
		return
	}
	rows, err := runInboxRead(r.Context(), h, "snoozed", func(ctx context.Context, q *db.Queries) ([]db.ListSnoozedInboxRow, error) {
		return q.ListSnoozedInbox(ctx, db.ListSnoozedInboxParams{
			WorkspaceID:      wsUUID,
			RecipientID:      parseUUID(userID),
			HiddenProjectIds: hidden.Param(),
		})
	})
	if err != nil {
		writeInboxReadError(w, err, "failed to list snoozed inbox")
		return
	}
	issuePrefix := h.getIssuePrefix(r.Context(), wsUUID)
	resp := make([]SnoozedInboxResponse, len(rows))
	for i, row := range rows {
		resp[i] = SnoozedInboxResponse{
			IssueID:         uuidToString(row.IssueID),
			IssueIdentifier: inboxIssueIdentifier(issuePrefix, row.IssueNumber),
			IssueTitle:      textToPtr(row.IssueTitle),
			IssueStatus:     textToPtr(row.IssueStatus),
			ItemID:          uuidToString(row.ItemID),
			SnoozedUntil:    timestampToString(row.SnoozedUntil),
			SnoozedAt:       timestampToString(row.SnoozedAt),
			Updates:         row.Updates,
			Standalone:      row.Standalone,
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

type snoozeInboxRequest struct {
	Until string `json:"until"`
}

func parseSnoozeUntil(w http.ResponseWriter, r *http.Request) (time.Time, bool) {
	var req snoozeInboxRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return time.Time{}, false
	}
	until, err := time.Parse(time.RFC3339, req.Until)
	if err != nil {
		writeError(w, http.StatusBadRequest, "until must be an RFC 3339 time")
		return time.Time{}, false
	}
	now := time.Now()
	if !until.After(now) {
		writeError(w, http.StatusBadRequest, "until must be in the future")
		return time.Time{}, false
	}
	if until.After(now.Add(inbox.MaxSnooze)) {
		writeError(w, http.StatusBadRequest, "until must be within a year")
		return time.Time{}, false
	}
	return until, true
}

func newestInboxRow(rows []db.InboxItem) db.InboxItem {
	best := rows[0]
	for _, row := range rows[1:] {
		if row.CreatedAt.Time.After(best.CreatedAt.Time) ||
			(row.CreatedAt.Time.Equal(best.CreatedAt.Time) && uuidToString(row.ID) > uuidToString(best.ID)) {
			best = row
		}
	}
	return best
}

// SnoozeInboxItem takes the item's issue out of the caller's inbox until a
// time (MUL-9333). Issue-level, like archive: every active row on the issue
// is snoozed, and rows written later join the snooze unless they need the
// caller (inbox.WakesSnooze). Snoozing a snoozed issue changes its time.
func (h *Handler) SnoozeInboxItem(w http.ResponseWriter, r *http.Request) {
	prev, ok := h.loadInboxItemForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !prev.IssueID.Valid {
		writeError(w, http.StatusBadRequest, "only notifications on an issue can be snoozed")
		return
	}
	if prev.Archived {
		writeError(w, http.StatusBadRequest, "an archived notification cannot be snoozed")
		return
	}
	until, ok := parseSnoozeUntil(w, r)
	if !ok {
		return
	}

	rows, err := h.Queries.SnoozeInboxGroup(r.Context(), db.SnoozeInboxGroupParams{
		ID:           prev.ID,
		SnoozedUntil: pgtype.Timestamptz{Time: until, Valid: true},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to snooze")
		return
	}
	logAgentInboxWrite(r, "snooze", "item_id", uuidToString(prev.ID), "issue_id", uuidToPtr(prev.IssueID), "snoozed_until", until.UTC().Format(time.RFC3339), "count", len(rows))

	h.publish(protocol.EventInboxSnoozed, uuidToString(prev.WorkspaceID), "member", requestUserID(r), map[string]any{
		"item_id":       uuidToString(prev.ID),
		"issue_id":      uuidToPtr(prev.IssueID),
		"recipient_id":  uuidToString(prev.RecipientID),
		"snoozed_until": until.UTC().Format(time.RFC3339),
	})
	h.publishInboxRefreshForRecipient(r, uuidToString(prev.WorkspaceID), uuidToString(prev.RecipientID))
	writeJSON(w, http.StatusOK, map[string]any{
		"issue_id":      uuidToString(prev.IssueID),
		"snoozed_until": until.UTC().Format(time.RFC3339),
		"count":         len(rows),
	})
}

// beforeCreateSnoozedItemHook is nil in production; tests set it to inject a
// concurrent inbox.Deliver between SnoozeInboxByIssue returning 0 rows and
// CreateSnoozedInboxItem running its NOT EXISTS guard (MUL-11141).
var beforeCreateSnoozedItemHook func(ctx context.Context)

// SnoozeInboxIssue snoozes any visible issue for the caller until a future
// time (MUL-11141). When the caller already has active inbox rows on the issue
// they are snoozed as a group (mirroring SnoozeInboxItem); otherwise a
// standalone `issue_snoozed` row is created so the issue waits in Snoozed and
// resurfaces at the top of the Inbox when the time comes.
func (h *Handler) SnoozeInboxIssue(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	workspaceID := ctxWorkspaceID(r.Context())
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	issueUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "issueId"), "issue id")
	if !ok {
		return
	}
	if !h.requireInboxOwnerAccess(w, r, userID, wsUUID) {
		return
	}
	hidden, err := h.issueInHiddenProject(r, workspaceID, issueUUID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to resolve project access")
		return
	}
	if hidden {
		writeError(w, http.StatusNotFound, "issue not found")
		return
	}
	issue, err := h.Queries.GetIssueInWorkspace(r.Context(), db.GetIssueInWorkspaceParams{
		ID:          issueUUID,
		WorkspaceID: wsUUID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		writeError(w, http.StatusNotFound, "issue not found")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load issue")
		return
	}
	until, ok := parseSnoozeUntil(w, r)
	if !ok {
		return
	}

	recipientUUID := parseUUID(userID)
	untilParam := pgtype.Timestamptz{Time: until, Valid: true}
	issueIDStr := uuidToString(issueUUID)

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	if err := qtx.LockInboxIssueSnooze(r.Context(), db.LockInboxIssueSnoozeParams{
		WorkspaceID: workspaceID,
		RecipientID: userID,
		IssueID:     issueIDStr,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to snooze")
		return
	}

	rows, err := qtx.SnoozeInboxByIssue(r.Context(), db.SnoozeInboxByIssueParams{
		WorkspaceID:   wsUUID,
		RecipientType: "member",
		RecipientID:   recipientUUID,
		IssueID:       issueUUID,
		SnoozedUntil:  untilParam,
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to snooze")
		return
	}

	var itemID string
	created := false
	count := len(rows)
	if len(rows) > 0 {
		itemID = uuidToString(newestInboxRow(rows).ID)
	} else {
		if beforeCreateSnoozedItemHook != nil {
			beforeCreateSnoozedItemHook(r.Context())
		}
		row, err := qtx.CreateSnoozedInboxItem(r.Context(), db.CreateSnoozedInboxItemParams{
			WorkspaceID:  wsUUID,
			RecipientID:  recipientUUID,
			IssueID:      issueUUID,
			Title:        issue.Title,
			SnoozedUntil: untilParam,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			// Another transaction (e.g. inbox.Deliver, which runs outside the
			// snooze advisory lock) inserted an active row after our initial
			// SnoozeInboxByIssue returned 0 rows. Retry updating those real
			// rows inside the same transaction and return the real item ID
			// with created=false.
			retryRows, retryErr := qtx.SnoozeInboxByIssue(r.Context(), db.SnoozeInboxByIssueParams{
				WorkspaceID:   wsUUID,
				RecipientType: "member",
				RecipientID:   recipientUUID,
				IssueID:       issueUUID,
				SnoozedUntil:  untilParam,
			})
			if retryErr != nil || len(retryRows) == 0 {
				writeError(w, http.StatusInternalServerError, "failed to snooze")
				return
			}
			itemID = uuidToString(newestInboxRow(retryRows).ID)
			count = len(retryRows)
		} else if err != nil {
			writeError(w, http.StatusInternalServerError, "failed to snooze")
			return
		} else {
			itemID = uuidToString(row.ID)
			created = true
			count = 1
		}
	}

	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit snooze")
		return
	}

	untilStr := until.UTC().Format(time.RFC3339)
	logAgentInboxWrite(r, "snooze", "item_id", itemID, "issue_id", issueIDStr, "snoozed_until", untilStr, "count", count, "created", created)

	h.publish(protocol.EventInboxSnoozed, workspaceID, "member", requestUserID(r), map[string]any{
		"item_id":       itemID,
		"issue_id":      issueIDStr,
		"recipient_id":  userID,
		"snoozed_until": untilStr,
	})
	h.publishInboxRefreshForRecipient(r, workspaceID, userID)
	writeJSON(w, http.StatusOK, map[string]any{
		"issue_id":      issueIDStr,
		"item_id":       itemID,
		"snoozed_until": untilStr,
		"count":         count,
		"created":       created,
	})
}

type unsnoozeInboxRequest struct {
	// Read restores the pre-snooze notification as read without touching newer
	// notifications that arrived during the snooze (MUL-11141).
	Read bool `json:"read"`
	// ReadItemID names the specific pre-snooze row to restore as read when
	// undoing an issue-level snooze. When omitted with Read=true, the newest
	// row that existed when the snooze began is restored.
	ReadItemID string `json:"read_item_id,omitempty"`
	// Discard removes still-snoozed synthetic standalone snooze reminders
	// without moving them into the inbox (MUL-11141). Any real notifications
	// that joined the snooze are still unsnoozed back into the inbox so nothing
	// real is lost. Already-returned reminders are left untouched.
	Discard bool `json:"discard"`
}

func (h *Handler) unsnoozeIssueRows(
	ctx context.Context,
	q *db.Queries,
	wsUUID pgtype.UUID,
	recipientType string,
	recipientUUID pgtype.UUID,
	issueUUID pgtype.UUID,
	readItemID pgtype.UUID,
	req unsnoozeInboxRequest,
) (count int64, discarded int64, err error) {
	// Resolve which pre-snooze row to restore as read BEFORE clearing
	// snoozed_at, so any notifications that arrived during the snooze stay
	// unread.
	targetReadID := readItemID
	if req.Read && !targetReadID.Valid {
		if id, err := q.GetNewestPreSnoozeInboxRowID(ctx, db.GetNewestPreSnoozeInboxRowIDParams{
			WorkspaceID:   wsUUID,
			RecipientType: recipientType,
			RecipientID:   recipientUUID,
			IssueID:       issueUUID,
		}); err == nil {
			targetReadID = id
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return 0, 0, err
		}
	}

	var rows []db.InboxItem
	if req.Discard {
		discarded, err = q.DeleteSnoozedReminderByIssue(ctx, db.DeleteSnoozedReminderByIssueParams{
			WorkspaceID:   wsUUID,
			RecipientType: recipientType,
			RecipientID:   recipientUUID,
			IssueID:       issueUUID,
		})
		if err != nil {
			return 0, 0, err
		}
		rows, err = q.UnsnoozeActiveSnoozedGroup(ctx, db.UnsnoozeActiveSnoozedGroupParams{
			WorkspaceID:   wsUUID,
			RecipientType: recipientType,
			RecipientID:   recipientUUID,
			IssueID:       issueUUID,
		})
	} else {
		rows, err = q.UnsnoozeInboxGroup(ctx, db.UnsnoozeInboxGroupParams{
			WorkspaceID:   wsUUID,
			RecipientType: recipientType,
			RecipientID:   recipientUUID,
			IssueID:       issueUUID,
		})
	}
	if err != nil {
		return 0, discarded, err
	}
	count = int64(len(rows))
	if req.Read && len(rows) > 0 && targetReadID.Valid {
		if err := q.MarkSingleInboxRowRead(ctx, db.MarkSingleInboxRowReadParams{
			ID:            targetReadID,
			WorkspaceID:   wsUUID,
			RecipientType: recipientType,
			RecipientID:   recipientUUID,
			IssueID:       issueUUID,
		}); err != nil {
			return count, discarded, err
		}
	}
	return count, discarded, nil
}

// UnsnoozeInboxItem ends the snooze on the item's issue: it is back in the
// inbox now, or cleanly removed when `discard` is true on a standalone snooze.
func (h *Handler) UnsnoozeInboxItem(w http.ResponseWriter, r *http.Request) {
	prev, ok := h.loadInboxItemForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	if !prev.IssueID.Valid {
		writeError(w, http.StatusBadRequest, "only notifications on an issue can be snoozed")
		return
	}
	var req unsnoozeInboxRequest
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}

	wsIDStr := uuidToString(prev.WorkspaceID)
	recipientIDStr := uuidToString(prev.RecipientID)
	issueIDStr := uuidToString(prev.IssueID)

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	if err := qtx.LockInboxIssueSnooze(r.Context(), db.LockInboxIssueSnoozeParams{
		WorkspaceID: wsIDStr,
		RecipientID: recipientIDStr,
		IssueID:     issueIDStr,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to unsnooze")
		return
	}

	count, discarded, err := h.unsnoozeIssueRows(r.Context(), qtx, prev.WorkspaceID, prev.RecipientType, prev.RecipientID, prev.IssueID, prev.ID, req)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to unsnooze")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit unsnooze")
		return
	}
	logAgentInboxWrite(r, "unsnooze", "item_id", uuidToString(prev.ID), "issue_id", uuidToPtr(prev.IssueID), "count", count, "discarded", discarded)

	if count > 0 || discarded > 0 {
		h.publish(protocol.EventInboxUnsnoozed, wsIDStr, "member", requestUserID(r), map[string]any{
			"item_id":      uuidToString(prev.ID),
			"issue_id":     uuidToPtr(prev.IssueID),
			"recipient_id": recipientIDStr,
		})
		h.publishInboxRefreshForRecipient(r, wsIDStr, recipientIDStr)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"issue_id":  issueIDStr,
		"count":     count,
		"discarded": discarded,
	})
}

// UnsnoozeInboxIssue ends or discards the caller's snooze on an issue by issue
// ID (MUL-11141).
func (h *Handler) UnsnoozeInboxIssue(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	workspaceID := ctxWorkspaceID(r.Context())
	wsUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	issueUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "issueId"), "issue id")
	if !ok {
		return
	}
	if !h.requireInboxOwnerAccess(w, r, userID, wsUUID) {
		return
	}
	var req unsnoozeInboxRequest
	if r.ContentLength != 0 {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body")
			return
		}
	}
	var readItemID pgtype.UUID
	if req.ReadItemID != "" {
		parsed, ok := parseUUIDOrBadRequest(w, req.ReadItemID, "read_item_id")
		if !ok {
			return
		}
		readItemID = parsed
	}
	hidden, err := h.issueInHiddenProject(r, workspaceID, issueUUID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to resolve project access")
		return
	}
	issueIDStr := uuidToString(issueUUID)
	if hidden {
		writeJSON(w, http.StatusOK, map[string]any{
			"issue_id":  issueIDStr,
			"count":     0,
			"discarded": 0,
		})
		return
	}

	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to start transaction")
		return
	}
	defer tx.Rollback(r.Context())
	qtx := h.Queries.WithTx(tx)

	if err := qtx.LockInboxIssueSnooze(r.Context(), db.LockInboxIssueSnoozeParams{
		WorkspaceID: workspaceID,
		RecipientID: userID,
		IssueID:     issueIDStr,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to unsnooze")
		return
	}

	count, discarded, err := h.unsnoozeIssueRows(r.Context(), qtx, wsUUID, "member", parseUUID(userID), issueUUID, readItemID, req)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to unsnooze")
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to commit unsnooze")
		return
	}
	logAgentInboxWrite(r, "unsnooze", "issue_id", issueIDStr, "count", count, "discarded", discarded)

	if count > 0 || discarded > 0 {
		h.publish(protocol.EventInboxUnsnoozed, workspaceID, "member", requestUserID(r), map[string]any{
			"issue_id":     issueIDStr,
			"recipient_id": userID,
		})
		h.publishInboxRefreshForRecipient(r, workspaceID, userID)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"issue_id":  issueIDStr,
		"count":     count,
		"discarded": discarded,
	})
}

// publishInboxRefreshForRecipient repeats a snooze or unsnooze as a batch read
// of no rows. Mobile builds from before snooze refetch the inbox only on the
// event names they subscribe to, and this is the one every client takes as
// "refetch the inbox and badge" with no other effect. Rows written into a
// snooze don't send it: they stay out of the list and must not reach anyone as
// new.
func (h *Handler) publishInboxRefreshForRecipient(r *http.Request, workspaceID, recipientID string) {
	h.publish(protocol.EventInboxBatchRead, workspaceID, "member", requestUserID(r), map[string]any{
		"recipient_id": recipientID,
		"count":        0,
	})
}
