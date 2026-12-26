//go:build !windows

package daemon

import (
	"os"
	"testing"

	"golang.org/x/sys/unix"
)

func lockQuotaMarker(t *testing.T, path string, exclusive bool) *os.File {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	mode := unix.LOCK_SH
	if exclusive {
		mode = unix.LOCK_EX
	}
	if err := unix.Flock(int(f.Fd()), mode|unix.LOCK_NB); err != nil {
		f.Close()
		t.Fatal(err)
	}
	return f
}
