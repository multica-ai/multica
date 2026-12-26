package repocache

import (
	"errors"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestIsolatedCheckoutAcrossFilesystemsOnLinux(t *testing.T) {
	t.Parallel()
	cacheRoot := t.TempDir()
	workDir, err := os.MkdirTemp("/dev/shm", "multica-repocache-")
	if err != nil {
		t.Skipf("second writable filesystem unavailable: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(workDir) })

	// Prove this fixture exercises EXDEV rather than an ordinary local clone.
	probe := filepath.Join(cacheRoot, "link-probe")
	if err := os.WriteFile(probe, []byte("probe"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(probe, filepath.Join(workDir, "link-probe")); !errors.Is(err, syscall.EXDEV) {
		t.Skipf("fixture does not provide a cross-filesystem link: %v", err)
	}

	sourceRepo := createFilterableTestRepo(t)
	cache := New(cacheRoot, testLogger())
	barePath := seedBloblessCache(t, cache, "ws-1", sourceRepo)
	baseRef := getRemoteDefaultBranch(barePath)
	baseCommit := gitRefCommit(t, barePath, baseRef)
	params := WorktreeParams{
		WorkspaceID:         "ws-1",
		RepoURL:             sourceRepo,
		WorkDir:             workDir,
		AgentName:           "Linux Codex",
		TaskID:              "a1b2c3d4-e5f6-7890-abcd-ef1234567890",
		IsolatedGitMetadata: true,
	}
	result, err := cache.CreateWorktree(params)
	if err != nil {
		t.Fatalf("cross-filesystem CreateWorktree failed: %v", err)
	}
	assertCheckoutIsComplete(t, result.Path)
	assertObjectsAreNotHardLinked(t, barePath, result.Path)
	if !isPartialClone(result.Path) {
		t.Fatal("cross-filesystem checkout lost its promisor configuration")
	}
	if gitHead(t, result.Path) != baseCommit {
		t.Fatal("cross-filesystem checkout changed the source revision")
	}
	runGitAuthored(t, result.Path, "commit", "--allow-empty", "-m", "cross-filesystem commit")
	if gitHead(t, result.Path) == baseCommit {
		t.Fatal("cross-filesystem checkout is not committable")
	}
	if got := gitRefCommit(t, barePath, baseRef); got != baseCommit {
		t.Fatalf("checkout commit mutated shared cache: got %s, want %s", got, baseCommit)
	}
}
