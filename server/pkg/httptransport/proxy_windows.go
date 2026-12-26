//go:build windows

package httptransport

import (
	"errors"

	"golang.org/x/sys/windows/registry"
)

const internetSettingsKey = `Software\Microsoft\Windows\CurrentVersion\Internet Settings`

// loadSystemProxy reads the current user's WinINet proxy settings, which is
// what desktop proxy clients enable through the Windows system proxy toggle.
func loadSystemProxy() (systemProxyConfig, error) {
	key, err := registry.OpenKey(registry.CURRENT_USER, internetSettingsKey, registry.QUERY_VALUE)
	if err != nil {
		return systemProxyConfig{}, err
	}
	defer key.Close()

	enable, _, err := key.GetIntegerValue("ProxyEnable")
	if err != nil {
		if errors.Is(err, registry.ErrNotExist) {
			return systemProxyConfig{}, nil
		}
		return systemProxyConfig{}, err
	}
	server, _, err := key.GetStringValue("ProxyServer")
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return systemProxyConfig{}, err
	}
	override, _, err := key.GetStringValue("ProxyOverride")
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return systemProxyConfig{}, err
	}
	return parseWindowsProxySettings(enable != 0, server, override)
}
