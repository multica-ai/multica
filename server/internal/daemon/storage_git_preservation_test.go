package daemon

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
)

func TestStorageDeleteWithoutForcePreservesNestedGitWork(t *testing.T) {
	for _, location := range []string{"clean-control", "ignored-nested", "wrapper"} {
		t.Run(location, func(t *testing.T) {
			ctx := context.Background()
			root := t.TempDir()
			d := New(Config{WorkspacesRoot: root}, slog.Default())
			t.Cleanup(func() { d.trash.DrainOnce(ctx) })
			taskDir := createTaskDir(t, root, "ws1", "task1", nil)
			repo := filepath.Join(taskDir, "workdir", "repo")
			if location == "wrapper" {
				repo = filepath.Join(taskDir, "workdir", "wrapper", "repo")
			}
			if err := os.MkdirAll(filepath.Dir(repo), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(createGCGitRepo(t), repo); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(repo, ".gitignore"), []byte("nested/\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			runGitForGC(t, repo, "add", ".gitignore")
			runGitForGC(t, repo, "-c", "commit.gpgsign=false", "commit", "-m", "ignore nested checkout")
			remote := filepath.Join(t.TempDir(), "remote.git")
			runGitForGC(t, "", "init", "--bare", remote)
			runGitForGC(t, repo, "remote", "add", "origin", remote)
			runGitForGC(t, repo, "push", "-u", "origin", "main")
			work := repo
			if location == "ignored-nested" {
				work = filepath.Join(repo, "nested")
				if err := os.Rename(createGCGitRepo(t), work); err != nil {
					t.Fatal(err)
				}
			}
			file := filepath.Join(work, "README.md")
			if location != "clean-control" {
				if err := os.WriteFile(file, []byte("unfinished local work\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			preview, err := d.CleanStorage(ctx, StorageCleanRequest{Mode: "delete", TargetPaths: []string{taskDir}, DryRun: true})
			if err != nil {
				t.Fatal(err)
			}
			if location != "clean-control" && preview.Skipped != 1 {
				t.Errorf("non-force preview accepts unsafe directory: %+v", preview)
			}
			result, err := d.CleanStorage(ctx, StorageCleanRequest{Mode: "delete", TargetPaths: []string{taskDir}})
			if err != nil {
				t.Fatal(err)
			}
			if location == "clean-control" {
				if result.TotalItems != 1 {
					t.Fatalf("clean control not removed: %+v", result)
				}
				return
			}
			if got, err := os.ReadFile(file); err != nil || string(got) != "unfinished local work\n" {
				t.Errorf("non-force deletion lost local work: %q (%v); response=%+v", got, err, result)
			}
		})
	}
}
