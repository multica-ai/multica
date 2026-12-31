package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/realtime"
	dbfx "github.com/multica-ai/multica/server/internal/testutil"
)

func TestPublicMCPOAuthLegacyRedirects(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}

	// An older client can have a mix of valid and retired callbacks.
	const valid = "https://例子.example/callback"
	const retired = "https://client.example/callback#"
	const userinfo = "https://legacy-user@client.example/callback"
	clientID := "moc_" + uuid.NewString()
	uris, _ := json.Marshal([]string{valid, retired, userinfo})
	if _, err := testPool.Exec(t.Context(), `
		INSERT INTO mcp_oauth_client (client_id, client_name, redirect_uris)
		VALUES ($1, 'Legacy client', $2)`, clientID, uris); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), "DELETE FROM mcp_oauth_auth_code WHERE client_id = $1", clientID)
		_, _ = testPool.Exec(context.Background(), "DELETE FROM mcp_oauth_client WHERE client_id = $1", clientID)
	})

	for _, tc := range []struct {
		uri  string
		want int
		hint string
	}{
		{retired, http.StatusBadRequest, "trailing #"},
		{userinfo, http.StatusBadRequest, "unsupported"},
		{"https://unregistered.example/callback#", http.StatusBadRequest, "trailing #"},
		{"https://client.example/callback", http.StatusBadRequest, ""},
		{"https://xn--fsqu00a.example/callback", http.StatusBadRequest, ""},
		{valid, http.StatusOK, ""},
	} {
		params := url.Values{"client_id": {clientID}, "redirect_uri": {tc.uri}}
		body, _ := json.Marshal(map[string]string{
			"client_id":             clientID,
			"redirect_uri":          tc.uri,
			"workspace_id":          testWorkspaceID,
			"code_challenge_method": "S256",
			"code_challenge":        strings.Repeat("a", 43),
		})
		for _, req := range []*http.Request{
			httptest.NewRequest(http.MethodGet, "/api/oauth/mcp/client?"+params.Encode(), nil),
			httptest.NewRequest(http.MethodPost, "/api/oauth/mcp/authorize", bytes.NewReader(body)),
		} {
			req.Header.Set("Authorization", "Bearer "+testToken)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			testServer.Config.Handler.ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Errorf("%s for %q returned %d, want %d", req.URL.Path, tc.uri, rec.Code, tc.want)
			}
			if tc.want != http.StatusBadRequest {
				continue
			}
			if rec.Header().Get("Location") != "" || strings.Contains(rec.Body.String(), `"redirect_to"`) {
				t.Errorf("%s returned a redirect for an invalid callback", req.URL.Path)
			}
			var refusal struct{ Code, Error string }
			if err := json.Unmarshal(rec.Body.Bytes(), &refusal); err != nil {
				t.Fatal(err)
			}
			if tc.hint == "" {
				if refusal.Error != "redirect_uri is not allowed for this client" || refusal.Code != "" {
					t.Errorf("unexpected registration mismatch response: %+v", refusal)
				}
				continue
			}
			if refusal.Code != "unsupported_redirect_uri" || !strings.Contains(refusal.Error, tc.hint) ||
				!strings.Contains(refusal.Error, "reconnect") || !strings.Contains(refusal.Error, "register a new client") {
				t.Errorf("%s missing recovery guidance: %+v", req.URL.Path, refusal)
			}
			if strings.Contains(rec.Body.String(), tc.uri) || strings.Contains(rec.Body.String(), valid) {
				t.Errorf("%s disclosed a callback URI", req.URL.Path)
			}
		}
	}
	var unexpected int
	if err := testPool.QueryRow(t.Context(), `
		SELECT count(*) FROM mcp_oauth_auth_code WHERE client_id = $1 AND redirect_uri <> $2`,
		clientID, valid).Scan(&unexpected); err != nil || unexpected != 0 {
		t.Fatalf("unexpected authorization codes: %d, error: %v", unexpected, err)
	}
}

func TestPublicMCPOAuth21AndResourcesEndToEnd(t *testing.T) {
	t.Run("loopback", func(t *testing.T) {
		testPublicMCPOAuthFlow(t, "http://127.0.0.1:54321/callback")
	})
	t.Run("internationalized domain", func(t *testing.T) {
		testPublicMCPOAuthFlow(t, "https://例子.example/callback")
	})
}

func testPublicMCPOAuthFlow(t *testing.T, redirectURI string) {
	if testPool == nil {
		t.Skip("no database connection")
	}

	fx := dbfx.New(testPool, testWorkspaceID, testUserID)
	wsASlug := "mcp-oauth-a-" + uuid.NewString()[:8]
	wsA := fx.Workspace(t, "OAuth Workspace A", wsASlug, dbfx.Cols{"issue_prefix": "MOA"})
	fx.Member(t, wsA, fx.UserID, "owner")

	wsBSlug := "mcp-oauth-b-" + uuid.NewString()[:8]
	wsB := fx.Workspace(t, "OAuth Workspace B", wsBSlug)
	fx.Member(t, wsB, fx.UserID, "owner")

	guestUser := fx.User(t, "OAuth Guest", "oauth-guest-"+uuid.NewString()+"@example.test")
	fx.Member(t, wsA, guestUser, "guest")

	fx.WorkspaceID = wsA
	projA := fx.Project(t, "OAuth Roadmap")
	issueA := fx.Issue(t, "Verify OAuth 2.1 flow", dbfx.Cols{"project_id": projA, "description": "End-to-end verification."})
	docA := fx.Insert(t, "doc", dbfx.Cols{
		"workspace_id":    wsA,
		"title":           "OAuth Design Doc",
		"content":         "## Design\nZero-secret MCP OAuth 2.1.",
		"visibility":      "workspace",
		"created_by_type": "member",
		"created_by_id":   fx.UserID,
		"updated_by_type": "member",
		"updated_by_id":   fx.UserID,
	})

	var issueAIdentifier string
	if err := testPool.QueryRow(context.Background(), `SELECT w.issue_prefix || '-' || i.number FROM issue i JOIN workspace w ON w.id = i.workspace_id WHERE i.id = $1`, issueA).Scan(&issueAIdentifier); err != nil {
		t.Fatalf("read issueA identifier: %v", err)
	}

	t.Setenv("MULTICA_PUBLIC_URL", "https://api.example.test")
	t.Setenv("MULTICA_APP_URL", "https://app.example.test")
	router, _ := NewRouterWithOptions(testPool, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil, RouterOptions{})

	signTestJWT := func(uid, email string) string {
		tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
			"sub":   uid,
			"email": email,
			"exp":   time.Now().Add(time.Hour).Unix(),
		}).SignedString(auth.JWTSecret())
		if err != nil {
			t.Fatalf("sign jwt: %v", err)
		}
		return tok
	}
	ownerJWT := signTestJWT(fx.UserID, "owner@example.test")
	guestJWT := signTestJWT(guestUser, "guest@example.test")

	// 1. Unauthenticated /w/{slug}/mcp returns 401 + RFC 9728 resource_metadata.
	probeReq := httptest.NewRequest(http.MethodPost, "/w/"+wsASlug+"/mcp", strings.NewReader(`{}`))
	probeRec := httptest.NewRecorder()
	router.ServeHTTP(probeRec, probeReq)
	if probeRec.Code != http.StatusUnauthorized {
		t.Fatalf("probe status = %d, want 401", probeRec.Code)
	}
	wwwAuth := probeRec.Header().Get("WWW-Authenticate")
	wantMetaURL := "https://api.example.test/.well-known/oauth-protected-resource/w/" + wsASlug + "/mcp"
	if !strings.Contains(wwwAuth, `resource_metadata="`+wantMetaURL+`"`) {
		t.Fatalf("WWW-Authenticate = %q, missing resource_metadata %q", wwwAuth, wantMetaURL)
	}

	// 2. Discovery endpoints return expected URLs.
	prmReq := httptest.NewRequest(http.MethodGet, "/.well-known/oauth-protected-resource/w/"+wsASlug+"/mcp", nil)
	prmRec := httptest.NewRecorder()
	router.ServeHTTP(prmRec, prmReq)
	if prmRec.Code != http.StatusOK {
		t.Fatalf("protected resource metadata status = %d", prmRec.Code)
	}
	asmReq := httptest.NewRequest(http.MethodGet, "/.well-known/oauth-authorization-server", nil)
	asmRec := httptest.NewRecorder()
	router.ServeHTTP(asmRec, asmReq)
	if asmRec.Code != http.StatusOK || !strings.Contains(asmRec.Body.String(), `"authorization_endpoint":"https://api.example.test/oauth/authorize"`) || !strings.Contains(asmRec.Body.String(), `"authorization_response_iss_parameter_supported":true`) {
		t.Fatalf("unexpected authorization server metadata (%d): %s", asmRec.Code, asmRec.Body.String())
	}
	authzRedirReq := httptest.NewRequest(http.MethodGet, "/oauth/authorize?client_id=moc_demo&state=s1", nil)
	authzRedirRec := httptest.NewRecorder()
	router.ServeHTTP(authzRedirRec, authzRedirReq)
	if authzRedirRec.Code != http.StatusFound || authzRedirRec.Header().Get("Location") != "https://app.example.test/oauth/authorize?client_id=moc_demo&state=s1" {
		t.Fatalf("unexpected /oauth/authorize redirect (%d): %q", authzRedirRec.Code, authzRedirRec.Header().Get("Location"))
	}

	// 3. Dynamic Client Registration (RFC 7591).
	dcrBody, _ := json.Marshal(map[string]any{
		"client_name":                "Cursor Test",
		"redirect_uris":              []string{redirectURI},
		"token_endpoint_auth_method": "none",
	})
	dcrReq := httptest.NewRequest(http.MethodPost, "/oauth/register", bytes.NewReader(dcrBody))
	dcrReq.Header.Set("Content-Type", "application/json")
	dcrRec := httptest.NewRecorder()
	router.ServeHTTP(dcrRec, dcrReq)
	if dcrRec.Code != http.StatusCreated {
		t.Fatalf("DCR status = %d, body = %s", dcrRec.Code, dcrRec.Body.String())
	}
	var registered struct {
		ClientID   string `json:"client_id"`
		ClientName string `json:"client_name"`
	}
	if err := json.Unmarshal(dcrRec.Body.Bytes(), &registered); err != nil || !strings.HasPrefix(registered.ClientID, "moc_") {
		t.Fatalf("unexpected DCR payload: %s", dcrRec.Body.String())
	}
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM mcp_oauth_client WHERE client_id = $1`, registered.ClientID)
	})

	// 4. Authenticated human loads client info for /oauth/authorize.
	resourceURL := "https://api.example.test/w/" + wsASlug + "/mcp"
	infoURL := "/api/oauth/mcp/client?client_id=" + url.QueryEscape(registered.ClientID) +
		"&redirect_uri=" + url.QueryEscape(redirectURI) +
		"&resource=" + url.QueryEscape(resourceURL)
	infoReq := httptest.NewRequest(http.MethodGet, infoURL, nil)
	infoReq.Header.Set("Authorization", "Bearer "+ownerJWT)
	infoRec := httptest.NewRecorder()
	router.ServeHTTP(infoRec, infoReq)
	if infoRec.Code != http.StatusOK {
		t.Fatalf("client info status = %d, body = %s", infoRec.Code, infoRec.Body.String())
	}
	var clientInfo struct {
		LockedWorkspaceSlug string `json:"locked_workspace_slug"`
		ClientName          string `json:"client_name"`
	}
	_ = json.Unmarshal(infoRec.Body.Bytes(), &clientInfo)
	if clientInfo.LockedWorkspaceSlug != wsASlug {
		t.Fatalf("locked_workspace_slug = %q, want %q", clientInfo.LockedWorkspaceSlug, wsASlug)
	}

	// PKCE pair.
	verifier := "pkce_verifier_with_high_entropy_0123456789abcdefghijklmnopqrstuvwxyz"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	authorizeWith := func(jwtToken, wsID, resURL, access string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{
			"client_id":             registered.ClientID,
			"redirect_uri":          redirectURI,
			"code_challenge":        challenge,
			"code_challenge_method": "S256",
			"state":                 "st-123",
			"workspace_id":          wsID,
			"access":                access,
			"resource":              resURL,
		})
		req := httptest.NewRequest(http.MethodPost, "/api/oauth/mcp/authorize", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer "+jwtToken)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Guest must be rejected.
	if rec := authorizeWith(guestJWT, wsA, resourceURL, "ro"); rec.Code != http.StatusForbidden {
		t.Fatalf("guest authorize status = %d, want 403 (%s)", rec.Code, rec.Body.String())
	}

	// Workspace-bound full-access PAT (bound to wsA) must NOT be able to
	// authorize OAuth grants for wsB (or any workspace) or list OAuth grants.
	wsABoundFullPAT := mintScopedPATDirect(t, fx.UserID, []string{auth.PATScopeFull}, wsA)
	if rec := authorizeWith(wsABoundFullPAT, wsB, "", "rw"); rec.Code != http.StatusForbidden {
		t.Fatalf("workspace-bound PAT cross-workspace authorize status = %d, want 403 (%s)", rec.Code, rec.Body.String())
	}
	patGrantsReq := httptest.NewRequest(http.MethodGet, "/api/oauth/mcp/grants", nil)
	patGrantsReq.Header.Set("Authorization", "Bearer "+wsABoundFullPAT)
	patGrantsRec := httptest.NewRecorder()
	router.ServeHTTP(patGrantsRec, patGrantsReq)
	if patGrantsRec.Code != http.StatusForbidden {
		t.Fatalf("workspace-bound PAT list grants status = %d, want 403 (%s)", patGrantsRec.Code, patGrantsRec.Body.String())
	}

	// Mismatched workspace vs locked resource must be rejected.
	if rec := authorizeWith(ownerJWT, wsB, resourceURL, "rw"); rec.Code != http.StatusBadRequest {
		t.Fatalf("mismatched workspace authorize status = %d, want 400 (%s)", rec.Code, rec.Body.String())
	}

	// Owner approves wsA with read+write.
	authRec := authorizeWith(ownerJWT, wsA, resourceURL, "rw")
	if authRec.Code != http.StatusOK {
		t.Fatalf("owner authorize status = %d, body = %s", authRec.Code, authRec.Body.String())
	}
	var authResp struct {
		RedirectTo string `json:"redirect_to"`
	}
	_ = json.Unmarshal(authRec.Body.Bytes(), &authResp)
	parsedRedirect, err := url.Parse(authResp.RedirectTo)
	if err != nil {
		t.Fatalf("parse redirect_to: %v", err)
	}
	if parsedRedirect.Scheme+"://"+parsedRedirect.Host+parsedRedirect.Path != redirectURI {
		t.Fatalf("callback did not preserve registered destination %q", redirectURI)
	}
	code := parsedRedirect.Query().Get("code")
	if !strings.HasPrefix(code, "mocd_") || parsedRedirect.Query().Get("state") != "st-123" {
		t.Fatalf("unexpected callback URL: %s", authResp.RedirectTo)
	}

	// 5. Exchange auth code for access + refresh tokens.
	exchange := func(form url.Values) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/oauth/token", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Valid exchange.
	tokRec := exchange(url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"client_id":     {registered.ClientID},
		"code_verifier": {verifier},
		"resource":      {resourceURL},
	})
	if tokRec.Code != http.StatusOK {
		t.Fatalf("token exchange status = %d, body = %s", tokRec.Code, tokRec.Body.String())
	}
	var tokResp struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		TokenType    string `json:"token_type"`
		ExpiresIn    int    `json:"expires_in"`
		Scope        string `json:"scope"`
	}
	_ = json.Unmarshal(tokRec.Body.Bytes(), &tokResp)
	if !strings.HasPrefix(tokResp.AccessToken, "moa_") || !strings.HasPrefix(tokResp.RefreshToken, "mor_") {
		t.Fatalf("unexpected token response: %s", tokRec.Body.String())
	}

	// Replaying consumed auth code must fail.
	if replayRec := exchange(url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {redirectURI},
		"client_id":     {registered.ClientID},
		"code_verifier": {verifier},
	}); replayRec.Code != http.StatusBadRequest {
		t.Fatalf("replayed code status = %d, want 400", replayRec.Code)
	}

	// 6. Access token isolation: rejected on regular REST routes, works on MCP + Resources!
	restReq := httptest.NewRequest(http.MethodGet, "/api/issues", nil)
	restReq.Header.Set("Authorization", "Bearer "+tokResp.AccessToken)
	restReq.Header.Set("X-Workspace-ID", wsA)
	restRec := httptest.NewRecorder()
	router.ServeHTTP(restRec, restReq)
	if restRec.Code != http.StatusUnauthorized {
		t.Fatalf("moa_ on REST /api/issues status = %d, want 401", restRec.Code)
	}

	callRawMCP := func(token, path string, rpc map[string]any) (int, map[string]any) {
		raw, _ := json.Marshal(rpc)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		var out map[string]any
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	// List & read MCP Resources using OAuth access token.
	status, listRes := callRawMCP(tokResp.AccessToken, "/w/"+wsASlug+"/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "resources/list",
	})
	if status != http.StatusOK || listRes["error"] != nil {
		t.Fatalf("resources/list failed (%d): %v", status, listRes)
	}

	for _, tc := range []struct {
		uri  string
		want string
	}{
		{"multica://w/" + wsASlug + "/issues/" + issueAIdentifier, "Verify OAuth 2.1 flow"},
		{"multica://w/" + wsASlug + "/docs/" + docA, "Zero-secret MCP OAuth 2.1."},
		{"multica://w/" + wsASlug + "/projects/" + projA, "OAuth Roadmap"},
	} {
		code, res := callRawMCP(tokResp.AccessToken, "/w/"+wsASlug+"/mcp", map[string]any{
			"jsonrpc": "2.0", "id": 2, "method": "resources/read",
			"params": map[string]any{"uri": tc.uri},
		})
		if code != http.StatusOK || res["error"] != nil {
			t.Fatalf("resources/read %s failed (%d): %v", tc.uri, code, res)
		}
		raw, _ := json.Marshal(res)
		if !strings.Contains(string(raw), tc.want) {
			t.Fatalf("resources/read %s missing %q: %s", tc.uri, tc.want, string(raw))
		}
	}

	// Cross-workspace resource read must be rejected.
	_, crossRes := callRawMCP(tokResp.AccessToken, "/w/"+wsASlug+"/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "resources/read",
		"params": map[string]any{"uri": "multica://w/" + wsBSlug + "/issues/OTH-1"},
	})
	if crossRes["error"] == nil {
		t.Fatalf("expected cross-workspace resource read error, got %v", crossRes)
	}

	// 7. Refresh token rotation + reuse detection.
	refRec := exchange(url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {tokResp.RefreshToken},
		"client_id":     {registered.ClientID},
	})
	if refRec.Code != http.StatusOK {
		t.Fatalf("refresh token status = %d, body = %s", refRec.Code, refRec.Body.String())
	}
	var refreshed struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
	}
	_ = json.Unmarshal(refRec.Body.Bytes(), &refreshed)
	if refreshed.AccessToken == tokResp.AccessToken || refreshed.RefreshToken == tokResp.RefreshToken {
		t.Fatal("refresh did not rotate tokens")
	}

	// Replaying the old refresh token must revoke the entire grant family!
	reuseRec := exchange(url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {tokResp.RefreshToken},
		"client_id":     {registered.ClientID},
	})
	if reuseRec.Code != http.StatusBadRequest {
		t.Fatalf("reused refresh token status = %d, want 400", reuseRec.Code)
	}
	// Newly issued access token must now immediately fail with 401!
	revokedStatus, _ := callRawMCP(refreshed.AccessToken, "/w/"+wsASlug+"/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 4, "method": "ping",
	})
	if revokedStatus != http.StatusUnauthorized {
		t.Fatalf("access token after reuse-detection revocation status = %d, want 401", revokedStatus)
	}

	// 8. Re-authorize, list grants via /api/oauth/mcp/grants, and revoke via DELETE.
	authRec2 := authorizeWith(ownerJWT, wsA, resourceURL, "ro")
	var authResp2 struct {
		RedirectTo string `json:"redirect_to"`
	}
	_ = json.Unmarshal(authRec2.Body.Bytes(), &authResp2)
	parsedRedirect2, _ := url.Parse(authResp2.RedirectTo)
	tokRec2 := exchange(url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {parsedRedirect2.Query().Get("code")},
		"redirect_uri":  {redirectURI},
		"client_id":     {registered.ClientID},
		"code_verifier": {verifier},
	})
	var tokResp2 struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(tokRec2.Body.Bytes(), &tokResp2)

	listGrantsReq := httptest.NewRequest(http.MethodGet, "/api/oauth/mcp/grants", nil)
	listGrantsReq.Header.Set("Authorization", "Bearer "+ownerJWT)
	listGrantsRec := httptest.NewRecorder()
	router.ServeHTTP(listGrantsRec, listGrantsReq)
	if listGrantsRec.Code != http.StatusOK {
		t.Fatalf("list grants status = %d, body = %s", listGrantsRec.Code, listGrantsRec.Body.String())
	}
	var grants []struct {
		ID         string   `json:"id"`
		ClientName string   `json:"client_name"`
		Scopes     []string `json:"scopes"`
	}
	_ = json.Unmarshal(listGrantsRec.Body.Bytes(), &grants)
	if len(grants) == 0 || grants[0].ClientName != "Cursor Test" {
		t.Fatalf("expected active Cursor Test grant, got %s", listGrantsRec.Body.String())
	}

	delReq := httptest.NewRequest(http.MethodDelete, "/api/oauth/mcp/grants/"+grants[0].ID, nil)
	delReq.Header.Set("Authorization", "Bearer "+ownerJWT)
	delRec := httptest.NewRecorder()
	router.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusNoContent {
		t.Fatalf("revoke grant status = %d, want 204 (%s)", delRec.Code, delRec.Body.String())
	}

	afterDelStatus, _ := callRawMCP(tokResp2.AccessToken, "/w/"+wsASlug+"/mcp", map[string]any{
		"jsonrpc": "2.0", "id": 5, "method": "ping",
	})
	if afterDelStatus != http.StatusUnauthorized {
		t.Fatalf("access token after user grant disconnect status = %d, want 401", afterDelStatus)
	}
}

func TestPublicMCPAuditLogsEndToEnd(t *testing.T) {
	if testPool == nil {
		t.Skip("no database connection")
	}

	fx := dbfx.New(testPool, testWorkspaceID, testUserID)
	wsSlug := "mcp-audit-" + uuid.NewString()[:8]
	wsID := fx.Workspace(t, "Audit Workspace", wsSlug, dbfx.Cols{"issue_prefix": "AUD"})
	fx.Member(t, wsID, fx.UserID, "owner")

	memberUser := fx.User(t, "Audit Member", "audit-member-"+uuid.NewString()+"@example.test")
	fx.Member(t, wsID, memberUser, "member")

	outsiderUser := fx.User(t, "Audit Outsider", "audit-outsider-"+uuid.NewString()+"@example.test")

	fx.WorkspaceID = wsID
	issueID := fx.Issue(t, "Audit target issue")
	var issueIdentifier string
	if err := testPool.QueryRow(context.Background(), `SELECT w.issue_prefix || '-' || i.number FROM issue i JOIN workspace w ON w.id = i.workspace_id WHERE i.id = $1`, issueID).Scan(&issueIdentifier); err != nil {
		t.Fatalf("read issue identifier: %v", err)
	}

	t.Setenv("MULTICA_PUBLIC_URL", "https://api.example.test")
	t.Setenv("MULTICA_APP_URL", "https://app.example.test")
	router, _ := NewRouterWithOptions(testPool, realtime.NewHub(), events.New(), analytics.NoopClient{}, nil, RouterOptions{})

	signJWT := func(uid, email string) string {
		tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
			"sub":   uid,
			"email": email,
			"exp":   time.Now().Add(time.Hour).Unix(),
		}).SignedString(auth.JWTSecret())
		if err != nil {
			t.Fatalf("sign jwt: %v", err)
		}
		return tok
	}
	ownerJWT := signJWT(fx.UserID, "owner@example.test")
	memberJWT := signJWT(memberUser, "member@example.test")
	outsiderJWT := signJWT(outsiderUser, "outsider@example.test")

	// 1. Register an arbitrary RFC 8252 custom scheme client (OpenCode).
	dcrBody, _ := json.Marshal(map[string]any{
		"client_name":                "OpenCode",
		"redirect_uris":              []string{"opencode://oauth/callback"},
		"token_endpoint_auth_method": "none",
	})
	dcrReq := httptest.NewRequest(http.MethodPost, "/oauth/register", bytes.NewReader(dcrBody))
	dcrReq.Header.Set("Content-Type", "application/json")
	dcrRec := httptest.NewRecorder()
	router.ServeHTTP(dcrRec, dcrReq)
	if dcrRec.Code != http.StatusCreated {
		t.Fatalf("OpenCode DCR status = %d, body = %s", dcrRec.Code, dcrRec.Body.String())
	}
	var registered struct {
		ClientID string `json:"client_id"`
	}
	_ = json.Unmarshal(dcrRec.Body.Bytes(), &registered)
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM mcp_oauth_client WHERE client_id = $1`, registered.ClientID)
	})

	// 2. Execute MCP calls for owner (read-only PAT: 1 ok + 1 scope_denied) and member (rw PAT: 1 resource read ok).
	ownerPAT := mintNamedScopedPATDirect(t, fx.UserID, "owner-client", []string{auth.PATScopeMCPRead}, wsID)
	memberPAT := mintNamedScopedPATDirect(t, memberUser, "member-client", []string{auth.PATScopeMCPRead, auth.PATScopeMCPWrite}, wsID)

	callMCP := func(token, clientHeader string, payload map[string]any) {
		t.Helper()
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, "/w/"+wsSlug+"/mcp", bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		if clientHeader != "" {
			req.Header.Set("X-MCP-Client", clientHeader)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("MCP status = %d, body = %s", rec.Code, rec.Body.String())
		}
	}

	callMCP(ownerPAT, "", map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "tools/call",
		"params": map[string]any{"name": "list_issues", "arguments": map[string]any{}},
	})
	callMCP(ownerPAT, "", map[string]any{
		"jsonrpc": "2.0", "id": 2, "method": "tools/call",
		"params": map[string]any{"name": "create_issue", "arguments": map[string]any{"title": "Blocked"}},
	})
	callMCP(memberPAT, "", map[string]any{
		"jsonrpc": "2.0", "id": 3, "method": "resources/read",
		"params": map[string]any{"uri": "multica://w/" + wsSlug + "/issues/" + issueIdentifier},
	})

	getLogs := func(jwtToken, query string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/mcp/logs"+query, nil)
		req.Header.Set("Authorization", "Bearer "+jwtToken)
		req.Header.Set("X-Workspace-ID", wsID)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Another workspace has a log for the same user. Neither scope should
	// include it in this workspace's rows or client options.
	otherWS := fx.Workspace(t, "Other audit workspace", "other-"+uuid.NewString()[:8])
	fx.Exec(t, `INSERT INTO mcp_call_log (id, workspace_id, user_id, token_name, tool_name, action_kind, status)
 VALUES (gen_random_uuid(),$1,$2,'other-client','get_issue','read','ok')`, otherWS, fx.UserID)
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), "DELETE FROM mcp_call_log WHERE workspace_id=$1", otherWS)
	})

	// 3. Owner scope=me sees own 2 calls and can_view_workspace=true.
	meRec := getLogs(ownerJWT, "?scope=me")
	if meRec.Code != http.StatusOK {
		t.Fatalf("owner scope=me status = %d, body = %s", meRec.Code, meRec.Body.String())
	}
	var meResp handler.ListMCPCallLogsResponse
	_ = json.Unmarshal(meRec.Body.Bytes(), &meResp)
	if !meResp.CanViewWorkspace || len(meResp.Logs) != 2 || !reflect.DeepEqual(meResp.Clients, []string{"owner-client"}) {
		t.Fatalf("unexpected owner scope=me response: %+v", meResp)
	}

	// 4. Owner scope=workspace sees all 3 calls (including member's resources/read),
	//    supports status filter & keyset cursor pagination.
	wsRec := getLogs(ownerJWT, "?scope=workspace&limit=2")
	if wsRec.Code != http.StatusOK {
		t.Fatalf("owner scope=workspace status = %d, body = %s", wsRec.Code, wsRec.Body.String())
	}
	var wsResp handler.ListMCPCallLogsResponse
	_ = json.Unmarshal(wsRec.Body.Bytes(), &wsResp)
	if len(wsResp.Logs) != 2 || !wsResp.HasMore || wsResp.NextCursor == "" {
		t.Fatalf("unexpected owner scope=workspace page 1: %+v", wsResp)
	}

	page2 := "?scope=workspace&limit=2&before=" + url.QueryEscape(wsResp.NextCursor)
	wsPage2Rec := getLogs(ownerJWT, page2)
	var wsPage2 handler.ListMCPCallLogsResponse
	_ = json.Unmarshal(wsPage2Rec.Body.Bytes(), &wsPage2)
	if len(wsPage2.Logs) != 1 || wsPage2.HasMore {
		t.Fatalf("unexpected owner scope=workspace page 2: %+v", wsPage2)
	}

	wantClients := []string{"member-client", "owner-client"}
	if !reflect.DeepEqual(wsResp.Clients, wantClients) || !reflect.DeepEqual(wsPage2.Clients, wantClients) {
		t.Fatalf("default requests must include workspace clients on both pages: %v, %v", wsResp.Clients, wsPage2.Clients)
	}
	admin := fx.User(t, "Audit Admin", "audit-admin-"+uuid.NewString()+"@example.test")
	fx.Member(t, wsID, admin, "admin")
	adminJWT := signJWT(admin, "admin@example.test")
	// An opt-out only changes the clients array. A cursor grants no access.
	leanPage := page2 + "&include_clients=false"
	wsPage2.Clients = []string{}
	for _, token := range []string{ownerJWT, adminJWT} {
		rec := getLogs(token, leanPage)
		var got handler.ListMCPCallLogsResponse
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &got) != nil || !reflect.DeepEqual(got, wsPage2) {
			t.Fatalf("unexpected workspace page without clients: %d %s", rec.Code, rec.Body)
		}
	}
	if rec := getLogs(memberJWT, leanPage); rec.Code != http.StatusForbidden {
		t.Fatalf("member workspace pagination returned %d, want 403", rec.Code)
	}
	if rec := getLogs(outsiderJWT, leanPage); rec.Code != http.StatusNotFound {
		t.Fatalf("outsider pagination returned %d, want 404", rec.Code)
	}

	deniedRec := getLogs(ownerJWT, "?scope=workspace&status=denied")
	var deniedResp handler.ListMCPCallLogsResponse
	_ = json.Unmarshal(deniedRec.Body.Bytes(), &deniedResp)
	if len(deniedResp.Logs) != 1 || deniedResp.Logs[0].ToolName != "create_issue" {
		t.Fatalf("unexpected status=denied filter: %+v", deniedResp)
	}

	// 5. Regular member can read scope=me (1 item: resources/read) with can_view_workspace=false,
	//    but scope=workspace MUST return 403.
	memberMeRec := getLogs(memberJWT, "?scope=me")
	if memberMeRec.Code != http.StatusOK {
		t.Fatalf("member scope=me status = %d, body = %s", memberMeRec.Code, memberMeRec.Body.String())
	}
	var memberMeResp handler.ListMCPCallLogsResponse
	_ = json.Unmarshal(memberMeRec.Body.Bytes(), &memberMeResp)
	if memberMeResp.CanViewWorkspace || len(memberMeResp.Logs) != 1 || memberMeResp.Logs[0].ToolName != "resources/read" || !reflect.DeepEqual(memberMeResp.Clients, []string{"member-client"}) {
		t.Fatalf("unexpected member scope=me: %+v", memberMeResp)
	}
	memberPage := getLogs(memberJWT, "?scope=me&include_clients=false")
	memberMeResp.Clients = []string{}
	var memberLean handler.ListMCPCallLogsResponse
	if memberPage.Code != http.StatusOK || json.Unmarshal(memberPage.Body.Bytes(), &memberLean) != nil || !reflect.DeepEqual(memberLean, memberMeResp) {
		t.Fatalf("unexpected member response without clients: %d %s", memberPage.Code, memberPage.Body)
	}
	if rec := getLogs(ownerPAT, leanPage); rec.Code != http.StatusForbidden {
		t.Fatalf("mcp-only PAT pagination returned %d, want 403", rec.Code)
	}
	if rec := getLogs(memberJWT, "?scope=workspace"); rec.Code != http.StatusForbidden {
		t.Fatalf("member scope=workspace status = %d, want 403", rec.Code)
	}

	// 6. Outsider and MCP-only PAT must be rejected on logs read API, and an
	//    outsider with an unbound PAT probing /w/{wsSlug}/mcp or /mcp with
	//    X-Workspace-ID must NOT inject any log rows into wsID.
	if rec := getLogs(outsiderJWT, "?scope=me"); rec.Code != http.StatusNotFound {
		t.Fatalf("outsider status = %d, want 404", rec.Code)
	}
	if rec := getLogs(ownerPAT, "?scope=me"); rec.Code != http.StatusForbidden {
		t.Fatalf("mcp-only PAT status = %d, want 403", rec.Code)
	}

	outsiderUnboundPAT := mintScopedPATDirect(t, outsiderUser, []string{auth.PATScopeMCPRead}, "")
	callMCP(outsiderUnboundPAT, "EvilSpoofClient", map[string]any{
		"jsonrpc": "2.0", "id": 10, "method": "tools/call",
		"params": map[string]any{"name": "create_issue", "arguments": map[string]any{"title": "Injected"}},
	})
	callMCP(outsiderUnboundPAT, "EvilSpoofClient", map[string]any{
		"jsonrpc": "2.0", "id": 11, "method": "tools/call",
		"params": map[string]any{"name": "nonexistent_tool", "arguments": map[string]any{}},
	})
	rootProbeBody, _ := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": 12, "method": "tools/call",
		"params": map[string]any{"name": "create_issue", "arguments": map[string]any{"workspace": wsID}},
	})
	rootProbeReq := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(rootProbeBody))
	rootProbeReq.Header.Set("Authorization", "Bearer "+outsiderUnboundPAT)
	rootProbeReq.Header.Set("Content-Type", "application/json")
	rootProbeReq.Header.Set("X-Workspace-ID", wsID)
	rootProbeReq.Header.Set("X-MCP-Client", "EvilSpoofClient")
	rootProbeRec := httptest.NewRecorder()
	router.ServeHTTP(rootProbeRec, rootProbeReq)
	if rootProbeRec.Code != http.StatusOK {
		t.Fatalf("outsider root /mcp status = %d, body = %s", rootProbeRec.Code, rootProbeRec.Body.String())
	}

	var injectedCount int64
	if err := testPool.QueryRow(context.Background(), `SELECT COUNT(*) FROM mcp_call_log WHERE workspace_id = $1 AND user_id = $2`, wsID, outsiderUser).Scan(&injectedCount); err != nil {
		t.Fatalf("query injected log count: %v", err)
	}
	if injectedCount != 0 {
		t.Fatalf("outsider injected %d mcp_call_log rows into victim workspace, want 0", injectedCount)
	}
}
