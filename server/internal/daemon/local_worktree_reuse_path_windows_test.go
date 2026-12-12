//go:build windows

package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/sys/windows"
)

// A workspaces root configured through an 8.3 short name (as %TEMP% often is)
// must still let a follow-up find the prior worktree env root, and must guard
// that root under the key the GC scan uses (#12301).
func TestResolveWorktreePriorEnvRootThroughShortNameWorkspacesRoot(t *testing.T) {
	long := filepath.Join(t.TempDir(), "multica-long-workspaces-root")
	if err := os.MkdirAll(long, 0o755); err != nil {
		t.Fatal(err)
	}
	longPtr, err := windows.UTF16PtrFromString(long)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]uint16, windows.MAX_LONG_PATH)
	n, err := windows.GetShortPathName(longPtr, &buf[0], uint32(len(buf)))
	if err != nil || n == 0 {
		t.Skipf("GetShortPathName unavailable: %v", err)
	}
	short := windows.UTF16ToString(buf[:n])
	if strings.EqualFold(short, long) {
		t.Skip("8.3 short names are disabled on this volume")
	}
	assertPriorWorktreeRootResolves(t, short)
}
