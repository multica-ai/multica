// Package ssotest is an in-process OpenID Connect provider for tests:
// discovery, JWKS, and a token endpoint that redeems codes issued with
// IssueCode, checking client credentials, redirect URI and PKCE.
package ssotest

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Grant is what the provider asserts about a login once its code is redeemed.
type Grant struct {
	Subject       string
	Email         string
	EmailVerified any
	Name          string
	Nonce         string
	Challenge     string
	RedirectURI   string
	// Audience overrides the client ID as the ID token audience.
	Audience string
}

type Provider struct {
	Server       *httptest.Server
	Key          *rsa.PrivateKey
	KID          string
	ClientID     string
	ClientSecret string

	mu    sync.Mutex
	codes map[string]Grant
}

func New(t *testing.T) *Provider {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	p := &Provider{Key: key, KID: "test-key", ClientID: "multica-test", ClientSecret: "s3cret", codes: map[string]Grant{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", p.discovery)
	mux.HandleFunc("/jwks", p.jwks)
	mux.HandleFunc("/token", p.token)
	p.Server = httptest.NewServer(mux)
	t.Cleanup(p.Server.Close)
	return p
}

func (p *Provider) Issuer() string { return p.Server.URL }

// IssueCode registers a grant and returns the code that redeems it.
func (p *Provider) IssueCode(g Grant) string {
	buf := make([]byte, 16)
	_, _ = rand.Read(buf)
	code := base64.RawURLEncoding.EncodeToString(buf)
	p.mu.Lock()
	p.codes[code] = g
	p.mu.Unlock()
	return code
}

// SignIDToken signs claims with the provider key.
func (p *Provider) SignIDToken(claims jwt.MapClaims) string {
	tok := jwt.NewWithClaims(jwt.SigningMethodRS256, claims)
	tok.Header["kid"] = p.KID
	signed, err := tok.SignedString(p.Key)
	if err != nil {
		panic(err)
	}
	return signed
}

func (p *Provider) discovery(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, map[string]string{
		"issuer":                 p.Issuer(),
		"authorization_endpoint": p.Issuer() + "/authorize",
		"token_endpoint":         p.Issuer() + "/token",
		"jwks_uri":               p.Issuer() + "/jwks",
	})
}

func (p *Provider) jwks(w http.ResponseWriter, _ *http.Request) {
	pub := p.Key.PublicKey
	writeJSON(w, map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "kid": p.KID, "use": "sig", "alg": "RS256",
		"n": base64.RawURLEncoding.EncodeToString(pub.N.Bytes()),
		"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(pub.E)).Bytes()),
	}}})
}

func (p *Provider) token(w http.ResponseWriter, r *http.Request) {
	id, secret, ok := r.BasicAuth()
	id, _ = url.QueryUnescape(id)
	secret, _ = url.QueryUnescape(secret)
	if !ok || id != p.ClientID || secret != p.ClientSecret {
		http.Error(w, "invalid_client", http.StatusUnauthorized)
		return
	}
	if err := r.ParseForm(); err != nil {
		http.Error(w, "invalid_request", http.StatusBadRequest)
		return
	}
	code := r.PostForm.Get("code")
	p.mu.Lock()
	g, found := p.codes[code]
	delete(p.codes, code)
	p.mu.Unlock()
	sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
	if !found || r.PostForm.Get("redirect_uri") != g.RedirectURI ||
		base64.RawURLEncoding.EncodeToString(sum[:]) != g.Challenge {
		http.Error(w, "invalid_grant", http.StatusBadRequest)
		return
	}
	aud := g.Audience
	if aud == "" {
		aud = p.ClientID
	}
	claims := jwt.MapClaims{
		"iss": p.Issuer(), "sub": g.Subject, "aud": aud, "nonce": g.Nonce,
		"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
	}
	if g.Email != "" {
		claims["email"] = g.Email
	}
	if g.EmailVerified != nil {
		claims["email_verified"] = g.EmailVerified
	}
	if g.Name != "" {
		claims["name"] = g.Name
	}
	writeJSON(w, map[string]string{"access_token": "at", "token_type": "Bearer", "id_token": p.SignIDToken(claims)})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
