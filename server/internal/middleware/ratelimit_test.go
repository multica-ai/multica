package middleware

import (
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/go-redis/redismock/v9"
)

var okHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
	w.WriteHeader(http.StatusOK)
})

func TestRateLimit_NilRedis(t *testing.T) {
	mw := RateLimit(nil, 5, time.Minute, nil)
	handler := mw(okHandler)

	req := httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
	req.RemoteAddr = "1.2.3.4:12345"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("nil redis should pass through; got status %d", rec.Code)
	}
}

func TestRateLimit_AllowsUnderLimit(t *testing.T) {
	rdb := newRedisTestClient(t)
	mw := RateLimit(rdb, 3, time.Minute, nil)
	handler := mw(okHandler)

	for i := 0; i < 3; i++ {
		req := httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
		req.RemoteAddr = "10.0.0.1:9000"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d: expected 200, got %d", i+1, rec.Code)
		}
	}
}

func TestRateLimit_BlocksOverLimit(t *testing.T) {
	rdb := newRedisTestClient(t)
	mw := RateLimit(rdb, 2, time.Minute, nil)
	handler := mw(okHandler)

	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
		req.RemoteAddr = "10.0.0.2:9000"
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d: expected 200, got %d", i+1, rec.Code)
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
	req.RemoteAddr = "10.0.0.2:9000"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", rec.Code)
	}

	var body map[string]string
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body["error"] != "too many requests" {
		t.Fatalf("unexpected error message: %q", body["error"])
	}
}

func TestRateLimit_RetryAfterHeader(t *testing.T) {
	rdb := newRedisTestClient(t)
	mw := RateLimit(rdb, 1, 2*time.Minute, nil)
	handler := mw(okHandler)

	req := httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
	req.RemoteAddr = "10.0.0.3:9000"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	req = httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
	req.RemoteAddr = "10.0.0.3:9000"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", rec.Code)
	}
	retryAfter := rec.Header().Get("Retry-After")
	if retryAfter != "120" {
		t.Fatalf("expected Retry-After=120, got %q", retryAfter)
	}
}

func TestRateLimit_DifferentIPs(t *testing.T) {
	rdb := newRedisTestClient(t)
	mw := RateLimit(rdb, 1, time.Minute, nil)
	handler := mw(okHandler)

	ips := []string{"10.0.1.1:9000", "10.0.1.2:9000", "10.0.1.3:9000"}
	for _, addr := range ips {
		req := httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
		req.RemoteAddr = addr
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("ip %s: expected 200, got %d", addr, rec.Code)
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
	req.RemoteAddr = "10.0.1.1:9000"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 for repeated IP, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
	req.RemoteAddr = "10.0.1.3:9000"
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 for repeated IP 10.0.1.3, got %d", rec.Code)
	}
}

// ---------------------------------------------------------------------------
// X-Forwarded-For trust model tests
// ---------------------------------------------------------------------------

func mustParseCIDR(cidr string) *net.IPNet {
	_, n, err := net.ParseCIDR(cidr)
	if err != nil {
		panic(err)
	}
	return n
}

func TestExtractIP_NoTrustedProxies_IgnoresXFF(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
	req.RemoteAddr = "203.0.113.1:9000"
	req.Header.Set("X-Forwarded-For", "198.51.100.1, 203.0.113.1")

	ip := extractIP(req, nil)
	if ip != "203.0.113.1" {
		t.Fatalf("with no trusted proxies, expected RemoteAddr; got %q", ip)
	}
}

func TestExtractIP_TrustedProxy_HonorsXFF(t *testing.T) {
	trusted := []*net.IPNet{mustParseCIDR("10.0.0.0/8")}

	req := httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
	req.RemoteAddr = "10.0.0.1:9000"
	req.Header.Set("X-Forwarded-For", "198.51.100.42, 10.0.0.5")

	ip := extractIP(req, trusted)
	// Rightmost non-trusted: 198.51.100.42 (10.0.0.5 is trusted)
	if ip != "198.51.100.42" {
		t.Fatalf("expected rightmost non-trusted IP; got %q", ip)
	}
}

func TestExtractIP_UntrustedSource_IgnoresXFF(t *testing.T) {
	trusted := []*net.IPNet{mustParseCIDR("10.0.0.0/8")}

	req := httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
	req.RemoteAddr = "203.0.113.99:9000" // Not in trusted CIDR
	req.Header.Set("X-Forwarded-For", "198.51.100.1")

	ip := extractIP(req, trusted)
	if ip != "203.0.113.99" {
		t.Fatalf("untrusted source should use RemoteAddr; got %q", ip)
	}
}

func TestExtractIP_IPv6Normalization(t *testing.T) {
	req1 := httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
	req1.RemoteAddr = "[::1]:9000"

	req2 := httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
	req2.RemoteAddr = "[0:0:0:0:0:0:0:1]:9000"

	ip1 := extractIP(req1, nil)
	ip2 := extractIP(req2, nil)
	if ip1 != ip2 {
		t.Fatalf("IPv6 representations should normalize to same key: %q vs %q", ip1, ip2)
	}
}

func TestRateLimit_LuaScript_SetsTTL(t *testing.T) {
	rdb := newRedisTestClient(t)
	mw := RateLimit(rdb, 10, 30*time.Second, nil)
	handler := mw(okHandler)

	req := httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
	req.RemoteAddr = "10.0.99.1:9000"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	key := rateLimitKey("/auth/send-code", "10.0.99.1")
	ttl, err := rdb.TTL(req.Context(), key).Result()
	if err != nil {
		t.Fatalf("TTL: %v", err)
	}
	if ttl <= 0 || ttl > 31*time.Second {
		t.Fatalf("expected TTL ~30s, got %v", ttl)
	}
}

func TestParseTrustedProxies_Empty(t *testing.T) {
	if nets := ParseTrustedProxies(""); nets != nil {
		t.Fatalf("empty string should return nil, got %v", nets)
	}
	if nets := ParseTrustedProxies("  "); nets != nil {
		t.Fatalf("whitespace should return nil, got %v", nets)
	}
}

func TestParseTrustedProxies_Valid(t *testing.T) {
	nets := ParseTrustedProxies("10.0.0.0/8, 172.16.0.0/12")
	if len(nets) != 2 {
		t.Fatalf("expected 2 CIDRs, got %d", len(nets))
	}
}

func TestParseTrustedProxies_InvalidSkipped(t *testing.T) {
	nets := ParseTrustedProxies("10.0.0.0/8, not-a-cidr, 172.16.0.0/12")
	if len(nets) != 2 {
		t.Fatalf("expected 2 valid CIDRs (invalid skipped), got %d", len(nets))
	}
}

func TestRateLimitFailClosed_NilRedisReturns503(t *testing.T) {
	called := false
	mw := RateLimitFailClosed(nil, 5, time.Minute, nil)
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
	req.RemoteAddr = "1.2.3.4:12345"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if called {
		t.Fatal("fail-closed limiter must not call next handler when redis is nil")
	}
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestRateLimitFailClosed_RedisErrorReturns503(t *testing.T) {
	db, mock := redismock.NewClientMock()
	defer db.Close()

	key := rateLimitKey("/auth/verify-code", "203.0.113.10")
	mock.ExpectEvalSha(rateLimitScript.Hash(), []string{key}, 60).SetErr(errors.New("dial tcp: connection refused"))

	called := false
	mw := RateLimitFailClosed(db, 20, time.Minute, nil)
	handler := mw(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodPost, "/auth/verify-code", nil)
	req.RemoteAddr = "203.0.113.10:4444"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if called {
		t.Fatal("fail-closed limiter must not call next handler when redis returns an error")
	}
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestExtractIP_IPv6AggregatedBySlash64(t *testing.T) {
	req1 := httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
	req1.RemoteAddr = "[2001:db8:1234:5678::1]:9000"

	req2 := httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
	req2.RemoteAddr = "[2001:db8:1234:5678:abcd:ef01:2345:6789]:9001"

	req3 := httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
	req3.RemoteAddr = "[2001:db8:1234:5679::1]:9002"

	req4 := httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
	req4.RemoteAddr = "[::ffff:192.0.2.55]:9003"

	ip1 := extractIP(req1, nil)
	ip2 := extractIP(req2, nil)
	ip3 := extractIP(req3, nil)
	ip4 := extractIP(req4, nil)

	if ip1 != "2001:db8:1234:5678::/64" {
		t.Fatalf("expected /64 prefix key, got %q", ip1)
	}
	if ip1 != ip2 {
		t.Fatalf("addresses in same IPv6 /64 must share key: %q vs %q", ip1, ip2)
	}
	if ip1 == ip3 {
		t.Fatalf("addresses in different IPv6 /64 prefixes must not collide: %q vs %q", ip1, ip3)
	}
	if ip4 != "192.0.2.55" {
		t.Fatalf("IPv4-mapped IPv6 should normalize to IPv4, got %q", ip4)
	}
}

func TestMemoryRateLimit_EnforcesLimitAndIPv6Slash64(t *testing.T) {
	mw := MemoryRateLimit(2, time.Minute, nil)
	handler := mw(okHandler)

	// Two requests from different interface IDs inside the same /64 consume the bucket.
	for i, addr := range []string{
		"[2001:db8:abcd:1::1]:1000",
		"[2001:db8:abcd:1:9999:8888:7777:6666]:1001",
	} {
		req := httptest.NewRequest(http.MethodPost, "/auth/verify-code", nil)
		req.RemoteAddr = addr
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("request %d (%s): expected 200, got %d", i+1, addr, rec.Code)
		}
	}

	// A third address in the same /64 must be rate limited.
	req := httptest.NewRequest(http.MethodPost, "/auth/verify-code", nil)
	req.RemoteAddr = "[2001:db8:abcd:1:ffff::42]:1002"
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("third address in same /64: expected 429, got %d", rec.Code)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on 429")
	}

	// An address in a different /64 is unaffected.
	other := httptest.NewRequest(http.MethodPost, "/auth/verify-code", nil)
	other.RemoteAddr = "[2001:db8:abcd:2::1]:1003"
	otherRec := httptest.NewRecorder()
	handler.ServeHTTP(otherRec, other)
	if otherRec.Code != http.StatusOK {
		t.Fatalf("different /64: expected 200, got %d", otherRec.Code)
	}
}

func TestExtractIP_MultipleXFFHeaders_UsesRightmostUntrusted(t *testing.T) {
	trusted := []*net.IPNet{mustParseCIDR("10.0.0.0/8")}

	cases := []struct {
		name       string
		remoteAddr string
		xffHeaders []string
		want       string
	}{
		{
			name:       "spoofed first header ignored when proxy appends second header",
			remoteAddr: "10.0.0.1:9000",
			xffHeaders: []string{"198.51.100.1", "203.0.113.50"},
			want:       "203.0.113.50",
		},
		{
			name:       "spoofed first header with multi-hop second header",
			remoteAddr: "10.0.0.1:9000",
			xffHeaders: []string{"198.51.100.1", "203.0.113.50, 10.0.0.5"},
			want:       "203.0.113.50",
		},
		{
			name:       "three headers with trusted proxy in last header",
			remoteAddr: "10.0.0.1:9000",
			xffHeaders: []string{"198.51.100.1", "203.0.113.50", "10.0.0.5"},
			want:       "203.0.113.50",
		},
		{
			name:       "second header carries IPv6 client address",
			remoteAddr: "10.0.0.1:9000",
			xffHeaders: []string{"198.51.100.1", "2001:db8:abcd:1::42"},
			want:       "2001:db8:abcd:1::/64",
		},
		{
			name:       "whitespace-only trailing XFF header is skipped",
			remoteAddr: "10.0.0.1:9000",
			xffHeaders: []string{"203.0.113.50", "   "},
			want:       "203.0.113.50",
		},
		{
			name:       "malformed rightmost untrusted entry stops walk instead of trusting earlier spoofed IP",
			remoteAddr: "10.0.0.1:9000",
			xffHeaders: []string{"198.51.100.1, unknown, 10.0.0.5"},
			want:       "10.0.0.1",
		},
		{
			name:       "malformed entry in second header stops walk before spoofed first header",
			remoteAddr: "10.0.0.1:9000",
			xffHeaders: []string{"198.51.100.1", "not-an-ip, 10.0.0.5"},
			want:       "10.0.0.1",
		},
		{
			name:       "empty entry before trusted hop stops walk before spoofed IP",
			remoteAddr: "10.0.0.1:9000",
			xffHeaders: []string{"198.51.100.1, , 10.0.0.5"},
			want:       "10.0.0.1",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
			req.RemoteAddr = tc.remoteAddr
			for _, h := range tc.xffHeaders {
				req.Header.Add("X-Forwarded-For", h)
			}
			got := extractIP(req, trusted)
			if got != tc.want {
				t.Fatalf("extractIP() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestExtractIP_BracketedIPv6RemoteAddrWithoutPort(t *testing.T) {
	trusted := []*net.IPNet{mustParseCIDR("::1/128")}

	req := httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
	req.RemoteAddr = "[::1]"
	req.Header.Add("X-Forwarded-For", "203.0.113.77")
	if got := extractIP(req, trusted); got != "203.0.113.77" {
		t.Fatalf("bracketed IPv6 trusted proxy without port: got %q, want 203.0.113.77", got)
	}

	untrusted := httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
	untrusted.RemoteAddr = "[2001:db8:1234:5678::1]"
	if got := extractIP(untrusted, nil); got != "2001:db8:1234:5678::/64" {
		t.Fatalf("bracketed IPv6 untrusted without port: got %q, want 2001:db8:1234:5678::/64", got)
	}
}

func TestMemoryRateLimit_MultipleXFFHeadersCannotBypassLimit(t *testing.T) {
	trusted := []*net.IPNet{mustParseCIDR("10.0.0.0/8")}
	mw := MemoryRateLimit(2, time.Minute, trusted)
	handler := mw(okHandler)

	// Attacker rotates a forged first X-Forwarded-For header on every request,
	// while the trusted proxy appends the real client IP as a second header.
	for i, spoofed := range []string{"198.51.100.1", "198.51.100.2", "198.51.100.3"} {
		req := httptest.NewRequest(http.MethodPost, "/auth/send-code", nil)
		req.RemoteAddr = "10.0.0.1:9000"
		req.Header.Add("X-Forwarded-For", spoofed)
		req.Header.Add("X-Forwarded-For", "203.0.113.50")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)

		wantCode := http.StatusOK
		if i == 2 {
			wantCode = http.StatusTooManyRequests
		}
		if rec.Code != wantCode {
			t.Fatalf("request %d (spoofed=%s): got status %d, want %d", i+1, spoofed, rec.Code, wantCode)
		}
	}
}
