package daemon

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

func TestEarlyGCPreservesIgnoredNestedWork(t *testing.T) {
	for _, location := range []string{"nested", "hidden-sibling"} {
		for _, state := range []string{"none", "dirty", "unpushed", "stash"} {
			t.Run(location+"/"+state, func(t *testing.T) {
				d := newGCTestDaemon(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{"issues":[{"id":"issue1","found":true,"status":"in_progress","category":"started","updated_at":"` + time.Now().Add(-48*time.Hour).UTC().Format(time.RFC3339) + `"}]}`))
				}))
				d.cfg.GCTTL = 24 * time.Hour
				d.cfg.GCCompletedTaskTTL = 14 * 24 * time.Hour
				d.cfg.GCUnchangedCheckoutTTL = 24 * time.Hour
				d.cfg.GCArtifactTTL = 0
				d.cfg.GCMaxBytes = 0
				taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, "ws1", "task1", &execenv.GCMeta{
					Kind: execenv.GCKindIssue, IssueID: "issue1", TaskID: "task1", WorkspaceID: "ws1", CompletedAt: time.Now().Add(-48 * time.Hour),
				})
				repo := filepath.Join(taskDir, "workdir", "repo")
				if err := os.MkdirAll(filepath.Dir(repo), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.Rename(createGCGitRepo(t), repo); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("nested/\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				runGitForGC(t, repo, "add", ".gitignore")
				runGitForGC(t, repo, "-c", "commit.gpgsign=false", "commit", "-m", "ignore nested checkout")
				remote := filepath.Join(t.TempDir(), "parent.git")
				runGitForGC(t, "", "init", "--bare", remote)
				runGitForGC(t, repo, "remote", "add", "origin", remote)
				runGitForGC(t, repo, "push", "-u", "origin", "main")
				nested := filepath.Join(repo, "nested")
				if location == "hidden-sibling" {
					nested = filepath.Join(taskDir, "workdir", ".hidden", "child")
				}
				if state != "none" {
					if err := os.MkdirAll(filepath.Dir(nested), 0o755); err != nil {
						t.Fatal(err)
					}
					if err := os.Rename(createGCGitRepo(t), nested); err != nil {
						t.Fatal(err)
					}
					childRemote := filepath.Join(t.TempDir(), "child.git")
					runGitForGC(t, "", "init", "--bare", childRemote)
					runGitForGC(t, nested, "remote", "add", "origin", childRemote)
					runGitForGC(t, nested, "push", "-u", "origin", "main")
					if err := os.WriteFile(filepath.Join(nested, "README.md"), []byte("unpublished nested work\n"), 0o644); err != nil {
						t.Fatal(err)
					}
					if state == "unpushed" {
						runGitForGC(t, nested, "add", "README.md")
						runGitForGC(t, nested, "-c", "commit.gpgsign=false", "commit", "-m", "unpublished child work")
					} else if state == "stash" {
						runGitForGC(t, nested, "stash", "push", "-m", "unfinished child work")
					}
					t.Logf("nested checkout state: %s", inspectCheckoutGitState(context.Background(), nested, nil))
				}
				if status := runGitForGC(t, repo, "status", "--porcelain"); status != "" {
					t.Fatalf("parent should be clean: %q", status)
				}
				t.Logf("parent checkout state: %s", inspectCheckoutGitState(context.Background(), repo, nil))
				preview := d.RunManualGC(context.Background(), ManualGCOptions{DryRun: true, HasMaxBytes: true, MaxBytes: 0})
				if state != "none" {
					for _, item := range preview.Items {
						if (item.Action == "remove_task_dir" || item.Action == "remove_checkout") && isPathWithin(item.Path, nested) {
							t.Error("dry-run proposes removing a containing directory with nested Git work")
						}
					}
				}
				d.RunManualGC(context.Background(), ManualGCOptions{HasMaxBytes: true, MaxBytes: 0})
				if state == "none" {
					if _, err := os.Stat(repo); !os.IsNotExist(err) {
						t.Fatalf("clean parent control was not reclaimed: %v", err)
					}
					return
				}
				if _, err := os.Stat(nested); err != nil {
					t.Fatalf("early cleanup lost %s work in an ignored nested repository: %v", state, err)
				}
				if location == "hidden-sibling" {
					if _, err := os.Stat(repo); !os.IsNotExist(err) {
						t.Fatalf("independent clean checkout was not reclaimed: %v", err)
					}
				}
				if state == "stash" {
					runGitForGC(t, nested, "stash", "pop")
				}
				if got, err := os.ReadFile(filepath.Join(nested, "README.md")); err != nil || string(got) != "unpublished nested work\n" {
					t.Fatalf("nested work was not recoverable: %q (%v)", got, err)
				}
			})
		}
	}
}
