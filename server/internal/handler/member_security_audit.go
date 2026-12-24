package handler

import (
	"context"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/securityaudit"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// Audit target types for membership and workspace events.
const (
	auditTargetMember     = "member"
	auditTargetInvitation = "invitation"
	auditTargetShareLink  = "share_link"
	auditTargetWorkspace  = "workspace"
)

// recordAuditEvents writes events through q. Callers pass the transaction the
// audited change runs in, so the change and its audit rows commit or roll back
// together.
func recordAuditEvents(ctx context.Context, q *db.Queries, events []securityaudit.Event) error {
	for _, ev := range events {
		if err := securityaudit.Record(ctx, q, ev); err != nil {
			return err
		}
	}
	return nil
}

// memberAuditEvent describes action on the workspace member userID. label is
// the member's email snapshot; empty when it must not outlive the account.
func memberAuditEvent(action string, workspaceID, userID pgtype.UUID, label string, details map[string]any) securityaudit.Event {
	return securityaudit.Event{
		WorkspaceID: uuidToString(workspaceID),
		Action:      action,
		TargetType:  auditTargetMember,
		TargetID:    uuidToString(userID),
		TargetLabel: label,
		Details:     details,
	}
}

// memberRoleChangeAuditEvents describes a role change of a member: a
// member.role_changed event and, when the member became an owner, a
// workspace.ownership_transferred event naming the owner it came from. It
// returns nothing when the role did not change.
func memberRoleChangeAuditEvents(target db.Member, label, newRole, fromOwnerUserID string) []securityaudit.Event {
	if target.Role == newRole {
		return nil
	}
	events := []securityaudit.Event{memberAuditEvent(securityaudit.ActionMemberRoleChanged, target.WorkspaceID, target.UserID, label, map[string]any{
		"member_id": uuidToString(target.ID),
		"old_role":  target.Role,
		"new_role":  newRole,
	})}
	if newRole == "owner" {
		events = append(events, memberAuditEvent(securityaudit.ActionWorkspaceOwnerTransferred, target.WorkspaceID, target.UserID, label, map[string]any{
			"member_id":          uuidToString(target.ID),
			"old_owner_user_id":  fromOwnerUserID,
			"new_owner_user_id":  uuidToString(target.UserID),
			"new_owner_old_role": target.Role,
		}))
	}
	return events
}

// auditUserEmail returns the user's email for an audit target label, or ""
// when it cannot be read; a missing label never blocks the audited change.
func (h *Handler) auditUserEmail(ctx context.Context, userID pgtype.UUID) string {
	user, err := h.Queries.GetUser(ctx, userID)
	if err != nil {
		return ""
	}
	return user.Email
}

// invitationAuditDetails is the metadata of an invitation event. It never
// carries anything that would let a reader accept the invitation. The
// invitee's address is the row's target label only, so account deletion has
// one place to clear it.
func invitationAuditDetails(inv db.WorkspaceInvitation) map[string]any {
	return map[string]any{
		"invitation_id": uuidToString(inv.ID),
		"role":          inv.Role,
		"expires_at":    timestampToString(inv.ExpiresAt),
		"project_count": len(inv.ProjectIds),
	}
}

// shareLinkAuditDetails is the metadata of a share link event. The link code
// is the credential that admits anyone holding it, so it is never included.
func shareLinkAuditDetails(link db.WorkspaceShareLink) map[string]any {
	details := map[string]any{
		"share_link_id": uuidToString(link.ID),
		"role":          link.Role,
	}
	if link.ExpiresAt.Valid {
		details["expires_at"] = timestampToString(link.ExpiresAt)
	}
	if link.MaxUses.Valid {
		details["max_uses"] = link.MaxUses.Int32
	}
	return details
}
