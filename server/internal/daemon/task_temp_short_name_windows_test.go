//go:build windows

package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

// #12853: when the Windows profile folder name is longer than eight
// characters, TMP/TEMP come spelled with an 8.3 short name
// (C:\Users\LONGNA~1\AppData\Local\Temp), and the task TMPDIR inherited it.
// Codex's unelevated sandbox reads TMPDIR verbatim on one side and
// canonicalizes it to the long name on the other, so the two writable-root
// sets differed and Codex refused every command. The task TMPDIR must carry
// the long spelling.

func longPathName(t *testing.T, p string) string {
	t.Helper()
	ptr, err := windows.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetLongPathName(ptr, &buf[0], uint32(len(buf)))
	if err != nil {
		t.Fatalf("GetLongPathName(%q): %v", p, err)
	}
	return windows.UTF16ToString(buf[:n])
}

func shortPathName(t *testing.T, p string) string {
	t.Helper()
	ptr, err := windows.UTF16PtrFromString(p)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetShortPathName(ptr, &buf[0], uint32(len(buf)))
	if err != nil {
		t.Fatalf("GetShortPathName(%q): %v", p, err)
	}
	return windows.UTF16ToString(buf[:n])
}

// testTaskTempDirUsesLongNameForShortNameHostTemp runs as a subtest of
// TestTaskTempBaseDir, which the Windows CI job already selects.
func testTaskTempDirUsesLongNameForShortNameHostTemp(t *testing.T) {
	long := filepath.Join(longPathName(t, t.TempDir()), "LongProfileFolderName")
	if err := os.Mkdir(long, 0o700); err != nil {
		t.Fatal(err)
	}
	short := shortPathName(t, long)
	if strings.EqualFold(short, long) {
		t.Skip("8.3 short names are disabled on this volume")
	}
	t.Setenv("TMP", short)
	t.Setenv("TEMP", short)

	base, _, err := taskTempBaseDir()
	if err != nil {
		t.Fatalf("taskTempBaseDir(): %v", err)
	}
	if !strings.EqualFold(base, long) {
		t.Fatalf("taskTempBaseDir() = %q, want long spelling %q (host temp is %q)", base, long, short)
	}

	dir, lock, err := ensureTaskTempDir("root", "ws", "task")
	if err != nil {
		t.Fatalf("ensureTaskTempDir(): %v", err)
	}
	t.Cleanup(func() {
		execenv.ReleaseTaskTempLock(lock)
		_ = os.RemoveAll(dir)
	})
	if !strings.EqualFold(filepath.Dir(dir), long) {
		t.Fatalf("ensureTaskTempDir() = %q, want a child of %q", dir, long)
	}
}
