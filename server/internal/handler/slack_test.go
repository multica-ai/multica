package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/events"
	slackintegration "github.com/multica-ai/multica/server/internal/integrations/slack"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func wireSlackInstallService(t *testing.T) {
	t.Helper()
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	box, err := secretbox.New(make([]byte, secretbox.KeySize))
	if err != nil {
		t.Fatalf("secretbox.New: %v", err)
	}
	service, err := slackintegration.NewInstallService(testHandler.Queries, testPool, box, nil)
	if err != nil {
		t.Fatalf("NewInstallService: %v", err)
	}
	previous := testHandler.SlackInstall
	testHandler.SlackInstall = service
	t.Cleanup(func() { testHandler.SlackInstall = previous })
}

// A successful BYO install must broadcast slack_installation:created so all open
// clients (not just the installer's tab) invalidate the installations query —
// the regression Niko's review caught (RegisterSlackBYO previously only wrote
// the response). Bus.Publish is synchronous, so the subscriber fires inline.
func TestPublishSlackInstallationCreated(t *testing.T) {
	bus := events.New()
	h := &Handler{Bus: bus}

	const (
		wsID   = "11111111-1111-1111-1111-111111111111"
		instID = "22222222-2222-2222-2222-222222222222"
	)

	var got events.Event
	fired := 0
	bus.Subscribe(protocol.EventSlackInstallationCreated, func(e events.Event) {
		got = e
		fired++
	})

	h.publishSlackInstallationCreated(db.ChannelInstallation{
		ID:          parseUUID(instID),
		WorkspaceID: parseUUID(wsID),
	}, "user-1")

	if fired != 1 {
		t.Fatalf("expected slack_installation:created published once, got %d", fired)
	}
	if got.WorkspaceID != wsID || got.ActorType != "user" || got.ActorID != "user-1" {
		t.Errorf("event envelope = %+v", got)
	}
	payload, ok := got.Payload.(map[string]any)
	if !ok || payload["id"] != instID {
		t.Errorf("payload = %v, want installation id %s", got.Payload, instID)
	}
}

func TestRegisterSlackBYO_AuthorizesAgentOwnerAndAdmins(t *testing.T) {
	wireSlackInstallService(t)
	agentID, ownerID, memberID := privateAgentTestFixture(t)
	cases := dingTalkAgentPermissionCases(t, "slack-register", ownerID, memberID)

	register := func(userID string) *httptest.ResponseRecorder {
		req := newRequestAs(userID, http.MethodPost,
			"/api/workspaces/"+testWorkspaceID+"/slack/install/byo?agent_id="+agentID, nil)
		req = withURLParams(req, "id", testWorkspaceID)
		w := httptest.NewRecorder()
		testHandler.RegisterSlackBYO(w, req)
		return w
	}

	for _, permissionMode := range []string{"private", "public_to"} {
		for _, tc := range cases {
			t.Run(permissionMode+"/"+tc.name, func(t *testing.T) {
				targetOwnerID := ownerID
				if tc.ownsAgent && tc.userID != "" {
					targetOwnerID = tc.userID
				}
				setDingTalkAgentPermissionFixture(t, agentID, permissionMode, targetOwnerID)
				want := tc.denyStatus
				if want == 0 {
					// Authorized requests reach body validation; the empty body is
					// deliberate so this test never contacts Slack.
					want = http.StatusBadRequest
				}
				if w := register(tc.userID); w.Code != want {
					t.Fatalf("RegisterSlackBYO: want %d, got %d: %s", want, w.Code, w.Body.String())
				}
			})
		}
	}
}

func TestRevokeSlackInstallation_AuthorizesAgentOwnerAndAdmins(t *testing.T) {
	wireSlackInstallService(t)
	agentID, ownerID, memberID := privateAgentTestFixture(t)
	cases := dingTalkAgentPermissionCases(t, "slack-revoke", ownerID, memberID)

	seedInstallation := func(agentID, appID string) string {
		if _, err := testPool.Exec(context.Background(),
			`DELETE FROM channel_installation WHERE workspace_id = $1 AND agent_id = $2 AND channel_type = 'slack'`,
			testWorkspaceID, agentID); err != nil {
			t.Fatalf("clear prior Slack installation: %v", err)
		}
		return dbfx.Insert(t, "channel_installation", testutil.Cols{
			"workspace_id":      testWorkspaceID,
			"agent_id":          agentID,
			"channel_type":      "slack",
			"config":            []byte(`{"app_id":"` + appID + `","team_id":"T1","bot_user_id":"U1"}`),
			"installer_user_id": testUserID,
			"status":            "active",
		})
	}
	revoke := func(userID, installationID string) int {
		req := newRequestAs(userID, http.MethodDelete,
			"/api/workspaces/"+testWorkspaceID+"/slack/installations/"+installationID, nil)
		req = withURLParams(req, "id", testWorkspaceID, "installationId", installationID)
		w := httptest.NewRecorder()
		testHandler.RevokeSlackInstallation(w, req)
		return w.Code
	}

	for _, permissionMode := range []string{"private", "public_to"} {
		for _, tc := range cases {
			t.Run(permissionMode+"/"+tc.name, func(t *testing.T) {
				targetOwnerID := ownerID
				if tc.ownsAgent && tc.userID != "" {
					targetOwnerID = tc.userID
				}
				setDingTalkAgentPermissionFixture(t, agentID, permissionMode, targetOwnerID)
				installationID := seedInstallation(agentID, "A-REVOKE-PERM")
				want := tc.denyStatus
				if want == 0 {
					want = http.StatusNoContent
				}
				if code := revoke(tc.userID, installationID); code != want {
					t.Fatalf("RevokeSlackInstallation: want %d, got %d", want, code)
				}
			})
		}
	}
}

func TestRevokeSlackInstallation_OrphanCleanableByAdminNotMember(t *testing.T) {
	wireSlackInstallService(t)
	_, _, memberID := privateAgentTestFixture(t)
	adminID := createPermissionTestAdmin(t, "slack-orphan-admin@multica.test")
	nonMemberID := createDingTalkNonMember(t, "slack-orphan-non-member@multica.test")
	const orphanAgentID = "51ac0000-0000-4000-8000-0000000000aa"

	seedOrphan := func(appID string) string {
		if _, err := testPool.Exec(context.Background(),
			`DELETE FROM channel_installation WHERE workspace_id = $1 AND agent_id = $2 AND channel_type = 'slack'`,
			testWorkspaceID, orphanAgentID); err != nil {
			t.Fatalf("clear prior orphan Slack installation: %v", err)
		}
		return dbfx.Insert(t, "channel_installation", testutil.Cols{
			"workspace_id":      testWorkspaceID,
			"agent_id":          orphanAgentID,
			"channel_type":      "slack",
			"config":            []byte(`{"app_id":"` + appID + `","team_id":"T1","bot_user_id":"U1"}`),
			"installer_user_id": testUserID,
			"status":            "active",
		})
	}
	revoke := func(userID, installationID string) int {
		req := newRequestAs(userID, http.MethodDelete,
			"/api/workspaces/"+testWorkspaceID+"/slack/installations/"+installationID, nil)
		req = withURLParams(req, "id", testWorkspaceID, "installationId", installationID)
		w := httptest.NewRecorder()
		testHandler.RevokeSlackInstallation(w, req)
		return w.Code
	}

	for _, tc := range []struct {
		name   string
		userID string
		want   int
	}{
		{name: "workspace owner", userID: testUserID, want: http.StatusNoContent},
		{name: "workspace admin", userID: adminID, want: http.StatusNoContent},
		{name: "workspace member", userID: memberID, want: http.StatusForbidden},
		{name: "non-member", userID: nonMemberID, want: http.StatusNotFound},
		{name: "unauthenticated", want: http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if code := revoke(tc.userID, seedOrphan("slack-orphan-permission-matrix")); code != tc.want {
				t.Fatalf("orphan revoke: want %d, got %d", tc.want, code)
			}
		})
	}
}

func TestSlackBYO_CrossWorkspaceInstallAndRevokeRejectedViaRouter(t *testing.T) {
	wireSlackInstallService(t)
	agentID, ownerID, _ := privateAgentTestFixture(t)
	otherWS := dbfx.Insert(t, "workspace", testutil.Cols{
		"name": "Slack Other Workspace",
		"slug": "slack-other-ws",
	})
	dbfx.Insert(t, "member", testutil.Cols{
		"workspace_id": otherWS,
		"user_id":      ownerID,
		"role":         "owner",
	})

	if _, err := testPool.Exec(context.Background(),
		`DELETE FROM channel_installation WHERE workspace_id = $1 AND agent_id = $2 AND channel_type = 'slack'`,
		testWorkspaceID, agentID); err != nil {
		t.Fatalf("clear prior Slack installation: %v", err)
	}
	instID := dbfx.Insert(t, "channel_installation", testutil.Cols{
		"workspace_id":      testWorkspaceID,
		"agent_id":          agentID,
		"channel_type":      "slack",
		"config":            []byte(`{"app_id":"A-CROSS-WS","team_id":"T1","bot_user_id":"U1"}`),
		"installer_user_id": ownerID,
		"status":            "active",
	})

	router := chi.NewRouter()
	router.Post("/api/workspaces/{id}/slack/install/byo", testHandler.RegisterSlackBYO)
	router.Delete("/api/workspaces/{id}/slack/installations/{installationId}", testHandler.RevokeSlackInstallation)

	installReq := newRequestAs(ownerID, http.MethodPost,
		"/api/workspaces/"+otherWS+"/slack/install/byo?agent_id="+agentID, nil)
	installRec := httptest.NewRecorder()
	router.ServeHTTP(installRec, installReq)
	if installRec.Code != http.StatusNotFound {
		t.Fatalf("cross-workspace install status = %d, want 404: %s", installRec.Code, installRec.Body.String())
	}

	revokeReq := newRequestAs(ownerID, http.MethodDelete,
		"/api/workspaces/"+otherWS+"/slack/installations/"+instID, nil)
	revokeRec := httptest.NewRecorder()
	router.ServeHTTP(revokeRec, revokeReq)
	if revokeRec.Code != http.StatusNotFound {
		t.Fatalf("cross-workspace revoke status = %d, want 404: %s", revokeRec.Code, revokeRec.Body.String())
	}

	var status string
	if err := testPool.QueryRow(context.Background(),
		`SELECT status FROM channel_installation WHERE id = $1`, instID).Scan(&status); err != nil {
		t.Fatalf("read back original installation: %v", err)
	}
	if status != "active" {
		t.Fatalf("original installation status = %q, want active", status)
	}
}

func TestSlackInstallationThreadFollowUps(t *testing.T) {
	for _, tc := range []struct {
		config string
		want   bool
	}{
		{`{}`, false},
		{`{"thread_follow_ups":false}`, false},
		{`{"thread_follow_ups":true,"bot_token_encrypted":"secret","app_token_encrypted":"secret"}`, true},
	} {
		var body RegisterSlackBYORequest
		if err := json.Unmarshal([]byte(tc.config), &body); err != nil || body.ThreadFollowUps != tc.want {
			t.Fatalf("decode: %+v, %v", body, err)
		}
		wire, err := json.Marshal(slackInstallationToResponse(db.ChannelInstallation{Config: []byte(tc.config)}))
		if err != nil || strings.Contains(string(wire), "secret") || !strings.Contains(string(wire), `"thread_follow_ups":`+strconv.FormatBool(tc.want)) {
			t.Fatalf("unexpected public installation: %s, %v", wire, err)
		}
	}
}
