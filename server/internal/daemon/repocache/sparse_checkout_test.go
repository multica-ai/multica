package repocache

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func createMonorepoFixture(t *testing.T) string {
	t.Helper()
	src := t.TempDir()
	mustGit := func(args ...string) {
		t.Helper()
		full := append([]string{"-C", src}, args...)
		out, err := runGitCombinedOutput(full...)
		if err != nil {
			t.Fatalf("git %v failed: %s: %v", args, out, err)
		}
	}
	mustGit("init", "-b", "main")
	mustGit("config", "user.name", "Test")
	mustGit("config", "user.email", "test@example.com")

	files := map[string]string{
		"README.md":                  "# Monorepo\n",
		"services/api/main.go":       "package main\n",
		"services/billing/bill.go":   "package billing\n",
		"packages/shared/util.go":    "package shared\n",
		"apps/web/index.ts":          "export const web = true;\n",
		"apps/mobile/app.swift":      "let app = 1\n",
	}
	for rel, body := range files {
		full := filepath.Join(src, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	mustGit("add", ".")
	mustGit("commit", "-m", "initial monorepo")
	return src
}

func assertPathExists(t *testing.T, root, rel string, want bool) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(rel))
	_, err := os.Stat(full)
	exists := err == nil
	if exists != want {
		t.Fatalf("path %s exists = %v, want %v (err=%v)", rel, exists, want, err)
	}
}

func TestCreateWorktreeSparseCheckoutModesAndExpand(t *testing.T) {
	src := createMonorepoFixture(t)

	for _, mode := range []struct {
		name     string
		isolated bool
	}{
		{"linked", false},
		{"isolated", true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			cache := New(t.TempDir(), testLogger())
			if err := cache.Sync("ws-1", []RepoInfo{{URL: src}}); err != nil {
				t.Fatalf("Sync: %v", err)
			}

			// Create a sparse checkout for services/api + packages/shared.
			workDir := t.TempDir()
			res, err := cache.CreateWorktree(WorktreeParams{
				WorkspaceID:         "ws-1",
				RepoURL:             src,
				WorkDir:             workDir,
				AgentName:           "Agent",
				TaskID:              "01950000-0000-7000-8000-000000000001",
				IsolatedGitMetadata: mode.isolated,
				SparsePaths:         []string{"services/api/", "packages/shared", "services/api"},
			})
			if err != nil {
				t.Fatalf("CreateWorktree sparse: %v", err)
			}

			wantSparse := []string{"services/api", "packages/shared"}
			if !slices.Equal(res.SparsePaths, wantSparse) {
				t.Fatalf("SparsePaths = %v, want %v", res.SparsePaths, wantSparse)
			}
			assertPathExists(t, res.Path, "README.md", true)
			assertPathExists(t, res.Path, "services/api/main.go", true)
			assertPathExists(t, res.Path, "packages/shared/util.go", true)
			assertPathExists(t, res.Path, "services/billing/bill.go", false)
			assertPathExists(t, res.Path, "apps/web/index.ts", false)

			// Verify git status is clean (skip-worktree entries must not look deleted).
			statusOut, err := runGitOutput("-C", res.Path, "status", "--porcelain")
			if err != nil {
				t.Fatalf("git status: %v", err)
			}
			if strings.TrimSpace(string(statusOut)) != "" {
				t.Fatalf("expected clean git status, got %q", string(statusOut))
			}

			// Verify a sibling FULL checkout on the same bare cache still materializes everything.
			siblingRes, err := cache.CreateWorktree(WorktreeParams{
				WorkspaceID:         "ws-1",
				RepoURL:             src,
				WorkDir:             t.TempDir(),
				AgentName:           "Agent",
				TaskID:              "01950000-0000-7000-8000-000000000002",
				IsolatedGitMetadata: mode.isolated,
			})
			if err != nil {
				t.Fatalf("CreateWorktree sibling full: %v", err)
			}
			if len(siblingRes.SparsePaths) != 0 {
				t.Fatalf("sibling SparsePaths = %v, want empty", siblingRes.SparsePaths)
			}
			assertPathExists(t, siblingRes.Path, "apps/web/index.ts", true)
			assertPathExists(t, siblingRes.Path, "apps/mobile/app.swift", true)
			assertPathExists(t, siblingRes.Path, "services/billing/bill.go", true)

			// Dynamically expand the sparse checkout with `git sparse-checkout add`.
			if out, err := runGitCombinedOutput("-C", res.Path, "sparse-checkout", "add", "apps/web"); err != nil {
				t.Fatalf("git sparse-checkout add: %s: %v", out, err)
			}
			assertPathExists(t, res.Path, "apps/web/index.ts", true)
			assertPathExists(t, res.Path, "apps/mobile/app.swift", false)
		})
	}
}

func TestReuseCheckoutSparseTransitionsAndKeptPreservation(t *testing.T) {
	src := createMonorepoFixture(t)

	for _, mode := range []struct {
		name     string
		isolated bool
	}{
		{"linked", false},
		{"isolated", true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			cache := New(t.TempDir(), testLogger())
			if err := cache.Sync("ws-1", []RepoInfo{{URL: src}}); err != nil {
				t.Fatalf("Sync: %v", err)
			}
			workDir := t.TempDir()

			// 1. Start with a full checkout.
			res, err := cache.CreateWorktree(WorktreeParams{
				WorkspaceID:         "ws-1",
				RepoURL:             src,
				WorkDir:             workDir,
				AgentName:           "Agent",
				TaskID:              "01950000-0000-7000-8000-000000000010",
				IsolatedGitMetadata: mode.isolated,
			})
			if err != nil {
				t.Fatalf("full checkout: %v", err)
			}
			assertPathExists(t, res.Path, "apps/web/index.ts", true)
			assertPathExists(t, res.Path, "services/api/main.go", true)

			// 2. Reuse (clean) transitioning Full -> Sparse.
			res, err = cache.CreateWorktree(WorktreeParams{
				WorkspaceID:         "ws-1",
				RepoURL:             src,
				WorkDir:             workDir,
				AgentName:           "Agent",
				TaskID:              "01950000-0000-7000-8000-000000000011",
				IsolatedGitMetadata: mode.isolated,
				SparsePaths:         []string{"services/api"},
			})
			if err != nil {
				t.Fatalf("full->sparse reuse: %v", err)
			}
			if res.Kept != "" {
				t.Fatalf("expected reset reuse, got Kept=%q", res.Kept)
			}
			if !slices.Equal(res.SparsePaths, []string{"services/api"}) {
				t.Fatalf("SparsePaths = %v, want [services/api]", res.SparsePaths)
			}
			assertPathExists(t, res.Path, "services/api/main.go", true)
			assertPathExists(t, res.Path, "apps/web/index.ts", false)

			// 3. Agent expands with `sparse-checkout add` and makes a local edit.
			if out, err := runGitCombinedOutput("-C", res.Path, "sparse-checkout", "add", "apps/web"); err != nil {
				t.Fatalf("sparse-checkout add: %s: %v", out, err)
			}
			dirtyFile := filepath.Join(res.Path, "apps", "web", "dirty.txt")
			if err := os.WriteFile(dirtyFile, []byte("wip\n"), 0o644); err != nil {
				t.Fatal(err)
			}

			// Re-running checkout without --fresh must KEEP local work AND preserve
			// the expanded sparse paths without shrinking or disabling sparse mode.
			kept, err := cache.CreateWorktree(WorktreeParams{
				WorkspaceID:         "ws-1",
				RepoURL:             src,
				WorkDir:             workDir,
				AgentName:           "Agent",
				TaskID:              "01950000-0000-7000-8000-000000000012",
				IsolatedGitMetadata: mode.isolated,
				SparsePaths:         []string{"services/billing"},
			})
			if err != nil {
				t.Fatalf("kept sparse reuse: %v", err)
			}
			if kept.Kept != KeptLocalWork {
				t.Fatalf("Kept = %q, want %q", kept.Kept, KeptLocalWork)
			}
			assertPathExists(t, kept.Path, "apps/web/dirty.txt", true)
			assertPathExists(t, kept.Path, "services/api/main.go", true)
			assertPathExists(t, kept.Path, "services/billing/bill.go", false)
			gotKeptSparse := append([]string(nil), kept.SparsePaths...)
			slices.Sort(gotKeptSparse)
			if !slices.Equal(gotKeptSparse, []string{"apps/web", "services/api"}) {
				t.Fatalf("kept SparsePaths = %v, want [apps/web services/api]", gotKeptSparse)
			}

			// 4. --fresh transitions Sparse -> Changed Sparse paths.
			res, err = cache.CreateWorktree(WorktreeParams{
				WorkspaceID:         "ws-1",
				RepoURL:             src,
				WorkDir:             workDir,
				AgentName:           "Agent",
				TaskID:              "01950000-0000-7000-8000-000000000013",
				IsolatedGitMetadata: mode.isolated,
				Fresh:               true,
				SparsePaths:         []string{"services/billing"},
			})
			if err != nil {
				t.Fatalf("sparse->sparse fresh: %v", err)
			}
			if !slices.Equal(res.SparsePaths, []string{"services/billing"}) {
				t.Fatalf("SparsePaths = %v, want [services/billing]", res.SparsePaths)
			}
			assertPathExists(t, res.Path, "services/billing/bill.go", true)
			assertPathExists(t, res.Path, "services/api/main.go", false)
			assertPathExists(t, res.Path, "apps/web/index.ts", false)

			// 5. Reuse (clean) transitions Sparse -> Full.
			res, err = cache.CreateWorktree(WorktreeParams{
				WorkspaceID:         "ws-1",
				RepoURL:             src,
				WorkDir:             workDir,
				AgentName:           "Agent",
				TaskID:              "01950000-0000-7000-8000-000000000014",
				IsolatedGitMetadata: mode.isolated,
			})
			if err != nil {
				t.Fatalf("sparse->full reuse: %v", err)
			}
			if len(res.SparsePaths) != 0 {
				t.Fatalf("SparsePaths = %v, want empty", res.SparsePaths)
			}
			assertPathExists(t, res.Path, "services/api/main.go", true)
			assertPathExists(t, res.Path, "services/billing/bill.go", true)
			assertPathExists(t, res.Path, "apps/web/index.ts", true)
			assertPathExists(t, res.Path, "apps/mobile/app.swift", true)
		})
	}
}

func TestCreateWorktreeSparseInvalidPathsRejected(t *testing.T) {
	src := createMonorepoFixture(t)
	cache := New(t.TempDir(), testLogger())
	if err := cache.Sync("ws-1", []RepoInfo{{URL: src}}); err != nil {
		t.Fatalf("Sync: %v", err)
	}

	for _, bad := range []string{"/etc/passwd", "../escape", "services/../api", ".git", "pkg/.git", ""} {
		workDir := t.TempDir()
		_, err := cache.CreateWorktree(WorktreeParams{
			WorkspaceID: "ws-1",
			RepoURL:     src,
			WorkDir:     workDir,
			AgentName:   "Agent",
			TaskID:      "01950000-0000-7000-8000-000000000020",
			SparsePaths: []string{bad},
		})
		if !errors.Is(err, ErrInvalidSparsePath) {
			t.Fatalf("bad path %q: err = %v, want ErrInvalidSparsePath", bad, err)
		}
		entries, _ := os.ReadDir(workDir)
		if len(entries) != 0 {
			t.Fatalf("bad path %q left files in workDir: %v", bad, entries)
		}
	}
}

func TestCreateWorktreeSparseMidFailureRollsBack(t *testing.T) {
	src := createMonorepoFixture(t)

	for _, mode := range []struct {
		name     string
		isolated bool
	}{
		{"linked", false},
		{"isolated", true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			cache := New(t.TempDir(), testLogger())
			if err := cache.Sync("ws-1", []RepoInfo{{URL: src}}); err != nil {
				t.Fatalf("Sync: %v", err)
			}
			barePath := cache.Lookup("ws-1", src)
			workDir := t.TempDir()

			prevApplier := sparseCheckoutApplier
			injectedErr := errors.New("simulated sparse-checkout failure")
			sparseCheckoutApplier = func(context.Context, string, []string) error {
				return injectedErr
			}
			t.Cleanup(func() { sparseCheckoutApplier = prevApplier })

			taskID := "01950000-0000-7000-8000-000000000030"
			_, err := cache.CreateWorktree(WorktreeParams{
				WorkspaceID:         "ws-1",
				RepoURL:             src,
				WorkDir:             workDir,
				AgentName:           "Agent",
				TaskID:              taskID,
				IsolatedGitMetadata: mode.isolated,
				SparsePaths:         []string{"services/api"},
			})
			if !errors.Is(err, injectedErr) {
				t.Fatalf("err = %v, want wrapped %v", err, injectedErr)
			}

			// Target worktree directory must be completely cleaned up.
			worktreePath := filepath.Join(workDir, repoNameFromURL(src))
			if _, statErr := os.Stat(worktreePath); !os.IsNotExist(statErr) {
				t.Fatalf("partial worktree %s was not cleaned up (statErr=%v)", worktreePath, statErr)
			}

			if !mode.isolated {
				// No leaked worktree registration or temporary branch in bare cache.
				adminDirs, _ := filepath.Glob(filepath.Join(barePath, "worktrees", "*"))
				if len(adminDirs) != 0 {
					t.Fatalf("leaked worktree admin dirs: %v", adminDirs)
				}
				branchName := "agent/agent/" + taskKey(taskID)
				if gitRefExistsContext(context.Background(), barePath, "refs/heads/"+branchName) {
					t.Fatalf("temporary branch %s was not rolled back", branchName)
				}
			}
		})
	}
}

func TestLinkedSparseToIsolatedMigration(t *testing.T) {
	src := createMonorepoFixture(t)
	cache := New(t.TempDir(), testLogger())
	if err := cache.Sync("ws-1", []RepoInfo{{URL: src}}); err != nil {
		t.Fatalf("Sync: %v", err)
	}
	workDir := t.TempDir()

	// Create a linked sparse worktree first.
	linked, err := cache.CreateWorktree(WorktreeParams{
		WorkspaceID: "ws-1",
		RepoURL:     src,
		WorkDir:     workDir,
		AgentName:   "Agent",
		TaskID:      "01950000-0000-7000-8000-000000000040",
		SparsePaths: []string{"services/api"},
	})
	if err != nil {
		t.Fatalf("linked sparse checkout: %v", err)
	}
	// Make it dirty so an isolated checkout without --fresh keeps the linked worktree
	// and reports its active sparse paths.
	if err := os.WriteFile(filepath.Join(linked.Path, "services", "api", "wip.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	kept, err := cache.CreateWorktree(WorktreeParams{
		WorkspaceID:         "ws-1",
		RepoURL:             src,
		WorkDir:             workDir,
		AgentName:           "Agent",
		TaskID:              "01950000-0000-7000-8000-000000000041",
		IsolatedGitMetadata: true,
		SparsePaths:         []string{"apps/web"},
	})
	if err != nil {
		t.Fatalf("kept linked->isolated: %v", err)
	}
	if kept.Kept != KeptLocalWork {
		t.Fatalf("Kept = %q, want %q", kept.Kept, KeptLocalWork)
	}
	if !slices.Equal(kept.SparsePaths, []string{"services/api"}) {
		t.Fatalf("kept SparsePaths = %v, want [services/api]", kept.SparsePaths)
	}

	// With --fresh, migrate to an isolated sparse checkout with the new sparse paths.
	migrated, err := cache.CreateWorktree(WorktreeParams{
		WorkspaceID:         "ws-1",
		RepoURL:             src,
		WorkDir:             workDir,
		AgentName:           "Agent",
		TaskID:              "01950000-0000-7000-8000-000000000042",
		IsolatedGitMetadata: true,
		Fresh:               true,
		SparsePaths:         []string{"apps/web"},
	})
	if err != nil {
		t.Fatalf("fresh linked->isolated sparse: %v", err)
	}
	if !isIsolatedCheckout(migrated.Path) {
		t.Fatalf("expected isolated checkout at %s", migrated.Path)
	}
	if !slices.Equal(migrated.SparsePaths, []string{"apps/web"}) {
		t.Fatalf("migrated SparsePaths = %v, want [apps/web]", migrated.SparsePaths)
	}
	assertPathExists(t, migrated.Path, "apps/web/index.ts", true)
	assertPathExists(t, migrated.Path, "services/api/main.go", false)
}

func TestKeptCheckoutPreservesSparseOrFullState(t *testing.T) {
	src := createMonorepoFixture(t)

	for _, mode := range []struct {
		name     string
		isolated bool
	}{
		{"linked", false},
		{"isolated", true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			cache := New(t.TempDir(), testLogger())
			if err := cache.Sync("ws-1", []RepoInfo{{URL: src}}); err != nil {
				t.Fatalf("Sync: %v", err)
			}
			workDir := t.TempDir()
			const taskID = "01950000-0000-7000-8000-000000000050"

			// 1. Initial sparse checkout on this task's branch.
			res, err := cache.CreateWorktree(WorktreeParams{
				WorkspaceID:         "ws-1",
				RepoURL:             src,
				WorkDir:             workDir,
				AgentName:           "Agent",
				TaskID:              taskID,
				IsolatedGitMetadata: mode.isolated,
				SparsePaths:         []string{"services/api"},
			})
			if err != nil {
				t.Fatalf("initial sparse checkout: %v", err)
			}
			assertPathExists(t, res.Path, "services/api/main.go", true)
			assertPathExists(t, res.Path, "apps/web/index.ts", false)

			// 2. Kept sparse: re-running on the same task branch with --no-sparse
			// (empty SparsePaths) keeps the checkout and leaves it sparse.
			keptSparse, err := cache.CreateWorktree(WorktreeParams{
				WorkspaceID:         "ws-1",
				RepoURL:             src,
				WorkDir:             workDir,
				AgentName:           "Agent",
				TaskID:              taskID,
				IsolatedGitMetadata: mode.isolated,
			})
			if err != nil {
				t.Fatalf("kept sparse with --no-sparse: %v", err)
			}
			if keptSparse.Kept != KeptTaskBranch {
				t.Fatalf("Kept = %q, want %q", keptSparse.Kept, KeptTaskBranch)
			}
			if !slices.Equal(keptSparse.SparsePaths, []string{"services/api"}) {
				t.Fatalf("keptSparse.SparsePaths = %v, want [services/api]", keptSparse.SparsePaths)
			}
			assertPathExists(t, keptSparse.Path, "services/api/main.go", true)
			assertPathExists(t, keptSparse.Path, "apps/web/index.ts", false)

			// 3. Kept full: after disabling sparse checkout in place, re-running
			// on the same task branch with default sparse paths configured keeps
			// the checkout full instead of re-enabling sparse mode.
			if out, err := runGitCombinedOutput("-C", keptSparse.Path, "sparse-checkout", "disable"); err != nil {
				t.Fatalf("git sparse-checkout disable: %s: %v", out, err)
			}
			assertPathExists(t, keptSparse.Path, "apps/web/index.ts", true)

			keptFull, err := cache.CreateWorktree(WorktreeParams{
				WorkspaceID:         "ws-1",
				RepoURL:             src,
				WorkDir:             workDir,
				AgentName:           "Agent",
				TaskID:              taskID,
				IsolatedGitMetadata: mode.isolated,
				SparsePaths:         []string{"services/api"},
			})
			if err != nil {
				t.Fatalf("kept full after sparse-checkout disable: %v", err)
			}
			if keptFull.Kept != KeptTaskBranch {
				t.Fatalf("Kept = %q, want %q", keptFull.Kept, KeptTaskBranch)
			}
			if len(keptFull.SparsePaths) != 0 {
				t.Fatalf("keptFull.SparsePaths = %v, want empty", keptFull.SparsePaths)
			}
			assertPathExists(t, keptFull.Path, "services/api/main.go", true)
			assertPathExists(t, keptFull.Path, "apps/web/index.ts", true)
			assertPathExists(t, keptFull.Path, "apps/mobile/app.swift", true)

			// 4. Recreated (--fresh): sparse paths apply when recreating, and
			// --fresh --no-sparse (empty SparsePaths) recreates a full checkout.
			recreatedSparse, err := cache.CreateWorktree(WorktreeParams{
				WorkspaceID:         "ws-1",
				RepoURL:             src,
				WorkDir:             workDir,
				AgentName:           "Agent",
				TaskID:              "01950000-0000-7000-8000-000000000051",
				IsolatedGitMetadata: mode.isolated,
				Fresh:               true,
				SparsePaths:         []string{"services/api"},
			})
			if err != nil {
				t.Fatalf("recreated sparse with --fresh: %v", err)
			}
			if recreatedSparse.Kept != "" {
				t.Fatalf("recreatedSparse.Kept = %q, want empty", recreatedSparse.Kept)
			}
			if !slices.Equal(recreatedSparse.SparsePaths, []string{"services/api"}) {
				t.Fatalf("recreatedSparse.SparsePaths = %v, want [services/api]", recreatedSparse.SparsePaths)
			}
			assertPathExists(t, recreatedSparse.Path, "apps/web/index.ts", false)

			recreatedFull, err := cache.CreateWorktree(WorktreeParams{
				WorkspaceID:         "ws-1",
				RepoURL:             src,
				WorkDir:             workDir,
				AgentName:           "Agent",
				TaskID:              "01950000-0000-7000-8000-000000000052",
				IsolatedGitMetadata: mode.isolated,
				Fresh:               true,
			})
			if err != nil {
				t.Fatalf("recreated full with --fresh --no-sparse: %v", err)
			}
			if recreatedFull.Kept != "" {
				t.Fatalf("recreatedFull.Kept = %q, want empty", recreatedFull.Kept)
			}
			if len(recreatedFull.SparsePaths) != 0 {
				t.Fatalf("recreatedFull.SparsePaths = %v, want empty", recreatedFull.SparsePaths)
			}
			assertPathExists(t, recreatedFull.Path, "services/api/main.go", true)
			assertPathExists(t, recreatedFull.Path, "apps/web/index.ts", true)
			assertPathExists(t, recreatedFull.Path, "apps/mobile/app.swift", true)
		})
	}
}
