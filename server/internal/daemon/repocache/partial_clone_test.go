package repocache

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// createFilterableTestRepo builds a source repository that can actually serve
// partial clones, and returns the URL to clone it from.
//
// Two details matter. First, `git clone --filter` is silently ignored for a
// plain filesystem path — git takes the local hardlink shortcut instead of
// speaking the pack protocol — so the URL has to be file://. Second, the
// server side must opt into filtering via uploadpack.allowFilter, exactly as
// GitHub and GitLab do.
//
// The commits carry real file contents, because a blobless clone only differs
// from a full one in whether those blobs were transferred.
func createFilterableTestRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@test.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@test.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Skipf("git setup failed: %s: %v", out, err)
		}
	}
	run("init", dir)
	run("-C", dir, "config", "uploadpack.allowFilter", "true")
	for _, name := range partialCloneTestFiles {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("contents of "+name+"\n"), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		run("-C", dir, "add", name)
		run("-C", dir, "commit", "-m", "add "+name)
	}
	return "file://" + dir
}

var partialCloneTestFiles = []string{"a.txt", "b.txt"}

// seedBloblessCache creates the workspace's bare cache for sourceRepo as a
// blobless partial clone, using the same two steps Cache.Sync performs for a
// cold miss. Returns the bare repo path.
func seedBloblessCache(t *testing.T, cache *Cache, workspaceID, sourceRepo string) string {
	t.Helper()
	barePath := filepath.Join(cache.root, workspaceID, bareDirName(sourceRepo))
	if err := os.MkdirAll(filepath.Dir(barePath), 0o755); err != nil {
		t.Fatalf("create workspace cache dir: %v", err)
	}
	if out, err := runGitCombinedOutput("clone", "--bare", "--filter=blob:none", sourceRepo, barePath); err != nil {
		t.Fatalf("seed blobless cache: %s: %v", out, err)
	}
	if err := ensureRemoteTrackingLayout(barePath); err != nil {
		t.Fatalf("ensure refspec: %v", err)
	}
	if !isPartialClone(barePath) {
		t.Fatal("seeded cache is not a partial clone; the filter was ignored")
	}
	return barePath
}

// assertCheckoutIsComplete fails if the working tree is missing any tracked
// file. `git status --porcelain` reports missing blobs as deletions, which is
// how a silently-broken partial checkout shows up.
func assertCheckoutIsComplete(t *testing.T, checkoutPath string) {
	t.Helper()
	out, err := runGitOutput("-C", checkoutPath, "status", "--porcelain")
	if err != nil {
		t.Fatalf("git status: %v", err)
	}
	if status := strings.TrimSpace(string(out)); status != "" {
		t.Fatalf("checkout is not clean, tracked files are missing:\n%s", status)
	}
	for _, name := range partialCloneTestFiles {
		data, err := os.ReadFile(filepath.Join(checkoutPath, name))
		if err != nil {
			t.Fatalf("read %s from checkout: %v", name, err)
		}
		if got, want := string(data), "contents of "+name+"\n"; got != want {
			t.Fatalf("%s = %q, want %q", name, got, want)
		}
	}
}

// The isolated-checkout path (Linux and Windows Codex) clones the cache with
// `git clone --local`. That command neither inherits a promisor remote's
// configuration nor refuses to run against an incomplete object store: it
// exits 0 and leaves every tracked file missing from the working tree. Without
// the promisor config restored on the new checkout, an agent starts work in
// what looks like a repository where someone deleted all the files.
func TestCreateIsolatedCheckoutFromPartialCacheHasFileContents(t *testing.T) {
	t.Parallel()
	sourceRepo := createFilterableTestRepo(t)
	cache := New(t.TempDir(), testLogger())
	seedBloblessCache(t, cache, "ws-1", sourceRepo)

	result, err := cache.CreateWorktree(WorktreeParams{
		WorkspaceID:         "ws-1",
		RepoURL:             sourceRepo,
		WorkDir:             t.TempDir(),
		AgentName:           "Linux Codex",
		TaskID:              "a1b2c3d4-e5f6-7890-abcd-ef1234567890",
		IsolatedGitMetadata: true,
	})
	if err != nil {
		t.Fatalf("CreateWorktree failed: %v", err)
	}
	assertCheckoutIsComplete(t, result.Path)

	// The checkout must keep resolving blobs on its own once the cache is out
	// of the picture, so origin stays the real remote and carries the
	// promisor marker.
	origin, err := runGitOutput("-C", result.Path, "remote", "get-url", "origin")
	if err != nil {
		t.Fatalf("get origin URL: %v", err)
	}
	if got := strings.TrimSpace(string(origin)); got != sourceRepo {
		t.Fatalf("origin URL = %q, want %q", got, sourceRepo)
	}
	if !isPartialClone(result.Path) {
		t.Fatal("isolated checkout of a partial cache must be marked as a partial clone")
	}
}

// A workdir created while the cache was still complete, then reused after the
// cache became partial, must be repaired on reuse rather than left
// half-populated.
func TestReusedIsolatedCheckoutRepairsPromisorConfig(t *testing.T) {
	t.Parallel()
	sourceRepo := createFilterableTestRepo(t)
	cache := New(t.TempDir(), testLogger())
	seedBloblessCache(t, cache, "ws-1", sourceRepo)

	params := WorktreeParams{
		WorkspaceID:         "ws-1",
		RepoURL:             sourceRepo,
		WorkDir:             t.TempDir(),
		AgentName:           "Linux Codex",
		TaskID:              "a1b2c3d4-e5f6-7890-abcd-ef1234567890",
		IsolatedGitMetadata: true,
	}
	first, err := cache.CreateWorktree(params)
	if err != nil {
		t.Fatalf("first CreateWorktree failed: %v", err)
	}
	if err := runGit("-C", first.Path, "config", "--unset", "remote.origin.promisor"); err != nil {
		t.Fatalf("unset promisor: %v", err)
	}

	second, err := cache.CreateWorktree(params)
	if err != nil {
		t.Fatalf("second CreateWorktree failed: %v", err)
	}
	if !isPartialClone(second.Path) {
		t.Fatal("reused isolated checkout must have its promisor config restored")
	}
	assertCheckoutIsComplete(t, second.Path)
}

// The linked-worktree path used by every other runtime shares the cache's own
// object store and config, so it lazily fetches without any extra wiring. This
// pins that difference so the promisor handling is not "fixed" by pushing it
// into the shared cache later.
func TestCreateWorktreeFromPartialCacheHasFileContents(t *testing.T) {
	t.Parallel()
	sourceRepo := createFilterableTestRepo(t)
	cache := New(t.TempDir(), testLogger())
	seedBloblessCache(t, cache, "ws-1", sourceRepo)

	result, err := cache.CreateWorktree(WorktreeParams{
		WorkspaceID: "ws-1",
		RepoURL:     sourceRepo,
		WorkDir:     t.TempDir(),
		AgentName:   "tester",
		TaskID:      "a1b2c3d4-e5f6-7890-abcd-ef1234567890",
	})
	if err != nil {
		t.Fatalf("CreateWorktree failed: %v", err)
	}
	assertCheckoutIsComplete(t, result.Path)
}

func TestIsPartialClone(t *testing.T) {
	t.Parallel()
	sourceRepo := createFilterableTestRepo(t)
	cache := New(t.TempDir(), testLogger())

	if err := cache.Sync("ws-1", []RepoInfo{{URL: sourceRepo}}); err != nil {
		t.Fatalf("sync failed: %v", err)
	}
	if isPartialClone(cache.Lookup("ws-1", sourceRepo)) {
		t.Fatal("an ordinary full cache must not be reported as a partial clone")
	}

	blobless := seedBloblessCache(t, New(t.TempDir(), testLogger()), "ws-2", sourceRepo)
	if !isPartialClone(blobless) {
		t.Fatal("a blobless cache must be reported as a partial clone")
	}
	if isPartialClone(filepath.Join(t.TempDir(), "does-not-exist")) {
		t.Fatal("a missing repository must not be reported as a partial clone")
	}
}

func TestSyncWithPartialCloneEnabled(t *testing.T) {
	t.Parallel()
	sourceRepo := createFilterableTestRepo(t)
	cache := New(t.TempDir(), testLogger())
	cache.SetPartialClone(true)

	if err := cache.Sync("ws-1", []RepoInfo{{URL: sourceRepo}}); err != nil {
		t.Fatalf("sync with partial clone enabled failed: %v", err)
	}
	barePath := cache.Lookup("ws-1", sourceRepo)
	if barePath == "" {
		t.Fatal("expected bare repo cache to exist")
	}
	if !isPartialClone(barePath) {
		t.Fatal("expected bare cache cloned from filterable remote to be a partial clone")
	}

	// Both linked worktrees and isolated checkouts must resolve all file contents.
	wt, err := cache.CreateWorktree(WorktreeParams{
		WorkspaceID: "ws-1",
		RepoURL:     sourceRepo,
		WorkDir:     t.TempDir(),
		AgentName:   "tester",
		TaskID:      "11111111-1111-1111-1111-111111111111",
	})
	if err != nil {
		t.Fatalf("linked CreateWorktree failed: %v", err)
	}
	assertCheckoutIsComplete(t, wt.Path)

	isolated, err := cache.CreateWorktree(WorktreeParams{
		WorkspaceID:         "ws-1",
		RepoURL:             sourceRepo,
		WorkDir:             t.TempDir(),
		AgentName:           "tester",
		TaskID:              "22222222-2222-2222-2222-222222222222",
		IsolatedGitMetadata: true,
	})
	if err != nil {
		t.Fatalf("isolated CreateWorktree failed: %v", err)
	}
	assertCheckoutIsComplete(t, isolated.Path)
}

func TestSyncPartialCloneFallsBackWhenRemoteDisallowsFilter(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@test.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@test.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %s: %v", args, out, err)
		}
	}
	run("init", dir)
	run("-C", dir, "config", "uploadpack.allowFilter", "false")
	for _, name := range partialCloneTestFiles {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("contents of "+name+"\n"), 0o644); err != nil {
			t.Fatalf("write %s: %v", name, err)
		}
		run("-C", dir, "add", name)
		run("-C", dir, "-c", "commit.gpgsign=false", "commit", "-m", "add "+name)
	}
	sourceRepo := "file://" + dir

	cache := New(t.TempDir(), testLogger())
	cache.SetPartialClone(true)
	if err := cache.Sync("ws-1", []RepoInfo{{URL: sourceRepo}}); err != nil {
		t.Fatalf("sync against non-filterable remote should succeed via fallback: %v", err)
	}
	barePath := cache.Lookup("ws-1", sourceRepo)
	if barePath == "" {
		t.Fatal("expected bare repo cache to exist after fallback")
	}
	if isPartialClone(barePath) {
		t.Fatal("cache cloned from non-filterable remote must not remain marked as a partial clone")
	}

	wt, err := cache.CreateWorktree(WorktreeParams{
		WorkspaceID: "ws-1",
		RepoURL:     sourceRepo,
		WorkDir:     t.TempDir(),
		AgentName:   "tester",
		TaskID:      "33333333-3333-3333-3333-333333333333",
	})
	if err != nil {
		t.Fatalf("CreateWorktree after fallback failed: %v", err)
	}
	assertCheckoutIsComplete(t, wt.Path)
}

func TestRunGitFetchPrunesDeletedRemoteBranches(t *testing.T) {
	t.Parallel()
	srcDir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@test.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@test.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %s: %v", args, out, err)
		}
	}
	run("init", "-b", "main", srcDir)
	if err := os.WriteFile(filepath.Join(srcDir, "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("-C", srcDir, "add", "a.txt")
	run("-C", srcDir, "-c", "commit.gpgsign=false", "commit", "-m", "initial")
	run("-C", srcDir, "branch", "feat/ephemeral")

	cache := New(t.TempDir(), testLogger())
	if err := cache.Sync("ws-1", []RepoInfo{{URL: srcDir}}); err != nil {
		t.Fatalf("initial sync failed: %v", err)
	}
	barePath := cache.Lookup("ws-1", srcDir)
	if err := runGit("-C", barePath, "rev-parse", "--verify", "refs/remotes/origin/feat/ephemeral"); err != nil {
		t.Fatalf("expected remote tracking ref before delete: %v", err)
	}

	run("-C", srcDir, "branch", "-D", "feat/ephemeral")
	if err := cache.Fetch(barePath); err != nil {
		t.Fatalf("fetch failed: %v", err)
	}
	if err := runGit("-C", barePath, "rev-parse", "--verify", "refs/remotes/origin/feat/ephemeral"); err == nil {
		t.Fatal("expected deleted remote branch tracking ref to be pruned by git fetch --prune origin")
	}
}

func TestPartialCloneIsolatedCheckoutUncachedCommitFetchesCleanly(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@test.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@test.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %s: %v", args, out, err)
		}
	}
	run("init", "-b", "main", dir)
	run("-C", dir, "config", "uploadpack.allowFilter", "true")
	run("-C", dir, "config", "uploadpack.allowReachableSHA1InWant", "true")
	for _, name := range partialCloneTestFiles {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("contents of "+name+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		run("-C", dir, "add", name)
	}
	run("-C", dir, "-c", "commit.gpgsign=false", "commit", "-m", "initial")
	initialSHA := gitHead(t, dir)

	sourceRepo := "file://" + dir
	cache := New(t.TempDir(), testLogger())
	cache.SetPartialClone(true)
	if err := cache.Sync("ws-1", []RepoInfo{{URL: sourceRepo}}); err != nil {
		t.Fatalf("partial clone sync failed: %v", err)
	}
	barePath := cache.Lookup("ws-1", sourceRepo)
	if !isPartialClone(barePath) {
		t.Fatal("expected bare cache to be a partial clone")
	}

	// Push a brand-new commit to origin after sync. Without --no-lazy-fetch /
	// GIT_NO_LAZY_FETCH=1 on the local probe, rev-parse lazily fetches only the
	// bare commit object without its tree and skips gitFetchContext, leaving
	// refs/remotes/origin/main stale (or failing isolated checkout).
	if err := os.WriteFile(filepath.Join(dir, "new-file.txt"), []byte("fresh content\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("-C", dir, "add", "new-file.txt")
	run("-C", dir, "-c", "commit.gpgsign=false", "commit", "-m", "second")
	newSHA := gitHead(t, dir)

	isolated, err := cache.CreateWorktree(WorktreeParams{
		WorkspaceID:         "ws-1",
		RepoURL:             sourceRepo,
		WorkDir:             t.TempDir(),
		Ref:                 newSHA,
		AgentName:           "codex",
		TaskID:              "44444444-4444-4444-4444-444444444444",
		IsolatedGitMetadata: true,
	})
	if err != nil {
		t.Fatalf("isolated checkout of uncached commit on partial clone failed: %v", err)
	}
	if isolated.RefreshSkipped {
		t.Fatal("RefreshSkipped = true for an uncached commit on a partial clone")
	}
	assertCheckoutIsComplete(t, isolated.Path)
	data, err := os.ReadFile(filepath.Join(isolated.Path, "new-file.txt"))
	if err != nil || string(data) != "fresh content\n" {
		t.Fatalf("unexpected new-file.txt: %q %v", data, err)
	}
	if got := gitHead(t, isolated.Path); got != newSHA {
		t.Fatalf("HEAD = %s, want %s", got, newSHA)
	}
	if got := gitRefCommit(t, barePath, "refs/remotes/origin/main"); got != newSHA {
		t.Fatalf("bare refs/remotes/origin/main = %s, want %s after fetching uncached commit", got, newSHA)
	}

	// Cached commit on a partial clone should still skip remote refresh when offline.
	if err := os.Rename(dir, dir+"-offline"); err != nil {
		t.Fatal(err)
	}
	skipped, err := refreshForCheckoutContext(t.Context(), barePath, initialSHA, true)
	if err != nil || !skipped {
		t.Fatalf("cached commit on partial clone contacted origin: skipped=%v err=%v", skipped, err)
	}
}

func TestPartialCloneBareCacheDisablesBitmapWritesForGCAndAutoGC(t *testing.T) {
	t.Parallel()

	srcDir := t.TempDir()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@test.com",
			"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@test.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %s: %v", args, out, err)
		}
	}
	run("init", "-b", "main", srcDir)
	run("-C", srcDir, "config", "uploadpack.allowFilter", "true")
	if err := os.WriteFile(filepath.Join(srcDir, "a.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("-C", srcDir, "add", "a.txt")
	run("-C", srcDir, "-c", "commit.gpgsign=false", "commit", "-m", "initial")

	slashSrc := filepath.ToSlash(srcDir)
	if !strings.HasPrefix(slashSrc, "/") {
		slashSrc = "/" + slashSrc
	}
	sourceRepo := "file://" + slashSrc

	cache := New(t.TempDir(), testLogger())
	cache.SetPartialClone(true)
	if err := cache.Sync("ws-1", []RepoInfo{{URL: sourceRepo}}); err != nil {
		t.Fatalf("partial clone sync failed: %v", err)
	}
	barePath := cache.Lookup("ws-1", sourceRepo)
	if !isPartialClone(barePath) {
		t.Fatal("expected bare cache to be a partial clone")
	}

	out, err := runGitOutput("-C", barePath, "config", "--get", "repack.writeBitmaps")
	if err != nil || strings.TrimSpace(string(out)) != "false" {
		t.Fatalf("repack.writeBitmaps = %q (err=%v), want false", strings.TrimSpace(string(out)), err)
	}

	// Create a local commit in a linked worktree so the partial bare cache has
	// non-promisor objects referencing promisor commits, then verify direct
	// `git gc --prune=7.days` succeeds without writing a bitmap index.
	wt, err := cache.CreateWorktree(WorktreeParams{
		WorkspaceID: "ws-1",
		RepoURL:     sourceRepo,
		WorkDir:     t.TempDir(),
		AgentName:   "tester",
		TaskID:      "55555555-5555-5555-5555-555555555555",
	})
	if err != nil {
		t.Fatalf("CreateWorktree failed: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt.Path, "local.txt"), []byte("local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("-C", wt.Path, "add", "local.txt")
	run("-C", wt.Path, "-c", "commit.gpgsign=false", "commit", "-m", "local commit")

	if out, err := runGitCombinedOutput("-C", barePath, "gc", "--prune=7.days"); err != nil {
		t.Fatalf("git gc on partial clone bare cache failed: %s: %v", out, err)
	}

	// Simulate a pre-existing partial cache created before repack.writeBitmaps
	// was written at clone time, and force Git's fetch-triggered auto-GC.
	run("-C", barePath, "config", "--unset", "repack.writeBitmaps")
	run("-C", barePath, "config", "gc.autoPackLimit", "1")
	run("-C", barePath, "config", "gc.autoDetach", "false")
	if err := os.WriteFile(filepath.Join(srcDir, "a.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("-C", srcDir, "add", "a.txt")
	run("-C", srcDir, "-c", "commit.gpgsign=false", "commit", "-m", "second")

	if err := cache.Fetch(barePath); err != nil {
		t.Fatalf("cache.Fetch failed: %v", err)
	}
	countOut, err := runGitOutput("-C", barePath, "count-objects", "-v")
	if err != nil {
		t.Fatalf("git count-objects failed: %v", err)
	}
	if !strings.Contains(string(countOut), "garbage: 0") {
		t.Fatalf("fetch auto-gc leaked temp pack artifacts on pre-existing partial cache:\n%s", countOut)
	}
}
