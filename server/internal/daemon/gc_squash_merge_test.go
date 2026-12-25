package daemon

import (
	"context"
	"os"
	"path/filepath"
	"testing"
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
