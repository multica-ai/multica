package worktreemat

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func initTestGitRepo(t *testing.T, dir string) {
	t.Helper()
	runGit := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("node_modules/\n.cache/\n.env.local\nbig_dir/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "tracked.txt"), []byte("tracked\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit("add", ".gitignore", "tracked.txt")
	runGit("commit", "-m", "initial")
}

func TestNormalizeRelativePath(t *testing.T) {
	valid := map[string]string{
		"node_modules":     "node_modules",
		"node_modules/":    "node_modules",
		".cache/turbo":     ".cache/turbo",
		"apps\\web\\.next": "apps/web/.next",
		"  .env.local  ":   ".env.local",
	}
	for in, want := range valid {
		got, ok := NormalizeRelativePath(in)
		if !ok || got != want {
			t.Errorf("NormalizeRelativePath(%q) = (%q, %v), want (%q, true)", in, got, ok, want)
		}
	}

	invalid := []string{
		"",
		"   ",
		".",
		"..",
		"../secret",
		"a/../b",
		"/etc/passwd",
		"\\windows\\system32",
		"C:/Users/foo",
		".git",
		".git/config",
		"sub/.git/hooks",
		"bad\x00path",
	}
	for _, in := range invalid {
		if got, ok := NormalizeRelativePath(in); ok {
			t.Errorf("NormalizeRelativePath(%q) = (%q, true), want rejected", in, got)
		}
	}
}

func TestLoadConfigMergesTomlAndWorktreeInclude(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".multica"), 0o755); err != nil {
		t.Fatal(err)
	}
	tomlContent := `
cow = ["node_modules", ".env.local", "../escape", ".git/config"]
shared = [".cache/turbo", "node_modules"]

[copy_budget]
max_bytes = 1048576
max_entries = 123
`
	if err := os.WriteFile(filepath.Join(dir, ".multica", "worktree.toml"), []byte(tomlContent), 0o644); err != nil {
		t.Fatal(err)
	}
	includeContent := `
# comment
.venv
.env.local
!negated
glob*
`
	if err := os.WriteFile(filepath.Join(dir, ".worktreeinclude"), []byte(includeContent), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadConfig(dir)
	if err != nil {
		t.Fatalf("LoadConfig failed: %v", err)
	}
	if len(cfg.Shared) != 2 || cfg.Shared[0] != ".cache/turbo" || cfg.Shared[1] != "node_modules" {
		t.Fatalf("unexpected Shared: %v", cfg.Shared)
	}
	// node_modules should be deduplicated out of Cow because Shared takes precedence.
	if len(cfg.Cow) != 2 || cfg.Cow[0] != ".env.local" || cfg.Cow[1] != ".venv" {
		t.Fatalf("unexpected Cow: %v", cfg.Cow)
	}
	b := cfg.EffectiveCopyBudget()
	if b.MaxBytes != 1048576 || b.MaxEntries != 123 {
		t.Fatalf("unexpected budget: %+v", b)
	}
}

func TestMaterializeCoWSymlinkGitignoreAndSafeUnlink(t *testing.T) {
	srcRepo := filepath.Join(t.TempDir(), "main-repo")
	initTestGitRepo(t, srcRepo)

	// Populate gitignored files/dirs in source repo.
	if err := os.MkdirAll(filepath.Join(srcRepo, "node_modules", "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcRepo, "node_modules", "pkg", "index.js"), []byte("module.exports = 1;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(srcRepo, ".cache", "turbo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcRepo, ".cache", "turbo", "artifact.bin"), []byte("cached-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcRepo, ".env.local"), []byte("FOO=bar\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Non-ignored untracked file must be rejected.
	if err := os.WriteFile(filepath.Join(srcRepo, "unignored.txt"), []byte("nope\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Create a real git worktree from srcRepo.
	wtDir := filepath.Join(t.TempDir(), "wt-1")
	cmd := exec.Command("git", "-C", srcRepo, "worktree", "add", "-b", "test-wt", wtDir, "HEAD")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add failed: %v\n%s", err, out)
	}
	defer func() {
		_, _ = UnlinkMaterializedLinks(wtDir)
		_ = exec.Command("git", "-C", srcRepo, "worktree", "remove", "--force", wtDir).Run()
	}()

	// Write worktree.toml inside worktree.
	if err := os.MkdirAll(filepath.Join(wtDir, ".multica"), 0o755); err != nil {
		t.Fatal(err)
	}
	tomlCfg := `
cow = ["node_modules", ".env.local", "tracked.txt", "unignored.txt"]
shared = [".cache/turbo"]
`
	if err := os.WriteFile(filepath.Join(wtDir, ".multica", "worktree.toml"), []byte(tomlCfg), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := Materialize(context.Background(), MaterializeOptions{
		WorktreeDir:     wtDir,
		CowSourceDir:    srcRepo,
		SharedSourceDir: srcRepo,
	})
	if err != nil {
		t.Fatalf("Materialize failed: %v", err)
	}

	// Shared link must be created.
	if len(res.Linked) != 1 || res.Linked[0] != ".cache/turbo" {
		t.Fatalf("expected .cache/turbo linked, got %+v", res)
	}
	// On macOS APFS, node_modules and .env.local should clone via clonefile;
	// elsewhere they fall back to bounded copy.
	materializedCow := append(append([]string{}, res.Cloned...), res.Copied...)
	if len(materializedCow) != 2 {
		t.Fatalf("expected 2 cow paths materialized, got %+v", res)
	}
	if runtime.GOOS == "darwin" && len(res.Cloned) != 2 {
		t.Logf("note: darwin test volume did not support clonefile (fell back to copy): %+v", res)
	}

	// Tracked and unignored files must be skipped.
	if len(res.Skipped) != 2 {
		t.Fatalf("expected tracked.txt & unignored.txt skipped, got %+v", res.Skipped)
	}

	// Verify CoW write isolation: mutating .env.local in worktree must not alter srcRepo.
	if err := os.WriteFile(filepath.Join(wtDir, ".env.local"), []byte("FOO=mutated\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	srcEnv, err := os.ReadFile(filepath.Join(srcRepo, ".env.local"))
	if err != nil || string(srcEnv) != "FOO=bar\n" {
		t.Fatalf("source .env.local was mutated or unreadable: %q, err=%v", string(srcEnv), err)
	}

	// Verify UnlinkMaterializedLinks removes ONLY the symlink and preserves source target & regular files.
	unlinked, err := UnlinkMaterializedLinks(wtDir)
	if err != nil {
		t.Fatalf("UnlinkMaterializedLinks failed: %v", err)
	}
	if unlinked != 1 {
		t.Fatalf("expected 1 unlinked entry, got %d", unlinked)
	}
	if _, err := os.Lstat(filepath.Join(wtDir, ".cache", "turbo")); !os.IsNotExist(err) {
		t.Fatalf("expected symlink removed from worktree, err=%v", err)
	}
	if data, err := os.ReadFile(filepath.Join(srcRepo, ".cache", "turbo", "artifact.bin")); err != nil || string(data) != "cached-data" {
		t.Fatalf("source shared directory was damaged: %q, err=%v", string(data), err)
	}
	// Regular materialized file remains untouched by UnlinkMaterializedLinks.
	if _, err := os.Stat(filepath.Join(wtDir, ".env.local")); err != nil {
		t.Fatalf("expected regular .env.local preserved, err=%v", err)
	}
}

func TestMaterializeCopyBudgetEnforced(t *testing.T) {
	srcRepo := filepath.Join(t.TempDir(), "src")
	initTestGitRepo(t, srcRepo)

	if err := os.MkdirAll(filepath.Join(srcRepo, "big_dir"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcRepo, "big_dir", "blob.bin"), make([]byte, 4096), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcRepo, ".env.local"), []byte("OK=1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	wtDir := filepath.Join(t.TempDir(), "wt-budget")
	cmd := exec.Command("git", "-C", srcRepo, "worktree", "add", "-b", "test-budget", wtDir, "HEAD")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add failed: %v\n%s", err, out)
	}
	defer func() {
		_ = exec.Command("git", "-C", srcRepo, "worktree", "remove", "--force", wtDir).Run()
	}()

	if err := os.MkdirAll(filepath.Join(wtDir, ".multica"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Set tiny byte budget so big_dir exceeds it while .env.local still succeeds.
	tomlCfg := `
cow = ["big_dir", ".env.local"]
[copy_budget]
max_bytes = 512
max_entries = 100
`
	if err := os.WriteFile(filepath.Join(wtDir, ".multica", "worktree.toml"), []byte(tomlCfg), 0o644); err != nil {
		t.Fatal(err)
	}

	res, err := Materialize(context.Background(), MaterializeOptions{
		WorktreeDir:  wtDir,
		CowSourceDir: srcRepo,
		DisableCoW:   true,
	})
	if err != nil {
		t.Fatalf("Materialize failed: %v", err)
	}
	if len(res.BudgetExceeded) != 1 || res.BudgetExceeded[0] != "big_dir" {
		t.Fatalf("expected big_dir in BudgetExceeded, got %+v", res)
	}
	// Partial destination for big_dir must be cleaned up.
	if _, err := os.Lstat(filepath.Join(wtDir, "big_dir")); !os.IsNotExist(err) {
		t.Fatalf("expected partial big_dir removed, err=%v", err)
	}
	// Subsequent small entry must still succeed.
	if len(res.Copied) != 1 || res.Copied[0] != ".env.local" {
		t.Fatalf("expected .env.local copied, got %+v", res)
	}
}

func TestFindSiblingDonorMatchesLockfile(t *testing.T) {
	wsRoot := t.TempDir()
	wsID := "a05b0e10-ee7a-4603-a72d-a548b2390cb2"
	wsDir := filepath.Join(wsRoot, "multica-ai-a548b2390cb2")

	makeRepo := func(taskName, lockContent string, withDeps bool) string {
		repoDir := filepath.Join(wsDir, taskName, "workdir", "multica")
		if err := os.MkdirAll(filepath.Join(repoDir, ".git"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(repoDir, "pnpm-lock.yaml"), []byte(lockContent), 0o644); err != nil {
			t.Fatal(err)
		}
		if withDeps {
			if err := os.MkdirAll(filepath.Join(repoDir, "node_modules"), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		return repoDir
	}

	olderMatch := makeRepo("task-old-match", "lock-v1", true)
	newerMismatch := makeRepo("task-new-mismatch", "lock-v2", true)
	dest := makeRepo("task-dest", "lock-v1", false)

	// Make mismatch strictly newer to ensure lockfile match wins over recency.
	now := time.Now()
	_ = os.Chtimes(olderMatch, now.Add(-2*time.Hour), now.Add(-2*time.Hour))
	_ = os.Chtimes(newerMismatch, now.Add(-1*time.Minute), now.Add(-1*time.Minute))

	got := FindSiblingDonor(wsRoot, wsID, "multica", dest, []string{"node_modules"})
	if got != olderMatch {
		t.Fatalf("FindSiblingDonor() = %q, want %q", got, olderMatch)
	}
}

func TestUnlinkRecordedLinksLegacyAndReplacement(t *testing.T) {
	root, legacy := t.TempDir(), t.TempDir()
	initTestGitRepo(t, root)
	for _, rel := range []string{"node_modules", ".cache"} {
		if err := os.Mkdir(filepath.Join(legacy, rel), 0700); err != nil {
			t.Fatal(err)
		}
	}
	dst := filepath.Join(root, "node_modules")
	if err := createSharedLink(filepath.Join(legacy, "node_modules"), dst, true); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	if err := createSharedLink(other, filepath.Join(root, ".cache"), true); err != nil {
		t.Fatal(err)
	}
	if err := writeLinksManifest(t.Context(), root, linksManifest{Paths: []string{"node_modules", ".cache"}}); err != nil {
		t.Fatal(err)
	}
	if err := UnlinkRecordedLinks(t.Context(), root, legacy); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(dst); !os.IsNotExist(err) {
		t.Fatal("stale pre-partition link")
	}
	if _, err := os.Readlink(filepath.Join(root, ".cache")); err != nil {
		t.Fatal("user replacement removed")
	}
	if _, err := os.Stat(filepath.Join(legacy, "node_modules")); err != nil {
		t.Fatal("legacy target removed")
	}
}

func TestSharedSourceRequiresIgnoredUntrackedDirectory(t *testing.T) {
	root := t.TempDir()
	initTestGitRepo(t, root)
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte("tracked.txt\nnode_modules/\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "tracked.txt")); err != nil {
		t.Fatal(err)
	}
	var calls []string
	_, err := Materialize(t.Context(), MaterializeOptions{WorktreeDir: root, Config: &Config{Shared: []string{"tracked.txt", "readme", "node_modules"}}, SharedSource: func(rel string) string { calls = append(calls, rel); return "" }})
	if err != nil || len(calls) != 1 || calls[0] != "node_modules" {
		t.Fatalf("source callbacks = %v, err=%v", calls, err)
	}
}
