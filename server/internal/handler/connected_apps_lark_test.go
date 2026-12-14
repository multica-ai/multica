package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/multica-ai/multica/server/internal/connectedapps"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
)

type larkFakeUpstream struct {
	mu              sync.Mutex
	regPolls        int
	crossBrandTo    string
	authPolls       int
	issued          int
	refreshed       []string
	proxyCalls      []string
	proxyTokens     []string
	rejectToken     string
	missingScopeHit bool
}

func (f *larkFakeUpstream) BeginAppRegistration(_ context.Context, brand string) (connectedapps.LarkRegistrationBegin, error) {
	return connectedapps.LarkRegistrationBegin{
		DeviceCode:              "reg-dev-1",
		UserCode:                "ABCD-1234",
		VerificationURIComplete: "https://open.feishu.cn/page/cli?user_code=ABCD-1234",
		ExpiresIn:               600,
		Interval:                5,
	}, nil
}

func (f *larkFakeUpstream) PollAppRegistration(_ context.Context, brand, deviceCode string) (connectedapps.LarkRegistrationPoll, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.regPolls++
	if f.crossBrandTo != "" && brand != f.crossBrandTo {
		return connectedapps.LarkRegistrationPoll{
			Error:       "authorization_pending",
			TenantBrand: f.crossBrandTo,
		}, nil
	}
	if f.regPolls == 1 && f.crossBrandTo == "" {
		return connectedapps.LarkRegistrationPoll{Error: "authorization_pending"}, nil
	}
	return connectedapps.LarkRegistrationPoll{
		ClientID:     "cli_lark_test_001",
		ClientSecret: "sec_lark_test_secret",
		OpenID:       "ou_tester_1",
		TenantBrand:  brand,
	}, nil
}

func (f *larkFakeUpstream) BeginDeviceAuth(_ context.Context, brand, appID, appSecret, scope string) (connectedapps.LarkDeviceAuthBegin, error) {
	return connectedapps.LarkDeviceAuthBegin{
		DeviceCode:              "auth-dev-1",
		UserCode:                "WXYZ-9999",
		VerificationURIComplete: "https://accounts.feishu.cn/device?user_code=WXYZ-9999",
		ExpiresIn:               240,
		Interval:                5,
	}, nil
}

func (f *larkFakeUpstream) issueToken(scope string) connectedapps.LarkTokenResponse {
	f.issued++
	n := string(rune('0' + f.issued))
	return connectedapps.LarkTokenResponse{
		AccessToken:      "uat-" + n,
		RefreshToken:     "rt-" + n,
		ExpiresIn:        7200,
		RefreshExpiresIn: 86400 * 30,
		Scope:            scope,
	}
}

func (f *larkFakeUpstream) PollDeviceToken(_ context.Context, brand, appID, appSecret, deviceCode string) (connectedapps.LarkTokenResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.authPolls++
	return f.issueToken("offline_access docx:document im:message calendar:calendar:readonly"), nil
}

func (f *larkFakeUpstream) RefreshUserToken(_ context.Context, brand, appID, appSecret, refreshToken string) (connectedapps.LarkTokenResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refreshed = append(f.refreshed, refreshToken)
	return f.issueToken("offline_access docx:document im:message calendar:calendar:readonly"), nil
}

func (f *larkFakeUpstream) GetUserInfo(_ context.Context, brand, accessToken string) (connectedapps.LarkUserInfo, error) {
	return connectedapps.LarkUserInfo{Name: "Jiayuan", OpenID: "ou_tester_1"}, nil
}

func (f *larkFakeUpstream) ForwardProxy(_ context.Context, method, targetURL string, headers http.Header, body []byte) (connectedapps.LarkProxyResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	auth := headers.Get("Authorization")
	token := strings.TrimPrefix(auth, "Bearer ")
	f.proxyCalls = append(f.proxyCalls, method+" "+targetURL)
	f.proxyTokens = append(f.proxyTokens, token)
	if f.rejectToken != "" && token == f.rejectToken {
		return connectedapps.LarkProxyResponse{
			StatusCode: http.StatusOK,
			Headers:    http.Header{"Content-Type": {"application/json"}},
			Body:       []byte(`{"code":99991677,"msg":"token expired"}`),
		}, nil
	}
	if f.missingScopeHit {
		return connectedapps.LarkProxyResponse{
			StatusCode: http.StatusForbidden,
			Headers:    http.Header{"Content-Type": {"application/json"}},
			Body:       []byte(`{"code":99991679,"msg":"Unauthorized","error":{"permission_violations":[{"type":"action_scope_required","subject":"mail:user_mailbox.message:readonly"}]}}`),
		}, nil
	}
	return connectedapps.LarkProxyResponse{
		StatusCode: http.StatusOK,
		Headers:    http.Header{"Content-Type": {"application/json"}},
		Body:       []byte(`{"code":0,"data":{"items":[{"id":"cal_1"}]}}`),
	}, nil
}

type larkAppsFixture struct {
	*appsFixture
	up *larkFakeUpstream
}

func newLarkAppsFixture(t *testing.T) *larkAppsFixture {
	t.Helper()
	f := newAppsFixture(t)
	box, err := secretbox.New(bytes.Repeat([]byte{9}, secretbox.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	up := &larkFakeUpstream{}
	apps, err := connectedapps.New(connectedapps.Config{
		Queries:       f.h.Queries,
		Composio:      f.h.Composio,
		TokenSecret:   connectedapps.DeriveTokenSecret([]byte("lark-apps-test-secret")),
		PublicBaseURL: remoteTestBase,
		SecretBox:     box,
		DB:            testPool,
		LarkUpstream:  up,
	})
	if err != nil {
		t.Fatal(err)
	}
	apps.SetResumer(f.h)
	apps.SetTeamConnectGate(f.h.TeamAppConnectGate)
	f.h.ConnectedApps = apps
	t.Cleanup(func() {
		ctx := context.Background()
		testPool.Exec(ctx, `DELETE FROM lark_app_connection WHERE owner_id = ANY($1::uuid[])`, []string{testUserID, testWorkspaceID, f.member})
	})
	return &larkAppsFixture{appsFixture: f, up: up}
}

func (f *larkAppsFixture) proxyCall(t *testing.T, runToken, target, method, path string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, connectedapps.LarkProxyPath, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+runToken)
	req.Header.Set(connectedapps.HeaderLarkProxyTarget, target)
	req.Header.Set(connectedapps.HeaderLarkProxyMethod, method)
	req.Header.Set(connectedapps.HeaderLarkProxyPath, path)
	req.Header.Set(connectedapps.HeaderLarkProxyIdentity, "user")
	req.Header.Set(connectedapps.HeaderLarkProxyAuthHeader, "Authorization")
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.h.AppsLarkProxy(w, req)
	return w
}

func TestLarkCLIApp_ConnectMountProxyRefreshAndDisconnect(t *testing.T) {
	f := newLarkAppsFixture(t)

	// 1. Catalog lists Feishu / Lark as curated multica_cli app (after mobbin).
	w := httptest.NewRecorder()
	f.h.ListAppCatalog(w, appsReqAs(t, testUserID, http.MethodGet, "/api/apps/catalog", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("catalog status = %d: %s", w.Code, w.Body.String())
	}
	var catalog struct {
		Apps []AppCatalogEntry `json:"apps"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &catalog); err != nil {
		t.Fatal(err)
	}
	var feishuEntry *AppCatalogEntry
	for i := range catalog.Apps {
		if catalog.Apps[i].Slug == connectedapps.LarkAppSlug {
			feishuEntry = &catalog.Apps[i]
			break
		}
	}
	if feishuEntry == nil || feishuEntry.Provider != connectedapps.CLIProvider || !feishuEntry.Curated {
		t.Fatalf("feishu missing or malformed in catalog: %+v", feishuEntry)
	}

	// 2. Step 2a: PersonalAgent QR registration with cross-brand switch (feishu -> lark).
	f.up.crossBrandTo = connectedapps.LarkBrandLark
	w = httptest.NewRecorder()
	f.h.BeginLarkAppRegister(w, appsReqAs(t, testUserID, http.MethodPost, "/api/apps/lark/register/begin", map[string]any{"brand": "feishu"}))
	if w.Code != http.StatusOK {
		t.Fatalf("register begin = %d: %s", w.Code, w.Body.String())
	}
	var regBegin connectedapps.LarkRegisterBeginResult
	_ = json.Unmarshal(w.Body.Bytes(), &regBegin)
	if regBegin.SessionToken == "" || !strings.Contains(regBegin.VerificationURL, "ABCD-1234") {
		t.Fatalf("unexpected register begin: %+v", regBegin)
	}

	// Negative check: another member cannot poll testUserID's session token.
	w = httptest.NewRecorder()
	f.h.PollLarkAppRegister(w, appsReqAs(t, f.member, http.MethodPost, "/api/apps/lark/register/poll", map[string]any{"session_token": regBegin.SessionToken}))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("cross-user register poll status = %d, want 400", w.Code)
	}

	w = httptest.NewRecorder()
	f.h.PollLarkAppRegister(w, appsReqAs(t, testUserID, http.MethodPost, "/api/apps/lark/register/poll", map[string]any{"session_token": regBegin.SessionToken}))
	if w.Code != http.StatusOK {
		t.Fatalf("register poll = %d: %s", w.Code, w.Body.String())
	}
	var regPoll connectedapps.LarkRegisterPollResult
	_ = json.Unmarshal(w.Body.Bytes(), &regPoll)
	if regPoll.Status != "ready" || regPoll.Brand != connectedapps.LarkBrandLark || regPoll.AppID != "cli_lark_test_001" {
		t.Fatalf("register poll = %+v, want ready/lark/cli_lark_test_001", regPoll)
	}

	// Verify app_secret is sealed at rest (not plaintext).
	var sealedSecret []byte
	if err := testPool.QueryRow(context.Background(), `SELECT app_secret FROM lark_app_connection WHERE owner_id = $1 AND app_slug = 'feishu'`, testUserID).Scan(&sealedSecret); err != nil {
		t.Fatal(err)
	}
	if len(sealedSecret) == 0 || bytes.Contains(sealedSecret, []byte("sec_lark_test_secret")) {
		t.Fatalf("app_secret stored unsealed or empty")
	}

	// 3. Step 2b: Device Flow OAuth authorization.
	w = httptest.NewRecorder()
	f.h.BeginLarkAppAuth(w, appsReqAs(t, testUserID, http.MethodPost, "/api/apps/lark/auth/begin", map[string]any{"domains": []string{"docs", "im", "calendar"}}))
	if w.Code != http.StatusOK {
		t.Fatalf("auth begin = %d: %s", w.Code, w.Body.String())
	}
	var authBegin connectedapps.LarkAuthBeginResult
	_ = json.Unmarshal(w.Body.Bytes(), &authBegin)
	if authBegin.SessionToken == "" || authBegin.AppID != "cli_lark_test_001" {
		t.Fatalf("unexpected auth begin: %+v", authBegin)
	}

	w = httptest.NewRecorder()
	f.h.PollLarkAppAuth(w, appsReqAs(t, testUserID, http.MethodPost, "/api/apps/lark/auth/poll", map[string]any{"session_token": authBegin.SessionToken}))
	if w.Code != http.StatusOK {
		t.Fatalf("auth poll = %d: %s", w.Code, w.Body.String())
	}
	var authPoll struct {
		Status     string                 `json:"status"`
		Connection *AppConnectionResponse `json:"connection"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &authPoll)
	if authPoll.Status != "connected" || authPoll.Connection == nil || authPoll.Connection.Metadata == nil || authPoll.Connection.Metadata.AccountName != "Jiayuan" {
		t.Fatalf("unexpected auth poll: %+v", authPoll)
	}
	connID := authPoll.Connection.ID

	// 4. Reject Phase 1 team-scope attach for feishu; attach personal (read-only) and verify task overlay metadata.
	if w := f.putAgentApps(t, testUserID, []map[string]string{{"toolkit_slug": "feishu", "account_scope": "team", "level": "read"}}); w.Code != http.StatusBadRequest {
		t.Fatalf("put agent apps feishu+team = %d, want 400: %s", w.Code, w.Body.String())
	}
	if w := f.putAgentApps(t, testUserID, []map[string]string{{"toolkit_slug": "feishu", "account_scope": "personal", "level": "read"}}); w.Code != http.StatusOK {
		t.Fatalf("put agent apps = %d: %s", w.Code, w.Body.String())
	}
	agent, err := f.h.Queries.GetAgent(context.Background(), parseUUID(f.agentID))
	if err != nil {
		t.Fatal(err)
	}
	overlay, err := f.h.ConnectedApps.BuildTaskOverlay(context.Background(), parseUUID(testUserID), agent)
	if err != nil {
		t.Fatal(err)
	}
	if len(overlay.ConnectedApps) != 1 || overlay.ConnectedApps[0].Provider != connectedapps.CLIProvider ||
		overlay.ConnectedApps[0].AccountStatus != "connected" || overlay.ConnectedApps[0].CLIAppID != "cli_lark_test_001" ||
		overlay.ConnectedApps[0].CLIBrand != connectedapps.LarkBrandLark {
		t.Fatalf("unexpected overlay connected apps: %+v", overlay.ConnectedApps)
	}

	// Mint task run token for the fixture's running task.
	runToken, err := f.h.ConnectedApps.MintTaskToken(parseUUID(f.taskID))
	if err != nil {
		t.Fatal(err)
	}

	// 5. Proxy: allowed read forwards real UAT and records app_tool_call.
	w = f.proxyCall(t, runToken, "https://open.larksuite.com", http.MethodGet, "/open-apis/calendar/v4/calendars", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"cal_1"`) {
		t.Fatalf("proxy read = %d: %s", w.Code, w.Body.String())
	}
	if len(f.up.proxyTokens) != 1 || f.up.proxyTokens[0] != "uat-1" {
		t.Fatalf("proxy tokens = %v, want [uat-1]", f.up.proxyTokens)
	}

	// 6. Proxy: write/send blocked by agent read-only level and never reaches upstream.
	w = f.proxyCall(t, runToken, "https://open.larksuite.com", http.MethodPost, "/open-apis/im/v1/messages", []byte(`{"receive_id":"oc_1"}`))
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "policy_blocked") {
		t.Fatalf("proxy send under read level = %d: %s", w.Code, w.Body.String())
	}
	if len(f.up.proxyCalls) != 1 {
		t.Fatalf("blocked call reached upstream: %v", f.up.proxyCalls)
	}

	// 7. Proxy: SSRF host and /open-apis/auth/ blocked.
	w = f.proxyCall(t, runToken, "https://evil.example", http.MethodGet, "/open-apis/calendar/v4/calendars", nil)
	if w.Code != http.StatusForbidden {
		t.Fatalf("SSRF target status = %d, want 403", w.Code)
	}
	w = f.proxyCall(t, runToken, "https://open.larksuite.com", http.MethodPost, "/open-apis/auth/v3/tenant_access_token/internal", []byte(`{}`))
	if w.Code != http.StatusForbidden {
		t.Fatalf("auth endpoint status = %d, want 403", w.Code)
	}

	// 8. Proxy: expired UAT (99991677) refreshes once and retries transparently.
	f.up.rejectToken = "uat-1"
	w = f.proxyCall(t, runToken, "https://open.larksuite.com", http.MethodGet, "/open-apis/calendar/v4/calendars", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"cal_1"`) {
		t.Fatalf("proxy refresh retry = %d: %s", w.Code, w.Body.String())
	}
	if len(f.up.refreshed) != 1 || f.up.refreshed[0] != "rt-1" {
		t.Fatalf("refreshed tokens = %v, want [rt-1]", f.up.refreshed)
	}
	f.up.rejectToken = ""

	// 9. Proxy: missing scope error (99991679) surfaces X-Multica-Lark-Missing-Scopes header.
	f.up.missingScopeHit = true
	w = f.proxyCall(t, runToken, "https://open.larksuite.com", http.MethodGet, "/open-apis/mail/v1/user_mailboxes/me/messages", nil)
	if w.Header().Get(connectedapps.HeaderLarkMissingScopes) != "mail:user_mailbox.message:readonly" {
		t.Fatalf("missing scopes header = %q", w.Header().Get(connectedapps.HeaderLarkMissingScopes))
	}
	f.up.missingScopeHit = false

	// 10. Disconnect via shared personal disconnect endpoint wipes all secrets.
	delReq := appsReqAs(t, testUserID, http.MethodDelete, "/api/integrations/composio/connections/"+connID, nil)
	w = httptest.NewRecorder()
	f.h.DeleteComposioConnection(w, withURLParam(delReq, "id", connID))
	if w.Code != http.StatusNoContent {
		t.Fatalf("disconnect status = %d: %s", w.Code, w.Body.String())
	}
	var status string
	var leftSecret, leftAccess, leftRefresh []byte
	if err := testPool.QueryRow(context.Background(),
		`SELECT status, app_secret, access_token, refresh_token FROM lark_app_connection WHERE id = $1`, connID,
	).Scan(&status, &leftSecret, &leftAccess, &leftRefresh); err != nil {
		t.Fatal(err)
	}
	if status != "revoked" || len(leftSecret) != 0 || len(leftAccess) != 0 || len(leftRefresh) != 0 {
		t.Fatalf("revoked row still holds secrets: status=%q secret=%d access=%d refresh=%d", status, len(leftSecret), len(leftAccess), len(leftRefresh))
	}
}
