package sso_test

import (
	"context"
	"net/url"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/multica-ai/multica/server/internal/sso"
	"github.com/multica-ai/multica/server/internal/sso/ssotest"
)

func idToken(p *ssotest.Provider, overrides jwt.MapClaims) sso.Tokens {
	claims := jwt.MapClaims{
		"iss": p.Issuer(), "sub": "subject-1", "aud": p.ClientID, "nonce": "n1",
		"iat": time.Now().Unix(), "exp": time.Now().Add(time.Hour).Unix(),
		"email": "Ada@Example.com", "email_verified": true,
	}
	for k, v := range overrides {
		if v == nil {
			delete(claims, k)
		} else {
			claims[k] = v
		}
	}
	return sso.Tokens{IDToken: p.SignIDToken(claims)}
}

func TestVerifyAcceptsValidToken(t *testing.T) {
	p := ssotest.New(t)
	c := sso.NewClient(nil)
	claims, err := c.Verify(context.Background(), p.Issuer(), p.ClientID, idToken(p, nil), "n1")
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if claims.Subject != "subject-1" || claims.Email != "ada@example.com" || !claims.EmailVerified {
		t.Fatalf("claims = %+v", claims)
	}
}

func TestVerifyAcceptsStringEmailVerified(t *testing.T) {
	p := ssotest.New(t)
	claims, err := sso.NewClient(nil).Verify(context.Background(), p.Issuer(), p.ClientID,
		idToken(p, jwt.MapClaims{"email_verified": "true"}), "n1")
	if err != nil || !claims.EmailVerified {
		t.Fatalf("claims = %+v, err = %v", claims, err)
	}
}

func TestVerifyRejects(t *testing.T) {
	p := ssotest.New(t)
	cases := map[string]struct {
		overrides jwt.MapClaims
		nonce     string
	}{
		"wrong nonce":    {nil, "other"},
		"wrong audience": {jwt.MapClaims{"aud": "someone-else"}, "n1"},
		"wrong issuer":   {jwt.MapClaims{"iss": "https://evil.example"}, "n1"},
		"expired":        {jwt.MapClaims{"exp": time.Now().Add(-time.Hour).Unix()}, "n1"},
		"no expiry":      {jwt.MapClaims{"exp": nil}, "n1"},
		"no subject":     {jwt.MapClaims{"sub": nil}, "n1"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := sso.NewClient(nil).Verify(context.Background(), p.Issuer(), p.ClientID, idToken(p, tc.overrides), tc.nonce)
			if err == nil {
				t.Fatalf("expected rejection")
			}
		})
	}
}

func TestVerifyRejectsHMACToken(t *testing.T) {
	p := ssotest.New(t)
	// An attacker who knows the client secret must not be able to mint tokens.
	tok := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"iss": p.Issuer(), "sub": "x", "aud": p.ClientID, "nonce": "n1", "exp": time.Now().Add(time.Hour).Unix(),
	})
	tok.Header["kid"] = p.KID
	signed, _ := tok.SignedString([]byte(p.ClientSecret))
	if _, err := sso.NewClient(nil).Verify(context.Background(), p.Issuer(), p.ClientID, sso.Tokens{IDToken: signed}, "n1"); err == nil {
		t.Fatalf("HS256 token accepted")
	}
}

func TestDiscoverRejectsIssuerMismatch(t *testing.T) {
	p := ssotest.New(t)
	_, err := sso.NewClient(nil).Discover(context.Background(), p.Issuer()+"/other")
	if err == nil {
		t.Fatalf("expected discovery to fail for a different issuer")
	}
}

func TestExchangeChecksPKCE(t *testing.T) {
	p := ssotest.New(t)
	c := sso.NewClient(nil)
	d, err := c.Discover(context.Background(), p.Issuer())
	if err != nil {
		t.Fatalf("discover: %v", err)
	}
	verifier, _ := sso.RandomToken(32)
	code := p.IssueCode(ssotest.Grant{Subject: "s", Nonce: "n", Challenge: sso.PKCEChallenge(verifier), RedirectURI: "https://app/cb"})
	if _, err := c.Exchange(context.Background(), d, p.ClientID, p.ClientSecret, "https://app/cb", code, "wrong-verifier"); err == nil {
		t.Fatalf("exchange accepted a wrong PKCE verifier")
	}
	code = p.IssueCode(ssotest.Grant{Subject: "s", Nonce: "n", Challenge: sso.PKCEChallenge(verifier), RedirectURI: "https://app/cb"})
	if _, err := c.Exchange(context.Background(), d, p.ClientID, p.ClientSecret, "https://app/cb", code, verifier); err != nil {
		t.Fatalf("exchange: %v", err)
	}
}

func TestAuthCodeURL(t *testing.T) {
	d := sso.Discovery{AuthorizationEndpoint: "https://idp/authorize?tenant=a"}
	raw := sso.AuthCodeURL(d, "cid", "https://app/cb", "openid email", "st", "no", "ver")
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	q := u.Query()
	if q.Get("tenant") != "a" || q.Get("code_challenge") != sso.PKCEChallenge("ver") ||
		q.Get("code_challenge_method") != "S256" || q.Get("state") != "st" || q.Get("nonce") != "no" {
		t.Fatalf("unexpected authorize URL %s", raw)
	}
}
