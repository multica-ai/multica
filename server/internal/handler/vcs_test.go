package handler

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/integrations/vcs"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func vcsHandlerRequest(method, path string, body any, connectionID string) *http.Request {
	req := newRequest(method, path, body)
	rctx := chi.NewRouteContext()
	rctx.URLParams.Add("id", testWorkspaceID)
	if connectionID != "" {
		rctx.URLParams.Add("connectionId", connectionID)
	}
	return req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
}

func TestListVCSConnectionsHonorsDeploymentSwitch(t *testing.T) {
	ctx := context.Background()
	box := withVCSBox(t)
	connID := seedVCSConnection(t, ctx, box, "forgejo", "https://forgejo-list.test")
	t.Cleanup(func() { cleanupVCS(context.Background(), "") })

	fetch := func() struct {
		Connections []VCSConnectionResponse `json:"connections"`
		Available   bool                    `json:"available"`
		Configured  bool                    `json:"configured"`
	} {
		t.Helper()
		req := vcsHandlerRequest(http.MethodGet, "/api/workspaces/"+testWorkspaceID+"/vcs/connections", nil, "")
		w := httptest.NewRecorder()
		testHandler.ListVCSConnections(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("ListVCSConnections: expected 200, got %d: %s", w.Code, w.Body.String())
		}
		var resp struct {
			Connections []VCSConnectionResponse `json:"connections"`
			Available   bool                    `json:"available"`
			Configured  bool                    `json:"configured"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode ListVCSConnections: %v", err)
		}
		return resp
	}

	testHandler.cfg.VCSIntegrationEnabled = false
	disabled := fetch()
	if disabled.Available || disabled.Configured || len(disabled.Connections) != 0 {
		t.Fatalf("disabled response must hide stored connections and availability, got %+v", disabled)
	}

	testHandler.cfg.VCSIntegrationEnabled = true
	enabled := fetch()
	if !enabled.Available || !enabled.Configured {
		t.Fatalf("enabled response must expose availability and configuration, got %+v", enabled)
	}
	if len(enabled.Connections) != 1 || enabled.Connections[0].ID != connID {
		t.Fatalf("enabled response must include seeded connection %s, got %+v", connID, enabled.Connections)
	}
	if !enabled.Connections[0].RepositoryBrowseConfigured {
		t.Fatal("configured Forgejo connection should offer repository browsing")
	}
}

func TestListVCSConnectionRepositories(t *testing.T) {
	t.Cleanup(allowLoopbackVCSInstances(t))
	box := withVCSBox(t)
	t.Cleanup(func() { cleanupVCS(context.Background(), "") })
	var calls atomic.Int32
	forge := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "token tok" || r.URL.Path != "/api/v1/user/repos" {
			t.Error("expected repository request with the stored credential")
		}
		if r.URL.Query().Get("page") == "2" {
			http.Error(w, "private provider error", http.StatusForbidden)
			return
		}
		fmt.Fprintf(w, `[{"id":9,"full_name":"team/docs","clone_url":"http://%s/team/docs.git"}]`, r.Host)
	}))
	defer forge.Close()
	id := seedVCSConnection(t, t.Context(), box, "gitea", forge.URL)
	gitlab := seedVCSConnection(t, t.Context(), box, "gitlab", "https://gitlab.example.com")
	list := func(workspace, connection, query string) *testutil.Response {
		t.Helper()
		req := newRequest(http.MethodGet, "/api/workspaces/"+workspace+"/vcs/connections/"+connection+"/repositories"+query, nil)
		return testutil.Call(t, testHandler.ListVCSConnectionRepositories,
			testutil.WithURLParams(req, "id", workspace, "connectionId", connection))
	}
	list(testWorkspaceID, id, "?page=0").Want(http.StatusBadRequest)
	list(testWorkspaceID, "invalid", "").Want(http.StatusBadRequest)
	list(testWorkspaceID, gitlab, "").Want(http.StatusNotFound)
	list(testUserID, id, "").Want(http.StatusNotFound)
	testHandler.cfg.VCSIntegrationEnabled = false
	list(testWorkspaceID, id, "").Want(http.StatusNotFound)
	testHandler.cfg.VCSIntegrationEnabled = true
	testHandler.VCSSecretBox = nil
	list(testWorkspaceID, id, "").Want(http.StatusForbidden)
	testHandler.VCSSecretBox = box
	if calls.Load() != 0 {
		t.Fatal("rejected requests reached the provider")
	}
	var page vcs.RepositoryPage
	got := list(testWorkspaceID, id, "").Want(http.StatusOK).JSON(&page)
	if len(page.Repositories) != 1 || page.Repositories[0].FullName != "team/docs" || page.NextPage != nil {
		t.Fatalf("unexpected page: %+v", page)
	}
	if strings.Contains(got.Text(), "tok") || strings.Contains(got.Text(), vcsTestSecret) {
		t.Fatal("repository discovery returned a connection secret")
	}
	resp := list(testWorkspaceID, id, "?page=2").Want(http.StatusBadGateway)
	if strings.Contains(resp.Text(), "private provider error") || !strings.Contains(resp.Text(), "vcs_repository_access_denied") {
		t.Fatalf("expected a typed access error without the provider body: %s", resp.Text())
	}
}

func TestConnectVCSHonorsDeploymentSwitch(t *testing.T) {
	t.Cleanup(allowLoopbackVCSInstances(t))
	var validationCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		validationCalls.Add(1)
		if r.URL.Path != "/api/v1/user" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"login":"vcs-test-user"}`))
	}))
	defer provider.Close()

	withVCSBox(t)
	t.Cleanup(func() { cleanupVCS(context.Background(), "") })
	body := map[string]any{
		"provider":     "forgejo",
		"instance_url": provider.URL,
		"access_token": "test-token",
	}
	connect := func() *httptest.ResponseRecorder {
		t.Helper()
		req := vcsHandlerRequest(http.MethodPost, "/api/workspaces/"+testWorkspaceID+"/vcs/connections", body, "")
		w := httptest.NewRecorder()
		testHandler.ConnectVCS(w, req)
		return w
	}
	countConnections := func() int {
		t.Helper()
		var count int
		if err := testPool.QueryRow(context.Background(),
			`SELECT count(*) FROM vcs_connection WHERE workspace_id = $1 AND instance_url = $2`,
			testWorkspaceID, provider.URL,
		).Scan(&count); err != nil {
			t.Fatalf("count VCS connections: %v", err)
		}
		return count
	}

	testHandler.cfg.VCSIntegrationEnabled = false
	if w := connect(); w.Code != http.StatusNotFound {
		t.Fatalf("disabled ConnectVCS: expected 404, got %d: %s", w.Code, w.Body.String())
	}
	if got := validationCalls.Load(); got != 0 {
		t.Fatalf("disabled ConnectVCS must not call provider, got %d requests", got)
	}
	if got := countConnections(); got != 0 {
		t.Fatalf("disabled ConnectVCS must not write a connection, got %d rows", got)
	}

	testHandler.cfg.VCSIntegrationEnabled = true
	if w := connect(); w.Code != http.StatusOK {
		t.Fatalf("enabled ConnectVCS: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if got := validationCalls.Load(); got != 1 {
		t.Fatalf("enabled ConnectVCS: expected one provider validation, got %d", got)
	}
	if got := countConnections(); got != 1 {
		t.Fatalf("enabled ConnectVCS: expected one stored connection, got %d", got)
	}
}

func TestRotateVCSConnectionWebhookHonorsDeploymentSwitch(t *testing.T) {
	ctx := context.Background()
	box := withVCSBox(t)
	connID := seedVCSConnection(t, ctx, box, "forgejo", "https://forgejo-rotate.test")
	t.Cleanup(func() { cleanupVCS(context.Background(), "") })
	connUUID := parseUUID(connID)

	loadSecret := func() string {
		t.Helper()
		conn, err := testHandler.Queries.GetVCSConnectionByID(context.Background(), connUUID)
		if err != nil {
			t.Fatalf("GetVCSConnectionByID: %v", err)
		}
		return conn.WebhookSecretEncrypted
	}
	rotate := func() *httptest.ResponseRecorder {
		t.Helper()
		req := vcsHandlerRequest(
			http.MethodPost,
			"/api/workspaces/"+testWorkspaceID+"/vcs/connections/"+connID+"/rotate-webhook",
			nil,
			connID,
		)
		w := httptest.NewRecorder()
		testHandler.RotateVCSConnectionWebhook(w, req)
		return w
	}

	originalSecret := loadSecret()
	testHandler.cfg.VCSIntegrationEnabled = false
	if w := rotate(); w.Code != http.StatusNotFound {
		t.Fatalf("disabled RotateVCSConnectionWebhook: expected 404, got %d: %s", w.Code, w.Body.String())
	}
	if got := loadSecret(); got != originalSecret {
		t.Fatal("disabled RotateVCSConnectionWebhook must not modify the stored secret")
	}

	testHandler.cfg.VCSIntegrationEnabled = true
	if w := rotate(); w.Code != http.StatusOK {
		t.Fatalf("enabled RotateVCSConnectionWebhook: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if got := loadSecret(); got == originalSecret {
		t.Fatal("enabled RotateVCSConnectionWebhook must replace the stored secret")
	}
}

// TestConnectVCSReportsUntrustedCertificate covers a Gitea behind a private or
// self-signed CA: the connect must fail as a certificate problem, not as an
// unreachable instance, and must not store a connection.
func TestConnectVCSReportsUntrustedCertificate(t *testing.T) {
	t.Cleanup(allowLoopbackVCSInstances(t))
	var reached atomic.Int32
	provider := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"login":"vcs-test-user"}`))
	}))
	defer provider.Close()

	withVCSBox(t)
	t.Cleanup(func() { cleanupVCS(context.Background(), "") })
	req := vcsHandlerRequest(http.MethodPost, "/api/workspaces/"+testWorkspaceID+"/vcs/connections", map[string]any{
		"provider":     "gitea",
		"instance_url": provider.URL,
		"access_token": "test-token",
	}, "")
	var resp struct {
		Error string `json:"error"`
	}
	testutil.Call(t, testHandler.ConnectVCS, req).Want(http.StatusBadGateway).JSON(&resp)
	if !strings.Contains(resp.Error, "certificate authority") {
		t.Fatalf("expected an untrusted-certificate message, got %q", resp.Error)
	}
	if got := reached.Load(); got != 0 {
		t.Fatalf("the TLS handshake must fail before any request is served, got %d", got)
	}
	var count int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM vcs_connection WHERE workspace_id = $1 AND instance_url = $2`,
		testWorkspaceID, provider.URL,
	).Scan(&count); err != nil {
		t.Fatalf("count VCS connections: %v", err)
	}
	if count != 0 {
		t.Fatalf("a failed connect must not store a connection, got %d rows", count)
	}
}

// TestVCSValidationFailureMessage drives real handshakes so each case matches
// the error shape crypto/tls actually returns, wrapped the way providers wrap
// it.
func TestVCSValidationFailureMessage(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	// srv.Client() trusts the test certificate, which covers 127.0.0.1 and
	// example.com and is valid until 2084.
	trusting := func(adjust func(*tls.Config)) *http.Client {
		transport := srv.Client().Transport.(*http.Transport).Clone()
		adjust(transport.TLSClientConfig)
		return &http.Client{Transport: transport}
	}
	closed := httptest.NewServer(http.NotFoundHandler())
	closedURL := closed.URL
	closed.Close()

	cases := []struct {
		name   string
		client *http.Client
		url    string
		want   string
	}{
		{"untrusted CA", &http.Client{}, srv.URL, "certificate authority this server does not trust"},
		{"hostname mismatch", trusting(func(c *tls.Config) { c.ServerName = "gitea.internal.test" }), srv.URL, "does not match"},
		{"expired", trusting(func(c *tls.Config) {
			c.Time = func() time.Time { return time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC) }
		}), srv.URL, "failed verification"},
		{"unreachable", &http.Client{}, closedURL, "could not reach the provider instance"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := tc.client.Get(tc.url)
			if err == nil {
				resp.Body.Close()
				t.Fatal("expected the request to fail")
			}
			got := vcsValidationFailureMessage(fmt.Errorf("gitea: request: %w", err))
			if !strings.Contains(got, tc.want) {
				t.Fatalf("error %v: got message %q, want it to contain %q", err, got, tc.want)
			}
		})
	}
}

func allowLoopbackVCSInstances(t *testing.T) func() {
	t.Helper()
	return vcs.OverrideInstanceAddressPolicyForTest(func(addr netip.Addr) bool {
		addr = addr.Unmap()
		if !addr.IsValid() {
			return false
		}
		if addr.IsLoopback() {
			return true
		}
		return !addr.IsLinkLocalUnicast() && !addr.IsLinkLocalMulticast() && !addr.IsMulticast() && !addr.IsUnspecified()
	})
}

// TestConnectVCSRejectsMetadataInstanceURL is the GH #9439 guard: a workspace
// admin must not be able to point instance_url at link-local cloud metadata
// (or loopback) and have the server fetch it.
func TestConnectVCSRejectsMetadataInstanceURL(t *testing.T) {
	withVCSBox(t)
	t.Cleanup(func() { cleanupVCS(context.Background(), "") })

	for _, raw := range []string{"http://169.254.169.254/", "http://127.0.0.1:1", "http://localhost:3000"} {
		t.Run(raw, func(t *testing.T) {
			req := vcsHandlerRequest(http.MethodPost, "/api/workspaces/"+testWorkspaceID+"/vcs/connections", map[string]any{
				"provider":     "forgejo",
				"instance_url": raw,
				"access_token": "test-token",
			}, "")
			var resp struct {
				Error string `json:"error"`
			}
			testutil.Call(t, testHandler.ConnectVCS, req).Want(http.StatusBadRequest).JSON(&resp)
			if resp.Error != "instance_url is not a permitted provider address" {
				t.Fatalf("error = %q", resp.Error)
			}
		})
	}
}

// An allowed instance that redirects the token check to a refused address is a
// rejected address (400), not an unreachable instance (502).
func TestConnectVCSRejectsRedirectToForbiddenAddress(t *testing.T) {
	t.Cleanup(allowLoopbackVCSInstances(t))
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://169.254.169.254/latest/meta-data", http.StatusFound)
	}))
	defer provider.Close()

	withVCSBox(t)
	t.Cleanup(func() { cleanupVCS(context.Background(), "") })
	req := vcsHandlerRequest(http.MethodPost, "/api/workspaces/"+testWorkspaceID+"/vcs/connections", map[string]any{
		"provider":     "forgejo",
		"instance_url": provider.URL,
		"access_token": "test-token",
	}, "")
	var resp struct {
		Error string `json:"error"`
	}
	testutil.Call(t, testHandler.ConnectVCS, req).Want(http.StatusBadRequest).JSON(&resp)
	if resp.Error != "instance_url is not a permitted provider address" {
		t.Fatalf("error = %q", resp.Error)
	}
	var count int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM vcs_connection WHERE workspace_id = $1 AND instance_url = $2`,
		testWorkspaceID, provider.URL,
	).Scan(&count); err != nil {
		t.Fatalf("count VCS connections: %v", err)
	}
	if count != 0 {
		t.Fatalf("a refused connect must not store a connection, got %d rows", count)
	}
}

// A host that does not resolve is unreachable, not a rejected address: the
// response matches what the token check reports for an unreachable instance.
func TestConnectVCSUnresolvedInstanceHostIsUnreachable(t *testing.T) {
	withVCSBox(t)
	t.Cleanup(func() { cleanupVCS(context.Background(), "") })

	req := vcsHandlerRequest(http.MethodPost, "/api/workspaces/"+testWorkspaceID+"/vcs/connections", map[string]any{
		"provider":     "forgejo",
		"instance_url": "https://multica-unresolved-instance.invalid",
		"access_token": "test-token",
	}, "")
	var resp struct {
		Error string `json:"error"`
	}
	testutil.Call(t, testHandler.ConnectVCS, req).Want(http.StatusBadGateway).JSON(&resp)
	if resp.Error != "could not reach the provider instance" {
		t.Fatalf("error = %q", resp.Error)
	}
}
