package handler

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func storedLayoutTourSeenAt(t *testing.T, userID string) *time.Time {
	t.Helper()
	var at *time.Time
	if err := testPool.QueryRow(t.Context(),
		`SELECT layout_tour_seen_at FROM "user" WHERE id = $1`, userID,
	).Scan(&at); err != nil {
		t.Fatalf("lookup user: %v", err)
	}
	return at
}

func tourRequestAs(req *http.Request, userID string) *http.Request {
	req.Header.Set("X-User-ID", userID)
	return req
}

func TestMarkLayoutTourSeenKeepsTheFirstTimestamp(t *testing.T) {
	userID := dbfx.User(t, "Tour", "layout-tour-"+uuid.NewString()+"@multica.ai")

	// The key must be present while the tour is due: a missing key tells
	// clients the server cannot track it.
	var me map[string]json.RawMessage
	testutil.Call(t, testHandler.GetMe, tourRequestAs(newRequest("GET", "/api/me", nil), userID)).Want(http.StatusOK).JSON(&me)
	if got, ok := me["layout_tour_seen_at"]; !ok || string(got) != "null" {
		t.Fatalf("layout_tour_seen_at = %q (present %v), want null", got, ok)
	}

	mark := func() UserResponse {
		var user UserResponse
		testutil.Call(t, testHandler.MarkLayoutTourSeen,
			tourRequestAs(newRequest("POST", "/api/me/layout-tour/seen", nil), userID)).Want(http.StatusOK).JSON(&user)
		return user
	}
	if user := mark(); user.LayoutTourSeenAt == nil {
		t.Fatal("response does not carry the marker")
	}
	first := storedLayoutTourSeenAt(t, userID)
	mark()
	if second := storedLayoutTourSeenAt(t, userID); first == nil || second == nil || !second.Equal(*first) {
		t.Fatalf("marker moved from %v to %v", first, second)
	}
}

func TestOnboardingInTheNewLayoutSettlesTheTour(t *testing.T) {
	for _, tc := range []struct {
		name      string
		newLayout bool
		onboarded bool
		path      string
		want      bool
	}{
		{"new account, new layout", true, false, "full", true},
		{"new account skips", true, false, "skip_existing", true},
		{"existing account sets up another workspace", true, true, "full", true},
		{"existing account skips", true, true, "skip_existing", false},
		{"existing account finishes the invited flow", true, true, "invite_accept", true},
		{"existing account, invited flow, classic layout", false, true, "invite_accept", false},
		{"classic layout", false, false, "full", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h, _ := newWorkbenchHandler(t, tc.newLayout)
			userID := dbfx.User(t, "Tour", "layout-tour-"+uuid.NewString()+"@multica.ai")
			if tc.onboarded {
				if _, err := testPool.Exec(t.Context(), `UPDATE "user" SET onboarded_at = now() WHERE id = $1`, userID); err != nil {
					t.Fatal(err)
				}
			}
			testutil.Call(t, h.CompleteOnboarding, tourRequestAs(newRequest("POST", "/api/me/onboarding/complete", map[string]string{
				"completion_path": tc.path, "workspace_id": testWorkspaceID,
			}), userID)).Want(http.StatusOK)
			if got := storedLayoutTourSeenAt(t, userID) != nil; got != tc.want {
				t.Fatalf("tour settled = %v, want %v", got, tc.want)
			}
		})
	}
}

// Joining alone teaches an existing account nothing about the layout. The
// invited flow reports its own completion (path "invite_accept", above).
func TestJoiningAloneSettlesTheTourOnlyForNewAccounts(t *testing.T) {
	joins := map[string]func(t *testing.T, h *Handler, userID, email string){
		"invitation": func(t *testing.T, h *Handler, userID, email string) {
			invitationID := dbfx.Insert(t, "workspace_invitation", testutil.Cols{
				"workspace_id":    testWorkspaceID,
				"inviter_id":      testUserID,
				"invitee_email":   email,
				"invitee_user_id": userID,
				"role":            "member",
				"status":          "pending",
				"expires_at":      testutil.Raw("now() + interval '1 day'"),
			})
			req := tourRequestAs(newRequest("POST", "/api/invitations/"+invitationID+"/accept", nil), userID)
			testutil.Call(t, h.AcceptInvitation, withURLParam(req, "id", invitationID)).Want(http.StatusOK)
		},
		"share link": func(t *testing.T, h *Handler, userID, _ string) {
			clearShareLinksForTestWorkspace(t)
			link := createTestShareLink(t, testWorkspaceID, "member", 5, 0)
			req := tourRequestAs(newRequest("POST", "/api/share-links/join", JoinByShareLinkRequest{Code: link.Code.String}), userID)
			testutil.Call(t, h.JoinByShareLink, req).Want(http.StatusOK)
		},
	}
	for _, tc := range []struct {
		name      string
		newLayout bool
		onboarded bool
		want      bool
	}{
		{"new account", true, false, true},
		{"existing account", true, true, false},
		{"new account, classic layout", false, false, false},
	} {
		for via, join := range joins {
			t.Run(tc.name+" by "+via, func(t *testing.T) {
				h, _ := newWorkbenchHandler(t, tc.newLayout)
				email := "layout-tour-" + uuid.NewString() + "@multica.ai"
				userID := dbfx.User(t, "Tour", email)
				if tc.onboarded {
					if _, err := testPool.Exec(t.Context(), `UPDATE "user" SET onboarded_at = now() WHERE id = $1`, userID); err != nil {
						t.Fatal(err)
					}
				}
				join(t, h, userID, email)
				if got := storedLayoutTourSeenAt(t, userID) != nil; got != tc.want {
					t.Fatalf("tour settled = %v, want %v", got, tc.want)
				}
			})
		}
	}
}
