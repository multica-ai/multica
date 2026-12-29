package execenv

import (
	"bytes"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// swapDetachedWorktreeRemoval replaces the post-unlock deletion for one test.
// The tests using it must not run in parallel: every Finalize in the package
// goes through the same hook.
func swapDetachedWorktreeRemoval(t *testing.T, remove func(string) error) {
	t.Helper()
	original := removeDetachedWorktree
	removeDetachedWorktree = remove
	t.Cleanup(func() { removeDetachedWorktree = original })
}

// prepareWithTrash is prepareForTest with a trash directory for Finalize to move
// the worktree to, as the daemon provides one.
func prepareWithTrash(t *testing.T, repo string) (wt *LocalWorktree, trashDir string) {
	t.Helper()
	wt = prepareForTest(t, repo)
	trashDir = t.TempDir()
	wt.TrashPath = func(string) (string, error) { return filepath.Join(trashDir, "entry"), nil }
	return wt, trashDir
}

func registeredWorktreeCount(t *testing.T, repo string) int {
	t.Helper()
	count := 0
	for _, line := range strings.Split(gitRun(t, repo, "worktree", "list", "--porcelain"), "\n") {
		if strings.HasPrefix(line, "worktree ") {
			count++
		}
	}
	return count
}

// repositoryLocked reports what a sibling task would find right now: a second
// open file description is excluded exactly like another process.
func repositoryLocked(t *testing.T, repo string) bool {
	t.Helper()
	lockPath, err := gitRootLockPath(repo)
	if err != nil {
		t.Fatalf("gitRootLockPath: %v", err)
	}
	f, err := openLockFile(lockPath)
	if err != nil {
		t.Fatalf("open lock file: %v", err)
	}
	defer f.Close()
	ok, err := lockFileExclusiveNonBlocking(f)
	if err != nil {
		t.Fatalf("try the repository lock: %v", err)
	}
	if ok {
		unlockFile(f)
	}
	return !ok
}

// Deleting a worktree takes as long as whatever the agent left in it — an
// installed node_modules is tens of seconds — and sibling tasks on the same
// repository queue on the git lock behind it until they time out (#11829).
// Only unregistering it needs the lock, so the deletion itself must run after
// the lock is released.
func TestFinalizeDeletesTheWorktreeAfterReleasingTheRepositoryLock(t *testing.T) {
	repo := newTestRepo(t)
	wt, _ := prepareWithTrash(t, repo)
	writeFile(t, filepath.Join(wt.Path, "agent.txt"), "agent work\n")
	writeFile(t, filepath.Join(wt.Path, "node_modules", "dep", "index.js"), "dependency\n")

	var deleted []string
	swapDetachedWorktreeRemoval(t, func(dir string) error {
		if repositoryLocked(t, repo) {
			t.Error("the repository lock is still held while the worktree is deleted")
		}
		if _, statErr := os.Lstat(wt.Path); !errors.Is(statErr, os.ErrNotExist) {
			t.Errorf("worktree path still occupied when deletion starts: %v", statErr)
		}
		if n := registeredWorktreeCount(t, repo); n != 1 {
			t.Errorf("worktree still registered when deletion starts: %d worktrees listed, want only the main one", n)
		}
		deleted = append(deleted, dir)
		return os.RemoveAll(dir)
	})

	outcome := finalizeOK(t, wt)

	if len(deleted) != 1 {
		t.Fatalf("the worktree was not deleted after the repository lock was released (deletions after unlock: %v)", deleted)
	}
	if outcome.Branch != wt.Branch {
		t.Errorf("Branch = %q, want %q", outcome.Branch, wt.Branch)
	}
	if got := gitRun(t, repo, "show", wt.Branch+":agent.txt"); got != "agent work" {
		t.Errorf("agent.txt on the delivered branch = %q", got)
	}
	if _, err := os.Lstat(wt.Path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("worktree path still exists after Finalize: %v", err)
	}
	if _, err := os.Lstat(deleted[0]); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("detached worktree %s still exists after Finalize: %v", deleted[0], err)
	}
}

func assertEmptyTrash(t *testing.T, trashDir string) {
	t.Helper()
	entries, err := os.ReadDir(trashDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("left in the trash directory: %v", entries)
	}
}

// A repository can share its installed dependencies with its worktrees through
// links. Deleting the worktree must drop the link and leave the target alone,
// and the list of links is in the admin dir that prune deletes, so the links
// have to be gone before the worktree is moved.
func TestFinalizeUnlinksSharedPathsBeforeDeletingTheDetachedWorktree(t *testing.T) {
	repo := newTestRepo(t)
	writeFile(t, filepath.Join(repo, ".gitignore"), "node_modules\n")
	writeFile(t, filepath.Join(repo, ".multica", "worktree.toml"), "shared = [\"node_modules\"]\n")
	gitRun(t, repo, "add", "-A")
	gitRun(t, repo, "commit", "-m", "share node_modules")
	dependency := filepath.Join(repo, "node_modules", "dep", "index.js")
	writeFile(t, dependency, "dependency\n")

	wt, trashDir := prepareWithTrash(t, repo)
	if info, err := os.Lstat(filepath.Join(wt.Path, "node_modules")); err != nil || info.Mode()&(os.ModeSymlink|os.ModeIrregular) == 0 {
		t.Fatalf("node_modules is not a shared link in the worktree: %v, %v", info, err)
	}
	// The agent dropped the configuration, so only the recorded list of links
	// still names this one.
	if err := os.Remove(filepath.Join(wt.Path, ".multica", "worktree.toml")); err != nil {
		t.Fatal(err)
	}
	deletions := 0
	swapDetachedWorktreeRemoval(t, func(dir string) error {
		deletions++
		if _, err := os.Lstat(filepath.Join(dir, "node_modules")); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("the shared link is still in the worktree when its deletion starts: %v", err)
		}
		return os.RemoveAll(dir)
	})

	finalizeOK(t, wt)

	if deletions != 1 {
		t.Errorf("%d deletions after unlock, want 1", deletions)
	}
	if body, err := os.ReadFile(dependency); err != nil || string(body) != "dependency\n" {
		t.Errorf("the repository's own dependency was changed: %q, %v", body, err)
	}
	assertEmptyTrash(t, trashDir)
}

// git refuses to delete a branch still checked out in a registered worktree,
// and dropBranch only logs that refusal, so a read-only run's branch would
// quietly survive if the registration were not gone before it.
func TestFinalizeDropsAnEmptyBranchOnceTheWorktreeIsDetached(t *testing.T) {
	t.Parallel()
	repo := newTestRepo(t)
	wt, trashDir := prepareWithTrash(t, repo)

	outcome := finalizeOK(t, wt)

	if outcome.Branch != "" {
		t.Errorf("Branch = %q, want empty for a run that changed nothing", outcome.Branch)
	}
	if got := gitRun(t, repo, "branch", "--list", wt.Branch); got != "" {
		t.Errorf("empty task branch %s still exists: %q", wt.Branch, got)
	}
	if n := registeredWorktreeCount(t, repo); n != 1 {
		t.Errorf("%d worktrees registered after Finalize, want only the main one", n)
	}
	assertEmptyTrash(t, trashDir)
}

// A rename the platform refuses, such as a directory with an open handle on
// Windows, falls back to removing the worktree in place under the lock.
func TestFinalizeRemovesTheWorktreeInPlaceWhenItCannotBeMoved(t *testing.T) {
	repo := newTestRepo(t)
	wt, trashDir := prepareWithTrash(t, repo)
	writeFile(t, filepath.Join(wt.Path, "agent.txt"), "agent work\n")

	original := renameDetachedWorktree
	renameDetachedWorktree = func(string, string) error { return errors.New("sharing violation") }
	t.Cleanup(func() { renameDetachedWorktree = original })
	swapDetachedWorktreeRemoval(t, func(dir string) error {
		t.Errorf("deleted %s after unlock, but nothing was moved aside", dir)
		return os.RemoveAll(dir)
	})

	outcome := finalizeOK(t, wt)

	if outcome.Branch != wt.Branch || outcome.PreservedPath != "" {
		t.Errorf("outcome = %+v, want branch %q and nothing preserved", outcome, wt.Branch)
	}
	if _, err := os.Lstat(wt.Path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("worktree path still exists after Finalize: %v", err)
	}
	if n := registeredWorktreeCount(t, repo); n != 1 {
		t.Errorf("%d worktrees registered after Finalize, want only the main one", n)
	}
	assertEmptyTrash(t, trashDir)
}

// Once the worktree is unregistered and its path is free, the delivery is
// complete. A directory that cannot be deleted afterwards is not a reason to
// report the delivered task as failed: it stays in the trash directory, which
// the daemon sweeps, and the log says where.
func TestFinalizeSucceedsWhenTheDetachedWorktreeCannotBeDeleted(t *testing.T) {
	repo := newTestRepo(t)
	wt, trashDir := prepareWithTrash(t, repo)
	writeFile(t, filepath.Join(wt.Path, "agent.txt"), "agent work\n")
	swapDetachedWorktreeRemoval(t, func(string) error { return errors.New("permission denied") })
	var logs bytes.Buffer

	outcome, err := wt.Finalize(slog.New(slog.NewTextHandler(&logs, nil)))

	if err != nil {
		t.Fatalf("Finalize: %v", err)
	}
	if outcome.Branch != wt.Branch || outcome.PreservedPath != "" {
		t.Errorf("outcome = %+v, want branch %q and nothing preserved", outcome, wt.Branch)
	}
	if _, err := os.Lstat(wt.Path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("worktree path still exists after Finalize: %v", err)
	}
	if n := registeredWorktreeCount(t, repo); n != 1 {
		t.Errorf("%d worktrees registered after Finalize, want only the main one", n)
	}
	leftover := filepath.Join(trashDir, "entry")
	if _, err := os.Lstat(filepath.Join(leftover, "agent.txt")); err != nil {
		t.Errorf("the leftover is not in the trash directory: %v", err)
	}
	var reported bool
	for _, line := range strings.Split(logs.String(), "\n") {
		if strings.Contains(line, "level=WARN") && strings.Contains(line, leftover) {
			reported = true
		}
	}
	if !reported {
		t.Errorf("no warning names the leftover directory %q:\n%s", leftover, logs.String())
	}
}

// prune skips a locked worktree. Its directory is moved back so the in-place
// removal sees the worktree where git has it registered.
func TestFinalizeRemovesTheWorktreeInPlaceWhenPruneKeepsItsRegistration(t *testing.T) {
	repo := newTestRepo(t)
	wt, trashDir := prepareWithTrash(t, repo)
	writeFile(t, filepath.Join(wt.Path, "agent.txt"), "agent work\n")
	gitRun(t, repo, "worktree", "lock", wt.Path)
	swapDetachedWorktreeRemoval(t, func(dir string) error {
		t.Errorf("deleted %s after unlock, but its registration was never pruned", dir)
		return os.RemoveAll(dir)
	})

	outcome := finalizeOK(t, wt)

	if outcome.Branch != wt.Branch || outcome.PreservedPath != "" {
		t.Errorf("outcome = %+v, want branch %q and nothing preserved", outcome, wt.Branch)
	}
	if _, err := os.Lstat(wt.Path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("worktree path still exists after Finalize: %v", err)
	}
	assertEmptyTrash(t, trashDir)
}
