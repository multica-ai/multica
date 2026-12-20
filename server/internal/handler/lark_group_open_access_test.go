package handler

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/multica-ai/multica/server/internal/integrations/lark"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// TestSetLarkInstallationGroupOpenAccess_Authorization pins who may open a Bot
// to its group chats. The switch widens who can reach the bound agent, so it
// takes the same gate as revoking the Bot: the agent's owner or a workspace
// owner/admin. A plain member who does not own the agent is refused, and a
// refused or foreign call leaves the row untouched.
func TestSetLarkInstallationGroupOpenAccess_Authorization(t *testing.T) {
	box, err := secretbox.New(bytes.Repeat([]byte("k"), 32))
	if err != nil {
		t.Fatalf("secretbox: %v", err)
	}
	svc, err := lark.NewInstallationService(db.New(testPool), box)
	if err != nil {
		t.Fatalf("installation service: %v", err)
	}
	h := *testHandler
	h.LarkInstallations = svc

	agentID := dbfx.Agent(t, "Group open access agent", testRuntimeID)
	instID := dbfx.Insert(t, "channel_installation", testutil.Cols{
		"workspace_id":      testWorkspaceID,
		"agent_id":          agentID,
		"channel_type":      "feishu",
		"config":            "{}",
		"status":            "active",
		"installer_user_id": testUserID,
	})
	plainMember := dbfx.User(t, "Plain member", "group-open-access-member@multica.test")
	dbfx.Member(t, testWorkspaceID, plainMember, "member")

	call := func(userID, installationID string, enabled bool) *httptest.ResponseRecorder {
		req := newRequest(http.MethodPut, "/api/workspaces/"+testWorkspaceID+"/lark/installations/"+installationID+"/group-open-access",
			map[string]any{"enabled": enabled})
		req.Header.Set("X-User-ID", userID)
		req = withURLParams(req, "id", testWorkspaceID, "installationId", installationID)
		w := httptest.NewRecorder()
		h.SetLarkInstallationGroupOpenAccess(w, req)
		return w
	}
	enabled := func() (bool, string) {
		var on bool
		var updatedBy *string
		dbfx.QueryRow(t, `SELECT group_open_access_enabled, group_open_access_updated_by::text
			FROM channel_installation WHERE id = $1`, instID).Scan(&on, &updatedBy)
		if updatedBy == nil {
			return on, ""
		}
		return on, *updatedBy
	}

	if w := call(plainMember, instID, true); w.Code != http.StatusForbidden {
		t.Fatalf("plain member status = %d, want 403 (%s)", w.Code, w.Body.String())
	}
	if on, _ := enabled(); on {
		t.Fatal("a refused call turned group open access on")
	}

	w := call(testUserID, instID, true)
	if w.Code != http.StatusOK {
		t.Fatalf("workspace owner status = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	var resp LarkInstallationResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.GroupOpenAccessEnabled {
		t.Fatalf("response group_open_access_enabled = false, want true: %s", w.Body.String())
	}
	if on, by := enabled(); !on || by != testUserID {
		t.Fatalf("row enabled/updated_by = %v/%q, want true/%q", on, by, testUserID)
	}

	if w := call(testUserID, instID, false); w.Code != http.StatusOK {
		t.Fatalf("turn off status = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	if on, _ := enabled(); on {
		t.Fatal("turning the switch off did not persist")
	}

	if w := call(testUserID, "00000000-0000-0000-0000-000000000000", true); w.Code != http.StatusNotFound {
		t.Fatalf("unknown installation status = %d, want 404 (%s)", w.Code, w.Body.String())
	}
}

// TestSetLarkInstallationGroupOpenAccess_AgentOwner pins the other half of the
// gate: the agent's owner may flip the switch without being a workspace admin.
func TestSetLarkInstallationGroupOpenAccess_AgentOwner(t *testing.T) {
	box, err := secretbox.New(bytes.Repeat([]byte("k"), 32))
	if err != nil {
		t.Fatalf("secretbox: %v", err)
	}
	svc, err := lark.NewInstallationService(db.New(testPool), box)
	if err != nil {
		t.Fatalf("installation service: %v", err)
	}
	h := *testHandler
	h.LarkInstallations = svc

	owner := dbfx.User(t, "Agent owner", "group-open-access-owner@multica.test")
	dbfx.Member(t, testWorkspaceID, owner, "member")
	agentID := dbfx.Agent(t, "Owned agent", testRuntimeID, testutil.Cols{"owner_id": owner})
	instID := dbfx.Insert(t, "channel_installation", testutil.Cols{
		"workspace_id":      testWorkspaceID,
		"agent_id":          agentID,
		"channel_type":      "feishu",
		"config":            "{}",
		"status":            "active",
		"installer_user_id": owner,
	})

	req := newRequest(http.MethodPut, "/api/workspaces/"+testWorkspaceID+"/lark/installations/"+instID+"/group-open-access",
		map[string]any{"enabled": true})
	req.Header.Set("X-User-ID", owner)
	req = withURLParams(req, "id", testWorkspaceID, "installationId", instID)
	w := httptest.NewRecorder()
	h.SetLarkInstallationGroupOpenAccess(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("agent owner status = %d, want 200 (%s)", w.Code, w.Body.String())
	}
	var on bool
	dbfx.QueryRow(t, `SELECT group_open_access_enabled FROM channel_installation WHERE id = $1`, instID).Scan(&on)
	if !on {
		t.Fatal("agent owner could not turn group open access on")
	}
}
