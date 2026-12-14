package handler

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/golang-jwt/jwt/v5"

	"github.com/multica-ai/multica/server/internal/auth"
)

func newTestPKCEPair(t *testing.T) (verifier, challenge string) {
	t.Helper()
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		t.Fatalf("rand: %v", err)
	}
	verifier = base64.RawURLEncoding.EncodeToString(raw)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func cleanupCLILoginCodes(t *testing.T) {
	t.Helper()
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM cli_login_code WHERE user_id = $1`, parseUUID(testUserID))
	})
}

func mintCLILoginCode(t *testing.T, challenge string) CreateCLILoginCodeResponse {
	t.Helper()
	w := httptest.NewRecorder()
	testHandler.CreateCLILoginCode(w, newRequest("POST", "/api/cli-login-code", map[string]any{"code_challenge": challenge}))
	if w.Code != http.StatusOK {
		t.Fatalf("CreateCLILoginCode status = %d, want 200 (body: %s)", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("CreateCLILoginCode Cache-Control = %q, want no-store", got)
	}
	var resp CreateCLILoginCodeResponse
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode mint response: %v", err)
	}
	return resp
}

// exchangeCLILoginCode calls the public exchange endpoint the way the CLI
// does: no session credential on the request.
func exchangeCLILoginCode(code, verifier string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"code": code, "code_verifier": verifier})
	req := httptest.NewRequest("POST", "/auth/cli-login", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	testHandler.ExchangeCLILoginCode(w, req)
	return w
}

func TestCLILoginCode_RoundTripIsSingleUse(t *testing.T) {
	if testHandler == nil {
		t.Skip("no database connection")
	}
	cleanupCLILoginCodes(t)
	verifier, challenge := newTestPKCEPair(t)

	minted := mintCLILoginCode(t, challenge)
	if len(minted.Code) != 32 || !isCLILoginCodeShape(minted.Code) {
		t.Fatalf("minted code %q is not 32 base32 characters", minted.Code)
	}
	if minted.ExpiresIn != int(cliLoginCodeTTL.Seconds()) {
		t.Fatalf("expires_in = %d, want %d", minted.ExpiresIn, int(cliLoginCodeTTL.Seconds()))
	}

	// Only the digest is stored, never the code itself.
	var storedHash, storedChallenge string
	if err := testPool.QueryRow(context.Background(),
		`SELECT code_hash, code_challenge FROM cli_login_code WHERE user_id = $1`, parseUUID(testUserID),
	).Scan(&storedHash, &storedChallenge); err != nil {
		t.Fatalf("load stored code: %v", err)
	}
	if storedHash != auth.HashToken(minted.Code) || storedChallenge != challenge {
		t.Fatalf("stored row = (%q, %q), want digest of the code bound to the challenge", storedHash, storedChallenge)
	}

	// Users may paste the code with surrounding whitespace or in lower case.
	w := exchangeCLILoginCode("  "+strings.ToLower(minted.Code)+"\n", verifier)
	if w.Code != http.StatusOK {
		t.Fatalf("exchange status = %d, want 200 (body: %s)", w.Code, w.Body.String())
	}
	if got := w.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("exchange Cache-Control = %q, want no-store", got)
	}
	var login LoginResponse
	if err := json.Unmarshal(w.Body.Bytes(), &login); err != nil {
		t.Fatalf("decode exchange response: %v", err)
	}
	claims := jwt.MapClaims{}
	if _, err := jwt.ParseWithClaims(login.Token, claims, func(*jwt.Token) (any, error) { return auth.JWTSecret(), nil }); err != nil {
		t.Fatalf("exchange returned an invalid session token: %v", err)
	}
	if claims["sub"] != testUserID {
		t.Fatalf("session token sub = %v, want %s", claims["sub"], testUserID)
	}

	// Redeeming again, even with the right verifier, must fail.
	if w := exchangeCLILoginCode(minted.Code, verifier); w.Code != http.StatusBadRequest {
		t.Fatalf("second exchange status = %d, want 400 (body: %s)", w.Code, w.Body.String())
	}
}

// The code alone is not enough: without the verifier held by the CLI that
// started the login, it cannot be redeemed — and a failed attempt does not
// burn the code for that CLI.
func TestCLILoginCode_RequiresMatchingVerifier(t *testing.T) {
	if testHandler == nil {
		t.Skip("no database connection")
	}
	cleanupCLILoginCodes(t)
	verifier, challenge := newTestPKCEPair(t)
	otherVerifier, _ := newTestPKCEPair(t)

	minted := mintCLILoginCode(t, challenge)
	for name, v := range map[string]string{
		"other verifier":     otherVerifier,
		"challenge as value": challenge,
		"missing":            "",
		"too short":          verifier[:42],
		"invalid characters": verifier[:42] + "!",
	} {
		if w := exchangeCLILoginCode(minted.Code, v); w.Code != http.StatusBadRequest {
			t.Fatalf("%s: exchange status = %d, want 400 (body: %s)", name, w.Code, w.Body.String())
		} else if strings.Contains(w.Body.String(), `"token"`) {
			t.Fatalf("%s: rejected exchange leaked a token: %s", name, w.Body.String())
		}
	}

	if w := exchangeCLILoginCode(minted.Code, verifier); w.Code != http.StatusOK {
		t.Fatalf("exchange with the right verifier status = %d, want 200 (body: %s)", w.Code, w.Body.String())
	}
}

func TestCLILoginCode_ExpiredCodeIsRejected(t *testing.T) {
	if testHandler == nil {
		t.Skip("no database connection")
	}
	cleanupCLILoginCodes(t)
	verifier, challenge := newTestPKCEPair(t)

	minted := mintCLILoginCode(t, challenge)
	if _, err := testPool.Exec(context.Background(),
		`UPDATE cli_login_code SET expires_at = now() - interval '1 second' WHERE code_hash = $1`, auth.HashToken(minted.Code),
	); err != nil {
		t.Fatalf("expire code: %v", err)
	}
	if w := exchangeCLILoginCode(minted.Code, verifier); w.Code != http.StatusBadRequest {
		t.Fatalf("expired exchange status = %d, want 400 (body: %s)", w.Code, w.Body.String())
	}
}

func TestCreateCLILoginCode_RejectsBadChallengeAndMachineActors(t *testing.T) {
	if testHandler == nil {
		t.Skip("no database connection")
	}
	cleanupCLILoginCodes(t)
	_, challenge := newTestPKCEPair(t)
	countCodes := func() int {
		var n int
		if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM cli_login_code WHERE user_id = $1`, parseUUID(testUserID)).Scan(&n); err != nil {
			t.Fatalf("count codes: %v", err)
		}
		return n
	}
	before := countCodes()

	for name, c := range map[string]string{
		"missing":       "",
		"plain":         "plain",
		"not a digest":  base64.RawURLEncoding.EncodeToString([]byte("sixteen byte val")),
		"padded base64": base64.URLEncoding.EncodeToString(make([]byte, 32)),
	} {
		w := httptest.NewRecorder()
		testHandler.CreateCLILoginCode(w, newRequest("POST", "/api/cli-login-code", map[string]any{"code_challenge": c}))
		if w.Code != http.StatusBadRequest {
			t.Fatalf("%s challenge: status = %d, want 400 (body: %s)", name, w.Code, w.Body.String())
		}
	}

	for _, source := range []string{"task_token", "mcp"} {
		req := newRequest("POST", "/api/cli-login-code", map[string]any{"code_challenge": challenge})
		req.Header.Set("X-Actor-Source", source)
		w := httptest.NewRecorder()
		testHandler.CreateCLILoginCode(w, req)
		if w.Code != http.StatusForbidden {
			t.Fatalf("%s: status = %d, want 403 (body: %s)", source, w.Code, w.Body.String())
		}
		if strings.Contains(w.Body.String(), `"code"`) {
			t.Fatalf("%s: rejected request leaked a code: %s", source, w.Body.String())
		}
	}

	if after := countCodes(); after != before {
		t.Fatalf("cli_login_code rows changed %d -> %d; rejected requests must have no side effect", before, after)
	}
}

func TestPKCES256ChallengeFromVerifier_RFC7636Vector(t *testing.T) {
	// RFC 7636 Appendix B.
	got, ok := pkceS256ChallengeFromVerifier("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk")
	if !ok || got != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" {
		t.Fatalf("challenge = %q, %v; want the RFC 7636 Appendix B value", got, ok)
	}
	if !isPKCES256Challenge(got) {
		t.Fatalf("isPKCES256Challenge rejected a valid S256 challenge")
	}
}

// An email taken off the access allowlist after its code was minted cannot
// finish the login: the exchange applies the same gate as every sign-in.
func TestCLILoginCode_RejectsEmailOffAccessAllowlist(t *testing.T) {
	if testHandler == nil {
		t.Skip("no database connection")
	}
	cleanupCLILoginCodes(t)
	verifier, challenge := newTestPKCEPair(t)
	minted := mintCLILoginCode(t, challenge)

	allowlist, err := auth.ParseAccessAllowlist("*@allowed.example", nil)
	if err != nil {
		t.Fatal(err)
	}
	auth.SetAccessAllowlist(allowlist)
	t.Cleanup(func() { auth.SetAccessAllowlist(nil) })

	w := exchangeCLILoginCode(minted.Code, verifier)
	if w.Code != http.StatusForbidden {
		t.Fatalf("exchange status = %d, want 403 (body: %s)", w.Code, w.Body.String())
	}
	if strings.Contains(w.Body.String(), `"token"`) {
		t.Fatalf("rejected exchange leaked a token: %s", w.Body.String())
	}
}

func TestCLILoginCode_RejectsOversizedBodies(t *testing.T) {
	if testHandler == nil {
		t.Skip("no database connection")
	}
	cleanupCLILoginCodes(t)
	huge := strings.Repeat("a", cliLoginRequestBodyLimit)

	w := httptest.NewRecorder()
	testHandler.CreateCLILoginCode(w, newRequest("POST", "/api/cli-login-code", map[string]any{"code_challenge": huge}))
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid request body") {
		t.Fatalf("oversized mint status = %d, want 400 invalid request body (body: %s)", w.Code, w.Body.String())
	}
	if w := exchangeCLILoginCode(huge, huge); w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "invalid request body") {
		t.Fatalf("oversized exchange status = %d, want 400 invalid request body (body: %s)", w.Code, w.Body.String())
	}
}
