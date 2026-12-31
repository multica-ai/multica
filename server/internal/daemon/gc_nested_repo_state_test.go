package daemon

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

// pushedGCRepo moves a fresh repository to dir and pushes main to a new bare
// remote, so it starts clean and published.
func pushedGCRepo(t *testing.T, dir string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(createGCGitRepo(t), dir); err != nil {
		t.Fatal(err)
	}
	remote := filepath.Join(t.TempDir(), "remote.git")
	runGitForGC(t, "", "init", "--bare", "-b", "main", remote)
	runGitForGC(t, dir, "remote", "add", "origin", remote)
	runGitForGC(t, dir, "push", "-u", "origin", "main")
}

// addPushedSubmodule adds a published repository as submodule "sub" of repo
// and pushes the parent commit that records it.
func addPushedSubmodule(t *testing.T, repo string) string {
	t.Helper()
	source := filepath.Join(t.TempDir(), "sub-source")
	pushedGCRepo(t, source)
	subRemote := runGitForGC(t, source, "remote", "get-url", "origin")
	runGitForGC(t, repo, "-c", "protocol.file.allow=always", "submodule", "add", subRemote, "sub")
	runGitForGC(t, repo, "-c", "commit.gpgsign=false", "commit", "-m", "add submodule")
	runGitForGC(t, repo, "push", "origin", "main")
	return filepath.Join(repo, "sub")
}

func TestInspectCheckoutGitStateSubmodules(t *testing.T) {
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, repo, sub string)
		want  checkoutGitState // checkoutStateUnknown here means "any clean, pushed state"
	}{
		{"clean", func(*testing.T, string, string) {}, checkoutStateUnknown},
		{"modified", func(t *testing.T, _, sub string) {
			writeGCFile(t, filepath.Join(sub, "README.md"), "edited\n")
		}, checkoutStateDirty},
		{"untracked", func(t *testing.T, _, sub string) {
			writeGCFile(t, filepath.Join(sub, "new.txt"), "new\n")
		}, checkoutStateDirty},
		{"ignore setting overridden", func(t *testing.T, repo, sub string) {
			runGitForGC(t, repo, "config", "-f", ".gitmodules", "submodule.sub.ignore", "all")
			runGitForGC(t, repo, "-c", "commit.gpgsign=false", "commit", "-am", "ignore submodule changes")
			runGitForGC(t, repo, "push", "origin", "main")
			writeGCFile(t, filepath.Join(sub, "README.md"), "edited\n")
		}, checkoutStateDirty},
		{"stash", func(t *testing.T, _, sub string) {
			writeGCFile(t, filepath.Join(sub, "README.md"), "stashed\n")
			runGitForGC(t, sub, "stash", "push", "-m", "unfinished")
		}, checkoutStateDirty},
		{"unpushed commit recorded by parent", func(t *testing.T, repo, sub string) {
			writeGCFile(t, filepath.Join(sub, "README.md"), "committed\n")
			runGitForGC(t, sub, "-c", "commit.gpgsign=false", "commit", "-am", "local only")
			runGitForGC(t, repo, "add", "sub")
			runGitForGC(t, repo, "-c", "commit.gpgsign=false", "commit", "-m", "bump submodule")
			runGitForGC(t, repo, "push", "origin", "main")
		}, checkoutStateUnpushed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := filepath.Join(t.TempDir(), "repo")
			pushedGCRepo(t, repo)
			sub := addPushedSubmodule(t, repo)
			tc.setup(t, repo, sub)

			got := inspectCheckoutGitState(context.Background(), repo, nil)
			if tc.want == checkoutStateUnknown {
				if !got.isCleanAndPushed() {
					t.Fatalf("clean submodule checkout classified %s, want a clean pushed state", got)
				}
				return
			}
			if got != tc.want {
				t.Fatalf("state = %s, want %s", got, tc.want)
			}
		})
	}
}

// A dirty or unpushed parent must keep that state even when a nested
// repository is unreadable, so Storage keeps showing the specific warning.
func TestInspectCheckoutGitStateReportsParentRiskBeforeNested(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func(t *testing.T, repo string)
		want checkoutGitState
	}{
		{"dirty", func(t *testing.T, repo string) {
			writeGCFile(t, filepath.Join(repo, "README.md"), "edited\n")
		}, checkoutStateDirty},
		{"unpushed", func(t *testing.T, repo string) {
			writeGCFile(t, filepath.Join(repo, "README.md"), "edited\n")
			runGitForGC(t, repo, "-c", "commit.gpgsign=false", "commit", "-am", "local only")
		}, checkoutStateUnpushed},
		{"clean", func(*testing.T, string) {}, checkoutStateUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := filepath.Join(t.TempDir(), "repo")
			pushedGCRepo(t, repo)
			writeGCFile(t, filepath.Join(repo, ".gitignore"), "nested/\n")
			runGitForGC(t, repo, "add", ".gitignore")
			runGitForGC(t, repo, "-c", "commit.gpgsign=false", "commit", "-m", "ignore nested")
			runGitForGC(t, repo, "push", "origin", "main")
			// A repository without commits cannot be classified.
			runGitForGC(t, "", "init", filepath.Join(repo, "nested"))
			tc.edit(t, repo)

			if got := inspectCheckoutGitState(context.Background(), repo, nil); got != tc.want {
				t.Fatalf("state = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestInspectCheckoutGitStateSkipsIgnoredDependencyCaches(t *testing.T) {
	repo := filepath.Join(t.TempDir(), "repo")
	pushedGCRepo(t, repo)
	writeGCFile(t, filepath.Join(repo, ".gitignore"), "node_modules/\nvendor/\n")
	runGitForGC(t, repo, "add", ".gitignore")
	runGitForGC(t, repo, "-c", "commit.gpgsign=false", "commit", "-m", "ignore caches")
	runGitForGC(t, repo, "push", "origin", "main")
	// Unclassifiable repositories that would make the checkout unknown if
	// searched: one inside a dependency cache, one in an ordinary ignored dir.
	runGitForGC(t, "", "init", filepath.Join(repo, "node_modules", "pkg"))

	if got := inspectCheckoutGitState(context.Background(), repo, nil); !got.isCleanAndPushed() {
		t.Fatalf("repository inside node_modules made the checkout %s", got)
	}

	runGitForGC(t, "", "init", filepath.Join(repo, "vendor", "lib", "dep"))
	if got := inspectCheckoutGitState(context.Background(), repo, nil); got != checkoutStateUnknown {
		t.Fatalf("repository inside an ignored directory: state = %s, want unknown", got)
	}
}

func TestFindGitReposFailsClosedAtEntryLimit(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"a", "b", "c", "d"} {
		writeGCFile(t, filepath.Join(root, name), "x\n")
	}
	budget := 3
	if _, ok := findGitRepos(context.Background(), root, &budget, nil); ok {
		t.Fatal("walk past the entry limit reported a complete result")
	}
	budget = 10
	if _, ok := findGitRepos(context.Background(), root, &budget, nil); !ok {
		t.Fatal("walk within the entry limit reported an incomplete result")
	}
}

func TestEarlyGCReclaimsCleanSubmoduleCheckout(t *testing.T) {
	for _, stash := range []bool{false, true} {
		name := "clean"
		if stash {
			name = "stash in submodule"
		}
		t.Run(name, func(t *testing.T) {
			d := newGCTestDaemon(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"issues":[{"id":"issue1","found":true,"status":"in_progress","category":"started","updated_at":"` + time.Now().Add(-48*time.Hour).UTC().Format(time.RFC3339) + `"}]}`))
			}))
			d.cfg.GCTTL = 24 * time.Hour
			d.cfg.GCCompletedTaskTTL = 14 * 24 * time.Hour
			d.cfg.GCUnchangedCheckoutTTL = 24 * time.Hour
			d.cfg.GCArtifactTTL = 0
			taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, "ws1", "task1", &execenv.GCMeta{
				Kind: execenv.GCKindIssue, IssueID: "issue1", TaskID: "task1", WorkspaceID: "ws1", CompletedAt: time.Now().Add(-48 * time.Hour),
			})
			repo := filepath.Join(taskDir, "workdir", "repo")
			pushedGCRepo(t, repo)
			sub := addPushedSubmodule(t, repo)
			if stash {
				writeGCFile(t, filepath.Join(sub, "README.md"), "stashed\n")
				runGitForGC(t, sub, "stash", "push", "-m", "unfinished")
			}

			d.RunManualGC(context.Background(), ManualGCOptions{})

			_, err := os.Stat(repo)
			if stash && err != nil {
				t.Fatalf("checkout with a stash in its submodule was removed: %v", err)
			}
			if !stash && !os.IsNotExist(err) {
				t.Fatalf("clean submodule checkout was not reclaimed: %v", err)
			}
		})
	}
}

func TestStorageClassifiesSubmoduleCheckouts(t *testing.T) {
	for _, dirty := range []bool{false, true} {
		name := "clean"
		if dirty {
			name = "dirty submodule"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			d := New(Config{WorkspacesRoot: root}, slog.Default())
			t.Cleanup(func() { d.trash.DrainOnce(ctx) })
			taskDir := createTaskDir(t, root, "ws1", "task1", nil)
			repo := filepath.Join(taskDir, "workdir", "repo")
			pushedGCRepo(t, repo)
			sub := addPushedSubmodule(t, repo)
			if dirty {
				writeGCFile(t, filepath.Join(sub, "README.md"), "edited\n")
			}

			state, reason, safe := classifyTaskStorageSafety(ctx, taskDir, nil)
			if safe == dirty {
				t.Fatalf("classifyTaskStorageSafety = (%q, %q, %v)", state, reason, safe)
			}
			if dirty && state != "dirty" {
				t.Fatalf("dirty submodule shown as %q, want dirty", state)
			}

			result, err := d.CleanStorage(ctx, StorageCleanRequest{Mode: "delete", TargetPaths: []string{taskDir}})
			if err != nil {
				t.Fatal(err)
			}
			_, statErr := os.Stat(repo)
			if dirty && statErr != nil {
				t.Fatalf("non-force delete removed a dirty submodule: %+v", result)
			}
			if !dirty && !os.IsNotExist(statErr) {
				t.Fatalf("non-force delete kept a clean submodule checkout: %+v", result)
			}
		})
	}
}

// When workdir itself is a repository, its submodule is part of it, not a
// checkout GC may reclaim on its own.
func TestEarlyGCKeepsSubmoduleOfWorkdirRepository(t *testing.T) {
	d := newGCTestDaemon(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"issues":[{"id":"issue1","found":true,"status":"in_progress","category":"started","updated_at":"` + time.Now().Add(-48*time.Hour).UTC().Format(time.RFC3339) + `"}]}`))
	}))
	d.cfg.GCTTL = 24 * time.Hour
	d.cfg.GCCompletedTaskTTL = 14 * 24 * time.Hour
	d.cfg.GCUnchangedCheckoutTTL = 24 * time.Hour
	d.cfg.GCArtifactTTL = 0
	taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, "ws1", "task1", &execenv.GCMeta{
		Kind: execenv.GCKindIssue, IssueID: "issue1", TaskID: "task1", WorkspaceID: "ws1", CompletedAt: time.Now().Add(-48 * time.Hour),
	})
	workdir := filepath.Join(taskDir, "workdir")
	pushedGCRepo(t, workdir)
	sub := addPushedSubmodule(t, workdir)
	writeGCFile(t, filepath.Join(workdir, "README.md"), "unfinished parent work\n")

	if checkouts, _ := inspectTaskWorkdirCheckouts(context.Background(), taskDir, nil); len(checkouts) != 0 {
		t.Fatalf("submodule of the workdir repository listed as a checkout: %+v", checkouts)
	}
	d.RunManualGC(context.Background(), ManualGCOptions{})
	if _, err := os.Stat(filepath.Join(sub, "README.md")); err != nil {
		t.Fatalf("GC removed the submodule of a dirty workdir repository: %v", err)
	}
	if state, _, safe := classifyTaskStorageSafety(context.Background(), taskDir, nil); safe || state != "dirty" {
		t.Fatalf("classifyTaskStorageSafety = (%q, %v), want dirty and unsafe", state, safe)
	}
}

// Outside a checkout, unambiguous dependency caches are not searched, while a
// generic name such as build may still wrap a task's repository.
func TestStorageWrapperSearchSkipsOnlyUnambiguousCaches(t *testing.T) {
	ctx := context.Background()
	taskDir := createTaskDir(t, t.TempDir(), "ws1", "task1", nil)
	// An unclassifiable repository that would make the task unknown if found.
	runGitForGC(t, "", "init", filepath.Join(taskDir, "workdir", "app", "node_modules", "pkg"))
	writeGCFile(t, filepath.Join(taskDir, "workdir", "app", "index.js"), "console.log(1)\n")

	if state, _, safe := classifyTaskStorageSafety(ctx, taskDir, nil); state != "no_repo" || !safe {
		t.Fatalf("task with node_modules and no repository: (%q, %v), want no_repo and safe", state, safe)
	}

	repo := filepath.Join(taskDir, "workdir", "build", "repo")
	pushedGCRepo(t, repo)
	writeGCFile(t, filepath.Join(repo, "README.md"), "unfinished work\n")
	if state, _, safe := classifyTaskStorageSafety(ctx, taskDir, nil); state != "dirty" || safe {
		t.Fatalf("dirty repository under workdir/build: (%q, %v), want dirty and unsafe", state, safe)
	}
}

func writeGCFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
