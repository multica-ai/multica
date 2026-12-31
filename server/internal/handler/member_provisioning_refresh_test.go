package handler

import (
	"context"
	"net/http"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestProvisionMembersRecordsDirectSource(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BulkMemberProvisioning, true)
	for _, tc := range []struct {
		label  string
		status string
	}{
		{label: "new account", status: ProvisionMemberStatusCreated},
		{label: "existing account", status: ProvisionMemberStatusAdded},
	} {
		t.Run(tc.label, func(t *testing.T) {
			wsID := memberLimitWorkspace(t, 0)
			email := provisionLimitEmail("source")
			if tc.status == ProvisionMemberStatusAdded {
				dbfx.User(t, "Existing account", email)
			} else {
				cleanupProvisionLimitUsers(t, email)
			}
			pendingInvitation(t, wsID, email, "")
			out := provisionIntoWorkspace(t, wsID, ProvisionMemberEntry{Email: email})
			if len(out.Results) != 1 || out.Results[0].Status != tc.status {
				t.Fatalf("provision outcome = %+v, want %s", out.Results, tc.status)
			}
			wantSource := "direct_provision"
			assertMemberJoinSource(t, wsID, out.Results[0].UserID, &wantSource, nil, nil)
		})
	}
}

func TestProvisionMembersRetryPreservesPreviousSource(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BulkMemberProvisioning, true)
	wsID := memberLimitWorkspace(t, 0)
	email := provisionLimitEmail("prior-source")
	userID := dbfx.User(t, "Existing member", email)
	invitationID := pendingInvitation(t, wsID, email, userID)
	dbfx.Exec(t, `UPDATE workspace_invitation SET status = 'accepted' WHERE id = $1`, invitationID)
	dbfx.Insert(t, "member", testutil.Cols{
		"workspace_id":   wsID,
		"user_id":        userID,
		"role":           "admin",
		"join_source":    "email_invite",
		"join_source_id": invitationID,
		"invited_by":     testUserID,
	})
	out := provisionIntoWorkspace(t, wsID, ProvisionMemberEntry{Email: email})
	if len(out.Results) != 1 || out.Results[0].Status != ProvisionMemberStatusAlreadyMember || out.Results[0].Role != "admin" {
		t.Fatalf("retry outcome = %+v", out.Results)
	}
	wantSource, inviterID := "email_invite", testUserID
	assertMemberJoinSource(t, wsID, userID, &wantSource, &invitationID, &inviterID)
}

type provisionBeforeBegin struct {
	txStarter
	fn func()
}

func (s provisionBeforeBegin) Begin(ctx context.Context) (pgx.Tx, error) {
	s.fn()
	return s.txStarter.Begin(ctx)
}

func TestProvisionMembersChecksCurrentMembershipAtAdmission(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BulkMemberProvisioning, true)
	for _, tc := range []struct {
		name      string
		wasMember bool
		want      string
	}{
		{name: "member removed before admission", wasMember: true, want: ProvisionMemberStatusFailed},
		{name: "member added before admission", want: ProvisionMemberStatusAlreadyMember},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wsID := memberLimitWorkspace(t, 0)
			useMemberLimit(t, wsID, entitlement.ActionEnforce, 2)
			email := provisionLimitEmail("target")
			targetID := dbfx.User(t, "Target", email)
			otherID := dbfx.User(t, "Other member", provisionLimitEmail("other"))
			before, after := otherID, targetID
			if tc.wasMember {
				before, after = targetID, otherID
			}
			dbfx.Member(t, wsID, before, "member")
			h := *testHandler
			h.TxStarter = provisionBeforeBegin{txStarter: h.TxStarter, fn: func() {
				dbfx.Exec(t, `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, wsID, before)
				dbfx.Member(t, wsID, after, "member")
			}}
			path := "/api/workspaces/" + wsID + "/members/provision"
			req := newRequest(http.MethodPost, path, ProvisionMembersRequest{Entries: []ProvisionMemberEntry{{Email: email}}})
			req.Header.Set("X-Workspace-ID", wsID)
			var out ProvisionMembersResponse
			testutil.Call(t, h.ProvisionMembers, withURLParam(req, "id", wsID)).Want(http.StatusOK).JSON(&out)
			if len(out.Results) != 1 || out.Results[0].Status != tc.want {
				t.Fatalf("provision outcome = %+v, want %s", out.Results, tc.want)
			}
			if tc.wasMember && out.Results[0].Error != errMemberLimitReached.Error() {
				t.Fatalf("refusal = %q, want member limit", out.Results[0].Error)
			}
			if got := memberCount(t, wsID); got != 2 {
				t.Fatalf("member count = %d, want 2", got)
			}
		})
	}
}
