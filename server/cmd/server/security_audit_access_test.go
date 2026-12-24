package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/auth"
)

// The security events page opens only to a browser signed in directly, with
// tokens obtained the way clients really obtain them. A sign-in sets the browser cookie and returns a separate token in its body
// (kept by Desktop, forwarded by the login page to a CLI callback); only the
// cookie opens the audit trail, and neither the body token nor a CLI handoff
// minted from the browser session does, however it is sent.
func TestSecurityEventsRefuseSignInHandoffTokens(t *testing.T) {
	ctx := context.Background()
	const email = "security-audit-handoff@multica.test"
	_, _ = testPool.Exec(ctx, `DELETE FROM "user" WHERE email = $1`, email)
	t.Cleanup(func() {
		_, _ = testPool.Exec(context.Background(), `DELETE FROM verification_code WHERE email = $1`, email)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM "user" WHERE email = $1`, email)
	})

	body, _ := json.Marshal(map[string]string{"email": email})
	resp, err := http.Post(testServer.URL+"/auth/send-code", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("send-code: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("send-code: status %d", resp.StatusCode)
	}
	body, _ = json.Marshal(map[string]string{"email": email, "code": lastIntegrationSentCode(t, email)})
	resp, err = http.Post(testServer.URL+"/auth/verify-code", "application/json", bytes.NewReader(body))
	if err != nil {
		t.Fatalf("verify-code: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("verify-code: status %d", resp.StatusCode)
	}
	cookies := map[string]string{}
	for _, c := range resp.Cookies() {
		cookies[c.Name] = c.Value
	}
	var login struct {
		Token string `json:"token"`
	}
	readJSON(t, resp, &login)
	cookieToken := cookies[auth.AuthCookieName]
	if cookieToken == "" || login.Token == "" {
		t.Fatalf("sign-in: auth cookie present %t, body token present %t", cookieToken != "", login.Token != "")
	}
	if cookieToken == login.Token {
		t.Fatal("sign-in returned its browser cookie in the response body")
	}

	// The CLI handoff minted from the browser session (the login page's
	// path for an already signed-in browser).
	req, _ := http.NewRequest(http.MethodPost, testServer.URL+"/api/cli-token", nil)
	req.AddCookie(&http.Cookie{Name: auth.AuthCookieName, Value: cookieToken})
	for _, name := range []string{auth.CSRFCookieName, auth.SessionCSRFCookieName} {
		if v := cookies[name]; v != "" {
			req.AddCookie(&http.Cookie{Name: name, Value: v})
		}
	}
	req.Header.Set(auth.CSRFHeaderName, cookies[auth.SessionCSRFCookieName])
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("cli-token: %v", err)
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("cli-token: status %d", resp.StatusCode)
	}
	var handoff struct {
		Token string `json:"token"`
	}
	readJSON(t, resp, &handoff)

	get := func(t *testing.T, token string, asCookie bool) int {
		t.Helper()
		req, _ := http.NewRequest(http.MethodGet, testServer.URL+"/api/me/security-events", nil)
		if asCookie {
			req.AddCookie(&http.Cookie{Name: auth.AuthCookieName, Value: token})
		} else {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	cases := []struct {
		name     string
		token    string
		asCookie bool
		want     int
	}{
		{"sign-in cookie", cookieToken, true, http.StatusOK},
		{"sign-in body token as cookie", login.Token, true, http.StatusForbidden},
		{"sign-in body token as bearer", login.Token, false, http.StatusForbidden},
		{"CLI handoff as cookie", handoff.Token, true, http.StatusForbidden},
		{"CLI handoff as bearer", handoff.Token, false, http.StatusForbidden},
	}
	for _, tc := range cases {
		if got := get(t, tc.token, tc.asCookie); got != tc.want {
			t.Errorf("%s: status %d, want %d", tc.name, got, tc.want)
		}
	}
	// The body token is still a working session for the client it was
	// handed to.
	req, _ = http.NewRequest(http.MethodGet, testServer.URL+"/api/me", nil)
	req.Header.Set("Authorization", "Bearer "+login.Token)
	if resp, err = http.DefaultClient.Do(req); err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("body token on /api/me: status %d", resp.StatusCode)
	}
}
