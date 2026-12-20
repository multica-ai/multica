package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

func TestRunGCRequirePushedRetainsUncommittedWork(t *testing.T) {
	configureGCPreservationTestEnvironment(t)
	t.Setenv("MULTICA_GC_REQUIRE_PUSHED", "true")
	d := newGCTestDaemon(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"issues":[{"id":"issue1","found":true,"status":"in_progress","category":"started"}]}`))
	}))
	cfg, err := LoadConfig(Overrides{ServerURL: "http://localhost:0", WorkspacesRoot: d.cfg.WorkspacesRoot})
	if err != nil {
		t.Fatal(err)
	}
	cfg.GCCompletedTaskTTL = time.Hour
	cfg.GCArtifactTTL = time.Hour
	d.cfg = cfg
	taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, "ws1", "task1", &execenv.GCMeta{
		Kind: execenv.GCKindIssue, IssueID: "issue1", TaskID: "task1", WorkspaceID: "ws1", CompletedAt: time.Now().Add(-48 * time.Hour),
	})
	repo := newPushedGCTestCheckout(t, taskDir, "workdir")
	file := filepath.Join(repo, "README.md")
	if err := os.WriteFile(file, []byte("uncommitted work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	artifacts := filepath.Join(repo, "node_modules")
	if err := os.MkdirAll(artifacts, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(artifacts, "cache"), []byte("regenerable"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repo, ".git", "info", "exclude"), []byte("node_modules/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	d.runGC(context.Background())
	got, err := os.ReadFile(file)
	if err != nil || string(got) != "uncommitted work\n" {
		t.Fatalf("requested preservation lost work: %q (%v)", got, err)
	}
	if _, err := os.Stat(artifacts); !os.IsNotExist(err) {
		t.Fatalf("preservation blocked eligible artifact cleanup: %v", err)
	}
}

func configureGCPreservationTestEnvironment(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("isolating the Git executable uses a symlink")
	}
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	stageFakeAgent(t)
	gitBin := t.TempDir()
	if err := os.Symlink(git, filepath.Join(gitBin, "git")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", os.Getenv("PATH")+string(os.PathListSeparator)+gitBin)
	redirectTestHome(t, t.TempDir())
	t.Setenv("SHELL", filepath.Join(t.TempDir(), "missing-shell"))
}

func TestRunGCRequirePushedRetainsStashedWork(t *testing.T) {
	configureGCPreservationTestEnvironment(t)
	d := newGCTestDaemon(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"issues":[{"id":"issue1","found":true,"status":"in_progress","category":"started"}]}`))
	}))
	d.cfg.GCRequirePushed = true
	d.cfg.GCCompletedTaskTTL = time.Hour
	d.cfg.GCArtifactTTL = 0
	taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, "ws1", "task1", &execenv.GCMeta{
		Kind: execenv.GCKindIssue, IssueID: "issue1", TaskID: "task1", WorkspaceID: "ws1", CompletedAt: time.Now().Add(-48 * time.Hour),
	})
	repo := newPushedGCTestCheckout(t, taskDir, "workdir")
	file := filepath.Join(repo, "README.md")
	const work = "work saved only in the stash\n"
	if err := os.WriteFile(file, []byte(work), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForGC(t, repo, "stash", "push", "-m", "unfinished work")

	d.runGC(context.Background())
	if _, err := os.Stat(taskDir); err != nil {
		t.Fatalf("cleanup removed a checkout containing stashed work: %v", err)
	}
	runGitForGC(t, repo, "stash", "apply")
	if got, err := os.ReadFile(file); err != nil || string(got) != work {
		t.Fatalf("stashed work could not be restored: %q (%v)", got, err)
	}
	runGitForGC(t, repo, "reset", "--hard", "HEAD")
	runGitForGC(t, repo, "stash", "drop")
	d.runGC(context.Background())
	if _, err := os.Stat(taskDir); !os.IsNotExist(err) {
		t.Fatalf("clean pushed checkout without a stash was retained: %v", err)
	}
}

func TestRunGCRequirePushedRetainsRebaseAutostash(t *testing.T) {
	configureGCPreservationTestEnvironment(t)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	d, taskDir, repo := externalWorktreeGCFixture(t, false)
	runGitForGC(t, repo, "commit", "--allow-empty", "-m", "second pushed commit")
	runGitForGC(t, repo, "push", "origin", "main")
	file := filepath.Join(repo, "README.md")
	const work = "saved only by the paused rebase\n"
	if err := os.WriteFile(file, []byte(work), 0o644); err != nil {
		t.Fatal(err)
	}

	// Stop before the first pick, with both HEAD and main already published.
	head := runGitForGC(t, repo, "rev-parse", "HEAD")
	t.Setenv("GIT_SEQUENCE_EDITOR", fmt.Sprintf(`printf 'break\npick %s\n' >`, head))
	runGitForGC(t, repo, "rebase", "-i", "--autostash", "HEAD~1")
	if status := runGitForGC(t, repo, "status", "--porcelain"); status != "" {
		t.Fatalf("expected a clean checkout during rebase, got %q", status)
	}
	if stash := runGitForGC(t, repo, "for-each-ref", "refs/stash"); stash != "" {
		t.Fatalf("expected no ordinary stash, got %q", stash)
	}

	for _, item := range d.RunManualGC(t.Context(), ManualGCOptions{DryRun: true}).Items {
		if item.Path == taskDir && item.Action == "remove_task_dir" {
			t.Error("preview selected a task with a paused rebase")
		}
	}
	d.runGC(t.Context())
	runGitForGC(t, repo, "rebase", "--abort")
	if got, err := os.ReadFile(file); err != nil || string(got) != work {
		t.Fatalf("aborting the rebase did not restore the autostash: %q (%v)", got, err)
	}
}

func TestRunGCSupersededTTLRequiresPushedWork(t *testing.T) {
	for _, tc := range []struct {
		name                                             string
		dirty, active, omitProof, recent, localDirectory bool
		malformed, unknownLifecycle                      bool
	}{
		{name: "pushed"},
		{name: "dirty", dirty: true},
		{name: "active root", active: true},
		{name: "older server", omitProof: true},
		{name: "not expired", recent: true},
		{name: "local directory", localDirectory: true},
		{name: "malformed proof", malformed: true},
		{name: "unknown lifecycle", unknownLifecycle: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			configureGCPreservationTestEnvironment(t)
			t.Setenv("MULTICA_GC_REQUIRE_PUSHED", "false")
			t.Setenv("MULTICA_GC_SUPERSEDED_TASK_TTL", "1h")
			d := newGCTestDaemon(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var input struct {
					TaskIDs []string `json:"task_ids"`
				}
				if err := json.NewDecoder(r.Body).Decode(&input); err != nil || len(input.TaskIDs) != 1 || input.TaskIDs[0] != "task1" {
					t.Errorf("task IDs missing from GC request: %+v, %v", input, err)
				}
				w.Header().Set("Content-Type", "application/json")
				item := map[string]any{"id": "issue1", "found": true, "status": "in_progress", "category": "started"}
				if !tc.omitProof {
					item["superseded_task_ids"] = []string{"task1"}
				}
				if tc.malformed {
					item["superseded_task_ids"] = false
				}
				if tc.unknownLifecycle {
					item["status"] = "future_status"
					item["category"] = "future_category"
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"issues": []any{item}})
			}))
			cfg, err := LoadConfig(Overrides{ServerURL: "http://localhost:0", WorkspacesRoot: d.cfg.WorkspacesRoot})
			if err != nil {
				t.Fatal(err)
			}
			cfg.GCCompletedTaskTTL = 0
			cfg.GCArtifactTTL = 0
			d.cfg = cfg
			completed := time.Now().Add(-48 * time.Hour)
			if tc.recent {
				completed = time.Now()
			}
			taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, "ws1", "task1", &execenv.GCMeta{
				Kind: execenv.GCKindIssue, IssueID: "issue1", TaskID: "task1", WorkspaceID: "ws1", CompletedAt: completed, LocalDirectory: tc.localDirectory,
			})
			if tc.active {
				defer d.markActiveEnvRoot(taskDir)()
			}
			repo := newPushedGCTestCheckout(t, taskDir, "workdir")
			if tc.dirty {
				if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("uncommitted work\n"), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			d.runGC(context.Background())
			_, err = os.Stat(taskDir)
			retain := tc.dirty || tc.active || tc.omitProof || tc.recent || tc.localDirectory || tc.malformed || tc.unknownLifecycle
			if retain && err != nil {
				t.Fatalf("superseded policy lost unpublished work: %v", err)
			}
			if !retain && !os.IsNotExist(err) {
				t.Fatalf("pushed superseded task not reclaimed: %v", err)
			}
		})
	}
}

func TestRunGCSupersededTasksAcrossBatchBoundary(t *testing.T) {
	requests := 0
	d := newGCTestDaemon(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		var input struct {
			IssueIDs []string `json:"issue_ids"`
			TaskIDs  []string `json:"task_ids"`
		}
		if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
			t.Error(err)
		}
		if len(input.IssueIDs) != 1 || len(input.TaskIDs) == 0 || len(input.TaskIDs) > 100 {
			t.Errorf("unbounded or incorrect GC batch: %+v", input)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"issues": []IssueGCCheckResult{{ID: "issue1", Found: true, Status: "in_progress", Category: "started", SupersededTaskIDs: input.TaskIDs}}})
	}))
	d.cfg.GCSupersededTaskTTL = time.Hour
	d.cfg.GCArtifactTTL = 0
	var first, last string
	for i := 0; i <= 100; i++ {
		taskID := fmt.Sprintf("task%04d", i)
		dir := createTaskDir(t, d.cfg.WorkspacesRoot, "ws1", taskID, &execenv.GCMeta{Kind: execenv.GCKindIssue, IssueID: "issue1", TaskID: taskID, WorkspaceID: "ws1", CompletedAt: time.Now().Add(-48 * time.Hour)})
		if i == 0 {
			first = dir
		}
		last = dir
	}
	d.runGC(context.Background())
	if requests != 2 {
		t.Fatalf("requests = %d, want two bounded batches", requests)
	}
	for _, dir := range []string{first, last} {
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("superseded decision lost across batches: %s (%v)", dir, err)
		}
	}
}

func newPushedGCTestCheckout(t *testing.T, taskDir, name string) string {
	t.Helper()
	repo := filepath.Join(taskDir, name)
	if err := os.Rename(createGCGitRepo(t), repo); err != nil {
		t.Fatal(err)
	}
	remote := filepath.Join(t.TempDir(), "remote.git")
	runGitForGC(t, "", "init", "--bare", remote)
	runGitForGC(t, repo, "remote", "add", "origin", remote)
	runGitForGC(t, repo, "push", "-u", "origin", "main")
	return repo
}

func TestTaskGitWorkRetentionReason(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*testing.T, string)
		want   string
	}{
		{name: "clean and pushed"},
		{name: "tracked modification", change: func(t *testing.T, repo string) {
			if err := os.WriteFile(filepath.Join(repo, "README.md"), []byte("new work\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, want: "uncommitted work"},
		{name: "untracked file", change: func(t *testing.T, repo string) {
			if err := os.WriteFile(filepath.Join(repo, "new.txt"), []byte("new work\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		}, want: "uncommitted work"},
		{name: "staged work", change: func(t *testing.T, repo string) {
			runGitForGC(t, repo, "rm", "README.md")
		}, want: "uncommitted work"},
		{name: "ignored build output", change: func(t *testing.T, repo string) {
			if err := os.WriteFile(filepath.Join(repo, ".git", "info", "exclude"), []byte("build.tmp\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(repo, "build.tmp"), []byte("cache"), 0o644); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "unpushed head", change: func(t *testing.T, repo string) {
			runGitForGC(t, repo, "commit", "--allow-empty", "-m", "local work")
		}, want: "unpushed commits"},
		{name: "unpushed side branch", change: func(t *testing.T, repo string) {
			runGitForGC(t, repo, "switch", "-c", "local-work")
			runGitForGC(t, repo, "commit", "--allow-empty", "-m", "local work")
			runGitForGC(t, repo, "switch", "main")
		}, want: "unpushed commits"},
		{name: "unpushed detached head", change: func(t *testing.T, repo string) {
			runGitForGC(t, repo, "switch", "--detach")
			runGitForGC(t, repo, "commit", "--allow-empty", "-m", "local work")
		}, want: "unpushed commits"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			repo := newPushedGCTestCheckout(t, root, "workdir")
			if tc.change != nil {
				tc.change(t, repo)
			}
			got, err := taskGitWorkRetentionReason(context.Background(), root)
			if err != nil || got != tc.want {
				t.Fatalf("retention = %q, %v; want %q", got, err, tc.want)
			}
		})
	}
}

func TestTaskGitWorkRetentionChecksEveryRepository(t *testing.T) {
	root := t.TempDir()
	newPushedGCTestCheckout(t, root, "first")
	second := newPushedGCTestCheckout(t, root, "second")
	runGitForGC(t, second, "commit", "--allow-empty", "-m", "unpublished work")
	if reason, err := taskGitWorkRetentionReason(context.Background(), root); err != nil || reason != "unpushed commits" {
		t.Fatalf("second checkout was not protected: %q, %v", reason, err)
	}
}

func TestTaskGitWorkRetentionChecksLinkedWorktrees(t *testing.T) {
	root := t.TempDir()
	main := newPushedGCTestCheckout(t, t.TempDir(), "main")
	linked := filepath.Join(root, "linked")
	runGitForGC(t, main, "worktree", "add", "-b", "linked-work", linked)
	if reason, err := taskGitWorkRetentionReason(context.Background(), root); reason != "" || err != nil {
		t.Fatalf("pushed linked checkout retained: %q, %v", reason, err)
	}
	gitDir := runGitForGC(t, linked, "rev-parse", "--absolute-git-dir")
	for _, name := range []string{"index.lock", "HEAD.lock"} {
		lock := filepath.Join(gitDir, name)
		if err := os.WriteFile(lock, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		if reason, err := taskGitWorkRetentionReason(t.Context(), root); reason != "active Git operation or lock" || err != nil {
			t.Fatalf("linked checkout with %s was not protected: %q, %v", name, reason, err)
		}
		if err := os.Remove(lock); err != nil {
			t.Fatal(err)
		}
	}
	runGitForGC(t, linked, "commit", "--allow-empty", "-m", "unpublished linked work")
	if reason, err := taskGitWorkRetentionReason(context.Background(), root); reason != "unpushed commits" || err != nil {
		t.Fatalf("linked checkout work not protected: %q, %v", reason, err)
	}
}

func TestTaskGitWorkRetentionFailsClosedOnInvalidRepository(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, ".git"), []byte("not a git directory"), 0o644); err != nil {
		t.Fatal(err)
	}
	if reason, err := taskGitWorkRetentionReason(context.Background(), root); reason != "repository status unavailable" || err == nil {
		t.Fatalf("invalid repository allowed cleanup: %q, %v", reason, err)
	}
}

func TestGCRequirePushedAppliesToQuotaOutsideWorkdir(t *testing.T) {
	for _, state := range []string{"dirty", "stash"} {
		t.Run(state, func(t *testing.T) {
			configureGCPreservationTestEnvironment(t)
			d := newGCTestDaemon(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"issues":[{"id":"issue1","found":true,"status":"done","category":"done","updated_at":"` + time.Now().Add(-time.Hour).UTC().Format(time.RFC3339) + `"}]}`))
			}))
			d.cfg.GCRequirePushed = true
			d.cfg.GCTTL = 24 * time.Hour
			d.cfg.GCCompletedTaskTTL = 14 * 24 * time.Hour
			d.cfg.GCArtifactTTL = 0
			taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, "ws1", "task1", &execenv.GCMeta{
				Kind: execenv.GCKindIssue, IssueID: "issue1", TaskID: "task1", WorkspaceID: "ws1", CompletedAt: time.Now().Add(-time.Hour),
			})
			if err := os.MkdirAll(filepath.Join(taskDir, "output"), 0o755); err != nil {
				t.Fatal(err)
			}
			repo := newPushedGCTestCheckout(t, taskDir, "output/repo")
			file := filepath.Join(repo, "README.md")
			const work = "unpublished retained output\n"
			if err := os.WriteFile(file, []byte(work), 0o644); err != nil {
				t.Fatal(err)
			}
			if state == "stash" {
				runGitForGC(t, repo, "stash", "push", "-m", "unfinished output")
			}
			preview := d.RunManualGC(context.Background(), ManualGCOptions{DryRun: true, HasMaxBytes: true, MaxBytes: 1})
			for _, item := range preview.Items {
				if item.Action == "remove_task_dir" && item.Path == taskDir {
					t.Error("quota preview ignores requested whole-directory Git preservation")
				}
			}
			d.RunManualGC(context.Background(), ManualGCOptions{HasMaxBytes: true, MaxBytes: 1})
			if state == "stash" {
				runGitForGC(t, repo, "stash", "pop")
			}
			if got, err := os.ReadFile(file); err != nil || string(got) != work {
				t.Fatalf("quota ignored requested Git preservation: %q (%v)", got, err)
			}
			runGitForGC(t, repo, "add", "README.md")
			runGitForGC(t, repo, "-c", "commit.gpgsign=false", "commit", "-m", "publish retained output")
			runGitForGC(t, repo, "push", "origin", "HEAD")
			d.RunManualGC(context.Background(), ManualGCOptions{HasMaxBytes: true, MaxBytes: 1})
			if _, err := os.Stat(taskDir); !os.IsNotExist(err) {
				t.Fatalf("quota did not reclaim the published control: %v", err)
			}
		})
	}
}
