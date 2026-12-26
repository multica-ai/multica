//go:build darwin

package httptransport

import (
	"fmt"
	"os/exec"
)

// loadSystemProxy reads the active macOS network service proxy settings via
// `scutil --proxy`. Using scutil avoids cgo/SystemConfiguration bindings and
// keeps the CLI a static, cross-compilable binary. Only manual HTTP/HTTPS/SOCKS
// proxies are supported; PAC (AutoConfigURL) configurations are ignored.
func loadSystemProxy() (systemProxyConfig, error) {
	out, err := exec.Command("scutil", "--proxy").Output()
	if err != nil {
		return systemProxyConfig{}, fmt.Errorf("scutil --proxy: %w", err)
	}
	return parseScutilProxyOutput(out)
}
