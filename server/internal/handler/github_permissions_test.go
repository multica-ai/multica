package handler

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

func TestManagedAgentTokenPermissions_IncludesWorkflowsWhenGranted(t *testing.T) {
	granted := map[string]string{
		"contents":      "write",
		"pull_requests": "write",
		"metadata":      "read",
		"issues":        "write",
		"actions":       "write",
		"workflows":     "write",
		"checks":        "read",
		"statuses":      "read",
	}
	got := repositoryTokenPermissionsFor(managedAgentTokenOptionalPermissions, granted)
	if got["workflows"] != "write" {
		t.Fatalf("workflows permission = %q, want write (full map: %v)", got["workflows"], got)
	}
	if got["actions"] != "write" || got["issues"] != "write" || got["checks"] != "read" || got["statuses"] != "read" {
		t.Fatalf("unexpected permissions map: %v", got)
	}

	// Older installations without Workflows degrade smoothly without requesting it.
	delete(granted, "workflows")
	degraded := repositoryTokenPermissionsFor(managedAgentTokenOptionalPermissions, granted)
	if _, exists := degraded["workflows"]; exists {
		t.Fatalf("expected workflows to be omitted when installation has not granted it, got %v", degraded)
	}
}

func TestMissingPermissionsForMode(t *testing.T) {
	allBot := map[string]string{
		"contents":      "write",
		"pull_requests": "write",
		"workflows":     "write",
		"actions":       "write",
		"issues":        "write",
		"checks":        "read",
		"statuses":      "read",
	}
	if got := missingPermissionsForMode(AgentGitIdentityModeBot, allBot); len(got) != 0 {
		t.Fatalf("allBot missing = %v, want empty", got)
	}

	missingWorkflows := map[string]string{
		"contents":      "write",
		"pull_requests": "write",
		"actions":       "write",
		"issues":        "write",
		"checks":        "read",
		"statuses":      "read",
	}
	want := []string{"workflows"}
	if got := missingPermissionsForMode(AgentGitIdentityModeBot, missingWorkflows); !reflect.DeepEqual(got, want) {
		t.Fatalf("missingWorkflows = %v, want %v", got, want)
	}

	// Host compatibility mode does not nag about write-only Managed Bot permissions.
	readOnly := map[string]string{
		"pull_requests": "read",
		"checks":        "read",
		"statuses":      "read",
	}
	if got := missingPermissionsForMode(AgentGitIdentityModeHost, readOnly); len(got) != 0 {
		t.Fatalf("host mode readOnly missing = %v, want empty", got)
	}
}

func TestGitHubInstallOAuthState_RoundTripAndDisjoint(t *testing.T) {
	t.Setenv("GITHUB_WEBHOOK_SECRET", "test-webhook-secret")
	connID := fmt.Sprintf("desktop-%d-abcdef123456", time.Now().Unix())
	wsID := "11111111-1111-1111-1111-111111111111"

	state, err := signGitHubInstallOAuthState(wsID, 987654, connID)
	if err != nil {
		t.Fatalf("signGitHubInstallOAuthState: %v", err)
	}

	gotWS, gotInst, gotConn, ok := verifyGitHubInstallOAuthState(state)
	if !ok || gotWS != wsID || gotInst != 987654 || gotConn != connID {
		t.Fatalf("verifyGitHubInstallOAuthState = (%q, %d, %q, %v), want (%q, 987654, %q, true)", gotWS, gotInst, gotConn, ok, wsID, connID)
	}

	// Disjoint from workspace connect state and personal user identity state.
	if _, _, ok := verifyGitHubState(state); ok {
		t.Fatal("install-oauth state must not verify as regular workspace state")
	}
	if _, _, _, ok := verifyGitHubUserIdentityState(state); ok {
		t.Fatal("install-oauth state must not verify as user identity state")
	}

	// Tampering fails verification.
	if _, _, _, ok := verifyGitHubInstallOAuthState(state + "0"); ok {
		t.Fatal("tampered state must fail verification")
	}

	// Expired connection timestamp fails verification.
	oldConnID := fmt.Sprintf("%d-abcdef123456", time.Now().Add(-30*time.Minute).Unix())
	expired, err := signGitHubInstallOAuthState(wsID, 987654, oldConnID)
	if err != nil {
		t.Fatalf("sign expired state: %v", err)
	}
	if _, _, _, ok := verifyGitHubInstallOAuthState(expired); ok {
		t.Fatal("expired install-oauth state must fail verification")
	}
}

func TestGitHubBindExistingFlow_ZeroOneMultipleAndAdminCheck(t *testing.T) {
	if testHandler == nil {
		t.Skip("handler test fixture not initialized (no DB?)")
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate rsa key: %v", err)
	}
	pemKey := string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rsaKey)}))

	t.Setenv("GITHUB_APP_SLUG", "multica-test-app")
	t.Setenv("GITHUB_APP_ID", "12345")
	t.Setenv("GITHUB_APP_PRIVATE_KEY", pemKey)
	t.Setenv("GITHUB_WEBHOOK_SECRET", "bind-existing-secret")
	t.Setenv("GITHUB_APP_CLIENT_ID", "Iv1.existingclient")
	t.Setenv("GITHUB_APP_CLIENT_SECRET", "existing-client-secret")
	t.Setenv("FRONTEND_ORIGIN", "https://app.multica.test")

	var installationsPayload []map[string]any
	var adminByInstall = map[int64]bool{}
	var statusByInstall = map[int64]int{}
	mockGH := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/login/oauth/access_token":
			_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "ghu_mock_user_token"})
		case r.URL.Path == "/user":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": 5001, "login": "alice"})
		case r.URL.Path == "/user/installations":
			_ = json.NewEncoder(w).Encode(map[string]any{"installations": installationsPayload})
		case strings.HasPrefix(r.URL.Path, "/user/installations/") && strings.HasSuffix(r.URL.Path, "/repositories"):
			parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
			var instID int64
			_, _ = fmt.Sscanf(parts[2], "%d", &instID)
			if code := statusByInstall[instID]; code != 0 {
				http.Error(w, "upstream unavailable", code)
				return
			}
			isAdmin := adminByInstall[instID]
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total_count": 1,
				"repositories": []map[string]any{{
					"id":          instID,
					"permissions": map[string]bool{"admin": isAdmin},
				}},
			})
		case strings.HasPrefix(r.URL.Path, "/app/installations/") && strings.HasSuffix(r.URL.Path, "/access_tokens") && r.Method == http.MethodPost:
			parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"token": "ghs_read_" + parts[2],
			})
		case r.URL.Path == "/installation/repositories":
			tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			var instID int64
			_, _ = fmt.Sscanf(strings.TrimPrefix(tok, "ghs_read_"), "%d", &instID)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"total_count":  1,
				"repositories": []map[string]any{{"id": instID}},
			})
		case r.URL.Path == "/installation/token" && r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		case strings.HasPrefix(r.URL.Path, "/app/installations/"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"account": map[string]any{"login": "acme-org", "type": "Organization"},
			})
		case strings.HasPrefix(r.URL.Path, "/applications/") && r.Method == http.MethodDelete:
			w.WriteHeader(http.StatusNoContent)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(mockGH.Close)

	prevAPI, prevOAuth := githubAPIBase, githubOAuthBase
	githubAPIBase, githubOAuthBase = mockGH.URL, mockGH.URL
	t.Cleanup(func() {
		githubAPIBase, githubOAuthBase = prevAPI, prevOAuth
	})

	// Clean any pre-existing installations on a fresh workspace so all 3 cases
	// (0, 1, >1 unbound installations) are tested cleanly.
	ws := createTestWorkspaceForBindExisting(t)

	// 1. First-time Connect (NO mode param, 0 installations bound) automatically
	// uses the existing-install OAuth flow (#6280) and preserves desktop connection_id.
	connectReq := withURLParam(newRequest(http.MethodGet, "/api/workspaces/"+ws+"/github/connect?desktop=1", nil), "id", ws)
	cw := testutil.Call(t, testHandler.GitHubConnect, connectReq).Want(http.StatusOK)
	var connectResp GitHubConnectResponse
	if err := json.NewDecoder(cw.Body).Decode(&connectResp); err != nil {
		t.Fatalf("decode connect response: %v", err)
	}
	if !connectResp.Configured || !strings.Contains(connectResp.URL, "/login/oauth/authorize?") || !strings.HasPrefix(connectResp.ConnectionID, "desktop-") {
		t.Fatalf("unexpected first-connect response: %+v", connectResp)
	}
	parsedConnect, err := url.Parse(connectResp.URL)
	if err != nil {
		t.Fatalf("parse connect URL: %v", err)
	}
	state := parsedConnect.Query().Get("state")
	if gotWS, gotConn, ok := verifyGitHubBindExistingState(state); !ok || gotWS != ws || gotConn != connectResp.ConnectionID {
		t.Fatalf("verifyGitHubBindExistingState = (%q, %q, %v), want (%q, %q, true)", gotWS, gotConn, ok, ws, connectResp.ConnectionID)
	}

	// 1a. Explicit mode=install on a 0-installation workspace goes straight to
	// GitHub's install page (even when the user already has a personal
	// installation), leaving the workspace at 0 bindings until org installation
	// completes and preserving desktop connection_id.
	installNewReq := withURLParam(newRequest(http.MethodGet, "/api/workspaces/"+ws+"/github/connect?mode=install&desktop=1", nil), "id", ws)
	inw := testutil.Call(t, testHandler.GitHubConnect, installNewReq).Want(http.StatusOK)
	var installNewResp GitHubConnectResponse
	if err := json.NewDecoder(inw.Body).Decode(&installNewResp); err != nil {
		t.Fatalf("decode mode=install response: %v", err)
	}
	if !installNewResp.Configured || !strings.Contains(installNewResp.URL, "https://github.com/apps/multica-test-app/installations/new?state=") || !strings.HasPrefix(installNewResp.ConnectionID, "desktop-") {
		t.Fatalf("unexpected mode=install response: %+v", installNewResp)
	}
	parsedInstallNew, err := url.Parse(installNewResp.URL)
	if err != nil {
		t.Fatalf("parse mode=install URL: %v", err)
	}
	if gotWS, gotConn, ok := verifyGitHubState(parsedInstallNew.Query().Get("state")); !ok || gotWS != ws || gotConn != installNewResp.ConnectionID {
		t.Fatalf("mode=install desktop state = (%q, %q, %v), want (%q, %q, true)", gotWS, gotConn, ok, ws, installNewResp.ConnectionID)
	}
	if rowsBefore, err := testHandler.Queries.ListGitHubInstallationsByWorkspace(context.Background(), parseUUID(ws)); err != nil || len(rowsBefore) != 0 {
		t.Fatalf("expected 0 installations bound before org install completes, got %+v (err=%v)", rowsBefore, err)
	}

	// 1b. Incomplete org verification (HTTP 503 on org repo check while personal
	// install passes) MUST abort with verification_failed and NEVER auto-bind
	// the remaining personal installation.
	installationsPayload = []map[string]any{
		{"id": 910002, "account": map[string]any{"id": 5001, "login": "alice", "type": "User"}},
		{"id": 910099, "account": map[string]any{"id": 8099, "login": "flaky-org", "type": "Organization"}},
	}
	statusByInstall[910099] = http.StatusServiceUnavailable
	cb503 := httptest.NewRequest(http.MethodGet, "/api/github/setup?code=code-503&state="+url.QueryEscape(state), nil)
	rec503 := httptest.NewRecorder()
	testHandler.GitHubSetupCallback(rec503, cb503)
	if rec503.Code != http.StatusFound || !strings.Contains(rec503.Header().Get("Location"), "github_error=verification_failed") {
		t.Fatalf("503 incomplete verification response = (%d, %q), want verification_failed redirect", rec503.Code, rec503.Header().Get("Location"))
	}
	if rows503, err := testHandler.Queries.ListGitHubInstallationsByWorkspace(context.Background(), parseUUID(ws)); err != nil || len(rows503) != 0 {
		t.Fatalf("expected 0 installations bound after 503 org check, got %+v (err=%v)", rows503, err)
	}
	delete(statusByInstall, 910099)

	// 2. 0 manageable installations (including a confirmed non-admin org that must
	// be filtered out) redirects cleanly to GitHub's install page carrying the
	// EXACT SAME desktop connection_id so Desktop opens the repo picker on return.
	installationsPayload = []map[string]any{
		{"id": 910001, "account": map[string]any{"id": 8001, "login": "viewer-only-org", "type": "Organization"}},
	}
	adminByInstall[910001] = false
	cbZero := httptest.NewRequest(http.MethodGet, "/api/github/setup?code=code-zero&state="+url.QueryEscape(state), nil)
	recZero := httptest.NewRecorder()
	testHandler.GitHubSetupCallback(recZero, cbZero)
	if recZero.Code != http.StatusFound {
		t.Fatalf("0-unbound status = %d, want 302", recZero.Code)
	}
	locZero := recZero.Header().Get("Location")
	if !strings.Contains(locZero, "https://github.com/apps/multica-test-app/installations/new?state=") {
		t.Fatalf("0-unbound redirect = %q, want install page fallback", locZero)
	}
	parsedZero, err := url.Parse(locZero)
	if err != nil {
		t.Fatalf("parse 0-unbound redirect: %v", err)
	}
	if gotWS, gotConn, ok := verifyGitHubState(parsedZero.Query().Get("state")); !ok || gotWS != ws || gotConn != connectResp.ConnectionID {
		t.Fatalf("0-unbound install redirect lost desktop connection_id: got (%q, %q, %v), want (%q, %q, true)", gotWS, gotConn, ok, ws, connectResp.ConnectionID)
	}

	// 3. 1 unbound manageable installation binds immediately without visiting the install page.
	installationsPayload = []map[string]any{
		{"id": 910002, "account": map[string]any{"id": 5001, "login": "alice", "type": "User"}},
	}
	cbOne := httptest.NewRequest(http.MethodGet, "/api/github/setup?code=code-one&state="+url.QueryEscape(state), nil)
	recOne := httptest.NewRecorder()
	testHandler.GitHubSetupCallback(recOne, cbOne)
	// Desktop flow renders the close-tab confirmation HTML.
	if recOne.Code != http.StatusOK || !strings.Contains(recOne.Body.String(), "GitHub connected") {
		t.Fatalf("1-unbound desktop response = (%d, %q), want 200 desktop confirmation", recOne.Code, recOne.Body.String())
	}
	rows, err := testHandler.Queries.ListGitHubInstallationsByWorkspace(context.Background(), parseUUID(ws))
	if err != nil || len(rows) != 1 || rows[0].InstallationID != 910002 {
		t.Fatalf("expected installation 910002 bound, got %+v (err=%v)", rows, err)
	}

	// 3b. Once at least one installation is connected, default GET /github/connect
	// ("Add account or organization") goes straight to installations/new.
	addReq := withURLParam(newRequest(http.MethodGet, "/api/workspaces/"+ws+"/github/connect", nil), "id", ws)
	aw := testutil.Call(t, testHandler.GitHubConnect, addReq).Want(http.StatusOK)
	var addResp GitHubConnectResponse
	if err := json.NewDecoder(aw.Body).Decode(&addResp); err != nil {
		t.Fatalf("decode add-account connect response: %v", err)
	}
	if !strings.Contains(addResp.URL, "https://github.com/apps/multica-test-app/installations/new?state=") {
		t.Fatalf("add-account default connect URL = %q, want direct installations/new", addResp.URL)
	}

	// 4. 2 additional unbound manageable installations (via explicit mode=existing,
	// preserving desktop connection_id in picker & install-another link).
	existingWebReq := withURLParam(newRequest(http.MethodGet, "/api/workspaces/"+ws+"/github/connect?mode=existing", nil), "id", ws)
	ew := testutil.Call(t, testHandler.GitHubConnect, existingWebReq).Want(http.StatusOK)
	var existingWebResp GitHubConnectResponse
	if err := json.NewDecoder(ew.Body).Decode(&existingWebResp); err != nil {
		t.Fatalf("decode mode=existing response: %v", err)
	}
	parsedExistingWeb, _ := url.Parse(existingWebResp.URL)
	webState := parsedExistingWeb.Query().Get("state")

	installationsPayload = []map[string]any{
		{"id": 910002, "account": map[string]any{"id": 5001, "login": "alice", "type": "User"}},
		{"id": 910003, "account": map[string]any{"id": 8003, "login": "org-one", "type": "Organization"}},
		{"id": 910004, "account": map[string]any{"id": 8004, "login": "org-two", "type": "Organization"}},
	}
	adminByInstall[910003] = true
	adminByInstall[910004] = true
	cbMulti := httptest.NewRequest(http.MethodGet, "/api/github/setup?code=code-multi&state="+url.QueryEscape(state), nil)
	recMulti := httptest.NewRecorder()
	testHandler.GitHubSetupCallback(recMulti, cbMulti)
	if recMulti.Code != http.StatusOK {
		t.Fatalf("multi-unbound status = %d, want 200 picker HTML", recMulti.Code)
	}
	bodyHTML := recMulti.Body.String()
	if !strings.Contains(bodyHTML, "org-one") || !strings.Contains(bodyHTML, "org-two") || !strings.Contains(bodyHTML, "Install on another account or organization") {
		t.Fatalf("picker HTML missing expected options:\n%s", bodyHTML)
	}
	// Verify the picker's "Install on another account or organization" link
	// preserves the exact desktop connection_id.
	installAnotherRe := regexp.MustCompile(`href="https://github\.com/apps/multica-test-app/installations/new\?state=([^"]+)"`)
	anotherMatch := installAnotherRe.FindStringSubmatch(bodyHTML)
	if len(anotherMatch) != 2 {
		t.Fatalf("picker HTML missing install-another link with state:\n%s", bodyHTML)
	}
	unescapedState, _ := url.QueryUnescape(anotherMatch[1])
	if gotWS, gotConn, ok := verifyGitHubState(unescapedState); !ok || gotWS != ws || gotConn != connectResp.ConnectionID {
		t.Fatalf("picker install-another lost desktop connection_id: got (%q, %q, %v), want (%q, %q, true)", gotWS, gotConn, ok, ws, connectResp.ConnectionID)
	}

	// Now verify web picker POST confirm + tampered proof rejection.
	cbMultiWeb := httptest.NewRequest(http.MethodGet, "/api/github/setup?code=code-multi-web&state="+url.QueryEscape(webState), nil)
	recMultiWeb := httptest.NewRecorder()
	testHandler.GitHubSetupCallback(recMultiWeb, cbMultiWeb)
	proofRe := regexp.MustCompile(`name="proof" value="([^"]+)"`)
	matches := proofRe.FindAllStringSubmatch(recMultiWeb.Body.String(), -1)
	if len(matches) != 2 {
		t.Fatalf("expected 2 signed proofs in picker HTML, got %d", len(matches))
	}

	// Tampered proof is rejected.
	badForm := url.Values{"proof": {matches[0][1] + "0"}}.Encode()
	badPost := httptest.NewRequest(http.MethodPost, "/api/github/setup/bind", strings.NewReader(badForm))
	badPost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	badRec := httptest.NewRecorder()
	testHandler.GitHubBindExistingConfirm(badRec, badPost)
	if badRec.Code != http.StatusFound || !strings.Contains(badRec.Header().Get("Location"), "github_error=invalid_state") {
		t.Fatalf("tampered proof response = (%d, %q), want invalid_state redirect", badRec.Code, badRec.Header().Get("Location"))
	}

	// Valid proof binds installation 910003.
	goodForm := url.Values{"proof": {matches[0][1]}}.Encode()
	goodPost := httptest.NewRequest(http.MethodPost, "/api/github/setup/bind", strings.NewReader(goodForm))
	goodPost.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	goodRec := httptest.NewRecorder()
	testHandler.GitHubBindExistingConfirm(goodRec, goodPost)
	if goodRec.Code != http.StatusFound || !strings.Contains(goodRec.Header().Get("Location"), "github_connected=1") {
		t.Fatalf("valid proof response = (%d, %q), want github_connected=1", goodRec.Code, goodRec.Header().Get("Location"))
	}
	rowsAfter, err := testHandler.Queries.ListGitHubInstallationsByWorkspace(context.Background(), parseUUID(ws))
	if err != nil || len(rowsAfter) != 2 {
		t.Fatalf("expected 2 bound installations after picker confirm, got %+v (err=%v)", rowsAfter, err)
	}
}

func createTestWorkspaceForBindExisting(t *testing.T) string {
	t.Helper()
	slug := fmt.Sprintf("bind-existing-%d", time.Now().UnixNano())
	req := newRequest(http.MethodPost, "/api/workspaces", CreateWorkspaceRequest{
		Name: "Bind Existing Test",
		Slug: slug,
	})
	w := testutil.Call(t, testHandler.CreateWorkspace, req).Want(http.StatusCreated)
	var resp struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(w.Body).Decode(&resp); err != nil || resp.ID == "" {
		t.Fatalf("CreateWorkspace response decode failed: err=%v id=%q", err, resp.ID)
	}
	t.Cleanup(func() {
		dbfx.Exec(t, `DELETE FROM workspace WHERE id = $1`, resp.ID)
	})
	return resp.ID
}

func TestSafeGitHubPermissionsURL(t *testing.T) {
	if got := safeGitHubPermissionsURL("https://github.com/organizations/acme/settings/installations/42", "Organization", "acme", 42); got != "https://github.com/organizations/acme/settings/installations/42" {
		t.Fatalf("got %q", got)
	}
	if got := safeGitHubPermissionsURL("https://evil.example/phish", "Organization", "acme", 42); got != "https://github.com/organizations/acme/settings/installations/42" {
		t.Fatalf("unsafe host was not rejected: got %q", got)
	}
	if got := safeGitHubPermissionsURL("", "User", "alice", 7); got != "https://github.com/settings/installations/7" {
		t.Fatalf("user fallback got %q", got)
	}
}

func TestFetchInstallationMeta_CacheAndInvalidation(t *testing.T) {
	clearInstallationMetaCacheForTest()
	t.Cleanup(clearInstallationMetaCacheForTest)

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"html_url": "https://github.com/organizations/multica-ai/settings/installations/55",
			"permissions": map[string]string{
				"contents":      "write",
				"pull_requests": "write",
			},
		})
	}))
	t.Cleanup(srv.Close)

	prevBase := githubAPIBase
	githubAPIBase = srv.URL
	t.Cleanup(func() { githubAPIBase = prevBase })

	meta1, err := fetchInstallationMeta(context.Background(), "fake-jwt", 55)
	if err != nil {
		t.Fatalf("first fetchInstallationMeta: %v", err)
	}
	if meta1.Permissions["contents"] != "write" || meta1.HTMLURL == "" {
		t.Fatalf("unexpected meta1: %+v", meta1)
	}

	// Second call hits cache.
	if _, err := fetchInstallationMeta(context.Background(), "fake-jwt", 55); err != nil {
		t.Fatalf("cached fetchInstallationMeta: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 upstream call (cached), got %d", hits.Load())
	}

	// Webhook invalidation forces fresh read.
	invalidateInstallationMetaCache(55)
	if _, err := fetchInstallationMeta(context.Background(), "fake-jwt", 55); err != nil {
		t.Fatalf("post-invalidation fetchInstallationMeta: %v", err)
	}
	if hits.Load() != 2 {
		t.Fatalf("expected 2 upstream calls after invalidation, got %d", hits.Load())
	}
}
