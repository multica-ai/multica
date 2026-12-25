// Package publicip resolves outbound targets that must be on the public internet.
package publicip

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strings"
)

type Resolver interface {
	LookupNetIP(context.Context, string, string) ([]netip.Addr, error)
}

// ErrNonPublic marks a policy rejection distinct from a DNS failure.
var ErrNonPublic = errors.New("non-public address")

// Lookup checks every answer before returning any. Callers must dial the
// returned addresses directly to avoid a second, unchecked DNS lookup.
func Lookup(ctx context.Context, resolver Resolver, host string) ([]netip.Addr, error) {
	// Parse literals locally. LookupNetIP drops the zone of an IPv6 literal.
	var addrs []netip.Addr
	if addr, err := netip.ParseAddr(host); err == nil {
		addrs = []netip.Addr{addr}
	} else {
		if strings.Contains(host, "%") {
			return nil, ErrNonPublic
		}
		if resolver == nil {
			resolver = net.DefaultResolver
		}
		addrs, err = resolver.LookupNetIP(ctx, "ip", host)
		if err != nil {
			return nil, err
		}
		if len(addrs) == 0 {
			return nil, errors.New("no addresses found")
		}
	}
	for _, addr := range addrs {
		if !isPublic(addr) {
			return nil, fmt.Errorf("%w %s", ErrNonPublic, addr)
		}
	}
	return addrs, nil
}

var nonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), // deprecated 6to4 relay anycast
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	// Reject legacy and local transition ranges. Only the well-known
	// NAT64 prefix has a mapping we can check here.
	netip.MustParsePrefix("::/96"),          // deprecated IPv4-compatible
	netip.MustParsePrefix("64:ff9b:1::/48"), // local-use NAT64
	netip.MustParsePrefix("100::/64"),       // discard-only
	netip.MustParsePrefix("100:0:0:1::/64"), // dummy prefix
	netip.MustParsePrefix("2001::/32"),      // Teredo
	netip.MustParsePrefix("2001:2::/48"),    // benchmarking
	netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2001:10::/28"), // deprecated ORCHID
	netip.MustParsePrefix("2001:20::/28"), // ORCHIDv2
	netip.MustParsePrefix("2002::/16"),    // 6to4
	netip.MustParsePrefix("3fff::/20"),    // documentation
	netip.MustParsePrefix("5f00::/16"),    // segment routing
	netip.MustParsePrefix("fec0::/10"),    // deprecated site-local
}

var wellKnownNAT64Prefix = netip.MustParsePrefix("64:ff9b::/96")

func isPublic(addr netip.Addr) bool {
	// Unmap discards the zone of an IPv4-mapped IPv6 address.
	if addr.Zone() != "" {
		return false
	}
	addr = addr.Unmap()
	if !addr.IsGlobalUnicast() || addr.IsPrivate() {
		return false
	}
	if wellKnownNAT64Prefix.Contains(addr) {
		// Apply the same policy to the IPv4 destination in the low 32 bits.
		raw := addr.As16()
		return isPublic(netip.AddrFrom4([4]byte(raw[12:16])))
	}
	for _, prefix := range nonPublicPrefixes {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}
