//go:build windows

package execenv

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// A local_directory may be a directory junction to the repository. Git reports
// the repository root with the junction unfollowed, so the configured path has
// to be placed inside the repository in that same form, while the recorded
// source names the directory the junction leads to (#12301).
func TestPrepareLocalWorktreeThroughJunction(t *testing.T) {
	repo := newTestRepo(t)
	if err := os.MkdirAll(filepath.Join(repo, "services", "api"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, "services", "api", "main.txt"), []byte("api\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "add", "-A")
	gitRun(t, repo, "commit", "-m", "add services")

	linkParent, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	junction := filepath.Join(linkParent, "repo")
	if out, err := exec.Command("cmd", "/d", "/c", "mklink", "/J", junction, repo).CombinedOutput(); err != nil {
		t.Fatalf("mklink /J: %s: %v", out, err)
	}

	for _, tc := range []struct{ name, sub, file string }{
		{"repository root", "", "tracked.txt"},
		{"subdirectory", filepath.Join("services", "api"), "main.txt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			envRoot := t.TempDir()
			wt, err := PrepareLocalWorktree(LocalWorktreeParams{
				LocalPath: filepath.Join(junction, tc.sub),
				EnvRoot:   envRoot,
				AgentName: "J",
				TaskID:    turnOneTask,
			}, worktreeTestLogger())
			if err != nil {
				t.Fatalf("PrepareLocalWorktree through a junction: %v", err)
			}
			defer wt.Discard(worktreeTestLogger())

			if want := filepath.Join(envRoot, LocalWorktreeDirName, tc.sub); wt.WorkDir != want {
				t.Errorf("WorkDir = %q, want %q", wt.WorkDir, want)
			}
			if _, err := os.Stat(filepath.Join(wt.WorkDir, tc.file)); err != nil {
				t.Errorf("worktree is missing the repository's files: %v", err)
			}
			if want := filepath.Join(repo, tc.sub); !strings.EqualFold(wt.SourcePath, want) {
				t.Errorf("SourcePath = %q, want the junction target %q", wt.SourcePath, want)
			}
		})
	}
}
