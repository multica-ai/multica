//go:build !windows

package execenv

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestQuotaHoldOwner(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "marker")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if !ownsQuotaMarker(f, info) {
		t.Fatal("rejected own marker")
	}
	// Change only the in-memory stat snapshot. No privileged chown needed.
	info.Sys().(*syscall.Stat_t).Uid++
	if ownsQuotaMarker(f, info) {
		t.Fatal("accepted another user's marker")
	}
}

func TestQuotaHoldFIFO(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "workdir")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := unix.Mkfifo(filepath.Join(dir, quotaHoldMarker), 0o600); err != nil {
		t.Fatal(err)
	}
	done := make(chan bool, 1)
	go func() {
		held := QuotaHoldActive(root)
		// Also exercise a FIFO substituted between Lstat and open.
		if f, err := openQuotaMarker(root); err == nil {
			f.Close()
		}
		done <- held
	}()
	select {
	case held := <-done:
		if held {
			t.Fatal("FIFO protected task")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("probe blocked on FIFO")
	}
}
