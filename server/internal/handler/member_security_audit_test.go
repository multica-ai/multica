package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/securityaudit"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type memberAuditRow struct {
	ActorType   string
	ActorID     string
	TargetType  string
	TargetID    string
	TargetLabel string
	Severity    string
	Details     map[string]any
}

// memberAuditRows returns the audit rows of one action in one workspace,
// oldest first.
func memberAuditRows(t *testing.T, workspaceID, action string) []memberAuditRow {
	t.Helper()
	rows, err := testPool.Query(context.Background(), `
		SELECT actor_type, COALESCE(actor_id::text, ''), COALESCE(target_type, ''),
		       COALESCE(target_id, ''), COALESCE(target_label, ''), severity, details::text
		FROM security_audit_event
		WHERE workspace_id = $1 AND action = $2
		ORDER BY occurred_at, id`, workspaceID, action)
	if err != nil {
		t.Fatalf("query audit rows: %v", err)
	}
	defer rows.Close()
	var out []memberAuditRow
	for rows.Next() {
		var r memberAuditRow
		var details string
		if err := rows.Scan(&r.ActorType, &r.ActorID, &r.TargetType, &r.TargetID, &r.TargetLabel, &r.Severity, &details); err != nil {
			t.Fatalf("scan audit row: %v", err)
		}
		if err := json.Unmarshal([]byte(details), &r.Details); err != nil {
			t.Fatalf("decode details: %v", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("audit rows: %v", err)
	}
	return out
}

// oneMemberAuditRow asserts exactly one row of action in workspaceID.
func oneMemberAuditRow(t *testing.T, workspaceID, action string) memberAuditRow {
	t.Helper()
	rows := memberAuditRows(t, workspaceID, action)
	if len(rows) != 1 {
		t.Fatalf("%s rows = %d, want 1: %+v", action, len(rows), rows)
	}
	return rows[0]
}

// memberAuditWorkspace creates a workspace owned by the handler test user, so
// every audit row a test writes is scoped to a workspace only it uses.
func memberAuditWorkspace(t *testing.T) string {
	t.Helper()
	slug := "audit-member-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	wsID := dbfx.Workspace(t, "Audit Member Test", slug)
	dbfx.Member(t, wsID, testUserID, "owner")
	return wsID
}

func memberAuditUser(t *testing.T, name string) (string, string) {
	t.Helper()
	email := "audit-" + name + "-" + uuid.NewString() + "@multica.ai"
	return dbfx.User(t, name, email), email
}

// memberAuditRequest is newRequest authenticated as userID, with the principal
// and client metadata the audit writer reads.
func memberAuditRequest(userID, method, path string, body any, params ...string) *http.Request {
	req := newRequestAs(userID, method, path, body)
	if len(params) > 0 {
		req = withURLParams(req, params...)
	}
	return req.WithContext(securityAuditCtx(req.Context(), middleware.CredentialSessionCookie, userID))
}

func assertMemberAuditOmits(t *testing.T, row memberAuditRow, secret string) {
	t.Helper()
	raw, _ := json.Marshal(row.Details)
	if secret != "" && strings.Contains(string(raw)+row.TargetLabel, secret) {
		t.Fatalf("audit row leaks a secret value: %s", raw)
	}
}

func TestSecurityAudit_InvitationCreatedRevokedAccepted(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	allow := &stubInvitationRateLimiter{allowed: true}
	useInvitationRateLimiters(t, InvitationRateLimiters{Actor: allow, Workspace: allow, Recipient: allow})
	wsID := memberAuditWorkspace(t)

	// Created, then revoked.
	revokedEmail := "audit-invitee-" + uuid.NewString() + "@multica.ai"
	var created InvitationResponse
	testutil.Call(t, testHandler.CreateInvitation, memberAuditRequest(testUserID, "POST", "/api/workspaces/"+wsID+"/members",
		CreateMemberRequest{Email: revokedEmail, Role: "admin"}, "id", wsID)).Want(http.StatusCreated).JSON(&created)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM workspace_invitation WHERE id = $1`, created.ID)
	})

	row := oneMemberAuditRow(t, wsID, securityaudit.ActionInvitationCreated)
	if row.ActorType != securityaudit.ActorMember || row.ActorID != testUserID ||
		row.TargetType != "invitation" || row.TargetID != created.ID || row.TargetLabel != revokedEmail {
		t.Fatalf("created row = %+v", row)
	}
	if _, dup := row.Details["invitee_email"]; dup || row.Details["role"] != "admin" || row.Details["expires_at"] == "" {
		t.Fatalf("created details = %v", row.Details)
	}

	testutil.Call(t, testHandler.RevokeInvitation, memberAuditRequest(testUserID, "DELETE", "/api/workspaces/"+wsID+"/invitations/"+created.ID,
		nil, "id", wsID, "invitationId", created.ID)).Want(http.StatusNoContent)
	row = oneMemberAuditRow(t, wsID, securityaudit.ActionInvitationRevoked)
	if row.ActorID != testUserID || row.TargetID != created.ID || row.Details["invitation_id"] != created.ID {
		t.Fatalf("revoked row = %+v", row)
	}

	// Accepted by the invitee, who is the actor.
	inviteeID, inviteeEmail := memberAuditUser(t, "invitee")
	invitationID := dbfx.Insert(t, "workspace_invitation", testutil.Cols{
		"workspace_id":    wsID,
		"inviter_id":      testUserID,
		"invitee_email":   inviteeEmail,
		"invitee_user_id": inviteeID,
		"role":            "member",
		"status":          "pending",
		"expires_at":      testutil.Raw("now() + interval '1 day'"),
	})
	var member MemberWithUserResponse
	testutil.Call(t, testHandler.AcceptInvitation, memberAuditRequest(inviteeID, "POST", "/api/invitations/"+invitationID+"/accept",
		nil, "id", invitationID)).Want(http.StatusOK).JSON(&member)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, wsID, inviteeID)
	})
	row = oneMemberAuditRow(t, wsID, securityaudit.ActionInvitationAccepted)
	if row.ActorID != inviteeID || row.TargetID != invitationID || row.Details["member_id"] != member.ID ||
		row.Details["inviter_id"] != testUserID || row.Details["role"] != "member" {
		t.Fatalf("accepted row = %+v", row)
	}
}

func TestSecurityAudit_ShareLinkCreatedResetRevokedJoined(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	wsID := memberAuditWorkspace(t)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM workspace_share_link WHERE workspace_id = $1`, wsID)
	})
	create := func() db.WorkspaceShareLink {
		t.Helper()
		var resp ShareLinkResponse
		expires := 24
		testutil.Call(t, testHandler.CreateShareLink, memberAuditRequest(testUserID, "POST", "/api/workspaces/"+wsID+"/share-links",
			CreateShareLinkRequest{Role: "member", ExpiresIn: &expires}, "id", wsID)).Want(http.StatusCreated).JSON(&resp)
		return db.WorkspaceShareLink{ID: parseUUID(resp.ID), Code: resp.Code}
	}

	first := create()
	row := oneMemberAuditRow(t, wsID, securityaudit.ActionShareLinkCreated)
	if row.ActorID != testUserID || row.TargetType != "share_link" || row.TargetID != uuidToString(first.ID) ||
		row.Details["role"] != "member" || row.Details["expires_at"] == nil {
		t.Fatalf("created row = %+v", row)
	}
	assertMemberAuditOmits(t, row, first.Code)

	second := create()
	row = oneMemberAuditRow(t, wsID, securityaudit.ActionShareLinkReset)
	replaced, _ := row.Details["replaced_share_link_ids"].([]any)
	if row.TargetID != uuidToString(second.ID) || len(replaced) != 1 || replaced[0] != uuidToString(first.ID) {
		t.Fatalf("reset row = %+v", row)
	}
	assertMemberAuditOmits(t, row, second.Code)
	if n := len(memberAuditRows(t, wsID, securityaudit.ActionShareLinkCreated)); n != 1 {
		t.Fatalf("created rows after reset = %d, want 1", n)
	}

	// Joining through the link is accepting the workspace's open invitation.
	joinerID, _ := memberAuditUser(t, "joiner")
	testutil.Call(t, testHandler.JoinByShareLink, memberAuditRequest(joinerID, "POST", "/api/share-links/join",
		JoinByShareLinkRequest{Code: second.Code})).Want(http.StatusOK)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, wsID, joinerID)
	})
	row = oneMemberAuditRow(t, wsID, securityaudit.ActionInvitationAccepted)
	if row.ActorID != joinerID || row.TargetType != "share_link" || row.TargetID != uuidToString(second.ID) ||
		row.TargetLabel != "" || row.Details["invitee_email"] != nil || row.Details["via"] != "share_link" || row.Details["member_id"] == nil {
		t.Fatalf("join row = %+v", row)
	}
	assertMemberAuditOmits(t, row, second.Code)

	testutil.Call(t, testHandler.RevokeShareLink, memberAuditRequest(testUserID, "DELETE", "/api/workspaces/"+wsID+"/share-links/"+uuidToString(second.ID),
		nil, "id", wsID, "linkId", uuidToString(second.ID))).Want(http.StatusNoContent)
	row = oneMemberAuditRow(t, wsID, securityaudit.ActionShareLinkRevoked)
	if row.ActorID != testUserID || row.TargetID != uuidToString(second.ID) {
		t.Fatalf("revoked row = %+v", row)
	}
}

func TestSecurityAudit_MemberRoleChangedRemovedLeft(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	wsID := memberAuditWorkspace(t)
	targetID, targetEmail := memberAuditUser(t, "target")
	targetMemberID := dbfx.Member(t, wsID, targetID, "member")

	update := func(role string) {
		t.Helper()
		testutil.Call(t, testHandler.UpdateMember, memberAuditRequest(testUserID, "PATCH", "/api/workspaces/"+wsID+"/members/"+targetMemberID,
			UpdateMemberRequest{Role: role}, "id", wsID, "memberId", targetMemberID)).Want(http.StatusOK)
	}

	update("admin")
	row := oneMemberAuditRow(t, wsID, securityaudit.ActionMemberRoleChanged)
	if row.ActorID != testUserID || row.TargetType != "member" || row.TargetID != targetID || row.TargetLabel != targetEmail ||
		row.Details["old_role"] != "member" || row.Details["new_role"] != "admin" || row.Severity != securityaudit.SeverityMedium {
		t.Fatalf("role row = %+v", row)
	}
	if n := len(memberAuditRows(t, wsID, securityaudit.ActionWorkspaceOwnerTransferred)); n != 0 {
		t.Fatalf("ownership rows after admin grant = %d, want 0", n)
	}

	// Granting ownership is a role change and an ownership transfer.
	update("owner")
	if n := len(memberAuditRows(t, wsID, securityaudit.ActionMemberRoleChanged)); n != 2 {
		t.Fatalf("role rows = %d, want 2", n)
	}
	row = oneMemberAuditRow(t, wsID, securityaudit.ActionWorkspaceOwnerTransferred)
	if row.ActorID != testUserID || row.TargetID != targetID || row.Details["old_owner_user_id"] != testUserID ||
		row.Details["new_owner_user_id"] != targetID || row.Severity != securityaudit.SeverityHigh {
		t.Fatalf("ownership row = %+v", row)
	}

	// The new owner leaves on their own.
	testutil.Call(t, testHandler.LeaveWorkspace, memberAuditRequest(targetID, "POST", "/api/workspaces/"+wsID+"/leave",
		nil, "id", wsID)).Want(http.StatusNoContent)
	row = oneMemberAuditRow(t, wsID, securityaudit.ActionMemberLeft)
	if row.ActorID != targetID || row.TargetID != targetID || row.Details["role"] != "owner" || row.Details["member_id"] != targetMemberID {
		t.Fatalf("left row = %+v", row)
	}

	// An admin removes another member.
	removedID, removedEmail := memberAuditUser(t, "removed")
	removedMemberID := dbfx.Member(t, wsID, removedID, "member")
	testutil.Call(t, testHandler.DeleteMember, memberAuditRequest(testUserID, "DELETE", "/api/workspaces/"+wsID+"/members/"+removedMemberID,
		nil, "id", wsID, "memberId", removedMemberID)).Want(http.StatusNoContent)
	row = oneMemberAuditRow(t, wsID, securityaudit.ActionMemberRemoved)
	if row.ActorID != testUserID || row.TargetID != removedID || row.TargetLabel != removedEmail || row.Details["member_id"] != removedMemberID {
		t.Fatalf("removed row = %+v", row)
	}
}

// The deletion worker hands a workspace on and leaves it for a deleted
// account; both are recorded as system actions, and the deleted account's
// email is not snapshotted.
func TestSecurityAudit_AccountDeletionLeaveAndSuccessor(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	ownerID, _ := memberAuditUser(t, "deleted-owner")
	successorID, successorEmail := memberAuditUser(t, "successor")
	slug := "audit-acctdel-" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	wsID := dbfx.Workspace(t, "Audit Account Deletion", slug)
	ownerMemberID := dbfx.Member(t, wsID, ownerID, "owner")
	successorMemberID := dbfx.Member(t, wsID, successorID, "admin")

	var report accountDeletionReport
	if err := testHandler.accountDeletionLeaveWorkspace(ctx, parseUUID(ownerID), db.ListAccountDeletionWorkspacesRow{
		MemberID: parseUUID(ownerMemberID), Role: "owner", WorkspaceID: parseUUID(wsID),
	}, &report); err != nil {
		t.Fatalf("leave: %v", err)
	}

	row := oneMemberAuditRow(t, wsID, securityaudit.ActionWorkspaceOwnerTransferred)
	if row.ActorType != securityaudit.ActorSystem || row.ActorID != "" || row.TargetID != successorID ||
		row.TargetLabel != successorEmail || row.Details["old_owner_user_id"] != ownerID || row.Details["reason"] != "account_deleted" {
		t.Fatalf("ownership row = %+v", row)
	}
	row = oneMemberAuditRow(t, wsID, securityaudit.ActionMemberRoleChanged)
	if row.ActorType != securityaudit.ActorSystem || row.TargetID != successorID || row.Details["member_id"] != successorMemberID ||
		row.Details["old_role"] != "admin" || row.Details["new_role"] != "owner" {
		t.Fatalf("role row = %+v", row)
	}
	row = oneMemberAuditRow(t, wsID, securityaudit.ActionMemberLeft)
	if row.ActorType != securityaudit.ActorSystem || row.TargetID != ownerID || row.TargetLabel != "" || row.Details["reason"] != "account_deleted" {
		t.Fatalf("left row = %+v", row)
	}
}

// The audit row of a workspace deletion commits with the teardown and
// outlives the workspace it describes.
func TestSecurityAudit_WorkspaceDeletedRowOutlivesWorkspace(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	wsID := memberAuditWorkspace(t)
	// An audit row from before the deletion must survive it too.
	memberID, _ := memberAuditUser(t, "before-delete")
	memberRowID := dbfx.Member(t, wsID, memberID, "member")
	testutil.Call(t, testHandler.DeleteMember, memberAuditRequest(testUserID, "DELETE", "/api/workspaces/"+wsID+"/members/"+memberRowID,
		nil, "id", wsID, "memberId", memberRowID)).Want(http.StatusNoContent)

	testutil.Call(t, testHandler.DeleteWorkspace, memberAuditRequest(testUserID, "DELETE", "/api/workspaces/"+wsID,
		nil, "id", wsID)).Want(http.StatusNoContent)

	if n := dbfx.Count(t, `SELECT count(*) FROM workspace WHERE id = $1`, wsID); n != 0 {
		t.Fatalf("workspace still exists")
	}
	row := oneMemberAuditRow(t, wsID, securityaudit.ActionWorkspaceDeleted)
	if row.ActorType != securityaudit.ActorMember || row.ActorID != testUserID || row.TargetType != "workspace" ||
		row.TargetID != wsID || row.TargetLabel != "Audit Member Test" || row.Details["workspace_slug"] == nil ||
		row.Severity != securityaudit.SeverityHigh {
		t.Fatalf("deleted row = %+v", row)
	}
	oneMemberAuditRow(t, wsID, securityaudit.ActionMemberRemoved)
}
