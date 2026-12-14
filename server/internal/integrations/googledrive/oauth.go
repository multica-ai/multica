package googledrive

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const (
	authorizeURL = "https://accounts.google.com/o/oauth2/v2/auth"
	tokenURL     = "https://oauth2.googleapis.com/token"
)

// OAuth contains the application credentials. The caller owns state validation
// and storage of the workspace refresh token.
type OAuth struct {
	ClientID     string
	ClientSecret string
	RedirectURI  string
	Scope        string
}

type Token struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
}

func (c OAuth) AuthorizationURL(state, verifier string) (string, error) {
	if c.ClientID == "" || c.RedirectURI == "" || c.Scope == "" || state == "" || len(verifier) < 43 || len(verifier) > 128 {
		return "", errors.New("Google Drive OAuth requires an application, redirect URI, scope, state and PKCE verifier")
	}
	challenge := sha256.Sum256([]byte(verifier))
	return authorizeURL + "?" + (url.Values{
		"client_id":             {c.ClientID},
		"redirect_uri":          {c.RedirectURI},
		"scope":                 {c.Scope},
		"response_type":         {"code"},
		"access_type":           {"offline"},
		"prompt":                {"consent"},
		"state":                 {state},
		"code_challenge":        {base64.RawURLEncoding.EncodeToString(challenge[:])},
		"code_challenge_method": {"S256"},
	}).Encode(), nil
}

func (c OAuth) Exchange(ctx context.Context, client *http.Client, code, verifier string) (Token, error) {
	if code == "" || len(verifier) < 43 || len(verifier) > 128 || c.RedirectURI == "" {
		return Token{}, errors.New("Google Drive OAuth requires a code, redirect URI and PKCE verifier")
	}
	token, err := c.token(ctx, client, url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {c.RedirectURI},
		"code_verifier": {verifier},
	})
	if err != nil {
		return Token{}, err
	}
	if token.RefreshToken == "" {
		return Token{}, errors.New("Google did not grant offline access to Drive")
	}
	return token, nil
}

func (c OAuth) Refresh(ctx context.Context, client *http.Client, refreshToken string) (Token, error) {
	if refreshToken == "" {
		return Token{}, errors.New("Google Drive OAuth requires a refresh token")
	}
	token, err := c.token(ctx, client, url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {refreshToken},
	})
	if err == nil && token.RefreshToken == "" {
		token.RefreshToken = refreshToken
	}
	return token, err
}

func (c OAuth) token(ctx context.Context, client *http.Client, form url.Values) (Token, error) {
	if c.ClientID == "" || c.ClientSecret == "" {
		return Token{}, errors.New("Google Drive OAuth application credentials are missing")
	}
	form.Set("client_id", c.ClientID)
	form.Set("client_secret", c.ClientSecret)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return Token{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := client.Do(req)
	if err != nil {
		return Token{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		if resp.StatusCode == http.StatusBadRequest && form.Get("grant_type") == "refresh_token" {
			var failure struct {
				Code string `json:"error"`
			}
			if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&failure); err == nil && failure.Code == "invalid_grant" {
				return Token{}, ErrReauthorizationRequired
			}
		}
		return Token{}, fmt.Errorf("Google OAuth token request returned HTTP %d", resp.StatusCode)
	}
	var token Token
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&token); err != nil {
		return Token{}, errors.New("Google returned an invalid OAuth token response")
	}
	if token.AccessToken == "" || token.ExpiresIn <= 0 {
		return Token{}, errors.New("Google did not return a usable OAuth access token")
	}
	return token, nil
}
