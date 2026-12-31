package handler

import (
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func localLoginCodeTestHandler(t *testing.T, enabled string) *Handler {
	t.Helper()
	t.Setenv("MULTICA_LOCAL_LOGIN_CODE_ENABLED", enabled)
	t.Setenv("MULTICA_DEV_VERIFICATION_CODE", "")
	t.Setenv("APP_ENV", "production")
	t.Setenv("MULTICA_APP_URL", "http://localhost:3000")
	t.Setenv("FRONTEND_ORIGIN", "http://localhost:3000")
	t.Setenv("RESEND_API_KEY", "")
	t.Setenv("SMTP_HOST", "")
	h := *testHandler
	h.cfg = Config{
		AllowSignup: true,
		AppURL:      "http://localhost:3000",
		PublicURL:   "http://localhost:8080",
	}
	h.EmailService = service.NewEmailService()
	return &h
}

func localLoginCodeRequest(email string) *http.Request {
	req := testutil.JSONRequest(http.MethodPost, "/auth/send-code", map[string]string{"email": email})
	req.Header.Set("Origin", "http://localhost:3000")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	req.Header.Set("Sec-Fetch-Mode", "cors")
	req.Header.Set("Sec-Fetch-Dest", "empty")
	// A local Docker/Next.js proxy is a permitted topology. The operator's
	// loopback-only ingress, not a private peer address, is the trust boundary.
	req.RemoteAddr = "172.19.0.5:4321"
	return req
}

func TestSendCodeLocalLoginCodeVerifiesInProduction(t *testing.T) {
	h := localLoginCodeTestHandler(t, "true")
	codes := make(map[string]string)
	for range 2 {
		_, email := newTwoFactorUser(t)
		var response map[string]string
		rec := testutil.Call(t, h.SendCode, localLoginCodeRequest(email)).Want(http.StatusOK).JSON(&response)
		code := response["local_verification_code"]
		if !isSixDigitCode(code) {
			t.Fatal("expected the generated six-digit local code")
		}
		stored, err := h.Queries.GetLatestVerificationCode(t.Context(), db.GetLatestVerificationCodeParams{
			Email: email, Purpose: auth.VerificationPurposeLogin,
		})
		if err != nil {
			t.Fatal(err)
		}
		if stored.Code != "" || !auth.VerifyVerificationCodeHash(email, code, stored.CodeHash) {
			t.Fatal("expected only a login digest matching this request")
		}
		if response["message"] != "Verification code sent" || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatal("expected normal success message and non-cacheable code response")
		}
		codes[email] = code
	}

	for email, code := range codes {
		var login LoginResponse
		req := testutil.JSONRequest(http.MethodPost, "/auth/verify-code", map[string]string{"email": email, "code": code})
		testutil.Call(t, h.VerifyCode, req).Want(http.StatusOK).JSON(&login)
		if login.User.Email != email || login.Token == "" {
			t.Fatal("local code did not authenticate its own user")
		}
		req = testutil.JSONRequest(http.MethodPost, "/auth/verify-code", map[string]string{"email": email, "code": code})
		testutil.Call(t, h.VerifyCode, req).Want(http.StatusBadRequest)
	}
}

func TestSendCodeLocalLoginCodePreservesNormalResponse(t *testing.T) {
	for _, tt := range []struct {
		name    string
		enabled string
		change  func(*Handler, *http.Request)
	}{
		{name: "default off"},
		{name: "explicit false", enabled: "false"},
		{name: "numeric opt-in rejected", enabled: "1"},
		{name: "uppercase opt-in rejected", enabled: "TRUE"},
		{name: "non-loopback app and matching browser", enabled: "true", change: func(h *Handler, req *http.Request) {
			h.cfg.AppURL = "https://app.example.test"
			req.Header.Set("Origin", h.cfg.AppURL)
		}},
		{name: "custom sender", enabled: "true", change: func(h *Handler, _ *http.Request) {
			h.EmailService.SetVerificationCodeSender(func(string, string) error { return nil })
		}},
		{name: "public browser origin", enabled: "true", change: func(_ *Handler, req *http.Request) {
			req.Header.Set("Origin", "https://example.com")
		}},
		{name: "cloud connection configured", enabled: "true", change: func(h *Handler, _ *http.Request) {
			h.cfg.CloudURL = "https://cloud.example.test"
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			h := localLoginCodeTestHandler(t, tt.enabled)
			_, email := newTwoFactorUser(t)
			req := localLoginCodeRequest(email)
			if tt.change != nil {
				tt.change(h, req)
			}
			var response map[string]string
			testutil.Call(t, h.SendCode, req).Want(http.StatusOK).JSON(&response)
			if len(response) != 1 || response["message"] != "Verification code sent" {
				t.Fatal("ineligible request changed the normal response or exposed a code")
			}
		})
	}
}

func TestSendCodeLocalLoginCodeDoesNotExposeCodeOnError(t *testing.T) {
	h := localLoginCodeTestHandler(t, "true")
	_, email := newTwoFactorUser(t)
	testutil.Call(t, h.SendCode, localLoginCodeRequest(email)).Want(http.StatusOK)

	for _, tt := range []struct {
		email  string
		status int
	}{
		{email, http.StatusTooManyRequests},
		{"", http.StatusBadRequest},
	} {
		var response map[string]string
		testutil.Call(t, h.SendCode, localLoginCodeRequest(tt.email)).Want(tt.status).JSON(&response)
		if _, exposed := response["local_verification_code"]; exposed {
			t.Fatal("error response exposed a code")
		}
		if response["error"] == "" {
			t.Fatal("expected the existing error response")
		}
	}
}

func TestSendCodeLocalLoginCodeRequiresSecondFactor(t *testing.T) {
	enableTwoFactor(t)
	outbox := captureAccountEmails(t)
	userID, email := newTwoFactorUser(t)
	secret, _ := enrollTwoFactor(t, outbox, userID)
	h := localLoginCodeTestHandler(t, "true")
	var response map[string]string
	testutil.Call(t, h.SendCode, localLoginCodeRequest(email)).Want(http.StatusOK).JSON(&response)
	req := testutil.JSONRequest(http.MethodPost, "/auth/verify-code", map[string]string{
		"email": email, "code": response["local_verification_code"],
	})
	challenge := wantSecondFactorChallenge(t, testutil.Call(t, h.VerifyCode, req))
	completeSignIn(t, challenge, twoFactorMethodTOTP, freshTOTP(t, userID, secret)).Want(http.StatusOK)
}
