package remotemcp

import (
	"crypto/sha256"
	"encoding/base64"
	"net/url"
	"testing"
)

func TestProtectedResourceMetadataURLPreservesResourcePath(t *testing.T) {
	const origin = "https://example.com"
	const metadata = origin + "/.well-known/oauth-protected-resource"
	cases := []struct {
		name string
		path string
		want string
	}{
		{"single segment", "/mcp", metadata + "/mcp"},
		{"space", "/my%20tenant/mcp", metadata + "/my%20tenant/mcp"},
		{"encoded slash", "/tenants/org%2Fprod/mcp", metadata + "/tenants/org%2Fprod/mcp"},
		{"space with trailing slash", "/my%20tenant/mcp/", metadata + "/my%20tenant/mcp"},
		{"encoded slash with trailing slash", "/tenants/org%2Fprod/", metadata + "/tenants/org%2Fprod"},
		{"final encoded slash", "/tenants/org%2F", metadata + "/tenants/org%2F"},
		{"percent", "/100%25/mcp", metadata + "/100%25/mcp"},
		{"root", "/", metadata},
		{"empty path", "", metadata},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resource, err := url.Parse(origin + tc.path)
			if err != nil {
				t.Fatal(err)
			}
			checkMetadataURL(t, protectedResourceMetadataURL(resource), tc.want)
		})
	}
}

func TestAuthorizationMetadataURLsPreserveIssuerPath(t *testing.T) {
	cases := []struct {
		name   string
		issuer string
		want   []string
	}{
		{
			name:   "single path segment",
			issuer: "https://login.example.com/tenant",
			want: []string{
				"https://login.example.com/.well-known/oauth-authorization-server/tenant",
				"https://login.example.com/.well-known/openid-configuration/tenant",
				"https://login.example.com/tenant/.well-known/openid-configuration",
			},
		},
		{
			name:   "space",
			issuer: "https://auth.example.com/realms/my%20realm",
			want: []string{
				"https://auth.example.com/.well-known/oauth-authorization-server/realms/my%20realm",
				"https://auth.example.com/.well-known/openid-configuration/realms/my%20realm",
				"https://auth.example.com/realms/my%20realm/.well-known/openid-configuration",
			},
		},
		{
			name:   "encoded slash",
			issuer: "https://auth.example.com/tenants/org%2Fprod",
			want: []string{
				"https://auth.example.com/.well-known/oauth-authorization-server/tenants/org%2Fprod",
				"https://auth.example.com/.well-known/openid-configuration/tenants/org%2Fprod",
				"https://auth.example.com/tenants/org%2Fprod/.well-known/openid-configuration",
			},
		},
		{
			name:   "encoded slash with trailing slash",
			issuer: "https://auth.example.com/tenants/org%2Fprod/",
			want: []string{
				"https://auth.example.com/.well-known/oauth-authorization-server/tenants/org%2Fprod",
				"https://auth.example.com/.well-known/openid-configuration/tenants/org%2Fprod",
				"https://auth.example.com/tenants/org%2Fprod/.well-known/openid-configuration",
			},
		},
		{
			name:   "final encoded slash",
			issuer: "https://auth.example.com/tenants/org%2F",
			want: []string{
				"https://auth.example.com/.well-known/oauth-authorization-server/tenants/org%2F",
				"https://auth.example.com/.well-known/openid-configuration/tenants/org%2F",
				"https://auth.example.com/tenants/org%2F/.well-known/openid-configuration",
			},
		},
		{
			name:   "nested path with trailing slash query and fragment",
			issuer: "https://auth.example.com/realms/myrealm/?ignored=1#frag",
			want: []string{
				"https://auth.example.com/.well-known/oauth-authorization-server/realms/myrealm",
				"https://auth.example.com/.well-known/openid-configuration/realms/myrealm",
				"https://auth.example.com/realms/myrealm/.well-known/openid-configuration",
			},
		},
		{
			name:   "root issuer without trailing slash",
			issuer: "https://login.example.com",
			want: []string{
				"https://login.example.com/.well-known/oauth-authorization-server",
				"https://login.example.com/.well-known/openid-configuration",
			},
		},
		{
			name:   "root issuer with trailing slash",
			issuer: "https://login.example.com/",
			want: []string{
				"https://login.example.com/.well-known/oauth-authorization-server",
				"https://login.example.com/.well-known/openid-configuration",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			issuer, err := url.Parse(tc.issuer)
			if err != nil {
				t.Fatalf("parse issuer: %v", err)
			}
			got := authorizationMetadataURLs(issuer)
			if len(got) != len(tc.want) {
				t.Fatalf("authorizationMetadataURLs(%q) = %#v, want %#v", tc.issuer, got, tc.want)
			}
			for i := range tc.want {
				checkMetadataURL(t, got[i], tc.want[i])
			}
		})
	}
}

func checkMetadataURL(t *testing.T, got, want string) {
	t.Helper()
	if got != want {
		t.Errorf("metadata URL = %q, want %q", got, want)
	}
	parsed, err := url.Parse(got)
	if err != nil {
		t.Fatal(err)
	}
	if roundTrip := parsed.String(); roundTrip != got {
		t.Errorf("metadata URL %q round-tripped as %q", got, roundTrip)
	}
}

func TestBuildAuthorizationURLPinsPKCEStateAndResource(t *testing.T) {
	metadata := OAuthMetadata{
		ResourceEndpoint:      "https://api.example.com/mcp",
		AuthorizationEndpoint: "https://login.example.com/authorize?audience=existing",
	}
	registration := OAuthClientRegistration{ClientID: "client-1"}
	got, err := BuildAuthorizationURL(metadata, registration, "https://multica.example/api/callback", "state-1", "verifier-1", "search read")
	if err != nil {
		t.Fatal(err)
	}
	parsed, _ := url.Parse(got)
	query := parsed.Query()
	wantChallenge := sha256.Sum256([]byte("verifier-1"))
	checks := map[string]string{
		"audience":              "existing",
		"response_type":         "code",
		"client_id":             "client-1",
		"redirect_uri":          "https://multica.example/api/callback",
		"state":                 "state-1",
		"code_challenge":        base64.RawURLEncoding.EncodeToString(wantChallenge[:]),
		"code_challenge_method": "S256",
		"resource":              "https://api.example.com/mcp",
		"scope":                 "search read",
	}
	for key, want := range checks {
		if value := query.Get(key); value != want {
			t.Errorf("query %s = %q, want %q", key, value, want)
		}
	}
}

func TestValidateOAuthMetadataRejectsUnsafeAdvancedOverride(t *testing.T) {
	err := ValidateOAuthMetadata(t.Context(), OAuthMetadata{
		AuthorizationEndpoint: "http://127.0.0.1/authorize",
		TokenEndpoint:         "https://8.8.8.8/token",
	})
	if err == nil {
		t.Fatal("unsafe authorization endpoint was accepted")
	}
}
