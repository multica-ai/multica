package daemon

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/daemon/repocache"
)

func commitFileForGC(t *testing.T, dir, name, content, msg string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(filepath.Join(dir, name)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForGC(t, dir, "add", name)
	runGitForGC(t, dir, "-c", "commit.gpgsign=false", "commit", "-m", msg)
}

// squashMergeIntoRemote lands the net change of the checkout's branch on the
// remote's main as one squash commit, the way GitHub's "Squash and merge"
// does, without ever creating a remote branch for the PR.
func squashMergeIntoRemote(t *testing.T, remoteDir, checkoutDir string) {
	t.Helper()
	branch := strings.TrimSpace(runGitOutputForGC(t, checkoutDir, "symbolic-ref", "--short", "HEAD"))
	squashMergeBranchIntoRemote(t, remoteDir, checkoutDir, branch)
}

func squashMergeBranchIntoRemote(t *testing.T, remoteDir, checkoutDir, branch string) {
	t.Helper()
	runGitForGC(t, remoteDir, "fetch", checkoutDir, branch)
	runGitForGC(t, remoteDir, "merge", "--squash", "FETCH_HEAD")
	runGitForGC(t, remoteDir, "-c", "commit.gpgsign=false", "commit", "-m", "squash: PR")
}

func newSquashTestWorktree(t *testing.T, wsID string, partial bool) (remoteDir, barePath string, cache *repocache.Cache, checkout string) {
	t.Helper()
	return newSquashTestCheckout(t, wsID, partial, false)
}

func newSquashTestCheckout(t *testing.T, wsID string, partial, isolated bool) (remoteDir, barePath string, cache *repocache.Cache, checkout string) {
	t.Helper()
	d := newGCTestDaemon(t, http.NewServeMux())
	remoteDir = t.TempDir()
	runGitForGC(t, remoteDir, "init", "-b", "main")
	runGitForGC(t, remoteDir, "config", "uploadpack.allowFilter", "true")
	commitFileForGC(t, remoteDir, "README.md", "hello\n", "initial")
	commitFileForGC(t, remoteDir, "src/shared.go", "package src\n\n// v1\n", "shared")

	cache = repocache.New(filepath.Join(d.cfg.WorkspacesRoot, reposDirName), slog.New(slog.NewTextHandler(io.Discard, nil)))
	cache.SetPartialClone(partial)
	remoteURL := remoteDir
	if partial {
		remoteURL = "file://" + remoteDir
	}
	if err := cache.Sync(wsID, []repocache.RepoInfo{{URL: remoteURL}}); err != nil {
		t.Fatalf("cache.Sync: %v", err)
	}
	barePath = cache.Lookup(wsID, remoteURL)
	if barePath == "" {
		t.Fatal("expected bare repo cache")
	}
	res, err := cache.CreateWorktree(repocache.WorktreeParams{
		WorkspaceID:         wsID,
		RepoURL:             remoteURL,
		WorkDir:             t.TempDir(),
		AgentName:           "lambda",
		TaskID:              "11111111-1111-1111-1111-111111111111",
		IsolatedGitMetadata: isolated,
	})
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	return remoteDir, barePath, cache, res.Path
}

// GitHub #12832: a multi-commit branch squash-merged into main (with the PR
// branch deleted) must classify as merged, also after main moves on in other
// files. Once main edits or reverts a file the branch touched, the checkout no
// longer matches main and is kept.
func TestInspectCheckoutGitState_MultiCommitSquashMergeIsMerged(t *testing.T) {
	t.Parallel()

	remoteDir, barePath, cache, checkout := newSquashTestWorktree(t, "ws-squash", false)
	commitFileForGC(t, checkout, "feature.txt", "one\n", "feat: part 1")
	commitFileForGC(t, checkout, "feature.txt", "one\ntwo\n", "feat: part 2")
	commitFileForGC(t, checkout, "src/shared.go", "package src\n\n// v2\n", "feat: part 3")

	squashMergeIntoRemote(t, remoteDir, checkout)
	if err := cache.Fetch(barePath); err != nil {
		t.Fatalf("cache.Fetch: %v", err)
	}
	if got := inspectCheckoutGitState(context.Background(), checkout); got != checkoutStateMerged {
		t.Fatalf("squash-merged checkout state = %s, want merged", got)
	}

	commitFileForGC(t, remoteDir, "other.txt", "other\n", "unrelated")
	if err := cache.Fetch(barePath); err != nil {
		t.Fatalf("cache.Fetch: %v", err)
	}
	if got := inspectCheckoutGitState(context.Background(), checkout); got != checkoutStateMerged {
		t.Fatalf("squash-merged checkout after unrelated main commit = %s, want merged", got)
	}

	commitFileForGC(t, remoteDir, "src/shared.go", "package src\n\n// v1\n", "main reverts part of the PR")
	if err := cache.Fetch(barePath); err != nil {
		t.Fatalf("cache.Fetch: %v", err)
	}
	if got := inspectCheckoutGitState(context.Background(), checkout); got != checkoutStateUnpushed {
		t.Fatalf("checkout whose file main changed again = %s, want unpushed", got)
	}
}

// Work committed after the squash merge is not on main and must keep the
// checkout as unpushed.
func TestInspectCheckoutGitState_SquashMergeWithLaterLocalCommitIsUnpushed(t *testing.T) {
	t.Parallel()

	remoteDir, barePath, cache, checkout := newSquashTestWorktree(t, "ws-squash-later", false)
	commitFileForGC(t, checkout, "feature.txt", "one\n", "feat: part 1")
	commitFileForGC(t, checkout, "feature.txt", "one\ntwo\n", "feat: part 2")
	squashMergeIntoRemote(t, remoteDir, checkout)
	if err := cache.Fetch(barePath); err != nil {
		t.Fatalf("cache.Fetch: %v", err)
	}

	// New work on a different file, and separately on the PR's own file.
	commitFileForGC(t, checkout, "followup.txt", "new work\n", "feat: follow-up")
	if got := inspectCheckoutGitState(context.Background(), checkout); got != checkoutStateUnpushed {
		t.Fatalf("checkout with unmerged follow-up commit = %s, want unpushed", got)
	}
	runGitForGC(t, checkout, "reset", "--hard", "HEAD~1")
	commitFileForGC(t, checkout, "feature.txt", "one\ntwo\nthree\n", "feat: more")
	if got := inspectCheckoutGitState(context.Background(), checkout); got != checkoutStateUnpushed {
		t.Fatalf("checkout with further edit to PR file = %s, want unpushed", got)
	}
}

// Partial-clone caches (the default) must recognise a squash merge using tree
// data only: no promisor lazy fetch and no change to the bare cache's packs.
func TestInspectCheckoutGitState_PartialCloneSquashMergeIsMergedWithoutFetch(t *testing.T) {
	t.Parallel()

	remoteDir, barePath, cache, checkout := newSquashTestWorktree(t, "ws-squash-partial", true)
	commitFileForGC(t, checkout, "feature.txt", "one\n", "feat: part 1")
	commitFileForGC(t, checkout, "feature.txt", "one\ntwo\n", "feat: part 2")
	commitFileForGC(t, checkout, "src/shared.go", "package src\n\n// v2\n", "feat: part 3")
	squashMergeIntoRemote(t, remoteDir, checkout)
	if err := cache.Fetch(barePath); err != nil {
		t.Fatalf("cache.Fetch: %v", err)
	}
	if !isCheckoutPartialClone(context.Background(), checkout) {
		t.Fatal("expected partial clone")
	}

	if err := os.RemoveAll(remoteDir); err != nil {
		t.Fatal(err)
	}
	packDir := filepath.Join(barePath, "objects", "pack")
	beforePacks, _ := os.ReadDir(packDir)

	if got := inspectCheckoutGitState(context.Background(), checkout); got != checkoutStateMerged {
		t.Fatalf("partial-clone squash-merged checkout = %s, want merged", got)
	}
	afterPacks, _ := os.ReadDir(packDir)
	if len(afterPacks) != len(beforePacks) {
		t.Fatalf("pack count changed from %d to %d during read-only inspection", len(beforePacks), len(afterPacks))
	}
}

// A squash that landed changes the branch later undid locally never put the
// branch's current content on main: the local revert is unpushed work.
func TestInspectCheckoutGitState_SquashMergeThenLocalRevertIsUnpushed(t *testing.T) {
	t.Parallel()

	remoteDir, barePath, cache, checkout := newSquashTestWorktree(t, "ws-squash-revert", false)
	commitFileForGC(t, checkout, "a.txt", "a\n", "feat: A")
	commitFileForGC(t, checkout, "src/shared.go", "package src\n\n// v2\n", "feat: B")
	squashMergeIntoRemote(t, remoteDir, checkout)
	if err := cache.Fetch(barePath); err != nil {
		t.Fatalf("cache.Fetch: %v", err)
	}
	commitFileForGC(t, checkout, "src/shared.go", "package src\n\n// v1\n", "revert B locally")

	if got := inspectCheckoutGitState(context.Background(), checkout); got != checkoutStateUnpushed {
		t.Fatalf("checkout with local revert after squash = %s, want unpushed", got)
	}
}

// The same protection applies to another local branch of an isolated checkout.
func TestInspectCheckoutGitState_IsolatedOtherBranchSquashThenLocalRevertIsUnpushed(t *testing.T) {
	t.Parallel()

	remoteDir, barePath, cache, checkout := newSquashTestCheckout(t, "ws-squash-revert-iso", false, true)
	taskBranch := strings.TrimSpace(runGitOutputForGC(t, checkout, "symbolic-ref", "--short", "HEAD"))
	runGitForGC(t, checkout, "checkout", "-b", "side", "origin/main")
	commitFileForGC(t, checkout, "a.txt", "a\n", "feat: A")
	commitFileForGC(t, checkout, "src/shared.go", "package src\n\n// v2\n", "feat: B")
	squashMergeBranchIntoRemote(t, remoteDir, checkout, "side")
	if err := cache.Fetch(barePath); err != nil {
		t.Fatalf("cache.Fetch: %v", err)
	}
	runGitForGC(t, checkout, "fetch", "origin")
	runGitForGC(t, checkout, "checkout", taskBranch)

	// Squashed side branch alone is merged, so the checkout is unchanged.
	if got := inspectCheckoutGitState(context.Background(), checkout); got != checkoutStateUnchanged {
		t.Fatalf("isolated checkout with squash-merged side branch = %s, want unchanged", got)
	}

	runGitForGC(t, checkout, "checkout", "side")
	commitFileForGC(t, checkout, "src/shared.go", "package src\n\n// v1\n", "revert B locally")
	runGitForGC(t, checkout, "checkout", taskBranch)
	if got := inspectCheckoutGitState(context.Background(), checkout); got != checkoutStateUnpushed {
		t.Fatalf("isolated checkout with locally reverted side branch = %s, want unpushed", got)
	}
}

// An unpublished undo must survive GC even when what remains of the branch
// equals a change that landed on main on its own before the squash.
func TestGC_PartialSquashKeepsUnpublishedUndo(t *testing.T) {
	t.Parallel()
	for _, mode := range []struct {
		name           string
		isolated, side bool
	}{
		{name: "linked current branch"},
		{name: "isolated current branch", isolated: true},
		{name: "isolated other branch", isolated: true, side: true},
	} {
		for _, earlierLanding := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/earlier standalone landing=%v", mode.name, earlierLanding), func(t *testing.T) {
				t.Parallel()
				remote, bare, cache, checkout := newSquashTestCheckout(t, "ws-partial-squash", false, mode.isolated)
				taskBranch := strings.TrimSpace(runGitOutputForGC(t, checkout, "symbolic-ref", "--short", "HEAD"))
				if mode.side {
					runGitForGC(t, checkout, "checkout", "-b", "side")
				}
				commitFileForGC(t, checkout, "a.txt", "A\n", "add A")
				commitFileForGC(t, checkout, "src/shared.go", "package src\n\n// v2\n", "change B")
				if earlierLanding {
					commitFileForGC(t, remote, "a.txt", "A\n", "land A independently")
				}
				squashMergeIntoRemote(t, remote, checkout)
				if err := cache.Fetch(bare); err != nil {
					t.Fatal(err)
				}
				if mode.isolated {
					runGitForGC(t, checkout, "fetch", "origin")
				}
				commitFileForGC(t, checkout, "src/shared.go", "package src\n\n// v1\n", "undo B locally")
				if mode.side {
					runGitForGC(t, checkout, "checkout", taskBranch)
				}
				if got := inspectCheckoutGitState(context.Background(), checkout); got != checkoutStateUnpushed {
					t.Errorf("unpublished undo of B classified %s, want unpushed", got)
				}

				// Run the production sweep against only this test's environment.
				d := newGCTestDaemon(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"issues":[{"id":"issue1","found":true,"status":"in_progress","category":"started"}]}`))
				}))
				d.cfg.GCTTL = time.Hour
				d.cfg.GCUnchangedCheckoutTTL = time.Hour
				d.cfg.GCArtifactTTL = 0
				d.cfg.GCRepoMaintenanceEnabled = false
				taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, "ws1", "task1", &execenv.GCMeta{
					Kind: execenv.GCKindIssue, WorkspaceID: "ws1", IssueID: "issue1", TaskID: "task1",
					CompletedAt: time.Now().Add(-48 * time.Hour),
				})
				workdir := filepath.Join(taskDir, "workdir")
				if err := os.MkdirAll(workdir, 0o755); err != nil {
					t.Fatal(err)
				}
				moved := filepath.Join(workdir, "repo")
				if mode.isolated {
					if err := os.Rename(checkout, moved); err != nil {
						t.Fatal(err)
					}
				} else {
					runGitForGC(t, bare, "worktree", "move", checkout, moved)
				}
				d.runGC(context.Background())
				if _, err := os.Stat(moved); err != nil {
					t.Fatalf("GC removed checkout holding an unpublished undo: %v", err)
				}
			})
		}
	}
}

// Work that was committed and fully undone without ever being pushed leaves
// HEAD equal to main, but nothing landed: keep it.
func TestInspectCheckoutGitState_NetZeroLocalCommitsAreUnpushed(t *testing.T) {
	t.Parallel()

	_, _, _, checkout := newSquashTestWorktree(t, "ws-net-zero", false)
	commitFileForGC(t, checkout, "src/shared.go", "package src\n\n// experiment\n", "experiment")
	commitFileForGC(t, checkout, "src/shared.go", "package src\n\n// v1\n", "undo experiment")
	if got := inspectCheckoutGitState(context.Background(), checkout); got != checkoutStateUnpushed {
		t.Fatalf("net-zero local commits = %s, want unpushed", got)
	}
}

// Merging main into the branch does not make main's files the branch's work:
// main may keep editing them. A merge that drops main's change does.
func TestInspectCheckoutGitState_SquashMergeOfBranchThatMergedMain(t *testing.T) {
	t.Parallel()

	for _, dropMainChange := range []bool{false, true} {
		t.Run(fmt.Sprintf("merge drops main change=%v", dropMainChange), func(t *testing.T) {
			t.Parallel()
			remoteDir, barePath, cache, checkout := newSquashTestWorktree(t, "ws-squash-merged-main", false)
			fetch := func() {
				t.Helper()
				if err := cache.Fetch(barePath); err != nil {
					t.Fatalf("cache.Fetch: %v", err)
				}
			}
			commitFileForGC(t, checkout, "feature.txt", "one\n", "feat: part 1")
			commitFileForGC(t, remoteDir, "src/shared.go", "package src\n\n// v2\n", "main edits shared")
			fetch()
			runGitForGC(t, checkout, "-c", "commit.gpgsign=false", "merge", "--no-edit", "origin/main")
			commitFileForGC(t, checkout, "feature.txt", "one\ntwo\n", "feat: part 2")
			squashMergeIntoRemote(t, remoteDir, checkout)

			want := checkoutStateMerged
			if dropMainChange {
				// Merge the squash back with a result that undoes main's edit.
				fetch()
				runGitForGC(t, checkout, "merge", "--no-commit", "--no-ff", "origin/main")
				if err := os.WriteFile(filepath.Join(checkout, "src/shared.go"), []byte("package src\n\n// v1\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				runGitForGC(t, checkout, "-c", "commit.gpgsign=false", "commit", "-am", "merge main, dropping its edit")
				want = checkoutStateUnpushed
			} else {
				commitFileForGC(t, remoteDir, "src/shared.go", "package src\n\n// v3\n", "main edits shared again")
				fetch()
			}
			if got := inspectCheckoutGitState(context.Background(), checkout); got != want {
				t.Fatalf("state = %s, want %s", got, want)
			}
		})
	}
}
