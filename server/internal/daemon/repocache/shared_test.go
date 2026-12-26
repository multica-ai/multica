package repocache

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/worktreemat"
	"github.com/multica-ai/multica/server/internal/util"
)

func sharedWrite(t *testing.T, root, path, value string) {
	t.Helper()
	full := filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(value), 0644); err != nil {
		t.Fatal(err)
	}
}

func sharedFixture(t *testing.T) (*Cache, WorktreeParams, string) {
	t.Helper()
	src := createMonorepoFixture(t)
	sharedWrite(t, src, ".gitignore", "deps\nextra\n")
	sharedWrite(t, src, "yarn.lock", "v1")
	runGitAuthored(t, src, "add", ".")
	runGitAuthored(t, src, "commit", "-m", "lock")
	runGitAuthored(t, src, "branch", "release/v1")
	cache := New(t.TempDir(), testLogger())
	if err := cache.Sync("ws", []RepoInfo{{URL: src}}); err != nil {
		t.Fatal(err)
	}
	params := WorktreeParams{WorkspaceID: "ws", RepoURL: src, AgentName: "test", WorktreeShared: &util.WorktreeShared{Paths: []string{"deps"}}}
	return cache, params, cache.Lookup("ws", src)
}

func sharedCheckout(t *testing.T, c *Cache, p WorktreeParams, id int) *WorktreeResult {
	t.Helper()
	p.TaskID = fmt.Sprintf("task-%08d", id)
	if p.WorkDir == "" {
		p.WorkDir = t.TempDir()
	}
	res, err := c.CreateWorktree(p)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func sharedTarget(t *testing.T, root string) string {
	t.Helper()
	dst := filepath.Join(root, "deps")
	if _, err := os.Readlink(dst); err != nil {
		t.Fatalf("expected link: %v", err)
	}
	target, err := filepath.EvalSymlinks(dst)
	if err != nil {
		t.Fatal(err)
	}
	return target
}

func TestSharedRefCheckout(t *testing.T) {
	for _, isolated := range []bool{false, true} {
		t.Run(fmt.Sprintf("isolated=%t", isolated), func(t *testing.T) {
			c, p, _ := sharedFixture(t)
			p.IsolatedGitMetadata = isolated
			cold := sharedCheckout(t, c, p, 1)
			assertPathExists(t, cold.Path, "deps", false)
			sharedWrite(t, cold.Path, "deps/pkg", "main")
			p.Ref = "main"
			warm := sharedCheckout(t, c, p, 2)
			target := sharedTarget(t, warm.Path)
			p.Ref = ""
			again := sharedCheckout(t, c, p, 3)
			if target != sharedTarget(t, again.Path) {
				t.Fatal("explicit and resolved main diverged")
			}
			p.Ref = "release/v1"
			other := sharedCheckout(t, c, p, 4)
			assertPathExists(t, other.Path, "deps", false)
			sharedWrite(t, other.Path, "deps/pkg", "release")
			otherWarm := sharedCheckout(t, c, p, 5)
			if target == sharedTarget(t, otherWarm.Path) {
				t.Fatal("cross-ref sharing")
			}
			p.WorkDir = filepath.Dir(warm.Path)
			kept := sharedCheckout(t, c, p, 2)
			if kept.Kept == "" || sharedTarget(t, kept.Path) != target {
				t.Fatal("kept checkout changed")
			}
			p.Fresh = true
			switched := sharedCheckout(t, c, p, 6)
			if sharedTarget(t, switched.Path) != sharedTarget(t, otherWarm.Path) {
				t.Fatal("stale link after ref switch")
			}
			p.WorktreeShared = nil
			cleared := sharedCheckout(t, c, p, 7)
			assertPathExists(t, cleared.Path, "deps", false)
			assertPathExists(t, target, "pkg", true)
		})
	}
}

func TestSharedLegacyAndPrecedence(t *testing.T) {
	c, p, bare := sharedFixture(t)
	sharedWrite(t, p.RepoURL, ".multica/worktree.toml", "cow = ['deps', 'build']\nshared = ['extra']\n")
	runGitAuthored(t, p.RepoURL, "add", ".")
	runGitAuthored(t, p.RepoURL, "commit", "-m", "repo defaults")
	cfg, err := worktreemat.LoadConfig(p.RepoURL)
	if err != nil {
		t.Fatal(err)
	}
	sources := mergeSharedPaths(&cfg, p.WorktreeShared)
	if !slices.Equal(cfg.Cow, []string{"build"}) || sources["deps"] != "resource" || sources["extra"] != "repo-file" {
		t.Fatalf("%+v %+v", cfg, sources)
	}
	for _, path := range []string{"deps/pkg", "extra/pkg"} {
		sharedWrite(t, bare+".shared", path, "legacy")
	}
	result := sharedCheckout(t, c, p, 1)
	assertPathExists(t, result.Path, "extra/pkg", true)
	if !sameResolvedPath(sharedTarget(t, result.Path), filepath.Join(bare+".shared", "deps")) {
		t.Fatal("legacy copied or moved")
	}
	p.Ref = "release/v1"
	assertPathExists(t, sharedCheckout(t, c, p, 2).Path, "deps", false)
	p.Ref = ""
	sharedWrite(t, p.RepoURL, "yarn.lock", "v2")
	runGitAuthored(t, p.RepoURL, "commit", "-am", "new dependencies")
	assertPathExists(t, sharedCheckout(t, c, p, 3).Path, "deps", false)
	if n := CollectShared(t.Context(), bare, time.Nanosecond); n != 0 {
		t.Fatal("legacy eviction")
	}
	assertPathExists(t, bare+".shared", "deps/pkg", true)
}

func TestSharedConcurrentReuseAndCollection(t *testing.T) {
	c, p, bare := sharedFixture(t)
	p.IsolatedGitMetadata = true
	cold := sharedCheckout(t, c, p, 1)
	sharedWrite(t, cold.Path, "deps/pkg", "installed")
	results := make(chan *WorktreeResult, 2)
	for i := 2; i <= 3; i++ {
		params := p
		params.WorkDir = t.TempDir()
		params.TaskID = fmt.Sprintf("task-%08d", i)
		go func() {
			res, err := c.CreateWorktree(params)
			if err != nil {
				t.Error(err)
			}
			results <- res
		}()
	}
	a, b := <-results, <-results
	if a == nil || b == nil {
		t.Fatal("concurrent checkout failed")
	}
	target := sharedTarget(t, a.Path)
	if target != sharedTarget(t, b.Path) {
		t.Fatal("duplicate partitions")
	}
	dir := filepath.Dir(target)
	collect := func(ttl time.Duration, want int) {
		t.Helper()
		if got := CollectShared(t.Context(), bare, ttl); got != want {
			t.Fatalf("removed %d, want %d", got, want)
		}
	}
	collect(time.Nanosecond, 0)
	if err := os.RemoveAll(a.Path); err != nil {
		t.Fatal(err)
	}
	collect(time.Nanosecond, 0)
	if err := os.RemoveAll(b.Path); err != nil {
		t.Fatal(err)
	}
	collect(0, 0)
	collect(time.Hour, 0)
	state, err := readSharedState(dir)
	if err != nil {
		t.Fatal(err)
	}
	rewrite := func(ttl string) {
		state.TTL = ttl
		bytes, _ := json.Marshal(state)
		sharedWrite(t, dir, "owner.json", string(bytes))
	}
	rewrite("0")
	collect(time.Nanosecond, 0)
	rewrite("1ns")
	lock, err := lockStore(bare+SharedSuffix, false)
	if err != nil {
		t.Fatal(err)
	}
	collect(time.Hour, 0)
	lock.Close()
	external := t.TempDir()
	sharedWrite(t, external, "keep", "external")
	if err := os.Rename(target, target+".original"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(external, target); err == nil {
		collect(time.Hour, 0)
		if err := os.Remove(target); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Rename(target+".original", target); err != nil {
		t.Fatal(err)
	}
	sharedWrite(t, bare+SharedSuffix, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/data/keep", "unowned")
	collect(time.Hour, 1)
	assertPathExists(t, external, "keep", true)
	assertPathExists(t, bare+SharedSuffix, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa/data/keep", true)
	assertPathExists(t, cold.Path, "deps/pkg", true)
}

func TestSharedSeedRefusesEscapesAndIncompleteCopies(t *testing.T) {
	src := t.TempDir()
	sharedWrite(t, src, "pkg", "ok")
	budget := worktreemat.CopyBudget{MaxBytes: 1, MaxEntries: 8}
	if err := worktreemat.SeedShared(t.Context(), src, filepath.Join(t.TempDir(), "data"), budget); err == nil {
		t.Fatal("budget bypass")
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(src, "outside")); err != nil {
		t.Skip(err)
	}
	if err := worktreemat.SeedShared(t.Context(), src, filepath.Join(t.TempDir(), "data"), worktreemat.CopyBudget{}); err == nil {
		t.Fatal("followed external link")
	}
}

func TestSharedManagedFingerprintAndFailedSeed(t *testing.T) {
	c, p, bare := sharedFixture(t)
	cold := sharedCheckout(t, c, p, 1)
	sharedWrite(t, cold.Path, "deps/pkg", "original")
	p.WorktreeShared.CopyBudget = &util.SharedCopyBudget{MaxBytes: 1}
	assertPathExists(t, sharedCheckout(t, c, p, 2).Path, "deps", false)
	p.WorktreeShared.CopyBudget = &util.SharedCopyBudget{MaxEntries: 100000}
	warm := sharedCheckout(t, c, p, 3)
	previous := sharedTarget(t, warm.Path)
	sharedWrite(t, p.RepoURL, "yarn.lock", "changed")
	runGitAuthored(t, p.RepoURL, "commit", "-am", "new lockfile")
	fresh := sharedCheckout(t, c, p, 4)
	assertPathExists(t, fresh.Path, "deps", false)
	sharedWrite(t, fresh.Path, "deps/pkg", "new")
	current := sharedTarget(t, sharedCheckout(t, c, p, 5).Path)
	if current == previous {
		t.Fatal("lockfile change reused old data")
	}
	sharedWrite(t, filepath.Dir(previous), "owner.json", "{")
	if n := CollectShared(t.Context(), bare, time.Nanosecond); n != 0 {
		t.Fatal("collected corrupt or active data")
	}
	for dir, want := range map[string]string{previous: "original", current: "new"} {
		if data, err := os.ReadFile(filepath.Join(dir, "pkg")); err != nil || string(data) != want {
			t.Fatalf("wrong dependencies: %q %v", data, err)
		}
	}
}

func TestSharedStoreRejectsUnownedOrRedirectedRoot(t *testing.T) {
	root := t.TempDir()
	if lock, err := lockStore(root, true); err == nil {
		lock.Close()
		t.Fatal("claimed pre-existing directory")
	}
	elsewhere := t.TempDir()
	path := filepath.Join(root, "redirected")
	if err := os.Symlink(elsewhere, path); err != nil {
		t.Skip(err)
	}
	if lock, err := lockStore(path, true); err == nil {
		lock.Close()
		t.Fatal("followed redirected cache root")
	}
	assertPathExists(t, elsewhere, "lock", false)
}
