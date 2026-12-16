package daemon

import (
	"os"
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

func lockQuotaMarker(t *testing.T, path string, exclusive bool) *os.File {
	t.Helper()
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(p, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	flags := uint32(windows.LOCKFILE_FAIL_IMMEDIATELY)
	if exclusive {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	if err := windows.LockFileEx(h, flags, 0, 1, 0, new(windows.Overlapped)); err != nil {
		windows.CloseHandle(h)
		t.Fatal(err)
	}
	return os.NewFile(uintptr(h), path)
}

func TestGCQuotaHoldIgnoresJunction(t *testing.T) {
	task, external := t.TempDir(), t.TempDir()
	startQuotaWorker(t, filepath.Join(external, ".multica-hold"))
	createJunction(t, external, filepath.Join(task, "workdir"))
	if execenv.QuotaHoldActive(task) {
		t.Fatal("followed workdir junction")
	}
}
