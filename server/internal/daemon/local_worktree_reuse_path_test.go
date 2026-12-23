package daemon

import (
	"os"
	"path/filepath"
	"testing"
)

// assertPriorWorktreeRootResolves checks that a prior worktree WorkDir spelled
// under configuredRoot, whose trailing worktree directory Finalize already
// removed, still resolves to its env root, and that the guard root derives the
// same envRootGuardKey the GC scan derives for that root.
func assertPriorWorktreeRootResolves(t *testing.T, configuredRoot string) {
	t.Helper()
	envRoot := filepath.Join(configuredRoot, "ws", "mul-1-task")
	if err := os.MkdirAll(envRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	priorWorkDir := filepath.Join(envRoot, "worktree", "sub")

	_, relRoot, ok := resolveWorktreePriorEnvRoot(configuredRoot, priorWorkDir)
	if !ok {
		t.Fatalf("resolveWorktreePriorEnvRoot(%q, %q) declined", configuredRoot, priorWorkDir)
	}
	if want := filepath.Join("ws", "mul-1-task"); relRoot != want {
		t.Fatalf("relRoot = %q, want %q", relRoot, want)
	}

	guardKey, err := envRootGuardKey(priorEnvRootForGuard(configuredRoot, priorWorkDir))
	if err != nil {
		t.Fatal(err)
	}
	// gcWorkspace reaches task roots by joining directory entries onto the
	// configured workspaces root.
	gcKey, err := envRootGuardKey(envRoot)
	if err != nil {
		t.Fatal(err)
	}
	if guardKey != gcKey {
		t.Fatalf("guard key %q does not match GC key %q", guardKey, gcKey)
	}
}

func TestResolveWorktreePriorEnvRootThroughSymlinkedWorkspacesRoot(t *testing.T) {
	real := t.TempDir()
	alias := filepath.Join(t.TempDir(), "workspaces-link")
	if err := os.Symlink(real, alias); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	assertPriorWorktreeRootResolves(t, alias)
}
