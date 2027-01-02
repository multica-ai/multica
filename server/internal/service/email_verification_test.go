package service

import (
	"bytes"
	"io"
	"os"
	"strings"
	"testing"
)

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	defer func() { os.Stdout = orig }()

	fn()

	_ = w.Close()
	var buf bytes.Buffer
	_, _ = io.Copy(&buf, r)
	_ = r.Close()
	return buf.String()
}

// TestSendVerificationCodePreservesSelfHostLogFallback ensures that when
// no email provider is configured (documented Docker/Helm self-host
// first-login path, where APP_ENV defaults to production), generated codes are
// still printed to stdout so operators can sign in.
func TestSendVerificationCodePreservesSelfHostLogFallback(t *testing.T) {
	t.Setenv("RESEND_API_KEY", "")
	t.Setenv("SMTP_HOST", "")
	t.Setenv("MAILGUN_API_KEY", "")
	t.Setenv("MAILGUN_DOMAIN", "")

	const code = "739204"
	for _, appEnv := range []string{"", "production", "development"} {
		t.Run("app_env="+appEnv, func(t *testing.T) {
			t.Setenv("APP_ENV", appEnv)
			svc := NewEmailService()

			var sendErr error
			out := captureStdout(t, func() {
				sendErr = svc.SendVerificationCode("user@example.com", code)
			})
			if sendErr != nil {
				t.Fatalf("SendVerificationCode(APP_ENV=%q) = %v, want nil", appEnv, sendErr)
			}
			if !strings.Contains(out, code) {
				t.Fatalf("expected stdout fallback to include code for APP_ENV=%q, got %q", appEnv, out)
			}
		})
	}
}

// TestSendVerificationCodeNeverLogsCodeWhenSMTPConfigured confirms that when an
// email backend is configured (as in production), SendVerificationCode neither
// prints the code to stdout nor leaks it in returned delivery errors.
func TestSendVerificationCodeNeverLogsCodeWhenSMTPConfigured(t *testing.T) {
	t.Setenv("RESEND_API_KEY", "")
	t.Setenv("SMTP_HOST", "127.0.0.1")
	t.Setenv("SMTP_PORT", "1")
	t.Setenv("SMTP_FROM_EMAIL", "noreply@example.com")
	t.Setenv("APP_ENV", "production")

	const secretCode = "841926"
	svc := NewEmailService()

	var sendErr error
	out := captureStdout(t, func() {
		sendErr = svc.SendVerificationCode("user@example.com", secretCode)
	})
	if sendErr == nil {
		t.Fatal("expected dial error against closed SMTP port")
	}
	if strings.Contains(out, secretCode) {
		t.Fatalf("stdout leaked verification code when SMTP is configured: %q", out)
	}
	if strings.Contains(sendErr.Error(), secretCode) {
		t.Fatalf("error message leaked verification code: %q", sendErr.Error())
	}
}
