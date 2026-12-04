// Package sso is a minimal OpenID Connect relying party: discovery, the
// authorization-code flow with PKCE, and ID token verification against the
// provider's JWKS. It holds no configuration of its own; callers pass the
// issuer and client per call.
package sso

import (
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

// Discovery is the subset of the provider metadata the flow uses.
type Discovery struct {
	Issuer                string `json:"issuer"`
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
	UserinfoEndpoint      string `json:"userinfo_endpoint"`
}

// Claims are the identity claims Multica reads from a verified login.
type Claims struct {
	Subject       string
	Email         string
	EmailVerified bool
	Name          string
	Picture       string
}

// Tokens is the token endpoint response.
type Tokens struct {
	AccessToken string `json:"access_token"`
	IDToken     string `json:"id_token"`
	TokenType   string `json:"token_type"`
}

var (
	// ErrNonceMismatch means the ID token was not minted for this login.
	ErrNonceMismatch = errors.New("sso: id token nonce mismatch")
	// ErrNoSubject means the provider returned no stable subject.
	ErrNoSubject = errors.New("sso: id token has no subject")

	errUnknownKey = errors.New("sso: unknown signing key")
)

const (
	metadataTTL  = 10 * time.Minute
	maxBodyBytes = 1 << 20
)

// validMethods are the ID token algorithms accepted. "none" and HMAC are
// excluded: HMAC would make the client secret a signing key.
var validMethods = []string{"RS256", "RS384", "RS512", "PS256", "PS384", "PS512", "ES256", "ES384", "ES512"}

type providerEntry struct {
	discovery Discovery
	keys      map[string]crypto.PublicKey
	fetchedAt time.Time
}

// Client performs OIDC calls and caches provider metadata and keys per issuer.
// The zero value is not usable; call NewClient.
type Client struct {
	HTTP *http.Client
	// Now is overridable for tests.
	Now func() time.Time

	mu        sync.Mutex
	providers map[string]*providerEntry
}

func NewClient(httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	return &Client{HTTP: httpClient, Now: time.Now, providers: map[string]*providerEntry{}}
}

func normalizeIssuer(issuer string) string {
	return strings.TrimRight(strings.TrimSpace(issuer), "/")
}

// Discover fetches (or returns cached) provider metadata. The document's
// issuer must match the configured one, as OIDC Discovery requires.
func (c *Client) Discover(ctx context.Context, issuer string) (Discovery, error) {
	entry, err := c.provider(ctx, issuer, false)
	if err != nil {
		return Discovery{}, err
	}
	return entry.discovery, nil
}

func (c *Client) provider(ctx context.Context, issuer string, forceKeys bool) (*providerEntry, error) {
	issuer = normalizeIssuer(issuer)
	if issuer == "" {
		return nil, errors.New("sso: issuer is empty")
	}
	c.mu.Lock()
	cached := c.providers[issuer]
	c.mu.Unlock()
	if cached != nil && !forceKeys && c.Now().Sub(cached.fetchedAt) < metadataTTL {
		return cached, nil
	}

	var d Discovery
	if err := c.getJSON(ctx, issuer+"/.well-known/openid-configuration", &d); err != nil {
		return nil, fmt.Errorf("sso: discovery: %w", err)
	}
	if normalizeIssuer(d.Issuer) != issuer {
		return nil, fmt.Errorf("sso: discovery issuer %q does not match %q", d.Issuer, issuer)
	}
	if d.AuthorizationEndpoint == "" || d.TokenEndpoint == "" || d.JWKSURI == "" {
		return nil, errors.New("sso: discovery document is missing endpoints")
	}
	keys, err := c.fetchKeys(ctx, d.JWKSURI)
	if err != nil {
		return nil, err
	}
	entry := &providerEntry{discovery: d, keys: keys, fetchedAt: c.Now()}
	c.mu.Lock()
	c.providers[issuer] = entry
	c.mu.Unlock()
	return entry, nil
}

func (c *Client) getJSON(ctx context.Context, rawURL string, out any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: status %d", rawURL, resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, maxBodyBytes)).Decode(out)
}

type jwk struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	N   string `json:"n"`
	E   string `json:"e"`
	Crv string `json:"crv"`
	X   string `json:"x"`
	Y   string `json:"y"`
}

func (c *Client) fetchKeys(ctx context.Context, jwksURI string) (map[string]crypto.PublicKey, error) {
	var set struct {
		Keys []jwk `json:"keys"`
	}
	if err := c.getJSON(ctx, jwksURI, &set); err != nil {
		return nil, fmt.Errorf("sso: jwks: %w", err)
	}
	keys := map[string]crypto.PublicKey{}
	for _, k := range set.Keys {
		if k.Use != "" && k.Use != "sig" {
			continue
		}
		key, err := parseJWK(k)
		if err != nil {
			continue
		}
		keys[k.Kid] = key
	}
	if len(keys) == 0 {
		return nil, errors.New("sso: jwks has no usable signing keys")
	}
	return keys, nil
}

func parseJWK(k jwk) (crypto.PublicKey, error) {
	switch k.Kty {
	case "RSA":
		n, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil {
			return nil, err
		}
		e, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil {
			return nil, err
		}
		exp := new(big.Int).SetBytes(e)
		if !exp.IsInt64() || exp.Int64() > 1<<31-1 || exp.Int64() < 3 {
			return nil, errors.New("rsa exponent out of range")
		}
		return &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(exp.Int64())}, nil
	case "EC":
		var curve elliptic.Curve
		switch k.Crv {
		case "P-256":
			curve = elliptic.P256()
		case "P-384":
			curve = elliptic.P384()
		case "P-521":
			curve = elliptic.P521()
		default:
			return nil, fmt.Errorf("unsupported curve %q", k.Crv)
		}
		x, err := base64.RawURLEncoding.DecodeString(k.X)
		if err != nil {
			return nil, err
		}
		y, err := base64.RawURLEncoding.DecodeString(k.Y)
		if err != nil {
			return nil, err
		}
		pub := &ecdsa.PublicKey{Curve: curve, X: new(big.Int).SetBytes(x), Y: new(big.Int).SetBytes(y)}
		if !curve.IsOnCurve(pub.X, pub.Y) {
			return nil, errors.New("ec point not on curve")
		}
		return pub, nil
	default:
		return nil, fmt.Errorf("unsupported key type %q", k.Kty)
	}
}

// RandomToken returns a URL-safe random string with n bytes of entropy.
func RandomToken(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

// PKCEChallenge is the S256 code challenge for verifier (RFC 7636).
func PKCEChallenge(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// AuthCodeURL is the authorization request for the code flow with PKCE.
func AuthCodeURL(d Discovery, clientID, redirectURI, scopes, state, nonce, verifier string) string {
	q := url.Values{}
	q.Set("response_type", "code")
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("scope", scopes)
	q.Set("state", state)
	q.Set("nonce", nonce)
	q.Set("code_challenge", PKCEChallenge(verifier))
	q.Set("code_challenge_method", "S256")
	sep := "?"
	if strings.Contains(d.AuthorizationEndpoint, "?") {
		sep = "&"
	}
	return d.AuthorizationEndpoint + sep + q.Encode()
}

// Exchange redeems an authorization code at the token endpoint, sending the
// client credentials with HTTP Basic auth (client_secret_basic).
func (c *Client) Exchange(ctx context.Context, d Discovery, clientID, clientSecret, redirectURI, code, verifier string) (Tokens, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", redirectURI)
	form.Set("code_verifier", verifier)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return Tokens{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.SetBasicAuth(url.QueryEscape(clientID), url.QueryEscape(clientSecret))
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return Tokens{}, fmt.Errorf("sso: token exchange: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodyBytes))
	if err != nil {
		return Tokens{}, fmt.Errorf("sso: token exchange: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return Tokens{}, fmt.Errorf("sso: token exchange: status %d", resp.StatusCode)
	}
	var tokens Tokens
	if err := json.Unmarshal(body, &tokens); err != nil {
		return Tokens{}, fmt.Errorf("sso: token exchange: %w", err)
	}
	if tokens.IDToken == "" {
		return Tokens{}, errors.New("sso: token response has no id_token")
	}
	return tokens, nil
}

type idTokenClaims struct {
	jwt.RegisteredClaims
	Nonce         string `json:"nonce"`
	Email         string `json:"email"`
	EmailVerified any    `json:"email_verified"`
	Name          string `json:"name"`
	Picture       string `json:"picture"`
}

// boolClaim accepts the boolean form and the string form some providers send.
func boolClaim(v any) bool {
	switch t := v.(type) {
	case bool:
		return t
	case string:
		return strings.EqualFold(t, "true")
	default:
		return false
	}
}

// Verify checks the ID token's signature, issuer, audience, expiry and nonce,
// and returns its identity claims. When the token carries no email, the
// userinfo endpoint is asked with the access token.
func (c *Client) Verify(ctx context.Context, issuer, clientID string, tokens Tokens, nonce string) (Claims, error) {
	entry, err := c.provider(ctx, issuer, false)
	if err != nil {
		return Claims{}, err
	}
	claims := &idTokenClaims{}
	parse := func(e *providerEntry) error {
		_, err := jwt.ParseWithClaims(tokens.IDToken, claims, func(t *jwt.Token) (any, error) {
			kid, _ := t.Header["kid"].(string)
			if key, ok := e.keys[kid]; ok {
				return key, nil
			}
			if kid == "" && len(e.keys) == 1 {
				for _, key := range e.keys {
					return key, nil
				}
			}
			return nil, fmt.Errorf("%w %q", errUnknownKey, kid)
		},
			jwt.WithValidMethods(validMethods),
			jwt.WithIssuer(entry.discovery.Issuer),
			jwt.WithAudience(clientID),
			jwt.WithExpirationRequired(),
			jwt.WithLeeway(time.Minute),
			jwt.WithTimeFunc(c.Now),
		)
		return err
	}
	if err := parse(entry); err != nil {
		// A rotated key is not in the cached set yet: refetch once.
		if !errors.Is(err, errUnknownKey) {
			return Claims{}, fmt.Errorf("sso: id token: %w", err)
		}
		refreshed, refreshErr := c.provider(ctx, issuer, true)
		if refreshErr != nil {
			return Claims{}, refreshErr
		}
		claims = &idTokenClaims{}
		if err := parse(refreshed); err != nil {
			return Claims{}, fmt.Errorf("sso: id token: %w", err)
		}
	}
	if claims.Nonce == "" || claims.Nonce != nonce {
		return Claims{}, ErrNonceMismatch
	}
	if claims.Subject == "" {
		return Claims{}, ErrNoSubject
	}
	out := Claims{
		Subject:       claims.Subject,
		Email:         strings.ToLower(strings.TrimSpace(claims.Email)),
		EmailVerified: boolClaim(claims.EmailVerified),
		Name:          claims.Name,
		Picture:       claims.Picture,
	}
	if out.Email == "" && entry.discovery.UserinfoEndpoint != "" && tokens.AccessToken != "" {
		if err := c.fillFromUserinfo(ctx, entry.discovery.UserinfoEndpoint, tokens.AccessToken, &out); err != nil {
			return Claims{}, err
		}
	}
	return out, nil
}

func (c *Client) fillFromUserinfo(ctx context.Context, endpoint, accessToken string, out *Claims) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return fmt.Errorf("sso: userinfo: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("sso: userinfo: status %d", resp.StatusCode)
	}
	var info struct {
		Sub           string `json:"sub"`
		Email         string `json:"email"`
		EmailVerified any    `json:"email_verified"`
		Name          string `json:"name"`
		Picture       string `json:"picture"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxBodyBytes)).Decode(&info); err != nil {
		return fmt.Errorf("sso: userinfo: %w", err)
	}
	// Userinfo must describe the same subject as the ID token (OIDC Core 5.3.2).
	if info.Sub != out.Subject {
		return errors.New("sso: userinfo subject mismatch")
	}
	out.Email = strings.ToLower(strings.TrimSpace(info.Email))
	out.EmailVerified = boolClaim(info.EmailVerified)
	if out.Name == "" {
		out.Name = info.Name
	}
	if out.Picture == "" {
		out.Picture = info.Picture
	}
	return nil
}
