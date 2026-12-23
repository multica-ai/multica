package vcs

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"
)

const instanceRequestTimeout = 15 * time.Second

// ErrForbiddenInstance is returned when an instance URL points at an address
// the VCS client must not fetch: loopback, link-local (including cloud
// metadata), unspecified, multicast, or a well-known metadata hostname.
// Private (RFC1918 / ULA) addresses are allowed — connecting a self-hosted
// Gitea, Forgejo, or GitLab on a LAN or compose network is the feature.
var ErrForbiddenInstance = errors.New("vcs: instance URL is not a permitted provider address")

// Resolver looks up a hostname. Tests inject a fake; production uses the
// default resolver.
type Resolver interface {
	LookupNetIP(context.Context, string, string) ([]netip.Addr, error)
}

var (
	httpClient = newInstanceHTTPClient()

	policyMu           sync.RWMutex
	testAddressAllowed func(netip.Addr) bool
)

// OverrideInstanceAddressPolicyForTest replaces the address predicate used by
// ValidateInstanceURL and the instance HTTP client. The returned function
// restores the previous policy. Production code must not call this.
func OverrideInstanceAddressPolicyForTest(fn func(netip.Addr) bool) func() {
	policyMu.Lock()
	prev := testAddressAllowed
	testAddressAllowed = fn
	policyMu.Unlock()
	return func() {
		policyMu.Lock()
		testAddressAllowed = prev
		policyMu.Unlock()
	}
}

// ValidateInstanceURL checks that a ConnectVCS instance URL is an absolute
// http(s) URL whose host is safe to request from the Multica server (GH #9439).
// userinfo is rejected so a token cannot be smuggled in the URL.
//
// A host that cannot be resolved is not forbidden: the lookup error is
// returned as-is, so the caller reports it like any other unreachable
// instance instead of as a rejected address.
func ValidateInstanceURL(ctx context.Context, raw string, resolver Resolver) error {
	parsed, err := url.Parse(NormalizeInstanceURL(raw))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") {
		return fmt.Errorf("instance URL must be an absolute http(s) URL")
	}
	if parsed.User != nil {
		return ErrForbiddenInstance
	}
	host := strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
	if host == "" || isForbiddenInstanceHostname(host) {
		return ErrForbiddenInstance
	}
	addresses, err := lookupInstanceAddresses(ctx, host, resolver)
	if err != nil {
		return err
	}
	if len(addresses) == 0 {
		return fmt.Errorf("resolve instance host: no addresses")
	}
	for _, address := range addresses {
		if !instanceAddressPermitted(address) {
			return ErrForbiddenInstance
		}
	}
	return nil
}

func lookupInstanceAddresses(ctx context.Context, host string, resolver Resolver) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{ip.Unmap()}, nil
	}
	if resolver == nil {
		resolver = currentInstanceResolver()
	}
	addresses, err := resolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, fmt.Errorf("resolve instance host: %w", err)
	}
	out := make([]netip.Addr, 0, len(addresses))
	for _, address := range addresses {
		out = append(out, address.Unmap())
	}
	return out, nil
}

func currentInstanceResolver() Resolver {
	return net.DefaultResolver
}

func instanceAddressPermitted(address netip.Addr) bool {
	address = address.Unmap()
	policyMu.RLock()
	fn := testAddressAllowed
	policyMu.RUnlock()
	if fn != nil {
		return fn(address)
	}
	return !isForbiddenInstanceAddress(address)
}

func isForbiddenInstanceHostname(host string) bool {
	switch host {
	case "localhost", "metadata", "metadata.google.internal", "metadata.goog", "instance-data":
		return true
	}
	return strings.HasSuffix(host, ".localhost")
}

// blockedInstancePrefixes are cloud metadata and other unicast ranges that are
// never a Git instance. RFC1918 and general ULA are intentionally not listed.
var blockedInstancePrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.100.100.200/32"), // Alibaba metadata
	// Only limited broadcast: the rest of 240.0.0.0/4 is in private use, for
	// example Istio auto-allocates 240.240.0.0/16 to ServiceEntry hosts.
	netip.MustParsePrefix("255.255.255.255/32"),
	netip.MustParsePrefix("fd00:ec2::/32"), // AWS IPv6 metadata
	netip.MustParsePrefix("100::/64"),      // discard-only (RFC 6666)
	// IPv6 transition ranges carry an IPv4 destination that the checks above
	// never see (2002:a9fe:a9fe::1 is 169.254.169.254 through a 6to4 relay,
	// and Teredo embeds obfuscated IPv4 endpoints in 2001::/32).
	// No Git instance lives here, so refuse them instead of decoding each one.
	netip.MustParsePrefix("::/96"),          // deprecated IPv4-compatible
	netip.MustParsePrefix("64:ff9b:1::/48"), // local-use NAT64 (RFC 8215)
	netip.MustParsePrefix("2001::/32"),      // Teredo (RFC 4380)
	netip.MustParsePrefix("2002::/16"),      // 6to4
}

// nat64WellKnownPrefix carries an IPv4 address in its low 32 bits. An IPv6-only
// cluster reaches every IPv4 instance through it, so the embedded address gets
// the IPv4 policy instead of a blanket refusal.
var nat64WellKnownPrefix = netip.MustParsePrefix("64:ff9b::/96")

func isForbiddenInstanceAddress(address netip.Addr) bool {
	address = address.Unmap()
	// A zone only scopes link-local addresses, which are refused anyway, and
	// netip.Prefix.Contains never matches a zoned address: fd00:ec2::254%0
	// would pass every prefix below. No Git instance URL needs one.
	if address.Zone() != "" {
		return true
	}
	if !address.IsValid() || address.IsLoopback() || address.IsLinkLocalUnicast() || address.IsLinkLocalMulticast() || address.IsMulticast() || address.IsUnspecified() {
		return true
	}
	if nat64WellKnownPrefix.Contains(address) {
		raw := address.As16()
		return isForbiddenInstanceAddress(netip.AddrFrom4([4]byte(raw[12:16])))
	}
	for _, prefix := range blockedInstancePrefixes {
		if prefix.Contains(address) {
			return true
		}
	}
	return false
}

// proxyDialKey marks a dial that connects to the configured proxy rather than
// to the instance itself.
type proxyDialKey struct{}

// instanceTransport checks the instance address of every request. When the
// request goes directly to the instance, the transport's DialContext resolves
// the host and dials only a permitted address, which also covers DNS changes
// between the check and the connection. When the request goes through a proxy,
// the dial connects to the proxy (often on 127.0.0.1), so the proxy itself is
// dialed unchecked and the instance host is validated here instead; the proxy
// resolves the host on its side.
type instanceTransport struct {
	base *http.Transport
}

func (t *instanceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	// A nil Proxy means a direct connection, which DialContext checks.
	if t.base.Proxy != nil {
		proxyURL, err := t.base.Proxy(req)
		if err != nil {
			return nil, err
		}
		if proxyURL != nil {
			if err := validateInstanceRequestURL(req.Context(), req.URL); err != nil {
				return nil, err
			}
			req = req.Clone(context.WithValue(req.Context(), proxyDialKey{}, true))
		}
	}
	return t.base.RoundTrip(req)
}

func validateInstanceRequestURL(ctx context.Context, u *url.URL) error {
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" || isForbiddenInstanceHostname(host) {
		return ErrForbiddenInstance
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if !instanceAddressPermitted(ip.Unmap()) {
			return ErrForbiddenInstance
		}
		return nil
	}
	addresses, err := lookupInstanceAddresses(ctx, host, nil)
	if err != nil {
		// Leave resolution failures to the proxy and report them as a normal
		// request failure, as a direct request would.
		return nil
	}
	for _, address := range addresses {
		if !instanceAddressPermitted(address) {
			return ErrForbiddenInstance
		}
	}
	return nil
}

func newInstanceHTTPClient() *http.Client {
	dialer := &net.Dialer{Timeout: instanceRequestTimeout, KeepAlive: 30 * time.Second}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		if proxied, _ := ctx.Value(proxyDialKey{}).(bool); proxied {
			return dialer.DialContext(ctx, network, address)
		}
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, err
		}
		addresses, err := lookupInstanceAddresses(ctx, strings.TrimSuffix(host, "."), nil)
		if err != nil {
			return nil, err
		}
		var last error
		for _, candidate := range addresses {
			if !instanceAddressPermitted(candidate) {
				last = ErrForbiddenInstance
				continue
			}
			conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(candidate.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			last = dialErr
		}
		if last == nil {
			last = ErrForbiddenInstance
		}
		return nil, last
	}
	return &http.Client{
		Timeout:       instanceRequestTimeout,
		Transport:     &instanceTransport{base: transport},
		CheckRedirect: checkInstanceRedirect,
	}
}

func checkInstanceRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 5 {
		return errors.New("too many redirects")
	}
	return ValidateInstanceURL(req.Context(), req.URL.String(), nil)
}
