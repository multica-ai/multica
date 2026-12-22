//go:build windows

package execenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

// The login home's lock directory is shared by an agent's running tasks, so a
// link that is already right must stay in place. Without Developer Mode it is a
// junction, which os.Lstat does not report as a symlink.
func TestCodexMcpAuthKeepsLockJunction(t *testing.T) {
	root := t.TempDir()
	locks := filepath.Join(root, "locks")
	link := filepath.Join(root, "auth", codexMcpOAuthLocksDir)
	for _, dir := range []string{locks, filepath.Dir(link)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if out, err := exec.Command("cmd", "/c", "mklink", "/J", link, locks).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %s: %v", out, err)
	}
	before, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if before.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("expected a junction, got %v", before.Mode())
	}

	if err := ensureCodexDirLink(link, locks); err != nil {
		t.Fatal(err)
	}
	after, err := os.Lstat(link)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) {
		t.Fatal("a junction that already points at the lock directory was replaced")
	}

	// A stale junction is replaced without touching what it pointed at.
	moved := filepath.Join(root, "moved")
	kept := filepath.Join(locks, "store.lock")
	if err := os.WriteFile(kept, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := ensureCodexDirLink(link, moved); err != nil {
		t.Fatal(err)
	}
	if !sameCodexDir(link, moved) {
		t.Fatal("the stale junction was not repointed")
	}
	if _, err := os.Stat(kept); err != nil {
		t.Fatalf("replacing the junction reached into its target: %v", err)
	}
}
