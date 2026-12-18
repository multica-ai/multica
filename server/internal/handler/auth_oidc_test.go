package handler

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/sso/ssotest"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const ssoTestAppURL = "https://app.multica.test"

// newSSOTestHandler builds a handler with an SSO key and app URL, and stores
// an enabled provider pointing at idp. The provider row is instance-wide, so
// it is removed again when the test ends.
func newSSOTestHandler(t *testing.T, idp *ssotest.Provider, cfg Config, oidcOnly bool) *Handler {
	t.Helper()
	cfg.AppURL = ssoTestAppURL
	hub := realtime.NewHub()
	h := New(testHandler.Queries, testPool, hub, events.New(), service.NewEmailService(), nil, nil, analytics.NoopClient{}, cfg)
	key := make([]byte, secretbox.KeySize)
	_, _ = rand.Read(key)
	box, err := secretbox.New(key)
	if err != nil {
		t.Fatalf("secretbox: %v", err)
	}
	h.SSOSecretBox = box
	sealed, err := box.Seal([]byte(idp.ClientSecret))
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	if _, err := testHandler.Queries.UpsertSSOProvider(context.Background(), db.UpsertSSOProviderParams{
		Enabled: true, DisplayName: "Test SSO", IssuerUrl: idp.Issuer(), ClientID: idp.ClientID,
		ClientSecretEncrypted: sealed, Scopes: defaultSSOScopes, OidcOnly: oidcOnly,
	}); err != nil {
		t.Fatalf("store provider: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM instance_sso_provider`)
		testPool.Exec(context.Background(), `DELETE FROM user_identity WHERE issuer = $1`, idp.Issuer())
	})
	return h
}

func ssoTestEmail(t *testing.T) string {
	t.Helper()
	email := fmt.Sprintf("sso-test-%d@multica.test", testSeq.Add(1))
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM "user" WHERE email = $1`, email)
	})
	return email
}

type ssoLoginResult struct {
	location string
	cookies  []*http.Cookie
}

func (r ssoLoginResult) query(t *testing.T) url.Values {
	t.Helper()
	u, err := url.Parse(r.location)
	if err != nil {
		t.Fatalf("parse redirect %q: %v", r.location, err)
	}
	return u.Query()
}

func (r ssoLoginResult) hasAuthCookie() bool {
	for _, c := range r.cookies {
		if c.Name == auth.AuthCookieName && c.Value != "" {
			return true
		}
	}
	return false
}

// runSSOLogin drives start → provider → callback. tamperState replaces the
// state the browser returns with.
func runSSOLogin(t *testing.T, h *Handler, idp *ssotest.Provider, grant ssotest.Grant, startQuery, tamperState string) ssoLoginResult {
	t.Helper()
	start := httptest.NewRecorder()
	h.OIDCStart(start, httptest.NewRequest(http.MethodGet, "/auth/oidc/start?"+startQuery, nil))
	if start.Code != http.StatusFound {
		t.Fatalf("start: status %d", start.Code)
	}
	authorize, err := url.Parse(start.Header().Get("Location"))
	if err != nil || authorize.Host != mustHost(t, idp.Issuer()) {
		t.Fatalf("start redirected to %q, want the provider", start.Header().Get("Location"))
	}
	aq := authorize.Query()
	grant.Nonce = aq.Get("nonce")
	grant.Challenge = aq.Get("code_challenge")
	grant.RedirectURI = aq.Get("redirect_uri")
	if grant.RedirectURI != ssoTestAppURL+oidcCallbackPath {
		t.Fatalf("redirect_uri = %q", grant.RedirectURI)
	}
	code := idp.IssueCode(grant)
	state := aq.Get("state")
	if tamperState != "" {
		state = tamperState
	}

	req := httptest.NewRequest(http.MethodGet, oidcCallbackPath+"?"+url.Values{"code": {code}, "state": {state}}.Encode(), nil)
	for _, c := range start.Result().Cookies() {
		req.AddCookie(c)
	}
	cb := httptest.NewRecorder()
	h.OIDCCallback(cb, req)
	if cb.Code != http.StatusFound {
		t.Fatalf("callback: status %d: %s", cb.Code, cb.Body.String())
	}
	return ssoLoginResult{location: cb.Header().Get("Location"), cookies: cb.Result().Cookies()}
}

func mustHost(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse %q: %v", raw, err)
	}
	return u.Host
}

func userIDByEmail(t *testing.T, email string) string {
	t.Helper()
	var id string
	if err := testPool.QueryRow(context.Background(), `SELECT id FROM "user" WHERE email = $1`, email).Scan(&id); err != nil {
		return ""
	}
	return id
}

func TestOIDCLogin_CreatesUserAndKeepsReturnParams(t *testing.T) {
	idp := ssotest.New(t)
	h := newSSOTestHandler(t, idp, Config{AllowSignup: true}, false)
	email := ssoTestEmail(t)

	res := runSSOLogin(t, h, idp, ssotest.Grant{Subject: "sub-new", Email: email, EmailVerified: true, Name: "Ada"}, "platform=desktop&next=%2Finvite%2F1&evil=1", "")
	q := res.query(t)
	if q.Get(ssoErrorParam) != "" || q.Get("platform") != "desktop" || q.Get("next") != "/invite/1" || q.Get("evil") != "" {
		t.Fatalf("redirect = %s", res.location)
	}
	if !res.hasAuthCookie() {
		t.Fatalf("no auth cookie set")
	}
	userID := userIDByEmail(t, email)
	if userID == "" {
		t.Fatalf("user was not created")
	}
	var name string
	testPool.QueryRow(context.Background(), `SELECT name FROM "user" WHERE id = $1`, userID).Scan(&name)
	if name != "Ada" {
		t.Fatalf("name = %q, want the provider's name", name)
	}
}

func TestOIDCLogin_LinksVerifiedEmailAndThenUsesSubject(t *testing.T) {
	idp := ssotest.New(t)
	h := newSSOTestHandler(t, idp, Config{AllowSignup: false}, false)
	email := ssoTestEmail(t)
	existing, err := testHandler.Queries.CreateUser(context.Background(), db.CreateUserParams{Name: "Existing", Email: email})
	if err != nil {
		t.Fatalf("create user: %v", err)
	}

	res := runSSOLogin(t, h, idp, ssotest.Grant{Subject: "sub-link", Email: email, EmailVerified: true}, "", "")
	if code := res.query(t).Get(ssoErrorParam); code != "" {
		t.Fatalf("link login failed: %s", code)
	}

	// The provider now reports another email for the same subject: the bound
	// identity still resolves the original account, without creating one.
	otherEmail := ssoTestEmail(t)
	res = runSSOLogin(t, h, idp, ssotest.Grant{Subject: "sub-link", Email: otherEmail, EmailVerified: true}, "", "")
	if code := res.query(t).Get(ssoErrorParam); code != "" {
		t.Fatalf("subject login failed: %s", code)
	}
	if userIDByEmail(t, otherEmail) != "" {
		t.Fatalf("a second account was created for the changed email")
	}
	var boundUser string
	if err := testPool.QueryRow(context.Background(),
		`SELECT user_id FROM user_identity WHERE issuer = $1 AND subject = 'sub-link'`, idp.Issuer(),
	).Scan(&boundUser); err != nil || boundUser != uuidToString(existing.ID) {
		t.Fatalf("identity bound to %q (err %v), want %s", boundUser, err, uuidToString(existing.ID))
	}
}

func TestOIDCLogin_RefusesUnverifiedEmail(t *testing.T) {
	idp := ssotest.New(t)
	h := newSSOTestHandler(t, idp, Config{AllowSignup: true}, false)
	email := ssoTestEmail(t)

	res := runSSOLogin(t, h, idp, ssotest.Grant{Subject: "sub-unverified", Email: email, EmailVerified: false}, "", "")
	if code := res.query(t).Get(ssoErrorParam); code != ssoErrEmailNotVerified {
		t.Fatalf("error = %q, want %q", code, ssoErrEmailNotVerified)
	}
	if res.hasAuthCookie() || userIDByEmail(t, email) != "" {
		t.Fatalf("unverified email was signed in or created")
	}
}

func TestOIDCLogin_RespectsSignupRestriction(t *testing.T) {
	idp := ssotest.New(t)
	h := newSSOTestHandler(t, idp, Config{AllowSignup: false}, false)
	email := ssoTestEmail(t)

	res := runSSOLogin(t, h, idp, ssotest.Grant{Subject: "sub-closed", Email: email, EmailVerified: true}, "", "")
	if code := res.query(t).Get(ssoErrorParam); code != googleLoginCodeSignupProhibited {
		t.Fatalf("error = %q, want %q", code, googleLoginCodeSignupProhibited)
	}
	if userIDByEmail(t, email) != "" {
		t.Fatalf("user created despite closed signup")
	}
}

func TestOIDCLogin_RejectsWrongState(t *testing.T) {
	idp := ssotest.New(t)
	h := newSSOTestHandler(t, idp, Config{AllowSignup: true}, false)
	email := ssoTestEmail(t)

	res := runSSOLogin(t, h, idp, ssotest.Grant{Subject: "sub-state", Email: email, EmailVerified: true}, "", "forged")
	if code := res.query(t).Get(ssoErrorParam); code != ssoErrFailed {
		t.Fatalf("error = %q, want %q", code, ssoErrFailed)
	}
	if res.hasAuthCookie() {
		t.Fatalf("signed in with a forged state")
	}
}

func TestOIDCOnly_BlocksEmailCodeExceptForInstanceAdmins(t *testing.T) {
	idp := ssotest.New(t)
	admin := ssoTestEmail(t)
	h := newSSOTestHandler(t, idp, Config{AllowSignup: true, InstanceAdminEmails: []string{admin}}, true)
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM verification_code WHERE email = $1`, admin)
	})

	w := httptest.NewRecorder()
	h.SendCode(w, newRequest(http.MethodPost, "/auth/send-code", SendCodeRequest{Email: ssoTestEmail(t)}))
	if w.Code != http.StatusForbidden || !json.Valid(w.Body.Bytes()) || !containsCode(w.Body.Bytes(), emailLoginOffCode) {
		t.Fatalf("member: status %d body %s, want 403 %s", w.Code, w.Body.String(), emailLoginOffCode)
	}

	w = httptest.NewRecorder()
	h.SendCode(w, newRequest(http.MethodPost, "/auth/send-code", SendCodeRequest{Email: admin}))
	if w.Code != http.StatusOK {
		t.Fatalf("instance admin: status %d body %s, want 200", w.Code, w.Body.String())
	}

	cfg := httptest.NewRecorder()
	h.GetConfig(cfg, httptest.NewRequest(http.MethodGet, "/api/config", nil))
	var body AppConfig
	if err := json.Unmarshal(cfg.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode config: %v", err)
	}
	if body.SSO == nil || body.SSO.DisplayName != "Test SSO" || body.EmailLoginEnabled {
		t.Fatalf("config sso = %+v, email_login_enabled = %v", body.SSO, body.EmailLoginEnabled)
	}
}

func containsCode(body []byte, code string) bool {
	var out struct {
		Code string `json:"code"`
	}
	return json.Unmarshal(body, &out) == nil && out.Code == code
}

func TestInstanceSSOAPI(t *testing.T) {
	idp := ssotest.New(t)
	adminEmail := ssoTestEmail(t)
	adminUser, err := testHandler.Queries.CreateUser(context.Background(), db.CreateUserParams{Name: "Admin", Email: adminEmail})
	if err != nil {
		t.Fatalf("create admin: %v", err)
	}
	h := newSSOTestHandler(t, idp, Config{InstanceAdminEmails: []string{adminEmail}}, false)

	// testUserID is not an instance admin.
	w := httptest.NewRecorder()
	h.GetInstanceSSO(w, newRequest(http.MethodGet, "/api/instance/sso", nil))
	if w.Code != http.StatusForbidden {
		t.Fatalf("non-admin: status %d, want 403", w.Code)
	}

	asAdmin := func(method, path string, body any) *http.Request {
		req := newRequest(method, path, body)
		req.Header.Set("X-User-ID", uuidToString(adminUser.ID))
		return req
	}
	w = httptest.NewRecorder()
	h.UpdateInstanceSSO(w, asAdmin(http.MethodPut, "/api/instance/sso", UpdateInstanceSSORequest{
		Enabled: true, DisplayName: "Progbu SSO", IssuerURL: idp.Issuer() + "/", ClientID: "new-client",
	}))
	if w.Code != http.StatusOK {
		t.Fatalf("update: status %d body %s", w.Code, w.Body.String())
	}
	var resp InstanceSSOResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if !resp.HasClientSecret || resp.IssuerURL != idp.Issuer() || resp.CallbackURL != ssoTestAppURL+oidcCallbackPath {
		t.Fatalf("response = %+v", resp)
	}
	if json.Valid(w.Body.Bytes()) && containsKey(w.Body.Bytes(), "client_secret") {
		t.Fatalf("response leaks the client secret: %s", w.Body.String())
	}
	// The secret left empty above kept the stored one.
	stored, _ := testHandler.Queries.GetSSOProvider(context.Background())
	if plain, err := h.SSOSecretBox.Open(stored.ClientSecretEncrypted); err != nil || string(plain) != idp.ClientSecret {
		t.Fatalf("stored secret = %q (err %v), want the previous one", plain, err)
	}

	w = httptest.NewRecorder()
	h.UpdateInstanceSSO(w, asAdmin(http.MethodPut, "/api/instance/sso", UpdateInstanceSSORequest{
		Enabled: true, DisplayName: "Broken", IssuerURL: idp.Issuer() + "/nope", ClientID: "c",
	}))
	if w.Code != http.StatusUnprocessableEntity {
		t.Fatalf("unreachable issuer: status %d, want 422", w.Code)
	}
}

func containsKey(body []byte, key string) bool {
	var out map[string]any
	if json.Unmarshal(body, &out) != nil {
		return false
	}
	_, ok := out[key]
	return ok
}
