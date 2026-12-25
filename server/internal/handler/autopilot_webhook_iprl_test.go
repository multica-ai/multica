package handler

import (
	"net/http/httptest"
	"net/netip"
	"testing"
)

// These tests don't need a database — they exercise the pure header/CIDR
// logic of (h *Handler).clientIPForRateLimit so we construct a minimal
// Handler with just the Config populated.

func newClientIPHandler(t *testing.T, cidrs ...string) *Handler {
	t.Helper()
	var prefixes []netip.Prefix
	for _, c := range cidrs {
		p, err := netip.ParsePrefix(c)
		if err != nil {
			t.Fatalf("bad test CIDR %q: %v", c, err)
		}
		prefixes = append(prefixes, p)
	}
	return &Handler{cfg: Config{TrustedProxies: prefixes}}
}

func TestClientIPForRateLimit_DefaultIgnoresProxyHeaders(t *testing.T) {
	// The critical assertion: with no TrustedProxies configured, a caller
	// can spam X-Forwarded-For values but the limiter still keys on the
	// real source IP. This is what closes the bypass Bohan flagged.
	h := newClientIPHandler(t /* no CIDRs */)

	req := httptest.NewRequest("POST", "/", nil)
	req.RemoteAddr = "203.0.113.5:1234"
	req.Header.Set("X-Forwarded-For", "1.2.3.4")
	req.Header.Set("X-Real-IP", "5.6.7.8")

	if got := h.clientIPForRateLimit(req); got != "203.0.113.5" {
		t.Fatalf("default: got %q, want 203.0.113.5 (RemoteAddr) — headers must be ignored", got)
	}
}

func TestClientIPForRateLimit_HonorsXFFFromTrustedProxy(t *testing.T) {
	h := newClientIPHandler(t, "10.0.0.0/8")

	req := httptest.NewRequest("POST", "/", nil)
	req.RemoteAddr = "10.1.2.3:9999" // inside trusted prefix
	req.Header.Set("X-Forwarded-For", "5.5.5.5")

	if got := h.clientIPForRateLimit(req); got != "5.5.5.5" {
		t.Fatalf("trusted: got %q, want 5.5.5.5 (XFF from trusted proxy)", got)
	}
}

func TestClientIPForRateLimit_IgnoresXFFFromUntrustedSource(t *testing.T) {
	// The bypass-closed assertion: even with TrustedProxies set, if the
	// connection didn't come from one of those addresses, XFF must be
	// ignored — otherwise the limiter is still trivially bypassable.
	h := newClientIPHandler(t, "10.0.0.0/8")

	req := httptest.NewRequest("POST", "/", nil)
	req.RemoteAddr = "203.0.113.5:1234" // NOT inside trusted prefix
	req.Header.Set("X-Forwarded-For", "5.5.5.5")

	if got := h.clientIPForRateLimit(req); got != "203.0.113.5" {
		t.Fatalf("untrusted: got %q, want 203.0.113.5 — XFF must be ignored when source isn't in TrustedProxies", got)
	}
}

func TestClientIPForRateLimit_MultiHopXFFRightmostUntrustedWins(t *testing.T) {
	h := newClientIPHandler(t, "10.0.0.0/8")

	cases := []struct {
		name string
		xff  []string
		want string
	}{
		{
			name: "client followed by trusted proxy",
			xff:  []string{"5.5.5.5, 10.0.0.7"},
			want: "5.5.5.5",
		},
		{
			name: "spoofed leftmost entry behind single trusted proxy",
			xff:  []string{"1.2.3.4, 203.0.113.5"},
			want: "203.0.113.5",
		},
		{
			name: "spoofed leftmost entry behind multi-hop trusted proxies",
			xff:  []string{"1.2.3.4, 203.0.113.5, 10.0.0.7"},
			want: "203.0.113.5",
		},
		{
			name: "multiple X-Forwarded-For header lines",
			xff:  []string{"1.2.3.4", "203.0.113.5, 10.0.0.7"},
			want: "203.0.113.5",
		},
		{
			name: "ipv4-mapped trusted proxy skipped and client canonicalized",
			xff:  []string{"1.2.3.4, ::ffff:203.0.113.5, ::ffff:10.0.0.7"},
			want: "203.0.113.5",
		},
		{
			name: "non-canonical ipv6 canonicalized",
			xff:  []string{"1.2.3.4, 2001:0db8:0000::0001"},
			want: "2001:db8::1",
		},
		{
			name: "malformed leftmost entry ignored when rightmost is valid",
			xff:  []string{"not-an-ip, 203.0.113.5"},
			want: "203.0.113.5",
		},
		{
			name: "malformed entry stops walk instead of trusting leftmost",
			xff:  []string{"1.2.3.4, not-an-ip, 10.0.0.7"},
			want: "10.1.2.3",
		},
		{
			name: "zoned ipv6 entry rejected",
			xff:  []string{"2001:db8::1%eth0"},
			want: "10.1.2.3",
		},
		{
			name: "zoned ipv4-mapped entry rejected",
			xff:  []string{"::ffff:203.0.113.5%eth0"},
			want: "10.1.2.3",
		},
		{
			name: "zoned ipv4-mapped entry is not treated as trusted proxy",
			xff:  []string{"1.2.3.4, ::ffff:10.0.0.7%eth0"},
			want: "10.1.2.3",
		},
		{
			name: "all trusted proxies falls back to RemoteAddr",
			xff:  []string{"10.0.0.8, 10.0.0.7"},
			want: "10.1.2.3",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("POST", "/", nil)
			req.RemoteAddr = "10.1.2.3:9999"
			for _, v := range tc.xff {
				req.Header.Add("X-Forwarded-For", v)
			}
			if got := h.clientIPForRateLimit(req); got != tc.want {
				t.Fatalf("XFF=%v: got %q, want %q", tc.xff, got, tc.want)
			}
		})
	}
}

func TestClientIPForRateLimit_FallsBackToXRealIPWhenXFFEmpty(t *testing.T) {
	h := newClientIPHandler(t, "10.0.0.0/8")

	req := httptest.NewRequest("POST", "/", nil)
	req.RemoteAddr = "10.1.2.3:9999"
	req.Header.Set("X-Real-IP", "7.7.7.7")

	if got := h.clientIPForRateLimit(req); got != "7.7.7.7" {
		t.Fatalf("X-Real-IP fallback: got %q, want 7.7.7.7", got)
	}
}

func TestClientIPForRateLimit_RejectsInvalidXRealIP(t *testing.T) {
	h := newClientIPHandler(t, "10.0.0.0/8")

	for _, val := range []string{"not-an-ip", "2001:db8::1%eth0", "::ffff:203.0.113.5%eth0"} {
		req := httptest.NewRequest("POST", "/", nil)
		req.RemoteAddr = "10.1.2.3:9999"
		req.Header.Set("X-Real-IP", val)

		if got := h.clientIPForRateLimit(req); got != "10.1.2.3" {
			t.Fatalf("X-Real-IP=%q: got %q, want 10.1.2.3", val, got)
		}
	}
}

func TestClientIPForRateLimit_MalformedXFFDoesNotFallBackToXRealIP(t *testing.T) {
	h := newClientIPHandler(t, "10.0.0.0/8")

	req := httptest.NewRequest("POST", "/", nil)
	req.RemoteAddr = "10.1.2.3:9999"
	req.Header.Set("X-Forwarded-For", "not-an-ip")
	req.Header.Set("X-Real-IP", "203.0.113.5")

	if got := h.clientIPForRateLimit(req); got != "10.1.2.3" {
		t.Fatalf("malformed XFF with valid X-Real-IP: got %q, want 10.1.2.3", got)
	}
}

func TestClientIPForRateLimit_IPv6RemoteAddrIsParsed(t *testing.T) {
	// IPv6 RemoteAddr is "[::1]:port" — make sure the host extraction
	// peels off the brackets and the CIDR check works.
	h := newClientIPHandler(t, "::1/128")

	req := httptest.NewRequest("POST", "/", nil)
	req.RemoteAddr = "[::1]:5000"
	req.Header.Set("X-Forwarded-For", "9.9.9.9")

	if got := h.clientIPForRateLimit(req); got != "9.9.9.9" {
		t.Fatalf("IPv6 trusted: got %q, want 9.9.9.9", got)
	}
}

func TestClientIPForRateLimit_IPv6UntrustedKeepsRemoteAddr(t *testing.T) {
	h := newClientIPHandler(t, "10.0.0.0/8")

	req := httptest.NewRequest("POST", "/", nil)
	req.RemoteAddr = "[2001:db8::1]:5000"
	req.Header.Set("X-Forwarded-For", "9.9.9.9")

	if got := h.clientIPForRateLimit(req); got != "2001:db8::1" {
		t.Fatalf("IPv6 untrusted: got %q, want 2001:db8::1", got)
	}
}

func TestClientIPForRateLimit_ForgedLeadingXFFIgnored(t *testing.T) {
	// A client can write anything to the left of what our proxy appends.
	// The key must be the address the trusted proxy saw, not the forgery.
	h := newClientIPHandler(t, "10.0.0.0/8")

	req := httptest.NewRequest("POST", "/", nil)
	req.RemoteAddr = "10.1.2.3:9999"
	req.Header.Set("X-Forwarded-For", "1.1.1.1, 5.5.5.5")

	if got := h.clientIPForRateLimit(req); got != "5.5.5.5" {
		t.Fatalf("forged XFF: got %q, want 5.5.5.5 (address the trusted proxy appended)", got)
	}
}
