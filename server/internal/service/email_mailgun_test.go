package service

import (
	"io"
	"net/http"
	"strings"
	"testing"
)

func configureMailgun(t *testing.T) {
	t.Helper()
	t.Setenv("SMTP_HOST", "")
	t.Setenv("RESEND_API_KEY", "")
	t.Setenv("MAILGUN_API_KEY", "test-mailgun-key")
	t.Setenv("MAILGUN_DOMAIN", "mg.example.com")
	t.Setenv("MAILGUN_REGION", "")
	t.Setenv("MAILGUN_FROM_EMAIL", "")
}

func TestMailgunInvalidConfigDoesNotPrintVerificationCode(t *testing.T) {
	for _, tc := range []struct{ name, key, value string }{
		{"missing key", "MAILGUN_API_KEY", ""},
		{"missing domain", "MAILGUN_DOMAIN", ""},
		{"bad domain", "MAILGUN_DOMAIN", "mg.example.com/other"},
		{"bad region", "MAILGUN_REGION", "unknown"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configureMailgun(t)
			t.Setenv(tc.key, tc.value)
			const code = "163980"
			var err error
			out := captureStdout(t, func() {
				err = NewEmailService().SendVerificationCode("user@example.com", code)
			})
			if strings.Contains(out, code) || strings.Contains(out, "test-mailgun-key") {
				t.Error("Mailgun configuration failure printed a verification code or API key")
			}
			if err == nil || !strings.Contains(err.Error(), tc.key) {
				t.Errorf("want a configuration error naming %s, got %v", tc.key, err)
			}
		})
	}
}

type mailgunTransportFunc func(*http.Request) (*http.Response, error)

func (f mailgunTransportFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	defer r.Body.Close()
	return f(r)
}

func TestMailgunDelivery(t *testing.T) {
	const to = "user@example.com"
	for _, tc := range []struct {
		name, region, host, from, wantFrom string
	}{
		{"default", "", "api.mailgun.net", "", "noreply@mg.example.com"},
		{"EU", "eu", "api.eu.mailgun.net", "team@mg.example.com", "team@mg.example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configureMailgun(t)
			t.Setenv("MAILGUN_REGION", tc.region)
			t.Setenv("MAILGUN_FROM_EMAIL", tc.from)
			t.Setenv("FRONTEND_ORIGIN", "https://multica.example.com")
			svc := NewEmailService()
			if svc.mailgun == nil || svc.mailgun.client.Timeout <= 0 {
				t.Fatal("expected a Mailgun client with a timeout")
			}
			var messages []OutboundEmail
			svc.mailgun.client.Transport = mailgunTransportFunc(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodPost || r.URL.String() != "https://"+tc.host+"/v3/mg.example.com/messages" {
					t.Fatalf("unexpected Mailgun request: %s %s", r.Method, r.URL)
				}
				if user, password, ok := r.BasicAuth(); !ok || user != "api" || password != "test-mailgun-key" {
					t.Fatal("missing Mailgun API authentication")
				}
				if err := r.ParseMultipartForm(1 << 20); err != nil {
					t.Fatal(err)
				}
				if r.FormValue("from") != tc.wantFrom || r.FormValue("to") != to || r.FormValue("subject") == "" {
					t.Error("unexpected Mailgun envelope or missing subject")
				}
				messages = append(messages, OutboundEmail{Subject: r.FormValue("subject"), HTML: r.FormValue("html")})
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody}, nil
			})
			if err := svc.SendVerificationCode(to, "456789"); err != nil {
				t.Fatal(err)
			}
			if err := svc.SendInvitationEmail(to, "Alice", "R&D", "test-invite"); err != nil {
				t.Fatal(err)
			}
			if err := svc.SendAccountDeletionCode(AccountDeletionCodeEmail{To: to, Code: "932104"}); err != nil {
				t.Fatal(err)
			}
			if len(messages) != 3 {
				t.Fatalf("got %d messages, want one per delivery", len(messages))
			}
			if messages[0].Subject != "Your Multica verification code" || !strings.Contains(messages[0].HTML, "456789") ||
				!strings.Contains(messages[1].HTML, "https://multica.example.com/invite/test-invite") ||
				!strings.Contains(messages[1].HTML, "R&amp;D") || !strings.Contains(messages[2].HTML, "932104") {
				t.Error("Mailgun lost rendered message content")
			}
		})
	}
}

func TestMailgunDoesNotFollowRedirectsOrExposeErrorBody(t *testing.T) {
	configureMailgun(t)
	svc := NewEmailService()
	const code = "939020"
	for _, status := range []int{http.StatusTemporaryRedirect, http.StatusUnauthorized, http.StatusTooManyRequests, http.StatusBadGateway} {
		calls := 0
		svc.mailgun.client.Transport = mailgunTransportFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			if calls > 1 {
				t.Fatal("unexpected second delivery attempt")
			}
			return &http.Response{
				StatusCode: status,
				Header:     http.Header{"Location": {"https://other.example.com/messages"}},
				Body:       io.NopCloser(strings.NewReader("private body " + code)),
			}, nil
		})
		var err error
		out := captureStdout(t, func() { err = svc.SendVerificationCode("user@example.com", code) })
		if calls != 1 || err == nil || !strings.Contains(err.Error(), "HTTP ") {
			t.Fatalf("status %d: calls=%d, err=%v", status, calls, err)
		}
		if out != "" || strings.Contains(err.Error(), code) || strings.Contains(err.Error(), "test-mailgun-key") {
			t.Errorf("status %d: provider failure leaked message data", status)
		}
	}
}

func TestMailgunDoesNotReplaceConfiguredProviders(t *testing.T) {
	configureMailgun(t)
	t.Setenv("RESEND_API_KEY", "test-resend-key")
	t.Setenv("RESEND_FROM_EMAIL", "resend@example.com")
	if svc := NewEmailService(); svc.mailgun != nil || svc.client == nil || svc.fromEmail != "resend@example.com" {
		t.Fatal("expected Resend to keep precedence over Mailgun")
	}
	t.Setenv("RESEND_API_KEY", "")
	t.Setenv("SMTP_HOST", "smtp.example.com")
	t.Setenv("SMTP_FROM_EMAIL", "smtp@example.com")
	if svc := NewEmailService(); svc.mailgun != nil || svc.smtpHost == "" || svc.fromEmail != "smtp@example.com" {
		t.Fatal("expected SMTP to keep precedence over Mailgun")
	}
}
