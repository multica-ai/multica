package handler

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func assertMemberJoinSource(t *testing.T, workspaceID, userID string, wantSource, wantSourceID, wantInvitedBy *string) {
	t.Helper()
	var gotSource pgtype.Text
	var gotSourceID, gotInvitedBy pgtype.UUID
	if err := testPool.QueryRow(context.Background(), `
		SELECT join_source, join_source_id, invited_by
		FROM member
		WHERE workspace_id = $1 AND user_id = $2
	`, parseUUID(workspaceID), parseUUID(userID)).Scan(&gotSource, &gotSourceID, &gotInvitedBy); err != nil {
		t.Fatalf("load member join source: %v", err)
	}

	checkText := func(name string, got pgtype.Text, want *string) {
		if want == nil {
			if got.Valid {
				t.Errorf("%s = %q, want NULL", name, got.String)
			}
			return
		}
		if !got.Valid || got.String != *want {
			t.Errorf("%s = %q (valid=%v), want %q", name, got.String, got.Valid, *want)
		}
	}
	checkUUID := func(name string, got pgtype.UUID, want *string) {
		if want == nil {
			if got.Valid {
				t.Errorf("%s = %q, want NULL", name, uuidToString(got))
			}
			return
		}
		if !got.Valid || uuidToString(got) != *want {
			t.Errorf("%s = %q (valid=%v), want %q", name, uuidToString(got), got.Valid, *want)
		}
	}

	checkText("join_source", gotSource, wantSource)
	checkUUID("join_source_id", gotSourceID, wantSourceID)
	checkUUID("invited_by", gotInvitedBy, wantInvitedBy)
}

func TestMemberJoinSource_CreateWorkspace(t *testing.T) {
	creatorID := dbfx.User(t, "WS Creator", "join-src-creator-"+uuid.NewString()[:8]+"@example.test")
	slug := "join-src-ws-" + uuid.NewString()[:8]

	req := newRequest(http.MethodPost, "/api/workspaces", CreateWorkspaceRequest{
		Name: "Join Source WS",
		Slug: slug,
	})
	req.Header.Set("X-User-ID", creatorID)

	var ws WorkspaceResponse
	testutil.Call(t, testHandler.CreateWorkspace, req).Want(http.StatusCreated).JSON(&ws)
	dbfx.Cleanup(t, `DELETE FROM member WHERE workspace_id = $1`, parseUUID(ws.ID))
	dbfx.Cleanup(t, `DELETE FROM issue_status WHERE workspace_id = $1`, parseUUID(ws.ID))
	dbfx.Cleanup(t, `DELETE FROM workspace WHERE id = $1`, parseUUID(ws.ID))

	wantSource := memberJoinSourceCreator
	assertMemberJoinSource(t, ws.ID, creatorID, &wantSource, nil, nil)
}

func TestMemberJoinSource_AcceptInvitation(t *testing.T) {
	ws := dbfx.Workspace(t, "Invite Source WS", "join-src-inv-"+uuid.NewString()[:8])
	inviterID := dbfx.User(t, "Inviter", "join-src-inviter-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Member(t, ws, inviterID, "owner")

	t.Run("member invitation", func(t *testing.T) {
		inviteeEmail := "join-src-invitee-" + uuid.NewString()[:8] + "@example.test"
		inviteeID := dbfx.User(t, "Invitee", inviteeEmail)
		dbfx.Cleanup(t, `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, parseUUID(ws), parseUUID(inviteeID))

		invitationID := dbfx.Insert(t, "workspace_invitation", testutil.Cols{
			"workspace_id":    ws,
			"inviter_id":      inviterID,
			"invitee_email":   inviteeEmail,
			"invitee_user_id": inviteeID,
			"role":            "member",
			"status":          "pending",
			"expires_at":      testutil.Raw("now() + interval '7 days'"),
		})

		req := newRequest(http.MethodPost, "/api/invitations/"+invitationID+"/accept", nil)
		req.Header.Set("X-User-ID", inviteeID)
		req = withURLParam(req, "id", invitationID)
		testutil.Call(t, testHandler.AcceptInvitation, req).Want(http.StatusOK)

		wantSource := memberJoinSourceEmailInvite
		assertMemberJoinSource(t, ws, inviteeID, &wantSource, &invitationID, &inviterID)
	})

	t.Run("guest invitation", func(t *testing.T) {
		projID := dbfx.Insert(t, "project", testutil.Cols{
			"workspace_id": ws,
			"title":        "Guest Join Source Project",
			"visibility":   "members",
		})
		guestEmail := "join-src-guest-" + uuid.NewString()[:8] + "@example.test"
		guestID := dbfx.User(t, "Guest Invitee", guestEmail)
		dbfx.Cleanup(t, `DELETE FROM project_member WHERE workspace_id = $1 AND user_id = $2`, parseUUID(ws), parseUUID(guestID))
		dbfx.Cleanup(t, `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, parseUUID(ws), parseUUID(guestID))

		invitationID := dbfx.Insert(t, "workspace_invitation", testutil.Cols{
			"workspace_id":    ws,
			"inviter_id":      inviterID,
			"invitee_email":   guestEmail,
			"invitee_user_id": guestID,
			"role":            "guest",
			"project_ids":     testutil.Raw("ARRAY['" + projID + "'::uuid]"),
			"status":          "pending",
			"expires_at":      testutil.Raw("now() + interval '7 days'"),
		})

		req := newRequest(http.MethodPost, "/api/invitations/"+invitationID+"/accept", nil)
		req.Header.Set("X-User-ID", guestID)
		req = withURLParam(req, "id", invitationID)
		testutil.Call(t, testHandler.AcceptInvitation, req).Want(http.StatusOK)

		wantSource := memberJoinSourceEmailInvite
		assertMemberJoinSource(t, ws, guestID, &wantSource, &invitationID, &inviterID)
	})
}

func TestMemberJoinSource_JoinByShareLink(t *testing.T) {
	ws := dbfx.Workspace(t, "Share Source WS", "join-src-share-"+uuid.NewString()[:8])
	linkCreatorID := dbfx.User(t, "Link Creator", "join-src-link-creator-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Member(t, ws, linkCreatorID, "owner")
	dbfx.Cleanup(t, `DELETE FROM workspace_share_link WHERE workspace_id = $1`, parseUUID(ws))

	code := "joinsrc-" + uuid.NewString()[:12]
	linkID := dbfx.Insert(t, "workspace_share_link", testutil.Cols{
		"workspace_id": ws,
		"code":         code,
		"code_hash":    auth.HashToken(code),
		"created_by":   linkCreatorID,
		"role":         "member",
		"is_active":    true,
		"expires_at":   testutil.Raw("now() + interval '7 days'"),
	})

	t.Run("direct share link join", func(t *testing.T) {
		joinerID := dbfx.User(t, "Link Joiner", "join-src-link-joiner-"+uuid.NewString()[:8]+"@example.test")
		dbfx.Cleanup(t, `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, parseUUID(ws), parseUUID(joinerID))

		req := newRequest(http.MethodPost, "/api/share-links/join", JoinByShareLinkRequest{Code: code})
		req.Header.Set("X-User-ID", joinerID)
		testutil.Call(t, testHandler.JoinByShareLink, req).Want(http.StatusOK)

		wantSource := memberJoinSourceShareLink
		assertMemberJoinSource(t, ws, joinerID, &wantSource, &linkID, &linkCreatorID)
	})

	t.Run("share link wins when user also holds pending email invitation", func(t *testing.T) {
		otherInviterID := dbfx.User(t, "Other Inviter", "join-src-other-inviter-"+uuid.NewString()[:8]+"@example.test")
		dbfx.Member(t, ws, otherInviterID, "admin")

		joinerEmail := "join-src-overlap-" + uuid.NewString()[:8] + "@example.test"
		joinerID := dbfx.User(t, "Overlap Joiner", joinerEmail)
		dbfx.Cleanup(t, `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, parseUUID(ws), parseUUID(joinerID))

		invitationID := dbfx.Insert(t, "workspace_invitation", testutil.Cols{
			"workspace_id":    ws,
			"inviter_id":      otherInviterID,
			"invitee_email":   joinerEmail,
			"invitee_user_id": joinerID,
			"role":            "member",
			"status":          "pending",
			"expires_at":      testutil.Raw("now() + interval '7 days'"),
		})

		req := newRequest(http.MethodPost, "/api/share-links/join", JoinByShareLinkRequest{Code: code})
		req.Header.Set("X-User-ID", joinerID)
		testutil.Call(t, testHandler.JoinByShareLink, req).Want(http.StatusOK)

		wantSource := memberJoinSourceShareLink
		assertMemberJoinSource(t, ws, joinerID, &wantSource, &linkID, &linkCreatorID)

		var invStatus string
		dbfx.QueryRow(t, `SELECT status FROM workspace_invitation WHERE id = $1`, invitationID).Scan(&invStatus)
		if invStatus != "accepted" {
			t.Fatalf("overlapping invitation status = %q, want accepted", invStatus)
		}
	})
}

func TestMemberJoinSource_HistoricalNullCompatibleAndInvalidRejected(t *testing.T) {
	ws := dbfx.Workspace(t, "Legacy Member WS", "join-src-legacy-"+uuid.NewString()[:8])
	legacyUserID := dbfx.User(t, "Legacy User", "join-src-legacy-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Member(t, ws, legacyUserID, "member")

	assertMemberJoinSource(t, ws, legacyUserID, nil, nil, nil)

	member, err := testHandler.Queries.GetMemberByUserAndWorkspace(context.Background(), db.GetMemberByUserAndWorkspaceParams{
		UserID:      parseUUID(legacyUserID),
		WorkspaceID: parseUUID(ws),
	})
	if err != nil {
		t.Fatalf("load legacy member: %v", err)
	}
	if member.JoinSource.Valid || member.JoinSourceID.Valid || member.InvitedBy.Valid {
		t.Fatalf("legacy member should have NULL join source fields, got %+v", member)
	}

	invalidUserID := dbfx.User(t, "Invalid Source User", "join-src-invalid-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Cleanup(t, `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, parseUUID(ws), parseUUID(invalidUserID))
	_, err = testHandler.Queries.CreateMember(context.Background(), db.CreateMemberParams{
		WorkspaceID: parseUUID(ws),
		UserID:      parseUUID(invalidUserID),
		Role:        "member",
		JoinSource:  pgtype.Text{String: "unknown_source", Valid: true},
	})
	if err == nil {
		t.Fatal("expected CHECK constraint error for invalid join_source, got nil")
	}
}

func TestRevokeInvitation_SoftStatePreservesRowAndExternalContract(t *testing.T) {
	ws := dbfx.Workspace(t, "Revoke Soft WS", "revoke-soft-"+uuid.NewString()[:8])
	ownerID := dbfx.User(t, "Owner", "revoke-soft-owner-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Member(t, ws, ownerID, "owner")

	inviteeEmail := "revoke-soft-invitee-" + uuid.NewString()[:8] + "@example.test"
	inviteeID := dbfx.User(t, "Invitee", inviteeEmail)
	dbfx.Cleanup(t, `DELETE FROM workspace_invitation WHERE workspace_id = $1`, parseUUID(ws))

	// Create invitation via handler.
	createReq := newRequest(http.MethodPost, "/api/workspaces/"+ws+"/members", CreateMemberRequest{
		Email: inviteeEmail,
		Role:  "member",
	})
	createReq.Header.Set("X-User-ID", ownerID)
	createReq = withURLParam(createReq, "id", ws)
	var created InvitationResponse
	testutil.Call(t, testHandler.CreateInvitation, createReq).Want(http.StatusCreated).JSON(&created)

	// Revoke via handler.
	revokeReq := newRequest(http.MethodDelete, "/api/workspaces/"+ws+"/invitations/"+created.ID, nil)
	revokeReq.Header.Set("X-User-ID", ownerID)
	revokeReq = withURLParams(revokeReq, "id", ws, "invitationId", created.ID)
	testutil.Call(t, testHandler.RevokeInvitation, revokeReq).Want(http.StatusNoContent)

	// Row is preserved in soft-state 'revoked'.
	var status string
	dbfx.QueryRow(t, `SELECT status FROM workspace_invitation WHERE id = $1`, created.ID).Scan(&status)
	if status != "revoked" {
		t.Fatalf("invitation status = %q, want revoked", status)
	}

	// Second revoke returns 404.
	revokeAgainReq := newRequest(http.MethodDelete, "/api/workspaces/"+ws+"/invitations/"+created.ID, nil)
	revokeAgainReq.Header.Set("X-User-ID", ownerID)
	revokeAgainReq = withURLParams(revokeAgainReq, "id", ws, "invitationId", created.ID)
	testutil.Call(t, testHandler.RevokeInvitation, revokeAgainReq).Want(http.StatusNotFound)

	// External contract for invitee: GET and accept return 404 (identical to pre-soft-state);
	// decline is an idempotent 204 that leaves status='revoked' untouched.
	getReq := newRequest(http.MethodGet, "/api/invitations/"+created.ID, nil)
	getReq.Header.Set("X-User-ID", inviteeID)
	getReq = withURLParam(getReq, "id", created.ID)
	testutil.Call(t, testHandler.GetMyInvitation, getReq).Want(http.StatusNotFound)

	acceptReq := newRequest(http.MethodPost, "/api/invitations/"+created.ID+"/accept", nil)
	acceptReq.Header.Set("X-User-ID", inviteeID)
	acceptReq = withURLParam(acceptReq, "id", created.ID)
	testutil.Call(t, testHandler.AcceptInvitation, acceptReq).Want(http.StatusNotFound)

	declineReq := newRequest(http.MethodPost, "/api/invitations/"+created.ID+"/decline", nil)
	declineReq.Header.Set("X-User-ID", inviteeID)
	declineReq = withURLParam(declineReq, "id", created.ID)
	testutil.Call(t, testHandler.DeclineInvitation, declineReq).Want(http.StatusNoContent)

	dbfx.QueryRow(t, `SELECT status FROM workspace_invitation WHERE id = $1`, created.ID).Scan(&status)
	if status != "revoked" {
		t.Fatalf("status after decline = %q, want revoked", status)
	}

	// Pending lists and slot counts exclude the revoked row.
	wsPending, err := testHandler.Queries.ListPendingInvitationsByWorkspace(context.Background(), parseUUID(ws))
	if err != nil {
		t.Fatalf("list workspace pending: %v", err)
	}
	if len(wsPending) != 0 {
		t.Fatalf("workspace pending invitations = %d, want 0", len(wsPending))
	}
	userPending, err := testHandler.Queries.ListPendingInvitationsForUser(context.Background(), db.ListPendingInvitationsForUserParams{
		InviteeUserID: parseUUID(inviteeID),
		InviteeEmail:  inviteeEmail,
	})
	if err != nil {
		t.Fatalf("list user pending: %v", err)
	}
	if len(userPending) != 0 {
		t.Fatalf("user pending invitations = %d, want 0", len(userPending))
	}
	slots, err := testHandler.Queries.CountWorkspaceMemberSlots(context.Background(), parseUUID(ws))
	if err != nil {
		t.Fatalf("count member slots: %v", err)
	}
	if slots.PendingInvitations != 0 {
		t.Fatalf("pending invitation slots = %d, want 0", slots.PendingInvitations)
	}

	// Re-inviting the same email succeeds and leaves the historical revoked row intact.
	reinviteReq := newRequest(http.MethodPost, "/api/workspaces/"+ws+"/members", CreateMemberRequest{
		Email: inviteeEmail,
		Role:  "member",
	})
	reinviteReq.Header.Set("X-User-ID", ownerID)
	reinviteReq = withURLParam(reinviteReq, "id", ws)
	var reinvited InvitationResponse
	testutil.Call(t, testHandler.CreateInvitation, reinviteReq).Want(http.StatusCreated).JSON(&reinvited)
	if reinvited.ID == created.ID {
		t.Fatal("re-invitation reused revoked invitation ID")
	}
	if total := dbfx.Count(t, `SELECT count(*) FROM workspace_invitation WHERE workspace_id = $1 AND invitee_email = $2`, parseUUID(ws), inviteeEmail); total != 2 {
		t.Fatalf("total invitations for email = %d, want 2 (1 revoked + 1 pending)", total)
	}
}

func TestAccountDeletion_HardDeletesInviteePendingInvitations(t *testing.T) {
	ctx := context.Background()
	ws := dbfx.Workspace(t, "Inviter WS", "acct-del-inviter-"+uuid.NewString()[:8])
	ownerID := dbfx.User(t, "WS Owner", "acct-del-owner-"+uuid.NewString()[:8]+"@example.test")
	dbfx.Member(t, ws, ownerID, "owner")

	inviteeID, inviteeEmail := newDeletionTestUser(t, "")
	inviteID := dbfx.Insert(t, "workspace_invitation", testutil.Cols{
		"workspace_id":    ws,
		"inviter_id":      ownerID,
		"invitee_email":   inviteeEmail,
		"invitee_user_id": inviteeID,
		"role":            "member",
		"status":          "pending",
		"expires_at":      testutil.Raw("now() + interval '7 days'"),
	})
	codeID := dbfx.Insert(t, "verification_code", testutil.Cols{
		"email":      inviteeEmail,
		"code_hash":  "x",
		"purpose":    auth.VerificationPurposeAccountDeletion,
		"expires_at": testutil.Raw("now() + interval '10 minutes'"),
	})

	if _, err := testHandler.commitAccountDeletion(ctx, parseUUID(inviteeID), inviteeEmail, parseUUID(codeID), "web", map[string]bool{}); err != nil {
		t.Fatalf("commit account deletion: %v", err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM workspace_invitation WHERE id = $1`, inviteID); n != 0 {
		t.Fatalf("pending invitation for deleted account still exists (count=%d), want physically deleted", n)
	}
}
