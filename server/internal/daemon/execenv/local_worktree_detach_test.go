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

// Deleting a worktree takes as long as whatever the agent left in it — an
// installed node_modules is tens of seconds — and sibling tasks on the same
// repository queue on the git lock behind it until they time out (#11829).
// Only unregistering it needs the lock, so the deletion itself must run after
// the lock is released.
func TestFinalizeDeletesTheWorktreeAfterReleasingTheRepositoryLock(t *testing.T) {
	repo := newTestRepo(t)
	wt := prepareForTest(t, repo)
	writeFile(t, filepath.Join(wt.Path, "agent.txt"), "agent work\n")
	writeFile(t, filepath.Join(wt.Path, "node_modules", "dep", "index.js"), "dependency\n")

	lockPath, err := gitRootLockPath(repo)
	if err != nil {
		t.Fatalf("gitRootLockPath: %v", err)
	}
	var deleted []string
	swapDetachedWorktreeRemoval(t, func(dir string) error {
		// A second open file description is excluded exactly like a sibling
		// task's process, so this is what that sibling would see right now.
		f, err := openLockFile(lockPath)
		if err != nil {
			t.Fatalf("open lock file: %v", err)
		}
		ok, lockErr := lockFileExclusiveNonBlocking(f)
		if ok {
			unlockFile(f)
		}
		f.Close()
		if lockErr != nil || !ok {
			t.Errorf("the repository lock is still held while the worktree is deleted (ok=%v, err=%v)", ok, lockErr)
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

func detachedWorktreeLeftovers(t *testing.T, wt *LocalWorktree) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(filepath.Dir(wt.Path), "."+localWorktreeDirName+"-removing-*"))
	if err != nil {
		t.Fatalf("glob detached worktrees: %v", err)
	}
	return matches
}

// git refuses to delete a branch still checked out in a registered worktree,
// and dropBranch only logs that refusal, so a read-only run's branch would
// quietly survive if the registration were not gone before it.
func TestFinalizeDropsAnEmptyBranchOnceTheWorktreeIsDetached(t *testing.T) {
	t.Parallel()
	repo := newTestRepo(t)
	wt := prepareForTest(t, repo)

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
	if left := detachedWorktreeLeftovers(t, wt); len(left) != 0 {
		t.Errorf("detached worktree left in the env root: %v", left)
	}
}

// A rename the platform refuses, such as a directory with an open handle on
// Windows, falls back to removing the worktree in place under the lock.
func TestFinalizeRemovesTheWorktreeInPlaceWhenItCannotBeMoved(t *testing.T) {
	repo := newTestRepo(t)
	wt := prepareForTest(t, repo)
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
	if left := detachedWorktreeLeftovers(t, wt); len(left) != 0 {
		t.Errorf("empty trash directory left in the env root: %v", left)
	}
}

// Once the worktree is unregistered and its path is free, the delivery is
// complete. A directory that cannot be deleted afterwards is not a reason to
// report the delivered task as failed, but nothing reclaims it on its own, so
// the daemon log must say, as an error, where it was left.
func TestFinalizeSucceedsWhenTheDetachedWorktreeCannotBeDeleted(t *testing.T) {
	repo := newTestRepo(t)
	wt := prepareForTest(t, repo)
	writeFile(t, filepath.Join(wt.Path, "agent.txt"), "agent work\n")
	var leftover string
	swapDetachedWorktreeRemoval(t, func(dir string) error {
		leftover = dir
		return errors.New("permission denied")
	})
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
	var reported bool
	for _, line := range strings.Split(logs.String(), "\n") {
		if strings.Contains(line, "level=ERROR") && leftover != "" && strings.Contains(line, leftover) {
			reported = true
		}
	}
	if !reported {
		t.Errorf("no error log names the leftover directory %q:\n%s", leftover, logs.String())
	}
}

// prune skips a locked worktree. Its directory is moved back so the in-place
// removal sees the worktree where git has it registered.
func TestFinalizeRemovesTheWorktreeInPlaceWhenPruneKeepsItsRegistration(t *testing.T) {
	repo := newTestRepo(t)
	wt := prepareForTest(t, repo)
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
	if left := detachedWorktreeLeftovers(t, wt); len(left) != 0 {
		t.Errorf("detached worktree left in the env root: %v", left)
	}
}
