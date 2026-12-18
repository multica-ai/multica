package repocache

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// syncedCacheWithUnreachableOrigin syncs sourceRepo into a new cache, then
// moves the source away so that any fetch fails. A checkout that still
// reports no FetchError did not contact the remote.
func syncedCacheWithUnreachableOrigin(t *testing.T, sourceRepo string) *Cache {
	t.Helper()
	cache := New(t.TempDir(), testLogger())
	if err := cache.Sync("ws-1", []RepoInfo{{URL: sourceRepo}}); err != nil {
		t.Fatalf("sync failed: %v", err)
	}
	if err := os.Rename(sourceRepo, sourceRepo+"-offline"); err != nil {
		t.Fatalf("take origin offline: %v", err)
	}
	t.Cleanup(func() { _ = os.Rename(sourceRepo+"-offline", sourceRepo) })
	return cache
}

// TestCreateWorktreeCachedCommitSkipsRefresh: a full commit ID the cache holds
// checks out without a fetch (MUL-11514), for linked worktrees and isolated
// checkouts alike, and the result says so.
func TestCreateWorktreeCachedCommitSkipsRefresh(t *testing.T) {
	t.Parallel()
	for _, isolated := range []bool{false, true} {
		name := "linked"
		if isolated {
			name = "isolated"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sourceRepo := createTestRepo(t)
			commit := gitHead(t, sourceRepo)
			cache := syncedCacheWithUnreachableOrigin(t, sourceRepo)

			result, err := cache.CreateWorktree(WorktreeParams{
				WorkspaceID:         "ws-1",
				RepoURL:             sourceRepo,
				WorkDir:             t.TempDir(),
				Ref:                 commit,
				AgentName:           "Reviewer",
				TaskID:              "cached-commit-task",
				IsolatedGitMetadata: isolated,
			})
			if err != nil {
				t.Fatalf("CreateWorktree failed: %v", err)
			}
			if result.FetchError != "" {
				t.Fatalf("checkout of a cached commit contacted the remote: %s", result.FetchError)
			}
			if !result.RefreshSkipped {
				t.Fatal("RefreshSkipped = false, want true for a cached commit")
			}
			if got := gitHead(t, result.Path); got != commit {
				t.Fatalf("checkout HEAD = %s, want %s", got, commit)
			}
		})
	}
}

// TestCreateWorktreeRefreshesUnlessCachedCommit: every other request still
// fetches first — a commit the cache lacks, an abbreviated ID, a branch, a
// tag, the default branch — and so does a cached commit in a cache still on
// the legacy refspec, which that fetch migrates.
func TestCreateWorktreeRefreshesUnlessCachedCommit(t *testing.T) {
	t.Parallel()

	t.Run("commit the cache lacks", func(t *testing.T) {
		t.Parallel()
		sourceRepo := createTestRepo(t)
		cache := New(t.TempDir(), testLogger())
		if err := cache.Sync("ws-1", []RepoInfo{{URL: sourceRepo}}); err != nil {
			t.Fatalf("sync failed: %v", err)
		}
		addEmptyCommit(t, sourceRepo, "pushed after the last sync")
		latest := gitHead(t, sourceRepo)

		result, err := cache.CreateWorktree(WorktreeParams{
			WorkspaceID: "ws-1",
			RepoURL:     sourceRepo,
			WorkDir:     t.TempDir(),
			Ref:         latest,
			AgentName:   "Reviewer",
			TaskID:      "missing-commit-task",
		})
		if err != nil {
			t.Fatalf("CreateWorktree failed: %v", err)
		}
		if result.RefreshSkipped {
			t.Fatal("RefreshSkipped = true for a commit the cache did not hold")
		}
		if got := gitHead(t, result.Path); got != latest {
			t.Fatalf("checkout HEAD = %s, want fetched commit %s", got, latest)
		}
	})

	t.Run("other refs", func(t *testing.T) {
		t.Parallel()
		sourceRepo := createTestRepo(t)
		commit := gitHead(t, sourceRepo)
		runGitAuthored(t, sourceRepo, "tag", "v1")
		branch := currentBranchName(t, sourceRepo)
		cache := syncedCacheWithUnreachableOrigin(t, sourceRepo)

		for i, ref := range []string{"", commit[:12], strings.ToUpper(commit), branch, "v1"} {
			result, err := cache.CreateWorktree(WorktreeParams{
				WorkspaceID: "ws-1",
				RepoURL:     sourceRepo,
				WorkDir:     t.TempDir(),
				Ref:         ref,
				AgentName:   "Reviewer",
				TaskID:      "other-ref-task-" + string(rune('a'+i)),
			})
			if err != nil {
				t.Fatalf("CreateWorktree(%q) failed: %v", ref, err)
			}
			if result.RefreshSkipped || result.FetchError == "" {
				t.Fatalf("CreateWorktree(%q) skipped the fetch (RefreshSkipped=%v, FetchError=%q)", ref, result.RefreshSkipped, result.FetchError)
			}
		}
	})

	t.Run("legacy refspec cache", func(t *testing.T) {
		t.Parallel()
		for _, isolated := range []bool{false, true} {
			mode := "linked"
			if isolated {
				mode = "isolated"
			}
			t.Run(mode, func(t *testing.T) {
				t.Parallel()
				sourceRepo := createTestRepo(t)
				commit := gitHead(t, sourceRepo)
				branch := currentBranchName(t, sourceRepo)
				cache := New(t.TempDir(), testLogger())
				if err := cache.Sync("ws-1", []RepoInfo{{URL: sourceRepo}}); err != nil {
					t.Fatalf("sync failed: %v", err)
				}
				barePath := cache.Lookup("ws-1", sourceRepo)
				if err := setFetchRefspec(barePath, "+refs/heads/*:refs/heads/*"); err != nil {
					t.Fatalf("set legacy refspec: %v", err)
				}
				// Clear remote-tracking refs to match a real pre-migration bare cache.
				_ = runGit("-C", barePath, "update-ref", "-d", "refs/remotes/origin/"+branch)
				_ = runGit("-C", barePath, "symbolic-ref", "-d", "refs/remotes/origin/HEAD")

				result, err := cache.CreateWorktree(WorktreeParams{
					WorkspaceID:         "ws-1",
					RepoURL:             sourceRepo,
					WorkDir:             t.TempDir(),
					Ref:                 commit,
					AgentName:           "Reviewer",
					TaskID:              "legacy-cache-task-" + mode,
					IsolatedGitMetadata: isolated,
				})
				if err != nil {
					t.Fatalf("CreateWorktree failed: %v", err)
				}
				if result.RefreshSkipped {
					t.Fatal("RefreshSkipped = true on a legacy cache, whose fetch migrates it")
				}
				if spec, _ := readFetchRefspec(barePath); spec != modernFetchRefspec {
					t.Fatalf("refspec = %q, want the migrated %q", spec, modernFetchRefspec)
				}
				remoteBranch := "refs/remotes/origin/" + branch
				if got := gitRefCommit(t, barePath, remoteBranch); got != commit {
					t.Fatalf("bare %s = %q, want %s after legacy migration", remoteBranch, got, commit)
				}
				if got := gitRefCommit(t, result.Path, remoteBranch); got != commit {
					t.Fatalf("checkout %s = %q, want %s after legacy migration", remoteBranch, got, commit)
				}
			})
		}
	})
}

// TestCreateWorktreeCachedCommitLeavesRemoteRefsAsCached pins what a skipped
// refresh means for the checkout: the commit is exact, while origin/* stays
// where the cache's last fetch left it until someone fetches.
func TestCreateWorktreeCachedCommitLeavesRemoteRefsAsCached(t *testing.T) {
	t.Parallel()
	sourceRepo := createTestRepo(t)
	commit := gitHead(t, sourceRepo)
	branch := currentBranchName(t, sourceRepo)
	cache := New(t.TempDir(), testLogger())
	if err := cache.Sync("ws-1", []RepoInfo{{URL: sourceRepo}}); err != nil {
		t.Fatalf("sync failed: %v", err)
	}
	addEmptyCommit(t, sourceRepo, "pushed after the last sync")
	latest := gitHead(t, sourceRepo)

	result, err := cache.CreateWorktree(WorktreeParams{
		WorkspaceID: "ws-1",
		RepoURL:     sourceRepo,
		WorkDir:     t.TempDir(),
		Ref:         commit,
		AgentName:   "Reviewer",
		TaskID:      "stale-refs-task",
	})
	if err != nil {
		t.Fatalf("CreateWorktree failed: %v", err)
	}
	if !result.RefreshSkipped {
		t.Fatal("RefreshSkipped = false, want true for a cached commit")
	}
	remoteBranch := "refs/remotes/origin/" + branch
	if got := gitRefCommit(t, result.Path, remoteBranch); got != commit {
		t.Fatalf("%s = %s, want the cached %s", remoteBranch, got, commit)
	}
	if out, err := runGitCombinedOutput("-C", result.Path, "fetch", "origin"); err != nil {
		t.Fatalf("git fetch origin in the checkout: %s: %v", out, err)
	}
	if got := gitRefCommit(t, result.Path, remoteBranch); got != latest {
		t.Fatalf("%s after git fetch = %s, want %s", remoteBranch, got, latest)
	}
}

// TestCreateWorktreeCachedCommitShadowedByRefRefreshes: when the cache holds a
// branch or tag spelled like the requested commit ID, the checkout resolves to
// that ref, which a fetch can move, so it fetches as before.
func TestCreateWorktreeCachedCommitShadowedByRefRefreshes(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"branch", "tag"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			sourceRepo := createTestRepo(t)
			commit := gitHead(t, sourceRepo)
			addEmptyCommit(t, sourceRepo, "other commit")
			other := gitHead(t, sourceRepo)
			runGitAuthored(t, sourceRepo, kind, commit, other)
			cache := syncedCacheWithUnreachableOrigin(t, sourceRepo)

			result, err := cache.CreateWorktree(WorktreeParams{
				WorkspaceID: "ws-1",
				RepoURL:     sourceRepo,
				WorkDir:     t.TempDir(),
				Ref:         commit,
				AgentName:   "Reviewer",
				TaskID:      "shadowed-commit-task",
			})
			if err != nil {
				t.Fatalf("CreateWorktree failed: %v", err)
			}
			if result.RefreshSkipped || result.FetchError == "" {
				t.Fatalf("checkout shadowed by a same-named %s skipped the fetch (RefreshSkipped=%v, FetchError=%q)", kind, result.RefreshSkipped, result.FetchError)
			}
			if head := gitHead(t, result.Path); head != other {
				t.Fatalf("checkout HEAD = %s, want the same-named %s's %s as before", head, kind, other)
			}
		})
	}
}

// TestCreateWorktreeCachedCommitOnBloblessCache: a partial-clone cache holds
// the commit but not its blobs. Skipping the refresh must still produce a
// complete checkout, with the blobs fetched on demand as before.
func TestCreateWorktreeCachedCommitOnBloblessCache(t *testing.T) {
	t.Parallel()
	sourceRepo := createFilterableTestRepo(t)
	cache := New(t.TempDir(), testLogger())
	barePath := seedBloblessCache(t, cache, "ws-1", sourceRepo)
	commit := gitRefCommit(t, barePath, getRemoteDefaultBranch(barePath))

	for _, isolated := range []bool{false, true} {
		result, err := cache.CreateWorktree(WorktreeParams{
			WorkspaceID:         "ws-1",
			RepoURL:             sourceRepo,
			WorkDir:             t.TempDir(),
			Ref:                 commit,
			AgentName:           "Reviewer",
			TaskID:              "blobless-task",
			IsolatedGitMetadata: isolated,
		})
		if err != nil {
			t.Fatalf("CreateWorktree(isolated=%v) failed: %v", isolated, err)
		}
		if !result.RefreshSkipped {
			t.Fatalf("CreateWorktree(isolated=%v): RefreshSkipped = false, want true", isolated)
		}
		assertCheckoutIsComplete(t, result.Path)
	}
}

// TestRefreshForCheckoutFallsBackWhenGitRejectsNoLazyFetch verifies that an
// older Git binary that rejects --no-lazy-fetch fails closed and runs the
// normal fetch instead of skipping remote refresh.
func TestRefreshForCheckoutFallsBackWhenGitRejectsNoLazyFetch(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX wrapper script")
	}
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatalf("look up git: %v", err)
	}
	sourceRepo := createTestRepo(t)
	initial := gitHead(t, sourceRepo)
	branch := currentBranchName(t, sourceRepo)
	cache := New(t.TempDir(), testLogger())
	if err := cache.Sync("ws-1", []RepoInfo{{URL: sourceRepo}}); err != nil {
		t.Fatalf("sync failed: %v", err)
	}
	barePath := cache.Lookup("ws-1", sourceRepo)
	addEmptyCommit(t, sourceRepo, "pushed while on older git")
	latest := gitHead(t, sourceRepo)

	wrapperDir := t.TempDir()
	wrapperPath := filepath.Join(wrapperDir, "git")
	script := "#!/bin/sh\nfor arg in \"$@\"; do\n  if [ \"$arg\" = \"--no-lazy-fetch\" ]; then\n    echo \"unknown option: --no-lazy-fetch\" >&2\n    exit 129\n  fi\ndone\nexec \"" + realGit + "\" \"$@\"\n"
	if err := os.WriteFile(wrapperPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write git wrapper: %v", err)
	}
	t.Setenv("PATH", wrapperDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	skipped, err := refreshForCheckoutContext(t.Context(), barePath, initial, true)
	if err != nil {
		t.Fatalf("refreshForCheckoutContext failed: %v", err)
	}
	if skipped {
		t.Fatal("skipped = true when git rejected --no-lazy-fetch; want fallback to normal fetch")
	}
	if got := gitRefCommit(t, barePath, "refs/remotes/origin/"+branch); got != latest {
		t.Fatalf("refs/remotes/origin/%s = %s, want %s after fallback fetch", branch, got, latest)
	}
}

// TestCreateWorktreeSHA256Abbreviated40HexRefreshes verifies that in a SHA-256
// repository (64-hex object IDs), a full 64-hex cached commit skips refresh
// while its 40-hex prefix is treated as an abbreviation and still refreshes
// origin/*.
func TestCreateWorktreeSHA256Abbreviated40HexRefreshes(t *testing.T) {
	t.Parallel()
	sourceRepo := t.TempDir()
	if out, err := runGitCombinedOutput("init", "--object-format=sha256", "-b", "main", sourceRepo); err != nil {
		t.Skipf("git does not support --object-format=sha256: %s: %v", out, err)
	}
	runGitAuthored(t, sourceRepo, "config", "user.email", "test@example.com")
	runGitAuthored(t, sourceRepo, "config", "user.name", "Test User")
	runGitAuthored(t, sourceRepo, "-c", "commit.gpgsign=false", "commit", "--allow-empty", "-m", "initial")
	initial := gitHead(t, sourceRepo)
	if len(initial) != 64 {
		t.Fatalf("expected 64-hex SHA-256 commit ID, got len=%d (%s)", len(initial), initial)
	}

	cache := New(t.TempDir(), testLogger())
	if err := cache.Sync("ws-1", []RepoInfo{{URL: sourceRepo}}); err != nil {
		t.Fatalf("sync failed: %v", err)
	}
	addEmptyCommit(t, sourceRepo, "second commit")
	latest := gitHead(t, sourceRepo)

	// Full 64-hex cached commit skips remote refresh.
	fullRes, err := cache.CreateWorktree(WorktreeParams{
		WorkspaceID: "ws-1",
		RepoURL:     sourceRepo,
		WorkDir:     t.TempDir(),
		Ref:         initial,
		AgentName:   "Reviewer",
		TaskID:      "sha256-full",
	})
	if err != nil {
		t.Fatalf("full 64-hex checkout failed: %v", err)
	}
	if !fullRes.RefreshSkipped {
		t.Fatal("RefreshSkipped = false for full 64-hex cached commit, want true")
	}
	if got := gitRefCommit(t, fullRes.Path, "refs/remotes/origin/main"); got != initial {
		t.Fatalf("origin/main after skipped full 64-hex checkout = %s, want stale %s", got, initial)
	}

	// 40-hex prefix of the SHA-256 commit is an abbreviation and must refresh.
	abbrevRes, err := cache.CreateWorktree(WorktreeParams{
		WorkspaceID: "ws-1",
		RepoURL:     sourceRepo,
		WorkDir:     t.TempDir(),
		Ref:         initial[:40],
		AgentName:   "Reviewer",
		TaskID:      "sha256-abbrev40",
	})
	if err != nil {
		t.Fatalf("40-hex abbreviated checkout failed: %v", err)
	}
	if abbrevRes.RefreshSkipped {
		t.Fatal("RefreshSkipped = true for 40-hex abbreviated SHA-256 commit, want false")
	}
	if got := gitRefCommit(t, abbrevRes.Path, "refs/remotes/origin/main"); got != latest {
		t.Fatalf("origin/main after 40-hex abbreviated checkout = %s, want refreshed %s", got, latest)
	}
	if got := gitHead(t, abbrevRes.Path); got != initial {
		t.Fatalf("HEAD = %s, want %s", got, initial)
	}
}
