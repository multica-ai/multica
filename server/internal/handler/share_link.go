package handler

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/logger"
	"github.com/multica-ai/multica/server/internal/seatcapacity"
	"github.com/multica-ai/multica/server/internal/securityaudit"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// expiresInMaxHours is the largest hour count that can be multiplied by
// time.Hour without overflowing a signed 64-bit time.Duration. Rejecting
// anything above it prevents expires_in from wrapping to a negative duration
// (which would make a freshly created link instantly expired).
const expiresInMaxHours = math.MaxInt64 / int64(time.Hour)

// ShareLinkResponse is the JSON shape returned for a workspace share link.
type ShareLinkResponse struct {
	ID          string  `json:"id"`
	WorkspaceID string  `json:"workspace_id"`
	Code        string  `json:"code"`
	CreatedBy   string  `json:"created_by"`
	Role        string  `json:"role"`
	ExpiresAt   *string `json:"expires_at,omitempty"`
	MaxUses     *int32  `json:"max_uses,omitempty"`
	UseCount    int32   `json:"use_count"`
	IsActive    bool    `json:"is_active"`
	CreatedAt   string  `json:"created_at"`
	// Enriched
	CreatorName  string `json:"creator_name,omitempty"`
	CreatorEmail string `json:"creator_email,omitempty"`
}

type CreateShareLinkRequest struct {
	Role      string `json:"role"`
	ExpiresIn *int   `json:"expires_in,omitempty"` // hours from now
	MaxUses   *int   `json:"max_uses,omitempty"`
}

type JoinByShareLinkRequest struct {
	Code string `json:"code"`
}

func generateShareCode() (string, error) {
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

// CreateShareLink — admin creates a shareable invite link.
// POST /api/workspaces/{id}/share-links
func (h *Handler) CreateShareLink(w http.ResponseWriter, r *http.Request) {
	workspaceID := workspaceIDFromURL(r, "id")
	requester, ok := h.workspaceMember(w, r, workspaceID)
	if !ok {
		return
	}

	var req CreateShareLinkRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	role := "member"
	if req.Role != "" {
		r := strings.ToLower(strings.TrimSpace(req.Role))
		if r == "admin" {
			role = "admin"
		} else if r != "member" {
			writeError(w, http.StatusBadRequest, "invalid role")
			return
		}
	}

	// Validate expiry and usage bounds instead of silently treating bad input
	// as "no limit": zero/negative and overflow-range values are rejected
	// outright. max_uses is stored as int32, and expires_in is multiplied by
	// time.Hour into a time.Duration, so both need an explicit upper bound to
	// avoid wrapping or overflow before conversion.
	var expiresAt pgtype.Timestamptz
	if req.ExpiresIn != nil {
		if *req.ExpiresIn <= 0 || int64(*req.ExpiresIn) > expiresInMaxHours {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("expires_in must be between 1 and %d hours", expiresInMaxHours))
			return
		}
		expiresAt = pgtype.Timestamptz{Time: time.Now().Add(time.Duration(*req.ExpiresIn) * time.Hour), Valid: true}
	}

	var maxUses pgtype.Int4
	if req.MaxUses != nil {
		if *req.MaxUses <= 0 || *req.MaxUses > math.MaxInt32 {
			writeError(w, http.StatusBadRequest, "max_uses must be between 1 and 2147483647")
			return
		}
		maxUses = pgtype.Int4{Int32: int32(*req.MaxUses), Valid: true}
	}

	// Rotating to a new link and deactivating the previous one must be atomic:
	// deactivating outside the transaction (as before) could destroy the old
	// working link if the insert fails, and ignoring deactivation errors could
	// leave multiple active links. The partial unique index on
	// (workspace_id) WHERE is_active also fails closed on concurrent creates.
	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create share link")
		return
	}
	defer tx.Rollback(r.Context())

	qtx := h.Queries.WithTx(tx)

	// The links this one replaces, for the audit trail: replacing an active
	// link is a reset, since the old code stops admitting anyone.
	replaced, err := qtx.ListShareLinksByWorkspace(r.Context(), requester.WorkspaceID)
	if err != nil {
		slog.Warn("list share links failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to create share link")
		return
	}

	if err := qtx.DeactivateWorkspaceShareLinks(r.Context(), requester.WorkspaceID); err != nil {
		slog.Warn("deactivate share links failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to create share link")
		return
	}

	code, err := generateShareCode()
	if err != nil {
		slog.Warn("generate share code failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to create share link")
		return
	}

	link, err := qtx.CreateShareLink(r.Context(), db.CreateShareLinkParams{
		WorkspaceID: requester.WorkspaceID,
		Code:        code,
		CreatedBy:   requester.UserID,
		Role:        role,
		ExpiresAt:   expiresAt,
		MaxUses:     maxUses,
	})
	if err != nil {
		if isUniqueViolation(err) {
			writeError(w, http.StatusConflict, "a share link is already active for this workspace")
			return
		}
		slog.Warn("create share link failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to create share link")
		return
	}

	action := securityaudit.ActionShareLinkCreated
	details := shareLinkAuditDetails(link)
	if len(replaced) > 0 {
		action = securityaudit.ActionShareLinkReset
		replacedIDs := make([]string, len(replaced))
		for i, old := range replaced {
			replacedIDs[i] = uuidToString(old.ID)
		}
		details["replaced_share_link_ids"] = replacedIDs
	}
	if err := securityaudit.Record(r.Context(), qtx, securityaudit.Event{
		WorkspaceID: uuidToString(link.WorkspaceID),
		Action:      action,
		TargetType:  auditTargetShareLink,
		TargetID:    uuidToString(link.ID),
		Details:     details,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create share link")
		return
	}

	if err := tx.Commit(r.Context()); err != nil {
		slog.Warn("commit share link failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to create share link")
		return
	}

	slog.Info("share link created", append(logger.RequestAttrs(r), "share_link_id", uuidToString(link.ID), "workspace_id", workspaceID)...)

	resp := shareLinkToResponse(link)
	writeJSON(w, http.StatusCreated, resp)
}

// ListShareLinks — list active share links for a workspace (admin view).
// GET /api/workspaces/{id}/share-links
func (h *Handler) ListShareLinks(w http.ResponseWriter, r *http.Request) {
	workspaceID := workspaceIDFromURL(r, "id")
	workspaceUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}

	rows, err := h.Queries.ListShareLinksByWorkspace(r.Context(), workspaceUUID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list share links")
		return
	}

	resp := make([]ShareLinkResponse, len(rows))
	for i, row := range rows {
		resp[i] = shareLinkListToResponse(row)
	}
	if resp == nil {
		resp = []ShareLinkResponse{}
	}

	writeJSON(w, http.StatusOK, resp)
}

// RevokeShareLink — admin revokes a share link.
// DELETE /api/workspaces/{id}/share-links/{linkId}
func (h *Handler) RevokeShareLink(w http.ResponseWriter, r *http.Request) {
	workspaceID := workspaceIDFromURL(r, "id")
	linkID := chi.URLParam(r, "linkId")
	workspaceUUID, ok := parseUUIDOrBadRequest(w, workspaceID, "workspace id")
	if !ok {
		return
	}
	linkUUID, ok := parseUUIDOrBadRequest(w, linkID, "link id")
	if !ok {
		return
	}

	if err := h.Queries.RevokeShareLink(r.Context(), db.RevokeShareLinkParams{
		ID:          linkUUID,
		WorkspaceID: workspaceUUID,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to revoke share link")
		return
	}
	securityaudit.RecordBestEffort(r.Context(), h.Queries, securityaudit.Event{
		WorkspaceID: uuidToString(workspaceUUID),
		Action:      securityaudit.ActionShareLinkRevoked,
		TargetType:  auditTargetShareLink,
		TargetID:    uuidToString(linkUUID),
		Details:     map[string]any{"share_link_id": uuidToString(linkUUID)},
	})

	slog.Info("share link revoked", "share_link_id", linkID, "workspace_id", workspaceID)
	w.WriteHeader(http.StatusNoContent)
}

// ShareLinkInfoResponse is the public, pre-join preview of a share link:
// only what a visitor needs to decide whether to join — the workspace name,
// its slug, the inviting user's display name, and the role the link grants.
// It deliberately excludes internal IDs (workspace_id), the invite code, and
// the inviter's email address.
type ShareLinkInfoResponse struct {
	WorkspaceName string `json:"workspace_name"`
	WorkspaceSlug string `json:"workspace_slug"`
	CreatorName   string `json:"creator_name,omitempty"`
	Role          string `json:"role"`
}

// GetShareLinkInfo — public preview of a workspace share link. No auth is
// required so a not-yet-logged-in visitor can see what they're joining before
// signing in. Only the workspace name/slug and inviter are exposed.
// GET /api/share-links/{code}
func (h *Handler) GetShareLinkInfo(w http.ResponseWriter, r *http.Request) {
	code := chi.URLParam(r, "code")
	code = strings.TrimSpace(code)
	if code == "" {
		writeError(w, http.StatusBadRequest, "code is required")
		return
	}

	row, err := h.Queries.GetShareLinkInfoByCode(r.Context(), code)
	if err != nil {
		writeError(w, http.StatusNotFound, "share link not found or expired")
		return
	}

	writeJSON(w, http.StatusOK, ShareLinkInfoResponse{
		WorkspaceName: row.WorkspaceName,
		WorkspaceSlug: row.WorkspaceSlug,
		CreatorName:   row.CreatorName,
		Role:          row.Role,
	})
}

// JoinByShareLink — authenticated user joins a workspace via a share link.
// POST /api/share-links/join
func (h *Handler) JoinByShareLink(w http.ResponseWriter, r *http.Request) {
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}

	var req JoinByShareLinkRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}

	code := strings.TrimSpace(req.Code)
	if code == "" {
		writeError(w, http.StatusBadRequest, "code is required")
		return
	}

	user, err := h.Queries.GetUser(r.Context(), parseUUID(userID))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to load user")
		return
	}

	linkPreview, err := h.Queries.GetActiveShareLinkByCode(r.Context(), code)
	if err != nil {
		writeError(w, http.StatusNotFound, "share link not found or expired")
		return
	}
	if _, memberErr := h.Queries.GetMemberByUserAndWorkspace(r.Context(), db.GetMemberByUserAndWorkspaceParams{
		UserID: user.ID, WorkspaceID: linkPreview.WorkspaceID,
	}); memberErr == nil {
		writeError(w, http.StatusConflict, "you are already a member of this workspace")
		return
	} else if !errors.Is(memberErr, pgx.ErrNoRows) {
		writeError(w, http.StatusInternalServerError, "failed to join workspace")
		return
	}

	// A joiner who also holds a pending email invitation takes the slot that
	// invitation reserved, exactly as accepting it would. A guest invitation
	// reserves no slot (CountWorkspaceMemberSlots), so it holds none to take.
	holdsInvitation := false
	if h.Entitlements != nil {
		pending, pendingErr := h.Queries.GetPendingInvitationByEmail(r.Context(), db.GetPendingInvitationByEmailParams{
			WorkspaceID: linkPreview.WorkspaceID, InviteeEmail: strings.ToLower(user.Email),
		})
		if pendingErr != nil && !errors.Is(pendingErr, pgx.ErrNoRows) {
			writeError(w, http.StatusInternalServerError, "failed to join workspace")
			return
		}
		holdsInvitation = pendingErr == nil && roleTakesMemberSlot(pending.Role)
	}
	memberLimit, err := h.memberLimitFor(r.Context(), linkPreview.WorkspaceID, linkPreview.Role, holdsInvitation)
	if err != nil {
		if errors.Is(err, errMemberLimitReached) {
			writeMemberLimitReached(w)
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to join workspace")
		return
	}

	var capacityToken uuid.UUID
	if h.seatCapacityEnabled() {
		capacityToken, err = h.beginShareJoinCapacity(r.Context(), uuid.UUID(linkPreview.WorkspaceID.Bytes), uuid.UUID(linkPreview.ID.Bytes), uuid.UUID(user.ID.Bytes))
		if err != nil {
			writeSeatCapacityError(w, err)
			return
		}
	}

	// Open the transaction first, then atomically claim the link. The claim is
	// a conditional UPDATE that revalidates active/not-expired/below-max_uses
	// and increments use_count in one statement, so concurrent joins cannot
	// exceed max_uses and a join cannot race past a revocation/expiry.
	tx, err := h.TxStarter.Begin(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to join workspace")
		return
	}
	defer tx.Rollback(r.Context())

	qtx := h.Queries.WithTx(tx)
	if err := memberLimit.lock(r.Context(), qtx); err != nil {
		h.compensateCapacityIntent(r.Context(), capacityToken)
		writeError(w, http.StatusInternalServerError, "failed to join workspace")
		return
	}

	link, err := qtx.ClaimShareLinkByID(r.Context(), linkPreview.ID)
	if err != nil {
		writeError(w, http.StatusNotFound, "share link not found or expired")
		return
	}

	// Check if already a member — if so, roll back the claimed use count.
	_, memberErr := qtx.GetMemberByUserAndWorkspace(r.Context(), db.GetMemberByUserAndWorkspaceParams{
		UserID:      user.ID,
		WorkspaceID: link.WorkspaceID,
	})
	if memberErr == nil {
		writeError(w, http.StatusConflict, "you are already a member of this workspace")
		return
	}

	// Settle a matching pending email invitation in the same transaction
	// (#8432). A user invited by email who joins through the share link
	// instead would leave that row pending forever: it keeps its seat
	// reservation, keeps showing in their pending list, and a later Accept
	// on it dies on the CreateMember 409. The link's role wins — the user
	// chose this entry point, so the member is created with link.Role below
	// and the invitation row is only settled, its role left untouched.
	// idx_invitation_unique_pending guarantees at most one pending row per
	// (workspace, email).
	var settledInvitationID pgtype.UUID
	pendingInv, pendingErr := qtx.GetPendingInvitationByEmail(r.Context(), db.GetPendingInvitationByEmailParams{
		WorkspaceID:  link.WorkspaceID,
		InviteeEmail: strings.ToLower(user.Email),
	})
	switch {
	case pendingErr == nil:
		// AcceptInvitation re-checks status='pending' under the row lock, so
		// a decline concluded concurrently leaves nothing to settle and the
		// join still proceeds.
		settled, settleErr := qtx.AcceptInvitation(r.Context(), pendingInv.ID)
		switch {
		case settleErr == nil:
			settledInvitationID = settled.ID
		case errors.Is(settleErr, pgx.ErrNoRows):
			// Concluded elsewhere in between; its own path released the seat.
		default:
			writeError(w, http.StatusInternalServerError, "failed to join workspace")
			return
		}
	case errors.Is(pendingErr, pgx.ErrNoRows):
		// No pending invitation for this email — the common case.
	default:
		writeError(w, http.StatusInternalServerError, "failed to join workspace")
		return
	}

	// A joiner whose pending member invitation was settled above takes the
	// slot that invitation held, as accepting it would; otherwise the join is
	// a new slot.
	memberLimit.reserved = settledInvitationID.Valid && roleTakesMemberSlot(pendingInv.Role)
	limitAdmission, err := memberLimit.admit(r.Context(), qtx)
	if err != nil {
		_ = tx.Rollback(r.Context())
		h.compensateCapacityIntent(r.Context(), capacityToken)
		if errors.Is(err, errMemberLimitReached) {
			limitAdmission.record(r.Context())
			writeMemberLimitReached(w)
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to join workspace")
		return
	}

	member, err := qtx.CreateMember(r.Context(), db.CreateMemberParams{
		WorkspaceID: link.WorkspaceID,
		UserID:      user.ID,
		Role:        link.Role,
	})
	if err != nil {
		if isUniqueViolation(err) {
			h.compensateCapacityIntent(r.Context(), capacityToken)
			writeError(w, http.StatusConflict, "you are already a member of this workspace")
			return
		}
		if isNotFound(err) {
			// The workspace is being deleted with its owner's account.
			h.compensateCapacityIntent(r.Context(), capacityToken)
			writeErrorCode(w, http.StatusConflict, workspaceDeletionPendingCode, workspaceDeletionPendingMessage)
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to create membership")
		return
	}

	// Mark onboarded. A failure here must roll the whole join back, otherwise a
	// first-time user could become a member while still blocked by onboarding.
	if _, err := qtx.MarkUserOnboarded(r.Context(), db.MarkUserOnboardedParams{
		ID:               user.ID,
		LearnedNewLayout: !user.OnboardedAt.Valid && h.newLayoutEnabled(r.Context(), uuidToString(link.WorkspaceID), uuidToString(user.ID)),
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to finalize onboarding")
		return
	}
	if capacityToken != uuid.Nil {
		if err := transitionCapacityIntentToConfirm(r.Context(), qtx, capacityToken, uuid.UUID(member.ID.Bytes), seatcapacity.ActionClaimShareJoin); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to join workspace")
			return
		}
	}
	// Joining through a share link is accepting the workspace's open
	// invitation; the row names the link (never its code) and any pending
	// email invitation the join settled. The person joining is the actor, so
	// their email is not repeated in the target.
	joinDetails := shareLinkAuditDetails(link)
	joinDetails["via"] = "share_link"
	joinDetails["member_id"] = uuidToString(member.ID)
	joinDetails["user_id"] = uuidToString(user.ID)
	joinDetails["inviter_id"] = uuidToString(link.CreatedBy)
	if settledInvitationID.Valid {
		joinDetails["invitation_id"] = uuidToString(settledInvitationID)
	}
	if err := securityaudit.Record(r.Context(), qtx, securityaudit.Event{
		WorkspaceID: uuidToString(link.WorkspaceID),
		Action:      securityaudit.ActionInvitationAccepted,
		TargetType:  auditTargetShareLink,
		TargetID:    uuidToString(link.ID),
		Details:     joinDetails,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to join workspace")
		return
	}
	if settledInvitationID.Valid && h.seatCapacityEnabled() {
		// The settled invitation was holding a seat reservation (managed
		// mode); the share join's own confirmed claim now covers the seat,
		// so release the invitation's reservation instead of double-charging
		// the workspace for one joining user.
		if err := enqueueCapacityRelease(r.Context(), qtx, uuid.UUID(link.WorkspaceID.Bytes), uuid.UUID(settledInvitationID.Bytes)); err != nil {
			writeError(w, http.StatusInternalServerError, "failed to join workspace")
			return
		}
	}

	if err := tx.Commit(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to join workspace")
		return
	}
	limitAdmission.record(r.Context())
	if capacityToken != uuid.Nil {
		h.confirmCapacityIntent(r.Context(), uuid.UUID(link.WorkspaceID.Bytes), capacityToken, uuid.UUID(member.ID.Bytes))
	}
	if settledInvitationID.Valid && h.seatCapacityEnabled() {
		// Best-effort immediate release of the settled invitation's
		// reservation; if the capacity service is unavailable the enqueued
		// release above is retried by the outbox worker.
		h.compensateCapacityIntent(r.Context(), uuid.UUID(settledInvitationID.Bytes))
	}

	wsID := uuidToString(link.WorkspaceID)
	slog.Info("user joined via share link", "user_id", userID, "workspace_id", wsID)

	ws, err := h.Queries.GetWorkspace(r.Context(), link.WorkspaceID)
	wsSlug := ""
	if err == nil {
		wsSlug = ws.Slug
	}

	memberResp := h.memberWithUserResponse(member, user)
	h.publish(protocol.EventMemberAdded, wsID, "member", userID, map[string]any{
		"member": memberResp,
	})
	if settledInvitationID.Valid {
		// Same signal the accept path sends: workspace admins refresh their
		// pending-invitation list, and the joiner's own clients converge.
		h.publish(protocol.EventInvitationAccepted, wsID, "member", userID, map[string]any{
			"invitation_id": uuidToString(settledInvitationID),
			"member":        memberResp,
		})
	}
	h.notifyDaemonWorkspacesChanged(userID)

	writeJSON(w, http.StatusOK, map[string]any{
		"member":         memberResp,
		"workspace_id":   wsID,
		"workspace_slug": wsSlug,
	})
}

func shareLinkToResponse(link db.WorkspaceShareLink) ShareLinkResponse {
	var expiresAt *string
	if link.ExpiresAt.Valid {
		s := timestampToString(link.ExpiresAt)
		expiresAt = &s
	}
	var maxUses *int32
	if link.MaxUses.Valid {
		maxUses = &link.MaxUses.Int32
	}
	return ShareLinkResponse{
		ID:          uuidToString(link.ID),
		WorkspaceID: uuidToString(link.WorkspaceID),
		Code:        link.Code,
		CreatedBy:   uuidToString(link.CreatedBy),
		Role:        link.Role,
		ExpiresAt:   expiresAt,
		MaxUses:     maxUses,
		UseCount:    link.UseCount,
		IsActive:    link.IsActive,
		CreatedAt:   timestampToString(link.CreatedAt),
	}
}

func shareLinkListToResponse(row db.ListShareLinksByWorkspaceRow) ShareLinkResponse {
	var expiresAt *string
	if row.ExpiresAt.Valid {
		s := timestampToString(row.ExpiresAt)
		expiresAt = &s
	}
	var maxUses *int32
	if row.MaxUses.Valid {
		maxUses = &row.MaxUses.Int32
	}
	return ShareLinkResponse{
		ID:           uuidToString(row.ID),
		WorkspaceID:  uuidToString(row.WorkspaceID),
		Code:         row.Code,
		CreatedBy:    uuidToString(row.CreatedBy),
		Role:         row.Role,
		ExpiresAt:    expiresAt,
		MaxUses:      maxUses,
		UseCount:     row.UseCount,
		IsActive:     row.IsActive,
		CreatedAt:    timestampToString(row.CreatedAt),
		CreatorName:  row.CreatorName,
		CreatorEmail: row.CreatorEmail,
	}
}
