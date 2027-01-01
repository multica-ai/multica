package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/realtime"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/redis/go-redis/v9"
)

// Use the repository's opt-in Redis fixture with a separate package DB. Never
// flush another suite's keys; all authentication requests below use real Redis.
func webhookRedis(t *testing.T) *redis.Client {
	t.Helper()
	raw := os.Getenv("REDIS_TEST_URL")
	if raw == "" {
		t.Skip("REDIS_TEST_URL not set")
	}
	opts, err := redis.ParseURL(raw)
	if err != nil {
		t.Fatal(err)
	}
	opts.DB = 10
	rdb := redis.NewClient(opts)
	if err = rdb.Ping(t.Context()).Err(); err != nil {
		t.Fatal(err)
	}
	if err = rdb.FlushDB(t.Context()).Err(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = rdb.FlushDB(context.Background()).Err(); _ = rdb.Close() })
	return rdb
}

func webhookPost(ctx context.Context, router http.Handler, ip, path, email, code string) *httptest.ResponseRecorder {
	payload := map[string]string{"email": email}
	if code != "" {
		payload["code"] = code
	}
	b, _ := json.Marshal(payload)
	r := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b)).WithContext(ctx)
	r.RemoteAddr = ip + ":4321"
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	return w
}

func webhookEmail(t *testing.T, label string) string {
	t.Helper()
	email := fmt.Sprintf("webhook-%s-%d@example.invalid", label, time.Now().UnixNano())
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = testPool.Exec(ctx, `DELETE FROM verification_code WHERE email=$1`, email)
		_, _ = testPool.Exec(ctx, `DELETE FROM verification_code_lockout WHERE email=$1`, email)
		_, _ = testPool.Exec(ctx, testutil.DeleteUserByEmail, email)
	})
	return email
}

func webhookRouter(t *testing.T, rdb *redis.Client, endpoint, secret string, transport http.RoundTripper, fallback *atomic.Int32) (chi.Router, *handler.Handler) {
	t.Helper()
	t.Setenv("VERIFICATION_WEBHOOK_URL", endpoint)
	t.Setenv("VERIFICATION_WEBHOOK_SECRET", secret)
	t.Setenv("MULTICA_DEV_VERIFICATION_CODE", "")
	t.Setenv("RESEND_API_KEY", "")
	t.Setenv("SMTP_HOST", "")
	t.Setenv("ALLOW_SIGNUP", "true")
	t.Setenv("ALLOWED_EMAILS", "")
	t.Setenv("ALLOWED_EMAIL_DOMAINS", "")
	// This is the same constructor used before listening in main. Only the local
	// test receiver's CA transport differs; TLS verification stays enabled.
	sender, err := service.NewVerificationWebhookSender(os.Getenv("VERIFICATION_WEBHOOK_URL"), os.Getenv("VERIFICATION_WEBHOOK_SECRET"), transport)
	if err != nil {
		t.Fatal(err)
	}
	mail := service.NewEmailService()
	mail.SetVerificationCodeSender(func(string, string) error { fallback.Add(1); return nil })
	return NewRouterWithOptions(testPool, realtime.NewHub(), events.New(), analytics.NoopClient{}, rdb, RouterOptions{EmailService: mail, LoginCodeSender: sender})
}

func TestVerificationWebhookRouterLifecycle(t *testing.T) {
	rdb := webhookRedis(t)
	var calls, fallback atomic.Int32
	var mu sync.Mutex
	var receivedCode string
	email := webhookEmail(t, "lifecycle")
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Method != "POST" || r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Authorization") != "Bearer synthetic-bearer" {
			t.Error("invalid webhook request")
		}
		var payload map[string]any
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			t.Error(err)
		}
		if len(payload) != 4 || payload["email"] != email || payload["purpose"] != "login" || payload["expires_in_seconds"] != float64(600) {
			t.Error("invalid payload")
		}
		code, ok := payload["code"].(string)
		if !ok || len(code) != 6 {
			t.Error("invalid code")
		}
		mu.Lock()
		receivedCode = code
		mu.Unlock()
		w.WriteHeader(204)
	}))
	defer receiver.Close()
	router, h := webhookRouter(t, rdb, receiver.URL, "synthetic-bearer", receiver.Client().Transport, &fallback)
	ip := "192.0.2.51"
	w := webhookPost(t.Context(), router, ip, "/auth/send-code", email, "")
	if w.Code != 200 {
		t.Fatalf("send=%d: %s", w.Code, w.Body.String())
	}
	mu.Lock()
	code := receivedCode
	mu.Unlock()
	var plain, digest, purpose string
	var expires, created time.Time
	if err := testPool.QueryRow(t.Context(), `SELECT code,code_hash,purpose,expires_at,created_at FROM verification_code WHERE email=$1 ORDER BY created_at DESC LIMIT 1`, email).Scan(&plain, &digest, &purpose, &expires, &created); err != nil {
		t.Fatal(err)
	}
	if plain != "" || digest != auth.HashVerificationCode(email, code) || purpose != auth.VerificationPurposeLogin || expires.Sub(created) < 599*time.Second || expires.Sub(created) > 601*time.Second {
		t.Fatal("verification storage semantics changed")
	}
	if w = webhookPost(t.Context(), router, ip, "/auth/send-code", email, ""); w.Code != 429 {
		t.Fatalf("per-email throttle=%d", w.Code)
	}
	// Exactly one of concurrent redemptions can authenticate.
	var success atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := webhookPost(t.Context(), router, ip, "/auth/verify-code", email, code)
			switch w.Code {
			case 200:
				success.Add(1)
			case 400:
			default:
				t.Errorf("concurrent verify=%d", w.Code)
			}
		}()
	}
	wg.Wait()
	if success.Load() != 1 {
		t.Fatalf("successful redemptions=%d", success.Load())
	}
	if w = webhookPost(t.Context(), router, ip, "/auth/verify-code", email, code); w.Code != 400 {
		t.Fatalf("replay=%d", w.Code)
	}
	// Expired and non-login purpose rows cannot authenticate through this route.
	for _, tc := range []struct {
		label, purpose string
		expired        bool
	}{
		{"expired", auth.VerificationPurposeLogin, true},
		{"deletion", auth.VerificationPurposeAccountDeletion, false},
		{"twofactor", auth.VerificationPurposeTwoFactor, false},
	} {
		other := webhookEmail(t, tc.label)
		expiry := time.Now().Add(10 * time.Minute)
		if tc.expired {
			expiry = time.Now().Add(-time.Minute)
		}
		_, err := testPool.Exec(t.Context(), `INSERT INTO verification_code (email,code,code_hash,purpose,expires_at) VALUES ($1,'',$2,$3,$4)`, other, auth.HashVerificationCodeFor(tc.purpose, other, "654321"), tc.purpose, expiry)
		if err != nil {
			t.Fatal(err)
		}
		if w := webhookPost(t.Context(), router, ip, "/auth/verify-code", other, "654321"); w.Code != 400 {
			t.Fatalf("%s accepted: %d", tc.label, w.Code)
		}
	}
	// Non-login delivery remains on EmailService and never hits the webhook.
	output := captureWebhookStdout(t, func() {
		if err := h.EmailService.SendInvitationEmail("invitee@example.invalid", "Inviter", "Workspace", "synthetic-invitation"); err != nil {
			t.Error(err)
		}
	})
	if !strings.Contains(output, "[DEV] Invitation email") || !strings.Contains(output, "/invite/synthetic-invitation") {
		t.Fatal("invitation delivery changed")
	}
	if calls.Load() != 1 || fallback.Load() != 0 {
		t.Fatalf("webhook=%d fallback=%d", calls.Load(), fallback.Load())
	}
	config := httptest.NewRecorder()
	router.ServeHTTP(config, httptest.NewRequest("GET", "/api/config", nil))
	if strings.Contains(config.Body.String(), "synthetic-bearer") || strings.Contains(config.Body.String(), receiver.URL) {
		t.Fatal("private webhook config exposed")
	}
}

func captureWebhookStdout(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = old; r.Close(); w.Close() }()
	fn()
	w.Close()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestVerificationWebhookRouterFailClosed(t *testing.T) {
	rdb := webhookRedis(t)
	for i, mode := range []string{"redirect", "401", "500", "TLS", "connect", "cancel", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			var calls, redirected, fallback atomic.Int32
			var captured string
			var mu sync.Mutex
			reached := make(chan struct{})
			release := make(chan struct{})
			second := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { redirected.Add(1); w.WriteHeader(204) }))
			defer second.Close()
			receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var payload map[string]any
				_ = json.NewDecoder(r.Body).Decode(&payload)
				mu.Lock()
				captured, _ = payload["code"].(string)
				mu.Unlock()
				close(reached)
				switch mode {
				case "redirect":
					w.Header().Set("Location", second.URL)
					w.WriteHeader(307)
				case "401":
					w.WriteHeader(401)
				case "500":
					w.WriteHeader(500)
				default:
					select {
					case <-r.Context().Done():
					case <-release:
					}
					return
				}
				io.WriteString(w, "synthetic-remote-body")
			}))
			defer receiver.Close()
			defer close(release)
			endpoint := receiver.URL
			transport := receiver.Client().Transport
			if mode == "TLS" {
				transport = nil
			}
			if mode == "connect" {
				l, err := net.Listen("tcp", "127.0.0.1:0")
				if err != nil {
					t.Fatal(err)
				}
				endpoint = "https://" + l.Addr().String()
				l.Close()
			}
			router, _ := webhookRouter(t, rdb, endpoint, "synthetic-bearer", transport, &fallback)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var cancelDone chan struct{}
			if mode == "cancel" {
				cancelDone = make(chan struct{})
				go func() { <-reached; cancel(); close(cancelDone) }()
			}
			var logs bytes.Buffer
			oldLogger := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			defer slog.SetDefault(oldLogger)
			email := webhookEmail(t, strings.ToLower(mode))
			var resp *httptest.ResponseRecorder
			output := captureWebhookStdout(t, func() { resp = webhookPost(ctx, router, fmt.Sprintf("192.0.2.%d", 60+i), "/auth/send-code", email, "") })
			if cancelDone != nil {
				<-cancelDone
			}
			if resp.Code != 500 {
				t.Fatalf("failed delivery=%d: %s", resp.Code, resp.Body.String())
			}
			want := int32(1)
			if mode == "TLS" || mode == "connect" {
				want = 0
			}
			if calls.Load() != want || redirected.Load() != 0 || fallback.Load() != 0 {
				t.Fatalf("requests=%d redirected=%d fallback=%d", calls.Load(), redirected.Load(), fallback.Load())
			}
			combined := output + logs.String() + resp.Body.String()
			mu.Lock()
			code := captured
			mu.Unlock()
			for _, s := range []string{"synthetic-bearer", "synthetic-remote-body", endpoint} {
				if strings.Contains(combined, s) {
					t.Fatal("delivery output leaks private data")
				}
			}
			if code != "" && strings.Contains(combined, code) {
				t.Fatal("delivery output leaks code")
			}
		})
	}
}

func TestVerificationWebhookRouterDefaultAndGates(t *testing.T) {
	rdb := webhookRedis(t)
	var fallback, calls atomic.Int32
	router, _ := webhookRouter(t, rdb, "", "", nil, &fallback)
	email := webhookEmail(t, "default")
	if w := webhookPost(t.Context(), router, "192.0.2.80", "/auth/send-code", email, ""); w.Code != 200 || fallback.Load() != 1 {
		t.Fatalf("default email=%d calls=%d", w.Code, fallback.Load())
	}
	receiver := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(204) }))
	defer receiver.Close()
	for i, mode := range []string{"signup", "access", "ip"} {
		t.Run(mode, func(t *testing.T) {
			router, h := webhookRouter(t, rdb, receiver.URL, "synthetic-bearer", receiver.Client().Transport, &fallback)
			if mode == "signup" {
				t.Setenv("ALLOW_SIGNUP", "false")
				router, _ = NewRouterWithOptions(testPool, realtime.NewHub(), events.New(), analytics.NoopClient{}, rdb, RouterOptions{EmailService: h.EmailService, LoginCodeSender: h.SendLoginCode})
			}
			if mode == "access" {
				a, err := auth.ParseAccessAllowlist("allowed@example.invalid", nil)
				if err != nil {
					t.Fatal(err)
				}
				auth.SetAccessAllowlist(a)
				defer auth.SetAccessAllowlist(nil)
			}
			attempts := 1
			if mode == "ip" {
				attempts = 6
			}
			before := calls.Load()
			for n := 0; n < attempts; n++ {
				email := webhookEmail(t, fmt.Sprintf("gate-%s-%d", mode, n))
				w := webhookPost(t.Context(), router, fmt.Sprintf("192.0.2.%d", 85+i), "/auth/send-code", email, "")
				want := 403
				if mode == "ip" {
					want = 200
					if n == 5 {
						want = 429
					}
				}
				if w.Code != want {
					t.Fatalf("gate=%s attempt=%d status=%d want=%d", mode, n, w.Code, want)
				}
				if want != 200 {
					var count int
					if err := testPool.QueryRow(t.Context(), `SELECT count(*) FROM verification_code WHERE email=$1`, email).Scan(&count); err != nil {
						t.Fatal(err)
					}
					if count != 0 {
						t.Fatal("denied request stored a code")
					}
				}
			}
			expected := before
			if mode == "ip" {
				expected += 5
			}
			if calls.Load() != expected {
				t.Fatal("denied request reached delivery")
			}
		})
	}
}
