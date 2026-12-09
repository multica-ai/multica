package googledrive

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestOAuthRequestAndOfflineToken(t *testing.T) {
	config := OAuth{
		ClientID:     "test-client",
		ClientSecret: "test-secret",
		RedirectURI:  "https://multica.example/oauth/callback",
		Scope:        "https://www.googleapis.com/auth/drive.file",
	}
	verifier := strings.Repeat("a", 43)
	rawURL, err := config.AuthorizationURL("workspace-state", verifier)
	if err != nil {
		t.Fatal(err)
	}
	authURL, err := url.Parse(rawURL)
	if err != nil {
		t.Fatal(err)
	}
	query := authURL.Query()
	if query.Get("state") != "workspace-state" || query.Get("access_type") != "offline" ||
		query.Get("code_challenge_method") != "S256" || query.Get("code_challenge") == "" ||
		strings.Contains(rawURL, config.ClientSecret) || strings.Contains(rawURL, verifier) {
		t.Fatal("authorization URL did not carry the expected public OAuth parameters")
	}
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		if err := req.ParseForm(); err != nil {
			return nil, err
		}
		if req.URL.String() != tokenURL || req.PostForm.Get("client_secret") != config.ClientSecret {
			t.Error("token request used the wrong URL or credentials")
		}
		switch req.PostForm.Get("grant_type") {
		case "authorization_code":
			if req.PostForm.Get("code_verifier") != verifier || req.PostForm.Get("redirect_uri") != config.RedirectURI {
				t.Error("code exchange omitted PKCE or redirect URI")
			}
			return response(http.StatusOK, `{"access_token":"access","refresh_token":"refresh","expires_in":3600}`)
		case "refresh_token":
			if req.PostForm.Get("refresh_token") != "refresh" {
				t.Error("wrong refresh token sent")
			}
			return response(http.StatusOK, `{"access_token":"renewed","expires_in":3600}`)
		default:
			t.Error("unexpected OAuth grant")
			return response(http.StatusBadRequest, "")
		}
	})}
	token, err := config.Exchange(context.Background(), client, "auth-code", verifier)
	if err != nil || token.RefreshToken != "refresh" {
		t.Fatalf("exchange did not provide an offline token: %v", err)
	}
	token, err = config.Refresh(context.Background(), client, token.RefreshToken)
	if err != nil || token.AccessToken != "renewed" || token.RefreshToken != "refresh" {
		t.Fatalf("refresh did not preserve the offline credential: %v", err)
	}
}
