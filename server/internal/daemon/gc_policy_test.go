package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
	"github.com/multica-ai/multica/server/internal/daemon/localenv"
	"github.com/multica-ai/multica/server/internal/daemon/repocache"
)

func TestDefaultGCArtifactPatterns_CoversExpectedEcosystems(t *testing.T) {
	t.Parallel()
	required := []string{
		"node_modules", ".next", ".turbo", "dist", "build", "out", ".vite", ".cache", ".nuxt", ".svelte-kit", "coverage",
		"target",
		".venv", "venv", "__pycache__", ".pytest_cache", ".mypy_cache", ".ruff_cache",
		"DerivedData", "Pods", ".gradle", ".dart_tool", ".build",
	}
	for _, want := range required {
		if !slices.Contains(DefaultGCArtifactPatterns, want) {
			t.Errorf("DefaultGCArtifactPatterns missing %q", want)
		}
	}
}

func TestCleanTaskArtifacts_ExpandedPatternsAndGitignoreProtection(t *testing.T) {
	t.Parallel()

	d := newGCTestDaemon(t, http.NewServeMux())
	taskDir := t.TempDir()
	repoDir := filepath.Join(taskDir, "workdir", "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGitForGC(t, repoDir, "init")
	// Only ignore dist/ and target/; deliberately do NOT ignore build/ or out/.
	if err := os.WriteFile(filepath.Join(repoDir, ".gitignore"), []byte("dist/\ntarget/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForGC(t, repoDir, "add", ".gitignore")
	runGitForGC(t, repoDir, "-c", "commit.gpgsign=false", "commit", "-m", "add gitignore")

	// Ignored ambiguous outputs -> must be removed.
	writeFile(t, filepath.Join(repoDir, "dist", "bundle.js"), 100)
	writeFile(t, filepath.Join(repoDir, "target", "debug", "app"), 200)
	// Unambiguous tool caches -> must be removed even without explicit .gitignore entry.
	writeFile(t, filepath.Join(repoDir, ".venv", "lib", "site.py"), 50)
	writeFile(t, filepath.Join(repoDir, "__pycache__", "mod.pyc"), 25)
	writeFile(t, filepath.Join(repoDir, ".gradle", "cache.bin"), 40)
	// Non-ignored ambiguous directory -> must be preserved to avoid deleting untracked source.
	writeFile(t, filepath.Join(repoDir, "build", "release.sh"), 30)
	writeFile(t, filepath.Join(repoDir, "out", "spec.txt"), 30)
	// Tracked file inside an unambiguous pattern -> must be preserved.
	writeFile(t, filepath.Join(repoDir, "Pods", "tracked.h"), 20)
	runGitForGC(t, repoDir, "add", "Pods/tracked.h")

	removed, _, perPattern := d.cleanTaskArtifacts(context.Background(), taskDir, DefaultGCArtifactPatterns)
	if removed != 5 {
		t.Fatalf("removed = %d (perPattern=%v), want 5", removed, perPattern)
	}
	for _, gone := range []string{"dist", "target", ".venv", "__pycache__", ".gradle"} {
		if _, err := os.Stat(filepath.Join(repoDir, gone)); !os.IsNotExist(err) {
			t.Errorf("expected %s to be removed, stat err = %v", gone, err)
		}
	}
	for _, kept := range []string{"build/release.sh", "out/spec.txt", "Pods/tracked.h"} {
		if _, err := os.Stat(filepath.Join(repoDir, filepath.FromSlash(kept))); err != nil {
			t.Errorf("expected %s to be preserved: %v", kept, err)
		}
	}
}

// setupRemoteAndBareCache initializes a remote repo with a main branch and a
// bare cache synced via repocache.Cache, returning (remoteDir, barePath, cache).
func setupRemoteAndBareCache(t *testing.T, workspacesRoot, wsID string) (string, string, *repocache.Cache) {
	t.Helper()
	remoteDir := t.TempDir()
	runGitForGC(t, remoteDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(remoteDir, "README.md"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForGC(t, remoteDir, "add", "README.md")
	runGitForGC(t, remoteDir, "-c", "commit.gpgsign=false", "commit", "-m", "initial")

	cache := repocache.New(filepath.Join(workspacesRoot, reposDirName), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err := cache.Sync(wsID, []repocache.RepoInfo{{URL: remoteDir}}); err != nil {
		t.Fatalf("cache.Sync: %v", err)
	}
	barePath := cache.Lookup(wsID, remoteDir)
	if barePath == "" {
		t.Fatal("expected bare repo cache")
	}
	return remoteDir, barePath, cache
}

func TestGC_GitAwareEarlyReclamationOnOpenIssue(t *testing.T) {
	t.Parallel()

	const wsID = "ws-git-aware"
	mux := http.NewServeMux()
	mux.HandleFunc("/api/daemon/workspaces/"+wsID+"/issues/gc-check", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			IssueIDs []string `json:"issue_ids"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		results := make([]map[string]any, 0, len(req.IssueIDs))
		for _, id := range req.IssueIDs {
			results = append(results, map[string]any{
				"id":         id,
				"found":      true,
				"status":     "in_review",
				"category":   "in_progress",
				"updated_at": time.Now().Add(-36 * time.Hour),
			})
		}
		json.NewEncoder(w).Encode(map[string]any{"issues": results})
	})

	d := newGCTestDaemon(t, mux)
	d.cfg.GCTTL = 24 * time.Hour
	d.cfg.GCUnchangedCheckoutTTL = 24 * time.Hour
	d.cfg.GCCompletedTaskTTL = 14 * 24 * time.Hour
	d.cfg.GCArtifactTTL = 12 * time.Hour

	remoteDir, barePath, cache := setupRemoteAndBareCache(t, d.cfg.WorkspacesRoot, wsID)
	d.repoCache = cache

	completedOld := time.Now().Add(-36 * time.Hour) // > 24h, << 14d

	newOpenTaskWithWorktree := func(dirName, issueID, taskID string, isolated bool) (string, string) {
		t.Helper()
		taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, wsID, dirName, &execenv.GCMeta{
			Kind:        execenv.GCKindIssue,
			IssueID:     issueID,
			WorkspaceID: wsID,
			TaskID:      taskID,
			CompletedAt: completedOld,
		})
		writeFile(t, filepath.Join(taskDir, "logs", "run.log"), 16)
		writeFile(t, filepath.Join(taskDir, "output", "summary.txt"), 16)
		workDir := filepath.Join(taskDir, "workdir")
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			t.Fatal(err)
		}
		res, err := cache.CreateWorktree(repocache.WorktreeParams{
			WorkspaceID:         wsID,
			RepoURL:             remoteDir,
			WorkDir:             workDir,
			AgentName:           "lambda",
			TaskID:              taskID,
			IsolatedGitMetadata: isolated,
		})
		if err != nil {
			t.Fatalf("CreateWorktree(%s): %v", dirName, err)
		}
		return taskDir, res.Path
	}

	// 1) Unchanged read-only checkout -> workdir/<repo> removed, logs/output preserved.
	unchangedDir, unchangedWT := newOpenTaskWithWorktree("t-unchanged", "iss-1", "11111111-1111-1111-1111-111111111111", false)

	// 2) Merged branch (fast-forward/merge into origin/main) -> whole task dir removed.
	mergedDir, mergedWT := newOpenTaskWithWorktree("t-merged", "iss-2", "22222222-2222-2222-2222-222222222222", false)
	if err := os.WriteFile(filepath.Join(mergedWT, "merged.txt"), []byte("merged\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForGC(t, mergedWT, "add", "merged.txt")
	runGitForGC(t, mergedWT, "-c", "commit.gpgsign=false", "commit", "-m", "feat: merged work")
	mergedBranch := strings.TrimSpace(runGitOutputForGC(t, mergedWT, "symbolic-ref", "--short", "HEAD"))
	// Merge commit into remote main and sync bare cache.
	runGitForGC(t, remoteDir, "fetch", barePath, mergedBranch)
	runGitForGC(t, remoteDir, "-c", "commit.gpgsign=false", "merge", "--no-ff", "-m", "merge PR", "FETCH_HEAD")

	// 3) Squash-merged branch (patch-equivalent commit on origin/main) -> whole task dir removed.
	squashDir, squashWT := newOpenTaskWithWorktree("t-squash", "iss-3", "33333333-3333-3333-3333-333333333333", false)
	if err := os.WriteFile(filepath.Join(squashWT, "squash.txt"), []byte("squash\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForGC(t, squashWT, "add", "squash.txt")
	runGitForGC(t, squashWT, "-c", "commit.gpgsign=false", "commit", "-m", "feat: squash work")
	if err := os.WriteFile(filepath.Join(remoteDir, "squash.txt"), []byte("squash\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForGC(t, remoteDir, "add", "squash.txt")
	runGitForGC(t, remoteDir, "-c", "commit.gpgsign=false", "commit", "-m", "feat: squash work (#42)")

	// 4) Dirty working tree -> must stay intact.
	dirtyDir, dirtyWT := newOpenTaskWithWorktree("t-dirty", "iss-4", "44444444-4444-4444-4444-444444444444", false)
	if err := os.WriteFile(filepath.Join(dirtyWT, "untracked.txt"), []byte("wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 5) Unpushed local commit -> must stay intact.
	unpushedDir, unpushedWT := newOpenTaskWithWorktree("t-unpushed", "iss-5", "55555555-5555-5555-5555-555555555555", false)
	if err := os.WriteFile(filepath.Join(unpushedWT, "local.txt"), []byte("unpushed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForGC(t, unpushedWT, "add", "local.txt")
	runGitForGC(t, unpushedWT, "-c", "commit.gpgsign=false", "commit", "-m", "wip unpushed")

	// 6) Pushed-but-unmerged PR branch -> must stay intact on open issue.
	pushedDir, pushedWT := newOpenTaskWithWorktree("t-pushed", "iss-6", "66666666-6666-6666-6666-666666666666", false)
	if err := os.WriteFile(filepath.Join(pushedWT, "pr.txt"), []byte("open pr\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForGC(t, pushedWT, "add", "pr.txt")
	runGitForGC(t, pushedWT, "-c", "commit.gpgsign=false", "commit", "-m", "open pr")
	pushedBranch := strings.TrimSpace(runGitOutputForGC(t, pushedWT, "symbolic-ref", "--short", "HEAD"))
	runGitForGC(t, remoteDir, "fetch", barePath, pushedBranch+":"+pushedBranch)

	// 7) Lockfile present (index.lock) -> fail-closed, must stay intact.
	lockedDir, lockedWT := newOpenTaskWithWorktree("t-locked", "iss-7", "77777777-7777-7777-7777-777777777777", false)
	lockedGitDir := strings.TrimSpace(runGitOutputForGC(t, lockedWT, "rev-parse", "--git-dir"))
	if !filepath.IsAbs(lockedGitDir) {
		lockedGitDir = filepath.Join(lockedWT, lockedGitDir)
	}
	if err := os.WriteFile(filepath.Join(lockedGitDir, "index.lock"), []byte("lock"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 8) Isolated checkout with stashed work -> fail-closed, must stay intact.
	stashedDir, stashedWT := newOpenTaskWithWorktree("t-stashed", "iss-8", "88888888-8888-8888-8888-888888888888", true)
	if err := os.WriteFile(filepath.Join(stashedWT, "README.md"), []byte("stashed change\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForGC(t, stashedWT, "stash", "push", "-m", "wip")

	// Refresh bare cache so origin/main and origin/<pushedBranch> are up to date.
	if err := cache.Fetch(barePath); err != nil {
		t.Fatalf("cache.Fetch: %v", err)
	}

	d.runGC(context.Background())

	// Verify unchanged checkout: workdir/<repo> removed, logs & output kept.
	if _, err := os.Stat(unchangedWT); !os.IsNotExist(err) {
		t.Errorf("unchanged checkout should be removed, stat err = %v", err)
	}
	for _, kept := range []string{"logs/run.log", "output/summary.txt", ".gc_meta.json"} {
		if _, err := os.Stat(filepath.Join(unchangedDir, filepath.FromSlash(kept))); err != nil {
			t.Errorf("unchanged task %s should be preserved: %v", kept, err)
		}
	}

	// Verify merged & squash-merged tasks: whole task dir removed.
	if _, err := os.Stat(mergedDir); !os.IsNotExist(err) {
		t.Errorf("merged branch task dir should be removed, stat err = %v", err)
	}
	if _, err := os.Stat(squashDir); !os.IsNotExist(err) {
		t.Errorf("squash-merged branch task dir should be removed, stat err = %v", err)
	}

	// Verify all protected checkouts survived.
	for name, wt := range map[string]string{
		"dirty":    dirtyWT,
		"unpushed": unpushedWT,
		"pushed":   pushedWT,
		"locked":   lockedWT,
		"stashed":  stashedWT,
	} {
		if _, err := os.Stat(wt); err != nil {
			t.Errorf("protected %s checkout was unexpectedly removed: %v", name, err)
		}
	}
	_ = dirtyDir
	_ = unpushedDir
	_ = pushedDir
	_ = lockedDir
	_ = stashedDir
}

func TestGC_ActiveChatIdleCheckoutReclamation(t *testing.T) {
	t.Parallel()

	const wsID = "ws-chat-idle"
	mux := http.NewServeMux()
	mux.HandleFunc("/api/daemon/chat-sessions/", func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{
			"status":     "active",
			"updated_at": time.Now().Add(-10 * 24 * time.Hour),
		})
	})

	d := newGCTestDaemon(t, mux)
	d.cfg.GCIdleChatCheckoutTTL = 7 * 24 * time.Hour
	d.cfg.GCArtifactTTL = 12 * time.Hour

	remoteDir, _, cache := setupRemoteAndBareCache(t, d.cfg.WorkspacesRoot, wsID)
	d.repoCache = cache

	makeChat := func(dirName, chatID, taskID string, completedAt time.Time) (string, string) {
		t.Helper()
		taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, wsID, dirName, &execenv.GCMeta{
			Kind:          execenv.GCKindChat,
			ChatSessionID: chatID,
			WorkspaceID:   wsID,
			TaskID:        taskID,
			CompletedAt:   completedAt,
		})
		writeFile(t, filepath.Join(taskDir, "logs", "chat.log"), 16)
		workDir := filepath.Join(taskDir, "workdir")
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			t.Fatal(err)
		}
		res, err := cache.CreateWorktree(repocache.WorktreeParams{
			WorkspaceID: wsID,
			RepoURL:     remoteDir,
			WorkDir:     workDir,
			AgentName:   "lambda",
			TaskID:      taskID,
		})
		if err != nil {
			t.Fatalf("CreateWorktree(%s): %v", dirName, err)
		}
		return taskDir, res.Path
	}

	oldTime := time.Now().Add(-10 * 24 * time.Hour)
	recentTime := time.Now().Add(-2 * 24 * time.Hour)

	idleCleanDir, idleCleanWT := makeChat("chat-clean", "cs-1", "11111111-1111-1111-1111-111111111111", oldTime)
	_, recentCleanWT := makeChat("chat-recent", "cs-2", "22222222-2222-2222-2222-222222222222", recentTime)
	_, idleDirtyWT := makeChat("chat-dirty", "cs-3", "33333333-3333-3333-3333-333333333333", oldTime)
	if err := os.WriteFile(filepath.Join(idleDirtyWT, "dirty.txt"), []byte("unsaved\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, idleUnpushedWT := makeChat("chat-unpushed", "cs-4", "44444444-4444-4444-4444-444444444444", oldTime)
	if err := os.WriteFile(filepath.Join(idleUnpushedWT, "local.txt"), []byte("unpushed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForGC(t, idleUnpushedWT, "add", "local.txt")
	runGitForGC(t, idleUnpushedWT, "-c", "commit.gpgsign=false", "commit", "-m", "local chat commit")

	activeChatDir, activeChatWT := makeChat("chat-active", "cs-5", "55555555-5555-5555-5555-555555555555", oldTime)
	defer d.markActiveEnvRoot(activeChatDir)()

	d.runGC(context.Background())

	if _, err := os.Stat(idleCleanWT); !os.IsNotExist(err) {
		t.Errorf("idle clean chat checkout should be removed, stat err = %v", err)
	}
	for _, kept := range []string{".gc_meta.json", "logs/chat.log"} {
		if _, err := os.Stat(filepath.Join(idleCleanDir, filepath.FromSlash(kept))); err != nil {
			t.Errorf("idle clean chat %s must be preserved: %v", kept, err)
		}
	}
	for name, wt := range map[string]string{
		"recent":   recentCleanWT,
		"dirty":    idleDirtyWT,
		"unpushed": idleUnpushedWT,
		"active":   activeChatWT,
	} {
		if _, err := os.Stat(wt); err != nil {
			t.Errorf("%s chat checkout should be preserved: %v", name, err)
		}
	}
}

func TestGC_DiskQuotaLRUPriorityAndProtections(t *testing.T) {
	t.Parallel()

	const wsID = "ws-quota"
	issueStatuses := map[string]string{
		"iss-terminal":  "done",
		"iss-artifacts": "in_progress",
		"iss-unchanged": "in_progress",
		"iss-pushed":    "in_progress",
		"iss-dirty":     "in_progress",
		"iss-unpushed":  "in_progress",
		"iss-active":    "in_progress",
		"iss-localenv":  "in_progress",
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/daemon/workspaces/"+wsID+"/issues/gc-check", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			IssueIDs []string `json:"issue_ids"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		results := make([]map[string]any, 0, len(req.IssueIDs))
		for _, id := range req.IssueIDs {
			st := issueStatuses[id]
			cat := "in_progress"
			if st == "done" {
				cat = "done"
			}
			results = append(results, map[string]any{
				"id":         id,
				"found":      true,
				"status":     st,
				"category":   cat,
				"updated_at": time.Now().Add(-1 * time.Hour), // within GCTTL so regular pass doesn't clean it
			})
		}
		json.NewEncoder(w).Encode(map[string]any{"issues": results})
	})

	d := newGCTestDaemon(t, mux)
	d.cfg.GCTTL = 24 * time.Hour
	d.cfg.GCUnchangedCheckoutTTL = 24 * time.Hour
	d.cfg.GCCompletedTaskTTL = 14 * 24 * time.Hour
	d.cfg.GCArtifactTTL = 12 * time.Hour

	remoteDir, barePath, cache := setupRemoteAndBareCache(t, d.cfg.WorkspacesRoot, wsID)
	d.repoCache = cache

	recentCompleted := time.Now().Add(-1 * time.Hour) // within all TTLs; only quota triggers eviction

	makeTask := func(dirName, issueID, taskID string, completedAt time.Time, withWT bool) (string, string) {
		t.Helper()
		taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, wsID, dirName, &execenv.GCMeta{
			Kind:        execenv.GCKindIssue,
			IssueID:     issueID,
			WorkspaceID: wsID,
			TaskID:      taskID,
			CompletedAt: completedAt,
		})
		if !withWT {
			return taskDir, ""
		}
		workDir := filepath.Join(taskDir, "workdir")
		if err := os.MkdirAll(workDir, 0o755); err != nil {
			t.Fatal(err)
		}
		res, err := cache.CreateWorktree(repocache.WorktreeParams{
			WorkspaceID: wsID,
			RepoURL:     remoteDir,
			WorkDir:     workDir,
			AgentName:   "lambda",
			TaskID:      taskID,
		})
		if err != nil {
			t.Fatalf("CreateWorktree(%s): %v", dirName, err)
		}
		return taskDir, res.Path
	}

	// Tier 1: terminal task dir (within GCTTL).
	termDir, _ := makeTask("t-term", "iss-terminal", "11111111-1111-1111-1111-111111111111", recentCompleted.Add(-10*time.Minute), false)
	writeFile(t, filepath.Join(termDir, "payload.bin"), 4096)

	// Tier 2: inactive task with regenerable artifacts.
	artDir, _ := makeTask("t-art", "iss-artifacts", "22222222-2222-2222-2222-222222222222", recentCompleted.Add(-9*time.Minute), false)
	writeFile(t, filepath.Join(artDir, "workdir", "node_modules", "pkg.js"), 4096)
	writeFile(t, filepath.Join(artDir, "logs", "keep.log"), 32)

	// Tier 3: clean unchanged checkout.
	_, unchangedWT := makeTask("t-unchanged", "iss-unchanged", "33333333-3333-3333-3333-333333333333", recentCompleted.Add(-8*time.Minute), true)

	// Tier 4: clean pushed-unmerged checkout.
	_, pushedWT := makeTask("t-pushed", "iss-pushed", "44444444-4444-4444-4444-444444444444", recentCompleted.Add(-7*time.Minute), true)
	writeFile(t, filepath.Join(pushedWT, "pr.txt"), 2048)
	runGitForGC(t, pushedWT, "add", "pr.txt")
	runGitForGC(t, pushedWT, "-c", "commit.gpgsign=false", "commit", "-m", "pushed commit")
	pushedBranch := strings.TrimSpace(runGitOutputForGC(t, pushedWT, "symbolic-ref", "--short", "HEAD"))
	runGitForGC(t, remoteDir, "fetch", barePath, pushedBranch+":"+pushedBranch)
	if err := cache.Fetch(barePath); err != nil {
		t.Fatalf("cache.Fetch: %v", err)
	}

	// Protected: dirty, unpushed, active task, active localenv.
	_, dirtyWT := makeTask("t-dirty", "iss-dirty", "55555555-5555-5555-5555-555555555555", recentCompleted.Add(-60*time.Minute), true)
	writeFile(t, filepath.Join(dirtyWT, "wip.txt"), 1024)

	_, unpushedWT := makeTask("t-unpushed", "iss-unpushed", "66666666-6666-6666-6666-666666666666", recentCompleted.Add(-60*time.Minute), true)
	writeFile(t, filepath.Join(unpushedWT, "local.txt"), 1024)
	runGitForGC(t, unpushedWT, "add", "local.txt")
	runGitForGC(t, unpushedWT, "-c", "commit.gpgsign=false", "commit", "-m", "unpushed")

	activeDir, activeWT := makeTask("t-active", "iss-active", "77777777-7777-7777-7777-777777777777", recentCompleted.Add(-60*time.Minute), true)
	defer d.markActiveEnvRoot(activeDir)()

	localEnvDir, localEnvWT := makeTask("t-localenv", "iss-localenv", "88888888-8888-8888-8888-888888888888", recentCompleted.Add(-60*time.Minute), true)
	d.environments.mu.Lock()
	d.environments.detected = []localenv.Environment{{Key: "dev", Dir: localEnvWT}}
	d.environments.mu.Unlock()
	defer func() {
		d.environments.mu.Lock()
		d.environments.detected = nil
		d.environments.mu.Unlock()
	}()
	_ = localEnvDir

	// Dry-run with a tiny quota (1 byte) must preview all 4 tiers in exact order
	// without deleting a single file.
	dryReport := d.RunManualGC(context.Background(), ManualGCOptions{
		DryRun:      true,
		MaxBytes:    1,
		HasMaxBytes: true,
	})
	if !dryReport.DryRun {
		t.Fatal("expected dry_run=true")
	}
	if len(dryReport.Items) < 4 {
		t.Fatalf("expected >=4 previewed items across all tiers, got %+v", dryReport.Items)
	}
	// Verify tier ordering in the preview report.
	tierOrder := make([]string, 0, len(dryReport.Items))
	for _, item := range dryReport.Items {
		tierOrder = append(tierOrder, item.Reason)
	}
	idxTier1 := indexContaining(tierOrder, "tier 1")
	idxTier2 := indexContaining(tierOrder, "tier 2")
	idxTier3 := indexContaining(tierOrder, "tier 3")
	idxTier4 := indexContaining(tierOrder, "tier 4")
	if !(idxTier1 >= 0 && idxTier1 < idxTier2 && idxTier2 < idxTier3 && idxTier3 < idxTier4) {
		t.Fatalf("LRU tier order wrong: %v", tierOrder)
	}
	// Confirm dry-run did not mutate disk.
	if _, err := os.Stat(termDir); err != nil {
		t.Fatalf("dry-run deleted terminal dir: %v", err)
	}
	if _, err := os.Stat(filepath.Join(artDir, "workdir", "node_modules")); err != nil {
		t.Fatalf("dry-run deleted artifacts: %v", err)
	}

	// Now apply with MaxBytes=1: all 4 eligible tiers are evicted, while all
	// protected targets (dirty, unpushed, active task, active localenv) survive!
	applyReport := d.RunManualGC(context.Background(), ManualGCOptions{
		DryRun:      false,
		MaxBytes:    1,
		HasMaxBytes: true,
	})
	if applyReport.TotalBytesReclaimed <= 0 {
		t.Fatalf("expected reclaimed bytes > 0, got %+v", applyReport)
	}
	if _, err := os.Stat(termDir); !os.IsNotExist(err) {
		t.Errorf("tier 1 terminal dir should be removed, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(artDir, "workdir", "node_modules")); !os.IsNotExist(err) {
		t.Errorf("tier 2 artifacts should be removed, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(artDir, "logs", "keep.log")); err != nil {
		t.Errorf("tier 2 must preserve logs: %v", err)
	}
	if _, err := os.Stat(unchangedWT); !os.IsNotExist(err) {
		t.Errorf("tier 3 unchanged checkout should be removed, stat err = %v", err)
	}
	if _, err := os.Stat(pushedWT); !os.IsNotExist(err) {
		t.Errorf("tier 4 pushed clean checkout should be removed, stat err = %v", err)
	}
	for name, wt := range map[string]string{
		"dirty":    dirtyWT,
		"unpushed": unpushedWT,
		"active":   activeWT,
		"localenv": localEnvWT,
	} {
		if _, err := os.Stat(wt); err != nil {
			t.Errorf("protected %s checkout was evicted under quota: %v", name, err)
		}
	}
}

func TestGCHandler_DryRunAndArtifactsOnly(t *testing.T) {
	t.Parallel()

	d := newGCTestDaemon(t, http.NewServeMux())
	taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, "ws1", "task-1", &execenv.GCMeta{
		Kind:        execenv.GCKindIssue,
		IssueID:     "iss-1",
		WorkspaceID: "ws1",
		CompletedAt: time.Now(),
	})
	writeFile(t, filepath.Join(taskDir, "workdir", "node_modules", "lib.js"), 128)
	writeFile(t, filepath.Join(taskDir, "logs", "run.log"), 16)

	handler := d.gcHandler()

	// Reject GET.
	getRec := httptest.NewRecorder()
	handler.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/gc", nil))
	if getRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /gc status = %d, want 405", getRec.Code)
	}

	// Reject negative max_bytes.
	badRec := httptest.NewRecorder()
	handler.ServeHTTP(badRec, httptest.NewRequest(http.MethodPost, "/gc", strings.NewReader(`{"has_max_bytes":true,"max_bytes":-1}`)))
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("negative max_bytes status = %d, want 400", badRec.Code)
	}

	// Dry-run artifacts-only.
	body, _ := json.Marshal(ManualGCOptions{DryRun: true, ArtifactsOnly: true})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/gc", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /gc dry-run status = %d: %s", rec.Code, rec.Body.String())
	}
	var dry ManualGCReport
	if err := json.NewDecoder(rec.Body).Decode(&dry); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !dry.ViaDaemon || !dry.DryRun || !dry.ArtifactsOnly || dry.TotalBytesReclaimed != 128 {
		t.Fatalf("unexpected dry-run report: %+v", dry)
	}
	if _, err := os.Stat(filepath.Join(taskDir, "workdir", "node_modules", "lib.js")); err != nil {
		t.Fatalf("dry-run modified disk: %v", err)
	}

	// Apply artifacts-only.
	body, _ = json.Marshal(ManualGCOptions{DryRun: false, ArtifactsOnly: true})
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/gc", bytes.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /gc apply status = %d: %s", rec.Code, rec.Body.String())
	}
	var applied ManualGCReport
	if err := json.NewDecoder(rec.Body).Decode(&applied); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if applied.TotalBytesReclaimed != 128 {
		t.Fatalf("applied reclaimed = %d, want 128", applied.TotalBytesReclaimed)
	}
	if _, err := os.Stat(filepath.Join(taskDir, "workdir", "node_modules")); !os.IsNotExist(err) {
		t.Fatalf("expected node_modules removed, stat err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(taskDir, "logs", "run.log")); err != nil {
		t.Fatalf("expected logs preserved: %v", err)
	}
}

func TestParseByteSize(t *testing.T) {
	t.Parallel()
	cases := []struct {
		in      string
		want    int64
		wantErr bool
	}{
		{"0", 0, false},
		{"1024", 1024, false},
		{"512B", 512, false},
		{"1K", 1024, false},
		{"1KiB", 1024, false},
		{"1KB", 1000, false},
		{"2.5MiB", 2621440, false},
		{"50GiB", 50 * 1024 * 1024 * 1024, false},
		{"20GB", 20 * 1000 * 1000 * 1000, false},
		{"", 0, true},
		{"-10G", 0, true},
		{"10XB", 0, true},
		{"abc", 0, true},
	}
	for _, tc := range cases {
		got, err := ParseByteSize(tc.in)
		if tc.wantErr {
			if err == nil {
				t.Errorf("ParseByteSize(%q) = %d, want error", tc.in, got)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseByteSize(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("ParseByteSize(%q) = %d, want %d", tc.in, got, tc.want)
		}
	}
}

func TestLoadConfig_NewGCSettings(t *testing.T) {
	stageFakeAgent(t)
	redirectTestHome(t, t.TempDir())
	t.Setenv("SHELL", filepath.Join(t.TempDir(), "missing-shell"))
	t.Setenv("MULTICA_GC_UNCHANGED_CHECKOUT_TTL", "18h")
	t.Setenv("MULTICA_GC_IDLE_CHAT_CHECKOUT_TTL", "5d")
	t.Setenv("MULTICA_GC_MAX_BYTES", "25GiB")
	t.Setenv("MULTICA_GC_REPO_PRUNE_AGE", "10d")
	t.Setenv("MULTICA_REPO_PARTIAL_CLONE", "false")

	cfg, err := LoadConfig(Overrides{ServerURL: "http://localhost:0", WorkspacesRoot: t.TempDir()})
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.GCUnchangedCheckoutTTL != 18*time.Hour {
		t.Errorf("GCUnchangedCheckoutTTL = %s, want 18h", cfg.GCUnchangedCheckoutTTL)
	}
	if cfg.GCIdleChatCheckoutTTL != 5*24*time.Hour {
		t.Errorf("GCIdleChatCheckoutTTL = %s, want 5d", cfg.GCIdleChatCheckoutTTL)
	}
	if cfg.GCMaxBytes != 25*1024*1024*1024 {
		t.Errorf("GCMaxBytes = %d, want 25GiB", cfg.GCMaxBytes)
	}
	if cfg.GCRepoMaintenancePruneAge != 10*24*time.Hour {
		t.Errorf("GCRepoMaintenancePruneAge = %s, want 10d", cfg.GCRepoMaintenancePruneAge)
	}
	if cfg.RepoCachePartialClone {
		t.Error("RepoCachePartialClone = true, want false")
	}
}

func runGitOutputForGC(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmdArgs := append([]string{"-C", dir}, args...)
	cmd := exec.Command("git", cmdArgs...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %s: %v", args, out, err)
	}
	return string(out)
}

func indexContaining(items []string, sub string) int {
	for i, s := range items {
		if strings.Contains(s, sub) {
			return i
		}
	}
	return -1
}

// Regression test for Must-fix 1: partial clones must never invoke `git cherry`
// (which triggers unlocked promisor lazy fetches and breaks --dry-run).
func TestInspectCheckoutGitState_PartialCloneSkipsGitCherryNoNetworkFetch(t *testing.T) {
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

	taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, "ws1", "t-partial", &execenv.GCMeta{
		Kind:        execenv.GCKindIssue,
		IssueID:     "iss-partial",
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

	// Make a local commit on the worktree AND a patch-equivalent commit on the
	// remote modifying the same file, then fetch refs/trees (without blobs) into
	// the partial bare cache.
	if err := os.WriteFile(filepath.Join(res.Path, "a.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForGC(t, res.Path, "add", "a.txt")
	runGitForGC(t, res.Path, "-c", "commit.gpgsign=false", "commit", "-m", "local change")

	if err := os.WriteFile(filepath.Join(srcDir, "a.txt"), []byte("v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForGC(t, srcDir, "add", "a.txt")
	runGitForGC(t, srcDir, "-c", "commit.gpgsign=false", "commit", "-m", "squash change")
	if err := cache.Fetch(barePath); err != nil {
		t.Fatalf("cache.Fetch: %v", err)
	}

	// Remove the remote so any promisor lazy fetch would fail, and snapshot the
	// pack directory to verify read-only inspection does not mutate it.
	if err := os.RemoveAll(srcDir); err != nil {
		t.Fatal(err)
	}
	objectsDir := filepath.Join(barePath, "objects")
	packDir := filepath.Join(objectsDir, "pack")
	beforePacks, _ := os.ReadDir(packDir)
	beforeLoose := countLooseObjects(t, objectsDir)

	if !isCheckoutPartialClone(context.Background(), res.Path) {
		t.Fatal("expected worktree backed by partial bare cache to be detected as partial clone")
	}
	got := inspectCheckoutGitState(context.Background(), res.Path)
	if got != checkoutStateMerged {
		t.Fatalf("inspectCheckoutGitState = %s, want merged (local merge-tree comparison without git cherry or lazy fetch)", got)
	}

	afterPacks, _ := os.ReadDir(packDir)
	if len(afterPacks) != len(beforePacks) {
		t.Fatalf("pack count changed from %d to %d during read-only inspection", len(beforePacks), len(afterPacks))
	}
	if afterLoose := countLooseObjects(t, objectsDir); afterLoose != beforeLoose {
		t.Fatalf("loose object count changed from %d to %d during read-only inspection", beforeLoose, afterLoose)
	}
}

// Regression test for Must-fix 2: generic artifact names outside Git checkouts
// fail closed, basename patterns stay scoped to workdir/, and local_directory
// tasks only reclaim managed subpaths under --artifacts-only and Quota Tier 2.
func TestCleanTaskArtifacts_ProtectsNonGitAmbiguousAndNonWorkdirDirs(t *testing.T) {
	t.Parallel()

	d := newGCTestDaemon(t, http.NewServeMux())
	taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, "ws1", "t-scope", &execenv.GCMeta{
		Kind:        execenv.GCKindIssue,
		IssueID:     "iss-scope",
		WorkspaceID: "ws1",
		CompletedAt: time.Now().Add(-24 * time.Hour),
	})

	// Generic names outside any Git checkout -> must be preserved (fail-closed).
	for _, name := range []string{"dist", "build", "out", "target", "venv", "coverage"} {
		writeFile(t, filepath.Join(taskDir, "workdir", name, "deliverable.txt"), 64)
	}
	// Non-workdir sibling subtrees -> must NEVER be touched by basename patterns.
	writeFile(t, filepath.Join(taskDir, "output", "build", "report.html"), 64)
	writeFile(t, filepath.Join(taskDir, "output", "node_modules", "keep.js"), 64)
	writeFile(t, filepath.Join(taskDir, "hermes-home", ".cache", "state.bin"), 64)
	writeFile(t, filepath.Join(taskDir, "codex-home", ".cache", "state.bin"), 64)
	// Exact managed subpath + unambiguous workdir cache -> SHOULD be removed.
	writeFile(t, filepath.Join(taskDir, "codex-home", ".sandbox-bin", "codex"), 128)
	writeFile(t, filepath.Join(taskDir, "workdir", "node_modules", "pkg.js"), 128)

	removed, _, _ := d.cleanTaskArtifacts(context.Background(), taskDir, DefaultGCArtifactPatterns)
	if removed != 2 {
		t.Fatalf("removed = %d, want 2 (workdir/node_modules + codex-home/.sandbox-bin)", removed)
	}
	for _, kept := range []string{
		"workdir/dist/deliverable.txt",
		"workdir/build/deliverable.txt",
		"workdir/out/deliverable.txt",
		"workdir/target/deliverable.txt",
		"workdir/venv/deliverable.txt",
		"workdir/coverage/deliverable.txt",
		"output/build/report.html",
		"output/node_modules/keep.js",
		"hermes-home/.cache/state.bin",
		"codex-home/.cache/state.bin",
	} {
		if _, err := os.Stat(filepath.Join(taskDir, filepath.FromSlash(kept))); err != nil {
			t.Errorf("expected %s to be preserved: %v", kept, err)
		}
	}
	for _, gone := range []string{"codex-home/.sandbox-bin", "workdir/node_modules"} {
		if _, err := os.Stat(filepath.Join(taskDir, filepath.FromSlash(gone))); !os.IsNotExist(err) {
			t.Errorf("expected %s to be removed, stat err = %v", gone, err)
		}
	}

	// LocalDirectory tasks under --artifacts-only and Quota Tier 2 must only
	// clean exact managed subpaths.
	localDir := createTaskDir(t, d.cfg.WorkspacesRoot, "ws1", "t-local", &execenv.GCMeta{
		Kind:           execenv.GCKindChat,
		ChatSessionID:  "cs-local",
		WorkspaceID:    "ws1",
		LocalDirectory: true,
		CompletedAt:    time.Now(),
	})
	writeFile(t, filepath.Join(localDir, "workdir", "node_modules", "stay.js"), 256)
	writeFile(t, filepath.Join(localDir, "codex-home", ".sandbox-bin", "codex"), 256)

	report := d.RunManualGC(context.Background(), ManualGCOptions{ArtifactsOnly: true})
	if report.TotalBytesReclaimed != 256 {
		t.Fatalf("artifacts-only reclaimed = %d, want 256 (managed cache only)", report.TotalBytesReclaimed)
	}
	if _, err := os.Stat(filepath.Join(localDir, "workdir", "node_modules", "stay.js")); err != nil {
		t.Fatalf("local_directory workdir/node_modules was removed under --artifacts-only: %v", err)
	}
	if _, err := os.Stat(filepath.Join(localDir, "codex-home", ".sandbox-bin")); !os.IsNotExist(err) {
		t.Fatalf("local_directory managed cache should be removed, stat err = %v", err)
	}

	// Re-seed managed cache and verify Quota Tier 2 respects the same boundary
	// on an active (non-hard-deleted) local_directory chat.
	d.SetClientToken("")
	writeFile(t, filepath.Join(localDir, "codex-home", ".sandbox-bin", "codex"), 256)
	_ = d.RunManualGC(context.Background(), ManualGCOptions{MaxBytes: 1, HasMaxBytes: true})
	if _, err := os.Stat(filepath.Join(localDir, "workdir", "node_modules", "stay.js")); err != nil {
		t.Fatalf("local_directory workdir/node_modules was removed under Quota Tier 2: %v", err)
	}
	if _, err := os.Stat(filepath.Join(localDir, "codex-home", ".sandbox-bin")); !os.IsNotExist(err) {
		t.Fatalf("local_directory managed cache should be removed under Quota Tier 2, stat err = %v", err)
	}
}

// Regression test for Must-fix 3: read-only pull/merge/rebase sync operations
// and detached-HEAD inspection must not misclassify a read-only checkout as
// merged, and merged-branch whole-dir deletion must re-verify under lock.
func TestInspectCheckoutGitState_ReadOnlySyncNotMergedAndTOCTOUReverify(t *testing.T) {
	t.Parallel()

	const wsID = "ws-sync-not-merged"
	d := newGCTestDaemon(t, http.NewServeMux())
	d.cfg.GCTTL = 24 * time.Hour
	remoteDir, barePath, cache := setupRemoteAndBareCache(t, d.cfg.WorkspacesRoot, wsID)
	d.repoCache = cache

	taskDir := createTaskDir(t, d.cfg.WorkspacesRoot, wsID, "t-ro-sync", &execenv.GCMeta{
		Kind:        execenv.GCKindIssue,
		IssueID:     "iss-ro",
		WorkspaceID: wsID,
		TaskID:      "11111111-1111-1111-1111-111111111111",
		CompletedAt: time.Now().Add(-48 * time.Hour),
	})
	workDir := filepath.Join(taskDir, "workdir")
	if err := os.MkdirAll(workDir, 0o755); err != nil {
		t.Fatal(err)
	}
	res, err := cache.CreateWorktree(repocache.WorktreeParams{
		WorkspaceID: wsID,
		RepoURL:     remoteDir,
		WorkDir:     workDir,
		AgentName:   "lambda",
		TaskID:      "11111111-1111-1111-1111-111111111111",
	})
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}

	// Advance remote main, fetch into bare cache, and fast-forward / rebase the
	// read-only task branch onto origin/main (records merge/rebase in reflog
	// without authoring any local commit).
	if err := os.WriteFile(filepath.Join(remoteDir, "upstream.txt"), []byte("upstream\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForGC(t, remoteDir, "add", "upstream.txt")
	runGitForGC(t, remoteDir, "-c", "commit.gpgsign=false", "commit", "-m", "upstream advance")
	if err := cache.Fetch(barePath); err != nil {
		t.Fatalf("cache.Fetch: %v", err)
	}
	runGitForGC(t, res.Path, "merge", "--ff-only", "origin/main")
	runGitForGC(t, res.Path, "rebase", "origin/main")

	if got := inspectCheckoutGitState(context.Background(), res.Path); got != checkoutStateUnchanged {
		t.Fatalf("read-only synced checkout state = %s, want unchanged (not merged)", got)
	}

	// Verify TOCTOU re-check aborts merged-branch deletion if a dirty file
	// appears between decision and execution.
	if err := os.WriteFile(filepath.Join(res.Path, "authored.txt"), []byte("work\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForGC(t, res.Path, "add", "authored.txt")
	runGitForGC(t, res.Path, "-c", "commit.gpgsign=false", "commit", "-m", "feat: authored")
	branch := strings.TrimSpace(runGitOutputForGC(t, res.Path, "symbolic-ref", "--short", "HEAD"))
	runGitForGC(t, remoteDir, "fetch", barePath, branch)
	runGitForGC(t, remoteDir, "-c", "commit.gpgsign=false", "merge", "--no-ff", "-m", "merge authored", "FETCH_HEAD")
	if err := cache.Fetch(barePath); err != nil {
		t.Fatalf("cache.Fetch: %v", err)
	}

	meta, _ := execenv.ReadGCMeta(taskDir)
	if !d.reverifyMergedTaskDirLocked(context.Background(), taskDir, meta) {
		t.Fatal("expected clean merged task dir to pass re-verification")
	}
	// Introduce an uncommitted edit before removal -> re-verification MUST abort.
	if err := os.WriteFile(filepath.Join(res.Path, "unsaved.txt"), []byte("wip\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if d.reverifyMergedTaskDirLocked(context.Background(), taskDir, meta) {
		t.Fatal("expected dirty checkout to fail merged-branch TOCTOU re-verification")
	}
}

// Regression test for Must-fix 4: a branch whose upstream @{u} tracks another
// local branch (refs/heads/...) must NOT be classified as pushed.
func TestInspectCheckoutGitState_LocalUpstreamTrackingNotTreatedAsPushed(t *testing.T) {
	t.Parallel()

	const wsID = "ws-local-upstream"
	d := newGCTestDaemon(t, http.NewServeMux())
	remoteDir, _, cache := setupRemoteAndBareCache(t, d.cfg.WorkspacesRoot, wsID)

	workDir := t.TempDir()
	res, err := cache.CreateWorktree(repocache.WorktreeParams{
		WorkspaceID:         wsID,
		RepoURL:             remoteDir,
		WorkDir:             workDir,
		AgentName:           "lambda",
		TaskID:              "11111111-1111-1111-1111-111111111111",
		IsolatedGitMetadata: true,
	})
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	if err := os.WriteFile(filepath.Join(res.Path, "local.txt"), []byte("unpushed\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitForGC(t, res.Path, "add", "local.txt")
	runGitForGC(t, res.Path, "-c", "commit.gpgsign=false", "commit", "-m", "local parent commit")
	parentBranch := strings.TrimSpace(runGitOutputForGC(t, res.Path, "symbolic-ref", "--short", "HEAD"))
	runGitForGC(t, res.Path, "checkout", "-b", "child-local", "--track", parentBranch)

	if got := inspectCheckoutGitState(context.Background(), res.Path); got != checkoutStateUnpushed {
		t.Fatalf("local-upstream branch state = %s, want unpushed", got)
	}
	_ = d
}

// Regression test for Must-fix 5: newly dispatched tasks that have not yet
// installed markActiveEnvRoot must block heavy git gc via pendingEnvRootMarks.
func TestMaintainRepoCache_DefersWhilePendingEnvRootMarkActive(t *testing.T) {
	t.Parallel()

	d := newGCTestDaemon(t, http.NewServeMux())
	sourceRepo := createGCGitRepo(t)
	barePath := filepath.Join(t.TempDir(), "pending-guard.git")
	runGitForGC(t, "", "clone", "--bare", sourceRepo, barePath)
	runGitForGC(t, "", "-C", barePath, "branch", "agent/stale/87654321", "HEAD")

	d.pendingEnvRootMarks.Store(1)
	d.maintainRepoCache(context.Background(), barePath, &gcStats{})
	if _, err := os.Stat(filepath.Join(barePath, repoMaintenanceMarker)); err != nil {
		t.Fatalf("heavy maintenance should defer while pendingEnvRootMarks > 0: %v", err)
	}

	d.pendingEnvRootMarks.Store(0)
	d.maintainRepoCache(context.Background(), barePath, &gcStats{})
	if _, err := os.Stat(filepath.Join(barePath, repoMaintenanceMarker)); !os.IsNotExist(err) {
		t.Fatalf("heavy maintenance should complete once pendingEnvRootMarks == 0, stat err = %v", err)
	}
}
