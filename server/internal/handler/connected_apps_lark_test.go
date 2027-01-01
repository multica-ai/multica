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
	"github.com/multica-ai/multica/server/internal/testutil"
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
	// onDeviceToken runs while PollDeviceToken waits on "upstream", so a test
	// can disconnect or switch the app before the token comes back.
	onDeviceToken func()
	// onForward runs while ForwardProxy waits on "upstream" with token.
	onForward func(token string)
	// rejectAllTokens answers every proxied call with an expired-token error.
	rejectAllTokens bool
	// lastAuthScope records the most recent scope string sent to BeginDeviceAuth.
	lastAuthScope string
	// pollGrantScope overrides the granted scope returned by PollDeviceToken
	// (when empty, returns the fixture default or echoes lastAuthScope if echoRequestedScope is set).
	pollGrantScope     string
	echoRequestedScope bool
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
	f.mu.Lock()
	f.lastAuthScope = scope
	f.mu.Unlock()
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
	hook := f.onDeviceToken
	f.mu.Unlock()
	if hook != nil {
		hook()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.authPolls++
	scope := "offline_access docx:document im:message calendar:calendar:readonly"
	if f.pollGrantScope != "" {
		scope = f.pollGrantScope
	} else if f.echoRequestedScope && f.lastAuthScope != "" {
		scope = f.lastAuthScope
	}
	return f.issueToken(scope), nil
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
	token := strings.TrimPrefix(headers.Get("Authorization"), "Bearer ")
	f.mu.Lock()
	hook := f.onForward
	f.mu.Unlock()
	if hook != nil {
		hook(token)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.proxyCalls = append(f.proxyCalls, method+" "+targetURL)
	f.proxyTokens = append(f.proxyTokens, token)
	if f.rejectAllTokens || (f.rejectToken != "" && token == f.rejectToken) {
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
	return withLarkApps(t, newAppsFixture(t))
}

func withLarkApps(t *testing.T, f *appsFixture) *larkAppsFixture {
	t.Helper()
	box, err := secretbox.New(bytes.Repeat([]byte{9}, secretbox.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	up := &larkFakeUpstream{}
	apps, err := connectedapps.New(connectedapps.Config{
		Queries:       f.h.Queries,
		TxStarter:     testPool,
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
	return f.proxyCallWithAuthHeader(t, runToken, target, method, path, "Authorization", body)
}

func (f *larkAppsFixture) proxyCallWithAuthHeader(t *testing.T, runToken, target, method, path, authHeader string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, connectedapps.LarkProxyPath, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+runToken)
	req.Header.Set(connectedapps.HeaderLarkProxyTarget, target)
	req.Header.Set(connectedapps.HeaderLarkProxyMethod, method)
	req.Header.Set(connectedapps.HeaderLarkProxyPath, path)
	req.Header.Set(connectedapps.HeaderLarkProxyIdentity, "user")
	req.Header.Set(connectedapps.HeaderLarkProxyAuthHeader, authHeader)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	f.h.AppsLarkProxy(w, req)
	return w
}

// saveManualApp stores self-built app credentials for testUserID (Step 1).
func (f *larkAppsFixture) saveManualApp(t *testing.T, appID string) {
	t.Helper()
	w := httptest.NewRecorder()
	f.h.SaveLarkManualApp(w, appsReqAs(t, testUserID, http.MethodPost, "/api/apps/lark/manual-app",
		map[string]any{"brand": "feishu", "app_id": appID, "app_secret": "sec-" + appID}))
	if w.Code != http.StatusOK {
		t.Fatalf("save manual app %s = %d: %s", appID, w.Code, w.Body.String())
	}
}

// beginAuth starts Device Flow for testUserID and returns its session token.
func (f *larkAppsFixture) beginAuth(t *testing.T) string {
	t.Helper()
	w := httptest.NewRecorder()
	f.h.BeginLarkAppAuth(w, appsReqAs(t, testUserID, http.MethodPost, "/api/apps/lark/auth/begin", map[string]any{"domains": []string{"docs", "im"}}))
	if w.Code != http.StatusOK {
		t.Fatalf("auth begin = %d: %s", w.Code, w.Body.String())
	}
	var res connectedapps.LarkAuthBeginResult
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || res.SessionToken == "" {
		t.Fatalf("auth begin body = %s (%v)", w.Body.String(), err)
	}
	return res.SessionToken
}

// pollAuth polls Device Flow once and returns the reported status.
func (f *larkAppsFixture) pollAuth(t *testing.T, sessionToken string) string {
	t.Helper()
	w := httptest.NewRecorder()
	f.h.PollLarkAppAuth(w, appsReqAs(t, testUserID, http.MethodPost, "/api/apps/lark/auth/poll", map[string]any{"session_token": sessionToken}))
	if w.Code != http.StatusOK {
		t.Fatalf("auth poll = %d: %s", w.Code, w.Body.String())
	}
	var res struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil {
		t.Fatalf("auth poll body = %s: %v", w.Body.String(), err)
	}
	return res.Status
}

type larkConnectionRow struct {
	id, status, appID string
	appSecret, access []byte
}

// connection loads testUserID's Feishu / Lark connection straight from the DB.
func (f *larkAppsFixture) connection(t *testing.T) larkConnectionRow {
	t.Helper()
	var row larkConnectionRow
	if err := testPool.QueryRow(context.Background(),
		`SELECT id::text, status, app_id, app_secret, access_token FROM lark_app_connection
		 WHERE scope = 'personal' AND owner_id = $1 AND workspace_id = $2 AND app_slug = 'feishu'`,
		testUserID, testWorkspaceID,
	).Scan(&row.id, &row.status, &row.appID, &row.appSecret, &row.access); err != nil {
		t.Fatalf("load lark connection: %v", err)
	}
	return row
}

func (f *larkAppsFixture) disconnect(t *testing.T, connID string) {
	t.Helper()
	req := appsReqAs(t, testUserID, http.MethodDelete, "/api/integrations/composio/connections/"+connID, nil)
	w := httptest.NewRecorder()
	f.h.DeleteComposioConnection(w, withURLParam(req, "id", connID))
	if w.Code != http.StatusNoContent {
		t.Fatalf("disconnect status = %d: %s", w.Code, w.Body.String())
	}
}

func (f *larkAppsFixture) activeConnectionCount(t *testing.T) int {
	t.Helper()
	var n int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM lark_app_connection WHERE owner_id = $1 AND workspace_id = $2 AND status = 'active'`,
		testUserID, testWorkspaceID,
	).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// lastCallOutcome returns the outcome and error of the fixture task's most
// recent app_tool_call row.
func (f *larkAppsFixture) lastCallOutcome(t *testing.T) (string, string) {
	t.Helper()
	var outcome, callErr string
	if err := testPool.QueryRow(context.Background(),
		`SELECT outcome, COALESCE(error, '') FROM app_tool_call WHERE task_id = $1 ORDER BY created_at DESC, id DESC LIMIT 1`,
		f.taskID,
	).Scan(&outcome, &callErr); err != nil {
		t.Fatalf("load last app_tool_call: %v", err)
	}
	return outcome, callErr
}

// MUL-11143: an authorization begun before a disconnect reports expired and
// leaves the account revoked, including when the disconnect lands while the
// token poll waits on Feishu / Lark.
func TestLarkCLIApp_AuthorizationBegunBeforeDisconnectExpires(t *testing.T) {
	f := newLarkAppsFixture(t)
	f.saveManualApp(t, "cli_revoke_a")
	session := f.beginAuth(t)
	connID := f.connection(t).id

	f.up.onDeviceToken = func() { f.disconnect(t, connID) }
	if got := f.pollAuth(t, session); got != "expired" {
		t.Fatalf("poll during a disconnect = %q, want expired", got)
	}
	f.up.onDeviceToken = nil
	row := f.connection(t)
	if row.status != "revoked" || len(row.access) != 0 || len(row.appSecret) != 0 {
		t.Fatalf("after disconnect: status=%q access=%d secret=%d, want revoked without secrets", row.status, len(row.access), len(row.appSecret))
	}
	if n := f.activeConnectionCount(t); n != 0 {
		t.Fatalf("active connections after disconnect = %d, want 0", n)
	}

	// Polled again after the disconnect, the session reads as expired (not as
	// "configure an app first") and never reaches upstream.
	polls := f.up.authPolls
	if got := f.pollAuth(t, session); got != "expired" {
		t.Fatalf("session polled after disconnect = %q, want expired", got)
	}
	if f.up.authPolls != polls {
		t.Fatalf("session polled after disconnect reached upstream (%d -> %d)", polls, f.up.authPolls)
	}

	// Reconnecting the same app starts over: the session from before the
	// disconnect stays dead, and is never polled upstream again.
	f.saveManualApp(t, "cli_revoke_a")
	if got := f.pollAuth(t, session); got != "expired" {
		t.Fatalf("pre-disconnect session after reconnect = %q, want expired", got)
	}
	if f.up.authPolls != polls {
		t.Fatalf("pre-disconnect session polled upstream (%d -> %d)", polls, f.up.authPolls)
	}
	if row := f.connection(t); row.status != "pending_auth" || len(row.access) != 0 {
		t.Fatalf("pre-disconnect session changed the row: status=%q access=%d", row.status, len(row.access))
	}

	// A fresh authorization still connects.
	if got := f.pollAuth(t, f.beginAuth(t)); got != "connected" {
		t.Fatalf("fresh authorization = %q, want connected", got)
	}
	if row := f.connection(t); row.status != "active" || row.id != connID {
		t.Fatalf("fresh authorization row = %+v, want active %s", row, connID)
	}
}

// MUL-11143: when Feishu / Lark rejects a request's token even after a
// refresh, only that authorization is expired. An account the user
// disconnected and reconnected while the request was in flight keeps its new
// tokens and stays active.
func TestLarkCLIApp_RejectedTokenKeepsReconnectedAccount(t *testing.T) {
	f := newLarkAppsFixture(t)
	f.saveManualApp(t, "cli_reject_a")
	if got := f.pollAuth(t, f.beginAuth(t)); got != "connected" {
		t.Fatalf("connect = %q, want connected", got)
	}
	connID := f.connection(t).id
	if w := f.putAgentApps(t, testUserID, []map[string]string{{"toolkit_slug": "feishu", "account_scope": "personal", "level": "read"}}); w.Code != http.StatusOK {
		t.Fatalf("put agent apps = %d: %s", w.Code, w.Body.String())
	}
	runToken, err := f.h.ConnectedApps.MintTaskToken(parseUUID(f.taskID))
	if err != nil {
		t.Fatal(err)
	}
	const open = "https://open.feishu.cn"
	const read = "/open-apis/calendar/v4/calendars"

	// The retry after the refresh (token uat-2) waits on upstream while the
	// user disconnects and reconnects (token uat-3); upstream then rejects
	// uat-2.
	f.up.rejectAllTokens = true
	f.up.onForward = func(token string) {
		if token != "uat-2" {
			return
		}
		f.up.onForward = nil
		f.disconnect(t, connID)
		f.saveManualApp(t, "cli_reject_a")
		if got := f.pollAuth(t, f.beginAuth(t)); got != "connected" {
			t.Fatalf("reconnect = %q, want connected", got)
		}
	}
	w := f.proxyCall(t, runToken, open, http.MethodGet, read, nil)
	if strings.Contains(w.Body.String(), "sign_in_expired") {
		t.Fatalf("reconnected account reported as signed out: %d %s", w.Code, w.Body.String())
	}
	row := f.connection(t)
	if row.status != "active" || len(row.access) == 0 {
		t.Fatalf("reconnected account: status=%q access=%d, want active with tokens", row.status, len(row.access))
	}
	if outcome, callErr := f.lastCallOutcome(t); outcome != "error" || !strings.Contains(callErr, "access token") {
		t.Fatalf("rejected call recorded as (%q, %q), want an access-token error", outcome, callErr)
	}

	// The reconnected token is the one used next; rejected as well, it does
	// expire the account.
	w = f.proxyCall(t, runToken, open, http.MethodGet, read, nil)
	if w.Code != http.StatusUnauthorized || !strings.Contains(w.Body.String(), "sign_in_expired") {
		t.Fatalf("rejected current token = %d: %s", w.Code, w.Body.String())
	}
	if row := f.connection(t); row.status != "expired" || len(row.access) != 0 {
		t.Fatalf("rejected current token left status=%q access=%d, want expired without tokens", row.status, len(row.access))
	}
	f.up.rejectAllTokens = false
	if got := f.up.proxyTokens; len(got) != 4 || got[0] != "uat-1" || got[1] != "uat-2" || got[2] != "uat-3" {
		t.Fatalf("proxied tokens = %v, want uat-1, uat-2, then uat-3 and its refresh", got)
	}
}

// MUL-11143: a proxied call keeps to the authorization it started with. When
// the account is authorized again, or disconnected and reconnected, while the
// call waits on Feishu / Lark and the old token is then rejected, the call is
// not retried with the new tokens; it fails with authorization_changed and the
// new authorization stays active.
func TestLarkCLIApp_ProxyCallKeepsItsAuthorization(t *testing.T) {
	f := newLarkAppsFixture(t)
	f.saveManualApp(t, "cli_grant_a")
	if got := f.pollAuth(t, f.beginAuth(t)); got != "connected" {
		t.Fatalf("connect = %q, want connected", got)
	}
	connID := f.connection(t).id
	if w := f.putAgentApps(t, testUserID, []map[string]string{{"toolkit_slug": "feishu", "account_scope": "personal", "level": "write"}}); w.Code != http.StatusOK {
		t.Fatalf("put agent apps = %d: %s", w.Code, w.Body.String())
	}
	runToken, err := f.h.ConnectedApps.MintTaskToken(parseUUID(f.taskID))
	if err != nil {
		t.Fatal(err)
	}
	const open = "https://open.feishu.cn"
	const write = "/open-apis/docx/v1/documents"

	for _, tc := range []struct {
		name   string
		change func()
	}{
		{"authorized again", func() {}},
		{"disconnected and reconnected", func() {
			f.disconnect(t, connID)
			f.saveManualApp(t, "cli_grant_a")
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := len(f.up.proxyCalls)
			f.up.onForward = func(token string) {
				f.up.onForward = nil
				f.up.rejectToken = token
				tc.change()
				if got := f.pollAuth(t, f.beginAuth(t)); got != "connected" {
					t.Fatalf("new authorization = %q, want connected", got)
				}
			}
			w := f.proxyCall(t, runToken, open, http.MethodPost, write, []byte(`{"title":"t"}`))
			f.up.rejectToken = ""
			if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "authorization_changed") {
				t.Fatalf("call across a new authorization = %d: %s", w.Code, w.Body.String())
			}
			if got := len(f.up.proxyCalls) - calls; got != 1 {
				t.Fatalf("upstream calls = %d, want 1 (no retry on the new authorization)", got)
			}
			if row := f.connection(t); row.status != "active" || len(row.access) == 0 {
				t.Fatalf("new authorization: status=%q access=%d, want active with tokens", row.status, len(row.access))
			}
			if outcome, callErr := f.lastCallOutcome(t); outcome != "error" || !strings.Contains(callErr, "authorization changed") {
				t.Fatalf("call recorded as (%q, %q), want an authorization-changed error", outcome, callErr)
			}
			// The next call runs on the new authorization.
			if w := f.proxyCall(t, runToken, open, http.MethodPost, write, []byte(`{"title":"t"}`)); w.Code != http.StatusOK {
				t.Fatalf("call on the new authorization = %d: %s", w.Code, w.Body.String())
			}
		})
	}
}

// MUL-11143: switching the account to another app invalidates authorizations
// started against the old one, including an A -> B -> A switch made while a
// poll was waiting on Feishu / Lark.
func TestLarkCLIApp_AuthorizationForReplacedAppIsDropped(t *testing.T) {
	f := newLarkAppsFixture(t)
	f.saveManualApp(t, "cli_switch_a")
	session := f.beginAuth(t)

	f.up.onDeviceToken = func() {
		f.saveManualApp(t, "cli_switch_b")
		f.saveManualApp(t, "cli_switch_a")
	}
	if got := f.pollAuth(t, session); got != "expired" {
		t.Fatalf("poll during an app switch = %q, want expired", got)
	}
	f.up.onDeviceToken = nil
	if row := f.connection(t); row.status != "pending_auth" || row.appID != "cli_switch_a" || len(row.access) != 0 {
		t.Fatalf("authorization for a replaced app landed: status=%q app=%q access=%d", row.status, row.appID, len(row.access))
	}

	// A session begun before a switch is refused without polling upstream.
	session = f.beginAuth(t)
	f.saveManualApp(t, "cli_switch_b")
	polls := f.up.authPolls
	if got := f.pollAuth(t, session); got != "expired" {
		t.Fatalf("session for the old app = %q, want expired", got)
	}
	if f.up.authPolls != polls {
		t.Fatalf("session for the old app polled upstream (%d -> %d)", polls, f.up.authPolls)
	}
	if row := f.connection(t); row.status != "pending_auth" || row.appID != "cli_switch_b" || len(row.access) != 0 {
		t.Fatalf("old-app session changed the row: status=%q app=%q access=%d", row.status, row.appID, len(row.access))
	}
	if got := f.pollAuth(t, f.beginAuth(t)); got != "connected" {
		t.Fatalf("authorization for the current app = %q, want connected", got)
	}
}

// MUL-11143: account rules hold per action class on the proxy. With writes
// allowed and sends, deletes, and sharing blocked, only the write reaches
// Feishu / Lark. MCP calls, whose real action the proxy cannot see, are
// refused even when every class is allowed.
func TestLarkCLIApp_ProxyEnforcesEachActionClass(t *testing.T) {
	f := newLarkAppsFixture(t)
	f.saveManualApp(t, "cli_rules_a")
	if got := f.pollAuth(t, f.beginAuth(t)); got != "connected" {
		t.Fatalf("connect = %q, want connected", got)
	}
	if w := f.putAgentApps(t, testUserID, []map[string]string{{"toolkit_slug": "feishu", "account_scope": "personal", "level": "write"}}); w.Code != http.StatusOK {
		t.Fatalf("put agent apps = %d: %s", w.Code, w.Body.String())
	}
	setRules := func(policy string) {
		t.Helper()
		rules := []map[string]string{}
		for _, class := range []string{connectedapps.ClassSend, connectedapps.ClassDelete, connectedapps.ClassShare} {
			rules = append(rules, map[string]string{"action_class": class, "policy": policy})
		}
		w := httptest.NewRecorder()
		f.h.UpdateAppRules(w, appsReqAs(t, testUserID, http.MethodPut, "/api/apps/rules?toolkit_slug=feishu&scope=personal", map[string]any{"rules": rules}))
		if w.Code != http.StatusOK {
			t.Fatalf("save rules: %d %s", w.Code, w.Body.String())
		}
	}
	setRules(connectedapps.PolicyBlock)
	runToken, err := f.h.ConnectedApps.MintTaskToken(parseUUID(f.taskID))
	if err != nil {
		t.Fatal(err)
	}
	const open = "https://open.feishu.cn"

	if w := f.proxyCall(t, runToken, open, http.MethodPost, "/open-apis/docx/v1/documents", []byte(`{"title":"t"}`)); w.Code != http.StatusOK {
		t.Fatalf("allowed write = %d: %s", w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		class, method, path string
	}{
		{connectedapps.ClassSend, http.MethodPost, "/open-apis/im/v1/messages?receive_id_type=chat_id"},
		{connectedapps.ClassDelete, http.MethodDelete, "/open-apis/drive/v1/files/f1?type=docx"},
		{connectedapps.ClassShare, http.MethodPost, "/open-apis/drive/v1/permissions/doc1/members?type=docx"},
	} {
		w := f.proxyCall(t, runToken, open, tc.method, tc.path, []byte(`{}`))
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "policy_blocked") || !strings.Contains(w.Body.String(), tc.class+" calls") {
			t.Fatalf("blocked %s call = %d: %s", tc.class, w.Code, w.Body.String())
		}
	}

	mcpBody := []byte(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"send-message","arguments":{}}}`)
	assertMCPRefused := func() {
		t.Helper()
		for _, tc := range []struct{ target, path, header string }{
			{"https://mcp.feishu.cn", "/mcp", "X-Lark-MCP-UAT"},
			{"https://mcp.feishu.cn", "/mcp", "Authorization"},
			{open, "/mcp", "Authorization"},
			{open, "/open-apis/im/v1/messages", "X-Lark-MCP-UAT"},
		} {
			w := f.proxyCallWithAuthHeader(t, runToken, tc.target, http.MethodPost, tc.path, tc.header, mcpBody)
			if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "mcp_not_supported") {
				t.Fatalf("MCP call %+v = %d: %s", tc, w.Code, w.Body.String())
			}
		}
	}
	assertMCPRefused()
	setRules(connectedapps.PolicyAllow)
	assertMCPRefused()

	if len(f.up.proxyCalls) != 1 || f.up.proxyCalls[0] != "POST "+open+"/open-apis/docx/v1/documents" {
		t.Fatalf("upstream calls = %v, want only the allowed write", f.up.proxyCalls)
	}
}

// Removing the Composio key must leave stored accounts and bindings inert,
// even for runs and approval requests that predate the configuration change.
func TestLarkCLIApp_ComposioRemoved(t *testing.T) {
	f := newAppsFixture(t)
	f.teamAccount(t, "slack")
	before, _ := f.overview(t, testUserID)
	if len(before.Personal) != 1 || len(before.Team) != 1 {
		t.Fatal("expected a personal and a team account")
	}
	gmail := map[string]string{"toolkit_slug": "gmail", "account_scope": "personal", "level": "write"}
	if w := f.putAgentApps(t, testUserID, []map[string]string{gmail}); w.Code != http.StatusOK {
		t.Fatalf("attach gmail: %s", w.Body.String())
	}
	pending := f.legacyRequest(t, "personal", "gmail", "GMAIL_SEND_EMAIL", "send", nil, "send email")
	f.h.Composio = nil
	withLarkApps(t, f)

	overview, _ := f.overview(t, testUserID)
	if len(overview.Personal) != 0 || len(overview.Team) != 0 {
		t.Error("Composio accounts still visible without a provider")
	}
	// The client saves the entire app list. It must be able to keep an
	// unchanged binding when adding a working app.
	if len(overview.AgentApps) != 1 || overview.AgentApps[0].ToolkitSlug != "gmail" {
		t.Fatalf("missing saved binding: %+v", overview.AgentApps)
	}
	feishu := map[string]string{"toolkit_slug": "feishu", "account_scope": "personal", "level": "read"}
	if w := f.putAgentApps(t, testUserID, []map[string]string{gmail, feishu}); w.Code != http.StatusOK {
		t.Fatalf("attach Feishu alongside gmail: %s", w.Body.String())
	}
	h := f.h
	agent, err := h.Queries.GetAgent(t.Context(), parseUUID(f.agentID))
	if err != nil {
		t.Fatal(err)
	}
	overlay, err := h.ConnectedApps.BuildTaskOverlay(t.Context(), parseUUID(testUserID), agent)
	if err != nil || len(overlay.ConnectedApps) != 1 || overlay.ConnectedApps[0].ToolkitSlug != "feishu" {
		t.Errorf("overlay = %+v, err = %v, want only Feishu", overlay.ConnectedApps, err)
	}
	token, err := h.ConnectedApps.MintTaskToken(parseUUID(f.taskID))
	if err != nil {
		t.Fatal(err)
	}
	if _, text, failed := f.gateway(t, token, "apps_list", nil); failed || strings.Contains(text, "gmail") || !strings.Contains(text, "feishu") {
		t.Errorf("apps_list = %s", text)
	}
	for _, slug := range []string{"gmail", "notion", "unknown", "mobbin"} {
		_, text, failed := f.gateway(t, token, "apps_request_connection", map[string]any{"app": slug})
		if !failed || !strings.Contains(text, "not configured") {
			t.Errorf("apps_request_connection(%q) = %s", slug, text)
		}
	}
	if _, text, failed := f.gateway(t, token, "apps_run_tool", map[string]any{"tool": "GMAIL_FETCH_EMAILS"}); !failed {
		t.Errorf("apps_run_tool unexpectedly available: %s", text)
	}

	body := map[string]string{"toolkit_slug": "gmail"}
	for _, connect := range []http.HandlerFunc{h.ConnectPersonalApp, h.ConnectTeamApp, h.RequestTeamApp} {
		testutil.Call(t, connect, appsReqAs(t, testUserID, http.MethodPost, "/", body)).Want(http.StatusForbidden)
	}
	testutil.Call(t, h.ListAppTools, appsReqAs(t, testUserID, http.MethodGet, "/api/apps/tools?toolkit_slug=gmail", nil)).Want(http.StatusForbidden)
	testutil.Call(t, h.ListComposioConnections, appsReqAs(t, testUserID, http.MethodGet, "/api/integrations/composio/connections", nil)).Want(http.StatusForbidden)
	rules := map[string]any{"rules": []map[string]string{{"action_class": "send", "policy": "allow"}}}
	override := map[string]string{"toolkit_slug": "gmail", "tool_slug": "GMAIL_FETCH_EMAILS", "action_class": "send"}
	testutil.Call(t, h.UpdateAppRules, appsReqAs(t, testUserID, http.MethodPut, "/api/apps/rules?toolkit_slug=gmail&scope=personal", rules)).Want(http.StatusForbidden)
	testutil.Call(t, h.UpdateAppToolClass, appsReqAs(t, testUserID, http.MethodPut, "/api/apps/tools/class", override)).Want(http.StatusForbidden)
	if w := f.putAgentApps(t, testUserID, []map[string]string{{"toolkit_slug": "notion", "account_scope": "personal", "level": "read"}}); w.Code != http.StatusForbidden {
		t.Errorf("attach notion = %d, want 403", w.Code)
	}
	callByID := func(fn http.HandlerFunc, method, id string) *testutil.Response {
		return testutil.Call(t, fn, withURLParam(appsReqAs(t, testUserID, method, "/", nil), "id", id))
	}
	callByID(h.GetComposioConnectionImpact, http.MethodGet, before.Personal[0].ID).Want(http.StatusNotFound)
	callByID(h.DeleteComposioConnection, http.MethodDelete, before.Personal[0].ID).Want(http.StatusNotFound)
	callByID(h.DisconnectTeamApp, http.MethodDelete, before.Team[0].ID).Want(http.StatusForbidden)
	callByID(h.ApproveAppRequest, http.MethodPost, pending.ID).Want(http.StatusForbidden)
	if reqs := f.listRequests(t, testUserID); len(reqs) != 1 || reqs[0].ID != pending.ID || reqs[0].Status != "pending" {
		t.Fatalf("expected only the original pending request, got %+v", reqs)
	}
}

func TestLarkCLIApp_ConnectMountProxyRefreshAndDisconnect(t *testing.T) {
	t.Run("with Composio", func(t *testing.T) {
		testLarkAppLifecycle(t, newLarkAppsFixture(t))
	})
	t.Run("without Composio", func(t *testing.T) {
		f := newAppsFixture(t)
		f.h.Composio = nil
		testLarkAppLifecycle(t, withLarkApps(t, f))
	})
}

func testLarkAppLifecycle(t *testing.T, f *larkAppsFixture) {
	t.Helper()
	// 1. Catalog lists Feishu / Lark as a curated multica_cli app.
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

	if f.h.Composio == nil && len(catalog.Apps) != 1 {
		t.Fatalf("standalone catalog = %+v, want only Feishu / Lark", catalog.Apps)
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

	// A settings reload must show the persisted account, even without Composio.
	if f.h.Composio == nil {
		overview, _ := f.overview(t, testUserID)
		if len(overview.Personal) != 1 || overview.Personal[0].ID != connID || overview.Personal[0].Status != "active" {
			t.Fatalf("standalone personal accounts = %+v, want active Feishu / Lark", overview.Personal)
		}
	}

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

	// 10. The shared personal disconnect flow shows affected agents and wipes all secrets.
	impact := appsReqAs(t, testUserID, http.MethodGet, "/api/integrations/composio/connections/"+connID+"/impact", nil)
	w = httptest.NewRecorder()
	f.h.GetComposioConnectionImpact(w, withURLParam(impact, "id", connID))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), f.agentID) {
		t.Fatalf("disconnect impact = %d: %s", w.Code, w.Body.String())
	}
	other := appsReqAs(t, f.member, http.MethodDelete, "/api/integrations/composio/connections/"+connID, nil)
	testutil.Call(t, f.h.DeleteComposioConnection, withURLParam(other, "id", connID)).Want(http.StatusNotFound)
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

// MUL-11262: existing connections granted legacy coarse scopes (including the
// old 2-scope mail preset) retain their domains in ListLarkAppDomains and pick
// up newly added field-level mail & fine-grained domain scopes when
// re-authorizing via "Manage domains", while replace_scopes=true drops legacy
// coarse scopes cleanly.
func TestLarkCLIApp_LegacyUpgradeReauthAndMailPolicy(t *testing.T) {
	f := newLarkAppsFixture(t)
	f.saveManualApp(t, "cli_legacy_upgrade")

	// 1. Activate connection with pre-MUL-11262 legacy coarse scopes + old 2-scope mail.
	f.up.pollGrantScope = strings.Join([]string{
		"offline_access",
		"docx:document",
		"drive:drive",
		"calendar:calendar",
		"im:message",
		"im:chat:readonly",
		"bitable:app",
		"sheets:spreadsheet",
		"task:task:read",
		"wiki:wiki",
		"contact:user.base:readonly",
		"mail:user_mailbox.message:readonly",
		"mail:user_mailbox.message:send",
	}, " ")
	if got := f.pollAuth(t, f.beginAuth(t)); got != "connected" {
		t.Fatalf("initial legacy connect = %q, want connected", got)
	}
	f.up.pollGrantScope = ""
	f.up.echoRequestedScope = true

	// 2. ListLarkAppDomains still recognizes all 10 previously granted domains.
	w := httptest.NewRecorder()
	f.h.ListLarkAppDomains(w, appsReqAs(t, testUserID, http.MethodGet, "/api/apps/lark/domains", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("list domains = %d: %s", w.Code, w.Body.String())
	}
	var domResp struct {
		ExistingApp struct {
			GrantedDomains []string `json:"granted_domains"`
			GrantedScopes  []string `json:"granted_scopes"`
		} `json:"existing_app"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &domResp); err != nil {
		t.Fatal(err)
	}
	if len(domResp.ExistingApp.GrantedDomains) != 10 {
		t.Fatalf("legacy granted_domains = %v (%d), want 10", domResp.ExistingApp.GrantedDomains, len(domResp.ExistingApp.GrantedDomains))
	}

	// 3. Re-auth via "Manage domains" (replace_scopes=false) merges existing
	// grants with the new preset scopes, pulling in the 3 mail field read scopes
	// and fine-grained scopes for the remaining 9 domains.
	w = httptest.NewRecorder()
	f.h.BeginLarkAppAuth(w, appsReqAs(t, testUserID, http.MethodPost, "/api/apps/lark/auth/begin", map[string]any{
		"domains": domResp.ExistingApp.GrantedDomains,
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("reauth begin = %d: %s", w.Code, w.Body.String())
	}
	var beginRes connectedapps.LarkAuthBeginResult
	if err := json.Unmarshal(w.Body.Bytes(), &beginRes); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"mail:user_mailbox.message.subject:read",
		"mail:user_mailbox.message.address:read",
		"mail:user_mailbox.message.body:read",
		"mail:user_mailbox.message:modify",
		"mail:user_mailbox:readonly",
		"base:record:read",
		"contact:user:search",
		"search:docs:read",
		"search:message",
	} {
		if !strings.Contains(f.up.lastAuthScope, want) {
			t.Errorf("BeginDeviceAuth scope missing %q", want)
		}
	}
	if got := f.pollAuth(t, beginRes.SessionToken); got != "connected" {
		t.Fatalf("reauth poll = %q, want connected", got)
	}

	// 4. Verify upgraded scopes are persisted on existing_app.granted_scopes
	// (parsed directly so assertions cannot accidentally match the static catalog).
	w = httptest.NewRecorder()
	f.h.ListLarkAppDomains(w, appsReqAs(t, testUserID, http.MethodGet, "/api/apps/lark/domains", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("list domains after upgrade = %d: %s", w.Code, w.Body.String())
	}
	var afterUpgrade struct {
		ExistingApp struct {
			GrantedDomains []string `json:"granted_domains"`
			GrantedScopes  []string `json:"granted_scopes"`
		} `json:"existing_app"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &afterUpgrade); err != nil {
		t.Fatal(err)
	}
	grantedSet := map[string]bool{}
	for _, sc := range afterUpgrade.ExistingApp.GrantedScopes {
		grantedSet[sc] = true
	}
	for _, want := range []string{
		"mail:user_mailbox.message.subject:read",
		"mail:user_mailbox.message.address:read",
		"mail:user_mailbox.message.body:read",
		"mail:user_mailbox.message:modify",
		"mail:user_mailbox:readonly",
		"base:record:read",
		"contact:user:search",
		"search:docs:read",
		"search:message",
	} {
		if !grantedSet[want] {
			t.Errorf("upgraded existing_app.granted_scopes missing %q (got %v)", want, afterUpgrade.ExistingApp.GrantedScopes)
		}
	}

	// 5. Toggling domains (replace_scopes=true) replaces with clean new scopes
	// and does not bleed cross-domain helpers into unrelated domains.
	w = httptest.NewRecorder()
	f.h.BeginLarkAppAuth(w, appsReqAs(t, testUserID, http.MethodPost, "/api/apps/lark/auth/begin", map[string]any{
		"domains":        []string{"docs", "mail"},
		"replace_scopes": true,
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("replace auth begin = %d: %s", w.Code, w.Body.String())
	}
	var replaceRes connectedapps.LarkAuthBeginResult
	if err := json.Unmarshal(w.Body.Bytes(), &replaceRes); err != nil {
		t.Fatal(err)
	}
	if len(replaceRes.Domains) != 2 || replaceRes.Domains[0] != "docs" || replaceRes.Domains[1] != "mail" {
		t.Fatalf("replace domains = %v, want [docs mail]", replaceRes.Domains)
	}
	if strings.Contains(f.up.lastAuthScope, "bitable:app") || strings.Contains(f.up.lastAuthScope, "calendar:calendar") {
		t.Fatalf("replace_scopes=true unexpectedly retained legacy scopes: %q", f.up.lastAuthScope)
	}

	// 6. Verify updated proxy classification: mail batch_trash is ClassDelete
	// (blocked by delete rule even when writes are allowed), and contact
	// batch_query is ClassRead (allowed even under read-only agent level).
	if w := f.putAgentApps(t, testUserID, []map[string]string{{"toolkit_slug": "feishu", "account_scope": "personal", "level": "read"}}); w.Code != http.StatusOK {
		t.Fatalf("put agent apps = %d: %s", w.Code, w.Body.String())
	}
	runToken, err := f.h.ConnectedApps.MintTaskToken(parseUUID(f.taskID))
	if err != nil {
		t.Fatal(err)
	}
	if w := f.proxyCall(t, runToken, "https://open.feishu.cn", http.MethodPost, "/open-apis/contact/v3/user_profiles/batch_query", []byte(`{}`)); w.Code != http.StatusOK {
		t.Fatalf("read-only POST batch_query under read level = %d: %s", w.Code, w.Body.String())
	}
	if w := f.proxyCall(t, runToken, "https://open.feishu.cn", http.MethodPost, "/open-apis/mail/v1/user_mailboxes/me/messages/batch_trash", []byte(`{}`)); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "delete calls") {
		t.Fatalf("mail batch_trash under read level = %d: %s, want delete policy_blocked", w.Code, w.Body.String())
	}
}

// MUL-11262: legacy connections holding only docx:document:readonly or only
// drive:file:upload (both now also shared as helper scopes in another preset)
// still resolve to their original domain in ListLarkAppDomains so "Manage
// domains" re-authorizes only that domain instead of falling back to all 9
// recommended domains.
func TestLarkCLIApp_LegacySharedSingleScopeDoesNotExpandToRecommended(t *testing.T) {
	for _, tc := range []struct {
		name        string
		legacyScope string
		wantDomain  string
	}{
		{"docs readonly only", "offline_access docx:document:readonly", "docs"},
		{"drive upload only", "offline_access drive:file:upload", "drive"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newLarkAppsFixture(t)
			f.saveManualApp(t, "cli_legacy_single")
			f.up.pollGrantScope = tc.legacyScope
			if got := f.pollAuth(t, f.beginAuth(t)); got != "connected" {
				t.Fatalf("connect = %q, want connected", got)
			}
			f.up.pollGrantScope = ""

			w := httptest.NewRecorder()
			f.h.ListLarkAppDomains(w, appsReqAs(t, testUserID, http.MethodGet, "/api/apps/lark/domains", nil))
			if w.Code != http.StatusOK {
				t.Fatalf("list domains = %d: %s", w.Code, w.Body.String())
			}
			var domResp struct {
				ExistingApp struct {
					GrantedDomains []string `json:"granted_domains"`
				} `json:"existing_app"`
			}
			if err := json.Unmarshal(w.Body.Bytes(), &domResp); err != nil {
				t.Fatal(err)
			}
			if len(domResp.ExistingApp.GrantedDomains) != 1 || domResp.ExistingApp.GrantedDomains[0] != tc.wantDomain {
				t.Fatalf("granted_domains = %v, want [%s]", domResp.ExistingApp.GrantedDomains, tc.wantDomain)
			}

			w = httptest.NewRecorder()
			f.h.BeginLarkAppAuth(w, appsReqAs(t, testUserID, http.MethodPost, "/api/apps/lark/auth/begin", map[string]any{
				"domains": domResp.ExistingApp.GrantedDomains,
			}))
			if w.Code != http.StatusOK {
				t.Fatalf("reauth begin = %d: %s", w.Code, w.Body.String())
			}
			var beginRes connectedapps.LarkAuthBeginResult
			if err := json.Unmarshal(w.Body.Bytes(), &beginRes); err != nil {
				t.Fatal(err)
			}
			if len(beginRes.Domains) != 1 || beginRes.Domains[0] != tc.wantDomain {
				t.Fatalf("reauth domains = %v, want [%s]", beginRes.Domains, tc.wantDomain)
			}
		})
	}
}

// MUL-11262: with writes allowed and sharing blocked, newly authorized sharing,
// role, manager, task-member, and organizer-transfer endpoints are all refused
// with 403 and zero upstream forwards while ordinary writes and read-only
// queries continue to succeed.
func TestLarkCLIApp_ProxyBlocksShareMutationsWithZeroForward(t *testing.T) {
	f := newLarkAppsFixture(t)
	f.saveManualApp(t, "cli_share_guard")
	if got := f.pollAuth(t, f.beginAuth(t)); got != "connected" {
		t.Fatalf("connect = %q, want connected", got)
	}
	if w := f.putAgentApps(t, testUserID, []map[string]string{{"toolkit_slug": "feishu", "account_scope": "personal", "level": "write"}}); w.Code != http.StatusOK {
		t.Fatalf("put agent apps = %d: %s", w.Code, w.Body.String())
	}
	w := httptest.NewRecorder()
	f.h.UpdateAppRules(w, appsReqAs(t, testUserID, http.MethodPut, "/api/apps/rules?toolkit_slug=feishu&scope=personal", map[string]any{
		"rules": []map[string]string{
			{"action_class": connectedapps.ClassWrite, "policy": connectedapps.PolicyAllow},
			{"action_class": connectedapps.ClassShare, "policy": connectedapps.PolicyBlock},
		},
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("save rules: %d %s", w.Code, w.Body.String())
	}
	runToken, err := f.h.ConnectedApps.MintTaskToken(parseUUID(f.taskID))
	if err != nil {
		t.Fatal(err)
	}
	const open = "https://open.feishu.cn"

	for _, tc := range []struct {
		method, path string
	}{
		{http.MethodPatch, "/open-apis/base/v3/bases/b1/tables/t1/forms/f1/share"},
		{http.MethodPatch, "/open-apis/base/v3/bases/b1/dashboards/d1/share"},
		{http.MethodPost, "/open-apis/base/v3/bases/b1/tables/t1/records/share_links/batch"},
		{http.MethodPost, "/open-apis/base/v3/bases/b1/roles"},
		{http.MethodPut, "/open-apis/base/v3/bases/b1/roles/r1"},
		{http.MethodPut, "/open-apis/base/v3/bases/b1/advperm/enable?enable=true"},
		{http.MethodPost, "/open-apis/im/v1/chats/c1/managers/add_managers"},
		{http.MethodPost, "/open-apis/im/v1/chats/c1/managers/delete_managers"},
		{http.MethodPost, "/open-apis/im/v1/chats/c1/membership_applications/handle"},
		{http.MethodPut, "/open-apis/im/v1/chats/c1/moderation"},
		{http.MethodPost, "/open-apis/im/v1/chats/c1/link"},
		{http.MethodPost, "/open-apis/task/v2/tasklists/tl1/add_members"},
		{http.MethodPost, "/open-apis/task/v2/tasklists/tl1/remove_members"},
		{http.MethodPost, "/open-apis/task/v2/tasks/t1/add_members"},
		{http.MethodPost, "/open-apis/task/v2/tasks/t1/remove_members"},
		{http.MethodPost, "/open-apis/calendar/v4/calendars/primary/events/e1/transfer"},
		// Control case: existing Drive sharing endpoint.
		{http.MethodPost, "/open-apis/drive/v1/permissions/doc1/members?type=docx"},
	} {
		res := f.proxyCall(t, runToken, open, tc.method, tc.path, []byte(`{}`))
		if res.Code != http.StatusForbidden || !strings.Contains(res.Body.String(), "policy_blocked") || !strings.Contains(res.Body.String(), "share calls") {
			t.Fatalf("share endpoint %s %s = %d: %s, want 403 share policy_blocked", tc.method, tc.path, res.Code, res.Body.String())
		}
	}
	if len(f.up.proxyCalls) != 0 {
		t.Fatalf("blocked share calls reached upstream: %v", f.up.proxyCalls)
	}

	// Ordinary writes and read-only queries on the same domains still pass.
	for _, tc := range []struct {
		method, path, body string
	}{
		{http.MethodGet, "/open-apis/base/v3/bases/b1/tables/t1/forms/f1/share", `{}`},
		{http.MethodGet, "/open-apis/base/v3/bases/b1/roles", `{}`},
		{http.MethodPost, "/open-apis/base/v3/bases/b1/tables/t1/records", `{"fields":{"Name":"ok"}}`},
		{http.MethodPatch, "/open-apis/task/v2/tasklists/tl1", `{"tasklist":{"name":"Renamed"},"update_fields":["name"]}`},
		{http.MethodPost, "/open-apis/task/v2/tasklists", `{"name":"Personal"}`},
		{http.MethodPut, "/open-apis/im/v1/chats/c1", `{"name":"Renamed Chat"}`},
		{http.MethodPost, "/open-apis/im/v1/chats", `{"name":"Solo","chat_type":"private","chat_mode":"group"}`},
		{http.MethodPatch, "/open-apis/calendar/v4/calendars/primary/events/e1", `{"summary":"Updated"}`},
	} {
		res := f.proxyCall(t, runToken, open, tc.method, tc.path, []byte(tc.body))
		if res.Code != http.StatusOK {
			t.Fatalf("allowed endpoint %s %s = %d: %s, want 200", tc.method, tc.path, res.Code, res.Body.String())
		}
	}
	if len(f.up.proxyCalls) != 8 {
		t.Fatalf("allowed calls forwarded = %d (%v), want 8", len(f.up.proxyCalls), f.up.proxyCalls)
	}
}

// MUL-11262: reused chat and tasklist routes inspect the JSON request body so
// ownership transfers, permission edits, and member grants obey ClassShare,
// while group creation with member invitations obeys ClassSend — all returning
// 403 with zero upstream forwards while plain renames and solo creates pass.
func TestLarkCLIApp_ProxyEnforcesBodyPermissionAndInviteRules(t *testing.T) {
	f := newLarkAppsFixture(t)
	f.saveManualApp(t, "cli_body_guard")
	if got := f.pollAuth(t, f.beginAuth(t)); got != "connected" {
		t.Fatalf("connect = %q, want connected", got)
	}
	if w := f.putAgentApps(t, testUserID, []map[string]string{{"toolkit_slug": "feishu", "account_scope": "personal", "level": "write"}}); w.Code != http.StatusOK {
		t.Fatalf("put agent apps = %d: %s", w.Code, w.Body.String())
	}
	w := httptest.NewRecorder()
	f.h.UpdateAppRules(w, appsReqAs(t, testUserID, http.MethodPut, "/api/apps/rules?toolkit_slug=feishu&scope=personal", map[string]any{
		"rules": []map[string]string{
			{"action_class": connectedapps.ClassWrite, "policy": connectedapps.PolicyAllow},
			{"action_class": connectedapps.ClassShare, "policy": connectedapps.PolicyBlock},
			{"action_class": connectedapps.ClassSend, "policy": connectedapps.PolicyBlock},
		},
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("save rules: %d %s", w.Code, w.Body.String())
	}
	runToken, err := f.h.ConnectedApps.MintTaskToken(parseUUID(f.taskID))
	if err != nil {
		t.Fatal(err)
	}
	const open = "https://open.feishu.cn"

	for _, tc := range []struct {
		name, method, path, body, wantClass string
	}{
		{
			"im chat transfer owner",
			http.MethodPut, "/open-apis/im/v1/chats/oc_1",
			`{"owner_id":"ou_2"}`, connectedapps.ClassShare,
		},
		{
			"im chat update group permissions",
			http.MethodPut, "/open-apis/im/v1/chats/oc_1",
			`{"add_member_permission":"all_members","share_card_permission":"allowed"}`, connectedapps.ClassShare,
		},
		{
			"tasklist patch transfer owner",
			http.MethodPatch, "/open-apis/task/v2/tasklists/tl_1",
			`{"tasklist":{"owner":{"id":"ou_2","type":"user"}},"update_fields":["owner"]}`, connectedapps.ClassShare,
		},
		{
			"tasklist create with members",
			http.MethodPost, "/open-apis/task/v2/tasklists",
			`{"name":"Shared List","members":[{"id":"ou_2","type":"user","role":"editor"}]}`, connectedapps.ClassShare,
		},
		{
			"im chat create with invited members",
			http.MethodPost, "/open-apis/im/v1/chats",
			`{"name":"Team","chat_type":"private","chat_mode":"group","user_id_list":["ou_2"]}`, connectedapps.ClassSend,
		},
		{
			"im chat create public with invited members",
			http.MethodPost, "/open-apis/im/v1/chats",
			`{"name":"Public Team","chat_type":"public","chat_mode":"group","user_id_list":["ou_2"]}`, connectedapps.ClassShare,
		},
		{
			"im chat update malformed json fails closed",
			http.MethodPut, "/open-apis/im/v1/chats/oc_1",
			`{bad-json`, connectedapps.ClassShare,
		},
	} {
		res := f.proxyCall(t, runToken, open, tc.method, tc.path, []byte(tc.body))
		if res.Code != http.StatusForbidden || !strings.Contains(res.Body.String(), "policy_blocked") || !strings.Contains(res.Body.String(), tc.wantClass+" calls") {
			t.Fatalf("%s (%s %s) = %d: %s, want 403 %s policy_blocked", tc.name, tc.method, tc.path, res.Code, res.Body.String(), tc.wantClass)
		}
	}
	if len(f.up.proxyCalls) != 0 {
		t.Fatalf("blocked body-classified calls reached upstream: %v", f.up.proxyCalls)
	}

	// Plain renames and memberless creates still succeed.
	for _, tc := range []struct {
		name, method, path, body string
	}{
		{"im chat rename", http.MethodPut, "/open-apis/im/v1/chats/oc_1", `{"name":"Renamed"}`},
		{"tasklist rename", http.MethodPatch, "/open-apis/task/v2/tasklists/tl_1", `{"tasklist":{"name":"Renamed"},"update_fields":["name"]}`},
		{"tasklist create solo", http.MethodPost, "/open-apis/task/v2/tasklists", `{"name":"Solo List"}`},
		{"im chat create solo", http.MethodPost, "/open-apis/im/v1/chats", `{"name":"Solo Chat","chat_type":"private","chat_mode":"group"}`},
	} {
		res := f.proxyCall(t, runToken, open, tc.method, tc.path, []byte(tc.body))
		if res.Code != http.StatusOK {
			t.Fatalf("%s (%s %s) = %d: %s, want 200", tc.name, tc.method, tc.path, res.Code, res.Body.String())
		}
	}
	if len(f.up.proxyCalls) != 4 {
		t.Fatalf("allowed writes forwarded = %d (%v), want 4", len(f.up.proxyCalls), f.up.proxyCalls)
	}

	// Asymmetric rules: when share=allow and send=block, creating a public chat
	// that also invites members is still blocked on ClassSend with zero forward.
	w = httptest.NewRecorder()
	f.h.UpdateAppRules(w, appsReqAs(t, testUserID, http.MethodPut, "/api/apps/rules?toolkit_slug=feishu&scope=personal", map[string]any{
		"rules": []map[string]string{
			{"action_class": connectedapps.ClassWrite, "policy": connectedapps.PolicyAllow},
			{"action_class": connectedapps.ClassShare, "policy": connectedapps.PolicyAllow},
			{"action_class": connectedapps.ClassSend, "policy": connectedapps.PolicyBlock},
		},
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("save asymmetric rules: %d %s", w.Code, w.Body.String())
	}
	res := f.proxyCall(t, runToken, open, http.MethodPost, "/open-apis/im/v1/chats",
		[]byte(`{"name":"Public Team","chat_type":"public","chat_mode":"group","user_id_list":["ou_2"]}`))
	if res.Code != http.StatusForbidden || !strings.Contains(res.Body.String(), "send calls") {
		t.Fatalf("public chat with invite under share=allow,send=block = %d: %s, want 403 send calls", res.Code, res.Body.String())
	}
	if len(f.up.proxyCalls) != 4 {
		t.Fatalf("blocked asymmetric call reached upstream: %v", f.up.proxyCalls)
	}
}

// MUL-11839: without MULTICA_APPS_SECRET_KEY, agents must not emit dead-end
// connection cards for built-in native apps (feishu / mobbin), and connect /
// team-request endpoints must report apps_not_configured instead of falling
// through to Composio with "app not supported".
func TestDisabledBuiltinApps_RefuseRequestsAndConnectWithoutKey(t *testing.T) {
	f := newAppsFixture(t)
	token := f.token(t)

	for _, tc := range []struct {
		slug, wantLabel string
	}{
		{"feishu", "Feishu / Lark"},
		{"mobbin", "Mobbin"},
	} {
		// 1. MCP gateway apps_request_connection refuses and writes no request.
		_, text, isErr := f.gateway(t, token, "apps_request_connection", map[string]any{
			"app":     tc.slug,
			"summary": "need " + tc.slug,
		})
		if !isErr || !strings.Contains(text, tc.wantLabel) || !strings.Contains(text, "not configured on this server") {
			t.Fatalf("apps_request_connection(%s) = (isErr=%v, %q), want error mentioning %q not configured", tc.slug, isErr, text, tc.wantLabel)
		}

		// 2. Personal connect returns 403 apps_not_configured (not 400 app not supported).
		w := httptest.NewRecorder()
		f.h.ConnectPersonalApp(w, appsReqAs(t, testUserID, http.MethodPost, "/api/apps/personal/connect", map[string]string{"toolkit_slug": tc.slug}))
		var errResp struct{ Code, Error string }
		_ = json.Unmarshal(w.Body.Bytes(), &errResp)
		if w.Code != http.StatusForbidden || errResp.Code != "apps_not_configured" || !strings.Contains(errResp.Error, tc.wantLabel) {
			t.Fatalf("ConnectPersonalApp(%s) = %d %s, want 403 apps_not_configured", tc.slug, w.Code, w.Body.String())
		}

		// 3. Team connect returns 403 apps_not_configured (not 400 app not supported).
		w = httptest.NewRecorder()
		f.h.ConnectTeamApp(w, appsReqAs(t, testUserID, http.MethodPost, "/api/apps/team/connect", map[string]string{"toolkit_slug": tc.slug}))
		errResp = struct{ Code, Error string }{}
		_ = json.Unmarshal(w.Body.Bytes(), &errResp)
		if w.Code != http.StatusForbidden || errResp.Code != "apps_not_configured" || !strings.Contains(errResp.Error, tc.wantLabel) {
			t.Fatalf("ConnectTeamApp(%s) = %d %s, want 403 apps_not_configured", tc.slug, w.Code, w.Body.String())
		}

		// 4. Member team request returns 403 apps_not_configured.
		w = httptest.NewRecorder()
		f.h.RequestTeamApp(w, appsReqAs(t, f.member, http.MethodPost, "/api/apps/team/requests", map[string]string{"toolkit_slug": tc.slug}))
		errResp = struct{ Code, Error string }{}
		_ = json.Unmarshal(w.Body.Bytes(), &errResp)
		if w.Code != http.StatusForbidden || errResp.Code != "apps_not_configured" {
			t.Fatalf("RequestTeamApp(%s) = %d %s, want 403 apps_not_configured", tc.slug, w.Code, w.Body.String())
		}
	}

	var reqCount int
	if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM app_action_request WHERE workspace_id = $1 AND toolkit_slug = ANY($2::text[])`, testWorkspaceID, []string{"feishu", "mobbin"}).Scan(&reqCount); err != nil {
		t.Fatal(err)
	}
	if reqCount != 0 {
		t.Fatalf("app_action_request rows for disabled built-in apps = %d, want 0", reqCount)
	}

	// Team-scope agent attachment for feishu is still refused even without the key.
	if w := f.putAgentApps(t, testUserID, []map[string]string{{"toolkit_slug": "feishu", "account_scope": "team", "level": "read"}}); w.Code != http.StatusBadRequest {
		t.Fatalf("UpdateAgentApps(feishu team) without key = %d: %s, want 400", w.Code, w.Body.String())
	}
}

// MUL-11839: when MULTICA_APPS_SECRET_KEY is configured and an older client
// hits POST /api/apps/personal/connect for feishu, return actionable update
// guidance instead of developer jargon or "app not supported".
func TestLarkCLIApp_OldClientConnectPersonalReturnsUpdateGuidance(t *testing.T) {
	f := newLarkAppsFixture(t)

	w := httptest.NewRecorder()
	f.h.ConnectPersonalApp(w, appsReqAs(t, testUserID, http.MethodPost, "/api/apps/personal/connect", map[string]string{"toolkit_slug": "feishu"}))
	var errResp struct{ Code, Error string }
	_ = json.Unmarshal(w.Body.Bytes(), &errResp)
	if w.Code != http.StatusBadRequest || errResp.Code != "client_update_required" || !strings.Contains(errResp.Error, "Update your app") {
		t.Fatalf("ConnectPersonalApp(feishu) = %d %s, want 400 client_update_required with update guidance", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	f.h.ConnectTeamApp(w, appsReqAs(t, testUserID, http.MethodPost, "/api/apps/team/connect", map[string]string{"toolkit_slug": "feishu"}))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "team account is not yet supported") {
		t.Fatalf("ConnectTeamApp(feishu) = %d %s, want 400 team scope unsupported", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	f.h.RequestTeamApp(w, appsReqAs(t, f.member, http.MethodPost, "/api/apps/team/requests", map[string]string{"toolkit_slug": "feishu"}))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "team account is not yet supported") {
		t.Fatalf("RequestTeamApp(feishu) = %d %s, want 400 team scope unsupported", w.Code, w.Body.String())
	}
}
