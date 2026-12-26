package repocache

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func identityTestEnvironment(t *testing.T) string {
	t.Helper()
	for _, key := range []string{"GIT_AUTHOR_NAME", "GIT_AUTHOR_EMAIL", "GIT_COMMITTER_NAME", "GIT_COMMITTER_EMAIL", "GIT_CONFIG_COUNT", "GIT_CONFIG_PARAMETERS", "MULTICA_TASK_ENV_FILE"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
	global := filepath.Join(t.TempDir(), "gitconfig")
	t.Setenv("GIT_CONFIG_GLOBAL", global)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	gitIdentityCommand(t, "config", "--global", "user.name", "User")
	gitIdentityCommand(t, "config", "--global", "user.email", "user@example.com")
	return global
}

func gitIdentityCommand(t *testing.T, args ...string) string {
	t.Helper()
	out, err := runGitCombinedOutput(args...)
	if err != nil {
		t.Fatalf("git %v: %s: %v", args, out, err)
	}
	return strings.TrimSpace(string(out))
}

func assertCommitIdentity(t *testing.T, path, name, email string) {
	t.Helper()
	gitIdentityCommand(t, "-C", path, "commit", "--allow-empty", "-m", "identity regression")
	got := gitIdentityCommand(t, "-C", path, "log", "-1", "--format=%an <%ae>|%cn <%ce>")
	want := fmt.Sprintf("%s <%s>|%s <%s>", name, email, name, email)
	if got != want {
		t.Fatalf("commit identity = %q, want %q", got, want)
	}
}

func polluteCacheIdentity(t *testing.T, path string) {
	t.Helper()
	for _, section := range []string{"user", "author", "committer"} {
		gitIdentityCommand(t, "-C", path, "config", "--local", section+".name", "Old Agent")
		gitIdentityCommand(t, "-C", path, "config", "--local", section+".email", "old@example.com")
	}
}

func TestCheckoutIdentityIgnoresSharedCache(t *testing.T) {
	global := identityTestEnvironment(t)
	before, _ := os.ReadFile(global)
	for _, mode := range checkoutModes {
		t.Run(mode.name, func(t *testing.T) {
			f := newExistingCheckoutFixture(t, mode.isolated)
			bare := f.cache.Lookup("ws-1", f.source)
			polluteCacheIdentity(t, bare)
			first := f.checkout(t, firstTaskID, false)
			assertCommitIdentity(t, first.Path, "User", "user@example.com")
			// Reuse, including the keep-local-work branch, must retain isolation.
			again := f.checkout(t, secondTaskID, false)
			assertCommitIdentity(t, again.Path, "User", "user@example.com")
			if got := gitIdentityCommand(t, "-C", bare, "config", "--local", "user.name"); got != "Old Agent" {
				t.Fatalf("shared identity was changed: %q", got)
			}
		})
	}
	after, _ := os.ReadFile(global)
	if string(after) != string(before) {
		t.Fatal("checkout changed global Git config")
	}
}

func TestCheckoutIdentityConcurrentTasksAndOverrides(t *testing.T) {
	identityTestEnvironment(t)
	f := newExistingCheckoutFixture(t, false)
	bare := f.cache.Lookup("ws-1", f.source)
	polluteCacheIdentity(t, bare)
	var wg sync.WaitGroup
	results := make([]*WorktreeResult, 2)
	errs := make([]error, 2)
	params := make([]WorktreeParams, 2)
	for i := range params {
		params[i] = WorktreeParams{WorkspaceID: "ws-1", RepoURL: f.source, WorkDir: t.TempDir(), AgentName: "Agent", TaskID: fmt.Sprintf("task-%d", i)}
		wg.Add(1)
		go func() {
			defer wg.Done()
			results[i], errs[i] = f.cache.CreateWorktree(params[i])
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	gitIdentityCommand(t, "-C", results[0].Path, "config", "--worktree", "user.name", "Task A")
	gitIdentityCommand(t, "-C", results[0].Path, "config", "--worktree", "user.email", "a@example.com")
	// A plain `git config` still writes shared config in linked worktrees.
	// Even such a later write must not change another protected task.
	gitIdentityCommand(t, "-C", results[0].Path, "config", "user.name", "Later contamination")
	assertCommitIdentity(t, results[0].Path, "Task A", "a@example.com")
	assertCommitIdentity(t, results[1].Path, "User", "user@example.com")
	gitIdentityCommand(t, "config", "--global", "user.name", "Updated User")
	for i := range params {
		if _, err := f.cache.CreateWorktree(params[i]); err != nil {
			t.Fatal(err)
		}
	}
	assertCommitIdentity(t, results[0].Path, "Task A", "a@example.com")
	assertCommitIdentity(t, results[1].Path, "Updated User", "user@example.com")
}

func TestCheckoutIdentityMigratesExistingWorktree(t *testing.T) {
	identityTestEnvironment(t)
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprintf("worktreeConfig=%v", enabled), func(t *testing.T) {
			f := newExistingCheckoutFixture(t, false)
			bare := f.cache.Lookup("ws-1", f.source)
			polluteCacheIdentity(t, bare)
			path := filepath.Join(f.workDir, repoNameFromURL(f.source))
			gitIdentityCommand(t, "-C", bare, "worktree", "add", "-b", taskBranchName(firstTaskID), path)
			other := filepath.Join(t.TempDir(), "active")
			gitIdentityCommand(t, "-C", bare, "worktree", "add", "-b", "other-active-task", other)
			if enabled {
				// Model caches already using the extension before this fix.
				gitIdentityCommand(t, "-C", bare, "config", "core.bare", "false")
				gitIdentityCommand(t, "-C", bare, "config", "extensions.worktreeConfig", "true")
				gitIdentityCommand(t, "-C", path, "config", "--worktree", "user.name", "Intentional")
				gitIdentityCommand(t, "-C", path, "config", "--worktree", "user.email", "intentional@example.com")
			}
			result := f.checkout(t, firstTaskID, false)
			if enabled {
				assertCommitIdentity(t, result.Path, "Intentional", "intentional@example.com")
			} else {
				assertCommitIdentity(t, result.Path, "User", "user@example.com")
				if got := gitIdentityCommand(t, "-C", bare, "rev-parse", "--is-bare-repository"); got != "true" {
					t.Fatalf("cache stopped being bare: %s", got)
				}
			}
			// Do not mutate another active checkout's effective identity or
			// turn it into a bare repository while enabling the extension.
			assertCommitIdentity(t, other, "Old Agent", "old@example.com")
		})
	}
}

func TestCheckoutIdentityUserConfigAndCoauthor(t *testing.T) {
	identityTestEnvironment(t)
	f := newExistingCheckoutFixture(t, false)
	bare := f.cache.Lookup("ws-1", f.source)
	polluteCacheIdentity(t, bare)
	include := filepath.Join(t.TempDir(), "identity.config")
	gitIdentityCommand(t, "config", "--file", include, "user.name", "Conditional User")
	gitIdentityCommand(t, "config", "--file", include, "author.name", "Explicit Author")
	gitIdentityCommand(t, "config", "--global", "includeIf.onbranch:agent/**.path", filepath.ToSlash(include))
	for _, enabled := range []bool{true, false} {
		params := WorktreeParams{WorkspaceID: "ws-1", RepoURL: f.source, WorkDir: f.workDir, AgentName: "Agent", TaskID: firstTaskID, CoAuthoredByEnabled: enabled}
		result, err := f.cache.CreateWorktree(params)
		if err != nil {
			t.Fatal(err)
		}
		gitIdentityCommand(t, "-C", result.Path, "commit", "--allow-empty", "-m", "coauthor identity")
		got := gitIdentityCommand(t, "-C", result.Path, "log", "-1", "--format=%an <%ae>|%cn <%ce>")
		if got != "Explicit Author <user@example.com>|Conditional User <user@example.com>" {
			t.Fatalf("conditional user/author identity = %q", got)
		}
		body := gitIdentityCommand(t, "-C", result.Path, "log", "-1", "--format=%B")
		if strings.Contains(body, "Co-authored-by: multica-agent <github@multica.ai>") != enabled {
			t.Fatalf("coauthor enabled=%v, commit body: %s", enabled, body)
		}
	}
	// Explicit environment values remain Git's highest-priority identity.
	t.Setenv("GIT_AUTHOR_NAME", "Environment")
	t.Setenv("GIT_AUTHOR_EMAIL", "env@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Environment")
	t.Setenv("GIT_COMMITTER_EMAIL", "env@example.com")
	assertCommitIdentity(t, filepath.Join(f.workDir, repoNameFromURL(f.source)), "Environment", "env@example.com")
}

func TestCheckoutIdentityWithoutUserFailsClosed(t *testing.T) {
	global := identityTestEnvironment(t)
	if err := os.WriteFile(global, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f := newExistingCheckoutFixture(t, false)
	polluteCacheIdentity(t, f.cache.Lookup("ws-1", f.source))
	result := f.checkout(t, firstTaskID, false)
	if out, err := runGitCombinedOutput("-C", result.Path, "commit", "--allow-empty", "-m", "must not use cache author"); err == nil {
		t.Fatalf("commit succeeded without a configured identity: %s", out)
	}
	// Setting an explicit worktree identity restores ordinary commits.
	gitIdentityCommand(t, "-C", result.Path, "config", "--worktree", "user.name", "Configured")
	gitIdentityCommand(t, "-C", result.Path, "config", "--worktree", "user.email", "configured@example.com")
	assertCommitIdentity(t, result.Path, "Configured", "configured@example.com")
}

func TestIsolatedCheckoutPreservesIntentionalIdentity(t *testing.T) {
	identityTestEnvironment(t)
	f := newExistingCheckoutFixture(t, true)
	result := f.checkout(t, firstTaskID, false)
	gitIdentityCommand(t, "-C", result.Path, "config", "user.name", "Local User")
	gitIdentityCommand(t, "-C", result.Path, "config", "user.email", "local@example.com")
	f.checkout(t, firstTaskID, false)
	assertCommitIdentity(t, result.Path, "Local User", "local@example.com")
}

func TestCheckoutIdentityConfigLockFailureIsRetryable(t *testing.T) {
	identityTestEnvironment(t)
	f := newExistingCheckoutFixture(t, false)
	result := f.checkout(t, firstTaskID, false)
	gitDir := gitIdentityCommand(t, "-C", result.Path, "rev-parse", "--absolute-git-dir")
	lock := filepath.Join(gitDir, "config.worktree.lock")
	if err := os.WriteFile(lock, []byte("another writer"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := f.cache.CreateWorktree(WorktreeParams{WorkspaceID: "ws-1", RepoURL: f.source, WorkDir: f.workDir, AgentName: "Agent", TaskID: firstTaskID})
	if err == nil || !strings.Contains(err.Error(), "lock Git config") {
		t.Fatalf("checkout error = %v, want config lock failure", err)
	}
	contents, err := os.ReadFile(lock)
	if err != nil || string(contents) != "another writer" {
		t.Fatalf("another writer's lock changed: %s, %v", contents, err)
	}
	assertCommitIdentity(t, result.Path, "User", "user@example.com")
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	f.checkout(t, firstTaskID, false)
}

func TestCheckoutIdentityRejectsForeignWorktree(t *testing.T) {
	identityTestEnvironment(t)
	f := newExistingCheckoutFixture(t, false)
	foreign := filepath.Join(t.TempDir(), "foreign")
	gitIdentityCommand(t, "-C", f.source, "worktree", "add", "-b", "foreign", foreign)
	err := isolateWorktreeIdentityContext(context.Background(), f.cache.Lookup("ws-1", f.source), foreign, nil)
	if err == nil || !strings.Contains(err.Error(), "does not match cache") {
		t.Fatalf("identity isolation error = %v, want foreign repository rejection", err)
	}
	gitDir := gitIdentityCommand(t, "-C", foreign, "rev-parse", "--absolute-git-dir")
	if _, err := os.Stat(filepath.Join(gitDir, "config.worktree")); !os.IsNotExist(err) {
		t.Fatalf("foreign worktree config was written: %v", err)
	}
}

func TestCheckoutIdentityEnabledWithSharedConfigLocked(t *testing.T) {
	identityTestEnvironment(t)
	f := newExistingCheckoutFixture(t, false)
	first := f.checkout(t, firstTaskID, false)
	firstWorkDir := f.workDir
	f.workDir = t.TempDir()
	second := f.checkout(t, secondTaskID, false)
	secondWorkDir := f.workDir
	bare := f.cache.Lookup("ws-1", f.source)
	lockPath := filepath.Join(bare, "config.lock")
	lock, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := lock.WriteString("sibling writer"); err != nil {
		lock.Close()
		t.Fatal(err)
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(lockPath)

	// Reusing either checkout needs no common config write after migration.
	// Create them before taking the lock: Git itself can require that lock
	// when initially recording the new branches' upstream configuration.
	f.workDir = firstWorkDir
	f.checkout(t, firstTaskID, false)
	f.workDir = secondWorkDir
	f.checkout(t, secondTaskID, false)
	for _, path := range []string{first.Path, second.Path} {
		assertCommitIdentity(t, path, "User", "user@example.com")
	}
	contents, err := os.ReadFile(lockPath)
	if err != nil || string(contents) != "sibling writer" {
		t.Fatalf("sibling writer's lock changed: %q, %v", contents, err)
	}
}

func assertUsableWorktree(t *testing.T, path string) {
	t.Helper()
	if out, err := runGitCombinedOutput("-C", path, "status", "--porcelain"); err != nil {
		t.Fatalf("worktree %s is not usable: %s: %v", path, out, err)
	}
}

// installTopLevelHook models lefthook/husky: Git runs post-checkout inside the
// new worktree during `git worktree add`, and the hook needs a work tree.
func installTopLevelHook(t *testing.T, bare string) {
	t.Helper()
	hook := filepath.Join(bare, "hooks", "post-checkout")
	if err := os.MkdirAll(filepath.Dir(hook), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\ngit rev-parse --show-toplevel >/dev/null\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

func assertWorktreeKeysMigrated(t *testing.T, bare string) {
	t.Helper()
	if out, err := runGitCombinedOutput("config", "--file", filepath.Join(bare, "config"), "--get-regexp", `^core\.(bare|worktree)$`); err == nil {
		t.Fatalf("common config still holds worktree keys: %s", out)
	}
	if got := gitIdentityCommand(t, "-C", bare, "rev-parse", "--is-bare-repository"); got != "true" {
		t.Fatalf("cache stopped being bare: %s", got)
	}
}

// GitHub #12831: extensions.worktreeConfig can be turned on by something other
// than the daemon (sparse-checkout, a manual git config), and core.bare can be
// written back to the common config later. Either way the common core.bare=true
// applies to every linked worktree; every checkout must repair that first.
func TestCheckoutRepairsCommonWorktreeKeys(t *testing.T) {
	identityTestEnvironment(t)
	t.Run("enabled by another writer", func(t *testing.T) {
		f := newExistingCheckoutFixture(t, false)
		bare := f.cache.Lookup("ws-1", f.source)
		other := filepath.Join(t.TempDir(), "other")
		gitIdentityCommand(t, "-C", bare, "worktree", "add", "-b", "other-task", other)
		gitIdentityCommand(t, "-C", bare, "config", "extensions.worktreeConfig", "true")
		if _, err := runGitCombinedOutput("-C", other, "status"); err == nil {
			t.Fatal("precondition: expected the sibling worktree to be bare")
		}
		installTopLevelHook(t, bare)

		result := f.checkout(t, firstTaskID, false)
		assertUsableWorktree(t, result.Path)
		assertUsableWorktree(t, other)
		assertWorktreeKeysMigrated(t, bare)
	})
	t.Run("written back after migration", func(t *testing.T) {
		f := newExistingCheckoutFixture(t, false)
		bare := f.cache.Lookup("ws-1", f.source)
		first := f.checkout(t, firstTaskID, false)
		gitIdentityCommand(t, "config", "--file", filepath.Join(bare, "config"), "core.bare", "true")
		if _, err := runGitCombinedOutput("-C", first.Path, "status"); err == nil {
			t.Fatal("precondition: expected the worktree to be bare")
		}

		// Reusing the broken worktree must repair the cache before touching it.
		again := f.checkout(t, secondTaskID, false)
		assertUsableWorktree(t, again.Path)
		assertWorktreeKeysMigrated(t, bare)
	})
}

func newBareWithWorktreeKeys(t *testing.T, extension bool, common, private string) string {
	t.Helper()
	bare := filepath.Join(t.TempDir(), "cache.git")
	gitIdentityCommand(t, "init", "-q", "--bare", bare)
	gitIdentityCommand(t, "config", "--file", filepath.Join(bare, "config"), "core.bare", common)
	gitIdentityCommand(t, "config", "--file", filepath.Join(bare, "config.worktree"), "core.bare", private)
	if extension {
		gitIdentityCommand(t, "config", "--file", filepath.Join(bare, "config"), "extensions.worktreeConfig", "true")
	}
	return bare
}

// The effective value must survive the move: before the extension is on Git
// reads only the common config; after, config.worktree wins for the main
// worktree.
func TestWorktreeConfigMigrationKeepsEffectiveValue(t *testing.T) {
	identityTestEnvironment(t)
	ctx := context.Background()
	t.Run("enabling", func(t *testing.T) {
		bare := newBareWithWorktreeKeys(t, false, "true", "false")
		if err := enableWorktreeConfigContext(ctx, bare); err != nil {
			t.Fatal(err)
		}
		if got := gitIdentityCommand(t, "-C", bare, "rev-parse", "--is-bare-repository"); got != "true" {
			t.Fatalf("cache stopped being bare: %s", got)
		}
		assertWorktreeKeysMigrated(t, bare)
	})
	t.Run("repairing", func(t *testing.T) {
		bare := newBareWithWorktreeKeys(t, true, "false", "true")
		if err := repairWorktreeConfigContext(ctx, bare); err != nil {
			t.Fatal(err)
		}
		if got := gitIdentityCommand(t, "config", "--file", filepath.Join(bare, "config.worktree"), "core.bare"); got != "true" {
			t.Fatalf("config.worktree core.bare = %s, want true", got)
		}
		assertWorktreeKeysMigrated(t, bare)
	})
}

// A concurrent `git config --worktree` on the cache holds config.worktree.lock.
// The migration must not write around it: it fails retryably and leaves both
// the writer's pending update and the common config untouched.
func TestWorktreeConfigRepairRespectsPrivateConfigWriter(t *testing.T) {
	identityTestEnvironment(t)
	bare := newBareWithWorktreeKeys(t, true, "true", "true")
	lockPath := filepath.Join(bare, "config.worktree.lock")
	if err := os.WriteFile(lockPath, []byte("[core]\n\tbare = true\n[user]\n\tname = Writer\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(lockPath)
	before, _ := os.ReadFile(filepath.Join(bare, "config"))

	if err := repairWorktreeConfigContext(context.Background(), bare); err == nil || !strings.Contains(err.Error(), "lock Git config") {
		t.Fatalf("repair error = %v, want a lock error", err)
	}
	if contents, err := os.ReadFile(lockPath); err != nil || !strings.Contains(string(contents), "Writer") {
		t.Fatalf("writer's lock changed: %q, %v", contents, err)
	}
	if after, _ := os.ReadFile(filepath.Join(bare, "config")); string(after) != string(before) {
		t.Fatalf("common config changed:\n%s", after)
	}
	if _, err := os.Stat(filepath.Join(bare, "config.lock")); !os.IsNotExist(err) {
		t.Fatalf("common config lock left behind: %v", err)
	}
}

// Isolated clones do not read the cache's config, so a broken cache whose
// common config another writer holds must not block reusing one. Switching a
// linked worktree to isolated still inspects that worktree and repairs first.
func TestIsolatedCheckoutWithBrokenCache(t *testing.T) {
	identityTestEnvironment(t)
	t.Run("reuse while common config is locked", func(t *testing.T) {
		f := newExistingCheckoutFixture(t, true)
		bare := f.cache.Lookup("ws-1", f.source)
		f.checkout(t, firstTaskID, false)
		gitIdentityCommand(t, "-C", bare, "config", "extensions.worktreeConfig", "true")
		lockPath := filepath.Join(bare, "config.lock")
		if err := os.WriteFile(lockPath, []byte("sibling writer"), 0o600); err != nil {
			t.Fatal(err)
		}
		defer os.Remove(lockPath)

		again := f.checkout(t, secondTaskID, false)
		assertUsableWorktree(t, again.Path)
		if contents, err := os.ReadFile(lockPath); err != nil || string(contents) != "sibling writer" {
			t.Fatalf("sibling writer's lock changed: %q, %v", contents, err)
		}
	})
	t.Run("linked worktree switched to isolated", func(t *testing.T) {
		f := newExistingCheckoutFixture(t, false)
		bare := f.cache.Lookup("ws-1", f.source)
		f.checkout(t, firstTaskID, false)
		gitIdentityCommand(t, "config", "--file", filepath.Join(bare, "config"), "core.bare", "true")
		f.isolated = true

		again := f.checkout(t, secondTaskID, false)
		assertUsableWorktree(t, again.Path)
		assertWorktreeKeysMigrated(t, bare)
	})
}

func TestEditGitConfigFilePreservesNextWriterLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config")
	lockPath := path + ".lock"
	err := editGitConfigFileWithRename(path, func([]byte, string) ([]byte, error) {
		return []byte("[user]\nname = User\n"), nil
	}, func(oldPath, newPath string) error {
		if err := os.Rename(oldPath, newPath); err != nil {
			return err
		}
		// A subsequent writer can acquire the path immediately after rename,
		// before the publisher returns and its deferred cleanup runs.
		next, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		_, writeErr := next.WriteString("next writer")
		closeErr := next.Close()
		return errors.Join(writeErr, closeErr)
	})
	if err != nil {
		t.Fatal(err)
	}
	contents, err := os.ReadFile(lockPath)
	if err != nil || string(contents) != "next writer" {
		t.Fatalf("next writer's lock changed: %q, %v", contents, err)
	}
	if third, err := os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600); !os.IsExist(err) {
		if third != nil {
			third.Close()
		}
		t.Fatalf("third writer should remain excluded, got %v", err)
	}
}

func TestEditGitConfigFileRollback(t *testing.T) {
	for _, outcome := range []string{"unchanged", "edit error", "rename error"} {
		t.Run(outcome, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config")
			original := "[user]\nname = Original\n"
			if err := os.WriteFile(path, []byte(original), 0o600); err != nil {
				t.Fatal(err)
			}
			failure := errors.New("injected failure")
			err := editGitConfigFileWithRename(path, func(contents []byte, _ string) ([]byte, error) {
				if outcome == "unchanged" {
					return contents, nil
				}
				if outcome == "edit error" {
					return nil, failure
				}
				return []byte("[user]\nname = Updated\n"), nil
			}, func(string, string) error {
				if outcome != "rename error" {
					t.Fatal("unexpected publish on rollback path")
				}
				return failure
			})
			if outcome == "unchanged" && err != nil || outcome != "unchanged" && !errors.Is(err, failure) {
				t.Fatalf("edit error = %v for %s", err, outcome)
			}
			contents, err := os.ReadFile(path)
			if err != nil || string(contents) != original {
				t.Fatalf("config changed on rollback: %q, %v", contents, err)
			}
			if _, err := os.Stat(path + ".lock"); !os.IsNotExist(err) {
				t.Fatalf("owned lock not cleaned up: %v", err)
			}
		})
	}
}

func TestCheckoutManagedBotIdentityAndPerWorktreeTrailer(t *testing.T) {
	identityTestEnvironment(t)
	f := newExistingCheckoutFixture(t, false)
	gitIdentityCommand(t, "config", "--global", "user.name", "Host Owner")
	gitIdentityCommand(t, "config", "--global", "user.email", "host@example.com")

	commitAndAssertManaged := func(repoPath, wantAuthor, wantCommitter, wantEmail string) string {
		t.Helper()
		gitIdentityCommand(t, "-C", repoPath, "commit", "--allow-empty", "-m", "managed commit")
		got := gitIdentityCommand(t, "-C", repoPath, "log", "-1", "--format=%an <%ae>|%cn <%ce>")
		want := fmt.Sprintf("%s <%s>|%s <%s>", wantAuthor, wantEmail, wantCommitter, wantEmail)
		if got != want {
			t.Fatalf("commit identity = %q, want %q", got, want)
		}
		return gitIdentityCommand(t, "-C", repoPath, "log", "-1", "--format=%B")
	}

	// Linked worktree 1: Managed Bot mode with triggerer Co-authored-by.
	wt1, err := f.cache.CreateWorktree(WorktreeParams{
		WorkspaceID:         "ws-1",
		RepoURL:             f.source,
		WorkDir:             t.TempDir(),
		AgentName:           "Emacs",
		TaskID:              firstTaskID,
		CoAuthoredByEnabled: true,
		GitIdentity: &GitIdentityConfig{
			AuthorName:          "Emacs (Multica)",
			AuthorEmail:         "12345+multica[bot]@users.noreply.github.com",
			CommitterName:       "multica[bot]",
			CommitterEmail:      "12345+multica[bot]@users.noreply.github.com",
			DisableSigning:      true,
			RemoteHTTPSURL:      "https://github.com/acme/demo.git",
			GitHubOwner:         "acme",
			GitHubRepo:          "demo",
			CredentialHelperURL: "http://127.0.0.1:19514/repo/git-credential",
			CoAuthorTrailer:     "Co-authored-by: Alice <42+alice@users.noreply.github.com>",
		},
	})
	if err != nil {
		t.Fatalf("CreateWorktree wt1: %v", err)
	}
	msg1 := commitAndAssertManaged(wt1.Path, "Emacs (Multica)", "multica[bot]", "12345+multica[bot]@users.noreply.github.com")
	if !strings.Contains(msg1, "Co-authored-by: Alice <42+alice@users.noreply.github.com>") {
		t.Fatalf("wt1 commit message missing triggerer co-author:\n%s", msg1)
	}
	if strings.Contains(msg1, "multica-agent <github@multica.ai>") {
		t.Fatalf("wt1 commit message unexpectedly included legacy multica-agent trailer:\n%s", msg1)
	}
	if got := gitIdentityCommand(t, "-C", wt1.Path, "config", "--get", "remote.origin.pushurl"); got != "https://github.com/acme/demo.git" {
		t.Fatalf("wt1 pushurl = %q, want https://github.com/acme/demo.git", got)
	}

	// Linked worktree 2 (concurrent on same bare cache): unattended / unlinked triggerer omits trailer.
	wt2, err := f.cache.CreateWorktree(WorktreeParams{
		WorkspaceID:         "ws-1",
		RepoURL:             f.source,
		WorkDir:             t.TempDir(),
		AgentName:           "QA-Bot",
		TaskID:              secondTaskID,
		CoAuthoredByEnabled: true,
		GitIdentity: &GitIdentityConfig{
			AuthorName:      "QA-Bot (Multica)",
			AuthorEmail:     "12345+multica[bot]@users.noreply.github.com",
			CommitterName:   "multica[bot]",
			CommitterEmail:  "12345+multica[bot]@users.noreply.github.com",
			DisableSigning:  true,
			CoAuthorTrailer: CoAuthorTrailerNone,
		},
	})
	if err != nil {
		t.Fatalf("CreateWorktree wt2: %v", err)
	}
	msg2 := commitAndAssertManaged(wt2.Path, "QA-Bot (Multica)", "multica[bot]", "12345+multica[bot]@users.noreply.github.com")
	if strings.Contains(msg2, "Co-authored-by:") {
		t.Fatalf("wt2 unattended commit should omit Co-authored-by trailer:\n%s", msg2)
	}

	// Isolated checkout in Managed Bot mode also applies agent author + triggerer trailer.
	wtIso, err := f.cache.CreateWorktree(WorktreeParams{
		WorkspaceID:         "ws-1",
		RepoURL:             f.source,
		WorkDir:             t.TempDir(),
		AgentName:           "Lambda",
		TaskID:              "33333333-3333-3333-3333-333333333333",
		CoAuthoredByEnabled: true,
		IsolatedGitMetadata: true,
		GitIdentity: &GitIdentityConfig{
			AuthorName:      "Lambda (Multica)",
			AuthorEmail:     "12345+multica[bot]@users.noreply.github.com",
			CommitterName:   "multica[bot]",
			CommitterEmail:  "12345+multica[bot]@users.noreply.github.com",
			DisableSigning:  true,
			CoAuthorTrailer: "Co-authored-by: Carol <carol@example.com>",
		},
	})
	if err != nil {
		t.Fatalf("CreateWorktree isolated: %v", err)
	}
	msgIso := commitAndAssertManaged(wtIso.Path, "Lambda (Multica)", "multica[bot]", "12345+multica[bot]@users.noreply.github.com")
	if !strings.Contains(msgIso, "Co-authored-by: Carol <carol@example.com>") {
		t.Fatalf("isolated commit missing triggerer co-author:\n%s", msgIso)
	}
}

func TestCheckoutIsolatedManagedBotRollbackToHost(t *testing.T) {
	identityTestEnvironment(t)
	f := newExistingCheckoutFixture(t, false)
	gitIdentityCommand(t, "config", "--global", "user.name", "Host Owner")
	gitIdentityCommand(t, "config", "--global", "user.email", "host@example.com")

	workDir := t.TempDir()
	// First run in Managed Bot mode on an isolated checkout.
	isoBot, err := f.cache.CreateWorktree(WorktreeParams{
		WorkspaceID:         "ws-1",
		RepoURL:             f.source,
		WorkDir:             workDir,
		AgentName:           "Emacs",
		TaskID:              firstTaskID,
		CoAuthoredByEnabled: true,
		IsolatedGitMetadata: true,
		GitIdentity: &GitIdentityConfig{
			AuthorName:          "Emacs (Multica)",
			AuthorEmail:         "49699333+multica[bot]@users.noreply.github.com",
			CommitterName:       "multica[bot]",
			CommitterEmail:      "49699333+multica[bot]@users.noreply.github.com",
			DisableSigning:      true,
			RemoteHTTPSURL:      "https://github.com/acme/demo.git",
			CredentialHelperURL: "http://127.0.0.1:19514/repo/git-credential",
			CoAuthorTrailer:     "Co-authored-by: Alice <42+alice@users.noreply.github.com>",
		},
	})
	if err != nil {
		t.Fatalf("CreateWorktree bot: %v", err)
	}
	gitIdentityCommand(t, "-C", isoBot.Path, "commit", "--allow-empty", "-m", "bot commit")

	// Workspace switches back to host compatibility mode and reuses the checkout.
	isoHost, err := f.cache.CreateWorktree(WorktreeParams{
		WorkspaceID:         "ws-1",
		RepoURL:             f.source,
		WorkDir:             workDir,
		AgentName:           "Emacs",
		TaskID:              firstTaskID,
		CoAuthoredByEnabled: true,
		IsolatedGitMetadata: true,
		GitIdentity:         nil,
	})
	if err != nil {
		t.Fatalf("CreateWorktree host rollback: %v", err)
	}
	gitDir := gitIdentityCommand(t, "-C", isoHost.Path, "rev-parse", "--absolute-git-dir")
	for _, artifact := range []string{"multica-identity.config", commitTrailerFileName, credentialHelperFileName} {
		if _, statErr := os.Stat(filepath.Join(gitDir, artifact)); !os.IsNotExist(statErr) {
			t.Fatalf("expected %s to be removed on host rollback, got err=%v", artifact, statErr)
		}
	}
	assertCommitIdentity(t, isoHost.Path, "Host Owner", "host@example.com")
	msgHost := gitIdentityCommand(t, "-C", isoHost.Path, "log", "-1", "--format=%B")
	if !strings.Contains(msgHost, "Co-authored-by: multica-agent <github@multica.ai>") {
		t.Fatalf("expected legacy agent trailer after host rollback, got:\n%s", msgHost)
	}
}

func TestCheckoutManagedBotCredentialHelperPathWithSpaces(t *testing.T) {
	identityTestEnvironment(t)
	f := newExistingCheckoutFixture(t, false)
	credSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mat_space_test" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "text/plain")
		_, _ = w.Write([]byte("username=x-access-token\npassword=ghs_space_ok\n"))
	}))
	defer credSrv.Close()

	spacedWorkDir := filepath.Join(t.TempDir(), "Jane Doe Workspace")
	if err := os.MkdirAll(spacedWorkDir, 0o755); err != nil {
		t.Fatal(err)
	}
	wt, err := f.cache.CreateWorktree(WorktreeParams{
		WorkspaceID:         "ws-1",
		RepoURL:             f.source,
		WorkDir:             spacedWorkDir,
		AgentName:           "Emacs",
		TaskID:              firstTaskID,
		CoAuthoredByEnabled: true,
		IsolatedGitMetadata: true,
		GitIdentity: &GitIdentityConfig{
			AuthorName:          "Emacs (Multica)",
			AuthorEmail:         "49699333+multica[bot]@users.noreply.github.com",
			CommitterName:       "multica[bot]",
			CommitterEmail:      "49699333+multica[bot]@users.noreply.github.com",
			DisableSigning:      true,
			RemoteHTTPSURL:      "https://github.com/acme/demo.git",
			CredentialHelperURL: credSrv.URL,
			CoAuthorTrailer:     CoAuthorTrailerNone,
		},
	})
	if err != nil {
		t.Fatalf("CreateWorktree with spaces: %v", err)
	}

	cmd := exec.Command("git", "-C", wt.Path, "credential", "fill")
	cmd.Env = append(os.Environ(), "MULTICA_TOKEN=mat_space_test", "GIT_TERMINAL_PROMPT=0")
	cmd.Stdin = strings.NewReader("protocol=https\nhost=github.com\npath=acme/demo.git\n\n")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git credential fill failed in spaced path: %v\noutput: %s", err, string(out))
	}
	if !strings.Contains(string(out), "password=ghs_space_ok") {
		t.Fatalf("expected bot token from credential helper, got:\n%s", string(out))
	}
}

// TestCheckoutManagedBotTriggererCoAuthorIndependentOfWorkspaceSwitch verifies
// MUL-11664: turning off the workspace's non-managed `multica-agent`
// Co-authored-by switch must NOT suppress the human triggerer's Co-authored-by
// trailer in Managed Bot checkouts (both linked worktrees and isolated
// checkouts), while sibling non-managed/host checkouts sharing the same bare
// cache still omit `multica-agent`.
func TestCheckoutManagedBotTriggererCoAuthorIndependentOfWorkspaceSwitch(t *testing.T) {
	identityTestEnvironment(t)
	f := newExistingCheckoutFixture(t, false)
	gitIdentityCommand(t, "config", "--global", "user.name", "Host Owner")
	gitIdentityCommand(t, "config", "--global", "user.email", "host@example.com")

	// Workspace has non-managed Co-authored-by disabled.
	if err := f.cache.WriteCoAuthoredByState("ws-1", false); err != nil {
		t.Fatalf("WriteCoAuthoredByState(false): %v", err)
	}

	// 1. Managed Bot linked worktree with CoAuthoredByEnabled=false still credits Alice.
	wtBot, err := f.cache.CreateWorktree(WorktreeParams{
		WorkspaceID:         "ws-1",
		RepoURL:             f.source,
		WorkDir:             t.TempDir(),
		AgentName:           "Lambda",
		TaskID:              firstTaskID,
		CoAuthoredByEnabled: false,
		GitIdentity: &GitIdentityConfig{
			AuthorName:      "Lambda (Multica)",
			AuthorEmail:     "280593070+multica-team[bot]@users.noreply.github.com",
			CommitterName:   "multica-team[bot]",
			CommitterEmail:  "280593070+multica-team[bot]@users.noreply.github.com",
			DisableSigning:  true,
			CoAuthorTrailer: "Co-authored-by: Alice <42+alice@users.noreply.github.com>",
		},
	})
	if err != nil {
		t.Fatalf("CreateWorktree bot: %v", err)
	}

	// 2. Sibling host-mode linked worktree on the SAME bare cache must NOT get
	// `multica-agent` and must NOT remove the shared hook needed by wtBot.
	wtHost, err := f.cache.CreateWorktree(WorktreeParams{
		WorkspaceID:         "ws-1",
		RepoURL:             f.source,
		WorkDir:             t.TempDir(),
		AgentName:           "HostAgent",
		TaskID:              secondTaskID,
		CoAuthoredByEnabled: false,
		GitIdentity:         nil,
	})
	if err != nil {
		t.Fatalf("CreateWorktree host: %v", err)
	}

	// Daemon workspace sync reconciles hooks with enabled=false — wtBot's hook must survive.
	if err := f.cache.ReconcileCoAuthoredByHooks("ws-1", false); err != nil {
		t.Fatalf("ReconcileCoAuthoredByHooks(false): %v", err)
	}

	gitIdentityCommand(t, "-C", wtBot.Path, "commit", "--allow-empty", "-m", "managed commit while toggle off")
	botMsg := gitIdentityCommand(t, "-C", wtBot.Path, "log", "-1", "--format=%B")
	if !strings.Contains(botMsg, "Co-authored-by: Alice <42+alice@users.noreply.github.com>") {
		t.Fatalf("Managed Bot commit lost triggerer co-author when workspace switch is off:\n%s", botMsg)
	}
	if strings.Contains(botMsg, "multica-agent") {
		t.Fatalf("Managed Bot commit unexpectedly included multica-agent:\n%s", botMsg)
	}

	gitIdentityCommand(t, "-C", wtHost.Path, "commit", "--allow-empty", "-m", "host commit while toggle off")
	hostMsg := gitIdentityCommand(t, "-C", wtHost.Path, "log", "-1", "--format=%B")
	if strings.Contains(hostMsg, "Co-authored-by:") {
		t.Fatalf("host commit unexpectedly included Co-authored-by while workspace switch is off:\n%s", hostMsg)
	}

	// 3. Toggling workspace switch back ON adds multica-agent to host worktree,
	// while Managed Bot worktree still credits ONLY Alice (never multica-agent).
	if err := f.cache.WriteCoAuthoredByState("ws-1", true); err != nil {
		t.Fatalf("WriteCoAuthoredByState(true): %v", err)
	}
	gitIdentityCommand(t, "-C", wtHost.Path, "commit", "--allow-empty", "-m", "host commit after toggle on")
	hostMsgOn := gitIdentityCommand(t, "-C", wtHost.Path, "log", "-1", "--format=%B")
	if !strings.Contains(hostMsgOn, "Co-authored-by: multica-agent <github@multica.ai>") {
		t.Fatalf("host commit missing multica-agent after toggle on:\n%s", hostMsgOn)
	}
	gitIdentityCommand(t, "-C", wtBot.Path, "commit", "--allow-empty", "-m", "managed commit after toggle on")
	botMsgOn := gitIdentityCommand(t, "-C", wtBot.Path, "log", "-1", "--format=%B")
	if !strings.Contains(botMsgOn, "Co-authored-by: Alice <42+alice@users.noreply.github.com>") || strings.Contains(botMsgOn, "multica-agent") {
		t.Fatalf("Managed Bot commit attribution drifted after toggle on:\n%s", botMsgOn)
	}

	// 4. Isolated Managed Bot checkout also keeps triggerer attribution when switch is off
	// and survives ReconcileCoAuthoredByHookInCheckout(false).
	if err := f.cache.WriteCoAuthoredByState("ws-1", false); err != nil {
		t.Fatalf("WriteCoAuthoredByState(false): %v", err)
	}
	isoBot, err := f.cache.CreateWorktree(WorktreeParams{
		WorkspaceID:         "ws-1",
		RepoURL:             f.source,
		WorkDir:             t.TempDir(),
		AgentName:           "Lambda",
		TaskID:              "33333333-3333-3333-3333-333333333333",
		CoAuthoredByEnabled: false,
		IsolatedGitMetadata: true,
		GitIdentity: &GitIdentityConfig{
			AuthorName:      "Lambda (Multica)",
			AuthorEmail:     "280593070+multica-team[bot]@users.noreply.github.com",
			CommitterName:   "multica-team[bot]",
			CommitterEmail:  "280593070+multica-team[bot]@users.noreply.github.com",
			DisableSigning:  true,
			CoAuthorTrailer: "Co-authored-by: Carol <carol@example.com>",
		},
	})
	if err != nil {
		t.Fatalf("CreateWorktree isolated bot: %v", err)
	}
	if err := f.cache.ReconcileCoAuthoredByHookInCheckout(isoBot.Path, "ws-1", false); err != nil {
		t.Fatalf("ReconcileCoAuthoredByHookInCheckout(false): %v", err)
	}
	gitIdentityCommand(t, "-C", isoBot.Path, "commit", "--allow-empty", "-m", "isolated managed commit while toggle off")
	isoMsg := gitIdentityCommand(t, "-C", isoBot.Path, "log", "-1", "--format=%B")
	if !strings.Contains(isoMsg, "Co-authored-by: Carol <carol@example.com>") || strings.Contains(isoMsg, "multica-agent") {
		t.Fatalf("isolated Managed Bot commit attribution failed while switch is off:\n%s", isoMsg)
	}

	// 5. Once the Managed Bot linked worktree is gone, ReconcileCoAuthoredByHooks(false)
	// removes the shared bare hook cleanly.
	if err := os.RemoveAll(wtBot.Path); err != nil {
		t.Fatalf("remove wtBot: %v", err)
	}
	if err := f.cache.ReconcileCoAuthoredByHooks("ws-1", false); err != nil {
		t.Fatalf("ReconcileCoAuthoredByHooks(false) after removal: %v", err)
	}
	hookPath := filepath.Join(f.cache.Lookup("ws-1", f.source), "hooks", "prepare-commit-msg")
	if _, err := os.Stat(hookPath); !os.IsNotExist(err) {
		t.Fatalf("expected shared hook to be removed once Managed Bot worktree is deleted, stat err=%v", err)
	}
}

// TestReconcileCoAuthoredByHooksUpgradesOldGatedHookForManagedBot verifies the
// in-place upgrade path from pre-MUL-11664 hooks (which checked STATE_FILE
// before multica-commit-trailer) when a workspace already has
// co_authored_by_enabled=false and an active Managed Bot checkout.
func TestReconcileCoAuthoredByHooksUpgradesOldGatedHookForManagedBot(t *testing.T) {
	identityTestEnvironment(t)
	f := newExistingCheckoutFixture(t, false)

	if err := f.cache.WriteCoAuthoredByState("ws-1", false); err != nil {
		t.Fatalf("WriteCoAuthoredByState(false): %v", err)
	}
	wtBot, err := f.cache.CreateWorktree(WorktreeParams{
		WorkspaceID:         "ws-1",
		RepoURL:             f.source,
		WorkDir:             t.TempDir(),
		AgentName:           "Emacs",
		TaskID:              firstTaskID,
		CoAuthoredByEnabled: false,
		GitIdentity: &GitIdentityConfig{
			AuthorName:      "Emacs (Multica)",
			AuthorEmail:     "280593070+multica-team[bot]@users.noreply.github.com",
			CommitterName:   "multica-team[bot]",
			CommitterEmail:  "280593070+multica-team[bot]@users.noreply.github.com",
			DisableSigning:  true,
			CoAuthorTrailer: "Co-authored-by: Alice <42+alice@users.noreply.github.com>",
		},
	})
	if err != nil {
		t.Fatalf("CreateWorktree bot: %v", err)
	}

	// Overwrite with the pre-MUL-11664 hook script where STATE_FILE=0 exits early.
	oldHook := fmt.Sprintf(`#!/bin/sh
# multica:prepare-commit-msg:co-authored-by
# Installed by the Multica daemon. Do not edit — it will be overwritten.
STATE_FILE=%s
if [ -f "$STATE_FILE" ]; then
  case "$(cat "$STATE_FILE" 2>/dev/null)" in
    0) exit 0 ;;
  esac
fi
exit 0
`, shellSingleQuoted(filepath.ToSlash(f.cache.CoAuthoredByStatePath("ws-1"))))
	hookPath := filepath.Join(f.cache.Lookup("ws-1", f.source), "hooks", "prepare-commit-msg")
	if err := os.WriteFile(hookPath, []byte(oldHook), 0o755); err != nil {
		t.Fatalf("seed pre-MUL-11664 hook: %v", err)
	}

	// Reconciling with enabled=false must upgrade (not delete) the hook in place.
	if err := f.cache.ReconcileCoAuthoredByHooks("ws-1", false); err != nil {
		t.Fatalf("ReconcileCoAuthoredByHooks(false): %v", err)
	}
	gitIdentityCommand(t, "-C", wtBot.Path, "commit", "--allow-empty", "-m", "after in-place hook upgrade")
	msg := gitIdentityCommand(t, "-C", wtBot.Path, "log", "-1", "--format=%B")
	if !strings.Contains(msg, "Co-authored-by: Alice <42+alice@users.noreply.github.com>") {
		t.Fatalf("expected upgraded hook to restore Alice co-author trailer:\n%s", msg)
	}
}

// TestCheckoutManagedBotPauseAndResumeRespectsMasterSwitch verifies Must-Fix #1
// (MUL-11664): pausing GitHub features (`github_enabled: false`) must stop
// Managed Bot triggerer Co-authored-by attribution immediately on both linked
// worktrees and isolated checkouts (before AND after hook reconciliation), and
// resuming (`github_enabled: true`) must restore triggerer attribution even
// while the non-managed `co_authored_by_enabled` switch stays off.
func TestCheckoutManagedBotPauseAndResumeRespectsMasterSwitch(t *testing.T) {
	identityTestEnvironment(t)
	f := newExistingCheckoutFixture(t, false)
	gitIdentityCommand(t, "config", "--global", "user.name", "Host Owner")
	gitIdentityCommand(t, "config", "--global", "user.email", "host@example.com")

	if err := f.cache.WriteGitHubEnabledState("ws-1", true); err != nil {
		t.Fatalf("WriteGitHubEnabledState(true): %v", err)
	}
	if err := f.cache.WriteCoAuthoredByState("ws-1", false); err != nil {
		t.Fatalf("WriteCoAuthoredByState(false): %v", err)
	}

	wtBot, err := f.cache.CreateWorktree(WorktreeParams{
		WorkspaceID:         "ws-1",
		RepoURL:             f.source,
		WorkDir:             t.TempDir(),
		AgentName:           "Lambda",
		TaskID:              firstTaskID,
		CoAuthoredByEnabled: false,
		GitIdentity: &GitIdentityConfig{
			AuthorName:      "Lambda (Multica)",
			AuthorEmail:     "280593070+multica-team[bot]@users.noreply.github.com",
			CommitterName:   "multica-team[bot]",
			CommitterEmail:  "280593070+multica-team[bot]@users.noreply.github.com",
			DisableSigning:  true,
			CoAuthorTrailer: "Co-authored-by: Alice <42+alice@users.noreply.github.com>",
		},
	})
	if err != nil {
		t.Fatalf("CreateWorktree linked bot: %v", err)
	}

	isoBot, err := f.cache.CreateWorktree(WorktreeParams{
		WorkspaceID:         "ws-1",
		RepoURL:             f.source,
		WorkDir:             t.TempDir(),
		AgentName:           "Lambda",
		TaskID:              secondTaskID,
		CoAuthoredByEnabled: false,
		IsolatedGitMetadata: true,
		GitIdentity: &GitIdentityConfig{
			AuthorName:      "Lambda (Multica)",
			AuthorEmail:     "280593070+multica-team[bot]@users.noreply.github.com",
			CommitterName:   "multica-team[bot]",
			CommitterEmail:  "280593070+multica-team[bot]@users.noreply.github.com",
			DisableSigning:  true,
			CoAuthorTrailer: "Co-authored-by: Alice <42+alice@users.noreply.github.com>",
		},
	})
	if err != nil {
		t.Fatalf("CreateWorktree isolated bot: %v", err)
	}

	wtHost, err := f.cache.CreateWorktree(WorktreeParams{
		WorkspaceID:         "ws-1",
		RepoURL:             f.source,
		WorkDir:             t.TempDir(),
		AgentName:           "HostAgent",
		TaskID:              "33333333-3333-3333-3333-333333333333",
		CoAuthoredByEnabled: false,
		GitIdentity:         nil,
	})
	if err != nil {
		t.Fatalf("CreateWorktree host: %v", err)
	}

	commitMsg := func(repoPath, title string) string {
		t.Helper()
		gitIdentityCommand(t, "-C", repoPath, "commit", "--allow-empty", "-m", title)
		return gitIdentityCommand(t, "-C", repoPath, "log", "-1", "--format=%B")
	}

	// Precondition: active workspace attributes Alice on both linked and isolated checkouts.
	if msg := commitMsg(wtBot.Path, "active linked"); !strings.Contains(msg, "Co-authored-by: Alice <42+alice@users.noreply.github.com>") {
		t.Fatalf("precondition linked bot missing Alice:\n%s", msg)
	}
	if msg := commitMsg(isoBot.Path, "active isolated"); !strings.Contains(msg, "Co-authored-by: Alice <42+alice@users.noreply.github.com>") {
		t.Fatalf("precondition isolated bot missing Alice:\n%s", msg)
	}

	// 1. Pause GitHub features: even BEFORE hook reconciliation removes hooks,
	// the state file gate stops Alice's email immediately.
	if err := f.cache.WriteGitHubEnabledState("ws-1", false); err != nil {
		t.Fatalf("WriteGitHubEnabledState(false): %v", err)
	}
	if msg := commitMsg(wtBot.Path, "paused linked before reconcile"); strings.Contains(msg, "Co-authored-by:") {
		t.Fatalf("paused linked bot still wrote Co-authored-by before reconcile:\n%s", msg)
	}
	if msg := commitMsg(isoBot.Path, "paused isolated before reconcile"); strings.Contains(msg, "Co-authored-by:") {
		t.Fatalf("paused isolated bot still wrote Co-authored-by before reconcile:\n%s", msg)
	}

	// Reconcile while paused also removes the daemon-installed hooks cleanly.
	if err := f.cache.ReconcileCoAuthoredByHooks("ws-1", false); err != nil {
		t.Fatalf("ReconcileCoAuthoredByHooks(paused): %v", err)
	}
	if err := f.cache.ReconcileCoAuthoredByHookInCheckout(isoBot.Path, "ws-1", false); err != nil {
		t.Fatalf("ReconcileCoAuthoredByHookInCheckout(paused): %v", err)
	}
	if msg := commitMsg(wtBot.Path, "paused linked after reconcile"); strings.Contains(msg, "Co-authored-by:") {
		t.Fatalf("paused linked bot still wrote Co-authored-by after reconcile:\n%s", msg)
	}
	if msg := commitMsg(isoBot.Path, "paused isolated after reconcile"); strings.Contains(msg, "Co-authored-by:") {
		t.Fatalf("paused isolated bot still wrote Co-authored-by after reconcile:\n%s", msg)
	}

	// 2. Resume GitHub features (while non-managed co_authored_by_enabled stays false):
	// reconciling restores Alice's attribution on both linked and isolated checkouts,
	// while the sibling host worktree still omits multica-agent.
	if err := f.cache.WriteGitHubEnabledState("ws-1", true); err != nil {
		t.Fatalf("WriteGitHubEnabledState(true): %v", err)
	}
	if err := f.cache.ReconcileCoAuthoredByHooks("ws-1", false); err != nil {
		t.Fatalf("ReconcileCoAuthoredByHooks(resumed): %v", err)
	}
	if err := f.cache.ReconcileCoAuthoredByHookInCheckout(isoBot.Path, "ws-1", false); err != nil {
		t.Fatalf("ReconcileCoAuthoredByHookInCheckout(resumed): %v", err)
	}
	if msg := commitMsg(wtBot.Path, "resumed linked"); !strings.Contains(msg, "Co-authored-by: Alice <42+alice@users.noreply.github.com>") {
		t.Fatalf("resumed linked bot failed to restore Alice:\n%s", msg)
	}
	if msg := commitMsg(isoBot.Path, "resumed isolated"); !strings.Contains(msg, "Co-authored-by: Alice <42+alice@users.noreply.github.com>") {
		t.Fatalf("resumed isolated bot failed to restore Alice:\n%s", msg)
	}
	if msg := commitMsg(wtHost.Path, "resumed host with brand switch off"); strings.Contains(msg, "Co-authored-by:") {
		t.Fatalf("resumed host worktree unexpectedly wrote Co-authored-by while brand switch is off:\n%s", msg)
	}
}

// TestCheckoutManagedBotPreservesUserPrepareCommitMsgHook verifies Must-Fix #3
// (MUL-11664): checkout hook installation shares the daemon ownership guard
// with reconciliation, so a pre-existing custom user `prepare-commit-msg` hook
// is never overwritten in Managed Bot mode (even when co_authored_by_enabled is off).
func TestCheckoutManagedBotPreservesUserPrepareCommitMsgHook(t *testing.T) {
	identityTestEnvironment(t)
	f := newExistingCheckoutFixture(t, false)

	const userHook = "#!/bin/sh\n# custom user prepare-commit-msg hook\nexit 0\n"
	bareHooksDir := filepath.Join(f.cache.Lookup("ws-1", f.source), "hooks")
	if err := os.MkdirAll(bareHooksDir, 0o755); err != nil {
		t.Fatalf("create bare hooks dir: %v", err)
	}
	bareHookPath := filepath.Join(bareHooksDir, "prepare-commit-msg")
	if err := os.WriteFile(bareHookPath, []byte(userHook), 0o755); err != nil {
		t.Fatalf("seed user bare hook: %v", err)
	}

	if err := f.cache.WriteCoAuthoredByState("ws-1", false); err != nil {
		t.Fatalf("WriteCoAuthoredByState(false): %v", err)
	}

	// Linked worktree Managed Bot checkout must leave the custom bare hook intact.
	if _, err := f.cache.CreateWorktree(WorktreeParams{
		WorkspaceID:         "ws-1",
		RepoURL:             f.source,
		WorkDir:             t.TempDir(),
		AgentName:           "Lambda",
		TaskID:              firstTaskID,
		CoAuthoredByEnabled: false,
		GitIdentity: &GitIdentityConfig{
			AuthorName:      "Lambda (Multica)",
			AuthorEmail:     "280593070+multica-team[bot]@users.noreply.github.com",
			CommitterName:   "multica-team[bot]",
			CommitterEmail:  "280593070+multica-team[bot]@users.noreply.github.com",
			DisableSigning:  true,
			CoAuthorTrailer: "Co-authored-by: Alice <42+alice@users.noreply.github.com>",
		},
	}); err != nil {
		t.Fatalf("CreateWorktree linked bot: %v", err)
	}
	gotBare, err := os.ReadFile(bareHookPath)
	if err != nil {
		t.Fatalf("read bare user hook: %v", err)
	}
	if string(gotBare) != userHook {
		t.Fatalf("Managed Bot checkout overwrote custom bare hook:\nwant: %q\ngot:  %q", userHook, string(gotBare))
	}

	// Isolated checkout reuse with a custom user hook must also preserve it.
	isoWorkDir := t.TempDir()
	iso, err := f.cache.CreateWorktree(WorktreeParams{
		WorkspaceID:         "ws-1",
		RepoURL:             f.source,
		WorkDir:             isoWorkDir,
		AgentName:           "Lambda",
		TaskID:              secondTaskID,
		CoAuthoredByEnabled: false,
		IsolatedGitMetadata: true,
	})
	if err != nil {
		t.Fatalf("CreateWorktree initial isolated: %v", err)
	}
	isoHookPath := filepath.Join(iso.Path, ".git", "hooks", "prepare-commit-msg")
	if err := os.MkdirAll(filepath.Dir(isoHookPath), 0o755); err != nil {
		t.Fatalf("create isolated hooks dir: %v", err)
	}
	if err := os.WriteFile(isoHookPath, []byte(userHook), 0o755); err != nil {
		t.Fatalf("seed user isolated hook: %v", err)
	}
	if _, err := f.cache.CreateWorktree(WorktreeParams{
		WorkspaceID:         "ws-1",
		RepoURL:             f.source,
		WorkDir:             isoWorkDir,
		AgentName:           "Lambda",
		TaskID:              secondTaskID,
		CoAuthoredByEnabled: false,
		IsolatedGitMetadata: true,
		GitIdentity: &GitIdentityConfig{
			AuthorName:      "Lambda (Multica)",
			AuthorEmail:     "280593070+multica-team[bot]@users.noreply.github.com",
			CommitterName:   "multica-team[bot]",
			CommitterEmail:  "280593070+multica-team[bot]@users.noreply.github.com",
			DisableSigning:  true,
			CoAuthorTrailer: "Co-authored-by: Alice <42+alice@users.noreply.github.com>",
		},
	}); err != nil {
		t.Fatalf("CreateWorktree reused isolated bot: %v", err)
	}
	gotIso, err := os.ReadFile(isoHookPath)
	if err != nil {
		t.Fatalf("read isolated user hook: %v", err)
	}
	if string(gotIso) != userHook {
		t.Fatalf("Managed Bot isolated checkout overwrote custom user hook:\nwant: %q\ngot:  %q", userHook, string(gotIso))
	}
}
