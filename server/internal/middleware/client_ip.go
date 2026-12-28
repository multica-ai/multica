package middleware

import (
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"strings"
)

// Trusted-proxy configuration. MULTICA_TRUSTED_PROXIES is the one setting;
// RATE_LIMIT_TRUSTED_PROXIES is the name the rate limiters used to read and is
// still honored so existing deployments keep their behavior.
const (
	EnvTrustedProxies       = "MULTICA_TRUSTED_PROXIES"
	EnvLegacyTrustedProxies = "RATE_LIMIT_TRUSTED_PROXIES"
)

// ParseTrustedProxies parses a comma-separated list of CIDR prefixes. Invalid
// entries are logged and skipped so one typo cannot take the server down.
// Empty input returns nil, which means "trust no proxy, use RemoteAddr only".
func ParseTrustedProxies(raw string) []netip.Prefix {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []netip.Prefix
	for _, part := range strings.Split(raw, ",") {
		s := strings.TrimSpace(part)
		if s == "" {
			continue
		}
		p, err := netip.ParsePrefix(s)
		if err != nil {
			slog.Warn("trusted proxies: ignoring invalid CIDR", "value", s, "error", err)
			continue
		}
		out = append(out, p.Masked())
	}
	return out
}

// TrustedProxiesFromEnv returns the union of MULTICA_TRUSTED_PROXIES and the
// legacy RATE_LIMIT_TRUSTED_PROXIES, without duplicates.
func TrustedProxiesFromEnv(getenv func(string) string) []netip.Prefix {
	primary := ParseTrustedProxies(getenv(EnvTrustedProxies))
	legacyRaw := getenv(EnvLegacyTrustedProxies)
	if strings.TrimSpace(legacyRaw) == "" {
		return primary
	}
	slog.Warn("RATE_LIMIT_TRUSTED_PROXIES is deprecated; set MULTICA_TRUSTED_PROXIES instead (both are honored)")
	out := primary
	for _, p := range ParseTrustedProxies(legacyRaw) {
		if !containsPrefix(out, p) {
			out = append(out, p)
		}
	}
	return out
}

func containsPrefix(list []netip.Prefix, p netip.Prefix) bool {
	for _, q := range list {
		if q == p {
			return true
		}
	}
	return false
}

func addrInPrefixes(addr netip.Addr, prefixes []netip.Prefix) bool {
	for _, p := range prefixes {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// parseHostAddr parses an IP that may carry a port or IPv6 brackets
// ("1.2.3.4", "1.2.3.4:80", "[::1]:80", "::1"). IPv4-mapped IPv6 addresses
// are unmapped so one client never shows up under two spellings.
func parseHostAddr(s string) (netip.Addr, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return netip.Addr{}, false
	}
	if addr, err := netip.ParseAddr(s); err == nil {
		return addr.Unmap().WithZone(""), true
	}
	if host, _, err := net.SplitHostPort(s); err == nil {
		if addr, err := netip.ParseAddr(host); err == nil {
			return addr.Unmap().WithZone(""), true
		}
	}
	if strings.HasPrefix(s, "[") && strings.HasSuffix(s, "]") {
		if addr, err := netip.ParseAddr(s[1 : len(s)-1]); err == nil {
			return addr.Unmap().WithZone(""), true
		}
	}
	return netip.Addr{}, false
}

// parseHop parses one forwarded-header entry. Trusted proxies must write plain
// addresses: an entry with a port or a zone is not one. The zone is checked
// before Unmap, which drops it from IPv4-mapped IPv6 addresses.
func parseHop(s string) (netip.Addr, bool) {
	addr, err := netip.ParseAddr(strings.TrimSpace(s))
	if err != nil || addr.Zone() != "" {
		return netip.Addr{}, false
	}
	return addr.Unmap(), true
}

// ResolveClientIP returns the caller's address and the TCP peer that
// connected to this server.
//
// Forwarding headers are believed only when the peer is a trusted proxy.
// X-Forwarded-For (repeated lines are one list) is then walked from right to
// left, skipping the trusted proxies that appended themselves; the first
// address that is not a trusted proxy is the client. Everything to its left
// was written by the client and is ignored, so a forged leading entry cannot
// pick the address. When the walk finds no client (a blank or unparseable
// entry, or only trusted hops) the peer is used. X-Real-IP counts only when
// the trusted peer sent no X-Forwarded-For.
//
// The client is invalid only when RemoteAddr itself cannot be parsed.
func ResolveClientIP(r *http.Request, trusted []netip.Prefix) (client, peer netip.Addr) {
	peer, ok := parseHostAddr(r.RemoteAddr)
	if !ok {
		return netip.Addr{}, netip.Addr{}
	}
	if len(trusted) == 0 || !addrInPrefixes(peer, trusted) {
		return peer, peer
	}

	forwarded := strings.Join(r.Header.Values("X-Forwarded-For"), ",")
	if strings.Trim(forwarded, ", \t") == "" {
		if real, ok := parseHop(r.Header.Get("X-Real-IP")); ok {
			return real, peer
		}
		return peer, peer
	}

	hops := strings.Split(forwarded, ",")
	for i := len(hops) - 1; i >= 0; i-- {
		hop, ok := parseHop(hops[i])
		if !ok {
			break
		}
		if !addrInPrefixes(hop, trusted) {
			return hop, peer
		}
	}
	return peer, peer
}

// ClientIP returns the caller's exact address as a string, from the request
// metadata when RequestMetadata ran and by resolving the request against
// trusted otherwise. Empty when RemoteAddr cannot be parsed.
func ClientIP(r *http.Request, trusted []netip.Prefix) string {
	if meta := RequestMetaFromContext(r.Context()); meta != nil {
		if meta.ClientIP.IsValid() {
			return meta.ClientIP.String()
		}
		return ""
	}
	client, _ := ResolveClientIP(r, trusted)
	if !client.IsValid() {
		return ""
	}
	return client.String()
}
