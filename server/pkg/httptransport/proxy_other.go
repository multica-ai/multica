//go:build !darwin && !windows

package httptransport

// loadSystemProxy is a no-op on platforms without a single per-user system
// proxy setting. Explicit HTTP_PROXY / HTTPS_PROXY / ALL_PROXY still work
// through Proxy.
func loadSystemProxy() (systemProxyConfig, error) {
	return systemProxyConfig{}, nil
}
