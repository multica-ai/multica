package localenv

import (
	"fmt"
	"net/netip"
	"net/url"
	"strings"
)

// DefaultHost is the host in environment URLs. It opens only on the machine
// running the environment, unless that machine names a host others can reach.
const DefaultHost = "localhost"

// ParsePublicHost reads a hostname or IP address into the form it takes in a
// URL, which puts an IPv6 address in brackets. Empty means DefaultHost.
func ParsePublicHost(value string) (string, error) {
	host := strings.TrimSpace(value)
	if host == "" {
		return DefaultHost, nil
	}
	if addr, err := netip.ParseAddr(strings.Trim(host, "[]")); err == nil && addr.Is6() && addr.Zone() == "" {
		return "[" + addr.String() + "]", nil
	}
	if u, err := url.Parse("http://" + host); err != nil || u.Host != host || strings.ContainsAny(host, ":[]") {
		return "", fmt.Errorf("%q must be a hostname or IP address without a scheme, port or path", host)
	}
	return host, nil
}

// publicURL points a localhost URL at the public host. Any other host, such as
// 127.0.0.1, is the repository's own choice and stays as declared.
func publicURL(raw, host string) string {
	u, err := url.Parse(raw)
	if host == DefaultHost || err != nil || u.Hostname() != DefaultHost {
		return raw
	}
	u.Host = host + strings.TrimPrefix(u.Host, DefaultHost)
	return u.String()
}
