//go:build windows

package daemon

import "testing"

func requireShell(t *testing.T) {
	t.Skip("job tests use sh; the Windows exit-code mapping is covered in wakeupcallback")
}
