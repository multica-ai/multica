package mcpoauth

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/middleware"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestDiscoveryMetadataEndpoints(t *testing.T) {
	svc := New(Config{
		AppURL:       "https://multica.ai",
		PublicAPIURL: "https://api.multica.ai",
	})

	t.Run("protected resource metadata root and workspace-scoped", func(t *testing.T) {
		for _, tc := range []struct {
			path         string
			wantResource string
		}{
			{"/.well-known/oauth-protected-resource", "https://api.multica.ai/mcp"},
			{"/.well-known/oauth-protected-resource/mcp", "https://api.multica.ai/mcp"},
			{"/.well-known/oauth-protected-resource/w/acme/mcp", "https://api.multica.ai/w/acme/mcp"},
			{"/.well-known/oauth-protected-resource/w/acme/mcp/", "https://api.multica.ai/w/acme/mcp"},
		} {
			req := httptest.NewRequest(http.MethodGet, tc.path, nil)
			rec := httptest.NewRecorder()
			svc.HandleProtectedResourceMetadata(rec, req)

			if rec.Code != http.StatusOK {
				t.Fatalf("%s: status = %d, want 200", tc.path, rec.Code)
			}
			var body struct {
				Resource               string   `json:"resource"`
				AuthorizationServers   []string `json:"authorization_servers"`
				ScopesSupported        []string `json:"scopes_supported"`
				BearerMethodsSupported []string `json:"bearer_methods_supported"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("%s: unmarshal: %v", tc.path, err)
			}
			if body.Resource != tc.wantResource {
				t.Errorf("%s: resource = %q, want %q", tc.path, body.Resource, tc.wantResource)
			}
			if len(body.AuthorizationServers) != 1 || body.AuthorizationServers[0] != "https://api.multica.ai" {
				t.Errorf("%s: authorization_servers = %v", tc.path, body.AuthorizationServers)
			}
			if len(body.ScopesSupported) != 2 || body.ScopesSupported[0] != "mcp:read" || body.ScopesSupported[1] != "mcp:write" {
				t.Errorf("%s: scopes_supported = %v", tc.path, body.ScopesSupported)
			}
		}
	})

	t.Run("authorization server metadata keeps same-origin authorize endpoint and RFC 9207 iss support", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/.well-known/oauth-authorization-server", nil)
		rec := httptest.NewRecorder()
		svc.HandleAuthorizationServerMetadata(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var body map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if body["issuer"] != "https://api.multica.ai" {
			t.Errorf("issuer = %v", body["issuer"])
		}
		if body["authorization_endpoint"] != "https://api.multica.ai/oauth/authorize" {
			t.Errorf("authorization_endpoint = %v", body["authorization_endpoint"])
		}
		if body["authorization_response_iss_parameter_supported"] != true {
			t.Errorf("authorization_response_iss_parameter_supported = %v", body["authorization_response_iss_parameter_supported"])
		}
		if body["token_endpoint"] != "https://api.multica.ai/oauth/token" {
			t.Errorf("token_endpoint = %v", body["token_endpoint"])
		}
		if body["registration_endpoint"] != "https://api.multica.ai/oauth/register" {
			t.Errorf("registration_endpoint = %v", body["registration_endpoint"])
		}
		if body["revocation_endpoint"] != "https://api.multica.ai/oauth/revoke" {
			t.Errorf("revocation_endpoint = %v", body["revocation_endpoint"])
		}

		// GET /oauth/authorize on the API origin redirects to the web app consent page.
		redirReq := httptest.NewRequest(http.MethodGet, "/oauth/authorize?client_id=moc_123&state=abc", nil)
		redirRec := httptest.NewRecorder()
		svc.HandleAuthorizeRedirect(redirRec, redirReq)
		if redirRec.Code != http.StatusFound {
			t.Fatalf("authorize redirect status = %d, want 302", redirRec.Code)
		}
		if loc := redirRec.Header().Get("Location"); loc != "https://multica.ai/oauth/authorize?client_id=moc_123&state=abc" {
			t.Errorf("authorize redirect Location = %q", loc)
		}
	})
}

func TestValidateRedirectURIs(t *testing.T) {
	valid := []string{
		"https://claude.ai/api/mcp/auth_callback",
		"https://127.0.0.1:8443/callback",
		"https://[::1]:8443/callback",
		"https://93.184.216.34./callback",
		"https://claude.ai./api/mcp/auth_callback",
		"https://1password.example/callback",
		"https://123.example/callback",
		"https://bücher.example/callback",
		"https://xn--bcher-kva.example/callback",
		"https://例子.example/callback?ref=%23",
		"https://xn--fsqu00a.example/callback",
		"https://93.184.216.34/callback",
		"https://[2606:2800:220:1:248:1893:25c8:1946]/callback",
		"http://127.0.0.1:54321/callback",
		"http://localhost:8976/oauth/cb",
		"http://[::1]:4321/cb",
		"cursor://anysphere.cursor-deeplink/mcp/callback",
		"vscode://mcp/callback",
		"opencode://oauth/callback",
		"com.example.harness:/oauth/callback",
		"cline+dev://auth/cb",
	}
	// Host normalization is only used for classification; the registered URI
	// must be returned unchanged so authorize/token exact matching still works.
	for _, u := range valid {
		got, err := validateRedirectURIs([]string{u})
		if err != nil || len(got) != 1 || got[0] != u {
			t.Errorf("validateRedirectURIs(%q) = %v, %v; want unchanged URI", u, got, err)
		}
	}

	invalid := []string{
		"",
		"javascript:alert(1)",
		"JAVASCRIPT:alert(1)",
		"data:text/html,hi",
		"file:///etc/passwd",
		"vbscript:msgbox(1)",
		"blob:https://example.com/uuid",
		"about:blank",
		"ftp://example.com/cb",
		"mailto:user@example.com",
		"tel:+1234567890",
		"c:/windows/system32",
		"x://callback",
		"opencode:",
		"opencode://user:pass@callback",
		"opencode://callback#frag",
		"http://evil.example.com/callback",
		"https://10.0.0.1/callback",
		"https://169.254.169.254/latest/meta-data",
		"https://claude.ai/callback#frag",
		"https://claude.ai/callback#",
		"http://127.0.0.1:54321/callback#",
		"opencode://callback#",
		"https://user:pass@claude.ai/callback",
		"http://evil.example@localhost:8976/oauth/cb",
		"https://[fe80::1%25eth0]/callback",
		"https://[fd00::1%25eth0]/callback",
		"https://[::1%25lo0]/callback",
		"https://0.0.0.1/callback",
		"https://100.64.0.1/callback",
		"https://100.100.100.200/callback",
		"https://224.0.1.1/callback",
		"https://[ff0e::1]/callback",
		"https://[::169.254.169.254]/callback",
		"https://[64:ff9b::169.254.169.254]/callback",
		"https://[64:ff9b:1::1]/callback",
		"https://[2002:a9fe:a9fe::1]/callback",
		"https://[2001::1]/callback",
		// Non-canonical spellings that browsers still parse as the same IPv4.
		"https://100.64.0.1./callback",
		"https://10.0.0.1./callback",
		"https://0x64.0x40.0.1/callback",
		"https://0144.0100.0.1/callback",
		"https://1681915905/callback",
		"https://100.64.1/callback",
		"https://0xa9fea9fe/callback",
		"https://１００.６４.０.１/callback",
		"https://100。64。0。1/callback",
		"https://１００．６４．０．１/callback",
		"https://100.64.0.\u00ad1/callback",
		"https://100.64.0.\u200b1/callback",
		"https://100.64.0.%C2%AD1/callback",
		"https://\u00ad/callback",
		"https://\u0301invalid.example/callback",
		"https://１０．０．０．１．/callback",
		"https://" + strings.Repeat("a", 1100) + ".example/callback",
		"https://999.1.1.1/callback",
		// IPv4-mapped IPv6 spellings of non-public IPv4 addresses.
		"https://[::ffff:100.64.0.1]/callback",
		"https://[::ffff:a9fe:a9fe]/callback",
	}
	for _, u := range invalid {
		if _, err := validateRedirectURIs([]string{u}); err == nil {
			t.Errorf("expected %q to be rejected", u)
		}
	}

	if got := formatRedirectHost("com.example.harness:/oauth/callback?foo=1"); got != "com.example.harness:/oauth/callback" {
		t.Errorf("formatRedirectHost single-slash = %q", got)
	}
	if got := formatRedirectHost("opencode://oauth/callback?code=1"); got != "opencode://oauth/callback" {
		t.Errorf("formatRedirectHost host-based = %q", got)
	}
}

func TestVerifyPKCES256(t *testing.T) {
	verifier := "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk_extra_entropy_for_length"
	sum := sha256.Sum256([]byte(verifier))
	challenge := base64.RawURLEncoding.EncodeToString(sum[:])

	if !verifyPKCES256(verifier, challenge) {
		t.Fatal("expected valid PKCE S256 pair to verify")
	}
	if verifyPKCES256(verifier+"x", challenge) {
		t.Fatal("expected tampered verifier to fail")
	}
	if verifyPKCES256("short", challenge) {
		t.Fatal("expected short verifier to fail")
	}
}

func TestValidateAndExtractResourceSlug(t *testing.T) {
	svc := New(Config{
		AppURL:       "https://multica.ai",
		PublicAPIURL: "https://api.multica.ai",
	})
	req := httptest.NewRequest(http.MethodGet, "/api/oauth/mcp/client", nil)
	req.Host = "api.multica.ai"

	slug, err := svc.validateAndExtractResourceSlug(req, "https://api.multica.ai/w/acme/mcp")
	if err != nil || slug != "acme" {
		t.Fatalf("got (%q, %v), want (acme, nil)", slug, err)
	}
	slug, err = svc.validateAndExtractResourceSlug(req, "https://api.multica.ai/mcp")
	if err != nil || slug != "" {
		t.Fatalf("got (%q, %v), want ('', nil)", slug, err)
	}
	if _, err := svc.validateAndExtractResourceSlug(req, "https://evil.example.com/w/acme/mcp"); err == nil {
		t.Fatal("expected mismatched origin resource to fail")
	}
	if _, err := svc.validateAndExtractResourceSlug(req, "https://api.multica.ai/api/issues"); err == nil {
		t.Fatal("expected non-MCP resource path to fail")
	}
}

func TestManagementEndpoints_RejectPATAndWorkspaceScopedPAT(t *testing.T) {
	// Non-nil queries pointer is only checked for nil-guard before the PAT checks fire.
	svc := New(Config{Queries: &db.Queries{}})
	globalPAT := middleware.PATAuth{UserID: "user-1", Scopes: []string{"full"}}
	wsBoundPAT := middleware.PATAuth{UserID: "user-1", Scopes: []string{"full"}, WorkspaceID: "ws-a"}

	t.Run("HandleAuthorize rejects both global and workspace-bound PATs", func(t *testing.T) {
		for name, pat := range map[string]middleware.PATAuth{
			"global_pat":          globalPAT,
			"workspace_bound_pat": wsBoundPAT,
		} {
			req := httptest.NewRequest(http.MethodPost, "/api/oauth/mcp/authorize", strings.NewReader(`{}`))
			req = req.WithContext(middleware.WithPersonalAccessToken(req.Context(), pat))
			rec := httptest.NewRecorder()
			svc.HandleAuthorize(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s: status = %d, want 403 (%s)", name, rec.Code, rec.Body.String())
			}
		}
	})

	t.Run("HandleGetClientInfo, HandleListGrants, HandleRevokeGrant reject workspace-bound PAT", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			method string
			path   string
			fn     http.HandlerFunc
		}{
			{"client_info", http.MethodGet, "/api/oauth/mcp/client", svc.HandleGetClientInfo},
			{"list_grants", http.MethodGet, "/api/oauth/mcp/grants", svc.HandleListGrants},
			{"revoke_grant", http.MethodDelete, "/api/oauth/mcp/grants/00000000-0000-0000-0000-000000000001", svc.HandleRevokeGrant},
		} {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			req = req.WithContext(middleware.WithPersonalAccessToken(req.Context(), wsBoundPAT))
			rec := httptest.NewRecorder()
			tc.fn(rec, req)
			if rec.Code != http.StatusForbidden {
				t.Errorf("%s: status = %d, want 403 (%s)", tc.name, rec.Code, rec.Body.String())
			}
		}
	})
}
