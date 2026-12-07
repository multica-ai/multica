package daemon

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/pkg/agent"
)

// In a local worktree the steering hooks file sits in a checkout of the user's
// repository. The agent's `git add -A` must leave it out, without the daemon
// touching the user's own git files: a linked worktree reads info/exclude from
// the user's common git dir.
func TestSupplementHooksStayOutOfLocalWorktreeCommits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("hook-based steering is disabled on Windows")
	}
	originalResolveSelfExecutable := resolveSelfExecutable
	t.Cleanup(func() { resolveSelfExecutable = originalResolveSelfExecutable })
	resolveSelfExecutable = func() (string, error) { return "/usr/local/bin/multica", nil }

	for _, tc := range []struct {
		provider  string
		hooksFile string
		command   func(*execenv.Environment) ([]string, bool)
	}{
		{"antigravity", agent.AntigravityHooksFile, antigravitySupplementHookCommand},
		{"cursor", agent.CursorHooksFile, cursorSupplementHookCommand},
	} {
		t.Run(tc.provider, func(t *testing.T) {
			repo := t.TempDir()
			envRoot := t.TempDir()
			worktree := filepath.Join(envRoot, "worktree")
			git := func(dir string, env map[string]string, args ...string) string {
				t.Helper()
				cmd := exec.Command("git", args...)
				cmd.Dir = dir
				cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
				for k, v := range env {
					cmd.Env = append(cmd.Env, k+"="+v)
				}
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("git %v: %v\n%s", args, err, out)
				}
				return string(out)
			}
			git(repo, nil, "init", "-q")
			if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("hi\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			git(repo, nil, "add", "-A")
			git(repo, nil, "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-qm", "init")
			git(repo, nil, "worktree", "add", "-q", "-b", "task", worktree)
			userExclude := filepath.Join(repo, ".git", "info", "exclude")
			userExcludeBefore, _ := os.ReadFile(userExclude)

			env := &execenv.Environment{
				WorkDir:       worktree,
				RootDir:       envRoot,
				LocalWorktree: &execenv.LocalWorktree{GitRoot: repo, Path: worktree, WorkDir: worktree},
			}
			hookCommand, ok := tc.command(env)
			if !ok {
				t.Fatal("steering refused at the local worktree root")
			}
			pattern := supplementHooksGitExclude(tc.provider, env, hookCommand)
			if pattern != "/"+tc.hooksFile {
				t.Fatalf("exclude pattern = %q, want %q", pattern, "/"+tc.hooksFile)
			}
			agentEnv := map[string]string{}
			if err := execenv.ExcludeRuntimeFilesFromGit(agentEnv, worktree, envRoot, pattern); err != nil {
				t.Fatal(err)
			}

			// The provider writes the hooks file; the agent adds its own work,
			// including a same-named file deeper in the tree, which is the
			// agent's and must still be committed.
			for _, rel := range []string{tc.hooksFile, "feature.txt", filepath.Join("pkg", tc.hooksFile)} {
				path := filepath.Join(worktree, filepath.FromSlash(rel))
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			git(worktree, agentEnv, "add", "-A")
			staged := strings.Fields(git(worktree, agentEnv, "diff", "--cached", "--name-only"))
			want := []string{"feature.txt", "pkg/" + tc.hooksFile}
			if strings.Join(staged, ",") != strings.Join(want, ",") {
				t.Fatalf("agent's git add -A staged %q, want %q", staged, want)
			}

			userExcludeAfter, _ := os.ReadFile(userExclude)
			if !bytes.Equal(userExcludeBefore, userExcludeAfter) {
				t.Fatalf("the user's info/exclude changed:\n%s", userExcludeAfter)
			}
			if status := git(repo, nil, "status", "--porcelain"); strings.TrimSpace(status) != "" {
				t.Fatalf("the user's checkout changed:\n%s", status)
			}
		})
	}
}

func TestSupplementHooksGitExcludeOnlyForLocalWorktreeHooks(t *testing.T) {
	worktree := &execenv.Environment{WorkDir: "/wt", LocalWorktree: &execenv.LocalWorktree{Path: "/wt", WorkDir: "/wt"}}
	command := []string{"/usr/local/bin/multica", agent.AntigravityHookHelperArg}
	for name, tc := range map[string]struct {
		provider string
		env      *execenv.Environment
		command  []string
	}{
		"managed workdir":   {"antigravity", &execenv.Environment{WorkDir: "/env/workdir"}, command},
		"no hooks offered":  {"antigravity", worktree, nil},
		"non-hook provider": {"claude", worktree, command},
		"nil env":           {"cursor", nil, command},
	} {
		if got := supplementHooksGitExclude(tc.provider, tc.env, tc.command); got != "" {
			t.Fatalf("%s: exclude pattern = %q, want none", name, got)
		}
	}
}
