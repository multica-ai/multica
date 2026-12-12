package main

import (
	"encoding/base64"
	"fmt"
	"github.com/google/uuid"
	"net/http"
	"strings"
	"testing"
	"time"

	dbfx "github.com/multica-ai/multica/server/internal/testutil"
)

func TestTelegramMenuRoutesRequireHumanAdminAndScopeReadback(t *testing.T) {
	t.Setenv("MULTICA_TELEGRAM_SECRET_KEY", base64.StdEncoding.EncodeToString(make([]byte, 32)))
	f := newRunAuthorityFixture(t)
	id := f.db.Insert(t, "channel_installation", dbfx.Cols{
		"workspace_id": f.db.WorkspaceID, "agent_id": f.agentA, "channel_type": "telegram", "installer_user_id": f.db.UserID,
		"config": fmt.Sprintf(`{"app_id":"%d","bot_token_encrypted":"credential-sentinel"}`, time.Now().UnixNano()),
	})
	path := "/api/workspaces/" + f.db.WorkspaceID + "/telegram/installations/" + id + "/menu"
	memberToken, err := generateTestJWT(f.memberB, "menu-member@example.test", "Menu member")
	if err != nil {
		t.Fatal(err)
	}
	adminToken, err := generateTestJWT(f.adminC, "menu-admin@example.test", "Menu admin")
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{http.MethodGet, http.MethodPatch} {
		f.want(t, "ordinary member", f.call(t, memberToken, method, path, map[string]any{}), http.StatusForbidden)
		f.want(t, "owner's task token", f.call(t, f.byOwner, method, path, map[string]any{}), http.StatusForbidden)
	}
	body := map[string]any{"menu": map[string]any{"audience": map[string]any{"mode": "all_bound"}, "root_text": "Choose", "back_text": "Back", "pages": []any{map[string]any{"command": "tasks", "title": "Tasks", "actions": []any{map[string]string{"id": "status", "label": "Status", "request": "Show my tasks"}}}}}}
	f.want(t, "human admin saves", f.call(t, adminToken, http.MethodPatch, path, body), http.StatusOK)
	rec := f.call(t, testToken, http.MethodGet, path, nil)
	f.want(t, "owner reads", rec, http.StatusOK)
	if !strings.Contains(rec.Body.String(), "Show my tasks") || strings.Contains(rec.Body.String(), "credential-sentinel") {
		t.Fatalf("unsafe or incomplete menu readback: %s", rec.Body)
	}
	f.want(t, "explicit removal", f.call(t, testToken, http.MethodPatch, path, map[string]any{"menu": nil}), http.StatusOK)
	otherWS := f.db.Workspace(t, "Other menu workspace", "menu-other-"+uuid.NewString())
	other := dbfx.New(testPool, otherWS, f.db.UserID)
	otherAgent := other.Agent(t, "Other bot agent", other.Runtime(t, "Other bot runtime"))
	otherID := other.Insert(t, "channel_installation", dbfx.Cols{"workspace_id": otherWS, "agent_id": otherAgent, "channel_type": "telegram", "installer_user_id": f.db.UserID, "config": fmt.Sprintf(`{"app_id":"%d"}`, time.Now().UnixNano())})
	f.want(t, "cross-workspace lookup", f.call(t, testToken, http.MethodGet, strings.Replace(path, id, otherID, 1), nil), http.StatusNotFound)
}
