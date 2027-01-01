package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestVerificationWebhookConfiguration(t *testing.T) {
	for _, tc := range []struct {
		name, endpoint, secret string
		valid, enabled         bool
	}{
		{name: "unset", valid: true},
		{name: "valid", endpoint: "https://example.invalid/codes", secret: "synthetic-bearer", valid: true, enabled: true},
		{name: "url only", endpoint: "https://example.invalid"},
		{name: "secret only", secret: "synthetic-bearer"},
		{name: "malformed", endpoint: "https://%zz/sensitive", secret: "synthetic-bearer"},
		{name: "http", endpoint: "http://example.invalid", secret: "synthetic-bearer"},
		{name: "relative", endpoint: "/login", secret: "synthetic-bearer"},
		{name: "missing host", endpoint: "https:///login", secret: "synthetic-bearer"},
		{name: "credentials", endpoint: "https://user:sensitive@example.invalid", secret: "synthetic-bearer"},
		{name: "fragment", endpoint: "https://example.invalid/#sensitive", secret: "synthetic-bearer"},
		{name: "newline", endpoint: "https://example.invalid", secret: "synthetic-bearer\r\nInjected: sensitive"},
		{name: "nul", endpoint: "https://example.invalid", secret: "synthetic-bearer\x00"},
		{name: "spaces", endpoint: "https://example.invalid", secret: " "},
		{name: "tab", endpoint: "https://example.invalid", secret: "synthetic\tbearer"},
		{name: "nonascii", endpoint: "https://example.invalid", secret: "syntheticé"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sender, err := NewVerificationWebhookSender(tc.endpoint, tc.secret, nil)
			if (err == nil) != tc.valid || (sender != nil) != tc.enabled {
				t.Fatal("unexpected configuration result")
			}
			if err != nil && (strings.Contains(err.Error(), "sensitive") || strings.Contains(err.Error(), "synthetic-bearer")) {
				t.Fatal("configuration error leaks input")
			}
		})
	}
}

func TestVerificationWebhookHTTP(t *testing.T) {
	for _, status := range []int{200, 201, 204, 299, 301, 302, 307, 308, 401, 500} {
		t.Run(strconv.Itoa(status), func(t *testing.T) {
			var calls, redirected atomic.Int32
			redirect := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected.Add(1); w.WriteHeader(204) }))
			defer redirect.Close()
			receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer synthetic-bearer" || r.Header.Get("Content-Type") != "application/json" {
					t.Error("invalid request headers or method")
				}
				var payload map[string]any
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Error(err)
				}
				if len(payload) != 4 || payload["email"] != "person@example.invalid" || payload["code"] != "123456" || payload["purpose"] != "login" || payload["expires_in_seconds"] != float64(600) {
					t.Error("unexpected payload")
				}
				w.Header().Set("Location", redirect.URL)
				w.WriteHeader(status)
				io.WriteString(w, "sensitive-remote-body")
			}))
			defer receiver.Close()
			sender, err := NewVerificationWebhookSender(receiver.URL, "synthetic-bearer", receiver.Client().Transport)
			if err != nil {
				t.Fatal(err)
			}
			err = sender(t.Context(), "person@example.invalid", "123456")
			if (err == nil) != (status >= 200 && status < 300) {
				t.Fatal("unexpected delivery result")
			}
			if err != nil && err.Error() != "verification webhook delivery failed" {
				t.Fatal("unbounded error")
			}
			if calls.Load() != 1 || redirected.Load() != 0 {
				t.Fatalf("requests=%d redirected=%d", calls.Load(), redirected.Load())
			}
		})
	}
}

func TestVerificationWebhookTransportFailures(t *testing.T) {
	t.Run("TLS", func(t *testing.T) {
		var calls atomic.Int32
		receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
		defer receiver.Close()
		sender, err := NewVerificationWebhookSender(receiver.URL, "synthetic-bearer", nil)
		if err != nil {
			t.Fatal(err)
		}
		if err = sender(t.Context(), "person@example.invalid", "123456"); err == nil || err.Error() != "verification webhook delivery failed" {
			t.Fatal("TLS must fail closed")
		}
		if calls.Load() != 0 {
			t.Fatal("untrusted receiver reached")
		}
	})
	t.Run("connect", func(t *testing.T) {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := l.Addr().String()
		l.Close()
		sender, err := NewVerificationWebhookSender("https://"+addr+"/sensitive-url", "synthetic-bearer", nil)
		if err != nil {
			t.Fatal(err)
		}
		if err = sender(t.Context(), "person@example.invalid", "123456"); err == nil || err.Error() != "verification webhook delivery failed" {
			t.Fatal("connection must fail closed")
		}
	})
	for _, mode := range []string{"cancelled before send", "cancel in flight", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			var calls atomic.Int32
			received := make(chan struct{})
			finished := make(chan struct{})
			release := make(chan struct{})
			receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				close(received)
				select {
				case <-r.Context().Done():
				case <-release:
				}
				close(finished)
			}))
			defer receiver.Close()
			defer close(release)
			sender, err := NewVerificationWebhookSender(receiver.URL, "synthetic-bearer", receiver.Client().Transport)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			if mode == "cancelled before send" {
				cancel()
			}
			if mode == "cancel in flight" {
				go func() { <-received; cancel() }()
			}
			start := time.Now()
			err = sender(ctx, "person@example.invalid", "123456")
			if err == nil || err.Error() != "verification webhook delivery failed" {
				t.Fatal("expected bounded failure")
			}
			want := int32(1)
			if mode == "cancelled before send" {
				want = 0
			}
			if calls.Load() != want {
				t.Fatalf("requests=%d want=%d", calls.Load(), want)
			}
			if mode == "timeout" && (time.Since(start) < 5*time.Second || time.Since(start) > 8*time.Second) {
				t.Fatal("whole-request timeout must be five seconds")
			}
		})
	}
}

type webhookRoundTripper func(*http.Request) (*http.Response, error)

func (f webhookRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type webhookCloseBody struct {
	closed bool
	io.Reader
}

func (b *webhookCloseBody) Close() error { b.closed = true; return nil }
func TestVerificationWebhookClosesBodyAndDoesNotExposeTransportErrors(t *testing.T) {
	for _, status := range []int{204, 401, 500} {
		body := &webhookCloseBody{Reader: strings.NewReader("sensitive-remote-body")}
		calls := 0
		sender, err := NewVerificationWebhookSender("https://example.invalid/sensitive-url", "synthetic-bearer", webhookRoundTripper(func(r *http.Request) (*http.Response, error) {
			calls++
			return &http.Response{StatusCode: status, Body: body, Header: make(http.Header), Request: r}, nil
		}))
		if err != nil {
			t.Fatal(err)
		}
		err = sender(t.Context(), "person@example.invalid", "123456")
		if (err == nil) != (status == 204) || !body.closed || calls != 1 {
			t.Fatal("body must close after one attempt")
		}
	}
	sender, err := NewVerificationWebhookSender("https://example.invalid/sensitive-url", "synthetic-bearer", webhookRoundTripper(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("123456 synthetic-bearer sensitive-remote-body")
	}))
	if err != nil {
		t.Fatal(err)
	}
	if err = sender(t.Context(), "person@example.invalid", "123456"); err == nil || err.Error() != "verification webhook delivery failed" {
		t.Fatal("transport data leaked")
	}
}

// The login sender does not replace EmailService or alter its backend priority.
// Every recipient and transport here is synthetic and local.
func TestVerificationWebhookEmailCompatibility(t *testing.T) {
	t.Setenv("VERIFICATION_WEBHOOK_URL", "https://example.invalid/login")
	t.Setenv("VERIFICATION_WEBHOOK_SECRET", "synthetic-bearer")
	for _, mode := range []string{"stdout", "resend", "smtp before resend"} {
		t.Run(mode, func(t *testing.T) {
			t.Setenv("SMTP_HOST", "")
			t.Setenv("SMTP_USERNAME", "")
			t.Setenv("SMTP_PASSWORD", "")
			t.Setenv("SMTP_FROM_EMAIL", "sender@example.invalid")
			t.Setenv("RESEND_API_KEY", "")
			var resendCalls atomic.Int32
			receiver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				resendCalls.Add(1)
				if r.Method != "POST" || r.Header.Get("Authorization") != "Bearer synthetic-resend-key" {
					t.Error("unexpected local mail request")
				}
				var payload struct {
					To   []string `json:"to"`
					HTML string   `json:"html"`
				}
				if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
					t.Error(err)
				}
				if len(payload.To) != 1 || payload.To[0] != "person@example.invalid" {
					t.Error("unexpected recipient")
				}
				w.Header().Set("Content-Type", "application/json")
				io.WriteString(w, `{"id":"synthetic-email"}`)
			}))
			defer receiver.Close()
			if mode != "stdout" {
				t.Setenv("RESEND_API_KEY", "synthetic-resend-key")
			}
			if mode == "smtp before resend" {
				srv, cleanup := startTestSMTPServer(t, testSMTPServer{})
				defer cleanup()
				host, port, err := net.SplitHostPort(srv.Addr)
				if err != nil {
					t.Fatal(err)
				}
				t.Setenv("SMTP_HOST", host)
				t.Setenv("SMTP_PORT", port)
				t.Setenv("SMTP_TLS", "starttls")
			}
			mail := NewEmailService()
			if mail.client != nil {
				u, err := url.Parse(receiver.URL + "/")
				if err != nil {
					t.Fatal(err)
				}
				mail.client.BaseURL = u
			}
			out := captureStdout(t, func() {
				if err := mail.SendVerificationCode("person@example.invalid", "123456"); err != nil {
					t.Fatal(err)
				}
				if err := mail.SendInvitationEmail("person@example.invalid", "Inviter", "Workspace", "synthetic-invitation"); err != nil {
					t.Fatal(err)
				}
			})
			wantCalls := int32(0)
			if mode == "resend" {
				wantCalls = 2
			}
			if resendCalls.Load() != wantCalls {
				t.Fatalf("Resend requests=%d want=%d", resendCalls.Load(), wantCalls)
			}
			if mode == "stdout" {
				if !strings.Contains(out, "[DEV] Verification code") || !strings.Contains(out, "123456") || !strings.Contains(out, "[DEV] Invitation email") {
					t.Fatal("default log delivery changed")
				}
			} else if strings.Contains(out, "123456") || strings.Contains(out, "[DEV]") {
				t.Fatal("email delivery unexpectedly fell back to log")
			}
		})
	}
}
