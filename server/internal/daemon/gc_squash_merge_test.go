package daemon

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/daemon/repocache"
)

// A branch whose several commits were squash-merged into the default branch
// has no patch-equivalent commits for `git cherry`, and partial clones skip
// `git cherry` entirely. The checkout must still be classified merged so GC
// can reclaim it, while unmerged work stays protected.
func TestInspectCheckoutGitState_MultiCommitSquashMerge(t *testing.T) {
	t.Parallel()
	for _, partial := range []bool{false, true} {
		name := "full"
		if partial {
			name = "partial"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			remote := filepath.Join(t.TempDir(), "remote.git")
			if err := os.MkdirAll(remote, 0o755); err != nil {
				t.Fatal(err)
			}
			runGitForGC(t, remote, "init", "--bare", "--initial-branch=main")
			runGitForGC(t, remote, "config", "uploadpack.allowFilter", "true")

			workParent := t.TempDir()
			work := filepath.Join(workParent, "work")
			runGitForGC(t, workParent, "clone", "-q", remote, "work")
			runGitForGC(t, work, "checkout", "-B", "main")
			if err := os.WriteFile(filepath.Join(work, "base.txt"), []byte("base\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			runGitForGC(t, work, "add", "base.txt")
			runGitForGC(t, work, "-c", "commit.gpgsign=false", "commit", "-m", "base")
			runGitForGC(t, work, "push", "-q", "-u", "origin", "main")

			authorParent := t.TempDir()
			author := filepath.Join(authorParent, "author")
			cloneArgs := []string{"clone", "-q"}
			if partial {
				cloneArgs = append(cloneArgs, "--filter=blob:none")
			}
			cloneArgs = append(cloneArgs, "file://"+remote, "author")
			runGitForGC(t, authorParent, cloneArgs...)
			runGitForGC(t, author, "checkout", "-b", "feat")
			if err := os.WriteFile(filepath.Join(author, "a.txt"), []byte("one\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			runGitForGC(t, author, "add", "a.txt")
			runGitForGC(t, author, "-c", "commit.gpgsign=false", "commit", "-m", "one")
			if err := os.WriteFile(filepath.Join(author, "b.txt"), []byte("two\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			runGitForGC(t, author, "add", "b.txt")
			runGitForGC(t, author, "-c", "commit.gpgsign=false", "commit", "-m", "two")
			runGitForGC(t, author, "push", "-q", "-u", "origin", "feat")

			// Squash the two feature commits into one commit on main.
			runGitForGC(t, work, "fetch", "-q", "origin", "feat")
			runGitForGC(t, work, "merge", "--squash", "--no-edit", "FETCH_HEAD")
			runGitForGC(t, work, "-c", "commit.gpgsign=false", "commit", "-m", "squash feat")
			runGitForGC(t, work, "push", "-q", "origin", "main")
			runGitForGC(t, work, "push", "-q", "origin", "--delete", "feat")

			runGitForGC(t, author, "fetch", "-q", "--prune", "origin")
			runGitForGC(t, author, "checkout", "-q", "feat")
			// Delete the remote so any lazy fetch would fail loudly; inspection
			// must stay local and read-only.
			if err := os.RemoveAll(remote); err != nil {
				t.Fatal(err)
			}
			if got := inspectCheckoutGitState(context.Background(), author); got != checkoutStateMerged {
				t.Fatalf("squash-merged %s checkout state = %s, want merged", name, got)
			}

			// Control: an unmerged local commit stays protected.
			runGitForGC(t, author, "checkout", "-q", "-b", "unmerged", "origin/main")
			if err := os.WriteFile(filepath.Join(author, "local.txt"), []byte("wip\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			runGitForGC(t, author, "add", "local.txt")
			runGitForGC(t, author, "-c", "commit.gpgsign=false", "commit", "-m", "wip")
			if got := inspectCheckoutGitState(context.Background(), author); got != checkoutStateUnpushed {
				t.Fatalf("unmerged %s checkout state = %s, want unpushed", name, got)
			}
		})
	}
}

// The merge-tree probe is part of GC's read-only inspection (including
// --dry-run). It must not write the synthetic combined tree into a shared bare
// cache's object store; use a temporary object directory with the real store as
// an alternate and leave both loose objects and packs untouched.
func TestInspectCheckoutGitState_PartialCloneDoesNotWriteSharedObjects(t *testing.T) {
	t.Parallel()

	srcDir := t.TempDir()
	runGitForGC(t, srcDir, "init", "-b", "main")
	runGitForGC(t, srcDir, "config", "uploadpack.allowFilter", "true")
	if err := os.WriteFile(filepath.Join(srcDir, "a.txt"), []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForGC(t, srcDir, "add", "a.txt")
	runGitForGC(t, srcDir, "-c", "commit.gpgsign=false", "commit", "-m", "init")
	remoteURL := "file://" + srcDir

	d := newGCTestDaemon(t, http.NewServeMux())
	cache := repocache.New(filepath.Join(d.cfg.WorkspacesRoot, reposDirName), slog.New(slog.NewTextHandler(io.Discard, nil)))
	cache.SetPartialClone(true)
	if err := cache.Sync("ws1", []repocache.RepoInfo{{URL: remoteURL}}); err != nil {
		t.Fatalf("cache.Sync: %v", err)
	}
	barePath := cache.Lookup("ws1", remoteURL)

	taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, "ws1", "t-partial-write", &execenv.GCMeta{
		Kind:        execenv.GCKindIssue,
		IssueID:     "iss-partial-write",
		WorkspaceID: "ws1",
		TaskID:      "11111111-1111-1111-1111-111111111111",
		CompletedAt: time.Now().Add(-48 * time.Hour),
	})
	workDir := filepath.Join(taskDir, "workdir")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := cache.CreateWorktree(repocache.WorktreeParams{
		WorkspaceID: "ws1",
		RepoURL:     remoteURL,
		WorkDir:     workDir,
		AgentName:   "lambda",
		TaskID:      "11111111-1111-1111-1111-111111111111",
	})
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}

	// Divergent local and upstream changes force merge-tree to synthesize and
	// write a new combined tree.
	if err := os.WriteFile(filepath.Join(res.Path, "local.txt"), []byte("local\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForGC(t, res.Path, "add", "local.txt")
	runGitForGC(t, res.Path, "-c", "commit.gpgsign=false", "commit", "-m", "local change")
	if err := os.WriteFile(filepath.Join(srcDir, "upstream.txt"), []byte("upstream\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForGC(t, srcDir, "add", "upstream.txt")
	runGitForGC(t, srcDir, "-c", "commit.gpgsign=false", "commit", "-m", "upstream change")
	if err := cache.Fetch(barePath); err != nil {
		t.Fatalf("cache.Fetch: %v", err)
	}
	if err := os.RemoveAll(srcDir); err != nil {
		t.Fatal(err)
	}

	objectsDir := filepath.Join(barePath, "objects")
	looseBefore := countLooseObjects(t, objectsDir)
	beforePacks, _ := os.ReadDir(filepath.Join(objectsDir, "pack"))

	if got := inspectCheckoutGitState(context.Background(), res.Path); got != checkoutStateUnpushed {
		t.Fatalf("inspectCheckoutGitState = %s, want unpushed", got)
	}
	if got := countLooseObjects(t, objectsDir); got != looseBefore {
		t.Fatalf("shared bare cache loose objects changed from %d to %d during read-only inspection", looseBefore, got)
	}
	afterPacks, _ := os.ReadDir(filepath.Join(objectsDir, "pack"))
	if len(afterPacks) != len(beforePacks) {
		t.Fatalf("pack count changed from %d to %d during read-only inspection", len(beforePacks), len(afterPacks))
	}
}

func countLooseObjects(t *testing.T, objectsDir string) int {
	t.Helper()
	n := 0
	err := filepath.WalkDir(objectsDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if path == objectsDir {
				return nil
			}
			if name == "pack" || name == "info" {
				return filepath.SkipDir
			}
			return nil
		}
		n++
		return nil
	})
	if err != nil {
		t.Fatalf("walk loose objects: %v", err)
	}
	return n
}
