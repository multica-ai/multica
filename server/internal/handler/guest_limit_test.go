package handler

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/entitlement"
	"github.com/multica-ai/multica/server/internal/entitlement/entitlementtest"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// guestLimitWorkspace is memberLimitWorkspace with guests guests and one
// project to share with them.
func guestLimitWorkspace(t *testing.T, members, guests int) (workspaceID, projectID string) {
	t.Helper()
	workspaceID = memberLimitWorkspace(t, members)
	suffix := uuid.NewString()[:8]
	projectID = dbfx.Project(t, "Guest limit "+suffix, testutil.Cols{"workspace_id": workspaceID})
	dbfx.Cleanup(t, `DELETE FROM project_member WHERE project_id = $1`, projectID)
	for i := 0; i < guests; i++ {
		userID := dbfx.User(t, fmt.Sprintf("Guest limit %s %d", suffix, i), fmt.Sprintf("guest-limit-%s-%d@multica.ai", suffix, i))
		dbfx.Member(t, workspaceID, userID, "guest")
	}
	return workspaceID, projectID
}

// useGuestLimit points the shared handler at a stub whose guest_count gate in
// workspaceID has action and limit. The members gate and the guests feature
// stay off.
func useGuestLimit(t *testing.T, workspaceID string, action entitlement.Action, limit int) *entitlementtest.Stub {
	t.Helper()
	stub := useMemberLimit(t, workspaceID, entitlement.ActionOff, 0)
	stub.Set(uuid.MustParse(workspaceID), entitlement.GateGuestCount, memberLimitDecision(action, limit))
	return stub
}

func pendingGuestInvitation(t *testing.T, workspaceID, projectID, email, userID string) string {
	t.Helper()
	cols := testutil.Cols{
		"workspace_id":  workspaceID,
		"inviter_id":    testUserID,
		"invitee_email": email,
		"role":          "guest",
		"status":        "pending",
		"project_ids":   testutil.Raw(fmt.Sprintf("ARRAY['%s']::uuid[]", projectID)),
		"expires_at":    testutil.Raw("now() + interval '1 day'"),
	}
	if userID != "" {
		cols["invitee_user_id"] = userID
	}
	return dbfx.Insert(t, "workspace_invitation", cols)
}

func guestLimitOverageOf(t *testing.T, workspaceID string) memberLimitOverage {
	t.Helper()
	var o memberLimitOverage
	dbfx.QueryRow(t, `
		SELECT COALESCE(MAX(limit_value), 0), COALESCE(MAX(peak_usage), 0),
		       COALESCE(SUM(observed_count), 0), COALESCE(SUM(enforced_count), 0)
		  FROM entitlement_limit_overage
		 WHERE workspace_id = $1 AND gate = 'guest_count'`, workspaceID).
		Scan(&o.limit, &o.peak, &o.observed, &o.enforced)
	return o
}

func wantGuestLimitReached(t *testing.T, resp *testutil.Response) {
	t.Helper()
	var body struct {
		Code string `json:"code"`
	}
	resp.Want(http.StatusForbidden).JSON(&body)
	if body.Code != guestLimitReachedCode {
		t.Fatalf("code = %q, want %q", body.Code, guestLimitReachedCode)
	}
}

func inviteGuestToWorkspace(t *testing.T, workspaceID, projectID, email string) *testutil.Response {
	t.Helper()
	req := newRequest(http.MethodPost, "/api/workspaces/"+workspaceID+"/members",
		CreateMemberRequest{Email: email, Role: "guest", ProjectIDs: []string{projectID}})
	req.Header.Set("X-Workspace-ID", workspaceID)
	return testutil.Call(t, testHandler.CreateInvitation, withURLParam(req, "id", workspaceID))
}

// 2 guests and a pending guest invitation fill a limit of 3: the next guest
// invitation is handled by the gate's action. Member invitations, and the
// member slots of the guests, do not count.
func TestCreateGuestInvitationUnderEachGuestLimitAction(t *testing.T) {
	for _, tc := range []struct {
		action entitlement.Action
		want   int
		record memberLimitOverage
	}{
		{entitlement.ActionOff, http.StatusCreated, memberLimitOverage{}},
		{entitlement.ActionObserve, http.StatusCreated, memberLimitOverage{limit: 3, peak: 4, observed: 1}},
		{entitlement.ActionEnforce, http.StatusForbidden, memberLimitOverage{limit: 3, peak: 4, enforced: 1}},
	} {
		t.Run(string(tc.action), func(t *testing.T) {
			workspaceID, projectID := guestLimitWorkspace(t, 4, 2)
			pendingGuestInvitation(t, workspaceID, projectID, "pending-guest-"+uuid.NewString()+"@multica.ai", "")
			pendingInvitation(t, workspaceID, "pending-member-"+uuid.NewString()+"@multica.ai", "")
			useGuestLimit(t, workspaceID, tc.action, 3)

			resp := inviteGuestToWorkspace(t, workspaceID, projectID, "guest-"+uuid.NewString()+"@multica.ai")
			if tc.want == http.StatusForbidden {
				wantGuestLimitReached(t, resp)
				if n := invitationCount(t, workspaceID); n != 2 {
					t.Fatalf("invitations = %d, want the 2 pending ones only", n)
				}
			} else {
				resp.Want(tc.want)
			}
			if got := guestLimitOverageOf(t, workspaceID); got != tc.record {
				t.Fatalf("overage = %+v, want %+v", got, tc.record)
			}
		})
	}
}

// Each kind takes a slot of its own: a full guest limit admits members, and a
// full member limit admits guests.
func TestMemberAndGuestLimitsCountTheirOwnKind(t *testing.T) {
	workspaceID, projectID := guestLimitWorkspace(t, 1, 1)
	stub := useGuestLimit(t, workspaceID, entitlement.ActionEnforce, 1)
	stub.Set(uuid.MustParse(workspaceID), entitlement.GateMembers, memberLimitDecision(entitlement.ActionEnforce, 2))

	wantGuestLimitReached(t, inviteGuestToWorkspace(t, workspaceID, projectID, "guest-"+uuid.NewString()+"@multica.ai"))
	wantMemberLimitReached(t, inviteToWorkspace(t, workspaceID, "member-"+uuid.NewString()+"@multica.ai"))

	stub.Set(uuid.MustParse(workspaceID), entitlement.GateGuestCount, memberLimitDecision(entitlement.ActionEnforce, 2))
	inviteGuestToWorkspace(t, workspaceID, projectID, "guest-"+uuid.NewString()+"@multica.ai").Want(http.StatusCreated)
}

// Accepting a guest invitation takes the guest slot it holds, and a refusal
// leaves it pending.
func TestAcceptGuestInvitationTakesTheSlotItHolds(t *testing.T) {
	for _, tc := range []struct {
		name   string
		guests int
		want   int
	}{
		{"fits", 2, http.StatusOK},
		{"full", 3, http.StatusForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			workspaceID, projectID := guestLimitWorkspace(t, 0, tc.guests)
			email := "guest-invitee-" + uuid.NewString() + "@multica.ai"
			userID := dbfx.User(t, "Guest limit invitee", email)
			invitationID := pendingGuestInvitation(t, workspaceID, projectID, email, userID)
			pendingGuestInvitation(t, workspaceID, projectID, "other-guest-"+uuid.NewString()+"@multica.ai", "")
			useGuestLimit(t, workspaceID, entitlement.ActionEnforce, 3)

			req := newRequest(http.MethodPost, "/api/invitations/"+invitationID+"/accept", nil)
			req.Header.Set("X-User-ID", userID)
			resp := testutil.Call(t, testHandler.AcceptInvitation, withURLParam(req, "id", invitationID))
			if tc.want == http.StatusOK {
				resp.Want(http.StatusOK)
				return
			}
			wantGuestLimitReached(t, resp)
			if status, _ := invitationStatusOf(t, invitationID); status != "pending" {
				t.Fatalf("invitation status = %q, want pending", status)
			}
			if n := dbfx.Count(t, `SELECT count(*) FROM member WHERE workspace_id = $1 AND user_id = $2`, workspaceID, userID); n != 0 {
				t.Fatalf("refused accept created %d members", n)
			}
		})
	}
}

func setMemberRole(t *testing.T, workspaceID, memberID string, body UpdateMemberRequest) *testutil.Response {
	t.Helper()
	req := newRequest(http.MethodPatch, "/api/workspaces/"+workspaceID+"/members/"+memberID, body)
	req.Header.Set("X-Workspace-ID", workspaceID)
	return testutil.Call(t, testHandler.UpdateMember, withURLParams(req, "id", workspaceID, "memberId", memberID))
}

// Making a member a guest takes a guest slot; making a guest a member gives
// one up and is never refused by the guest limit.
func TestRoleChangesAcrossTheGuestLimit(t *testing.T) {
	workspaceID, projectID := guestLimitWorkspace(t, 0, 2)
	userID := dbfx.User(t, "Guest limit member", "guest-limit-member-"+uuid.NewString()+"@multica.ai")
	memberID := dbfx.Member(t, workspaceID, userID, "member")
	useGuestLimit(t, workspaceID, entitlement.ActionEnforce, 2)

	wantGuestLimitReached(t, setMemberRole(t, workspaceID, memberID, UpdateMemberRequest{Role: "guest", ProjectIDs: []string{projectID}}))
	var role string
	dbfx.QueryRow(t, `SELECT role FROM member WHERE id = $1`, memberID).Scan(&role)
	if role != "member" {
		t.Fatalf("refused demotion left role %q, want member", role)
	}
	if got := guestLimitOverageOf(t, workspaceID); got.enforced != 1 || got.peak != 3 {
		t.Fatalf("overage = %+v, want one enforced attempt at 3", got)
	}

	var guestMemberID string
	dbfx.QueryRow(t, `SELECT id FROM member WHERE workspace_id = $1 AND role = 'guest' LIMIT 1`, workspaceID).Scan(&guestMemberID)
	setMemberRole(t, workspaceID, guestMemberID, UpdateMemberRequest{Role: "member"}).Want(http.StatusOK)

	// One guest slot is free again.
	setMemberRole(t, workspaceID, memberID, UpdateMemberRequest{Role: "guest", ProjectIDs: []string{projectID}}).Want(http.StatusOK)
}

// Under observe a demotion past the limit goes through and is recorded.
func TestMakeGuestPastAnObservedGuestLimit(t *testing.T) {
	workspaceID, projectID := guestLimitWorkspace(t, 0, 1)
	userID := dbfx.User(t, "Guest limit member", "guest-limit-member-"+uuid.NewString()+"@multica.ai")
	memberID := dbfx.Member(t, workspaceID, userID, "member")
	useGuestLimit(t, workspaceID, entitlement.ActionObserve, 1)

	setMemberRole(t, workspaceID, memberID, UpdateMemberRequest{Role: "guest", ProjectIDs: []string{projectID}}).Want(http.StatusOK)
	if got := guestLimitOverageOf(t, workspaceID); got != (memberLimitOverage{limit: 1, peak: 2, observed: 1}) {
		t.Fatalf("overage = %+v, want one observed attempt at 2", got)
	}
}

// A seat bought moments ago raises the limit Cloud sends: the handler re-reads
// the policy before refusing.
func TestGuestLimitRefreshesPolicyBeforeRefusing(t *testing.T) {
	workspaceID, projectID := guestLimitWorkspace(t, 0, 2)
	stub := useGuestLimit(t, workspaceID, entitlement.ActionEnforce, 2)
	stub.SetRefreshed(uuid.MustParse(workspaceID), entitlement.GateGuestCount, memberLimitDecision(entitlement.ActionEnforce, 4))

	inviteGuestToWorkspace(t, workspaceID, projectID, "after-seats-"+uuid.NewString()+"@multica.ai").Want(http.StatusCreated)
	if refreshes := stub.Refreshes(); len(refreshes) != 1 || refreshes[0].Gate != entitlement.GateGuestCount {
		t.Fatalf("refreshes = %+v, want one guest_count refresh", refreshes)
	}
}

func TestGetGuestLimit(t *testing.T) {
	workspaceID, projectID := guestLimitWorkspace(t, 2, 3)
	pendingGuestInvitation(t, workspaceID, projectID, "pending-guest-"+uuid.NewString()+"@multica.ai", "")
	pendingInvitation(t, workspaceID, "pending-member-"+uuid.NewString()+"@multica.ai", "")

	get := func() GuestLimitResponse {
		req := newRequest(http.MethodGet, "/api/workspaces/"+workspaceID+"/guest-limit", nil)
		req.Header.Set("X-Workspace-ID", workspaceID)
		var resp GuestLimitResponse
		testutil.Call(t, testHandler.GetGuestLimit, withURLParam(req, "id", workspaceID)).Want(http.StatusOK).JSON(&resp)
		return resp
	}

	if off := get(); off.Action != "off" || off.Limit != nil || off.Guests != nil {
		t.Fatalf("without a provider = %+v, want off without counts", off)
	}
	useGuestLimit(t, workspaceID, entitlement.ActionObserve, 10)
	got := get()
	if got.Action != "observe" || got.Limit == nil || *got.Limit != 10 ||
		got.Guests == nil || *got.Guests != 3 || got.PendingInvitations == nil || *got.PendingInvitations != 1 {
		t.Fatalf("observed = %+v, want limit 10 with 3 guests and 1 pending guest invitation", got)
	}
}
