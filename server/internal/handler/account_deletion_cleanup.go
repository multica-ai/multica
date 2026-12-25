package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/cloudclient"
	"github.com/multica-ai/multica/server/internal/securityaudit"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/storage"
	"github.com/multica-ai/multica/server/internal/thumbnail"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// The cleanup that follows a committed account deletion (MUL-10578). Each
// account_deletion row moves through these steps in order; a step that fails
// is retried from the start of that step, so every step is safe to repeat.
const (
	accountDeletionStepWorkspaces   = "workspaces"
	accountDeletionStepPersonalData = "personal_data"
	accountDeletionStepObjects      = "objects"
	accountDeletionStepExternal     = "external"
	accountDeletionStepDone         = "done"
)

const (
	// accountDeletionLease is how long a claimed deletion stays out of other
	// runners' reach, and the deadline of the pass started by the request.
	accountDeletionLease = 15 * time.Minute
	// accountDeletionMaxPerRun bounds one scheduler tick.
	accountDeletionMaxPerRun = 20
	// accountDeletionAlertAttempts is when a failing deletion starts logging
	// at error level, which is what pages.
	accountDeletionAlertAttempts = 5
	accountDeletionMaxBackoff    = time.Hour
	// accountDeletionUnresolvedRecheck is how often a deletion with
	// workspaces left for an operator looks at them again.
	accountDeletionUnresolvedRecheck = 24 * time.Hour
)

// accountDeletionReport is the account_deletion.report JSON: what each step
// did, kept so an operator can see where a deletion stands.
type accountDeletionReport struct {
	// Set when the deletion commits: the workspaces nobody else belonged to
	// then, which the account agreed to delete, and the avatar to remove.
	PlannedWorkspaceDeletes []string `json:"planned_workspace_deletes,omitempty"`
	PendingAvatarURL        string   `json:"pending_avatar_url,omitempty"`

	WorkspacesDeleted []string `json:"workspaces_deleted,omitempty"`
	WorkspacesLeft    []string `json:"workspaces_left,omitempty"`
	// Workspaces the account still belongs to because nobody can take
	// them over (only guests are left), or because they would be deleted
	// while a subscription still renews. They need an operator.
	WorkspacesUnresolved []string `json:"workspaces_unresolved,omitempty"`
	OwnersPromoted       []string `json:"owners_promoted,omitempty"`
	ChatSessionsDeleted  int      `json:"chat_sessions_deleted,omitempty"`
	ObjectsDeleted       int      `json:"objects_deleted,omitempty"`
	Cloud                string   `json:"cloud,omitempty"`
}

// RunAccountDeletionCleanup claims due deletions and works through them. When
// only is valid it claims just that deletion (the pass the request starts);
// otherwise it handles up to accountDeletionMaxPerRun of them (the scheduler
// tick). It returns how many it claimed.
func (h *Handler) RunAccountDeletionCleanup(ctx context.Context, only pgtype.UUID) int {
	claimed := 0
	for claimed < accountDeletionMaxPerRun {
		row, err := h.claimAccountDeletion(ctx, only)
		if isNotFound(err) {
			return claimed
		}
		if err != nil {
			slog.Warn("account deletion: claim failed", "error", err)
			return claimed
		}
		claimed++
		h.processAccountDeletion(ctx, row)
		if only.Valid {
			return claimed
		}
	}
	return claimed
}

func (h *Handler) claimAccountDeletion(ctx context.Context, only pgtype.UUID) (db.AccountDeletion, error) {
	if only.Valid {
		return h.Queries.ClaimAccountDeletionByID(ctx, db.ClaimAccountDeletionByIDParams{
			LeaseSeconds: accountDeletionLease.Seconds(),
			ID:           only,
		})
	}
	return h.Queries.ClaimAccountDeletion(ctx, accountDeletionLease.Seconds())
}

func (h *Handler) processAccountDeletion(ctx context.Context, row db.AccountDeletion) {
	var report accountDeletionReport
	if len(row.Report) > 0 {
		_ = json.Unmarshal(row.Report, &report)
	}
	// Bookkeeping must land even when the pass ran out of time.
	bookkeeping := context.WithoutCancel(ctx)
	userID := uuidToString(row.UserID)
	step := row.Step
	for step != accountDeletionStepDone {
		next, err := h.runAccountDeletionStep(ctx, row.ID, row.UserID, step, &report)
		if err != nil {
			h.retryAccountDeletion(bookkeeping, row, step, report, err)
			return
		}
		step = next
		raw, _ := json.Marshal(report)
		if step == accountDeletionStepDone && len(report.WorkspacesUnresolved) > 0 {
			// Everything else is done. The deletion stays open and comes
			// back to the workspaces once a day, so one whose subscription
			// has ended or that gained a successor is finished then; the
			// error log repeats until an operator resolves the rest.
			slog.Error("account deletion: workspaces left for an operator", "deletion_id", uuidToString(row.ID), "user_id", userID, "workspaces", report.WorkspacesUnresolved)
			if err := h.Queries.ParkAccountDeletion(bookkeeping, db.ParkAccountDeletionParams{
				ID:           row.ID,
				Step:         accountDeletionStepWorkspaces,
				Report:       raw,
				LastError:    pgtype.Text{String: "workspaces left for an operator", Valid: true},
				RetrySeconds: accountDeletionUnresolvedRecheck.Seconds(),
			}); err != nil {
				slog.Warn("account deletion: park failed", "deletion_id", uuidToString(row.ID), "error", err)
			}
			return
		}
		if step == accountDeletionStepDone {
			if err := h.Queries.CompleteAccountDeletion(bookkeeping, db.CompleteAccountDeletionParams{ID: row.ID, Report: raw}); err != nil {
				slog.Warn("account deletion: complete failed", "deletion_id", uuidToString(row.ID), "error", err)
				return
			}
			slog.Info("account deletion completed", "deletion_id", uuidToString(row.ID), "user_id", userID, "attempts", row.Attempts)
			return
		}
		if err := h.Queries.AdvanceAccountDeletion(bookkeeping, db.AdvanceAccountDeletionParams{ID: row.ID, Step: step, Report: raw}); err != nil {
			slog.Warn("account deletion: advance failed", "deletion_id", uuidToString(row.ID), "step", step, "error", err)
			return
		}
	}
}

func (h *Handler) retryAccountDeletion(ctx context.Context, row db.AccountDeletion, step string, report accountDeletionReport, cause error) {
	backoff := time.Duration(math.Pow(2, float64(min(row.Attempts, 10)))) * time.Minute
	if backoff > accountDeletionMaxBackoff {
		backoff = accountDeletionMaxBackoff
	}
	attrs := []any{
		"deletion_id", uuidToString(row.ID),
		"user_id", uuidToString(row.UserID),
		"step", step,
		"attempts", row.Attempts,
		"retry_in", backoff.String(),
		"error", cause,
	}
	if row.Attempts >= accountDeletionAlertAttempts {
		slog.Error("account deletion cleanup keeps failing", attrs...)
	} else {
		slog.Warn("account deletion cleanup step failed", attrs...)
	}
	msg := cause.Error()
	// A partial rune would make Postgres reject the entire update.
	msg = util.SanitizeTextForPostgres(msg)
	if len(msg) > 2000 {
		end := 2000
		for !utf8.RuneStart(msg[end]) {
			end--
		}
		msg = msg[:end]
	}
	raw, _ := json.Marshal(report)
	if err := h.Queries.RetryAccountDeletion(ctx, db.RetryAccountDeletionParams{
		ID:           row.ID,
		LastError:    pgtype.Text{String: step + ": " + msg, Valid: true},
		Report:       raw,
		RetrySeconds: backoff.Seconds(),
	}); err != nil {
		slog.Warn("account deletion: release failed; the lease will expire", "deletion_id", uuidToString(row.ID), "error", err)
	}
}

// runAccountDeletionStep runs one step and returns the next one.
func (h *Handler) runAccountDeletionStep(ctx context.Context, deletionID, userID pgtype.UUID, step string, report *accountDeletionReport) (string, error) {
	switch step {
	case accountDeletionStepWorkspaces:
		return accountDeletionStepPersonalData, h.accountDeletionWorkspaces(ctx, userID, report)
	case accountDeletionStepPersonalData:
		return accountDeletionStepObjects, h.accountDeletionPersonalData(ctx, deletionID, userID, report)
	case accountDeletionStepObjects:
		return accountDeletionStepExternal, h.accountDeletionObjects(ctx, deletionID, userID, report)
	case accountDeletionStepExternal:
		return accountDeletionStepDone, h.accountDeletionExternal(ctx, userID, report)
	default:
		return "", fmt.Errorf("unknown account deletion step %q", step)
	}
}

// accountDeletionWorkspaces deletes the workspaces the person confirmed for
// deletion, as long as nobody else is in them, and leaves the rest the way
// LeaveWorkspace does. A workspace not
// confirmed is never deleted, even if the account is alone in it now: it is
// handed to a successor, or, with nobody to take it, reported. It reads the
// memberships that remain on every run, so a rerun picks up where the last
// one stopped, and re-examines the workspaces reported last time.
func (h *Handler) accountDeletionWorkspaces(ctx context.Context, userID pgtype.UUID, report *accountDeletionReport) error {
	workspaces, err := h.Queries.ListAccountDeletionWorkspaces(ctx, userID)
	if err != nil {
		return err
	}
	planned := make(map[string]bool, len(report.PlannedWorkspaceDeletes))
	for _, id := range report.PlannedWorkspaceDeletes {
		planned[id] = true
	}
	report.WorkspacesUnresolved = nil
	for _, ws := range workspaces {
		wsID := uuidToString(ws.WorkspaceID)
		// The deletion closed the ways in when it committed, so a confirmed
		// workspace should still be the account's alone. That is settled
		// again right before anything in it is deleted, against joins under
		// way; if someone is in it, their work is not deleted with it: it is
		// handed over like any other workspace.
		alone := false
		if planned[wsID] {
			members, err := h.closeConfirmedWorkspace(ctx, userID, ws.WorkspaceID)
			if err != nil {
				return fmt.Errorf("close workspace %s: %w", wsID, err)
			}
			alone = members <= 1
		}
		if alone {
			// The same rule as deleting a workspace, checked again right
			// before its data goes: it may have been subscribed to since
			// the deletion committed.
			live, err := h.workspaceSubscriptionBlocksDelete(ctx, wsID, uuidToString(userID), "")
			if err != nil {
				return fmt.Errorf("check subscription of workspace %s: %w", wsID, err)
			}
			if live {
				slog.Error("account deletion: workspace still has a renewing subscription; left for an operator", "workspace_id", wsID, "user_id", uuidToString(userID))
				report.WorkspacesUnresolved = append(report.WorkspacesUnresolved, wsID)
				continue
			}
			if err := h.deleteWorkspaceData(ctx, ws.WorkspaceID, uuidToString(userID), securityaudit.Event{
				ActorType: securityaudit.ActorSystem,
				Details: map[string]any{
					"reason":          "account_deleted",
					"account_user_id": uuidToString(userID),
				},
			}); err != nil {
				return fmt.Errorf("delete workspace %s: %w", wsID, err)
			}
			report.WorkspacesDeleted = append(report.WorkspacesDeleted, wsID)
			continue
		}
		err := h.accountDeletionLeaveWorkspace(ctx, userID, ws, report)
		if errors.Is(err, errNoOwnerSuccessor) {
			// Nothing else in the deletion depends on this workspace, so
			// the rest goes ahead; the account stays its owner until an
			// operator resolves it.
			slog.Error("account deletion: no one can take over the workspace", "workspace_id", wsID, "user_id", uuidToString(userID))
			report.WorkspacesUnresolved = append(report.WorkspacesUnresolved, wsID)
			continue
		}
		if err != nil {
			return fmt.Errorf("leave workspace %s: %w", wsID, err)
		}
		report.WorkspacesLeft = append(report.WorkspacesLeft, wsID)
	}
	return nil
}

// closeConfirmedWorkspace closes a workspace confirmed for deletion to joins
// again and counts its members once every join under way has finished, and,
// when the account is alone in it, marks it pending deletion; see
// closeWorkspaceToJoins. CreateMember adds nobody to it after that, so the
// count holds through the deletion that follows, however long the
// subscription check or a parked retry takes.
func (h *Handler) closeConfirmedWorkspace(ctx context.Context, userID, wsID pgtype.UUID) (int64, error) {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	members, revoked, err := h.closeWorkspaceToJoins(ctx, h.Queries.WithTx(tx), wsID, true)
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	h.publishRevokedInvitations(ctx, uuidToString(userID), revoked)
	return members, nil
}

// errNoOwnerSuccessor means nobody but guests, or nobody at all, is left to
// take over a workspace.
var errNoOwnerSuccessor = errors.New("no admin or member can take over the workspace")

func (h *Handler) accountDeletionLeaveWorkspace(ctx context.Context, userID pgtype.UUID, ws db.ListAccountDeletionWorkspacesRow, report *accountDeletionReport) error {
	// The deletion worker leaves on the account's behalf. The label stays
	// empty: an email snapshot would outlive the account it describes.
	left := memberAuditEvent(securityaudit.ActionMemberLeft, ws.WorkspaceID, userID, "", map[string]any{
		"member_id": uuidToString(ws.MemberID),
		"role":      ws.Role,
		"reason":    "account_deleted",
	})
	left.ActorType = securityaudit.ActorSystem
	result, err := h.revokeAndRemoveMember(ctx, ws.WorkspaceID, userID, ws.MemberID, userID, left)
	if errors.Is(err, errLastOwner) {
		// The deletion checked under lock that another owner existed, but
		// that owner may have left since, or a member may have joined a
		// workspace that had nobody else. Hand the workspace on instead of
		// leaving it without an owner.
		if err := h.promoteAccountDeletionSuccessor(ctx, ws.WorkspaceID, userID, report); err != nil {
			return err
		}
		result, err = h.revokeAndRemoveMember(ctx, ws.WorkspaceID, userID, ws.MemberID, userID, left)
	}
	if err != nil {
		return err
	}

	wsID := uuidToString(ws.WorkspaceID)
	uid := uuidToString(userID)
	h.settleMemberCapacityRelease(ctx, uuid.UUID(ws.WorkspaceID.Bytes), uuid.UUID(ws.MemberID.Bytes))
	h.MembershipCache.Invalidate(ctx, uid, wsID)
	logRevocation(result, wsID, uid, "reason", "account_deleted")
	h.publishRevocation(ctx, result, wsID, "member", uid)
	h.publish(protocol.EventMemberRemoved, wsID, "member", uid, map[string]any{
		"member_id":    uuidToString(ws.MemberID),
		"workspace_id": wsID,
		"user_id":      uid,
	})
	h.notifyDaemonWorkspacesChanged(uid)
	return nil
}

// promoteAccountDeletionSuccessor makes the earliest admin, otherwise the
// earliest member, an owner of a workspace whose only owner is the deleted
// account. Guests are never promoted; a workspace with only guests left is
// reported and retried until someone resolves it.
func (h *Handler) promoteAccountDeletionSuccessor(ctx context.Context, workspaceID, userID pgtype.UUID, report *accountDeletionReport) error {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)

	owners, err := qtx.LockWorkspaceOwners(ctx, workspaceID)
	if err != nil {
		return err
	}
	if len(owners) > 1 {
		// Another owner appeared meanwhile; the removal can go ahead.
		return nil
	}
	candidates, err := qtx.ListOwnerSuccessorCandidates(ctx, db.ListOwnerSuccessorCandidatesParams{
		WorkspaceID: workspaceID, UserID: userID,
	})
	if err != nil {
		return err
	}
	if len(candidates) == 0 {
		return errNoOwnerSuccessor
	}
	promoted, err := qtx.UpdateMemberRole(ctx, db.UpdateMemberRoleParams{ID: candidates[0].ID, Role: "owner"})
	if err != nil {
		return err
	}
	audit := memberRoleChangeAuditEvents(candidates[0], h.auditUserEmail(ctx, candidates[0].UserID), "owner", uuidToString(userID))
	for i := range audit {
		audit[i].ActorType = securityaudit.ActorSystem
		audit[i].Details["reason"] = "account_deleted"
	}
	if err := recordAuditEvents(ctx, qtx, audit); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}

	wsID := uuidToString(workspaceID)
	h.MembershipCache.Invalidate(ctx, uuidToString(promoted.UserID), wsID)
	report.OwnersPromoted = append(report.OwnersPromoted, uuidToString(promoted.ID))
	slog.Info("account deletion: workspace owner promoted", "workspace_id", wsID, "member_id", uuidToString(promoted.ID))
	if user, err := h.Queries.GetUser(ctx, promoted.UserID); err == nil {
		h.publish(protocol.EventMemberUpdated, wsID, "member", uuidToString(userID), map[string]any{
			"member": h.memberWithUserResponse(promoted, user),
		})
	}
	return nil
}

// accountDeletionPersonalData removes what only ever belonged to the account:
// its chats (with their files) and the per-user rows listed in
// DeletePersonalDataByUser, plus any Qoder connection it made.
func (h *Handler) accountDeletionPersonalData(ctx context.Context, deletionID, userID pgtype.UUID, report *accountDeletionReport) error {
	sessions, err := h.Queries.ListAccountDeletionChatSessions(ctx, userID)
	if err != nil {
		return err
	}
	for _, session := range sessions {
		if err := h.deleteAccountChatSession(ctx, deletionID, session, report); err != nil {
			return fmt.Errorf("delete chat session %s: %w", uuidToString(session.ID), err)
		}
		report.ChatSessionsDeleted++
	}

	if err := h.Queries.DeletePersonalDataByUser(ctx, userID); err != nil {
		return err
	}
	// The security audit trail outlives the account until retention removes
	// it; only the personal snapshots (email, user agent) and the address
	// history go now.
	if err := securityaudit.AnonymizeActor(ctx, h.TxStarter, userID); err != nil {
		return fmt.Errorf("anonymize security audit trail: %w", err)
	}

	// A Qoder connection's journal holds remote sessions that must be
	// cancelled before the row goes; the connection was stopped when the
	// deletion committed.
	connWorkspaces, err := h.Queries.ListCloudAgentConnectionWorkspacesByOwner(ctx, userID)
	if err != nil {
		return err
	}
	for _, ws := range connWorkspaces {
		cleanupCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		_ = h.cleanupQoderJournal(cleanupCtx, uuidToString(ws))
		cancel()
	}
	if _, err := h.Queries.DeleteDrainedCloudAgentConnectionsByOwner(ctx, userID); err != nil {
		return err
	}
	remaining, err := h.Queries.ListCloudAgentConnectionWorkspacesByOwner(ctx, userID)
	if err != nil {
		return err
	}
	if len(remaining) > 0 {
		return fmt.Errorf("remote cleanup pending for %d Qoder connection(s)", len(remaining))
	}
	return nil
}

// deleteAccountChatSession deletes one of the account's chats with the rows
// of its files, and records the files' stored objects as pending in the same
// transaction. The objects step deletes them.
func (h *Handler) deleteAccountChatSession(ctx context.Context, deletionID pgtype.UUID, session db.ChatSession, report *accountDeletionReport) error {
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	// DeleteChatSessionRows locks the session before it reads the files: an
	// upload binding a file to it either committed already and is deleted
	// with it, or waits on that lock and is refused once the session is gone
	// (UploadFile then deletes the object it stored).
	deleted, err := service.DeleteChatSessionRows(ctx, qtx, session)
	if errors.Is(err, service.ErrChatSessionAlreadyDeleted) {
		return nil
	}
	if err != nil {
		return err
	}
	keys := h.storedObjectKeys(deleted.AttachmentURLs)
	if len(keys) > 0 {
		if err := qtx.AppendAccountDeletionPendingObjects(ctx, db.AppendAccountDeletionPendingObjectsParams{ID: deletionID, Keys: keys}); err != nil {
			return err
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	workspaceID := uuidToString(session.WorkspaceID)
	if h.TaskService != nil {
		h.TaskService.BroadcastCancelledTasks(ctx, workspaceID, deleted.Cancelled, deleted.ReactionTargets)
	}
	if h.ConnectedApps != nil {
		h.ConnectedApps.RequestsCancelled(ctx, deleted.CancelledAppRequests...)
	}
	return nil
}

// storedObjectKeys maps attachment URLs to the storage keys behind them,
// thumbnails included, the way deleteS3Objects does.
func (h *Handler) storedObjectKeys(urls []string) []string {
	if h.Storage == nil {
		return nil
	}
	keys := make([]string, 0, len(urls))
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
	return keys
}

// deleteStoredObjects deletes keys and, unlike deleteS3Objects, reports a
// failure, so the cleanup keeps them pending and retries. Both bundled
// backends report one; a storage without DeleteObjects is best-effort.
func (h *Handler) deleteStoredObjects(ctx context.Context, keys []string) error {
	if h.Storage == nil || len(keys) == 0 {
		return nil
	}
	if store, ok := h.Storage.(storage.PrefixStorage); ok {
		return store.DeleteObjects(ctx, keys)
	}
	h.Storage.DeleteKeys(ctx, keys)
	return nil
}

// accountDeletionObjects deletes the objects of the account's deleted chat
// files, its avatar and the files stored under its own prefix (uploads made
// outside any workspace). Other workspace files are content: they stay with
// their workspace or went with it. Nothing is dropped from the report until
// storage has confirmed the delete.
func (h *Handler) accountDeletionObjects(ctx context.Context, deletionID, userID pgtype.UUID, report *accountDeletionReport) error {
	// Read from the row, not the report this run holds: they were written in
	// the transactions that deleted their rows, which may have committed
	// even where this run saw an error.
	pending, err := h.Queries.GetAccountDeletionPendingObjects(ctx, deletionID)
	if err != nil {
		return err
	}
	if len(pending) > 0 {
		if err := h.deleteStoredObjects(ctx, pending); err != nil {
			return fmt.Errorf("chat files: %w", err)
		}
		if err := h.Queries.RemoveAccountDeletionPendingObjects(ctx, db.RemoveAccountDeletionPendingObjectsParams{ID: deletionID, Keys: pending}); err != nil {
			return err
		}
		report.ObjectsDeleted += len(pending)
	}
	if h.Storage == nil {
		report.PendingAvatarURL = ""
		return nil
	}
	if report.PendingAvatarURL != "" {
		if err := h.deleteAccountAvatar(ctx, userID, report.PendingAvatarURL); err != nil {
			return fmt.Errorf("avatar: %w", err)
		}
		report.PendingAvatarURL = ""
	}
	store, ok := h.Storage.(storage.PrefixStorage)
	if !ok {
		return nil
	}
	deleted, err := storage.DeletePrefix(ctx, store, "users/"+uuidToString(userID)+"/")
	report.ObjectsDeleted += deleted
	return err
}

// deleteAccountAvatar removes the object behind an avatar URL when this
// deployment stored it for the account: an unbound upload of the account's in
// a workspace, or anything under its own prefix (removed with that prefix).
// An external picture (a Google profile photo) or an object the operator put
// in the bucket is left alone.
func (h *Handler) deleteAccountAvatar(ctx context.Context, userID pgtype.UUID, avatarURL string) error {
	key := h.ownedStorageKey(avatarURL)
	if key == "" || !strings.HasPrefix(key, workspaceUploadNamespace) {
		return nil
	}
	attID, ok := attachmentIDFromStorageKey(key)
	if !ok {
		return nil
	}
	att, err := h.Queries.GetAttachmentByIDOnly(ctx, attID)
	if isNotFound(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if att.UploaderType != "member" || att.UploaderID != userID || attachmentIsBound(att) || att.SourceContextID.Valid {
		return nil
	}
	// Object first, and only on a confirmed delete is the row removed: a
	// failure leaves both for the next run.
	if err := h.deleteStoredObjects(ctx, h.storedObjectKeys([]string{avatarURL})); err != nil {
		return err
	}
	_, err = h.Queries.DeleteAccountAvatarAttachment(ctx, db.DeleteAccountAvatarAttachmentParams{ID: attID, UserID: userID})
	return err
}

// accountDeletionExternal tells multica-cloud. It is skipped when not
// configured, which the report records.
func (h *Handler) accountDeletionExternal(ctx context.Context, userID pgtype.UUID, report *accountDeletionReport) error {
	id := uuidToString(userID)
	if report.Cloud == "" || report.Cloud == "failed" {
		if h.CloudClient == nil || !h.CloudClient.Enabled() {
			report.Cloud = "skipped"
			return nil
		}
		resp, err := h.CloudClient.Do(ctx, cloudclient.Request{
			Method: http.MethodPost,
			Path:   "/api/v1/users/" + id + "/deleted",
			Body:   []byte(`{}`),
			UserID: id,
			Op:     "account_deletion",
		})
		if err == nil && resp.StatusCode/100 != 2 {
			err = fmt.Errorf("status %d", resp.StatusCode)
		}
		if err != nil {
			report.Cloud = "failed"
			return fmt.Errorf("multica-cloud: %w", err)
		}
		report.Cloud = "notified"
	}
	return nil
}
