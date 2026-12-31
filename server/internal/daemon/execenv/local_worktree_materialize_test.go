package execenv

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/worktreemat"
)

// Copying dependencies takes as long as they are big, so siblings must be able
// to use the repository meanwhile, and the copy must not run without a limit.
func TestPrepareLocalWorktreeCopiesDependenciesOutsideTheRepositoryLock(t *testing.T) {
	repo := newTestRepo(t)
	for name, content := range map[string]string{
		".gitignore":                "node_modules/\n",
		".worktreeinclude":          "node_modules\n",
		"node_modules/pkg/index.js": "module.exports = 1\n",
	} {
		path := filepath.Join(repo, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	gitRun(t, repo, "add", ".gitignore", ".worktreeinclude")
	gitRun(t, repo, "commit", "-m", "declare reusable dependencies")

	original := materializeWorktree
	t.Cleanup(func() { materializeWorktree = original })
	calls := 0
	materializeWorktree = func(ctx context.Context, opts worktreemat.MaterializeOptions) (worktreemat.MaterializeResult, error) {
		calls++
		if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > materializeTimeout {
			t.Errorf("deadline = %v (set: %v), want one within %s", deadline, ok, materializeTimeout)
		}
		path, err := gitRootLockPath(opts.CowSourceDir)
		if err != nil {
			t.Fatal(err)
		}
		f, err := openLockFile(path)
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if free, err := lockFileExclusiveNonBlocking(f); err != nil || !free {
			t.Errorf("repository lock free = %v, %v while dependencies are copied, want true", free, err)
		} else if err := unlockFile(f); err != nil {
			t.Error(err)
		}
		return original(ctx, opts)
	}

	wt := prepareForTest(t, repo)
	if calls != 1 {
		t.Fatalf("dependencies materialized %d times, want 1", calls)
	}
	if got := readFile(t, filepath.Join(wt.Path, "node_modules", "pkg", "index.js")); got != "module.exports = 1\n" {
		t.Errorf("copied dependency = %q", got)
	}
	if status := gitRun(t, wt.Path, "status", "--porcelain"); status != "" {
		t.Errorf("worktree is dirty after copying dependencies: %q", status)
	}
	wt.Discard(worktreeTestLogger())
}
