//go:build windows

package daemon

import (
	"fmt"
	"strings"

	"golang.org/x/sys/windows"
)

// readPersistedPath asks Windows to build this user's environment from the
// registry and returns its PATH: the system directories followed by the user's.
// Letting Windows build it also expands references to variables that are newer
// than this process, such as the %NVM_SYMLINK% entry nvm-windows adds.
func readPersistedPath() (string, error) {
	var token windows.Token
	if err := windows.OpenProcessToken(windows.CurrentProcess(), windows.TOKEN_QUERY|windows.TOKEN_DUPLICATE, &token); err != nil {
		return "", fmt.Errorf("open process token: %w", err)
	}
	defer token.Close()
	env, err := token.Environ(false)
	if err != nil {
		return "", fmt.Errorf("build user environment: %w", err)
	}
	for _, entry := range env {
		if name, value, ok := strings.Cut(entry, "="); ok && strings.EqualFold(name, "PATH") {
			return value, nil
		}
	}
	return "", nil
}
