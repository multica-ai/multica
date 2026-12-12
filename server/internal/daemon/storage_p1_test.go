package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

func TestMeasureTaskFootprintHardlinkDedupAndPnpmVirtualStore(t *testing.T) {
	root := t.TempDir()
	externalStore := filepath.Join(root, "external-pnpm-store")
	taskDir := filepath.Join(root, "ws-1", "task-1")
	if err := os.MkdirAll(externalStore, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(taskDir, "node_modules", ".pnpm", "pkg@1.0.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(taskDir, "node_modules", "pkg"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 1. Unique regular file inside taskDir (16 KiB).
	uniqueFile := filepath.Join(taskDir, "app.bin")
	if err := os.WriteFile(uniqueFile, bytes.Repeat([]byte("a"), 16*1024), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. Internal hardlink pair (both links live inside taskDir):
	//    apparent logical size = 32 KiB, reclaimable physical = ~16 KiB (counted once!).
	internalA := filepath.Join(taskDir, "dup-a.bin")
	internalB := filepath.Join(taskDir, "dup-b.bin")
	if err := os.WriteFile(internalA, bytes.Repeat([]byte("b"), 16*1024), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(internalA, internalB); err != nil {
		t.Fatalf("hardlink internal failed: %v", err)
	}

	// 3. External hardlink (one link in externalStore, one in taskDir):
	//    deleting taskDir does NOT free the inode, so reclaimable must exclude it.
	extFile := filepath.Join(externalStore, "shared.bin")
	taskLink := filepath.Join(taskDir, "ext-linked.bin")
	if err := os.WriteFile(extFile, bytes.Repeat([]byte("c"), 32*1024), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(extFile, taskLink); err != nil {
		t.Fatalf("hardlink external failed: %v", err)
	}

	// 4. pnpm virtual store (`node_modules/.modules.yaml` + `node_modules/.pnpm/...`):
	//    counted in apparent logical size, excluded from reclaimable bytes.
	if err := os.WriteFile(filepath.Join(taskDir, "node_modules", ".modules.yaml"), []byte("packageManager: pnpm\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskDir, "node_modules", ".pnpm", "pkg@1.0.0", "bundle.js"), bytes.Repeat([]byte("d"), 64*1024), 0o644); err != nil {
		t.Fatal(err)
	}

	matcher := newArtifactMatcher([]string{"node_modules"}, nil)
	m := measureTaskFootprint(taskDir, matcher)

	if !m.hasPnpmVirtualStore {
		t.Fatalf("expected hasPnpmVirtualStore=true")
	}
	// Apparent logical bytes must include all files (>= 16+32+32+64 = 144 KiB).
	if m.logicalBytes < 144*1024 {
		t.Fatalf("expected logicalBytes >= 144 KiB, got %d", m.logicalBytes)
	}
	// Reclaimable bytes must exclude both the external hardlink (32 KiB) and
	// the pnpm virtual store (64 KiB), and count the internal hardlink pair once.
	// So reclaimableBytes should be around 32 KiB (+ tiny .modules.yaml), strictly < 64 KiB.
	if m.reclaimableBytes >= 64*1024 {
		t.Fatalf("expected reclaimableBytes < 64 KiB after dedup & pnpm exclusion, got %d (physical=%d, logical=%d)",
			m.reclaimableBytes, m.physicalBytes, m.logicalBytes)
	}
	if m.reclaimableBytes < 16*1024 {
		t.Fatalf("expected reclaimableBytes to still include unique+internal files (>= 16 KiB), got %d", m.reclaimableBytes)
	}
}

func TestPruneClaudeOrphanSessionsStrictScopeAndGrace(t *testing.T) {
	base := t.TempDir()
	wsRoot := filepath.Join(base, "multica_workspaces")
	siblingRoot := filepath.Join(base, "multica_workspaces2")
	claudeDir := filepath.Join(base, ".claude")
	projectsDir := filepath.Join(claudeDir, "projects")

	liveTaskWorkdir := filepath.Join(wsRoot, "multica-ai-a548b2390cb2", "mul-10884-171e7f31e129", "workdir", "multica")
	activeTaskRoot := filepath.Join(wsRoot, "multica-ai-a548b2390cb2", "mul-99999-active123456")
	goneOldWorkdir := filepath.Join(wsRoot, "multica-ai-a548b2390cb2", "mul-10001-deadbeef1234", "workdir", "multica")
	goneRecentWorkdir := filepath.Join(wsRoot, "multica-ai-a548b2390cb2", "mul-10002-recent123456", "workdir", "multica")
	unrelatedProject := filepath.Join(siblingRoot, "user-repo")

	if err := os.MkdirAll(liveTaskWorkdir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(projectsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	oldTime := now.Add(-20 * 24 * time.Hour)
	recentTime := now.Add(-15 * time.Minute)

	makeProjectTranscript := func(cwd string, mtime time.Time) string {
		dir := filepath.Join(projectsDir, encodeTranscriptCwd(cwd))
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		f := filepath.Join(dir, "session.jsonl")
		if err := os.WriteFile(f, transcriptOwnershipLine(t, cwd), 0o644); err != nil {
			t.Fatal(err)
		}
		_ = os.Chtimes(f, mtime, mtime)
		_ = os.Chtimes(dir, mtime, mtime)
		return dir
	}

	liveTranscript := makeProjectTranscript(liveTaskWorkdir, oldTime)
	activeTranscript := makeProjectTranscript(filepath.Join(activeTaskRoot, "workdir", "multica"), oldTime)
	goneOldTranscript := makeProjectTranscript(goneOldWorkdir, oldTime)
	goneRecentTranscript := makeProjectTranscript(goneRecentWorkdir, recentTime)
	unrelatedTranscript := makeProjectTranscript(unrelatedProject, oldTime)

	removed, bytesReclaimed := PruneClaudeOrphanSessions(
		context.Background(),
		claudeDir,
		wsRoot,
		[]string{activeTaskRoot},
		14*24*time.Hour,
		1*time.Hour,
		now,
		100,
		slog.Default(),
	)

	if removed != 1 {
		t.Fatalf("expected exactly 1 orphan removed, got %d (bytes=%d)", removed, bytesReclaimed)
	}
	if _, err := os.Stat(goneOldTranscript); !os.IsNotExist(err) {
		t.Fatalf("expected goneOldTranscript deleted, err=%v", err)
	}
	for name, p := range map[string]string{
		"live":      liveTranscript,
		"active":    activeTranscript,
		"recent":    goneRecentTranscript,
		"unrelated": unrelatedTranscript,
	} {
		if _, err := os.Stat(p); err != nil {
			t.Fatalf("expected %s transcript preserved at %s, err=%v", name, p, err)
		}
	}
}

func TestTrashManagerAsyncRenameAndCrashRecovery(t *testing.T) {
	wsRoot := t.TempDir()
	tm := newTrashManager(wsRoot, slog.Default())

	// Pre-populate a crash leftover inside .gc-trash/ alongside an unrelated file.
	trashDir := filepath.Join(wsRoot, gcTrashDirName)
	leftover := filepath.Join(trashDir, gcTrashEntryPrefix+"12345-abcd-oldtask")
	unexpected := filepath.Join(trashDir, "keep-me-not-prefixed")
	if err := os.MkdirAll(leftover, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(leftover, "data.bin"), []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(unexpected, 0o755); err != nil {
		t.Fatal(err)
	}

	// Enqueue a target task directory — must vanish from original path immediately.
	target := filepath.Join(wsRoot, "ws-a", "task-to-delete")
	if err := os.MkdirAll(filepath.Join(target, "node_modules"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(target, "node_modules", "x.js"), []byte("console.log(1)"), 0o644); err != nil {
		t.Fatal(err)
	}

	queued, err := tm.Enqueue(target)
	if err != nil {
		t.Fatalf("Enqueue failed: %v", err)
	}
	if !queued {
		t.Fatalf("expected same-volume Enqueue to stage asynchronously")
	}
	if _, err := os.Lstat(target); !os.IsNotExist(err) {
		t.Fatalf("expected target path immediately gone after Enqueue, err=%v", err)
	}

	// Before drain, trash stats should report both the leftover and newly staged entry.
	pendingCount, _ := tm.Stats()
	if pendingCount != 2 {
		t.Fatalf("expected 2 staged trash entries before drain, got %d", pendingCount)
	}

	// Crash-recovery / background drain removes both gc-trash-* entries and leaves unexpected untouched.
	removed, failed := tm.DrainOnce(context.Background())
	if removed != 2 || failed != 0 {
		t.Fatalf("DrainOnce = (%d, %d), want (2, 0)", removed, failed)
	}
	if _, err := os.Stat(leftover); !os.IsNotExist(err) {
		t.Fatalf("expected crash leftover removed, err=%v", err)
	}
	if _, err := os.Stat(unexpected); err != nil {
		t.Fatalf("expected non-prefixed directory untouched, err=%v", err)
	}
	afterCount, _ := tm.Stats()
	if afterCount != 0 {
		t.Fatalf("expected 0 trash entries after drain, got %d", afterCount)
	}
}

func TestStorageHTTPHandlersSafetyAndClean(t *testing.T) {
	wsRoot := t.TempDir()
	wsID := "11111111-1111-1111-1111-111111111111"
	wsDir := filepath.Join(wsRoot, wsID)

	createOwnedTask := func(taskShort, taskID string) string {
		dir := filepath.Join(wsDir, taskShort)
		if err := os.MkdirAll(filepath.Join(dir, "node_modules"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "node_modules", "dep.js"), bytes.Repeat([]byte("z"), 8*1024), 0o644); err != nil {
			t.Fatal(err)
		}
		ownerBytes, err := json.Marshal(execenv.EnvRootOwner{WorkspaceID: wsID, TaskID: taskID})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".task_owner"), ownerBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		meta := execenv.GCMeta{
			Kind:        execenv.GCKindIssue,
			WorkspaceID: wsID,
			IssueID:     "issue-" + taskID,
			CompletedAt: time.Now().Add(-48 * time.Hour),
		}
		execenv.WriteGCMeta(dir, meta, slog.Default())
		return dir
	}

	cleanDir := createOwnedTask("mul-100-111111111111", "aaaaaaaa-1111-1111-1111-111111111111")
	activeDir := createOwnedTask("mul-101-222222222222", "bbbbbbbb-2222-2222-2222-222222222222")
	dirtyDir := createOwnedTask("mul-102-333333333333", "cccccccc-3333-3333-3333-333333333333")

	// Create a dirty git checkout inside dirtyDir so delete without force is refused.
	repoDir := filepath.Join(dirtyDir, "workdir", "sample")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	runGit := func(args ...string) {
		cmd := exec.Command("git", append([]string{"-C", repoDir}, args...)...)
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=Test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	runGit("init", "-b", "main")
	_ = os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte("v1\n"), 0o644)
	runGit("add", "a.txt")
	runGit("commit", "-m", "init")
	_ = os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte("uncommitted\n"), 0o644)

	d := New(Config{
		WorkspacesRoot:     wsRoot,
		GCArtifactPatterns: []string{"node_modules"},
		GCMaxBytes:         50 << 30,
		GCClaudeSessionTTL: 14 * 24 * time.Hour,
	}, slog.Default())
	if activeKey, err := envRootGuardKey(activeDir); err == nil {
		d.activeEnvRoots[activeKey] = 1
	}

	// 1. GET /disk-usage
	req := httptest.NewRequest(http.MethodGet, "/disk-usage?include_git=true&refresh=true", nil)
	rec := httptest.NewRecorder()
	d.diskUsageHandler()(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /disk-usage status=%d body=%s", rec.Code, rec.Body.String())
	}
	var report DiskUsageReport
	if err := json.Unmarshal(rec.Body.Bytes(), &report); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if report.TotalTaskCount != 3 {
		t.Fatalf("expected 3 tasks, got %d", report.TotalTaskCount)
	}

	// 2. POST /storage/clean refuses escaping path, active task, and dirty task without force.
	body, _ := json.Marshal(StorageCleanRequest{
		Mode:        "delete",
		TargetPaths: []string{filepath.Dir(wsRoot), activeDir, dirtyDir, cleanDir},
		Force:       false,
	})
	reqClean := httptest.NewRequest(http.MethodPost, "/storage/clean", bytes.NewReader(body))
	recClean := httptest.NewRecorder()
	d.storageCleanHandler()(recClean, reqClean)
	if recClean.Code != http.StatusOK {
		t.Fatalf("POST /storage/clean status=%d body=%s", recClean.Code, recClean.Body.String())
	}
	var cleanResp StorageCleanResponse
	if err := json.Unmarshal(recClean.Body.Bytes(), &cleanResp); err != nil {
		t.Fatalf("decode clean response: %v", err)
	}
	if cleanResp.TotalItems != 1 || cleanResp.Skipped != 3 {
		t.Fatalf("expected 1 deleted and 3 skipped, got %+v", cleanResp)
	}
	if _, err := os.Stat(cleanDir); !os.IsNotExist(err) {
		t.Fatalf("expected cleanDir removed, err=%v", err)
	}
	if _, err := os.Stat(activeDir); err != nil {
		t.Fatalf("expected activeDir preserved, err=%v", err)
	}
	if _, err := os.Stat(dirtyDir); err != nil {
		t.Fatalf("expected dirtyDir preserved without force, err=%v", err)
	}

	// 3. POST /storage/clean with force=true deletes dirtyDir cleanly.
	bodyForce, _ := json.Marshal(StorageCleanRequest{
		Mode:        "delete",
		TargetPaths: []string{dirtyDir},
		Force:       true,
	})
	reqForce := httptest.NewRequest(http.MethodPost, "/storage/clean", bytes.NewReader(bodyForce))
	recForce := httptest.NewRecorder()
	d.storageCleanHandler()(recForce, reqForce)
	if recForce.Code != http.StatusOK {
		t.Fatalf("POST /storage/clean force status=%d", recForce.Code)
	}
	if _, err := os.Stat(dirtyDir); !os.IsNotExist(err) {
		t.Fatalf("expected dirtyDir removed with force=true, err=%v", err)
	}

	// Clean up async trash so t.TempDir() tears down cleanly.
	d.trash.DrainOnce(context.Background())
}

func TestStorageCleanRepoCacheValidationAndArtifactsLock(t *testing.T) {
	wsRoot := t.TempDir()
	wsID := "22222222-2222-2222-2222-222222222222"
	reposWsDir := filepath.Join(wsRoot, reposDirName, wsID)

	// 1. Real bare repo cache (should be accepted & moved to .gc-trash).
	bareRepo := filepath.Join(reposWsDir, "demo-1234.git")
	if err := os.MkdirAll(bareRepo, 0o755); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("git", "init", "--bare", bareRepo).CombinedOutput(); err != nil {
		t.Fatalf("git init --bare failed: %v\n%s", err, out)
	}

	// 2. Shared cache directory `<bare>.shared` (must be rejected even though worktree count is 0).
	sharedDir := bareRepo + ".shared"
	if err := os.MkdirAll(filepath.Join(sharedDir, ".cache"), 0o755); err != nil {
		t.Fatal(err)
	}

	// 3. Plain non-bare directory inside .repos (must be rejected).
	notBare := filepath.Join(reposWsDir, "random-dir")
	if err := os.MkdirAll(notBare, 0o755); err != nil {
		t.Fatal(err)
	}

	// 4. Owned task directory for artifacts cleanup reservation check.
	taskDir := filepath.Join(wsRoot, wsID, "mul-200-444444444444")
	nmDir := filepath.Join(taskDir, "workdir", "node_modules")
	if err := os.MkdirAll(nmDir, 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(nmDir, "pkg.js"), []byte("x"), 0o644)
	ownerBytes, _ := json.Marshal(execenv.EnvRootOwner{
		WorkspaceID: wsID,
		TaskID:      "dddddddd-4444-4444-4444-444444444444",
	})
	_ = os.WriteFile(filepath.Join(taskDir, ".task_owner"), ownerBytes, 0o644)

	d := New(Config{
		WorkspacesRoot:     wsRoot,
		GCArtifactPatterns: []string{"node_modules"},
	}, slog.Default())

	// Repo cache clean: rejects sharedDir and notBare, removes real bareRepo.
	resp, err := d.CleanStorage(context.Background(), StorageCleanRequest{
		Mode:        "repo_cache",
		TargetPaths: []string{sharedDir, notBare, bareRepo},
	})
	if err != nil {
		t.Fatalf("CleanStorage repo_cache failed: %v", err)
	}
	if resp.TotalItems != 1 || resp.Skipped != 2 {
		t.Fatalf("expected 1 bare repo removed and 2 skipped, got %+v", resp)
	}
	if _, err := os.Stat(sharedDir); err != nil {
		t.Fatalf("shared directory must be preserved, err=%v", err)
	}
	if _, err := os.Stat(notBare); err != nil {
		t.Fatalf("non-bare directory must be preserved, err=%v", err)
	}
	if _, err := os.Stat(bareRepo); !os.IsNotExist(err) {
		t.Fatalf("expected bare repo removed, err=%v", err)
	}

	// Artifacts cleanup must respect active env-root reservation.
	release, ok := d.reserveEnvRootForGC(taskDir)
	if !ok {
		t.Fatal("failed to reserve env root for test")
	}
	artBlocked, err := d.CleanStorage(context.Background(), StorageCleanRequest{
		Mode:        "artifacts",
		TargetPaths: []string{taskDir},
	})
	release()
	if err != nil {
		t.Fatalf("CleanStorage artifacts failed: %v", err)
	}
	if artBlocked.TotalItems != 0 || artBlocked.Skipped != 1 {
		t.Fatalf("expected reserved task dir skipped during artifacts cleanup, got %+v", artBlocked)
	}
	if _, err := os.Stat(nmDir); err != nil {
		t.Fatalf("expected node_modules preserved while reserved, err=%v", err)
	}

	// Once released, artifacts cleanup removes node_modules asynchronously into .gc-trash.
	artOK, err := d.CleanStorage(context.Background(), StorageCleanRequest{
		Mode:        "artifacts",
		TargetPaths: []string{taskDir},
	})
	if err != nil {
		t.Fatalf("CleanStorage artifacts after release failed: %v", err)
	}
	if artOK.TotalItems != 1 {
		t.Fatalf("expected artifacts cleaned after release, got %+v", artOK)
	}
	if _, err := os.Stat(nmDir); !os.IsNotExist(err) {
		t.Fatalf("expected node_modules removed, err=%v", err)
	}

	d.trash.DrainOnce(context.Background())
}
