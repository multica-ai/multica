package handler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/cloudclient"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/twofactor"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Self-service account deletion (MUL-10578).
//
// The account row stays as a tombstone so the content it authored keeps a
// valid author; everything personal is removed. The flow is:
//
//  1. GET  /api/me/deletion/preflight — what blocks the deletion, which
//     workspaces go with the account, which ones it leaves.
//  2. POST /api/me/deletion/code — the account email typed back in, then a
//     code sent only for deletion (stored as a purpose-keyed digest).
//  3. POST /api/me/deletion — email + code. The checks run again, and one
//     transaction turns the account into a tombstone, deletes every
//     credential and records an account_deletion row. That commit is the
//     point of no return: every credential is refused from then on.
//  4. The cleanup job (account_deletion_cleanup.go) leaves or deletes the
//     workspaces and removes the remaining personal data.

const (
	accountDeletionCodeTTL      = 10 * time.Minute
	accountDeletionCodeInterval = 60 * time.Second
	// accountDeletionPlanAttempts bounds how often a deletion re-runs its
	// checks because its workspaces changed under it.
	accountDeletionPlanAttempts = 3

	accountDeletionBlockerSoleOwner          = "sole_owner"
	accountDeletionBlockerBillingPayer       = "billing_payer"
	accountDeletionBlockerBillingCheckFailed = "billing_check_failed"
	// A workspace that would be deleted with the account still has a
	// subscription that renews; the same rule DeleteWorkspace applies.
	accountDeletionBlockerSubscriptionActive = "subscription_active"

	accountDeletionSessionOnlyMessage = "account deletion requires a signed-in session"
)

type AccountDeletionWorkspaceResponse struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Slug        string `json:"slug"`
	Role        string `json:"role"`
	MemberCount int64  `json:"member_count"`
}

type AccountDeletionBlockerResponse struct {
	// sole_owner: the account is the only owner of a workspace that has other
	// members. billing_payer: the account pays for a workspace subscription
	// that still renews (Multica Cloud decides; one set to cancel does not).
	// subscription_active: a workspace deleted with the account has a
	// subscription that renews. billing_check_failed: a billing check could
	// not run; retry later.
	Kind      string                            `json:"kind"`
	Workspace *AccountDeletionWorkspaceResponse `json:"workspace"`
}

type AccountDeletionPreflightResponse struct {
	Email     string                           `json:"email"`
	CanDelete bool                             `json:"can_delete"`
	Blockers  []AccountDeletionBlockerResponse `json:"blockers"`
	// Workspaces nobody else belongs to; they are deleted with the account.
	WorkspacesToDelete []AccountDeletionWorkspaceResponse `json:"workspaces_to_delete"`
	// Workspaces the account leaves; what it wrote there stays.
	WorkspacesToLeave []AccountDeletionWorkspaceResponse `json:"workspaces_to_leave"`
}

type AccountDeletionCodeRequest struct {
	Email string `json:"email"`
}

type AccountDeletionRequest struct {
	Email string `json:"email"`
	Code  string `json:"code"`
	// WorkspaceIDsToDelete are the workspaces the person confirmed will be
	// deleted with the account (the preflight's workspaces_to_delete). The
	// deletion never deletes a workspace outside this list: if one more
	// would be deleted now, it answers account_deletion_changed with the new
	// preflight for the person to confirm again.
	WorkspaceIDsToDelete []string `json:"workspace_ids_to_delete"`
}

// accountDeletionPlan is the preflight evaluated for one account.
type accountDeletionPlan struct {
	Blockers           []AccountDeletionBlockerResponse
	WorkspacesToDelete []AccountDeletionWorkspaceResponse
	WorkspacesToLeave  []AccountDeletionWorkspaceResponse
}

func (p accountDeletionPlan) response(email string) AccountDeletionPreflightResponse {
	return AccountDeletionPreflightResponse{
		Email:              email,
		CanDelete:          len(p.Blockers) == 0,
		Blockers:           nonNilSlice(p.Blockers),
		WorkspacesToDelete: nonNilSlice(p.WorkspacesToDelete),
		WorkspacesToLeave:  nonNilSlice(p.WorkspacesToLeave),
	}
}

func nonNilSlice[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

func accountDeletionWorkspace(row db.ListAccountDeletionWorkspacesRow) AccountDeletionWorkspaceResponse {
	return AccountDeletionWorkspaceResponse{
		ID:          uuidToString(row.WorkspaceID),
		Name:        row.WorkspaceName,
		Slug:        row.WorkspaceSlug,
		Role:        row.Role,
		MemberCount: row.MemberCount,
	}
}

// planAccountDeletion classifies the account's workspaces and collects what
// blocks the deletion. The billing check calls Multica Cloud when it is
// configured; a failed call is itself a blocker, so nobody is deleted while
// they may still be paying for a workspace.
func (h *Handler) planAccountDeletion(ctx context.Context, q *db.Queries, userID pgtype.UUID) (accountDeletionPlan, error) {
	rows, err := q.ListAccountDeletionWorkspaces(ctx, userID)
	if err != nil {
		return accountDeletionPlan{}, err
	}
	var plan accountDeletionPlan
	byID := make(map[string]AccountDeletionWorkspaceResponse, len(rows))
	for _, row := range rows {
		ws := accountDeletionWorkspace(row)
		byID[ws.ID] = ws
		switch {
		case row.MemberCount <= 1:
			plan.WorkspacesToDelete = append(plan.WorkspacesToDelete, ws)
		case row.Role == "owner" && row.OwnerCount <= 1:
			wsCopy := ws
			plan.Blockers = append(plan.Blockers, AccountDeletionBlockerResponse{Kind: accountDeletionBlockerSoleOwner, Workspace: &wsCopy})
			plan.WorkspacesToLeave = append(plan.WorkspacesToLeave, ws)
		default:
			plan.WorkspacesToLeave = append(plan.WorkspacesToLeave, ws)
		}
	}

	for _, ws := range plan.WorkspacesToDelete {
		live, err := h.workspaceSubscriptionBlocksDelete(ctx, ws.ID, uuidToString(userID), "")
		if err != nil {
			slog.Warn("account deletion: subscription check failed", "user_id", uuidToString(userID), "workspace_id", ws.ID, "error", err)
			plan.Blockers = append(plan.Blockers, AccountDeletionBlockerResponse{Kind: accountDeletionBlockerBillingCheckFailed})
			return plan, nil
		}
		if live {
			wsCopy := ws
			plan.Blockers = append(plan.Blockers, AccountDeletionBlockerResponse{Kind: accountDeletionBlockerSubscriptionActive, Workspace: &wsCopy})
		}
	}

	payerWorkspaces, err := h.accountDeletionPayerWorkspaces(ctx, uuidToString(userID))
	if err != nil {
		slog.Warn("account deletion: billing payer check failed", "user_id", uuidToString(userID), "error", err)
		plan.Blockers = append(plan.Blockers, AccountDeletionBlockerResponse{Kind: accountDeletionBlockerBillingCheckFailed})
		return plan, nil
	}
	for _, rawID := range payerWorkspaces {
		id := uuid.MustParse(rawID) // validated by accountDeletionPayerWorkspaces
		wsID := id.String()
		ws, ok := byID[wsID]
		if !ok {
			workspace, err := q.GetWorkspace(ctx, pgtype.UUID{Bytes: id, Valid: true})
			if err != nil {
				// A subscription of a workspace that no longer exists
				// still has a payer; show it without a name.
				ws = AccountDeletionWorkspaceResponse{ID: wsID}
			} else {
				ws = AccountDeletionWorkspaceResponse{ID: wsID, Name: workspace.Name, Slug: workspace.Slug}
			}
		}
		wsCopy := ws
		plan.Blockers = append(plan.Blockers, AccountDeletionBlockerResponse{Kind: accountDeletionBlockerBillingPayer, Workspace: &wsCopy})
	}
	return plan, nil
}

// accountDeletionPayerWorkspaces asks Multica Cloud which workspace
// subscriptions the user pays for. Without Multica Cloud there is no billing
// and nothing to check.
func (h *Handler) accountDeletionPayerWorkspaces(ctx context.Context, userID string) ([]string, error) {
	if h.CloudClient == nil || !h.CloudClient.Enabled() {
		return nil, nil
	}
	resp, err := h.CloudClient.Do(ctx, cloudclient.Request{
		Method: http.MethodGet,
		Path:   "/api/v1/users/" + userID + "/deletion-blockers",
		UserID: userID,
		Op:     "account_deletion",
	})
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("multica-cloud deletion blockers: status %d", resp.StatusCode)
	}
	// Only an explicit list proves the answer: a missing or null field, or an
	// id that is not a UUID, fails the check rather than reading as "pays for
	// nothing".
	var body struct {
		PayerWorkspaceIDs *[]string `json:"payer_workspace_ids"`
	}
	if err := json.Unmarshal(resp.Body, &body); err != nil {
		return nil, fmt.Errorf("multica-cloud deletion blockers: %w", err)
	}
	if body.PayerWorkspaceIDs == nil {
		return nil, errors.New("multica-cloud deletion blockers: payer_workspace_ids missing")
	}
	for _, id := range *body.PayerWorkspaceIDs {
		if _, err := uuid.Parse(id); err != nil {
			return nil, fmt.Errorf("multica-cloud deletion blockers: invalid workspace id %q", id)
		}
	}
	return *body.PayerWorkspaceIDs, nil
}

// requireAccountDeletionSession admits only a person signed in through a
// session: task tokens are refused by the route, and personal access tokens
// are refused here because they outlive the session that should confirm
// something this destructive.
func requireAccountDeletionSession(w http.ResponseWriter, r *http.Request) (string, bool) {
	if isMachineCredentialActor(r) || middleware.IsPersonalAccessToken(r.Context()) {
		writeError(w, http.StatusForbidden, accountDeletionSessionOnlyMessage)
		return "", false
	}
	return requireUserID(w, r)
}

func (h *Handler) loadLiveUser(w http.ResponseWriter, r *http.Request, userID string) (db.User, bool) {
	id, ok := parseUUIDOrBadRequest(w, userID, "user id")
	if !ok {
		return db.User{}, false
	}
	user, err := h.Queries.GetUser(r.Context(), id)
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "user not found")
			return db.User{}, false
		}
		writeError(w, http.StatusInternalServerError, "failed to load user")
		return db.User{}, false
	}
	if user.DeletedAt.Valid {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(auth.AccountDeletedBody))
		return db.User{}, false
	}
	return user, true
}

func normalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// writeAccountDeletionChanged answers a deletion whose workspaces to delete
// grew beyond what the person confirmed, with the current preflight.
func writeAccountDeletionChanged(w http.ResponseWriter, plan accountDeletionPlan, email string) {
	writeJSON(w, http.StatusConflict, map[string]any{
		"error":     "more workspaces would now be deleted with your account; review them and confirm again",
		"code":      "account_deletion_changed",
		"preflight": plan.response(email),
	})
}

func writeAccountDeletionBlocked(w http.ResponseWriter, plan accountDeletionPlan, email string) {
	writeJSON(w, http.StatusConflict, map[string]any{
		"error":    "account deletion is blocked",
		"code":     "account_deletion_blocked",
		"blockers": plan.response(email).Blockers,
	})
}

// GetAccountDeletionPreflight — GET /api/me/deletion/preflight
func (h *Handler) GetAccountDeletionPreflight(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireAccountDeletionSession(w, r)
	if !ok {
		return
	}
	user, ok := h.loadLiveUser(w, r, userID)
	if !ok {
		return
	}
	plan, err := h.planAccountDeletion(r.Context(), h.Queries, user.ID)
	if err != nil {
		slog.Warn("account deletion preflight failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to check account deletion")
		return
	}
	writeJSON(w, http.StatusOK, plan.response(user.Email))
}

// SendAccountDeletionCode — POST /api/me/deletion/code
//
// The caller types the account email back in. The code is separate from
// sign-in codes: it is stored, rate-limited and redeemed under the
// account_deletion purpose and keyed with its own digest key.
func (h *Handler) SendAccountDeletionCode(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireAccountDeletionSession(w, r)
	if !ok {
		return
	}
	var req AccountDeletionCodeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	user, ok := h.loadLiveUser(w, r, userID)
	if !ok {
		return
	}
	email := normalizeEmail(user.Email)
	if normalizeEmail(req.Email) != email {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "email does not match your account", "code": "email_mismatch"})
		return
	}

	plan, err := h.planAccountDeletion(r.Context(), h.Queries, user.ID)
	if err != nil {
		slog.Warn("account deletion code: preflight failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to check account deletion")
		return
	}
	if len(plan.Blockers) > 0 {
		writeAccountDeletionBlocked(w, plan, user.Email)
		return
	}

	latest, err := h.Queries.GetLatestCodeByEmail(r.Context(), db.GetLatestCodeByEmailParams{
		Email: email, Purpose: auth.VerificationPurposeAccountDeletion,
	})
	if err == nil && time.Since(latest.CreatedAt.Time) < accountDeletionCodeInterval {
		writeError(w, http.StatusTooManyRequests, "please wait before requesting another code")
		return
	}

	code, err := generateCode()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to generate code")
		return
	}
	if err := h.Queries.InvalidateActiveVerificationCodes(r.Context(), db.InvalidateActiveVerificationCodesParams{
		Email: email, Purpose: auth.VerificationPurposeAccountDeletion,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to store verification code")
		return
	}
	if _, err := h.Queries.CreateVerificationCode(r.Context(), db.CreateVerificationCodeParams{
		Email:     email,
		CodeHash:  auth.HashVerificationCodeFor(auth.VerificationPurposeAccountDeletion, email, code),
		ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(accountDeletionCodeTTL), Valid: true},
		Purpose:   auth.VerificationPurposeAccountDeletion,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to store verification code")
		return
	}

	workspaceNames := make([]string, 0, len(plan.WorkspacesToDelete))
	for _, ws := range plan.WorkspacesToDelete {
		workspaceNames = append(workspaceNames, ws.Name)
	}
	if err := h.EmailService.SendAccountDeletionCode(service.AccountDeletionCodeEmail{
		To:                   email,
		Code:                 code,
		Language:             user.Language.String,
		ExpiresIn:            accountDeletionCodeTTL,
		SoleMemberWorkspaces: workspaceNames,
	}); err != nil {
		slog.Error("failed to send account deletion code", "user_id", userID, "error", err)
		writeError(w, http.StatusInternalServerError, "failed to send verification code")
		return
	}
	slog.Info("account deletion code sent", logger.RequestAttrs(r)...)
	writeJSON(w, http.StatusOK, map[string]string{"message": "Verification code sent"})
}

const (
	// workspaceDeletionPendingCode answers a join to a workspace an account
	// deletion is deleting (workspace.deletion_pending_at).
	workspaceDeletionPendingCode    = "workspace_deletion_pending"
	workspaceDeletionPendingMessage = "this workspace is being deleted"
)

// revokedInvitation is an invitation the deletion revoked, for the events
// that follow its commit.
type revokedInvitation struct {
	ID            pgtype.UUID
	WorkspaceID   pgtype.UUID
	InviteeUserID pgtype.UUID
}

// accountDeletionCommit is what the deletion transaction changed, for the
// side effects that follow its commit.
type accountDeletionCommit struct {
	deletion              db.AccountDeletion
	credentials           revokedCredentials
	revokedInvitations    []revokedInvitation
	deletedWorkspaceNames []string
	// Every workspace the account belonged to when the deletion committed.
	workspaceIDs []string
}

var (
	errAccountDeletionCodeUsed = errors.New("verification code already used")
	// errAccountDeletionPlanChanged means the transaction found a workspace
	// to delete that the checks before it did not cover: billing, and
	// whether the person confirmed it.
	errAccountDeletionPlanChanged = errors.New("workspaces to delete changed")
	errAccountAlreadyDeleted      = errors.New("account already deleted")
)

// accountDeletionBlockedError carries the blockers found under lock.
type accountDeletionBlockedError struct{ plan accountDeletionPlan }

func (accountDeletionBlockedError) Error() string { return "account deletion is blocked" }

// DeleteAccount — POST /api/me/deletion
func (h *Handler) DeleteAccount(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireAccountDeletionSession(w, r)
	if !ok {
		return
	}
	var req AccountDeletionRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	code := strings.TrimSpace(req.Code)
	if code == "" {
		writeError(w, http.StatusBadRequest, "code is required")
		return
	}
	confirmedDeletes := make(map[string]bool, len(req.WorkspaceIDsToDelete))
	for _, raw := range req.WorkspaceIDsToDelete {
		id, err := uuid.Parse(strings.TrimSpace(raw))
		if err != nil {
			writeError(w, http.StatusBadRequest, "invalid workspace id in workspace_ids_to_delete")
			return
		}
		confirmedDeletes[id.String()] = true
	}
	user, ok := h.loadLiveUser(w, r, userID)
	if !ok {
		return
	}
	// The address is read once here and kept in memory only: after the
	// commit the account no longer carries it.
	email := normalizeEmail(user.Email)
	if normalizeEmail(req.Email) != email {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "email does not match your account", "code": "email_mismatch"})
		return
	}

	// Same per-email lockout as sign-in: failed attempts across both kinds
	// of code count together.
	lockout, err := h.Queries.GetVerificationCodeLockout(r.Context(), email)
	if err != nil && !isNotFound(err) {
		writeError(w, http.StatusInternalServerError, "failed to verify code")
		return
	}
	if err == nil && lockout.LockedUntil.Valid && lockout.LockedUntil.Time.After(time.Now()) {
		retryAfter := int(math.Ceil(time.Until(lockout.LockedUntil.Time).Seconds()))
		if retryAfter < 1 {
			retryAfter = 1
		}
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
		writeError(w, http.StatusTooManyRequests, "too many failed attempts, please try again later")
		return
	}

	// The attempt is claimed outside the deletion transaction so a wrong
	// code counts even though nothing else commits.
	dbCode, err := h.Queries.ConsumeVerificationCodeAttempt(r.Context(), db.ConsumeVerificationCodeAttemptParams{
		Email: email, Purpose: auth.VerificationPurposeAccountDeletion,
	})
	if err != nil {
		if isNotFound(err) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid or expired code", "code": "invalid_code"})
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to verify code")
		return
	}
	matched := isDevVerificationCode(code) ||
		auth.VerifyVerificationCodeHashFor(auth.VerificationPurposeAccountDeletion, email, code, dbCode.CodeHash)
	if !matched {
		h.recordVerificationFailure(r.Context(), email)
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid or expired code", "code": "invalid_code"})
		return
	}

	// Nothing is deleted that the person did not confirm: a workspace to
	// delete outside their list (a co-owner left since they saw it) sends
	// them back to review the new list. The billing checks are network
	// calls, so they run before the transaction, which re-reads the
	// workspaces under lock; if its list differs from the one just checked,
	// it refuses, and the checks run again.
	var commit accountDeletionCommit
	for attempt := 0; ; attempt++ {
		plan, err := h.planAccountDeletion(r.Context(), h.Queries, user.ID)
		if err != nil {
			slog.Warn("account deletion: preflight failed", append(logger.RequestAttrs(r), "error", err)...)
			writeError(w, http.StatusInternalServerError, "failed to delete account")
			return
		}
		if len(plan.Blockers) > 0 {
			writeAccountDeletionBlocked(w, plan, user.Email)
			return
		}
		checked := make(map[string]bool, len(plan.WorkspacesToDelete))
		for _, ws := range plan.WorkspacesToDelete {
			if !confirmedDeletes[ws.ID] {
				writeAccountDeletionChanged(w, plan, user.Email)
				return
			}
			checked[ws.ID] = true
		}
		commit, err = h.commitAccountDeletion(r.Context(), user.ID, email, dbCode.ID, accountDeletionRequestedVia(r), checked)
		if errors.Is(err, errAccountDeletionPlanChanged) && attempt < accountDeletionPlanAttempts-1 {
			// Re-planning either finds the new workspace outside the
			// confirmed list and asks again, or checks it.
			continue
		}
		if errors.Is(err, errAccountDeletionPlanChanged) {
			if fresh, planErr := h.planAccountDeletion(r.Context(), h.Queries, user.ID); planErr == nil {
				writeAccountDeletionChanged(w, fresh, user.Email)
				return
			}
		}
		if !h.writeAccountDeletionCommitError(w, r, err, user.Email) {
			return
		}
		break
	}

	// The deletion has committed: what follows must run even if the client
	// has gone away.
	afterCtx := context.WithoutCancel(r.Context())
	h.afterAccountDeletionCommit(afterCtx, userID, commit)
	slog.Info("account deleted", append(logger.RequestAttrs(r), "deletion_id", uuidToString(commit.deletion.ID))...)

	if err := h.EmailService.SendAccountDeletedEmail(service.AccountDeletedEmail{
		To:                email,
		Language:          user.Language.String,
		DeletedAt:         commit.deletion.CreatedAt.Time,
		DeletedWorkspaces: commit.deletedWorkspaceNames,
	}); err != nil {
		slog.Warn("failed to send account deleted email", "user_id", userID, "error", err)
	}

	auth.ClearAuthCookies(w)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})

	// The rest runs in the background on its own deadline; the cleanup job
	// retries whatever this pass does not finish.
	deletionID := commit.deletion.ID
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), accountDeletionLease)
		defer cancel()
		h.RunAccountDeletionCleanup(ctx, deletionID)
	}()
}

// writeAccountDeletionCommitError writes the response for a failed commit and
// returns false, or returns true when err is nil.
func (h *Handler) writeAccountDeletionCommitError(w http.ResponseWriter, r *http.Request, err error, email string) bool {
	var blocked accountDeletionBlockedError
	switch {
	case err == nil:
		return true
	case errors.As(err, &blocked):
		writeAccountDeletionBlocked(w, blocked.plan, email)
	case errors.Is(err, errAccountDeletionPlanChanged):
		writeJSON(w, http.StatusConflict, map[string]string{
			"error": "your workspaces changed while deleting the account, please try again",
			"code":  "account_deletion_changed",
		})
	case errors.Is(err, errAccountDeletionCodeUsed):
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid or expired code", "code": "invalid_code"})
	case errors.Is(err, errAccountAlreadyDeleted):
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(auth.AccountDeletedBody))
	default:
		slog.Error("account deletion failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to delete account")
	}
	return false
}

// commitAccountDeletion is the point of no return: the tombstone, the
// credential revocation and the account_deletion row commit together.
//
// Lock order: pending invitations first, then the account row, then each
// owned workspace's owner rows. Accepting an invitation locks the invitation
// before its member insert takes a key-share lock on the account row, so
// taking the invitations first keeps the two from deadlocking.
func (h *Handler) commitAccountDeletion(ctx context.Context, userID pgtype.UUID, email string, codeID pgtype.UUID, requestedVia string, checkedDeletes map[string]bool) (accountDeletionCommit, error) {
	var out accountDeletionCommit
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return out, err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)

	// Invitations are matched by address too, and the address is gone after
	// this commit, so they are revoked here rather than by the cleanup job.
	invitations, err := qtx.ListPendingInvitationsForInvitee(ctx, db.ListPendingInvitationsForInviteeParams{
		UserID: userID, Email: email,
	})
	if err != nil {
		return out, err
	}
	for _, inv := range invitations {
		rows, err := qtx.DeletePendingInvitation(ctx, inv.ID)
		if err != nil {
			return out, err
		}
		if rows == 0 {
			continue
		}
		if h.seatCapacityEnabled() {
			if err := enqueueCapacityRelease(ctx, qtx, uuid.UUID(inv.WorkspaceID.Bytes), uuid.UUID(inv.ID.Bytes)); err != nil {
				return out, err
			}
		}
		out.revokedInvitations = append(out.revokedInvitations, revokedInvitation{ID: inv.ID, WorkspaceID: inv.WorkspaceID, InviteeUserID: inv.InviteeUserID})
	}

	locked, err := qtx.LockUserForDeletion(ctx, userID)
	if err != nil {
		return out, err
	}
	if locked.DeletedAt.Valid {
		return out, errAccountAlreadyDeleted
	}

	// A workspace's owner rows are locked before its counts are read, so an
	// owner leaving or being demoted concurrently either lands first and is
	// seen here, or waits for this commit.
	workspaces, err := qtx.ListAccountDeletionWorkspaces(ctx, userID)
	if err != nil {
		return out, err
	}
	var blocked accountDeletionPlan
	var report accountDeletionReport
	for _, ws := range workspaces {
		out.workspaceIDs = append(out.workspaceIDs, uuidToString(ws.WorkspaceID))
		members := ws.MemberCount
		if ws.Role == "owner" {
			owners, err := qtx.LockWorkspaceOwners(ctx, ws.WorkspaceID)
			if err != nil {
				return out, err
			}
			if members, err = qtx.CountWorkspaceMembers(ctx, ws.WorkspaceID); err != nil {
				return out, err
			}
			if len(owners) <= 1 && members > 1 {
				row := accountDeletionWorkspace(ws)
				row.MemberCount = members
				blocked.Blockers = append(blocked.Blockers, AccountDeletionBlockerResponse{Kind: accountDeletionBlockerSoleOwner, Workspace: &row})
				continue
			}
		}
		if members <= 1 {
			// Only workspaces the person confirmed and whose subscription
			// was just checked are deleted; one that became the account's
			// alone since then goes back through those checks.
			if !checkedDeletes[uuidToString(ws.WorkspaceID)] {
				return out, errAccountDeletionPlanChanged
			}
			// Decided now, with the account's consent: the cleanup deletes
			// these even if someone joins through an old invitation or
			// share link before it gets there.
			report.PlannedWorkspaceDeletes = append(report.PlannedWorkspaceDeletes, uuidToString(ws.WorkspaceID))
			out.deletedWorkspaceNames = append(out.deletedWorkspaceNames, ws.WorkspaceName)
		}
	}
	if len(blocked.Blockers) > 0 {
		return out, accountDeletionBlockedError{plan: blocked}
	}

	// Close the ways into the workspaces to delete, so nobody joins one
	// between this commit and the cleanup (which can be days when a
	// subscription holds it). A join already under way that has someone
	// in by now sends the deletion back to the person.
	for _, id := range report.PlannedWorkspaceDeletes {
		members, revoked, err := h.closeWorkspaceToJoins(ctx, qtx, parseUUID(id), false)
		if err != nil {
			return out, err
		}
		out.revokedInvitations = append(out.revokedInvitations, revoked...)
		if members > 1 {
			return out, errAccountDeletionPlanChanged
		}
	}

	used, err := qtx.MarkVerificationCodeUsed(ctx, codeID)
	if err != nil {
		return out, err
	}
	if used == 0 {
		return out, errAccountDeletionCodeUsed
	}

	// Kept only until the cleanup removes the object behind it.
	report.PendingAvatarURL = locked.AvatarUrl.String
	if _, err := qtx.TombstoneUser(ctx, userID); err != nil {
		if isNotFound(err) {
			return out, errAccountAlreadyDeleted
		}
		return out, err
	}
	if out.credentials, err = revokeAccountCredentials(ctx, qtx, userID); err != nil {
		return out, err
	}
	if err := qtx.DeleteMCPCallLogsByUser(ctx, userID); err != nil {
		return out, err
	}
	if err := qtx.DeleteVerificationCodesByEmail(ctx, email); err != nil {
		return out, err
	}
	if err := qtx.ResetVerificationCodeLockout(ctx, email); err != nil {
		return out, err
	}
	if _, err := twofactor.Remove(ctx, qtx, userID); err != nil {
		return out, err
	}
	if err := qtx.DeleteTwoFactorRunDataForUser(ctx, userID); err != nil {
		return out, err
	}
	rawReport, err := json.Marshal(report)
	if err != nil {
		return out, err
	}
	if out.deletion, err = qtx.CreateAccountDeletion(ctx, db.CreateAccountDeletionParams{
		UserID: userID, RequestedVia: requestedVia, Report: rawReport,
	}); err != nil {
		return out, err
	}
	if err := tx.Commit(ctx); err != nil {
		return out, err
	}
	return out, nil
}

// revokedCredentials are the hashes of deleted tokens the auth caches may
// still hold.
type revokedCredentials struct {
	patHashes         []string
	daemonTokenHashes []string
}

// revokeAccountCredentials deletes everything an account can authenticate
// with short of its sign-in methods, in the caller's transaction. Session
// tokens are stateless; the account state refuses those. Once the transaction
// commits, pass the result to forgetRevokedCredentials.
func revokeAccountCredentials(ctx context.Context, qtx *db.Queries, userID pgtype.UUID) (revokedCredentials, error) {
	var out revokedCredentials
	var err error
	if out.patHashes, err = qtx.DeletePersonalAccessTokensByUser(ctx, userID); err != nil {
		return out, err
	}
	if err := qtx.DeleteMCPOAuthDataByUser(ctx, userID); err != nil {
		return out, err
	}
	if err := qtx.DeleteCLILoginCodesByUser(ctx, userID); err != nil {
		return out, err
	}
	if err := qtx.DeleteTaskTokensByUser(ctx, userID); err != nil {
		return out, err
	}
	if out.daemonTokenHashes, err = qtx.DeleteDaemonTokensByOwner(ctx, userID); err != nil {
		return out, err
	}
	if _, err := qtx.StopCloudAgentConnectionsByOwner(ctx, userID); err != nil {
		return out, err
	}
	// Chat app messages authenticate by these bindings, not by a token.
	return out, qtx.DeleteChatAppBindingsByUser(ctx, userID)
}

func (h *Handler) forgetRevokedCredentials(ctx context.Context, revoked revokedCredentials) {
	for _, hash := range revoked.patHashes {
		h.PATCache.Invalidate(ctx, hash)
	}
	for _, hash := range revoked.daemonTokenHashes {
		h.DaemonTokenCache.Invalidate(ctx, hash)
	}
}

// afterAccountDeletionCommit makes the committed deletion take effect
// everywhere at once: every node refuses the account's session tokens, the
// token caches drop the revoked tokens, and every realtime connection of the
// account closes.
func (h *Handler) afterAccountDeletionCommit(ctx context.Context, userID string, commit accountDeletionCommit) {
	auth.ActiveAccountStates().Set(ctx, userID, auth.AccountDeleted)
	h.forgetRevokedCredentials(ctx, commit.credentials)
	// workspace_ids lets the live-editing service drop the account's editors
	// in each workspace now rather than when the cleanup removes the
	// memberships (cmd/server/collab_listeners.go).
	h.publish(protocol.EventAccountDeleted, "", "member", userID, map[string]any{
		"user_id":       userID,
		"workspace_ids": commit.workspaceIDs,
	})
	h.publishRevokedInvitations(ctx, userID, commit.revokedInvitations)
}

// publishRevokedInvitations runs what follows the commit of revoked
// invitations: seat capacity settles and the invitation:revoked events.
func (h *Handler) publishRevokedInvitations(ctx context.Context, actorID string, invitations []revokedInvitation) {
	for _, inv := range invitations {
		if h.seatCapacityEnabled() {
			h.compensateCapacityIntent(ctx, uuid.UUID(inv.ID.Bytes))
		}
		h.publish(protocol.EventInvitationRevoked, uuidToString(inv.WorkspaceID), "member", actorID, map[string]any{
			"invitation_id":   uuidToString(inv.ID),
			"invitee_user_id": uuidToPtr(inv.InviteeUserID),
		})
	}
}

// closeWorkspaceToJoins deactivates a workspace's share links and revokes the
// invitations still open into it, then counts its members, in the caller's
// transaction. Those are the only ways in (JoinByShareLink, AcceptInvitation),
// and each join holds its link or invitation row from claiming it to
// committing its member, so these writes wait for every join under way and
// the count includes it; no join can start after them. With lockWorkspace the
// workspace row is locked FOR UPDATE before counting, which also waits for
// any other member insert (it takes a key-share lock on the row through the
// member foreign key). The row is locked after the links and invitations, the
// order the joins take them in. If the account is then alone in it, the
// workspace is also marked pending deletion, which CreateMember respects, so
// the count holds until the deletion is done.
func (h *Handler) closeWorkspaceToJoins(ctx context.Context, qtx *db.Queries, wsID pgtype.UUID, lockWorkspace bool) (int64, []revokedInvitation, error) {
	if err := qtx.DeactivateWorkspaceShareLinks(ctx, wsID); err != nil {
		return 0, nil, err
	}
	into, err := qtx.ListPendingInvitationsIntoWorkspace(ctx, wsID)
	if err != nil {
		return 0, nil, err
	}
	var revoked []revokedInvitation
	for _, inv := range into {
		rows, err := qtx.DeletePendingInvitation(ctx, inv.ID)
		if err != nil {
			return 0, nil, err
		}
		if rows == 0 {
			continue
		}
		if h.seatCapacityEnabled() {
			if err := enqueueCapacityRelease(ctx, qtx, uuid.UUID(inv.WorkspaceID.Bytes), uuid.UUID(inv.ID.Bytes)); err != nil {
				return 0, nil, err
			}
		}
		revoked = append(revoked, revokedInvitation{ID: inv.ID, WorkspaceID: inv.WorkspaceID, InviteeUserID: inv.InviteeUserID})
	}
	if lockWorkspace {
		if _, err := qtx.LockWorkspaceForDelete(ctx, wsID); err != nil {
			return 0, nil, err
		}
	}
	members, err := qtx.CountWorkspaceMembers(ctx, wsID)
	if err != nil {
		return 0, nil, err
	}
	if lockWorkspace && members <= 1 {
		if err := qtx.MarkWorkspaceDeletionPending(ctx, wsID); err != nil {
			return 0, nil, err
		}
	}
	return members, revoked, nil
}

// accountDeletionRequestedVia records which client asked, for the audit row.
// The header is client-controlled, so the value is informational only.
func accountDeletionRequestedVia(r *http.Request) string {
	platform, _, _ := middleware.ClientMetadataFromContext(r.Context())
	if platform == "" {
		platform = r.Header.Get(middleware.HeaderClientPlatform)
	}
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case "web":
		return "web"
	case "desktop":
		return "desktop"
	case "mobile", "ios", "android":
		return "mobile"
	default:
		return "unknown"
	}
}
