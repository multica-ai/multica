package execenv

import (
	"os"
	"path/filepath"
	"testing"
)

func reserveRefused(string) (func(), bool) { return nil, false }

func reserveGranted(string) (func(), bool) { return func() {}, true }

// An environment still runs from the worktree when the run ends (#11153). The
// delivery is the usual one, the files stay as they are, and the branch is
// free. Removing the worktree later loses nothing written to it meanwhile.
func TestFinalizeRetainsAWorktreeAnEnvironmentRunsFrom(t *testing.T) {
	t.Parallel()
	repo := newTestRepo(t)
	wt := prepareForTest(t, repo)
	wt.ReserveRemoval = reserveRefused
	writeFile(t, filepath.Join(wt.Path, "agent.txt"), "agent work\n")
	gitRun(t, wt.Path, "add", "agent.txt")
	gitRun(t, wt.Path, "commit", "-m", "agent work")
	writeFile(t, filepath.Join(wt.Path, "scratch.txt"), "left over\n")

	outcome := finalizeOK(t, wt)
	if outcome.Branch != wt.Branch || outcome.LeftoverRef == "" || outcome.PreservedPath != "" {
		t.Fatalf("outcome = %+v, want an ordinary delivery with leftovers", outcome)
	}
	if got := readFile(t, filepath.Join(wt.Path, "agent.txt")) + readFile(t, filepath.Join(wt.Path, "scratch.txt")); got != "agent work\nleft over\n" {
		t.Fatalf("files in the retained worktree = %q", got)
	}
	gitRun(t, repo, "checkout", wt.Branch) // refused while another worktree holds the branch

	if err := ReleaseRetainedWorktree(wt.Path, reserveRefused, nil, worktreeTestLogger()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(wt.Path); err != nil {
		t.Fatalf("a worktree still in use was removed: %v", err)
	}

	writeFile(t, filepath.Join(wt.Path, "agent.txt"), "edited later\n")
	if err := ReleaseRetainedWorktree(wt.Path, reserveGranted, nil, worktreeTestLogger()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(wt.Path); !os.IsNotExist(err) {
		t.Fatalf("worktree still on disk: %v", err)
	}
	if n := registeredWorktreeCount(t, repo); n != 1 {
		t.Fatalf("%d worktrees registered, want only the main one", n)
	}
	if got := gitRun(t, repo, "show", wt.Branch+":agent.txt"); got != "agent work" {
		t.Fatalf("agent.txt on the delivered branch = %q", got)
	}
	var late []string
	for _, ref := range leftoverRefs(t, repo, wt.Branch) {
		if ref != outcome.LeftoverRef {
			late = append(late, ref)
		}
	}
	if len(late) != 1 || gitRun(t, repo, "show", late[0]+":agent.txt") != "edited later" {
		t.Fatalf("refs saved at removal = %v, want one with the later edit", late)
	}
}

// A run that only starts a preview delivers nothing, and its worktree keeps the
// path the next run would have resumed at. The empty branch is what that run
// continues instead, and goes with the worktree when there was no such run.
func TestRetainedWorktreeKeepsAnEmptyBranchForTheNextRun(t *testing.T) {
	t.Parallel()
	for _, continued := range []bool{false, true} {
		repo := newTestRepo(t)
		wt := prepareTurn(t, repo, "MUL-9813", "11112222-3333-4444-5555-666677778888")
		wt.ReserveRemoval = reserveRefused
		if outcome := finalizeOK(t, wt); outcome.Branch != "" {
			t.Fatalf("a run without changes delivered %q", outcome.Branch)
		}
		if continued {
			next := prepareTurn(t, repo, "MUL-9813", "99998888-7777-6666-5555-444433332222")
			if !next.Continued || next.Branch != wt.Branch {
				t.Fatalf("next run is on %q (continued=%v), want it to continue %q", next.Branch, next.Continued, wt.Branch)
			}
		}
		if err := ReleaseRetainedWorktree(wt.Path, reserveGranted, nil, worktreeTestLogger()); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(wt.Path); !os.IsNotExist(err) {
			t.Fatalf("worktree still on disk: %v", err)
		}
		if refs := leftoverRefs(t, repo, wt.Branch); len(refs) != 0 {
			t.Fatalf("saved %v although nothing changed", refs)
		}
		if _, err := gitTry(t, repo, "rev-parse", "--verify", "refs/heads/"+wt.Branch); (err == nil) != continued {
			t.Fatalf("branch still exists = %v after a next run = %v", err == nil, continued)
		}
	}
}

// Once the worktree has moved to the trash, its path belongs to the
// conversation's next run. A reservation held through the deletion, or while
// waiting for the repository, would refuse that run's environments.
func TestReleaseRetainedWorktreeReservesThePathOnlyWhileRemovingIt(t *testing.T) {
	repo := newTestRepo(t)
	wt, _ := prepareWithTrash(t, repo)
	wt.ReserveRemoval = reserveRefused
	writeFile(t, filepath.Join(wt.Path, "agent.txt"), "agent work\n")
	finalizeOK(t, wt)

	reserved, deleted := false, false
	reserve := func(string) (func(), bool) {
		if !repositoryLocked(t, repo) {
			t.Error("the path is reserved before the repository lock is held")
		}
		reserved = true
		return func() { reserved = false }, true
	}
	swapDetachedWorktreeRemoval(t, func(dir string) error {
		if reserved {
			t.Error("the path is still reserved while the moved worktree is deleted")
		}
		deleted = true
		return os.RemoveAll(dir)
	})
	if err := ReleaseRetainedWorktree(wt.Path, reserve, wt.TrashPath, worktreeTestLogger()); err != nil {
		t.Fatal(err)
	}
	if !deleted {
		t.Fatal("the worktree was not deleted through the trash directory")
	}
}

// A running task's worktree, or one kept because its delivery failed, may hold
// the only copy of work.
func TestReleaseRetainedWorktreeLeavesOtherWorktreesAlone(t *testing.T) {
	t.Parallel()
	wt := prepareForTest(t, newTestRepo(t))
	writeFile(t, filepath.Join(wt.Path, "agent.txt"), "in progress\n")
	if err := ReleaseRetainedWorktree(wt.Path, reserveGranted, nil, worktreeTestLogger()); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(wt.Path, "agent.txt")); got != "in progress\n" {
		t.Fatalf("agent.txt = %q", got)
	}
}
