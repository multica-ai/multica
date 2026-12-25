package handler

import (
	"bytes"
	"context"
	"crypto/rand"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/twofactor"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// enableTwoFactor switches two-step verification on for the test and gives
// the handler a key to seal authenticator secrets with.
func enableTwoFactor(t *testing.T) {
	t.Helper()
	withFeatureFlag(t, testHandler, featureflags.TwoFactorAuth, true)
	key := make([]byte, secretbox.KeySize)
	if _, err := rand.Read(key); err != nil {
		t.Fatal(err)
	}
	box, err := secretbox.New(key)
	if err != nil {
		t.Fatal(err)
	}
	prev := testHandler.TwoFactorSecretBox
	testHandler.TwoFactorSecretBox = box
	t.Cleanup(func() { testHandler.TwoFactorSecretBox = prev })
}

var twoFactorTables = []string{
	"user_two_factor", "user_totp", "user_recovery_code", "auth_login_challenge", "user_passkey", "user_passkey_ceremony",
}

// newTwoFactorUser creates an account and arranges for every row two-step
// verification stores for it to be removed after the test.
func newTwoFactorUser(t *testing.T, over ...testutil.Cols) (userID, email string) {
	t.Helper()
	email = "two-factor-" + uuid.NewString()[:8] + "@example.test"
	userID = dbfx.User(t, "Two Factor Test", email, over...)
	for _, table := range twoFactorTables {
		dbfx.Cleanup(t, `DELETE FROM `+table+` WHERE user_id = $1`, userID)
	}
	dbfx.Cleanup(t, `DELETE FROM verification_code WHERE email = $1`, email)
	dbfx.Cleanup(t, `DELETE FROM verification_code_lockout WHERE email = $1`, email)
	return userID, email
}

// sessionRequest is a request from the account's signed-in browser session.
func sessionRequest(userID, method, path string, body any) *http.Request {
	return testutil.WithHeaders(testutil.JSONRequest(method, path, body), "X-User-ID", userID, "X-Client-Platform", "web")
}

func currentTOTP(t *testing.T, secret string) string {
	t.Helper()
	code, err := auth.TOTPCode(secret, auth.TOTPStep(time.Now()))
	if err != nil {
		t.Fatal(err)
	}
	return code
}

// freshTOTP returns a code the account has not used yet. A code works once,
// and a test cannot wait 30 seconds for the next one, so this forgets the
// codes the account already used.
func freshTOTP(t *testing.T, userID, secret string) string {
	t.Helper()
	dbfx.Exec(t, `UPDATE user_totp SET last_used_step = 0 WHERE user_id = $1`, userID)
	return currentTOTP(t, secret)
}

// enrollTwoFactor turns two-step verification on through the three setup
// requests and returns the authenticator secret and the recovery codes.
func enrollTwoFactor(t *testing.T, outbox *accountEmailOutbox, userID string) (secret string, recoveryCodes []string) {
	t.Helper()
	testutil.Call(t, testHandler.SendTwoFactorEmailCode, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/email-code", nil)).
		Want(http.StatusOK)
	var setup TOTPSetupResponse
	testutil.Call(t, testHandler.StartTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/setup",
		map[string]string{"email_code": outbox.last(t).Code})).
		Want(http.StatusOK).JSON(&setup)
	var confirmed RecoveryCodesResponse
	testutil.Call(t, testHandler.ConfirmTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/confirm",
		map[string]string{"code": currentTOTP(t, setup.Secret)})).
		Want(http.StatusOK).JSON(&confirmed)
	return setup.Secret, confirmed.RecoveryCodes
}

// passEmailFirstFactor signs in with a valid email code and returns what the
// server answered. The code is stored directly so a test can sign in several
// times without waiting out the resend interval.
func passEmailFirstFactor(t *testing.T, email string) *testutil.Response {
	t.Helper()
	ctx := context.Background()
	const code = "246813"
	if err := testHandler.Queries.InvalidateActiveVerificationCodes(ctx, db.InvalidateActiveVerificationCodesParams{
		Email: email, Purpose: auth.VerificationPurposeLogin,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := testHandler.Queries.CreateVerificationCode(ctx, db.CreateVerificationCodeParams{
		Email:     email,
		CodeHash:  auth.HashVerificationCode(email, code),
		ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(10 * time.Minute), Valid: true},
		Purpose:   auth.VerificationPurposeLogin,
	}); err != nil {
		t.Fatal(err)
	}
	return testutil.Call(t, testHandler.VerifyCode, testutil.JSONRequest(http.MethodPost, "/auth/verify-code",
		map[string]string{"email": email, "code": code}))
}

// wantSecondFactorChallenge checks that a first-factor response withheld the
// session and returns the challenge for the second step.
func wantSecondFactorChallenge(t *testing.T, resp *testutil.Response) string {
	t.Helper()
	body := resp.Want(http.StatusForbidden).Map()
	if body["code"] != twoFactorRequiredCode {
		t.Fatalf("first factor response = %v, want %s", body, twoFactorRequiredCode)
	}
	if _, has := body["token"]; has {
		t.Fatal("the first factor must not return a token when a second factor is required")
	}
	if cookies := resp.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("the first factor must not set cookies when a second factor is required, got %v", cookies)
	}
	challenge, _ := body["challenge"].(string)
	if challenge == "" {
		t.Fatalf("first factor response has no challenge: %v", body)
	}
	return challenge
}

func startSignIn(t *testing.T, email string) string {
	t.Helper()
	return wantSecondFactorChallenge(t, passEmailFirstFactor(t, email))
}

func completeSignIn(t *testing.T, challenge, method, code string) *testutil.Response {
	t.Helper()
	return testutil.Call(t, testHandler.CompleteTwoFactorLogin, testutil.JSONRequest(http.MethodPost, "/auth/two-factor",
		map[string]string{"challenge": challenge, "method": method, "code": code}))
}

func wantTwoFactorError(t *testing.T, resp *testutil.Response, status int, code string) {
	t.Helper()
	if got := resp.Want(status).Map()["code"]; got != code {
		t.Fatalf("error code = %v, want %s: %s", got, code, resp.Text())
	}
}

func twoFactorStatusOf(t *testing.T, userID string) TwoFactorStatusResponse {
	t.Helper()
	var status TwoFactorStatusResponse
	testutil.Call(t, testHandler.GetTwoFactorStatus, sessionRequest(userID, http.MethodGet, "/api/me/two-factor", nil)).
		Want(http.StatusOK).JSON(&status)
	return status
}

func TestTwoFactorEnrollAndSignIn(t *testing.T) {
	enableTwoFactor(t)
	outbox := captureAccountEmails(t)
	userID, email := newTwoFactorUser(t, testutil.Cols{"language": "zh-Hans"})

	if status := twoFactorStatusOf(t, userID); !status.Available || status.Enabled || status.EnabledAt != nil {
		t.Fatalf("status before setup = %+v, want available and off", status)
	}
	// Without two-step verification the first factor is the whole sign-in.
	passEmailFirstFactor(t, email).Want(http.StatusOK)

	// Step 1: the account email is confirmed again, with a code of its own.
	testutil.Call(t, testHandler.SendTwoFactorEmailCode, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/email-code", nil)).
		Want(http.StatusOK)
	codeEmail := outbox.last(t)
	if codeEmail.To != email || len(codeEmail.Code) != 6 || codeEmail.Subject != "开启两步验证的验证码" {
		t.Fatalf("setup code email = to %q code %q subject %q", codeEmail.To, codeEmail.Code, codeEmail.Subject)
	}
	testutil.Call(t, testHandler.SendTwoFactorEmailCode, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/email-code", nil)).
		Want(http.StatusTooManyRequests)
	// A setup code is not a sign-in code.
	if codeEmail.Code != "246813" {
		testutil.Call(t, testHandler.VerifyCode, testutil.JSONRequest(http.MethodPost, "/auth/verify-code",
			map[string]string{"email": email, "code": codeEmail.Code})).Want(http.StatusBadRequest)
	}

	// Step 2: the email code buys an authenticator secret; nothing is on yet.
	wrongEmailCode := "000000"
	if codeEmail.Code == wrongEmailCode {
		wrongEmailCode = "000001"
	}
	wantTwoFactorError(t, testutil.Call(t, testHandler.StartTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/setup",
		map[string]string{"email_code": wrongEmailCode})), http.StatusBadRequest, twoFactorInvalidCode)
	var setup TOTPSetupResponse
	testutil.Call(t, testHandler.StartTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/setup",
		map[string]string{"email_code": codeEmail.Code})).
		Want(http.StatusOK).JSON(&setup)
	if setup.Secret == "" || setup.ExpiresIn != 900 ||
		!strings.HasPrefix(setup.OtpauthURL, "otpauth://totp/Multica:") || !strings.Contains(setup.OtpauthURL, "secret="+setup.Secret) {
		t.Fatalf("setup response = %+v", setup)
	}
	// The email code is spent.
	wantTwoFactorError(t, testutil.Call(t, testHandler.StartTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/setup",
		map[string]string{"email_code": codeEmail.Code})), http.StatusBadRequest, twoFactorInvalidCode)
	// The secret is sealed at rest.
	var sealed []byte
	dbfx.QueryRow(t, `SELECT secret_sealed FROM user_totp WHERE user_id = $1`, userID).Scan(&sealed)
	if len(sealed) == 0 || bytes.Contains(sealed, []byte(setup.Secret)) {
		t.Fatal("the stored authenticator secret must be sealed")
	}
	if status := twoFactorStatusOf(t, userID); status.Enabled {
		t.Fatal("two-step verification must stay off until the authenticator is confirmed")
	}
	passEmailFirstFactor(t, email).Want(http.StatusOK)

	// Step 3: a code from the authenticator turns it on.
	wrongTOTP := "000000"
	if currentTOTP(t, setup.Secret) == wrongTOTP {
		wrongTOTP = "000001"
	}
	wantTwoFactorError(t, testutil.Call(t, testHandler.ConfirmTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/confirm",
		map[string]string{"code": wrongTOTP})), http.StatusBadRequest, twoFactorInvalidCode)
	var confirmed RecoveryCodesResponse
	testutil.Call(t, testHandler.ConfirmTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/confirm",
		map[string]string{"code": currentTOTP(t, setup.Secret)})).
		Want(http.StatusOK).JSON(&confirmed)
	if len(confirmed.RecoveryCodes) != auth.RecoveryCodeCount {
		t.Fatalf("got %d recovery codes, want %d", len(confirmed.RecoveryCodes), auth.RecoveryCodeCount)
	}
	if notice := outbox.last(t); notice.To != email || notice.Subject != "你的 Multica 账号已开启两步验证" {
		t.Fatalf("enabled notice = to %q subject %q", notice.To, notice.Subject)
	}
	status := twoFactorStatusOf(t, userID)
	if !status.Enabled || status.EnabledAt == nil || status.RecoveryCodesRemaining != auth.RecoveryCodeCount {
		t.Fatalf("status after setup = %+v", status)
	}
	// Recovery codes are stored as digests.
	if n := dbfx.Count(t, `SELECT count(*) FROM user_recovery_code WHERE user_id = $1 AND code_hash = ANY($2)`, userID, confirmed.RecoveryCodes); n != 0 {
		t.Fatal("recovery codes must not be stored as issued")
	}
	// Once on, setup cannot be started again.
	wantTwoFactorError(t, testutil.Call(t, testHandler.SendTwoFactorEmailCode, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/email-code", nil)),
		http.StatusConflict, twoFactorAlreadyEnabledCode)
	wantTwoFactorError(t, testutil.Call(t, testHandler.ConfirmTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/confirm",
		map[string]string{"code": currentTOTP(t, setup.Secret)})), http.StatusConflict, twoFactorAlreadyEnabledCode)

	// Signing in: the first factor now returns a challenge, not a session.
	firstFactor := passEmailFirstFactor(t, email)
	challenge := wantSecondFactorChallenge(t, firstFactor)
	body := firstFactor.Map()
	if body["expires_in"] != float64(600) || !slices.Equal(toStrings(body["methods"]), []string{"totp", "recovery_code"}) {
		t.Fatalf("challenge response = %v", body)
	}
	// The challenge is stored as a digest.
	if n := dbfx.Count(t, `SELECT count(*) FROM auth_login_challenge WHERE user_id = $1 AND token_hash = $2`, userID, challenge); n != 0 {
		t.Fatal("the challenge must not be stored as issued")
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM auth_login_challenge WHERE user_id = $1 AND token_hash = $2`, userID, auth.HashToken(challenge)); n != 1 {
		t.Fatalf("stored challenge digests = %d, want 1", n)
	}
	// The challenge is not a session.
	meReq := httptest.NewRequest(http.MethodGet, "/api/me", nil)
	meReq.Header.Set("Authorization", "Bearer "+challenge)
	protected := middleware.Auth(testHandler.Queries, nil, nil)(http.HandlerFunc(testHandler.GetMe))
	testutil.Call(t, protected.ServeHTTP, meReq).Want(http.StatusUnauthorized)

	wantTwoFactorError(t, completeSignIn(t, challenge, twoFactorMethodTOTP, wrongTOTP), http.StatusBadRequest, twoFactorInvalidCode)
	var login LoginResponse
	resp := completeSignIn(t, challenge, twoFactorMethodTOTP, freshTOTP(t, userID, setup.Secret)).Want(http.StatusOK).JSON(&login)
	if login.Token == "" || login.User.ID != userID || login.User.Email != email {
		t.Fatalf("second step response = token present %t, user %+v", login.Token != "", login.User)
	}
	var authCookie *http.Cookie
	for _, cookie := range resp.Result().Cookies() {
		if cookie.Name == auth.AuthCookieName {
			authCookie = cookie
		}
	}
	if authCookie == nil {
		t.Fatal("the second step must set the auth cookie")
	}
	requireSplitLoginSessions(t, authCookie.Value, login.Token)
	meReq = httptest.NewRequest(http.MethodGet, "/api/me", nil)
	meReq.AddCookie(authCookie)
	var me UserResponse
	testutil.Call(t, protected.ServeHTTP, meReq).Want(http.StatusOK).JSON(&me)
	if me.ID != userID {
		t.Fatalf("session resolved to %q, want %q", me.ID, userID)
	}

	// A challenge buys one session.
	wantTwoFactorError(t, completeSignIn(t, challenge, twoFactorMethodTOTP, freshTOTP(t, userID, setup.Secret)),
		http.StatusBadRequest, twoFactorChallengeExpiredCode)
}

func toStrings(v any) []string {
	items, _ := v.([]any)
	out := make([]string, 0, len(items))
	for _, item := range items {
		s, _ := item.(string)
		out = append(out, s)
	}
	return out
}

// An authenticator code is accepted once, even though it stays current for
// up to 90 seconds.
func TestTwoFactorSignInRefusesReplayedCode(t *testing.T) {
	enableTwoFactor(t)
	outbox := captureAccountEmails(t)
	userID, email := newTwoFactorUser(t)
	secret, _ := enrollTwoFactor(t, outbox, userID)

	code := freshTOTP(t, userID, secret)
	completeSignIn(t, startSignIn(t, email), twoFactorMethodTOTP, code).Want(http.StatusOK)
	wantTwoFactorError(t, completeSignIn(t, startSignIn(t, email), twoFactorMethodTOTP, code), http.StatusBadRequest, twoFactorInvalidCode)

	// The code that confirmed setup does not sign in either.
	userID2, email2 := newTwoFactorUser(t)
	secret2, _ := enrollTwoFactor(t, outbox, userID2)
	var lastUsed int64
	dbfx.QueryRow(t, `SELECT last_used_step FROM user_totp WHERE user_id = $1`, userID2).Scan(&lastUsed)
	setupCode, err := auth.TOTPCode(secret2, lastUsed)
	if err != nil {
		t.Fatal(err)
	}
	wantTwoFactorError(t, completeSignIn(t, startSignIn(t, email2), twoFactorMethodTOTP, setupCode), http.StatusBadRequest, twoFactorInvalidCode)
}

func TestTwoFactorRecoveryCodeSignsInOnce(t *testing.T) {
	enableTwoFactor(t)
	outbox := captureAccountEmails(t)
	userID, email := newTwoFactorUser(t)
	_, recoveryCodes := enrollTwoFactor(t, outbox, userID)

	// Typed the way people type: lower case, no separators.
	typed := strings.ToLower(strings.ReplaceAll(recoveryCodes[0], "-", ""))
	completeSignIn(t, startSignIn(t, email), twoFactorMethodRecoveryCode, typed).Want(http.StatusOK)
	notice := outbox.last(t)
	if notice.To != email || notice.Subject != "A recovery code was used on your Multica account" ||
		!strings.Contains(notice.HTML, "You have 9 recovery codes left.") {
		t.Fatalf("recovery code notice = to %q subject %q", notice.To, notice.Subject)
	}
	if status := twoFactorStatusOf(t, userID); status.RecoveryCodesRemaining != auth.RecoveryCodeCount-1 {
		t.Fatalf("recovery codes remaining = %d, want %d", status.RecoveryCodesRemaining, auth.RecoveryCodeCount-1)
	}

	wantTwoFactorError(t, completeSignIn(t, startSignIn(t, email), twoFactorMethodRecoveryCode, recoveryCodes[0]),
		http.StatusBadRequest, twoFactorInvalidCode)
	// A recovery code is not an authenticator code, and the other way round.
	wantTwoFactorError(t, completeSignIn(t, startSignIn(t, email), twoFactorMethodTOTP, recoveryCodes[1]),
		http.StatusBadRequest, twoFactorInvalidCode)
	completeSignIn(t, startSignIn(t, email), twoFactorMethodRecoveryCode, recoveryCodes[1]).Want(http.StatusOK)

	// Another account's recovery code is worth nothing here.
	otherID, _ := newTwoFactorUser(t)
	_, otherCodes := enrollTwoFactor(t, outbox, otherID)
	wantTwoFactorError(t, completeSignIn(t, startSignIn(t, email), twoFactorMethodRecoveryCode, otherCodes[0]),
		http.StatusBadRequest, twoFactorInvalidCode)
}

// A recovery code is spent the moment it is accepted, so that is when the
// account's owner hears about it: also when the change it was offered for is
// abandoned or does not go through.
func TestRecoveryCodeSpentInSettingsIsReported(t *testing.T) {
	enableTwoFactor(t)
	enablePasskeys(t)
	outbox := captureAccountEmails(t)
	userID, email := newTwoFactorUser(t)
	_, codes := enrollTwoFactor(t, outbox, userID)
	subjectsSince := func(from int) []string {
		outbox.mu.Lock()
		defer outbox.mu.Unlock()
		subjects := make([]string, 0, len(outbox.sent)-from)
		for _, msg := range outbox.sent[from:] {
			subjects = append(subjects, msg.Subject)
		}
		return subjects
	}
	sent := func() int { return len(subjectsSince(0)) }
	const used = "A recovery code was used on your Multica account"

	// Starting to add a passkey, and never finishing.
	before := sent()
	beginPasskeyRegistration(t, userID, recoveryCodeProof(codes[0])).Want(http.StatusOK)
	if got := subjectsSince(before); !slices.Equal(got, []string{used}) {
		t.Fatalf("notices after an abandoned setup = %v, want the recovery code notice", got)
	}
	if notice := outbox.last(t); notice.To != email || !strings.Contains(notice.HTML, "You have 9 recovery codes left.") {
		t.Fatalf("recovery code notice = to %q, want it to report 9 codes left", notice.To)
	}
	if status := twoFactorStatusOf(t, userID); status.RecoveryCodesRemaining != auth.RecoveryCodeCount-1 {
		t.Fatalf("recovery codes remaining = %d, want %d", status.RecoveryCodesRemaining, auth.RecoveryCodeCount-1)
	}

	// A change that goes through reports both the code and the change.
	before = sent()
	testutil.Call(t, testHandler.RegenerateRecoveryCodes,
		sessionRequest(userID, http.MethodPost, "/api/me/two-factor/recovery-codes", recoveryCodeProof(codes[1]))).Want(http.StatusOK)
	if got := subjectsSince(before); !slices.Equal(got, []string{used, "Your Multica recovery codes were replaced"}) {
		t.Fatalf("notices after regenerating with a recovery code = %v", got)
	}

	// A code that is not accepted spends nothing and reports nothing.
	before = sent()
	wantTwoFactorError(t, beginPasskeyRegistration(t, userID, recoveryCodeProof(codes[0])), http.StatusBadRequest, twoFactorInvalidCode)
	if got := subjectsSince(before); len(got) != 0 {
		t.Fatalf("notices after a refused recovery code = %v, want none", got)
	}
}

func TestTwoFactorChallengeLimits(t *testing.T) {
	enableTwoFactor(t)
	outbox := captureAccountEmails(t)
	userID, email := newTwoFactorUser(t)
	secret, _ := enrollTwoFactor(t, outbox, userID)

	wantTwoFactorError(t, completeSignIn(t, "not-a-challenge", twoFactorMethodTOTP, freshTOTP(t, userID, secret)),
		http.StatusBadRequest, twoFactorChallengeExpiredCode)
	testutil.Call(t, testHandler.CompleteTwoFactorLogin, testutil.JSONRequest(http.MethodPost, "/auth/two-factor",
		map[string]string{"challenge": startSignIn(t, email), "method": "sms", "code": "123456"})).Want(http.StatusBadRequest)

	// Five wrong codes use a challenge up; the right code then comes too late.
	challenge := startSignIn(t, email)
	for i := 0; i < loginChallengeMaxAttempts; i++ {
		wantTwoFactorError(t, completeSignIn(t, challenge, twoFactorMethodRecoveryCode, "0000-0000-0000-0000"),
			http.StatusBadRequest, twoFactorInvalidCode)
	}
	wantTwoFactorError(t, completeSignIn(t, challenge, twoFactorMethodTOTP, freshTOTP(t, userID, secret)),
		http.StatusBadRequest, twoFactorChallengeExpiredCode)

	// A challenge that ran out of time.
	challenge = startSignIn(t, email)
	dbfx.Exec(t, `UPDATE auth_login_challenge SET expires_at = now() - interval '1 second' WHERE token_hash = $1`, auth.HashToken(challenge))
	wantTwoFactorError(t, completeSignIn(t, challenge, twoFactorMethodTOTP, freshTOTP(t, userID, secret)),
		http.StatusBadRequest, twoFactorChallengeExpiredCode)

	// Signing in again from the first factor still works.
	completeSignIn(t, startSignIn(t, email), twoFactorMethodTOTP, freshTOTP(t, userID, secret)).Want(http.StatusOK)
}

// Failed second factors count per account across challenges and across
// sign-in and settings, and a locked account checks nothing.
func TestTwoFactorLockout(t *testing.T) {
	enableTwoFactor(t)
	outbox := captureAccountEmails(t)
	prevThreshold := testHandler.VerificationLockoutThreshold
	testHandler.VerificationLockoutThreshold = 3
	t.Cleanup(func() { testHandler.VerificationLockoutThreshold = prevThreshold })
	userID, email := newTwoFactorUser(t)
	secret, recoveryCodes := enrollTwoFactor(t, outbox, userID)

	wantTwoFactorError(t, completeSignIn(t, startSignIn(t, email), twoFactorMethodRecoveryCode, "0000-0000-0000-0000"),
		http.StatusBadRequest, twoFactorInvalidCode)
	wantTwoFactorError(t, completeSignIn(t, startSignIn(t, email), twoFactorMethodTOTP, "not-a-code"),
		http.StatusBadRequest, twoFactorInvalidCode)
	wantTwoFactorError(t, testutil.Call(t, testHandler.DisableTwoFactor, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/disable",
		map[string]string{"method": twoFactorMethodRecoveryCode, "code": "0000-0000-0000-0000"})),
		http.StatusBadRequest, twoFactorInvalidCode)

	// Locked: the right codes are refused without being used up.
	locked := completeSignIn(t, startSignIn(t, email), twoFactorMethodRecoveryCode, recoveryCodes[0])
	wantTwoFactorError(t, locked, http.StatusTooManyRequests, twoFactorLockedCode)
	if locked.Header().Get("Retry-After") == "" {
		t.Fatal("a lockout must say when to retry")
	}
	wantTwoFactorError(t, testutil.Call(t, testHandler.DisableTwoFactor, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/disable",
		map[string]string{"method": twoFactorMethodTOTP, "code": freshTOTP(t, userID, secret)})),
		http.StatusTooManyRequests, twoFactorLockedCode)
	if n := dbfx.Count(t, `SELECT count(*) FROM user_recovery_code WHERE user_id = $1 AND used_at IS NULL`, userID); n != auth.RecoveryCodeCount {
		t.Fatalf("unused recovery codes = %d, want %d: a locked account must not spend codes", n, auth.RecoveryCodeCount)
	}

	// Once the lock runs out the same code works, and success clears the count.
	dbfx.Exec(t, `UPDATE user_two_factor SET locked_until = now() - interval '1 second' WHERE user_id = $1`, userID)
	completeSignIn(t, startSignIn(t, email), twoFactorMethodRecoveryCode, recoveryCodes[0]).Want(http.StatusOK)
	var failures int
	var lockedUntil pgtype.Timestamptz
	dbfx.QueryRow(t, `SELECT consecutive_failures, locked_until FROM user_two_factor WHERE user_id = $1`, userID).Scan(&failures, &lockedUntil)
	if failures != 0 || lockedUntil.Valid {
		t.Fatalf("after a successful sign-in: failures = %d, locked = %v; want cleared", failures, lockedUntil.Valid)
	}
}

// The flag is also the way back: off means no second step and no settings,
// with everything people set up kept for when it is turned on again.
func TestTwoFactorSwitchedOff(t *testing.T) {
	enableTwoFactor(t)
	outbox := captureAccountEmails(t)
	userID, email := newTwoFactorUser(t)
	secret, _ := enrollTwoFactor(t, outbox, userID)
	challenge := startSignIn(t, email)

	t.Run("off", func(t *testing.T) {
		withFeatureFlag(t, testHandler, featureflags.TwoFactorAuth, false)

		passEmailFirstFactor(t, email).Want(http.StatusOK)
		if status := twoFactorStatusOf(t, userID); status.Available || status.Enabled {
			t.Fatalf("status with the flag off = %+v, want unavailable and off", status)
		}
		wantTwoFactorError(t, completeSignIn(t, challenge, twoFactorMethodTOTP, freshTOTP(t, userID, secret)),
			http.StatusBadRequest, twoFactorChallengeExpiredCode)
		for _, call := range []struct {
			name string
			h    http.HandlerFunc
			path string
			body any
		}{
			{"email-code", testHandler.SendTwoFactorEmailCode, "/api/me/two-factor/email-code", nil},
			{"setup", testHandler.StartTOTPSetup, "/api/me/two-factor/totp/setup", map[string]string{"email_code": "123456"}},
			{"confirm", testHandler.ConfirmTOTPSetup, "/api/me/two-factor/totp/confirm", map[string]string{"code": "123456"}},
			{"recovery-codes", testHandler.RegenerateRecoveryCodes, "/api/me/two-factor/recovery-codes", map[string]string{"method": "totp", "code": "123456"}},
			{"disable", testHandler.DisableTwoFactor, "/api/me/two-factor/disable", map[string]string{"method": "totp", "code": "123456"}},
		} {
			t.Run(call.name, func(t *testing.T) {
				wantTwoFactorError(t, testutil.Call(t, call.h, sessionRequest(userID, http.MethodPost, call.path, call.body)),
					http.StatusForbidden, twoFactorNotAvailableCode)
			})
		}
	})

	// Back on: the account still needs its second factor.
	if status := twoFactorStatusOf(t, userID); !status.Enabled {
		t.Fatal("turning the flag off must keep what people set up")
	}
	completeSignIn(t, startSignIn(t, email), twoFactorMethodTOTP, freshTOTP(t, userID, secret)).Want(http.StatusOK)
}

// Without the key nobody can set two-step verification up, and an account
// that already has it never gets a session without a second factor.
func TestTwoFactorWithoutSecretKey(t *testing.T) {
	enableTwoFactor(t)
	outbox := captureAccountEmails(t)
	userID, email := newTwoFactorUser(t)
	_, recoveryCodes := enrollTwoFactor(t, outbox, userID)
	newcomer, _ := newTwoFactorUser(t)

	box := testHandler.TwoFactorSecretBox
	testHandler.TwoFactorSecretBox = nil
	t.Cleanup(func() { testHandler.TwoFactorSecretBox = box })

	if status := twoFactorStatusOf(t, newcomer); status.Available || status.Enabled {
		t.Fatalf("status without a key = %+v, want unavailable", status)
	}
	wantTwoFactorError(t, testutil.Call(t, testHandler.SendTwoFactorEmailCode, sessionRequest(newcomer, http.MethodPost, "/api/me/two-factor/email-code", nil)),
		http.StatusForbidden, twoFactorNotAvailableCode)
	wantTwoFactorError(t, testutil.Call(t, testHandler.StartTOTPSetup, sessionRequest(newcomer, http.MethodPost, "/api/me/two-factor/totp/setup",
		map[string]string{"email_code": "123456"})), http.StatusForbidden, twoFactorNotAvailableCode)

	// An account that has it on keeps its settings, so a recovery code can
	// still turn it off. Its authenticator app is still shown as set up, and
	// reported as something this server cannot check.
	if status := twoFactorStatusOf(t, userID); !status.Available || !status.Enabled || status.TOTPAvailable || !status.TOTPEnabled {
		t.Fatalf("status of an enrolled account without a key = %+v, want on with the authenticator app unavailable", status)
	}
	// Signing in offers only what works, and a code sent anyway is turned
	// away as unavailable: it is not a wrong code and does not count as one.
	if methods := signInMethodsOf(t, email); !slices.Equal(methods, []string{twoFactorMethodRecoveryCode}) {
		t.Fatalf("methods offered without a key = %v, want only a recovery code", methods)
	}
	wantTwoFactorError(t, completeSignIn(t, startSignIn(t, email), twoFactorMethodTOTP, "123456"),
		http.StatusForbidden, twoFactorNotAvailableCode)
	if n := dbfx.Count(t, `SELECT consecutive_failures FROM user_two_factor WHERE user_id = $1`, userID); n != 0 {
		t.Fatalf("failed attempts counted = %d, want none for a code nothing could check", n)
	}
	completeSignIn(t, startSignIn(t, email), twoFactorMethodRecoveryCode, recoveryCodes[0]).Want(http.StatusOK)
}

// A setup whose secret this server cannot open, because the key was replaced
// while the setup was under way, cannot be finished. It is answered the way a
// setup that timed out is, and starting again seals a secret with the key in
// use.
func TestAuthenticatorSetupSealedWithAnotherKeyStartsAgain(t *testing.T) {
	enableTwoFactor(t)
	captureAccountEmails(t)
	userID, email := newTwoFactorUser(t)
	startSetup := func() TOTPSetupResponse {
		t.Helper()
		var setup TOTPSetupResponse
		testutil.Call(t, testHandler.StartTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/setup",
			map[string]string{"email_code": storeTwoFactorEmailCode(t, email)})).Want(http.StatusOK).JSON(&setup)
		return setup
	}
	confirm := func(setup TOTPSetupResponse) *testutil.Response {
		t.Helper()
		return testutil.Call(t, testHandler.ConfirmTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/confirm",
			map[string]string{"code": currentTOTP(t, setup.Secret)}))
	}

	setup := startSetup()
	enableTwoFactor(t) // another key

	wantTwoFactorError(t, confirm(setup), http.StatusBadRequest, twoFactorSetupExpiredCode)
	if status := twoFactorStatusOf(t, userID); status.Enabled || status.TOTPEnabled {
		t.Fatalf("status = %+v, want two-step verification still off", status)
	}

	confirm(startSetup()).Want(http.StatusOK)
	if status := twoFactorStatusOf(t, userID); !status.Enabled || !status.TOTPEnabled || !status.TOTPAvailable {
		t.Fatalf("status after starting again = %+v, want the authenticator app set up", status)
	}
}

// Only a signed-in session manages two-step verification: a personal access
// token or an agent's token must not be able to change the second factor.
func TestTwoFactorSettingsRequireASession(t *testing.T) {
	enableTwoFactor(t)
	userID, _ := newTwoFactorUser(t)
	pat := "mul_" + uuid.NewString()
	dbfx.Insert(t, "personal_access_token", testutil.Cols{
		"user_id": userID, "name": "two-factor pat", "token_hash": auth.HashToken(pat), "token_prefix": pat[:12],
	})
	for _, call := range []struct {
		name   string
		h      http.HandlerFunc
		method string
		path   string
		body   any
	}{
		{"status", testHandler.GetTwoFactorStatus, http.MethodGet, "/api/me/two-factor", nil},
		{"email-code", testHandler.SendTwoFactorEmailCode, http.MethodPost, "/api/me/two-factor/email-code", nil},
		{"setup", testHandler.StartTOTPSetup, http.MethodPost, "/api/me/two-factor/totp/setup", map[string]string{"email_code": "123456"}},
		{"confirm", testHandler.ConfirmTOTPSetup, http.MethodPost, "/api/me/two-factor/totp/confirm", map[string]string{"code": "123456"}},
		{"recovery-codes", testHandler.RegenerateRecoveryCodes, http.MethodPost, "/api/me/two-factor/recovery-codes", map[string]string{"method": "totp", "code": "123456"}},
		{"disable", testHandler.DisableTwoFactor, http.MethodPost, "/api/me/two-factor/disable", map[string]string{"method": "totp", "code": "123456"}},
		{"totp-remove", testHandler.RemoveTOTP, http.MethodPost, "/api/me/two-factor/totp/remove", map[string]string{"method": "totp", "code": "123456"}},
		{"passkey-register-begin", testHandler.BeginPasskeyRegistration, http.MethodPost, "/api/me/two-factor/passkeys/register/begin", map[string]string{"email_code": "123456"}},
		{"passkey-register-finish", testHandler.FinishPasskeyRegistration, http.MethodPost, "/api/me/two-factor/passkeys/register/finish", map[string]string{"ceremony": "x"}},
		{"passkey-verify-begin", testHandler.BeginPasskeyVerification, http.MethodPost, "/api/me/two-factor/passkeys/verify/begin", nil},
		{"passkey-rename", testHandler.RenamePasskey, http.MethodPatch, "/api/me/two-factor/passkeys/x", map[string]string{"name": "x"}},
		{"passkey-remove", testHandler.RemovePasskey, http.MethodPost, "/api/me/two-factor/passkeys/x/remove", map[string]string{"method": "totp", "code": "123456"}},
	} {
		t.Run(call.name, func(t *testing.T) {
			serve := middleware.Auth(testHandler.Queries, nil, nil)(call.h)
			patReq := testutil.JSONRequest(call.method, call.path, call.body)
			patReq.Header.Set("Authorization", "Bearer "+pat)
			testutil.Call(t, serve.ServeHTTP, patReq).Want(http.StatusForbidden)

			taskReq := sessionRequest(userID, call.method, call.path, call.body)
			taskReq.Header.Set("X-Actor-Source", "task_token")
			testutil.Call(t, call.h, taskReq).Want(http.StatusForbidden)
		})
	}
}

func TestTwoFactorSetupCanBeRestartedAndExpires(t *testing.T) {
	enableTwoFactor(t)
	outbox := captureAccountEmails(t)
	userID, _ := newTwoFactorUser(t)

	// Nothing to confirm before setup started.
	wantTwoFactorError(t, testutil.Call(t, testHandler.ConfirmTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/confirm",
		map[string]string{"code": "123456"})), http.StatusBadRequest, twoFactorSetupExpiredCode)

	startSetup := func() TOTPSetupResponse {
		t.Helper()
		// Let the next email code through the resend interval.
		dbfx.Exec(t, `UPDATE verification_code SET created_at = created_at - interval '2 minutes' WHERE email = (SELECT email FROM "user" WHERE id = $1)`, userID)
		testutil.Call(t, testHandler.SendTwoFactorEmailCode, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/email-code", nil)).
			Want(http.StatusOK)
		var setup TOTPSetupResponse
		testutil.Call(t, testHandler.StartTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/setup",
			map[string]string{"email_code": outbox.last(t).Code})).
			Want(http.StatusOK).JSON(&setup)
		return setup
	}
	confirm := func(secret string) *testutil.Response {
		t.Helper()
		return testutil.Call(t, testHandler.ConfirmTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/confirm",
			map[string]string{"code": currentTOTP(t, secret)}))
	}

	// Starting again replaces the secret: the first one no longer confirms.
	first := startSetup()
	second := startSetup()
	if first.Secret == second.Secret {
		t.Fatal("restarting setup must issue a new secret")
	}
	if currentTOTP(t, first.Secret) != currentTOTP(t, second.Secret) {
		wantTwoFactorError(t, confirm(first.Secret), http.StatusBadRequest, twoFactorInvalidCode)
	}

	// A setup left unconfirmed for too long has to be started again.
	dbfx.Exec(t, `UPDATE user_totp SET created_at = now() - interval '16 minutes' WHERE user_id = $1`, userID)
	wantTwoFactorError(t, confirm(second.Secret), http.StatusBadRequest, twoFactorSetupExpiredCode)
	if status := twoFactorStatusOf(t, userID); status.Enabled {
		t.Fatal("an expired setup must not turn two-step verification on")
	}

	third := startSetup()
	confirm(third.Secret).Want(http.StatusOK)
	if status := twoFactorStatusOf(t, userID); !status.Enabled {
		t.Fatal("a confirmed setup turns two-step verification on")
	}
}

func TestRegenerateRecoveryCodes(t *testing.T) {
	enableTwoFactor(t)
	outbox := captureAccountEmails(t)
	userID, email := newTwoFactorUser(t)
	secret, oldCodes := enrollTwoFactor(t, outbox, userID)

	regenerate := func(method, code string) *testutil.Response {
		t.Helper()
		return testutil.Call(t, testHandler.RegenerateRecoveryCodes, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/recovery-codes",
			map[string]string{"method": method, "code": code}))
	}
	testutil.Call(t, testHandler.RegenerateRecoveryCodes, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/recovery-codes",
		map[string]string{"method": "totp"})).Want(http.StatusBadRequest)
	wantTwoFactorError(t, regenerate(twoFactorMethodRecoveryCode, "0000-0000-0000-0000"), http.StatusBadRequest, twoFactorInvalidCode)

	var renewed RecoveryCodesResponse
	regenerate(twoFactorMethodTOTP, freshTOTP(t, userID, secret)).Want(http.StatusOK).JSON(&renewed)
	if len(renewed.RecoveryCodes) != auth.RecoveryCodeCount {
		t.Fatalf("got %d recovery codes, want %d", len(renewed.RecoveryCodes), auth.RecoveryCodeCount)
	}
	for _, code := range renewed.RecoveryCodes {
		if slices.Contains(oldCodes, code) {
			t.Fatalf("recovery code %q survived regeneration", code)
		}
	}
	if notice := outbox.last(t); notice.To != email || notice.Subject != "Your Multica recovery codes were replaced" {
		t.Fatalf("regeneration notice = to %q subject %q", notice.To, notice.Subject)
	}
	if status := twoFactorStatusOf(t, userID); status.RecoveryCodesRemaining != auth.RecoveryCodeCount {
		t.Fatalf("recovery codes remaining = %d, want a full set", status.RecoveryCodesRemaining)
	}

	// The old set is gone; the new one signs in.
	wantTwoFactorError(t, completeSignIn(t, startSignIn(t, email), twoFactorMethodRecoveryCode, oldCodes[0]),
		http.StatusBadRequest, twoFactorInvalidCode)
	completeSignIn(t, startSignIn(t, email), twoFactorMethodRecoveryCode, renewed.RecoveryCodes[0]).Want(http.StatusOK)

	// An account without two-step verification has nothing to regenerate.
	plain, _ := newTwoFactorUser(t)
	wantTwoFactorError(t, testutil.Call(t, testHandler.RegenerateRecoveryCodes, sessionRequest(plain, http.MethodPost, "/api/me/two-factor/recovery-codes",
		map[string]string{"method": "totp", "code": "123456"})), http.StatusConflict, twoFactorNotEnabledCode)
}

func TestDisableTwoFactor(t *testing.T) {
	enableTwoFactor(t)
	outbox := captureAccountEmails(t)
	userID, email := newTwoFactorUser(t)
	secret, recoveryCodes := enrollTwoFactor(t, outbox, userID)
	pending := startSignIn(t, email)

	disable := func(method, code string) *testutil.Response {
		t.Helper()
		return testutil.Call(t, testHandler.DisableTwoFactor, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/disable",
			map[string]string{"method": method, "code": code}))
	}
	wantTwoFactorError(t, disable(twoFactorMethodTOTP, "not-a-code"), http.StatusBadRequest, twoFactorInvalidCode)
	if status := twoFactorStatusOf(t, userID); !status.Enabled {
		t.Fatal("a wrong code must leave two-step verification on")
	}

	var status TwoFactorStatusResponse
	disable(twoFactorMethodRecoveryCode, recoveryCodes[3]).Want(http.StatusOK).JSON(&status)
	if !status.Available || status.Enabled || status.EnabledAt != nil || status.RecoveryCodesRemaining != 0 {
		t.Fatalf("status after turning off = %+v", status)
	}
	if notice := outbox.last(t); notice.To != email || notice.Subject != "Two-step verification was turned off for your Multica account" {
		t.Fatalf("disabled notice = to %q subject %q", notice.To, notice.Subject)
	}
	for _, table := range twoFactorTables {
		if n := dbfx.Count(t, `SELECT count(*) FROM `+table+` WHERE user_id = $1`, userID); n != 0 {
			t.Fatalf("%s rows left after turning off = %d", table, n)
		}
	}

	// Signing in is one step again, and the sign-in that was waiting is gone.
	passEmailFirstFactor(t, email).Want(http.StatusOK)
	wantTwoFactorError(t, completeSignIn(t, pending, twoFactorMethodTOTP, currentTOTP(t, secret)),
		http.StatusBadRequest, twoFactorChallengeExpiredCode)
	wantTwoFactorError(t, disable(twoFactorMethodTOTP, currentTOTP(t, secret)), http.StatusConflict, twoFactorNotEnabledCode)

	// It can be set up again, with a new secret.
	dbfx.Exec(t, `UPDATE verification_code SET created_at = created_at - interval '2 minutes' WHERE email = $1`, email)
	newSecret, _ := enrollTwoFactor(t, outbox, userID)
	if newSecret == secret {
		t.Fatal("setting up again must issue a new secret")
	}
	wantSecondFactorChallenge(t, passEmailFirstFactor(t, email))
}

func TestTwoFactorRemoveReportsWhetherItWasOn(t *testing.T) {
	enableTwoFactor(t)
	outbox := captureAccountEmails(t)
	ctx := context.Background()
	userID, email := newTwoFactorUser(t)

	// With it off, all there can be is a setup that was started.
	testutil.Call(t, testHandler.SendTwoFactorEmailCode, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/email-code", nil)).
		Want(http.StatusOK)
	testutil.Call(t, testHandler.StartTOTPSetup, sessionRequest(userID, http.MethodPost, "/api/me/two-factor/totp/setup",
		map[string]string{"email_code": outbox.last(t).Code})).Want(http.StatusOK)
	if wasOn, err := twofactor.Remove(ctx, testHandler.Queries, parseUUID(userID)); err != nil || wasOn {
		t.Fatalf("Remove on an account without it = %v, %v; want false", wasOn, err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM user_totp WHERE user_id = $1`, userID); n != 0 {
		t.Fatalf("authenticator setups left after Remove = %d", n)
	}
	dbfx.Exec(t, `UPDATE verification_code SET created_at = created_at - interval '2 minutes' WHERE email = $1`, email)
	enrollTwoFactor(t, outbox, userID)
	if wasOn, err := twofactor.Remove(ctx, testHandler.Queries, parseUUID(userID)); err != nil || !wasOn {
		t.Fatalf("Remove on an enrolled account = %v, %v; want true", wasOn, err)
	}
	if status := twoFactorStatusOf(t, userID); status.Enabled {
		t.Fatal("Remove must turn two-step verification off")
	}
}

func TestGoogleLoginRequiresSecondFactor(t *testing.T) {
	enableTwoFactor(t)
	outbox := captureAccountEmails(t)
	t.Setenv("GOOGLE_CLIENT_ID", "test-client")
	t.Setenv("GOOGLE_CLIENT_SECRET", "test-secret")
	userID, email := newTwoFactorUser(t)
	secret, _ := enrollTwoFactor(t, outbox, userID)

	h := newTestHandler(Config{AllowSignup: true})
	h.Queries = testHandler.Queries
	h.FeatureFlags = testHandler.FeatureFlags
	h.googleOAuthHTTPClient = &http.Client{Transport: googleRoundTripper(func(req *http.Request) (*http.Response, error) {
		if req.URL.Host == "oauth2.googleapis.com" {
			return googleResponse(req, http.StatusOK, `{"access_token":"test-token"}`), nil
		}
		return googleResponse(req, http.StatusOK, `{"email":"`+email+`"}`), nil
	})}
	googleSignIn := func() *testutil.Response {
		return testutil.Call(t, h.GoogleLogin, httptest.NewRequest(http.MethodPost, "/auth/google",
			strings.NewReader(`{"code":"test-code","redirect_uri":"http://localhost/auth/callback"}`)))
	}

	challenge := wantSecondFactorChallenge(t, googleSignIn())
	var login LoginResponse
	completeSignIn(t, challenge, twoFactorMethodTOTP, freshTOTP(t, userID, secret)).Want(http.StatusOK).JSON(&login)
	if login.Token == "" || login.User.ID != userID {
		t.Fatalf("second step after Google = token present %t, user %+v", login.Token != "", login.User)
	}
	var firstFactor string
	dbfx.QueryRow(t, `SELECT first_factor FROM auth_login_challenge WHERE token_hash = $1`, auth.HashToken(challenge)).Scan(&firstFactor)
	if firstFactor != firstFactorGoogle {
		t.Fatalf("recorded first factor = %q, want %q", firstFactor, firstFactorGoogle)
	}

	// An account without two-step verification signs in with Google alone.
	if _, err := twofactor.Remove(context.Background(), testHandler.Queries, parseUUID(userID)); err != nil {
		t.Fatal(err)
	}
	googleSignIn().Want(http.StatusOK)
}

func TestAccountDeletionRemovesTwoFactor(t *testing.T) {
	installAccountStates(t)
	enableTwoFactor(t)
	outbox := captureAccountEmails(t)
	userID, email := newTwoFactorUser(t)
	dbfx.Cleanup(t, `DELETE FROM account_deletion WHERE user_id = $1`, userID)
	enrollTwoFactor(t, outbox, userID)
	startSignIn(t, email)

	testutil.Call(t, testHandler.SendAccountDeletionCode, deletionRequest(userID, http.MethodPost, "/api/me/deletion/code", map[string]string{"email": email})).
		Want(http.StatusOK)
	testutil.Call(t, testHandler.DeleteAccount, deletionRequest(userID, http.MethodPost, "/api/me/deletion", map[string]any{
		"email": email, "code": outbox.last(t).Code,
	})).Want(http.StatusOK)
	waitAccountDeletionCompleted(t, userID)

	for _, table := range twoFactorTables {
		if n := dbfx.Count(t, `SELECT count(*) FROM `+table+` WHERE user_id = $1`, userID); n != 0 {
			t.Fatalf("%s rows left after account deletion = %d", table, n)
		}
	}
}
