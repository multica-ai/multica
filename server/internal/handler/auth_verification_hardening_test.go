package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func cleanupVerificationTestEmail(t *testing.T, email string) {
	t.Helper()
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = testPool.Exec(ctx, `DELETE FROM verification_code WHERE email = $1`, email)
		_, _ = testPool.Exec(ctx, `DELETE FROM verification_code_send WHERE email = $1`, email)
		_, _ = testPool.Exec(ctx, `DELETE FROM verification_code_lockout WHERE email = $1`, email)
		_, _ = testPool.Exec(ctx, testutil.DeleteUserByEmail, email)
	})
}

func postAuthJSON(h http.HandlerFunc, path string, payload map[string]string) *httptest.ResponseRecorder {
	var buf bytes.Buffer
	_ = json.NewEncoder(&buf).Encode(payload)
	req := httptest.NewRequest(http.MethodPost, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h(w, req)
	return w
}

func TestVerificationCodeLifecycleNoPlaintextInDB(t *testing.T) {
	t.Setenv(devVerificationCodeEnv, "")
	const email = "lifecycle-no-plaintext@multica.ai"
	cleanupVerificationTestEmail(t, email)
	ctx := context.Background()

	// 1. Send code
	w := postAuthJSON(testHandler.SendCode, "/auth/send-code", map[string]string{"email": email})
	if w.Code != http.StatusOK {
		t.Fatalf("SendCode: expected 200, got %d: %s", w.Code, w.Body.String())
	}
	sentCode := lastSentVerificationCode(t, email)

	// Confirm zero plaintext in database.
	var storedCode, storedHash string
	if err := testPool.QueryRow(ctx,
		`SELECT code, code_hash FROM verification_code WHERE email = $1 ORDER BY created_at DESC LIMIT 1`,
		email,
	).Scan(&storedCode, &storedHash); err != nil {
		t.Fatalf("query verification_code: %v", err)
	}
	if storedCode != "" {
		t.Fatalf("plaintext code persisted in DB: %q", storedCode)
	}
	if storedHash != auth.HashVerificationCode(email, sentCode) {
		t.Fatalf("stored code_hash mismatch: got %q", storedHash)
	}
	if storedHash == sentCode {
		t.Fatal("code_hash must not equal plaintext code")
	}

	// 2. Verify succeeds once
	w = postAuthJSON(testHandler.VerifyCode, "/auth/verify-code", map[string]string{"email": email, "code": sentCode})
	if w.Code != http.StatusOK {
		t.Fatalf("VerifyCode (valid): expected 200, got %d: %s", w.Code, w.Body.String())
	}

	// 3. Replaying the same code fails
	w = postAuthJSON(testHandler.VerifyCode, "/auth/verify-code", map[string]string{"email": email, "code": sentCode})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("VerifyCode (replay): expected 400, got %d: %s", w.Code, w.Body.String())
	}

	// 4. Expired code fails
	const expiredEmail = "lifecycle-expired@multica.ai"
	cleanupVerificationTestEmail(t, expiredEmail)
	_, err := testPool.Exec(ctx, `
		INSERT INTO verification_code (email, code, code_hash, expires_at)
		VALUES ($1, '', $2, now() - interval '1 minute')
	`, expiredEmail, auth.HashVerificationCode(expiredEmail, "654321"))
	if err != nil {
		t.Fatalf("insert expired code: %v", err)
	}
	w = postAuthJSON(testHandler.VerifyCode, "/auth/verify-code", map[string]string{"email": expiredEmail, "code": "654321"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("VerifyCode (expired): expected 400, got %d: %s", w.Code, w.Body.String())
	}
}

func TestVerificationCodeRollingDeployLegacyRowFallback(t *testing.T) {
	t.Setenv(devVerificationCodeEnv, "")
	const email = "rolling-deploy-legacy@multica.ai"
	cleanupVerificationTestEmail(t, email)
	ctx := context.Background()

	// Simulate an in-flight row inserted by a pre-upgrade replica during rolling deploy.
	_, err := testPool.Exec(ctx, `
		INSERT INTO verification_code (email, code, code_hash, expires_at)
		VALUES ($1, '246810', '', now() + interval '10 minutes')
	`, email)
	if err != nil {
		t.Fatalf("insert legacy row: %v", err)
	}

	// Wrong code is rejected.
	w := postAuthJSON(testHandler.VerifyCode, "/auth/verify-code", map[string]string{"email": email, "code": "000000"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("legacy row wrong code: expected 400, got %d: %s", w.Code, w.Body.String())
	}

	// Correct legacy code succeeds during transition window.
	w = postAuthJSON(testHandler.VerifyCode, "/auth/verify-code", map[string]string{"email": email, "code": "246810"})
	if w.Code != http.StatusOK {
		t.Fatalf("legacy row valid code: expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestVerifyCodeConcurrent50WrongAttemptsCapped(t *testing.T) {
	t.Setenv(devVerificationCodeEnv, "")
	const email = "concurrent-50-wrong@multica.ai"
	cleanupVerificationTestEmail(t, email)
	ctx := context.Background()

	createVerificationCodeForTest(t, email, "918273")

	const workers = 50
	start := make(chan struct{})
	var wg sync.WaitGroup
	var okCount atomic.Int32

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			w := postAuthJSON(testHandler.VerifyCode, "/auth/verify-code", map[string]string{
				"email": email,
				"code":  "000000",
			})
			if w.Code == http.StatusOK {
				okCount.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()

	if okCount.Load() != 0 {
		t.Fatalf("expected 0 successful logins, got %d", okCount.Load())
	}

	var attempts int32
	if err := testPool.QueryRow(ctx,
		`SELECT attempts FROM verification_code WHERE email = $1 ORDER BY created_at DESC LIMIT 1`,
		email,
	).Scan(&attempts); err != nil {
		t.Fatalf("read attempts: %v", err)
	}
	if attempts != 5 {
		t.Fatalf("concurrent attempts exceeded or missed cap: got %d, want exactly 5", attempts)
	}

	// Even with the correct code, the exhausted row must not verify.
	w := postAuthJSON(testHandler.VerifyCode, "/auth/verify-code", map[string]string{
		"email": email,
		"code":  "918273",
	})
	if w.Code == http.StatusOK {
		t.Fatalf("expected exhausted code to be rejected, got 200")
	}
}

func TestVerifyCodeConcurrent50CorrectAttemptsSingleRedemption(t *testing.T) {
	t.Setenv(devVerificationCodeEnv, "")
	const email = "concurrent-50-correct@multica.ai"
	cleanupVerificationTestEmail(t, email)

	createVerificationCodeForTest(t, email, "554433")

	const workers = 50
	start := make(chan struct{})
	var wg sync.WaitGroup
	var okCount atomic.Int32
	var badReqCount atomic.Int32
	var otherCount atomic.Int32

	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			w := postAuthJSON(testHandler.VerifyCode, "/auth/verify-code", map[string]string{
				"email": email,
				"code":  "554433",
			})
			switch w.Code {
			case http.StatusOK:
				okCount.Add(1)
			case http.StatusBadRequest, http.StatusTooManyRequests:
				badReqCount.Add(1)
			default:
				otherCount.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()

	if okCount.Load() != 1 {
		t.Fatalf("code redeemed %d times under 50 concurrent valid requests; want exactly 1 (rejected=%d, other=%d)",
			okCount.Load(), badReqCount.Load(), otherCount.Load())
	}
	if otherCount.Load() != 0 {
		t.Fatalf("unexpected non-200/400/429 responses: %d", otherCount.Load())
	}
}

func TestVerifyCodePerEmailLockoutBlocksNewCode(t *testing.T) {
	t.Setenv(devVerificationCodeEnv, "")
	const email = "email-lockout-test@multica.ai"
	cleanupVerificationTestEmail(t, email)
	ctx := context.Background()

	h := *testHandler
	h.VerificationLockoutThreshold = 10
	h.VerificationLockoutDuration = 10 * time.Minute

	// First code: 5 wrong attempts.
	createVerificationCodeForTest(t, email, "111111")
	for i := 0; i < 5; i++ {
		w := postAuthJSON(h.VerifyCode, "/auth/verify-code", map[string]string{"email": email, "code": "000000"})
		if w.Code != http.StatusBadRequest {
			t.Fatalf("code #1 attempt %d: expected 400, got %d: %s", i+1, w.Code, w.Body.String())
		}
	}

	// Second code (attacker re-requests a fresh code): 5 more wrong attempts → hits threshold 10.
	createVerificationCodeForTest(t, email, "222222")
	for i := 0; i < 5; i++ {
		w := postAuthJSON(h.VerifyCode, "/auth/verify-code", map[string]string{"email": email, "code": "000000"})
		if w.Code != http.StatusBadRequest {
			t.Fatalf("code #2 attempt %d: expected 400, got %d: %s", i+1, w.Code, w.Body.String())
		}
	}

	// Issue a brand-new valid code while the email is locked out.
	createVerificationCodeForTest(t, email, "333333")
	w := postAuthJSON(h.VerifyCode, "/auth/verify-code", map[string]string{"email": email, "code": "333333"})
	if w.Code != http.StatusTooManyRequests {
		t.Fatalf("new valid code during email lockout: expected 429, got %d: %s", w.Code, w.Body.String())
	}
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header when locked out")
	}

	// Confirm the newly issued code was not consumed while locked out.
	var attempts int32
	if err := testPool.QueryRow(ctx,
		`SELECT attempts FROM verification_code WHERE email = $1 ORDER BY created_at DESC LIMIT 1`,
		email,
	).Scan(&attempts); err != nil {
		t.Fatalf("read newest code attempts: %v", err)
	}
	if attempts != 0 {
		t.Fatalf("locked-out verify request should not consume attempts on the fresh code; got %d", attempts)
	}

	// Once the lockout expires, the valid code succeeds and resets the lockout row.
	if _, err := testPool.Exec(ctx,
		`UPDATE verification_code_lockout SET locked_until = now() - interval '1 second' WHERE email = $1`,
		email,
	); err != nil {
		t.Fatalf("expire lockout: %v", err)
	}
	w = postAuthJSON(h.VerifyCode, "/auth/verify-code", map[string]string{"email": email, "code": "333333"})
	if w.Code != http.StatusOK {
		t.Fatalf("valid code after lockout expiry: expected 200, got %d: %s", w.Code, w.Body.String())
	}

	var remainingLockouts int
	if err := testPool.QueryRow(ctx,
		`SELECT count(*) FROM verification_code_lockout WHERE email = $1`,
		email,
	).Scan(&remainingLockouts); err != nil {
		t.Fatalf("count lockout rows: %v", err)
	}
	if remainingLockouts != 0 {
		t.Fatalf("expected lockout state to be cleared after successful login, got %d rows", remainingLockouts)
	}
}

// Failures that never led to a lock stop counting once they are 24 hours old.
// The hourly cleanup deletes those rows, and the count must come out the same
// when it has not run yet.
func TestVerifyCodeFailuresStartOverAfterADay(t *testing.T) {
	t.Setenv(devVerificationCodeEnv, "")
	h := *testHandler
	h.VerificationLockoutThreshold = 3
	h.VerificationLockoutDuration = 10 * time.Minute

	for _, tc := range []struct {
		idle         string
		wantFailures int
		wantStatus   int
	}{
		{"23 hours 30 minutes", 3, http.StatusTooManyRequests},
		{"24 hours 30 minutes", 1, http.StatusOK},
	} {
		t.Run(tc.idle, func(t *testing.T) {
			email := "idle-failures-" + uuid.NewString()[:8] + "@example.test"
			cleanupVerificationTestEmail(t, email)
			dbfx.Exec(t, `
				INSERT INTO verification_code_lockout (email, consecutive_failures, locked_until, updated_at)
				VALUES ($1, 2, NULL, now() - $2::interval)`, email, tc.idle)
			createVerificationCodeForTest(t, email, "333333")
			verify := func(code string) *httptest.ResponseRecorder {
				return postAuthJSON(h.VerifyCode, "/auth/verify-code", map[string]string{"email": email, "code": code})
			}

			if w := verify("000000"); w.Code != http.StatusBadRequest {
				t.Fatalf("wrong code: expected 400, got %d: %s", w.Code, w.Body.String())
			}
			if n := dbfx.Count(t, `SELECT consecutive_failures FROM verification_code_lockout WHERE email = $1`, email); n != tc.wantFailures {
				t.Errorf("consecutive failures = %d, want %d", n, tc.wantFailures)
			}
			if w := verify("333333"); w.Code != tc.wantStatus {
				t.Errorf("correct code: expected %d, got %d: %s", tc.wantStatus, w.Code, w.Body.String())
			}
		})
	}
}

func TestVerifyCodeWithoutLiveCodeDoesNotLockEmail(t *testing.T) {
	t.Setenv(devVerificationCodeEnv, "")
	const email = "no-live-code-lockout@multica.ai"
	cleanupVerificationTestEmail(t, email)
	ctx := context.Background()

	h := *testHandler
	h.VerificationLockoutThreshold = 3
	h.VerificationLockoutDuration = 10 * time.Minute

	for i := 0; i < 5; i++ {
		w := postAuthJSON(h.VerifyCode, "/auth/verify-code", map[string]string{"email": email, "code": "000000"})
		if w.Code != http.StatusBadRequest {
			t.Fatalf("guess %d without a live code: expected 400, got %d: %s", i+1, w.Code, w.Body.String())
		}
	}

	var lockouts int
	if err := testPool.QueryRow(ctx,
		`SELECT count(*) FROM verification_code_lockout WHERE email = $1`,
		email,
	).Scan(&lockouts); err != nil {
		t.Fatalf("count lockout rows: %v", err)
	}
	if lockouts != 0 {
		t.Fatalf("guesses without a live code must not record lockout failures, got %d rows", lockouts)
	}

	createVerificationCodeForTest(t, email, "424242")
	w := postAuthJSON(h.VerifyCode, "/auth/verify-code", map[string]string{"email": email, "code": "424242"})
	if w.Code != http.StatusOK {
		t.Fatalf("owner's real code after stray guesses: expected 200, got %d: %s", w.Code, w.Body.String())
	}
}

func TestVerifyCodeDevCodeAllowlistEnforced(t *testing.T) {
	t.Setenv(devVerificationCodeEnv, "888888")

	tests := []struct {
		appEnv   string
		wantCode int
	}{
		{"", http.StatusBadRequest},
		{"prod", http.StatusBadRequest},
		{"production", http.StatusBadRequest},
		{"staging", http.StatusBadRequest},
		{"development", http.StatusOK},
		{"dev", http.StatusOK},
		{"local", http.StatusOK},
		{"test", http.StatusOK},
	}

	for _, tt := range tests {
		t.Run("app_env="+tt.appEnv, func(t *testing.T) {
			t.Setenv("APP_ENV", tt.appEnv)
			email := "dev-allowlist-" + tt.appEnv + "@multica.ai"
			cleanupVerificationTestEmail(t, email)
			createVerificationCodeForTest(t, email, "123456")

			w := postAuthJSON(testHandler.VerifyCode, "/auth/verify-code", map[string]string{
				"email": email,
				"code":  "888888",
			})
			if w.Code != tt.wantCode {
				t.Fatalf("APP_ENV=%q: expected %d, got %d: %s", tt.appEnv, tt.wantCode, w.Code, w.Body.String())
			}
		})
	}
}
