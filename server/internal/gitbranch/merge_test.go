package gitbranch

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The merge is the one place Multica writes into the member's working copy, so
// these assert the repository state, not just the returned reason: a "failed"
// that left a half-merged tree would be worse than not merging at all.

func headSHA(t *testing.T, dir string) string {
	t.Helper()
	return strings.TrimSpace(testGit(t, dir, "rev-parse", "HEAD"))
}

func TestMergeFastForwardsCleanHistory(t *testing.T) {
	dir := newTestRepo(t)
	commitOn(t, dir, "agent/x/pricing", "pricing.txt", "pricing\n")
	before := headSHA(t, dir)

	result := Merge(context.Background(), dir, "agent/x/pricing")

	if !result.OK || result.Reason != ReasonMerged {
		t.Fatalf("result = %+v, want a merge", result)
	}
	after := headSHA(t, dir)
	if after == before {
		t.Fatal("HEAD did not move; nothing was merged")
	}
	if result.Commit != after {
		t.Fatalf("reported commit %q, want HEAD %q", result.Commit, after)
	}
	// Fast-forward: the branch tip IS the new HEAD, no merge commit.
	if _, err := gitQuery(context.Background(), dir, "rev-parse", "--verify", "--quiet", "HEAD^2"); err == nil {
		t.Fatal("expected a fast-forward, got a merge commit")
	}
}

func TestMergeCreatesOneCommitWhenHistoryDiverged(t *testing.T) {
	dir := newTestRepo(t)
	commitOn(t, dir, "agent/x/pricing", "pricing.txt", "pricing\n")
	// The member committed on main after the branch was delivered.
	if err := os.WriteFile(filepath.Join(dir, "notes.md"), []byte("notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testGit(t, dir, "add", ".")
	testGit(t, dir, "commit", "-q", "-m", "member work")

	result := Merge(context.Background(), dir, "agent/x/pricing")

	if !result.OK {
		t.Fatalf("result = %+v, want a merge", result)
	}
	if _, err := gitQuery(context.Background(), dir, "rev-parse", "--verify", "--quiet", "HEAD^2"); err != nil {
		t.Fatal("expected a merge commit for diverged history")
	}
	if _, err := os.Stat(filepath.Join(dir, "notes.md")); err != nil {
		t.Fatalf("member's file disappeared: %v", err)
	}
}

// Uncommitted work is not a reason to refuse: git carries it across the merge
// and puts it back, so the member never has to file away unfinished edits to
// merge someone else's finished work.
func TestMergeCarriesUncommittedEditsAcross(t *testing.T) {
	dir := newTestRepo(t)
	commitOn(t, dir, "agent/x/pricing", "pricing.txt", "pricing\n")
	before := headSHA(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("base\nlocal edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := Merge(context.Background(), dir, "agent/x/pricing")

	if !result.OK || result.Reason != ReasonMerged {
		t.Fatalf("result = %+v, want a merge that kept the edits", result)
	}
	if got := headSHA(t, dir); got == before {
		t.Fatal("HEAD did not move; nothing was merged")
	}
	content, err := os.ReadFile(filepath.Join(dir, "README.md"))
	if err != nil || !strings.Contains(string(content), "local edit") {
		t.Fatalf("the member's uncommitted edit was lost: %q (%v)", content, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "pricing.txt")); err != nil {
		t.Fatalf("the branch's work did not arrive: %v", err)
	}
}

// A merge can succeed and still leave the member's own edits conflicted, because
// git replays them on top of the result. The branch is in, so this is not a
// failure — but it cannot be reported as a clean success either.
func TestMergeReportsEditsItCouldNotReapply(t *testing.T) {
	dir := newTestRepo(t)
	commitOn(t, dir, "agent/x/shared", "README.md", "agent version\n")
	if err := os.WriteFile(filepath.Join(dir, "README.md"), []byte("base\nlocal edit\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := Merge(context.Background(), dir, "agent/x/shared")

	if !result.OK || result.Reason != ReasonMergedStashConflict {
		t.Fatalf("result = %+v, want merged_stash_conflict", result)
	}
	if !strings.Contains(result.Message, "README.md") {
		t.Fatalf("message = %q, want it to name the conflicted path", result.Message)
	}
	// The merge itself landed; the stash keeps the member's side of the conflict.
	if _, err := gitQuery(context.Background(), dir, "rev-parse", "--verify", "--quiet", "HEAD^2"); err == nil {
		t.Fatal("expected a fast-forward, got a merge commit")
	}
	if stash := testGit(t, dir, "stash", "list"); !strings.Contains(stash, "autostash") {
		t.Fatalf("stash list = %q, want the member's edits kept", stash)
	}
}

// Untracked files are the one thing autostash cannot carry: git refuses before it
// starts, and the folder is untouched — the report has to say which files.
func TestMergeRefusesUntrackedFilesTheBranchWouldWrite(t *testing.T) {
	dir := newTestRepo(t)
	commitOn(t, dir, "agent/x/pricing", "pricing.txt", "pricing\n")
	before := headSHA(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "pricing.txt"), []byte("my own draft\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := Merge(context.Background(), dir, "agent/x/pricing")

	if result.OK || result.Reason != ReasonUntrackedConflict {
		t.Fatalf("result = %+v, want untracked_conflict", result)
	}
	if !strings.Contains(result.Message, "pricing.txt") {
		t.Fatalf("message = %q, want it to name the file in the way", result.Message)
	}
	if got := headSHA(t, dir); got != before {
		t.Fatalf("HEAD moved from %s to %s despite the refusal", before, got)
	}
	content, err := os.ReadFile(filepath.Join(dir, "pricing.txt"))
	if err != nil || string(content) != "my own draft\n" {
		t.Fatalf("the member's file was touched: %q (%v)", content, err)
	}
}

// A conflict must leave the repository exactly where it started: no merge
// commit, no MERGE_HEAD, clean status.
func TestMergeRollsBackAConflict(t *testing.T) {
	dir := newTestRepo(t)
	if err := os.WriteFile(filepath.Join(dir, "shared.txt"), []byte("original\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testGit(t, dir, "add", ".")
	testGit(t, dir, "commit", "-q", "-m", "shared file")

	commitOn(t, dir, "agent/x/shared", "shared.txt", "agent version\n")
	if err := os.WriteFile(filepath.Join(dir, "shared.txt"), []byte("member version\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testGit(t, dir, "add", ".")
	testGit(t, dir, "commit", "-q", "-m", "member edits the same file")
	before := headSHA(t, dir)

	result := Merge(context.Background(), dir, "agent/x/shared")

	if result.OK || result.Reason != ReasonConflict {
		t.Fatalf("result = %+v, want a conflict failure", result)
	}
	if got := headSHA(t, dir); got != before {
		t.Fatalf("HEAD moved from %s to %s; the conflict was not rolled back", before, got)
	}
	if status := testGit(t, dir, "status", "--porcelain"); strings.TrimSpace(status) != "" {
		t.Fatalf("working copy is not clean after rollback: %q", status)
	}
	if _, err := os.Stat(filepath.Join(dir, ".git", "MERGE_HEAD")); err == nil {
		t.Fatal("MERGE_HEAD is still present; the merge is still in progress")
	}
	if content, err := os.ReadFile(filepath.Join(dir, "shared.txt")); err != nil || string(content) != "member version\n" {
		t.Fatalf("the member's file was not restored: %q (%v)", content, err)
	}
	if stash := testGit(t, dir, "stash", "list"); strings.TrimSpace(stash) != "" {
		t.Fatalf("stash list = %q, want nothing left behind", stash)
	}
}

func TestMergeReportsWorkThatIsAlreadyIn(t *testing.T) {
	dir := newTestRepo(t)
	commitOn(t, dir, "agent/x/shipped", "shipped.txt", "shipped\n")
	testGit(t, dir, "merge", "-q", "--ff-only", "agent/x/shipped")
	// The member merged it and then committed something else, so the branch is
	// an ancestor rather than the tip.
	if err := os.WriteFile(filepath.Join(dir, "later.md"), []byte("later\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testGit(t, dir, "add", ".")
	testGit(t, dir, "commit", "-q", "-m", "later work")
	before := headSHA(t, dir)

	result := Merge(context.Background(), dir, "agent/x/shipped")

	if !result.OK || result.Reason != ReasonAlreadyMerged {
		t.Fatalf("result = %+v, want already_merged", result)
	}
	if got := headSHA(t, dir); got != before {
		t.Fatalf("HEAD moved from %s to %s for work that was already in", before, got)
	}
}

// Git's own lock file is what says another process is working in the folder —
// the daemon committing a task, or the member's own git.
func TestMergeRefusesWhileGitIsBusy(t *testing.T) {
	dir := newTestRepo(t)
	commitOn(t, dir, "agent/x/pricing", "pricing.txt", "pricing\n")
	lock, err := lockPath(dir)
	if err != nil {
		t.Fatalf("resolve lock path: %v", err)
	}
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Remove(lock) })

	result := Merge(context.Background(), dir, "agent/x/pricing")

	if result.OK || result.Reason != ReasonBusy {
		t.Fatalf("result = %+v, want busy", result)
	}
}

func TestMergeRefusesWithoutABranchOrACurrentBranch(t *testing.T) {
	t.Run("missing branch", func(t *testing.T) {
		dir := newTestRepo(t)
		result := Merge(context.Background(), dir, "agent/x/never-existed")
		if result.OK || result.Reason != ReasonBranchMissing {
			t.Fatalf("result = %+v, want branch_missing", result)
		}
	})

	t.Run("detached HEAD", func(t *testing.T) {
		dir := newTestRepo(t)
		commitOn(t, dir, "agent/x/pricing", "pricing.txt", "pricing\n")
		testGit(t, dir, "checkout", "-q", "--detach", "HEAD")
		result := Merge(context.Background(), dir, "agent/x/pricing")
		if result.OK || result.Reason != ReasonDetachedHead {
			t.Fatalf("result = %+v, want detached_head", result)
		}
	})

	t.Run("missing folder", func(t *testing.T) {
		result := Merge(context.Background(), filepath.Join(t.TempDir(), "nope"), "agent/x/pricing")
		if result.OK || result.Reason != ReasonPathMissing {
			t.Fatalf("result = %+v, want path_unavailable", result)
		}
	})
}

// The common case behind a refused merge is the run's own leftovers: the folder
// already holds, untracked, exactly the files the branch brings. Removing a byte
// for byte identical copy loses nothing — the content becomes tracked — and the
// merge lands instead of dead-ending.
func TestMergeClearsUntrackedCopiesItBringsIn(t *testing.T) {
	dir := newTestRepo(t)
	commitOn(t, dir, "agent/x/assets", "assets/icon.txt", "icon\n")
	// Same content, untracked, exactly where the branch puts it.
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "assets", "icon.txt"), []byte("icon\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := Merge(context.Background(), dir, "agent/x/assets")

	if !result.OK || result.Reason != ReasonMergedCleanedUntracked {
		t.Fatalf("result = %+v, want a merge that cleared the identical copy", result)
	}
	if !strings.Contains(result.Message, "assets/icon.txt") {
		t.Fatalf("message = %q, want the cleared path", result.Message)
	}
	if status := testGit(t, dir, "status", "--porcelain"); strings.TrimSpace(status) != "" {
		t.Fatalf("working copy is not clean after the merge: %q", status)
	}
	if content, err := os.ReadFile(filepath.Join(dir, "assets", "icon.txt")); err != nil || string(content) != "icon\n" {
		t.Fatalf("the file's content changed: %q (%v)", content, err)
	}
	if tracked := testGit(t, dir, "ls-files", "--error-unmatch", "assets/icon.txt"); strings.TrimSpace(tracked) == "" {
		t.Fatal("the file is not tracked after the merge")
	}
}

// A different file in the way is the member's, not a leftover: it stays, and the
// report names it instead of merging over it.
func TestMergeKeepsUntrackedFilesThatDiffer(t *testing.T) {
	dir := newTestRepo(t)
	commitOn(t, dir, "agent/x/pricing", "pricing.txt", "pricing\n")
	before := headSHA(t, dir)
	if err := os.WriteFile(filepath.Join(dir, "pricing.txt"), []byte("my own draft\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	result := Merge(context.Background(), dir, "agent/x/pricing")

	if result.OK || result.Reason != ReasonUntrackedConflict {
		t.Fatalf("result = %+v, want untracked_conflict", result)
	}
	if !strings.Contains(result.Message, "pricing.txt") {
		t.Fatalf("message = %q, want the path in the way", result.Message)
	}
	if got := headSHA(t, dir); got != before {
		t.Fatalf("HEAD moved from %s to %s despite the refusal", before, got)
	}
	content, err := os.ReadFile(filepath.Join(dir, "pricing.txt"))
	if err != nil || string(content) != "my own draft\n" {
		t.Fatalf("the member's draft was touched: %q (%v)", content, err)
	}
}

// One file the member owns is enough to stop the whole merge: cleaning the
// identical copies first and refusing after would leave the folder quietly
// missing files the merge never replaced.
func TestMergeDoesNotClearCopiesWhenSomethingElseBlocks(t *testing.T) {
	dir := newTestRepo(t)
	testGit(t, dir, "checkout", "-q", "-b", "agent/x/mixed")
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "assets", "icon.txt"), []byte("icon\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.md"), []byte("agent notes\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	testGit(t, dir, "add", "-A")
	testGit(t, dir, "commit", "-q", "-m", "work")
	testGit(t, dir, "checkout", "-q", "main")
	// The folder holds an identical leftover AND a draft of its own.
	if err := os.MkdirAll(filepath.Join(dir, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "assets", "icon.txt"), []byte("icon\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "notes.md"), []byte("my own draft\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	before := headSHA(t, dir)

	result := Merge(context.Background(), dir, "agent/x/mixed")

	if result.OK || result.Reason != ReasonUntrackedConflict {
		t.Fatalf("result = %+v, want untracked_conflict", result)
	}
	if strings.Contains(result.Message, "assets/icon.txt") {
		t.Fatalf("message = %q, want only the file that differs", result.Message)
	}
	if !strings.Contains(result.Message, "notes.md") {
		t.Fatalf("message = %q, want the member's own file named", result.Message)
	}
	if got := headSHA(t, dir); got != before {
		t.Fatalf("HEAD moved from %s to %s", before, got)
	}
	// Nothing was removed: the refusal must not leave a half-cleaned folder.
	if content, err := os.ReadFile(filepath.Join(dir, "assets", "icon.txt")); err != nil || string(content) != "icon\n" {
		t.Fatalf("the identical copy was removed despite the refusal: %q (%v)", content, err)
	}
	if draft, err := os.ReadFile(filepath.Join(dir, "notes.md")); err != nil || string(draft) != "my own draft\n" {
		t.Fatalf("the member's draft was touched: %q (%v)", draft, err)
	}
}

// A folder can hold dozens of files in the way. The refusal names a few and says
// how many are behind them, while Paths carries the whole list for a caller that
// wants to show a count instead of a wall of text.
func TestMergeUntrackedConflictCapsTheNamedFiles(t *testing.T) {
	dir := newTestRepo(t)
	testGit(t, dir, "checkout", "-q", "-b", "agent/x/many")
	const total = 9
	for i := 0; i < total; i++ {
		path := filepath.Join("assets", fmt.Sprintf("file-%02d.txt", i))
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, path)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, path), []byte("branch\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	testGit(t, dir, "add", "-A")
	testGit(t, dir, "commit", "-q", "-m", "work")
	testGit(t, dir, "checkout", "-q", "main")
	for i := 0; i < total; i++ {
		path := filepath.Join("assets", fmt.Sprintf("file-%02d.txt", i))
		if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, path)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, path), []byte("mine\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	result := Merge(context.Background(), dir, "agent/x/many")

	if result.OK || result.Reason != ReasonUntrackedConflict {
		t.Fatalf("result = %+v, want untracked_conflict", result)
	}
	if len(result.Paths) != total {
		t.Fatalf("paths = %v, want all %d files", result.Paths, total)
	}
	if got := strings.Count(result.Message, ".txt"); got != 5 {
		t.Fatalf("message = %q, want 5 named files", result.Message)
	}
	if !strings.Contains(result.Message, fmt.Sprintf("(+%d)", total-5)) {
		t.Fatalf("message = %q, want the number left out", result.Message)
	}
}
