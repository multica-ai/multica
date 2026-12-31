package execenv

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestWorktreeRuntimeBriefStaysOutOfAgentCommits(t *testing.T) {
	for _, tc := range []struct{ provider, target string }{
		{"claude", "CLAUDE.md"}, {"codex", "AGENTS.md"},
		{"claude", "AGENTS.md"}, {"codex", "CLAUDE.md"},
	} {
		provider := tc.provider
		for _, subdir := range []string{".", "docs [guide]"} {
			t.Run(provider+"/"+tc.target+"/"+subdir, func(t *testing.T) {
				repo := newTestRepo(t)
				localDir := filepath.Join(repo, subdir)
				if err := os.MkdirAll(localDir, 0o755); err != nil {
					t.Fatal(err)
				}
				path := runtimeConfigPath(localDir, provider)
				target := filepath.Join(localDir, tc.target)
				original := "Repository instructions.\n"
				if err := os.WriteFile(target, []byte(original), 0o644); err != nil {
					t.Fatal(err)
				}
				if path != target {
					if err := os.Symlink(tc.target, path); err != nil {
						t.Fatal(err)
					}
				}
				gitRun(t, repo, "add", ".")
				gitRun(t, repo, "commit", "-m", "add instructions")
				wt := prepareForTest(t, localDir)
				if _, err := InjectRuntimeConfig(wt.WorkDir, provider, TaskContextForEnv{}); err != nil {
					t.Fatal(err)
				}
				if err := wt.ProtectRuntimeConfig(provider); err != nil {
					t.Fatal(err)
				}
				if got := readFile(t, runtimeConfigPath(wt.WorkDir, provider)); !strings.Contains(got, runtimeMarkerBegin) {
					t.Fatal("runtime brief is not readable by the agent")
				}
				if got := gitRun(t, wt.Path, "status", "--porcelain"); got != "" {
					t.Fatalf("brief dirtied worktree: %s", got)
				}
				if got := gitRun(t, wt.Path, "diff"); got != "" {
					t.Fatalf("brief appears in diff: %s", got)
				}
				gitRun(t, wt.Path, "add", "-A")
				if got := gitRun(t, wt.Path, "diff", "--cached"); got != "" {
					t.Fatalf("git add staged brief: %s", got)
				}
				if err := os.WriteFile(filepath.Join(wt.Path, "tracked.txt"), []byte("agent change\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				gitRun(t, wt.Path, "commit", "-am", "agent change")
				rel, err := filepath.Rel(repo, target)
				if err != nil {
					t.Fatal(err)
				}
				rel = filepath.ToSlash(rel)
				if wt.RuntimeConfigSkipWorktree != rel {
					t.Fatalf("protected %q, want brief target %q", wt.RuntimeConfigSkipWorktree, rel)
				}
				if got := gitRun(t, wt.Path, "show", "HEAD:"+rel); got != strings.TrimSpace(original) {
					t.Fatalf("agent committed runtime brief: %s", got)
				}
				for _, entry := range []string{filepath.Base(path), tc.target} {
					entry = filepath.ToSlash(filepath.Join(subdir, entry))
					if got := gitRun(t, repo, "ls-files", "-v", "--", ":(literal)"+entry); !strings.HasPrefix(got, "H ") {
						t.Fatalf("user's index changed: %s", got)
					}
				}
				if err := wt.RestoreRuntimeConfigTracking(); err != nil {
					t.Fatal(err)
				}
				if got := gitRun(t, wt.Path, "ls-files", "-v", "--", ":(literal)"+rel); !strings.HasPrefix(got, "H ") {
					t.Fatalf("target tracking was not restored: %s", got)
				}
				if err := CleanupRuntimeConfig(wt.WorkDir, provider); err != nil {
					t.Fatal(err)
				}
				finalizeOK(t, wt)
				if got := readFile(t, path); got != original {
					t.Fatalf("user's instruction file changed: %q", got)
				}
			})
		}
	}
}

func TestWorktreeRuntimeConfigEditsSurviveFinalize(t *testing.T) {
	for _, provider := range []string{"codex", "claude"} {
		for _, agentCommit := range []bool{false, true} {
			t.Run(provider+"/"+map[bool]string{false: "auto commit", true: "leftover ref"}[agentCommit], func(t *testing.T) {
				repo := newTestRepo(t)
				if err := os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("Original instructions.\n"), 0o644); err != nil {
					t.Fatal(err)
				}
				if provider == "claude" {
					if err := os.Symlink("AGENTS.md", filepath.Join(repo, "CLAUDE.md")); err != nil {
						t.Fatal(err)
					}
				}
				gitRun(t, repo, "add", ".")
				gitRun(t, repo, "commit", "-m", "add instructions")
				wt := prepareForTest(t, repo)
				if _, err := InjectRuntimeConfig(wt.WorkDir, provider, TaskContextForEnv{}); err != nil {
					t.Fatal(err)
				}
				if err := wt.ProtectRuntimeConfig(provider); err != nil {
					t.Fatal(err)
				}
				path := filepath.Join(wt.WorkDir, "AGENTS.md")
				content := strings.Replace(readFile(t, path), "Original instructions.", "Updated instructions.", 1)
				if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
				if agentCommit {
					if err := os.WriteFile(filepath.Join(wt.Path, "tracked.txt"), []byte("agent change\n"), 0o644); err != nil {
						t.Fatal(err)
					}
					gitRun(t, wt.Path, "add", "-A")
					gitRun(t, wt.Path, "commit", "-m", "agent change")
				}
				if err := wt.RestoreRuntimeConfigTracking(); err != nil {
					t.Fatal(err)
				}
				if err := CleanupRuntimeConfig(wt.WorkDir, provider); err != nil {
					t.Fatal(err)
				}
				outcome := finalizeOK(t, wt)
				ref := outcome.Branch
				if agentCommit {
					ref = outcome.LeftoverRef
				}
				if ref == "" {
					t.Fatal("instruction edit was not preserved")
				}
				if got := gitRun(t, repo, "show", ref+":AGENTS.md"); got != "Updated instructions." {
					t.Fatalf("instruction edit lost or brief committed: %q", got)
				}
				if agentCommit {
					if got := gitRun(t, repo, "show", outcome.Branch+":AGENTS.md"); got != "Original instructions." {
						t.Fatalf("agent committed protected instructions: %q", got)
					}
				}
				if got := readFile(t, filepath.Join(repo, "AGENTS.md")); got != "Original instructions.\n" {
					t.Fatalf("user's instructions changed: %q", got)
				}
			})
		}
	}
}

func TestWorktreeRuntimeConfigSymlinkBoundaries(t *testing.T) {
	for _, targetKind := range []string{"parent in worktree", "untracked", "user checkout", "directory symlink", "sibling prefix"} {
		t.Run(targetKind, func(t *testing.T) {
			repo := newTestRepo(t)
			original := "User instructions.\n"
			if err := os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte(original), 0o644); err != nil {
				t.Fatal(err)
			}
			gitRun(t, repo, "add", ".")
			gitRun(t, repo, "commit", "-m", "add instructions")
			userIndex := readFile(t, filepath.Join(repo, ".git", "index"))
			wt := prepareForTest(t, repo)
			defer wt.Discard(worktreeTestLogger())
			target := filepath.Join(repo, "AGENTS.md")
			linkTarget := target
			switch targetKind {
			case "parent in worktree":
				wt.WorkDir = filepath.Join(wt.Path, "docs [guide]")
				if err := os.MkdirAll(wt.WorkDir, 0o755); err != nil {
					t.Fatal(err)
				}
				target = filepath.Join(wt.Path, "AGENTS.md")
				linkTarget = filepath.Join("..", "AGENTS.md")
			case "untracked":
				target = filepath.Join(wt.Path, "untracked.md")
				linkTarget = "untracked.md"
			case "directory symlink":
				if err := os.Symlink(repo, filepath.Join(wt.Path, "shared")); err != nil {
					t.Fatal(err)
				}
				linkTarget = filepath.Join("shared", "AGENTS.md")
			case "sibling prefix":
				outside := wt.Path + "-outside"
				if err := os.MkdirAll(outside, 0o755); err != nil {
					t.Fatal(err)
				}
				target = filepath.Join(outside, "AGENTS.md")
				linkTarget = target
			}
			if err := os.WriteFile(target, []byte(original), 0o644); err != nil {
				t.Fatal(err)
			}
			config := runtimeConfigPath(wt.WorkDir, "claude")
			if err := os.Symlink(linkTarget, config); err != nil {
				t.Fatal(err)
			}
			gitRun(t, wt.Path, "add", "--", config)
			if err := wt.ProtectRuntimeConfig("claude"); err != nil {
				t.Fatal(err)
			}
			want := ""
			if targetKind == "parent in worktree" {
				want = "AGENTS.md"
			}
			if wt.RuntimeConfigSkipWorktree != want {
				t.Fatalf("protected %q, want %q", wt.RuntimeConfigSkipWorktree, want)
			}
			if got := gitRun(t, wt.Path, "ls-files", "-v", "--", config); !strings.HasPrefix(got, "H ") {
				t.Fatalf("symlink itself was hidden: %s", got)
			}
			if err := wt.RestoreRuntimeConfigTracking(); err != nil {
				t.Fatal(err)
			}
			if got := gitRun(t, wt.Path, "ls-files", "-v", "--", "AGENTS.md"); !strings.HasPrefix(got, "H ") {
				t.Fatalf("target tracking was not restored: %s", got)
			}
			if got := readFile(t, target); got != original {
				t.Fatalf("target changed: %q", got)
			}
			if got := readFile(t, filepath.Join(repo, ".git", "index")); got != userIndex {
				t.Fatal("user's index bytes changed")
			}
		})
	}
}

func TestWorktreeRuntimeConfigTrackingRestoredOnAbort(t *testing.T) {
	repo := newTestRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("Instructions.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("AGENTS.md", filepath.Join(repo, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-m", "add instructions")
	wt := prepareForTest(t, repo)
	if _, err := InjectRuntimeConfig(wt.WorkDir, "claude", TaskContextForEnv{}); err != nil {
		t.Fatal(err)
	}
	if err := wt.ProtectRuntimeConfig("claude"); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(wt)
	if err != nil {
		t.Fatal(err)
	}
	var restored LocalWorktree
	if err := json.Unmarshal(data, &restored); err != nil {
		t.Fatal(err)
	}
	restored.AbortWithReason(errors.New("cleanup failed"))
	outcome, err := restored.Finalize(worktreeTestLogger())
	if err == nil || outcome.PreservedPath != wt.Path {
		t.Fatalf("Finalize = %+v, %v; want preserved worktree", outcome, err)
	}
	if got := gitRun(t, wt.Path, "ls-files", "-v", "--", "AGENTS.md"); !strings.HasPrefix(got, "H ") {
		t.Fatalf("skip-worktree survived abort: %s", got)
	}
	wt.Discard(worktreeTestLogger())
}

func TestWorktreeRuntimeConfigProtectionSkipsUntrackedFiles(t *testing.T) {
	repo := newTestRepo(t)
	wt := prepareForTest(t, repo)
	if _, err := InjectRuntimeConfig(wt.WorkDir, "claude", TaskContextForEnv{}); err != nil {
		t.Fatal(err)
	}
	if err := wt.ProtectRuntimeConfig("claude"); err != nil {
		t.Fatal(err)
	}
	if wt.RuntimeConfigSkipWorktree != "" {
		t.Fatal("untracked instruction file recorded as protected")
	}
	if err := CleanupRuntimeConfig(wt.WorkDir, "claude"); err != nil {
		t.Fatal(err)
	}
	finalizeOK(t, wt)
}

func TestWorktreeRuntimeConfigProtectionSkipsMissingFiles(t *testing.T) {
	wt := prepareForTest(t, newTestRepo(t))
	defer wt.Discard(worktreeTestLogger())
	if err := wt.ProtectRuntimeConfig("claude"); err != nil {
		t.Fatal(err)
	}
	if wt.RuntimeConfigSkipWorktree != "" {
		t.Fatal("missing instruction file recorded as protected")
	}
}

func TestWorktreeRuntimeConfigRestoreFailurePreservesWorktree(t *testing.T) {
	repo := newTestRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "AGENTS.md"), []byte("Instructions.\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("AGENTS.md", filepath.Join(repo, "CLAUDE.md")); err != nil {
		t.Fatal(err)
	}
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-m", "add instructions")
	wt := prepareForTest(t, repo)
	if err := wt.ProtectRuntimeConfig("claude"); err != nil {
		t.Fatal(err)
	}
	updated := "Updated instructions.\n"
	if err := os.WriteFile(filepath.Join(wt.Path, "AGENTS.md"), []byte(updated), 0o644); err != nil {
		t.Fatal(err)
	}
	gitDir := gitRun(t, wt.Path, "rev-parse", "--absolute-git-dir")
	lock := filepath.Join(gitDir, "index.lock")
	if err := os.WriteFile(lock, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	outcome, err := wt.Finalize(worktreeTestLogger())
	if err == nil || outcome.PreservedPath != wt.Path || outcome.Branch != "" {
		t.Fatalf("Finalize = %+v, %v; want preserved worktree without delivery", outcome, err)
	}
	if !strings.Contains(err.Error(), "the work is preserved in the worktree at "+wt.Path) {
		t.Fatalf("restore failure did not report the recovery path: %v", err)
	}
	if got := readFile(t, filepath.Join(wt.Path, "AGENTS.md")); got != updated {
		t.Fatalf("restore failure lost instruction edits: %q", got)
	}
	if wt.RuntimeConfigSkipWorktree == "" {
		t.Fatal("failed restore discarded the path needed to retry")
	}
	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	wt.Discard(worktreeTestLogger())
	if wt.RuntimeConfigSkipWorktree != "" {
		t.Fatal("discard did not restore tracking after the lock was released")
	}
}

// The agent's own `git add -A && git commit` must carry none of the files the
// daemon put in the worktree, and must still carry what the agent wrote next to
// them.
func TestWorktreeRuntimeFilesStayOutOfAgentCommits(t *testing.T) {
	for _, tc := range []struct {
		name, provider, subdir string
		tracked, linkedSkills  bool
	}{
		{name: "claude with instructions", provider: "claude", tracked: true},
		{name: "claude without instructions", provider: "claude"},
		{name: "codex with instructions", provider: "codex", tracked: true},
		{name: "codex without instructions", provider: "codex"},
		{name: "subdirectory with glob characters", provider: "claude", subdir: "docs [guide]"},
		{name: "linked skills directory", provider: "claude", linkedSkills: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			repo := newTestRepo(t)
			localDir := filepath.Join(repo, tc.subdir)
			writeFile(t, filepath.Join(localDir, "existing.txt"), "existing\n")
			if tc.tracked {
				writeFile(t, runtimeConfigPath(localDir, tc.provider), "Repository instructions.\n")
			}
			skills := ".claude/skills"
			if tc.linkedSkills {
				skills = "shared-skills"
				writeFile(t, filepath.Join(repo, skills, "team", "SKILL.md"), "# team\n")
				if err := os.Mkdir(filepath.Join(repo, ".claude"), 0o755); err != nil {
					t.Fatal(err)
				}
				symlinkOrSkip(t, filepath.Join("..", skills), filepath.Join(repo, ".claude", "skills"))
			}
			gitRun(t, repo, "add", ".")
			gitRun(t, repo, "commit", "-m", "set up")

			task := TaskContextForEnv{
				IssueID:     "issue-1",
				AgentSkills: []SkillContextForEnv{{ID: "skill-1", Name: "probe", Content: "# probe\n", Files: []SkillFileContextForEnv{{Path: "ref/a.md", Content: "a\n"}}}},
				ProjectID:   "project-1",
				ProjectResources: []ProjectResourceForEnv{{
					ID: "res-1", ResourceType: "github_repo", ResourceRef: json.RawMessage(`{"url":"https://example.com/r"}`),
				}},
			}
			env, err := Prepare(PrepareParams{
				WorkspacesRoot: t.TempDir(),
				WorkspaceID:    "ws-1",
				TaskID:         "11112222-3333-4444-5555-666677778888",
				AgentName:      "J",
				Provider:       tc.provider,
				LocalWorktree:  &LocalWorktreeParams{LocalPath: localDir},
				Task:           task,
			}, worktreeTestLogger())
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(env.ReleaseLock)
			wt := env.LocalWorktree
			if _, err := InjectRuntimeConfig(env.WorkDir, tc.provider, task); err != nil {
				t.Fatal(err)
			}
			if err := wt.ProtectRuntimeConfig(tc.provider); err != nil {
				t.Fatal(err)
			}
			patterns, err := wt.RuntimeFileGitExcludes(env.RootDir, tc.provider)
			if err != nil {
				t.Fatal(err)
			}
			agentEnv := map[string]string{"GIT_CONFIG_GLOBAL": os.DevNull}
			if err := ExcludeRuntimeFilesFromGit(agentEnv, env.WorkDir, env.RootDir, patterns...); err != nil {
				t.Fatal(err)
			}

			var want []string
			for _, rel := range []string{"feature.txt", skills + "/agent-made/SKILL.md", ".multica/worktree.toml", "pkg/CLAUDE.md", "pkg/AGENTS.md"} {
				writeFile(t, filepath.Join(env.WorkDir, rel), "agent work\n")
				want = append(want, filepath.ToSlash(filepath.Join(tc.subdir, rel)))
			}
			slices.Sort(want)
			for _, args := range [][]string{{"add", "-A"}, {"commit", "-m", "agent commit"}} {
				cmd := exec.Command("git", args...)
				cmd.Dir = wt.Path
				cmd.Env = os.Environ()
				for k, v := range agentEnv {
					cmd.Env = append(cmd.Env, k+"="+v)
				}
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v\n%s", args, err, out)
				}
			}

			if err := wt.RestoreRuntimeConfigTracking(); err != nil {
				t.Fatal(err)
			}
			if err := CleanupRuntimeConfig(env.WorkDir, tc.provider); err != nil {
				t.Fatal(err)
			}
			if err := CleanupSidecars(env.RootDir); err != nil {
				t.Fatal(err)
			}
			outcome := finalizeOK(t, wt)
			got := strings.Split(gitRun(t, repo, "-c", "core.quotePath=false", "diff", "--name-only", wt.BaseCommit, outcome.Branch), "\n")
			slices.Sort(got)
			if !slices.Equal(got, want) {
				t.Fatalf("the agent delivered %q, want %q", got, want)
			}
			if outcome.LeftoverRef != "" {
				t.Fatalf("runtime files were left over: %s", gitRun(t, repo, "show", "--stat", outcome.LeftoverRef))
			}
		})
	}
}
