package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestProvisionMembersSuspendedAccountsLeaveDatabaseAndEventsUntouched(t *testing.T) {
	withFeatureFlag(t, testHandler, featureflags.BulkMemberProvisioning, true)
	for _, tc := range []struct {
		name   string
		member bool
	}{
		{name: "existing account"},
		{name: "existing member", member: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			email := provisionLimitEmail("suspended")
			userID := dbfx.User(t, "Suspended account", email, testutil.Cols{
				"suspended_at": testutil.Raw("now()"),
				"updated_at":   testutil.Raw("'2001-01-01'::timestamptz"),
			})
			invitationID := pendingInvitation(t, testWorkspaceID, email, userID)
			if tc.member {
				dbfx.Member(t, testWorkspaceID, userID, "admin")
			} else {
				dbfx.Cleanup(t, `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, userID)
			}
			snapshot := func() string {
				var state string
				dbfx.QueryRow(t, `SELECT jsonb_build_object(
					'user', (SELECT to_jsonb(u) FROM "user" u WHERE id = $1),
					'member', (SELECT to_jsonb(m) FROM member m WHERE user_id = $1 AND workspace_id = $2),
					'invitation', (SELECT to_jsonb(i) FROM workspace_invitation i WHERE id = $3)
				)::text`, userID, testWorkspaceID, invitationID).Scan(&state)
				return state
			}
			before := snapshot()
			h := *testHandler
			h.Bus = events.New()
			published := 0
			h.Bus.SubscribeAll(func(events.Event) { published++ })
			var out ProvisionMembersResponse
			testutil.Call(t, h.ProvisionMembers, provisionMembersRequest([]ProvisionMemberEntry{{Email: email}})).Want(http.StatusOK).JSON(&out)
			if len(out.Results) != 1 || out.Results[0].Status != ProvisionMemberStatusFailed ||
				out.Results[0].Error != auth.AccountSuspendedError || out.Results[0].UserID != "" || out.Results[0].MemberID != "" {
				t.Errorf("suspended account outcome: %+v", out)
			}
			if after := snapshot(); after != before {
				t.Error("suspended account request changed user, member, or invitation state")
			}
			if published != 0 {
				t.Errorf("suspended account request published %d events", published)
			}
		})
	}
}
