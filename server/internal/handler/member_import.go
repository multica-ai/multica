package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/logger"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Member import adds members of another workspace directly, without an
// invitation. The requester must manage both workspaces, so it only moves
// people between teams the requester already runs. Guests are never imported:
// their access is scoped to the source workspace's projects.

const maxMemberImportUsers = 200

const memberImportUnavailableCode = "member_import_unavailable"

// Reasons a requested user was not imported.
const (
	memberImportSkipNotInSource   = "not_in_source"
	memberImportSkipAlreadyMember = "already_member"
	memberImportSkipMemberLimit   = "member_limit_reached"
	memberImportSkipFailed        = "failed"
)

type MemberImportSourceResponse struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Slug           string `json:"slug"`
	CandidateCount int64  `json:"candidate_count"`
}

type MemberImportCandidateResponse struct {
	UserID     string  `json:"user_id"`
	Name       string  `json:"name"`
	Email      string  `json:"email"`
	AvatarURL  *string `json:"avatar_url"`
	SourceRole string  `json:"source_role"`
	TargetRole string  `json:"target_role"`
}

type ImportMembersRequest struct {
	SourceWorkspaceID string   `json:"source_workspace_id"`
	UserIDs           []string `json:"user_ids"`
}

type MemberImportSkip struct {
	UserID string `json:"user_id"`
	Reason string `json:"reason"`
}

type ImportMembersResponse struct {
	Added   []MemberWithUserResponse `json:"added"`
	Skipped []MemberImportSkip       `json:"skipped"`
}

// importedMemberRole maps a source role to the role the member gets in the
// target. Ownership does not carry over; guests are not importable.
func importedMemberRole(sourceRole string) (string, bool) {
	switch sourceRole {
	case "owner", "admin":
		return "admin", true
	case "member":
		return "member", true
	default:
		return "", false
	}
}

// memberImportManager returns the requester when they manage the target
// workspace. The route group already enforces this; the check keeps the
// handler safe when it is called outside that group.
func (h *Handler) memberImportManager(w http.ResponseWriter, r *http.Request) (db.Member, bool) {
	requester, ok := h.workspaceMember(w, r, workspaceIDFromURL(r, "id"))
	if !ok {
		return requester, false
	}
	if !roleAllowed(requester.Role, "owner", "admin") {
		writeError(w, http.StatusForbidden, "insufficient permissions")
		return requester, false
	}
	return requester, true
}

// memberImportSource resolves the source workspace and checks that the
// requester manages it too.
func (h *Handler) memberImportSource(w http.ResponseWriter, r *http.Request, requester db.Member, raw string) (pgtype.UUID, bool) {
	sourceID, ok := parseUUIDOrBadRequest(w, strings.TrimSpace(raw), "source_workspace_id")
	if !ok {
		return sourceID, false
	}
	if sourceID == requester.WorkspaceID {
		writeError(w, http.StatusBadRequest, "source workspace must differ from the target workspace")
		return sourceID, false
	}
	sourceMember, err := h.Queries.GetMemberByUserAndWorkspace(r.Context(), db.GetMemberByUserAndWorkspaceParams{
		UserID: requester.UserID, WorkspaceID: sourceID,
	})
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		writeError(w, http.StatusForbidden, "you must be an owner or admin of the source workspace")
		return sourceID, false
	case err != nil:
		writeError(w, http.StatusInternalServerError, "failed to load source workspace membership")
		return sourceID, false
	case !roleAllowed(sourceMember.Role, "owner", "admin"):
		writeError(w, http.StatusForbidden, "you must be an owner or admin of the source workspace")
		return sourceID, false
	}
	return sourceID, true
}

// ListMemberImportSources — workspaces whose members the requester can import.
// GET /api/workspaces/{id}/member-import/sources
func (h *Handler) ListMemberImportSources(w http.ResponseWriter, r *http.Request) {
	requester, ok := h.memberImportManager(w, r)
	if !ok {
		return
	}
	resp := []MemberImportSourceResponse{}
	// Managed seats have no capacity operation for a direct add, so the
	// import is not offered there.
	if h.seatCapacityEnabled() {
		writeJSON(w, http.StatusOK, resp)
		return
	}
	rows, err := h.Queries.ListMemberImportSources(r.Context(), db.ListMemberImportSourcesParams{
		TargetWorkspaceID: requester.WorkspaceID, UserID: requester.UserID,
	})
	if err != nil {
		slog.Warn("list member import sources failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to list import sources")
		return
	}
	for _, row := range rows {
		resp = append(resp, MemberImportSourceResponse{
			ID: uuidToString(row.ID), Name: row.Name, Slug: row.Slug, CandidateCount: row.CandidateCount,
		})
	}
	writeJSON(w, http.StatusOK, resp)
}

// ListMemberImportCandidates — source members not yet in the target.
// GET /api/workspaces/{id}/member-import/candidates?source_workspace_id=
func (h *Handler) ListMemberImportCandidates(w http.ResponseWriter, r *http.Request) {
	requester, ok := h.memberImportManager(w, r)
	if !ok {
		return
	}
	sourceID, ok := h.memberImportSource(w, r, requester, r.URL.Query().Get("source_workspace_id"))
	if !ok {
		return
	}
	rows, err := h.Queries.ListMemberImportCandidates(r.Context(), db.ListMemberImportCandidatesParams{
		SourceWorkspaceID: sourceID, TargetWorkspaceID: requester.WorkspaceID,
	})
	if err != nil {
		slog.Warn("list member import candidates failed", append(logger.RequestAttrs(r), "error", err)...)
		writeError(w, http.StatusInternalServerError, "failed to list import candidates")
		return
	}
	resp := make([]MemberImportCandidateResponse, 0, len(rows))
	for _, row := range rows {
		targetRole, ok := importedMemberRole(row.SourceRole)
		if !ok {
			continue
		}
		resp = append(resp, MemberImportCandidateResponse{
			UserID:     uuidToString(row.UserID),
			Name:       row.UserName,
			Email:      row.UserEmail,
			AvatarURL:  h.resolveAvatarURLPtr(textToPtr(row.UserAvatarUrl)),
			SourceRole: row.SourceRole,
			TargetRole: targetRole,
		})
	}
	writeJSON(w, http.StatusOK, resp)
}

// ImportMembers — add members of another workspace directly.
// POST /api/workspaces/{id}/member-import
//
// Each user is added in their own transaction, so one refusal does not undo
// the others; the response lists who was added and why the rest were not.
func (h *Handler) ImportMembers(w http.ResponseWriter, r *http.Request) {
	requester, ok := h.memberImportManager(w, r)
	if !ok {
		return
	}
	var req ImportMembersRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body")
		return
	}
	if h.seatCapacityEnabled() {
		writeErrorCode(w, http.StatusConflict, memberImportUnavailableCode,
			"Importing members is unavailable while seats are managed. Invite them instead.")
		return
	}
	sourceID, ok := h.memberImportSource(w, r, requester, req.SourceWorkspaceID)
	if !ok {
		return
	}
	if len(req.UserIDs) == 0 {
		writeError(w, http.StatusBadRequest, "user_ids is required")
		return
	}
	if len(req.UserIDs) > maxMemberImportUsers {
		writeError(w, http.StatusBadRequest, "too many user_ids")
		return
	}
	parsed, ok := parseUUIDSliceOrBadRequest(w, req.UserIDs, "user_ids")
	if !ok {
		return
	}
	userIDs := make([]pgtype.UUID, 0, len(parsed))
	seen := make(map[pgtype.UUID]struct{}, len(parsed))
	for _, id := range parsed {
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		userIDs = append(userIDs, id)
	}

	ctx := r.Context()
	actorID := uuidToString(requester.UserID)
	wsID := uuidToString(requester.WorkspaceID)
	var workspaceName string
	if ws, err := h.Queries.GetWorkspace(ctx, requester.WorkspaceID); err == nil {
		workspaceName = ws.Name
	}

	resp := ImportMembersResponse{Added: []MemberWithUserResponse{}, Skipped: []MemberImportSkip{}}
	limitReached := false
	for _, userID := range userIDs {
		if limitReached {
			resp.Skipped = append(resp.Skipped, MemberImportSkip{UserID: uuidToString(userID), Reason: memberImportSkipMemberLimit})
			continue
		}
		result, err := h.importMember(ctx, requester.WorkspaceID, sourceID, userID)
		if err != nil {
			slog.Warn("member import failed", append(logger.RequestAttrs(r), "error", err, "workspace_id", wsID, "user_id", uuidToString(userID))...)
			resp.Skipped = append(resp.Skipped, MemberImportSkip{UserID: uuidToString(userID), Reason: memberImportSkipFailed})
			continue
		}
		if result.skip != "" {
			limitReached = result.skip == memberImportSkipMemberLimit
			resp.Skipped = append(resp.Skipped, MemberImportSkip{UserID: uuidToString(userID), Reason: result.skip})
			continue
		}

		memberResp := h.memberWithUserResponse(result.member, result.user)
		resp.Added = append(resp.Added, memberResp)

		eventPayload := map[string]any{"member": memberResp}
		if workspaceName != "" {
			eventPayload["workspace_name"] = workspaceName
		}
		h.publish(protocol.EventMemberAdded, wsID, "member", actorID, eventPayload)
		if result.settledInvitationID.Valid {
			h.publish(protocol.EventInvitationAccepted, wsID, "member", actorID, map[string]any{
				"invitation_id": uuidToString(result.settledInvitationID),
				"member":        memberResp,
			})
		}
		h.notifyDaemonWorkspacesChanged(uuidToString(result.user.ID))
	}

	slog.Info("members imported", append(logger.RequestAttrs(r),
		"workspace_id", wsID, "source_workspace_id", uuidToString(sourceID),
		"added", len(resp.Added), "skipped", len(resp.Skipped))...)
	writeJSON(w, http.StatusOK, resp)
}

type memberImportResult struct {
	member              db.Member
	user                db.User
	settledInvitationID pgtype.UUID
	// skip is set when the user was not added; it is the reason why.
	skip string
}

// importMember adds one source member to the target. A refusal is returned
// as result.skip; err is reserved for unexpected failures.
func (h *Handler) importMember(ctx context.Context, targetID, sourceID, userID pgtype.UUID) (memberImportResult, error) {
	user, err := h.Queries.GetUser(ctx, userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return memberImportResult{skip: memberImportSkipNotInSource}, nil
	}
	if err != nil {
		return memberImportResult{}, err
	}
	sourceMember, err := h.Queries.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{
		UserID: userID, WorkspaceID: sourceID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return memberImportResult{skip: memberImportSkipNotInSource}, nil
	}
	if err != nil {
		return memberImportResult{}, err
	}
	role, ok := importedMemberRole(sourceMember.Role)
	if !ok {
		return memberImportResult{skip: memberImportSkipNotInSource}, nil
	}
	email := strings.ToLower(user.Email)

	// A user who also holds a pending invitation to the target takes the slot
	// that invitation reserved, as accepting it would (see JoinByShareLink).
	holdsInvitation := false
	if h.Entitlements != nil {
		pending, pendingErr := h.Queries.GetPendingInvitationByEmail(ctx, db.GetPendingInvitationByEmailParams{
			WorkspaceID: targetID, InviteeEmail: email,
		})
		if pendingErr != nil && !errors.Is(pendingErr, pgx.ErrNoRows) {
			return memberImportResult{}, pendingErr
		}
		holdsInvitation = pendingErr == nil && roleTakesMemberSlot(pending.Role)
	}
	memberLimit, err := h.memberLimitFor(ctx, targetID, role, holdsInvitation)
	if errors.Is(err, errMemberLimitReached) {
		return memberImportResult{skip: memberImportSkipMemberLimit}, nil
	}
	if err != nil {
		return memberImportResult{}, err
	}

	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		return memberImportResult{}, err
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	if err := memberLimit.lock(ctx, qtx); err != nil {
		return memberImportResult{}, err
	}

	if _, err := qtx.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{
		UserID: userID, WorkspaceID: targetID,
	}); err == nil {
		return memberImportResult{skip: memberImportSkipAlreadyMember}, nil
	} else if !errors.Is(err, pgx.ErrNoRows) {
		return memberImportResult{}, err
	}

	// Settle a pending invitation to the target so it does not linger after
	// the user became a member. The imported role wins, as the share-link
	// role does in JoinByShareLink.
	var settledInvitationID pgtype.UUID
	pendingInv, pendingErr := qtx.GetPendingInvitationByEmail(ctx, db.GetPendingInvitationByEmailParams{
		WorkspaceID: targetID, InviteeEmail: email,
	})
	switch {
	case pendingErr == nil:
		settled, settleErr := qtx.AcceptInvitation(ctx, pendingInv.ID)
		switch {
		case settleErr == nil:
			settledInvitationID = settled.ID
		case errors.Is(settleErr, pgx.ErrNoRows):
			// Concluded elsewhere in between.
		default:
			return memberImportResult{}, settleErr
		}
	case errors.Is(pendingErr, pgx.ErrNoRows):
	default:
		return memberImportResult{}, pendingErr
	}

	memberLimit.reserved = settledInvitationID.Valid && roleTakesMemberSlot(pendingInv.Role)
	limitAdmission, err := memberLimit.admit(ctx, qtx)
	if err != nil {
		_ = tx.Rollback(ctx)
		if errors.Is(err, errMemberLimitReached) {
			limitAdmission.record(ctx)
			return memberImportResult{skip: memberImportSkipMemberLimit}, nil
		}
		return memberImportResult{}, err
	}

	member, err := qtx.CreateMember(ctx, db.CreateMemberParams{
		WorkspaceID: targetID, UserID: userID, Role: role,
	})
	if err != nil {
		if isUniqueViolation(err) {
			return memberImportResult{skip: memberImportSkipAlreadyMember}, nil
		}
		return memberImportResult{}, err
	}
	// Same gate as the invitation and share-link paths: a member must never
	// be blocked by onboarding for a workspace someone else set up.
	if _, err := qtx.MarkUserOnboarded(ctx, userID); err != nil {
		return memberImportResult{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return memberImportResult{}, err
	}
	limitAdmission.record(ctx)

	return memberImportResult{member: member, user: user, settledInvitationID: settledInvitationID}, nil
}
