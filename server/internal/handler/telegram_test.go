package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/integrations/telegram"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestListTelegramInstallationsNotConfiguredReturnsEmpty(t *testing.T) {
	h := &Handler{}
	req := httptest.NewRequest(http.MethodGet, "/api/workspaces/x/telegram/installations", nil)
	w := httptest.NewRecorder()

	h.ListTelegramInstallations(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d body=%s", w.Code, w.Body.String())
	}
	var resp struct {
		Installations    []any `json:"installations"`
		Configured       bool  `json:"configured"`
		InstallSupported bool  `json:"install_supported"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Configured || resp.InstallSupported || len(resp.Installations) != 0 {
		t.Fatalf("unexpected unconfigured response: %+v", resp)
	}
}

func TestTelegramMutationHandlersRejectUnconfiguredDeployment(t *testing.T) {
	tests := []struct {
		name   string
		method string
		path   string
		body   string
		run    func(*Handler, http.ResponseWriter, *http.Request)
	}{
		{
			name:   "register",
			method: http.MethodPost,
			path:   "/api/workspaces/x/telegram/install?agent_id=y",
			body:   `{"bot_token":"placeholder"}`,
			run:    (*Handler).RegisterTelegramBot,
		},
		{
			name:   "revoke",
			method: http.MethodDelete,
			path:   "/api/workspaces/x/telegram/installations/y",
			run:    (*Handler).RevokeTelegramInstallation,
		},
		{
			name:   "redeem binding",
			method: http.MethodPost,
			path:   "/api/telegram/binding/redeem",
			body:   `{"token":"placeholder"}`,
			run:    (*Handler).RedeemTelegramBindingToken,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := &Handler{}
			req := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			w := httptest.NewRecorder()

			tt.run(h, w, req)

			if w.Code != http.StatusForbidden {
				t.Fatalf("expected 403, got %d body=%s", w.Code, w.Body.String())
			}
		})
	}
}

func TestTelegramInstallationResponseNeverExposesStoredCredential(t *testing.T) {
	now := time.Date(2026, 8, 14, 1, 0, 0, 0, time.UTC)
	row := db.ChannelInstallation{
		ID:              parseUUID("11111111-1111-1111-1111-111111111111"),
		WorkspaceID:     parseUUID("22222222-2222-2222-2222-222222222222"),
		AgentID:         parseUUID("33333333-3333-3333-3333-333333333333"),
		InstallerUserID: parseUUID("44444444-4444-4444-4444-444444444444"),
		Status:          "active",
		Config: json.RawMessage(
			`{"app_id":"123456789","bot_username":"my_test_bot","bot_token_encrypted":"ciphertext-sentinel"}`,
		),
		InstalledAt: pgtype.Timestamptz{Time: now, Valid: true},
		CreatedAt:   pgtype.Timestamptz{Time: now, Valid: true},
		UpdatedAt:   pgtype.Timestamptz{Time: now, Valid: true},
	}

	got := telegramInstallationToResponse(row)
	if got.BotID != "123456789" || got.BotUsername != "my_test_bot" {
		t.Fatalf("public bot identity = %+v", got)
	}
	payload, err := json.Marshal(got)
	if err != nil {
		t.Fatalf("marshal response: %v", err)
	}
	if strings.Contains(string(payload), "ciphertext-sentinel") ||
		strings.Contains(string(payload), "bot_token") {
		t.Fatalf("management response exposed stored credential: %s", payload)
	}
}

func TestTelegramInstallationResponseCarriesReceiveIssue(t *testing.T) {
	got := telegramInstallationToResponse(db.ChannelInstallation{
		Status: "active",
		Config: json.RawMessage(`{"app_id":"1","bot_token_encrypted":"x","receive_issue":"conflict"}`),
	})
	if got.ReceiveIssue != "conflict" {
		t.Fatalf("receive issue = %q, want conflict", got.ReceiveIssue)
	}
}

// Every member may list the bots. Why one receives nothing names what its
// owner did with the token, so only those who can reconnect it get the reason.
func TestListTelegramInstallationsKeepsTheReasonToManagers(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	box, err := secretbox.New(make([]byte, secretbox.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	service, err := telegram.NewInstallService(testHandler.Queries, testPool, box, nil)
	if err != nil {
		t.Fatal(err)
	}
	previous := testHandler.TelegramInstall
	testHandler.TelegramInstall = service
	t.Cleanup(func() { testHandler.TelegramInstall = previous })

	bot := func(appID, issue string) string {
		config := map[string]string{"app_id": appID, "bot_token_encrypted": "sealed"}
		if issue != "" {
			config["receive_issue"] = issue
		}
		raw, err := json.Marshal(config)
		if err != nil {
			t.Fatal(err)
		}
		return dbfx.Insert(t, "channel_installation", testutil.Cols{
			"workspace_id":      testWorkspaceID,
			"agent_id":          dbfx.Agent(t, "telegram-receive-"+appID, ""),
			"channel_type":      "telegram",
			"config":            string(raw),
			"status":            "active",
			"installer_user_id": testUserID,
		})
	}
	stuck, fine := bot("9100001", telegram.ReceiveIssueConflict), bot("9100002", "")

	for role, want := range map[string]string{
		"owner":  telegram.ReceiveIssueConflict,
		"admin":  telegram.ReceiveIssueConflict,
		"member": telegram.ReceiveIssueUnspecified,
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/workspaces/"+testWorkspaceID+"/telegram/installations", nil)
		req = withURLParam(req, "id", testWorkspaceID)
		req = req.WithContext(middleware.SetMemberContext(req.Context(), testWorkspaceID, db.Member{Role: role}))
		var out struct {
			Installations []TelegramInstallationResponse `json:"installations"`
		}
		testutil.Call(t, testHandler.ListTelegramInstallations, req).Want(http.StatusOK).JSON(&out)
		got := map[string]string{}
		for _, row := range out.Installations {
			got[row.ID] = row.ReceiveIssue
		}
		if got[stuck] != want {
			t.Errorf("%s: the bot that receives nothing says %q, want %q", role, got[stuck], want)
		}
		if issue, listed := got[fine]; !listed || issue != "" {
			t.Errorf("%s: the bot that receives says %q (listed: %v), want nothing", role, issue, listed)
		}
	}
}
