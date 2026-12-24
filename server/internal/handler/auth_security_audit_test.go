package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	chimw "github.com/go-chi/chi/v5/middleware"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/mcpoauth"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/securityaudit"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type auditTestRow struct {
	WorkspaceID string
	ActorType   string
	ActorID     string
	ActorEmail  string
	Outcome     string
	Severity    string
	TargetID    string
	ClientIP    string
	RawDetails  string
	Details     map[string]any
}

// auditRowsWhere returns the audit rows of action matching cond, oldest first.
// Tests scope cond to their own request IDs or fixture IDs: the table is
// shared with every other test package.
func auditRowsWhere(t *testing.T, action, cond string, args ...any) []auditTestRow {
	t.Helper()
	args = append([]any{action}, args...)
	rows, err := testPool.Query(context.Background(), `
		SELECT COALESCE(workspace_id::text, ''), actor_type, COALESCE(actor_id::text, ''),
		       COALESCE(actor_email, ''), outcome, severity, COALESCE(target_id, ''),
		       COALESCE(host(client_ip), ''), details::text
		FROM security_audit_event
		WHERE action = $1 AND `+cond+`
		ORDER BY occurred_at, id`, args...)
	if err != nil {
		t.Fatalf("query audit rows: %v", err)
	}
	defer rows.Close()
	var out []auditTestRow
	for rows.Next() {
		var r auditTestRow
		if err := rows.Scan(&r.WorkspaceID, &r.ActorType, &r.ActorID, &r.ActorEmail, &r.Outcome, &r.Severity, &r.TargetID, &r.ClientIP, &r.RawDetails); err != nil {
			t.Fatalf("scan audit row: %v", err)
		}
		if err := json.Unmarshal([]byte(r.RawDetails), &r.Details); err != nil {
			t.Fatalf("decode details: %v", err)
		}
		out = append(out, r)
	}
	return out
}

// singleAuditRow asserts exactly one row of action was written by the request
// tagged requestID.
func singleAuditRow(t *testing.T, action, requestID string) auditTestRow {
	t.Helper()
	rows := auditRowsWhere(t, action, "request_id = $2", requestID)
	if len(rows) != 1 {
		t.Fatalf("%s rows for request %s = %d, want 1", action, requestID, len(rows))
	}
	return rows[0]
}

func assertNoAuditRow(t *testing.T, action, requestID string) {
	t.Helper()
	if rows := auditRowsWhere(t, action, "request_id = $2", requestID); len(rows) != 0 {
		t.Fatalf("%s rows for request %s = %d, want 0", action, requestID, len(rows))
	}
}

func assertDetailsOmit(t *testing.T, row auditTestRow, secrets ...string) {
	t.Helper()
	for _, s := range secrets {
		if s != "" && strings.Contains(row.RawDetails, s) {
			t.Fatalf("audit details leak a secret value: %s", row.RawDetails)
		}
	}
}

var auditRequestSeq int64

// auditRequest builds a request that carries what RequestMetadata and the
// request ID middleware would attach, so audit rows can be found by request.
func auditRequest(method, target string, body any, clientIP string) (*http.Request, string) {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, target, &buf)
	req.Header.Set("Content-Type", "application/json")
	auditRequestSeq++
	requestID := fmt.Sprintf("audit-test-%d-%d", time.Now().UnixNano(), auditRequestSeq)
	ctx := context.WithValue(req.Context(), chimw.RequestIDKey, requestID)
	meta := &middleware.RequestMeta{UserAgent: "audit-test"}
	if clientIP != "" {
		meta.ClientIP = netip.MustParseAddr(clientIP)
	}
	ctx = middleware.WithRequestMeta(ctx, meta)
	return req.WithContext(ctx), requestID
}

// asSessionUser marks req as authenticated by userID's browser session, as
// the auth middleware does.
func asSessionUser(req *http.Request, userID string) *http.Request {
	req.Header.Set("X-User-ID", userID)
	ctx := middleware.WithPrincipal(req.Context(), middleware.Principal{
		CredentialType: middleware.CredentialSessionCookie,
		UserID:         userID,
	})
	return req.WithContext(ctx)
}

func uniqueAuditEmail(prefix string) string {
	return fmt.Sprintf("%s-%d@multica.ai", prefix, time.Now().UnixNano())
}

func TestSecurityAuditEmailCodeLogin(t *testing.T) {
	if testHandler == nil {
		t.Skip("no database connection")
	}
	t.Setenv(devVerificationCodeEnv, "")
	email := uniqueAuditEmail("audit-email-login")
	cleanupVerificationTestEmail(t, email)

	w := postAuthJSON(testHandler.SendCode, "/auth/send-code", map[string]string{"email": email})
	if w.Code != http.StatusOK {
		t.Fatalf("SendCode: %d %s", w.Code, w.Body.String())
	}
	code := lastSentVerificationCode(t, email)
	wrong := "000000"
	if code == wrong {
		wrong = "111111"
	}

	// A wrong code for an address with no account is anonymous but keeps the
	// attempted address.
	req, failedID := auditRequest("POST", "/auth/verify-code", map[string]string{"email": strings.ToUpper(email), "code": wrong}, "203.0.113.10")
	testutil.Call(t, testHandler.VerifyCode, req).Want(http.StatusBadRequest)
	failed := singleAuditRow(t, securityaudit.ActionLoginFailed, failedID)
	if failed.Outcome != securityaudit.OutcomeFailure || failed.ActorType != securityaudit.ActorAnonymous || failed.ActorID != "" || failed.ActorEmail != email {
		t.Fatalf("unexpected failed-login row: %+v", failed)
	}
	if failed.Details["method"] != loginMethodEmailCode || failed.Details["reason"] != loginFailureInvalidCode {
		t.Fatalf("unexpected failed-login details: %s", failed.RawDetails)
	}
	if failed.Severity != securityaudit.SeverityMedium {
		t.Fatalf("failed login severity = %s, want medium", failed.Severity)
	}
	assertDetailsOmit(t, failed, wrong, code)

	req, okID := auditRequest("POST", "/auth/verify-code", map[string]string{"email": email, "code": code}, "203.0.113.10")
	var login LoginResponse
	testutil.Call(t, testHandler.VerifyCode, req).Want(http.StatusOK).JSON(&login)
	ok := singleAuditRow(t, securityaudit.ActionLoginSucceeded, okID)
	if ok.Outcome != securityaudit.OutcomeSuccess || ok.ActorType != securityaudit.ActorMember || ok.ActorID != login.User.ID || ok.ActorEmail != email {
		t.Fatalf("unexpected login row: %+v", ok)
	}
	if ok.Details["method"] != loginMethodEmailCode || ok.Details["new_account"] != true || ok.ClientIP != "203.0.113.10" {
		t.Fatalf("unexpected login details: %+v", ok)
	}
	assertDetailsOmit(t, ok, code, login.Token)

	// A refused attempt against the now-existing account is attributed to it.
	req, againID := auditRequest("POST", "/auth/verify-code", map[string]string{"email": email, "code": code}, "203.0.113.11")
	testutil.Call(t, testHandler.VerifyCode, req).Want(http.StatusBadRequest)
	again := singleAuditRow(t, securityaudit.ActionLoginFailed, againID)
	if again.ActorType != securityaudit.ActorMember || again.ActorID != login.User.ID || again.Details["reason"] != loginFailureNoActiveCode {
		t.Fatalf("unexpected failed-login row for an existing account: %+v", again)
	}
}

func TestSecurityAuditSessionHandoffFlagsNewAddress(t *testing.T) {
	if testHandler == nil {
		t.Skip("no database connection")
	}
	email := uniqueAuditEmail("audit-handoff")
	userID := dbfx.User(t, "Audit Handoff", email)
	ctx := context.Background()
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM security_seen_ip WHERE user_id = $1`, userID)
	})
	// The account already has an established address, so a different one
	// counts as new.
	if _, err := testPool.Exec(ctx, `
		INSERT INTO security_seen_ip (user_id, workspace_id, ip_key, first_seen_at, last_seen_at)
		VALUES ($1, $2, '198.51.100.1', now() - interval '48 hours', now() - interval '48 hours')`,
		userID, securityaudit.AccountScope); err != nil {
		t.Fatalf("seed seen ip: %v", err)
	}

	req, firstID := auditRequest("POST", "/api/cli-token", nil, "203.0.113.20")
	var resp map[string]string
	testutil.Call(t, testHandler.IssueCliToken, asSessionUser(req, userID)).Want(http.StatusOK).JSON(&resp)
	first := singleAuditRow(t, securityaudit.ActionLoginSucceeded, firstID)
	if first.ActorID != userID || first.Details["method"] != loginMethodSessionHandoff {
		t.Fatalf("unexpected handoff row: %+v", first)
	}
	if first.Details["new_ip"] != true || first.Severity != securityaudit.SeverityMedium {
		t.Fatalf("new address not flagged: severity=%s details=%s", first.Severity, first.RawDetails)
	}
	assertDetailsOmit(t, first, resp["token"])

	req, secondID := auditRequest("POST", "/api/cli-token", nil, "203.0.113.20")
	testutil.Call(t, testHandler.IssueCliToken, asSessionUser(req, userID)).Want(http.StatusOK)
	second := singleAuditRow(t, securityaudit.ActionLoginSucceeded, secondID)
	if _, flagged := second.Details["new_ip"]; flagged || second.Severity != securityaudit.SeverityInfo {
		t.Fatalf("known address flagged again: severity=%s details=%s", second.Severity, second.RawDetails)
	}
}

func TestSecurityAuditCLILoginCode(t *testing.T) {
	if testHandler == nil {
		t.Skip("no database connection")
	}
	cleanupCLILoginCodes(t)
	verifier, challenge := newTestPKCEPair(t)

	req, mintID := auditRequest("POST", "/api/cli-login-code", map[string]any{"code_challenge": challenge}, "203.0.113.30")
	var minted CreateCLILoginCodeResponse
	testutil.Call(t, testHandler.CreateCLILoginCode, asSessionUser(req, testUserID)).Want(http.StatusOK).JSON(&minted)
	created := singleAuditRow(t, securityaudit.ActionCLILoginCodeCreated, mintID)
	if created.ActorType != securityaudit.ActorMember || created.ActorID != testUserID || created.WorkspaceID != "" {
		t.Fatalf("unexpected cli login code row: %+v", created)
	}
	assertDetailsOmit(t, created, minted.Code, challenge)

	req, badID := auditRequest("POST", "/auth/cli-login", map[string]string{"code": strings.Repeat("A", 32), "code_verifier": verifier}, "203.0.113.31")
	testutil.Call(t, testHandler.ExchangeCLILoginCode, req).Want(http.StatusBadRequest)
	bad := singleAuditRow(t, securityaudit.ActionLoginFailed, badID)
	if bad.ActorType != securityaudit.ActorAnonymous || bad.Details["method"] != loginMethodCLICode || bad.Details["reason"] != loginFailureInvalidCode {
		t.Fatalf("unexpected failed exchange row: %+v", bad)
	}
	assertDetailsOmit(t, bad, verifier)

	req, okID := auditRequest("POST", "/auth/cli-login", map[string]string{"code": minted.Code, "code_verifier": verifier}, "203.0.113.31")
	var login LoginResponse
	testutil.Call(t, testHandler.ExchangeCLILoginCode, req).Want(http.StatusOK).JSON(&login)
	ok := singleAuditRow(t, securityaudit.ActionLoginSucceeded, okID)
	if ok.ActorType != securityaudit.ActorMember || ok.ActorID != testUserID || ok.Details["method"] != loginMethodCLICode {
		t.Fatalf("unexpected exchange row: %+v", ok)
	}
	assertDetailsOmit(t, ok, minted.Code, verifier, login.Token)
}

func TestSecurityAuditLogout(t *testing.T) {
	if testHandler == nil {
		t.Skip("no database connection")
	}
	user, err := testHandler.Queries.GetUser(context.Background(), parseUUID(testUserID))
	if err != nil {
		t.Fatalf("load user: %v", err)
	}
	token, err := testHandler.issueJWT(user, auth.SessionClientLogin)
	if err != nil {
		t.Fatalf("issue session: %v", err)
	}

	req, outID := auditRequest("POST", "/auth/logout", nil, "203.0.113.40")
	req.AddCookie(&http.Cookie{Name: auth.AuthCookieName, Value: token})
	testutil.Call(t, testHandler.Logout, req).Want(http.StatusOK)
	row := singleAuditRow(t, securityaudit.ActionLogout, outID)
	if row.ActorType != securityaudit.ActorMember || row.ActorID != testUserID || row.Details["session_client"] != auth.SessionClientLogin {
		t.Fatalf("unexpected logout row: %+v", row)
	}
	assertDetailsOmit(t, row, token)

	// Without a session there is no one to attribute the call to.
	req, anonID := auditRequest("POST", "/auth/logout", nil, "203.0.113.40")
	testutil.Call(t, testHandler.Logout, req).Want(http.StatusOK)
	assertNoAuditRow(t, securityaudit.ActionLogout, anonID)
}

func TestSecurityAuditPersonalAccessTokenLifecycle(t *testing.T) {
	if testHandler == nil {
		t.Skip("no database connection")
	}
	var created []string
	t.Cleanup(func() {
		for _, id := range created {
			_, _ = testPool.Exec(context.Background(), `DELETE FROM personal_access_token WHERE id = $1`, id)
		}
	})

	req, globalID := auditRequest("POST", "/api/tokens", map[string]any{"name": "audit global", "expires_in_days": 30}, "203.0.113.50")
	var global CreatePATResponse
	testutil.Call(t, testHandler.CreatePersonalAccessToken, asSessionUser(req, testUserID)).Want(http.StatusCreated).JSON(&global)
	created = append(created, global.ID)
	row := singleAuditRow(t, securityaudit.ActionPATCreated, globalID)
	if row.ActorID != testUserID || row.WorkspaceID != "" || row.TargetID != global.ID {
		t.Fatalf("unexpected pat.created row: %+v", row)
	}
	if row.Details["token_prefix"] != global.Prefix || row.Details["name"] != "audit global" || row.Details["expires_at"] == nil {
		t.Fatalf("unexpected pat.created details: %s", row.RawDetails)
	}
	assertDetailsOmit(t, row, global.Token)

	req, boundID := auditRequest("POST", "/api/tokens", map[string]any{"name": "audit bound", "workspace_id": testWorkspaceID}, "203.0.113.50")
	var bound CreatePATResponse
	testutil.Call(t, testHandler.CreatePersonalAccessToken, asSessionUser(req, testUserID)).Want(http.StatusCreated).JSON(&bound)
	created = append(created, bound.ID)
	boundRow := singleAuditRow(t, securityaudit.ActionPATCreated, boundID)
	if boundRow.WorkspaceID != testWorkspaceID || boundRow.Details["workspace_id"] != testWorkspaceID {
		t.Fatalf("workspace-bound token not recorded in its workspace: %+v", boundRow)
	}
	assertDetailsOmit(t, boundRow, bound.Token)

	req, revokeID := auditRequest("DELETE", "/api/tokens/"+global.ID, nil, "203.0.113.50")
	req = withURLParam(asSessionUser(req, testUserID), "id", global.ID)
	testutil.Call(t, testHandler.RevokePersonalAccessToken, req).Want(http.StatusNoContent)
	revoked := singleAuditRow(t, securityaudit.ActionPATRevoked, revokeID)
	if revoked.ActorID != testUserID || revoked.TargetID != global.ID || revoked.Details["token_prefix"] != global.Prefix {
		t.Fatalf("unexpected pat.revoked row: %+v", revoked)
	}
	assertDetailsOmit(t, revoked, global.Token)

	// Revoking an already revoked token is a no-op and records nothing.
	req, againID := auditRequest("DELETE", "/api/tokens/"+global.ID, nil, "203.0.113.50")
	req = withURLParam(asSessionUser(req, testUserID), "id", global.ID)
	testutil.Call(t, testHandler.RevokePersonalAccessToken, req).Want(http.StatusNoContent)
	assertNoAuditRow(t, securityaudit.ActionPATRevoked, againID)
}

func TestPersonalAccessTokenRecordsLastUsedIP(t *testing.T) {
	if testHandler == nil {
		t.Skip("no database connection")
	}
	raw, err := auth.GeneratePATToken()
	if err != nil {
		t.Fatal(err)
	}
	pat, err := testHandler.Queries.CreatePersonalAccessToken(context.Background(), db.CreatePersonalAccessTokenParams{
		UserID:      parseUUID(testUserID),
		Name:        "audit last used ip",
		TokenHash:   auth.HashToken(raw),
		TokenPrefix: raw[:12],
	})
	if err != nil {
		t.Fatalf("create pat: %v", err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM personal_access_token WHERE id = $1`, pat.ID)
	})

	serve := middleware.RequestMetadata(nil)(middleware.Auth(testHandler.Queries, nil, nil)(http.HandlerFunc(testHandler.GetMe)))
	req := httptest.NewRequest("GET", "/api/me", nil)
	req.RemoteAddr = "203.0.113.60:4321"
	req.Header.Set("Authorization", "Bearer "+raw)
	w := httptest.NewRecorder()
	serve.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("GetMe with PAT: %d %s", w.Code, w.Body.String())
	}

	// The write is asynchronous, off the request path.
	deadline := time.Now().Add(30 * time.Second)
	for {
		var ip string
		if err := testPool.QueryRow(context.Background(),
			`SELECT COALESCE(host(last_used_ip), '') FROM personal_access_token WHERE id = $1`, pat.ID).Scan(&ip); err != nil {
			t.Fatalf("read last_used_ip: %v", err)
		}
		if ip == "203.0.113.60" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("last_used_ip = %q, want 203.0.113.60", ip)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestSecurityAuditGoogleLogin(t *testing.T) {
	if testHandler == nil {
		t.Skip("no database connection")
	}
	t.Setenv("GOOGLE_CLIENT_ID", "test-client")
	t.Setenv("GOOGLE_CLIENT_SECRET", "test-secret")
	email := uniqueAuditEmail("audit-google")
	userID := dbfx.User(t, "Audit Google", email)

	h := newTestHandler(Config{AllowSignup: true})
	h.Queries = testHandler.Queries
	h.SecurityObserver = testHandler.SecurityObserver
	invalidGrant := true
	h.googleOAuthHTTPClient = &http.Client{Transport: googleRoundTripper(func(req *http.Request) (*http.Response, error) {
		switch req.URL.Host {
		case "oauth2.googleapis.com":
			if invalidGrant {
				return googleResponse(req, http.StatusBadRequest, `{"error":"invalid_grant"}`), nil
			}
			return googleResponse(req, http.StatusOK, `{"access_token":"google-access-secret"}`), nil
		case "www.googleapis.com":
			return googleResponse(req, http.StatusOK, `{"email":"`+email+`"}`), nil
		}
		t.Fatalf("unexpected Google request: %s", req.URL)
		return nil, nil
	})}

	req, badID := auditRequest("POST", "/auth/google", map[string]string{"code": "google-auth-code"}, "203.0.113.70")
	testutil.Call(t, h.GoogleLogin, req).Want(http.StatusBadRequest)
	bad := singleAuditRow(t, securityaudit.ActionLoginFailed, badID)
	if bad.ActorType != securityaudit.ActorAnonymous || bad.Details["method"] != loginMethodGoogle || bad.Details["reason"] != loginFailureInvalidOAuthCode {
		t.Fatalf("unexpected failed google row: %+v", bad)
	}
	assertDetailsOmit(t, bad, "google-auth-code")

	invalidGrant = false
	req, okID := auditRequest("POST", "/auth/google", map[string]string{"code": "google-auth-code"}, "203.0.113.70")
	var login LoginResponse
	testutil.Call(t, h.GoogleLogin, req).Want(http.StatusOK).JSON(&login)
	ok := singleAuditRow(t, securityaudit.ActionLoginSucceeded, okID)
	if ok.ActorID != userID || ok.Details["method"] != loginMethodGoogle || ok.Details["new_account"] != false {
		t.Fatalf("unexpected google login row: %+v", ok)
	}
	assertDetailsOmit(t, ok, "google-auth-code", "google-access-secret", login.Token)
}

func TestSecurityAuditMCPOAuthGrant(t *testing.T) {
	if testHandler == nil {
		t.Skip("no database connection")
	}
	ctx := context.Background()
	svc := mcpoauth.New(mcpoauth.Config{Queries: testHandler.Queries, Pool: testPool})
	const redirectURI = "http://127.0.0.1:54321/callback"

	reqReg, _ := auditRequest("POST", "/oauth/register", map[string]any{"client_name": "Audit MCP Client", "redirect_uris": []string{redirectURI}}, "203.0.113.80")
	var reg struct {
		ClientID string `json:"client_id"`
	}
	testutil.Call(t, svc.HandleRegister, reqReg).Want(http.StatusCreated).JSON(&reg)
	t.Cleanup(func() {
		c := context.Background()
		_, _ = testPool.Exec(c, `DELETE FROM mcp_oauth_token WHERE grant_id IN (SELECT id FROM mcp_oauth_grant WHERE client_id = $1)`, reg.ClientID)
		_, _ = testPool.Exec(c, `DELETE FROM mcp_oauth_grant WHERE client_id = $1`, reg.ClientID)
		_, _ = testPool.Exec(c, `DELETE FROM mcp_oauth_auth_code WHERE client_id = $1`, reg.ClientID)
		_, _ = testPool.Exec(c, `DELETE FROM mcp_oauth_client WHERE client_id = $1`, reg.ClientID)
	})

	verifier, challenge := newTestPKCEPair(t)
	reqAuth, _ := auditRequest("POST", "/api/oauth/mcp/authorize", map[string]any{
		"client_id": reg.ClientID, "redirect_uri": redirectURI, "code_challenge": challenge,
		"code_challenge_method": "S256", "workspace_id": testWorkspaceID, "access": "ro",
	}, "203.0.113.80")
	var authz struct {
		RedirectTo string `json:"redirect_to"`
	}
	testutil.Call(t, svc.HandleAuthorize, asSessionUser(reqAuth, testUserID)).Want(http.StatusOK).JSON(&authz)
	u, err := url.Parse(authz.RedirectTo)
	if err != nil {
		t.Fatalf("parse redirect: %v", err)
	}
	code := u.Query().Get("code")

	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {redirectURI}, "code_verifier": {verifier}, "client_id": {reg.ClientID}}
	reqTok := httptest.NewRequest("POST", "/oauth/token", strings.NewReader(form.Encode()))
	reqTok.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	var tok struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	testutil.Call(t, svc.HandleToken, reqTok).Want(http.StatusOK).JSON(&tok)

	var grantID string
	if err := testPool.QueryRow(ctx, `SELECT id::text FROM mcp_oauth_grant WHERE client_id = $1`, reg.ClientID).Scan(&grantID); err != nil {
		t.Fatalf("load grant: %v", err)
	}
	granted := auditRowsWhere(t, securityaudit.ActionMCPOAuthGranted, "target_id = $2", grantID)
	if len(granted) != 1 {
		t.Fatalf("mcp_oauth.granted rows = %d, want 1", len(granted))
	}
	g := granted[0]
	if g.ActorType != securityaudit.ActorMember || g.ActorID != testUserID || g.WorkspaceID != testWorkspaceID {
		t.Fatalf("unexpected granted row: %+v", g)
	}
	if g.Details["client_id"] != reg.ClientID || g.Details["client_name"] != "Audit MCP Client" || g.Details["grant_id_prefix"] != grantID[:8] {
		t.Fatalf("unexpected granted details: %s", g.RawDetails)
	}
	assertDetailsOmit(t, g, code, verifier, tok.AccessToken, tok.RefreshToken)

	reqRev, revID := auditRequest("DELETE", "/api/oauth/mcp/grants/"+grantID, nil, "203.0.113.81")
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", grantID)
	reqRev = asSessionUser(reqRev.WithContext(context.WithValue(reqRev.Context(), chi.RouteCtxKey, rctx)), testUserID)
	testutil.Call(t, svc.HandleRevokeGrant, reqRev).Want(http.StatusNoContent)
	revoked := singleAuditRow(t, securityaudit.ActionMCPOAuthRevoked, revID)
	if revoked.ActorID != testUserID || revoked.TargetID != grantID || revoked.WorkspaceID != testWorkspaceID || revoked.Details["reason"] != "user_revocation" {
		t.Fatalf("unexpected revoked row: %+v", revoked)
	}
	assertDetailsOmit(t, revoked, tok.AccessToken, tok.RefreshToken)
}

func TestSecurityAuditQoderDaemonToken(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withVCSBox(t)
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM daemon_token WHERE id IN (SELECT token_id FROM cloud_agent_connection WHERE provider='qoder_cloud' AND workspace_id=$1)`, testWorkspaceID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM cloud_agent_connection WHERE provider='qoder_cloud' AND workspace_id=$1`, testWorkspaceID)
	})
	body := map[string]any{"name": "Audit QCA", "base_url": "https://api.qoder.com/api/v1/cloud", "environment_id": "env_test", "qoder_token": "qca-audit-secret"}
	req, reqID := auditRequest("PUT", "/qoder", body, "203.0.113.90")
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", testWorkspaceID)
	req = asSessionUser(req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx)), testUserID)
	req.Header.Set("X-Workspace-ID", testWorkspaceID)
	testutil.Call(t, testHandler.SaveQoderConnection, req).Want(http.StatusOK)

	cfg, _, _, _, err := testHandler.readQoderSettings(context.Background(), testWorkspaceID)
	if err != nil {
		t.Fatalf("read settings: %v", err)
	}
	var tokenID string
	dbfx.QueryRow(t, `SELECT token_id::text FROM cloud_agent_connection WHERE provider='qoder_cloud' AND workspace_id=$1`, testWorkspaceID).Scan(&tokenID)
	row := singleAuditRow(t, securityaudit.ActionDaemonTokenIssued, reqID)
	if row.WorkspaceID != testWorkspaceID || row.ActorID != testUserID || row.TargetID != tokenID || row.Details["daemon_id"] != "qoder-managed-"+testWorkspaceID {
		t.Fatalf("unexpected daemon_token.issued row: %+v", row)
	}
	assertDetailsOmit(t, row, cfg.MulticaToken, "qca-audit-secret")
}
