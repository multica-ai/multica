package ghsnapshot

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func newTestClient(t *testing.T, apiBase string) *Client {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return &Client{
		appID:      "123",
		privateKey: key,
		apiBase:    apiBase,
		httpClient: &http.Client{Timeout: 5 * time.Second},
		now:        time.Now,
		tokens:     map[int64]cachedToken{},
	}
}

// TestInstallationTokenCaches proves the token is minted once and reused within
// the renew skew — the cache the whole pipeline relies on to stay under
// GitHub's App-JWT budget.
func TestInstallationTokenCaches(t *testing.T) {
	var mints int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/access_tokens") {
			atomic.AddInt32(&mints, 1)
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"ghs_secret","expires_at":"` +
				time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		tok, err := c.installationToken(ctx, 42)
		if err != nil {
			t.Fatalf("installationToken: %v", err)
		}
		if tok != "ghs_secret" {
			t.Fatalf("token = %q", tok)
		}
	}
	if got := atomic.LoadInt32(&mints); got != 1 {
		t.Fatalf("minted %d times, want 1 (cache miss)", got)
	}
}

// TestInstallationTokenSingleflight proves concurrent callers for the same
// installation on a cold cache collapse into a single mint (Elon review nit):
// the N workers of one installation must not each hit the token endpoint.
func TestInstallationTokenSingleflight(t *testing.T) {
	var mints int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/access_tokens") {
			atomic.AddInt32(&mints, 1)
			// Hold the first mint open so concurrent callers pile into the
			// in-flight singleflight rather than serializing behind the cache.
			<-release
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"ghs_secret","expires_at":"` +
				time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	const n = 16
	var wg sync.WaitGroup
	toks := make([]string, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			toks[i], errs[i] = c.installationToken(context.Background(), 42)
		}(i)
	}
	// Give every goroutine time to enter singleflight, then release the one mint.
	time.Sleep(100 * time.Millisecond)
	close(release)
	wg.Wait()

	if got := atomic.LoadInt32(&mints); got != 1 {
		t.Fatalf("minted %d times under %d concurrent callers, want 1", got, n)
	}
	for i := 0; i < n; i++ {
		if errs[i] != nil || toks[i] != "ghs_secret" {
			t.Fatalf("caller %d: token=%q err=%v", i, toks[i], errs[i])
		}
	}
}

// TestRESTRateLimited maps a 403 with Retry-After to a *RateLimitError so the
// refresh manager can back off (acceptance criterion 3).
func TestRESTRateLimited(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/access_tokens") {
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"token":"ghs_secret","expires_at":"` +
				time.Now().Add(time.Hour).UTC().Format(time.RFC3339) + `"}`))
			return
		}
		w.Header().Set("Retry-After", "42")
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()

	c := newTestClient(t, srv.URL)
	_, err := c.restGet(context.Background(), 1, "/repos/o/r/pulls/5")
	rl, ok := err.(*RateLimitError)
	if !ok {
		t.Fatalf("err = %T (%v), want *RateLimitError", err, err)
	}
	if rl.RetryAfter != 42*time.Second {
		t.Fatalf("RetryAfter = %s, want 42s", rl.RetryAfter)
	}
}

func TestRateLimitFromResponse(t *testing.T) {
	now := time.Unix(1000, 0)
	cases := []struct {
		name    string
		headers map[string]string
		want    time.Duration
	}{
		{"retry-after wins", map[string]string{"Retry-After": "30", "X-RateLimit-Reset": "5000"}, 30 * time.Second},
		{"reset fallback", map[string]string{"X-RateLimit-Reset": "1090"}, 90 * time.Second},
		{"default", map[string]string{}, time.Minute},
		{"clamped to 5m", map[string]string{"Retry-After": "99999"}, 5 * time.Minute},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resp := &http.Response{Header: http.Header{}}
			for k, v := range tc.headers {
				resp.Header.Set(k, v)
			}
			if got := rateLimitFromResponse(resp, now).RetryAfter; got != tc.want {
				t.Fatalf("wait = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestRESTUnauthorized(t *testing.T) {
	for _, tc := range []struct {
		name          string
		warm, recover bool
		wantGets      int32
	}{
		{"replacement reused", true, true, 3},
		{"replacement rejected", true, false, 2},
		{"fresh mint rejected", false, false, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mints, gets atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					mints.Add(1)
					_, _ = w.Write([]byte(`{"token":"new","permissions":{"checks":"read"}}`))
					return
				}
				gets.Add(1)
				if tc.recover && r.Header.Get("Authorization") == "Bearer new" {
					_, _ = w.Write([]byte(`{}`))
					return
				}
				http.Error(w, "private response", http.StatusUnauthorized)
			}))
			defer srv.Close()
			c := newTestClient(t, srv.URL)
			old := cachedToken{token: "old", expiry: c.now().Add(time.Hour), permissions: map[string]string{"issues": "read"}}
			c.tokens[2] = old
			if tc.warm {
				c.tokens[1] = old
			}
			_, err := c.restGet(t.Context(), 1, "/pulls")
			if tc.recover {
				if err != nil || !c.tokenCanRead(1, "checks") || c.tokenCanRead(1, "issues") {
					t.Fatal("expected successful refresh with replacement permissions")
				}
				if _, err := c.restGet(t.Context(), 1, "/pulls"); err != nil {
					t.Fatal(err)
				}
			} else {
				if err == nil || err.Error() != "github REST: unexpected status 401" {
					t.Fatal("expected status-only 401 error")
				}
				if _, ok := c.cachedToken(1); ok {
					t.Fatal("rejected token still cached")
				}
			}
			if tok, ok := c.cachedToken(2); !ok || tok != old.token || !c.tokenCanRead(2, "issues") {
				t.Fatal("unrelated installation changed")
			}
			if mints.Load() != 1 || gets.Load() != tc.wantGets {
				t.Fatalf("mints=%d GETs=%d, want 1 and %d", mints.Load(), gets.Load(), tc.wantGets)
			}
		})
	}
}

func TestRESTDelayedUnauthorized(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	var mints, gets atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			mints.Add(1)
			_, _ = w.Write([]byte(`{"token":"new","permissions":{"checks":"read"}}`))
			return
		}
		if gets.Add(1) == 1 {
			close(started)
			<-release
		}
		if r.Header.Get("Authorization") != "Bearer new" {
			w.WriteHeader(http.StatusUnauthorized)
		}
	}))
	defer srv.Close()
	c := newTestClient(t, srv.URL)
	c.tokens[1] = cachedToken{token: "old", expiry: c.now().Add(time.Hour)}
	done := make(chan error, 1)
	go func() {
		_, err := c.restGet(t.Context(), 1, "/pulls")
		done <- err
	}()
	select {
	case <-started:
	case <-done:
		close(release)
		t.Fatal("first GET failed before reaching server")
	}
	_, err := c.restGet(t.Context(), 1, "/pulls")
	close(release)
	if delayedErr := <-done; err != nil || delayedErr != nil {
		t.Fatalf("refresh=%v delayed=%v", err, delayedErr)
	}
	if mints.Load() != 1 || gets.Load() != 4 || !c.tokenCanRead(1, "checks") {
		t.Fatal("delayed rejection did not reuse replacement and permissions")
	}
}

type cancelAfterResponse struct {
	http.RoundTripper
	cancel context.CancelFunc
}

func (tr cancelAfterResponse) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := tr.RoundTripper.RoundTrip(req)
	tr.cancel()
	return resp, err
}

func TestRESTUnauthorizedCanceled(t *testing.T) {
	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	c := newTestClient(t, srv.URL)
	c.tokens[1] = cachedToken{token: "old", expiry: c.now().Add(time.Hour)}
	c.httpClient.Transport = cancelAfterResponse{srv.Client().Transport, cancel}
	_, err := c.restGet(ctx, 1, "/pulls")
	if _, ok := c.cachedToken(1); ok || !errors.Is(err, context.Canceled) || requests.Load() != 1 {
		t.Fatal("expected eviction and cancellation without retry")
	}
}

func TestRESTErrorsKeepPermissionsSeparateFromRateLimits(t *testing.T) {
	cases := []struct {
		name    string
		status  int
		headers map[string]string
		body    string
		limited bool
	}{
		{"permission denied", 403, nil, `{"message":"Resource not accessible by integration: ghs_secret"}`, false},
		{"not found", 404, nil, `{"message":"private resource ghs_secret"}`, false},
		{"upstream unavailable", 503, nil, `{"message":"ghs_secret"}`, false},
		{"primary limit", 403, map[string]string{"X-RateLimit-Remaining": "0"}, `{}`, true},
		{"retry after", 403, map[string]string{"Retry-After": "20"}, `{}`, true},
		{"secondary limit", 403, nil, `{"message":"You have exceeded a secondary rate limit."}`, true},
		{"too many requests", 429, nil, `{}`, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				for key, value := range tc.headers {
					w.Header().Set(key, value)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			c := newTestClient(t, srv.URL)
			c.tokens[1] = cachedToken{token: "cached", expiry: c.now().Add(time.Hour)}
			_, err := c.restGet(t.Context(), 1, "/repos/o/r/pulls/5")
			if tok, ok := c.cachedToken(1); !ok || tok != "cached" || requests.Load() != 1 {
				t.Fatal("expected one request and unchanged cache")
			}
			var limited *RateLimitError
			if err == nil || errors.As(err, &limited) != tc.limited {
				t.Fatalf("err=%v, want rate limit=%v", err, tc.limited)
			}
			if strings.Contains(err.Error(), "ghs_secret") {
				t.Fatal("response body leaked through error")
			}
		})
	}
}

func TestRESTTruncatedResponse(t *testing.T) {
	now := time.Unix(1000, 0)
	cases := []struct {
		name    string
		status  int
		headers map[string]string
		body    string
		want    time.Duration
	}{
		{"too many requests", 429, map[string]string{"Retry-After": "37"}, "private", 37 * time.Second},
		{"default delay", 429, nil, "private", time.Minute},
		{"retry after", 403, map[string]string{"Retry-After": "37"}, "private", 37 * time.Second},
		{"quota exhausted", 403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "1090"}, "private", 90 * time.Second},
		{"permission denied", 403, nil, "private", 0},
		{"body alone", 403, nil, `{"message":"secondary rate limit"}`, 0},
		{"interrupted success", 200, map[string]string{"Retry-After": "37"}, "private", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv := snapshotServer(t, func(w http.ResponseWriter, r *http.Request) {
				for key, value := range tc.headers {
					w.Header().Set(key, value)
				}
				// Force an unexpected EOF even when the bytes form valid JSON.
				w.Header().Set("Content-Length", "1200")
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			defer srv.Close()
			c := newTestClient(t, srv.URL)
			c.now = func() time.Time { return now }
			c.tokens[1] = cachedToken{token: "ghs_secret", expiry: now.Add(time.Hour)}

			_, err := FetchPRSnapshot(t.Context(), c, 1, "o", "r", 5)
			if err == nil {
				t.Fatal("expected a truncated response error")
			}
			if strings.Contains(err.Error(), "ghs_secret") || strings.Contains(err.Error(), tc.body) {
				t.Fatal("token or response body leaked through error")
			}
			var rl *RateLimitError
			limited := asRateLimit(err, &rl)
			if tc.want == 0 {
				if limited || err.Error() != "github REST: failed to read response" {
					t.Fatalf("got %v, want ordinary read error", err)
				}
			} else if !limited || rl.RetryAfter != tc.want {
				t.Fatalf("got %v, want rate limit of %s", err, tc.want)
			}
		})
	}
}

func TestRESTRejectsOversizedResponse(t *testing.T) {
	srv := snapshotServer(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(strings.Repeat(" ", (8<<20)+1)))
	})
	defer srv.Close()
	_, err := newTestClient(t, srv.URL).restGet(context.Background(), 1, "/repos/o/r/pulls/5")
	if err == nil || !strings.Contains(err.Error(), "size limit") {
		t.Fatalf("error=%v", err)
	}
}

// TestNewClientFromEnv covers the three configuration outcomes, including the
// clean-degradation case (acceptance criterion 4): no key → nil client, no error.
func TestNewClientFromEnv(t *testing.T) {
	t.Run("unconfigured yields nil client no error", func(t *testing.T) {
		t.Setenv("GITHUB_APP_ID", "")
		t.Setenv("GITHUB_APP_PRIVATE_KEY", "")
		c, err := NewClientFromEnv()
		if err != nil || c != nil {
			t.Fatalf("got (%v, %v), want (nil, nil)", c, err)
		}
		if c.Enabled() {
			t.Fatal("nil client must report disabled")
		}
	})
	t.Run("malformed key is an error", func(t *testing.T) {
		t.Setenv("GITHUB_APP_ID", "1")
		t.Setenv("GITHUB_APP_PRIVATE_KEY", "-----BEGIN RSA PRIVATE KEY-----\nnope\n-----END RSA PRIVATE KEY-----")
		c, err := NewClientFromEnv()
		if err == nil {
			t.Fatal("want error for malformed key")
		}
		// The error must not echo the key material.
		if strings.Contains(err.Error(), "nope") {
			t.Fatal("error leaked key material")
		}
		if c != nil {
			t.Fatal("want nil client on error")
		}
	})
	t.Run("valid key enables the client", func(t *testing.T) {
		key, _ := rsa.GenerateKey(rand.Reader, 2048)
		pemBytes := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
		t.Setenv("GITHUB_APP_ID", "1")
		t.Setenv("GITHUB_APP_PRIVATE_KEY", string(pemBytes))
		c, err := NewClientFromEnv()
		if err != nil || !c.Enabled() {
			t.Fatalf("got (%v, %v), want enabled client", c, err)
		}
	})
}
