package middleware

import (
	"net/http/httptest"
	"net/netip"
	"testing"
)

func prefixes(cidrs ...string) []netip.Prefix {
	out := make([]netip.Prefix, 0, len(cidrs))
	for _, c := range cidrs {
		out = append(out, netip.MustParsePrefix(c))
	}
	return out
}

func TestResolveClientIP(t *testing.T) {
	trusted := prefixes("10.0.0.0/8", "2001:db8:ffff::/48")
	cases := []struct {
		name       string
		trusted    []netip.Prefix
		remoteAddr string
		xff        []string
		xRealIP    string
		wantClient string
		wantPeer   string
	}{
		{
			name:       "no trusted proxies ignores headers",
			remoteAddr: "203.0.113.1:9000",
			xff:        []string{"198.51.100.1"},
			xRealIP:    "198.51.100.2",
			wantClient: "203.0.113.1",
			wantPeer:   "203.0.113.1",
		},
		{
			name:       "untrusted peer ignores headers",
			trusted:    trusted,
			remoteAddr: "203.0.113.99:9000",
			xff:        []string{"198.51.100.1"},
			wantClient: "203.0.113.99",
			wantPeer:   "203.0.113.99",
		},
		{
			name:       "trusted peer, single hop",
			trusted:    trusted,
			remoteAddr: "10.0.0.1:9000",
			xff:        []string{"198.51.100.42"},
			wantClient: "198.51.100.42",
			wantPeer:   "10.0.0.1",
		},
		{
			name:       "forged leading entry is ignored",
			trusted:    trusted,
			remoteAddr: "10.0.0.1:9000",
			xff:        []string{"1.1.1.1, 198.51.100.42"},
			wantClient: "198.51.100.42",
			wantPeer:   "10.0.0.1",
		},
		{
			name:       "trusted inner hops are skipped",
			trusted:    trusted,
			remoteAddr: "10.0.0.1:9000",
			xff:        []string{"198.51.100.42, 10.0.0.5, 10.0.0.6"},
			wantClient: "198.51.100.42",
			wantPeer:   "10.0.0.1",
		},
		{
			name:       "multiple header lines are one list",
			trusted:    trusted,
			remoteAddr: "10.0.0.1:9000",
			xff:        []string{"1.1.1.1", "198.51.100.42, 10.0.0.5"},
			wantClient: "198.51.100.42",
			wantPeer:   "10.0.0.1",
		},
		{
			name:       "malformed hop falls back to the peer",
			trusted:    trusted,
			remoteAddr: "10.0.0.1:9000",
			xff:        []string{"1.1.1.1, garbage, 10.0.0.5"},
			wantClient: "10.0.0.1",
			wantPeer:   "10.0.0.1",
		},
		{
			name:       "all hops trusted falls back to the peer",
			trusted:    trusted,
			remoteAddr: "10.0.0.1:9000",
			xff:        []string{"10.0.0.7, 10.0.0.5"},
			wantClient: "10.0.0.1",
			wantPeer:   "10.0.0.1",
		},
		{
			name:       "X-Real-IP only without X-Forwarded-For",
			trusted:    trusted,
			remoteAddr: "10.0.0.1:9000",
			xRealIP:    "198.51.100.7",
			wantClient: "198.51.100.7",
			wantPeer:   "10.0.0.1",
		},
		{
			name:       "X-Real-IP loses to X-Forwarded-For",
			trusted:    trusted,
			remoteAddr: "10.0.0.1:9000",
			xff:        []string{"198.51.100.42"},
			xRealIP:    "198.51.100.7",
			wantClient: "198.51.100.42",
			wantPeer:   "10.0.0.1",
		},
		{
			name:       "IPv6 peer and client keep exact addresses",
			trusted:    trusted,
			remoteAddr: "[2001:db8:ffff::1]:443",
			xff:        []string{"2001:db8:1:2:3:4:5:6"},
			wantClient: "2001:db8:1:2:3:4:5:6",
			wantPeer:   "2001:db8:ffff::1",
		},
		{
			name:       "IPv4-mapped peer is unmapped",
			trusted:    trusted,
			remoteAddr: "[::ffff:10.0.0.1]:443",
			xff:        []string{"198.51.100.42"},
			wantClient: "198.51.100.42",
			wantPeer:   "10.0.0.1",
		},
		{
			name:       "hop with a port is not a plain address",
			trusted:    trusted,
			remoteAddr: "10.0.0.1:9000",
			xff:        []string{"198.51.100.42:51234"},
			wantClient: "10.0.0.1",
			wantPeer:   "10.0.0.1",
		},
		{
			name:       "unparseable RemoteAddr",
			trusted:    trusted,
			remoteAddr: "pipe",
			xff:        []string{"198.51.100.42"},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/", nil)
			req.RemoteAddr = tc.remoteAddr
			for _, v := range tc.xff {
				req.Header.Add("X-Forwarded-For", v)
			}
			if tc.xRealIP != "" {
				req.Header.Set("X-Real-IP", tc.xRealIP)
			}
			client, peer := ResolveClientIP(req, tc.trusted)
			if got := addrString(client); got != tc.wantClient {
				t.Errorf("client = %q, want %q", got, tc.wantClient)
			}
			if got := addrString(peer); got != tc.wantPeer {
				t.Errorf("peer = %q, want %q", got, tc.wantPeer)
			}
		})
	}
}

func addrString(a netip.Addr) string {
	if !a.IsValid() {
		return ""
	}
	return a.String()
}

func TestTrustedProxiesFromEnv(t *testing.T) {
	env := func(values map[string]string) func(string) string {
		return func(k string) string { return values[k] }
	}
	cases := []struct {
		name string
		env  map[string]string
		want []string
	}{
		{"unset", nil, nil},
		{"primary only", map[string]string{EnvTrustedProxies: "10.0.0.0/8"}, []string{"10.0.0.0/8"}},
		{"legacy only", map[string]string{EnvLegacyTrustedProxies: "172.16.0.0/12"}, []string{"172.16.0.0/12"}},
		{
			"union without duplicates",
			map[string]string{EnvTrustedProxies: "10.0.0.0/8, 192.168.0.0/16", EnvLegacyTrustedProxies: "10.0.0.0/8,172.16.0.0/12"},
			[]string{"10.0.0.0/8", "192.168.0.0/16", "172.16.0.0/12"},
		},
		{"host bits are masked", map[string]string{EnvTrustedProxies: "10.1.2.3/8"}, []string{"10.0.0.0/8"}},
		{"invalid entries dropped", map[string]string{EnvTrustedProxies: "nope, 10.0.0.0/8"}, []string{"10.0.0.0/8"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := TrustedProxiesFromEnv(env(tc.env))
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", got, tc.want)
			}
			for i := range got {
				if got[i].String() != tc.want[i] {
					t.Fatalf("got %v, want %v", got, tc.want)
				}
			}
		})
	}
}

func TestClientIPPrefersRequestMetadata(t *testing.T) {
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "203.0.113.1:9000"
	meta := &RequestMeta{ClientIP: netip.MustParseAddr("198.51.100.42")}
	req = req.WithContext(WithRequestMeta(req.Context(), meta))

	if got := ClientIP(req, nil); got != "198.51.100.42" {
		t.Fatalf("ClientIP = %q, want the resolved metadata address", got)
	}
	if got := RateLimitKey(req, nil); got != "198.51.100.42" {
		t.Fatalf("RateLimitKey = %q, want the resolved metadata address", got)
	}
}
