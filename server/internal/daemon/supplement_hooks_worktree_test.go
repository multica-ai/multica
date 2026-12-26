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
			hooksFile := localWorktreeSupplementHooksFile(tc.provider, env, hookCommand)
			if hooksFile != tc.hooksFile {
				t.Fatalf("hooks file = %q, want %q", hooksFile, tc.hooksFile)
			}
			// Antigravity's rule files share the one excludes file.
			patterns := []string{"/" + hooksFile}
			ruleFile := ".agents/rules/multica-runtime-platform.md"
			if tc.provider == "antigravity" {
				patterns = append([]string{execenv.AntigravityRuleFilesGitExcludePattern}, patterns...)
			}
			agentEnv := map[string]string{}
			if err := execenv.ExcludeRuntimeFilesFromGit(agentEnv, worktree, envRoot, patterns...); err != nil {
				t.Fatal(err)
			}
			if agentEnv["GIT_CONFIG_COUNT"] != "1" {
				t.Fatalf("one core.excludesFile override expected, got %v", agentEnv)
			}

			// The provider writes the hooks file; the agent adds its own work,
			// including a same-named file deeper in the tree, which is the
			// agent's and must still be committed.
			written := []string{tc.hooksFile, "feature.txt", filepath.Join("pkg", tc.hooksFile)}
			if tc.provider == "antigravity" {
				written = append(written, ruleFile)
			}
			for _, rel := range written {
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

			// Finalize commits with the daemon's own git, which has no
			// excludes; the hooks file must be gone by then.
			git(worktree, nil, "reset", "-q")
			if err := removeLocalWorktreeSupplementHooks(worktree, hooksFile); err != nil {
				t.Fatal(err)
			}
			if err := removeLocalWorktreeSupplementHooks(worktree, hooksFile); err != nil {
				t.Fatalf("removing an already removed hooks file: %v", err)
			}
			if tc.provider == "antigravity" {
				if err := os.Remove(filepath.Join(worktree, filepath.FromSlash(ruleFile))); err != nil {
					t.Fatal(err)
				}
			}
			git(worktree, nil, "add", "-A")
			finalized := strings.Fields(git(worktree, nil, "diff", "--cached", "--name-only"))
			if strings.Join(finalized, ",") != strings.Join(want, ",") {
				t.Fatalf("Finalize's git add -A staged %q, want %q", finalized, want)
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

func TestLocalWorktreeSupplementHooksFileOnlyForLocalWorktreeHooks(t *testing.T) {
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
		if got := localWorktreeSupplementHooksFile(tc.provider, tc.env, tc.command); got != "" {
			t.Fatalf("%s: hooks file = %q, want none", name, got)
		}
	}
}
