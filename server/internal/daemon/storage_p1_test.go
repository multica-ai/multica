package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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

func TestScanDiskUsageContextCancelsPromptly(t *testing.T) {
	wsRoot := t.TempDir()
	wsDir := filepath.Join(wsRoot, "11111111-1111-1111-1111-111111111111")
	if err := os.MkdirAll(filepath.Join(wsDir, "task-a"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "task-a", "file.bin"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := ScanDiskUsageContext(ctx, wsRoot, nil)
	if err == nil {
		t.Fatalf("expected cancelled context error, got nil")
	}
	if err != context.Canceled {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
}

func TestBuildStorageReportSingleflightAndBaseSnapshotReuse(t *testing.T) {
	wsRoot := t.TempDir()
	wsID := "11111111-1111-1111-1111-111111111111"
	taskDir := filepath.Join(wsRoot, wsID, "mul-300-555555555555")
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskDir, "payload.bin"), bytes.Repeat([]byte("a"), 4096), 0o644); err != nil {
		t.Fatal(err)
	}

	d := New(Config{
		WorkspacesRoot:     wsRoot,
		GCArtifactPatterns: []string{"node_modules"},
		GCClaudeSessionTTL: 0,
	}, slog.Default())
	defer d.stopStorageScan()

	// Concurrent callers share one in-flight scan cleanly under -race.
	const callers = 4
	results := make([]DiskUsageReport, callers)
	errs := make([]error, callers)
	done := make(chan int, callers)
	for i := range callers {
		go func(idx int) {
			results[idx], errs[idx] = d.BuildStorageReport(context.Background(), StorageReportOptions{
				IncludeGit: true,
				Refresh:    false,
			})
			done <- idx
		}(i)
	}
	for range callers {
		<-done
	}
	for i := range callers {
		if errs[i] != nil {
			t.Fatalf("caller %d failed: %v", i, errs[i])
		}
		if results[i].TotalTaskCount != 1 {
			t.Fatalf("caller %d got %d tasks, want 1", i, results[i].TotalTaskCount)
		}
	}

	// Invalidate cache, build base snapshot (IncludeGit: false), then request full
	// snapshot (IncludeGit: true) and verify Stage 2 reuses the base snapshot
	// instead of re-scanning (same GeneratedAt timestamp).
	d.invalidateStorageCache()
	baseReport, err := d.BuildStorageReport(context.Background(), StorageReportOptions{IncludeGit: false})
	if err != nil {
		t.Fatalf("base BuildStorageReport: %v", err)
	}
	if baseReport.Tasks[0].GitState != "unknown" {
		t.Fatalf("expected unknown git state on base snapshot, got %q", baseReport.Tasks[0].GitState)
	}
	fullReport, err := d.BuildStorageReport(context.Background(), StorageReportOptions{IncludeGit: true})
	if err != nil {
		t.Fatalf("full BuildStorageReport: %v", err)
	}
	if !fullReport.GeneratedAt.Equal(baseReport.GeneratedAt) {
		t.Fatalf("expected full report to reuse base snapshot GeneratedAt=%v, got %v", baseReport.GeneratedAt, fullReport.GeneratedAt)
	}
	if fullReport.Tasks[0].GitState != "no_repo" {
		t.Fatalf("expected enriched git state no_repo, got %q", fullReport.Tasks[0].GitState)
	}
}

func TestDiskUsageHandlerAsyncStateMachine(t *testing.T) {
	wsRoot := t.TempDir()
	wsID := "11111111-1111-1111-1111-111111111111"
	taskDir := filepath.Join(wsRoot, wsID, "mul-400-666666666666")
	if err := os.MkdirAll(taskDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(taskDir, "payload.bin"), bytes.Repeat([]byte("b"), 4096), 0o644); err != nil {
		t.Fatal(err)
	}

	d := New(Config{
		WorkspacesRoot:     wsRoot,
		GCArtifactPatterns: []string{"node_modules"},
		GCClaudeSessionTTL: 0,
	}, slog.Default())
	defer d.stopStorageScan()

	callAsync := func(query string) DiskUsageReport {
		req := httptest.NewRequest(http.MethodGet, "/disk-usage?"+query, nil)
		rec := httptest.NewRecorder()
		d.diskUsageHandler()(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /disk-usage?%s status=%d body=%s", query, rec.Code, rec.Body.String())
		}
		var rep DiskUsageReport
		if err := json.Unmarshal(rec.Body.Bytes(), &rep); err != nil {
			t.Fatalf("decode async report: %v", err)
		}
		return rep
	}

	// First async request starts a background scan and responds immediately.
	first := callAsync("include_git=false&refresh=false&async=true")
	if !first.Scanning && (first.HasSnapshot == nil || !*first.HasSnapshot) {
		t.Fatalf("expected first async call to either scan or return a snapshot, got %+v", first)
	}

	// Poll until complete.
	var final DiskUsageReport
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		rep := callAsync("include_git=true&refresh=false&async=true")
		if !rep.Scanning {
			final = rep
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if final.HasSnapshot == nil || !*final.HasSnapshot {
		t.Fatalf("expected completed snapshot after polling, got %+v", final)
	}
	if final.WithGit == nil || !*final.WithGit {
		t.Fatalf("expected with_git=true on completed async snapshot, got %+v", final)
	}
	if final.TotalTaskCount != 1 {
		t.Fatalf("expected 1 task in async report, got %d", final.TotalTaskCount)
	}

	// Invalidate while a background refresh runs; stale generation must not block new scans.
	d.invalidateStorageCache()
	afterInvalidate := callAsync("include_git=true&refresh=false&async=true")
	if !afterInvalidate.Scanning {
		t.Fatalf("expected scanning=true after cache invalidation, got %+v", afterInvalidate)
	}
	d.stopStorageScan()
}

func TestGetStorageReportAsyncSurfacesErrorsWithSnapshots(t *testing.T) {
	notADir := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(notADir, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	waitIdle := func(d *Daemon) {
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			d.storageCache.mu.Lock()
			busy := d.storageCache.inFlight != nil
			d.storageCache.mu.Unlock()
			if !busy {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("timed out waiting for background storage scan to finish")
	}

	t.Run("1a stale fullReport surfaces error instead of looping", func(t *testing.T) {
		d := New(Config{WorkspacesRoot: notADir, GCClaudeSessionTTL: 0}, slog.Default())
		defer d.stopStorageScan()

		d.storageCache.mu.Lock()
		d.storageCache.fullReport = DiskUsageReport{WorkspacesRoot: notADir, TotalTaskCount: 2}
		d.storageCache.fullGeneratedAt = time.Now().Add(-3 * time.Minute)
		d.storageCache.mu.Unlock()

		first := d.GetStorageReportAsync(StorageReportOptions{Refresh: false})
		if !first.Scanning || first.HasSnapshot == nil || !*first.HasSnapshot {
			t.Fatalf("expected scanning with stale snapshot, got %+v", first)
		}
		waitIdle(d)

		second := d.GetStorageReportAsync(StorageReportOptions{Refresh: false})
		if second.Scanning {
			t.Fatalf("expected scanning=false on surfaced error, got %+v", second)
		}
		if second.ScanError == "" {
			t.Fatalf("expected non-empty scan_error for stale snapshot failure, got %+v", second)
		}
		if second.HasSnapshot == nil || !*second.HasSnapshot || second.TotalTaskCount != 2 {
			t.Fatalf("expected stale snapshot preserved alongside error, got %+v", second)
		}
	})

	t.Run("1b fresh fullReport surfaces manual refresh error", func(t *testing.T) {
		d := New(Config{WorkspacesRoot: notADir, GCClaudeSessionTTL: 0}, slog.Default())
		defer d.stopStorageScan()

		d.storageCache.mu.Lock()
		d.storageCache.fullReport = DiskUsageReport{WorkspacesRoot: notADir, TotalTaskCount: 3}
		d.storageCache.fullGeneratedAt = time.Now()
		d.storageCache.mu.Unlock()

		first := d.GetStorageReportAsync(StorageReportOptions{Refresh: true})
		if !first.Scanning {
			t.Fatalf("expected scanning=true on manual refresh, got %+v", first)
		}
		waitIdle(d)

		second := d.GetStorageReportAsync(StorageReportOptions{Refresh: false})
		if second.Scanning {
			t.Fatalf("expected scanning=false after failed refresh, got %+v", second)
		}
		if second.ScanError == "" {
			t.Fatalf("expected refresh error surfaced on fresh snapshot, got %+v", second)
		}
		if second.TotalTaskCount != 3 {
			t.Fatalf("expected fresh snapshot preserved, got %+v", second)
		}

		// Every poller within TTL sees the failure; explicit refresh clears it and starts a new scan.
		third := d.GetStorageReportAsync(StorageReportOptions{Refresh: false})
		if third.Scanning || third.ScanError != second.ScanError {
			t.Fatalf("expected second poller to also see ScanError=%q, got %+v", second.ScanError, third)
		}
		retried := d.GetStorageReportAsync(StorageReportOptions{Refresh: true})
		if !retried.Scanning || retried.ScanError != "" {
			t.Fatalf("expected explicit refresh to clear error and start scanning, got %+v", retried)
		}
		waitIdle(d)
	})

	t.Run("1c fresh baseReport surfaces Stage 2 timeout with scan_timeout code", func(t *testing.T) {
		d := New(Config{WorkspacesRoot: t.TempDir(), GCClaudeSessionTTL: 0}, slog.Default())
		defer d.stopStorageScan()

		d.storageCache.mu.Lock()
		d.storageCache.baseReport = DiskUsageReport{WorkspacesRoot: d.cfg.WorkspacesRoot, TotalTaskCount: 4}
		d.storageCache.baseGeneratedAt = time.Now()
		d.storageCache.lastError = context.DeadlineExceeded.Error()
		d.storageCache.lastErrorCode = "scan_timeout"
		d.storageCache.lastErrorAt = time.Now()
		d.storageCache.mu.Unlock()

		rep := d.GetStorageReportAsync(StorageReportOptions{IncludeGit: true, Refresh: false})
		if rep.Scanning {
			t.Fatalf("expected scanning=false instead of restarting Stage 2, got %+v", rep)
		}
		if rep.ScanError != context.DeadlineExceeded.Error() || rep.ScanErrorCode != "scan_timeout" {
			t.Fatalf("expected scan_timeout error surfaced, got error=%q code=%q", rep.ScanError, rep.ScanErrorCode)
		}
		if rep.HasSnapshot == nil || !*rep.HasSnapshot || rep.WithGit == nil || *rep.WithGit {
			t.Fatalf("expected base snapshot metadata preserved, got %+v", rep)
		}
	})
}

func TestBuildStorageReportSyncWaiterSurvivesSupersedeAndInvalidate(t *testing.T) {
	wsRoot := t.TempDir()

	t.Run("survives Refresh supersede without returning context.Canceled", func(t *testing.T) {
		d := New(Config{WorkspacesRoot: wsRoot, GCClaudeSessionTTL: 0}, slog.Default())
		defer d.stopStorageScan()

		firstStarted := make(chan struct{})
		var calls int32
		d.storageCache.scanDiskUsageFn = func(ctx context.Context, root string, _ []string, _ []string, _ func(int, int)) (DiskUsageReport, error) {
			d.storageCache.mu.Lock()
			calls++
			n := calls
			d.storageCache.mu.Unlock()
			if n == 1 {
				close(firstStarted)
				<-ctx.Done()
				return DiskUsageReport{}, ctx.Err()
			}
			return DiskUsageReport{WorkspacesRoot: root, TotalTaskCount: 7}, nil
		}

		waiterErr := make(chan error, 1)
		waiterRep := make(chan DiskUsageReport, 1)
		go func() {
			rep, err := d.BuildStorageReport(context.Background(), StorageReportOptions{IncludeGit: false})
			waiterRep <- rep
			waiterErr <- err
		}()

		<-firstStarted
		refreshed, err := d.BuildStorageReport(context.Background(), StorageReportOptions{IncludeGit: false, Refresh: true})
		if err != nil {
			t.Fatalf("refresh BuildStorageReport failed: %v", err)
		}
		if refreshed.TotalTaskCount != 7 {
			t.Fatalf("expected refreshed report TotalTaskCount=7, got %d", refreshed.TotalTaskCount)
		}
		if err := <-waiterErr; err != nil {
			t.Fatalf("superseded sync waiter returned error: %v", err)
		}
		if rep := <-waiterRep; rep.TotalTaskCount != 7 {
			t.Fatalf("expected waiter to receive new report TotalTaskCount=7, got %d", rep.TotalTaskCount)
		}
	})

	t.Run("survives invalidateStorageCache without returning HTTP 500", func(t *testing.T) {
		d := New(Config{WorkspacesRoot: wsRoot, GCClaudeSessionTTL: 0}, slog.Default())
		defer d.stopStorageScan()

		firstStarted := make(chan struct{})
		var calls int
		d.storageCache.scanDiskUsageFn = func(ctx context.Context, root string, _ []string, _ []string, _ func(int, int)) (DiskUsageReport, error) {
			d.storageCache.mu.Lock()
			calls++
			n := calls
			d.storageCache.mu.Unlock()
			if n == 1 {
				close(firstStarted)
				<-ctx.Done()
				return DiskUsageReport{}, ctx.Err()
			}
			return DiskUsageReport{WorkspacesRoot: root, TotalTaskCount: 9}, nil
		}

		respCode := make(chan int, 1)
		go func() {
			req := httptest.NewRequest(http.MethodGet, "/disk-usage?include_git=false", nil)
			rec := httptest.NewRecorder()
			d.diskUsageHandler()(rec, req)
			respCode <- rec.Code
		}()

		<-firstStarted
		d.invalidateStorageCache()

		if code := <-respCode; code != http.StatusOK {
			t.Fatalf("expected HTTP 200 after cache invalidation, got %d", code)
		}
	})

	t.Run("returns context.Canceled when caller ctx is cancelled", func(t *testing.T) {
		d := New(Config{WorkspacesRoot: wsRoot, GCClaudeSessionTTL: 0}, slog.Default())
		defer d.stopStorageScan()

		started := make(chan struct{})
		d.storageCache.scanDiskUsageFn = func(ctx context.Context, _ string, _ []string, _ []string, _ func(int, int)) (DiskUsageReport, error) {
			close(started)
			<-ctx.Done()
			return DiskUsageReport{}, ctx.Err()
		}

		callerCtx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			_, err := d.BuildStorageReport(callerCtx, StorageReportOptions{IncludeGit: false})
			errCh <- err
		}()
		<-started
		cancel()
		if err := <-errCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled when caller ctx cancelled, got %v", err)
		}
	})
}

func TestStorageReviewRegressions(t *testing.T) {
	t.Run("disk-only caller wakes on baseDone without waiting for upgraded Git stage", func(t *testing.T) {
		d := New(Config{WorkspacesRoot: t.TempDir(), GCClaudeSessionTTL: 0}, slog.Default())
		defer d.stopStorageScan()

		stage1Started := make(chan struct{})
		releaseStage1 := make(chan struct{})
		stage2Started := make(chan struct{})
		releaseStage2 := make(chan struct{})
		t.Cleanup(func() {
			select {
			case <-releaseStage1:
			default:
				close(releaseStage1)
			}
			select {
			case <-releaseStage2:
			default:
				close(releaseStage2)
			}
		})

		d.storageCache.scanDiskUsageFn = func(_ context.Context, root string, _ []string, _ []string, _ func(int, int)) (DiskUsageReport, error) {
			close(stage1Started)
			<-releaseStage1
			return DiskUsageReport{
				WorkspacesRoot: root,
				TotalTaskCount: 2,
				Tasks:          []TaskDiskUsage{{Path: filepath.Join(root, "ws", "t1")}},
			}, nil
		}
		d.storageCache.enrichGitFn = func(_ context.Context, base DiskUsageReport, _ func(int, int)) (DiskUsageReport, error) {
			close(stage2Started)
			<-releaseStage2
			out := cloneDiskUsageReport(base)
			out.TotalTaskCount = 2
			out.Tasks[0].GitState = "clean"
			return out, nil
		}

		diskDone := make(chan DiskUsageReport, 1)
		diskErr := make(chan error, 1)
		go func() {
			rep, err := d.BuildStorageReport(context.Background(), StorageReportOptions{IncludeGit: false})
			diskDone <- rep
			diskErr <- err
		}()

		<-stage1Started
		gitDone := make(chan DiskUsageReport, 1)
		gitErr := make(chan error, 1)
		go func() {
			rep, err := d.BuildStorageReport(context.Background(), StorageReportOptions{IncludeGit: true})
			gitDone <- rep
			gitErr <- err
		}()

		// Wait until the Git caller has attached and upgraded the in-flight job.
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			d.storageCache.mu.Lock()
			upgraded := d.storageCache.inFlight != nil && d.storageCache.inFlight.includeGit
			d.storageCache.mu.Unlock()
			if upgraded {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		close(releaseStage1)
		<-stage2Started

		select {
		case err := <-diskErr:
			if err != nil {
				t.Fatalf("disk-only caller failed: %v", err)
			}
			rep := <-diskDone
			if rep.TotalTaskCount != 2 {
				t.Fatalf("expected disk-only base report TotalTaskCount=2, got %d", rep.TotalTaskCount)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("disk-only caller blocked waiting for Stage 2 Git enrichment")
		}

		// Git caller must still be waiting while Stage 2 is blocked.
		select {
		case <-gitErr:
			t.Fatal("git caller returned before Stage 2 finished")
		default:
		}

		close(releaseStage2)
		if err := <-gitErr; err != nil {
			t.Fatalf("git caller failed: %v", err)
		}
		if rep := <-gitDone; len(rep.Tasks) != 1 || rep.Tasks[0].GitState != "clean" {
			t.Fatalf("expected git caller to receive enriched report, got %+v", rep.Tasks)
		}
	})

	t.Run("newer base report is not hidden by older full report and superseded refresh never returns pre-refresh cache", func(t *testing.T) {
		d := New(Config{WorkspacesRoot: t.TempDir(), GCClaudeSessionTTL: 0}, slog.Default())
		defer d.stopStorageScan()

		var scanCount int
		stage1Block := make(chan struct{})
		close(stage1Block)
		stage2Started := make(chan struct{}, 4)
		stage2Release := make(chan struct{})
		var blockStage2 bool

		d.storageCache.scanDiskUsageFn = func(_ context.Context, root string, _ []string, _ []string, _ func(int, int)) (DiskUsageReport, error) {
			d.storageCache.mu.Lock()
			scanCount++
			n := scanCount
			d.storageCache.mu.Unlock()
			<-stage1Block
			return DiskUsageReport{WorkspacesRoot: root, TotalTaskCount: n}, nil
		}
		d.storageCache.enrichGitFn = func(ctx context.Context, base DiskUsageReport, _ func(int, int)) (DiskUsageReport, error) {
			d.storageCache.mu.Lock()
			shouldBlock := blockStage2
			d.storageCache.mu.Unlock()
			if shouldBlock {
				stage2Started <- struct{}{}
				select {
				case <-stage2Release:
				case <-ctx.Done():
					return base, ctx.Err()
				}
			}
			return cloneDiskUsageReport(base), nil
		}

		// Prime full report with seq=1, TotalTaskCount=1.
		full1, err := d.BuildStorageReport(context.Background(), StorageReportOptions{IncludeGit: true})
		if err != nil || full1.TotalTaskCount != 1 {
			t.Fatalf("expected initial full report count=1, got count=%d err=%v", full1.TotalTaskCount, err)
		}

		// Run refresh=true, include_git=false -> base report has TotalTaskCount=2.
		base2, err := d.BuildStorageReport(context.Background(), StorageReportOptions{IncludeGit: false, Refresh: true})
		if err != nil || base2.TotalTaskCount != 2 {
			t.Fatalf("expected refreshed base report count=2, got count=%d err=%v", base2.TotalTaskCount, err)
		}

		// Sync disk-only read must return newer base (2), not older full (1).
		gotSync, err := d.BuildStorageReport(context.Background(), StorageReportOptions{IncludeGit: false})
		if err != nil || gotSync.TotalTaskCount != 2 {
			t.Fatalf("expected sync read to see newer base count=2, got count=%d err=%v", gotSync.TotalTaskCount, err)
		}

		// Async read must expose newer base (2, with_git=false) while scheduling Git enrichment.
		d.storageCache.mu.Lock()
		blockStage2 = true
		d.storageCache.mu.Unlock()
		gotAsync := d.GetStorageReportAsync(StorageReportOptions{Refresh: false})
		if gotAsync.TotalTaskCount != 2 || gotAsync.WithGit == nil || *gotAsync.WithGit {
			t.Fatalf("expected async read to return newer base count=2 with_git=false, got count=%d withGit=%v", gotAsync.TotalTaskCount, gotAsync.WithGit)
		}
		// Let that background Stage 2 finish cleanly so fullReport matches seq=2.
		<-stage2Started
		d.storageCache.mu.Lock()
		blockStage2 = false
		d.storageCache.mu.Unlock()
		close(stage2Release)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			d.storageCache.mu.Lock()
			idle := d.storageCache.inFlight == nil
			d.storageCache.mu.Unlock()
			if idle {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}

		// While a new refresh is still in Stage 1, async read may keep showing the previous full report.
		stage1Block = make(chan struct{})
		asyncRefresh := d.GetStorageReportAsync(StorageReportOptions{Refresh: true})
		if !asyncRefresh.Scanning || asyncRefresh.WithGit == nil || !*asyncRefresh.WithGit || asyncRefresh.TotalTaskCount != 2 {
			t.Fatalf("expected existing full report while Stage 1 runs, got scanning=%v withGit=%v count=%d", asyncRefresh.Scanning, asyncRefresh.WithGit, asyncRefresh.TotalTaskCount)
		}
		close(stage1Block)
		deadline = time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			d.storageCache.mu.Lock()
			idle := d.storageCache.inFlight == nil
			d.storageCache.mu.Unlock()
			if idle {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}

		// Superseded refresh must never return a pre-refresh report.
		d.storageCache.mu.Lock()
		preRefreshCount := d.storageCache.fullReport.TotalTaskCount
		blockStage2 = true
		stage2Release = make(chan struct{})
		d.storageCache.mu.Unlock()

		refreshErr := make(chan error, 1)
		refreshRep := make(chan DiskUsageReport, 1)
		go func() {
			rep, err := d.BuildStorageReport(context.Background(), StorageReportOptions{IncludeGit: true, Refresh: true})
			refreshRep <- rep
			refreshErr <- err
		}()
		<-stage2Started

		// Supersede with invalidation mid-Stage 2, then unblock subsequent enrichments.
		d.storageCache.mu.Lock()
		blockStage2 = false
		d.storageCache.mu.Unlock()
		d.invalidateStorageCache()
		close(stage2Release)

		if err := <-refreshErr; err != nil {
			t.Fatalf("superseded refresh failed: %v", err)
		}
		if rep := <-refreshRep; rep.TotalTaskCount <= preRefreshCount {
			t.Fatalf("superseded refresh returned stale count=%d (pre-refresh was %d)", rep.TotalTaskCount, preRefreshCount)
		}
	})

	t.Run("enrichStorageReportGitAndOrphans resets IsActive when task ends between stages", func(t *testing.T) {
		wsRoot := t.TempDir()
		taskDir := filepath.Join(wsRoot, "ws-1", "task-1")
		if err := os.MkdirAll(taskDir, 0o755); err != nil {
			t.Fatal(err)
		}
		d := New(Config{WorkspacesRoot: wsRoot, GCClaudeSessionTTL: 0}, slog.Default())
		defer d.stopStorageScan()

		activeKey, err := envRootGuardKey(taskDir)
		if err != nil {
			t.Fatal(err)
		}
		d.activeEnvRootsMu.Lock()
		d.activeEnvRoots[activeKey] = 1
		d.activeEnvRootsMu.Unlock()

		base := DiskUsageReport{
			WorkspacesRoot: wsRoot,
			Tasks: []TaskDiskUsage{
				{
					Path:             taskDir,
					ReclaimableBytes: 4096,
					SizeBytes:        4096,
				},
			},
		}
		d.applyActiveTaskFlags(&base)
		if !base.Tasks[0].IsActive || base.Tasks[0].GitState != "running" {
			t.Fatalf("expected Stage 1 to mark task active, got %+v", base.Tasks[0])
		}

		// Task finishes before Stage 2 starts.
		d.activeEnvRootsMu.Lock()
		delete(d.activeEnvRoots, activeKey)
		d.activeEnvRootsMu.Unlock()

		full, err := d.enrichStorageReportGitAndOrphans(context.Background(), base, nil)
		if err != nil {
			t.Fatalf("enrichStorageReportGitAndOrphans failed: %v", err)
		}
		task := full.Tasks[0]
		if task.IsActive {
			t.Fatalf("expected IsActive reset to false after task stopped, got %+v", task)
		}
		if task.GitState != "no_repo" || !task.SafeToDelete {
			t.Fatalf("expected no_repo and SafeToDelete=true, got %+v", task)
		}
		if full.SafeReclaimableBytes < 4096 {
			t.Fatalf("expected SafeReclaimableBytes to include 4096, got %d", full.SafeReclaimableBytes)
		}
	})

	t.Run("RunManualGC ArtifactsOnly invalidates cache on real delete but not dry run", func(t *testing.T) {
		wsRoot := t.TempDir()
		wsID := "22222222-2222-2222-2222-222222222222"
		taskID := "44444444-4444-4444-4444-444444444444"
		taskDir := filepath.Join(wsRoot, wsID, "mul-200-444444444444")
		artifactDir := filepath.Join(taskDir, "workdir", "node_modules")
		if err := os.MkdirAll(artifactDir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(artifactDir, "pkg.js"), bytes.Repeat([]byte("x"), 1024), 0o644); err != nil {
			t.Fatal(err)
		}
		d := New(Config{
			WorkspacesRoot:     wsRoot,
			GCArtifactPatterns: []string{"node_modules"},
			GCClaudeSessionTTL: 0,
		}, slog.Default())
		defer d.stopStorageScan()
		ownerBytes, err := json.Marshal(execenv.EnvRootOwner{WorkspaceID: wsID, TaskID: taskID})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(taskDir, ".task_owner"), ownerBytes, 0o644); err != nil {
			t.Fatal(err)
		}
		if err := execenv.WriteGCMeta(taskDir, execenv.GCMeta{
			Kind:        execenv.GCKindIssue,
			WorkspaceID: wsID,
			IssueID:     "issue-" + taskID,
			CompletedAt: time.Now().Add(-48 * time.Hour),
		}, slog.Default()); err != nil {
			t.Fatal(err)
		}

		// Prime cache.
		d.storageCache.mu.Lock()
		d.storageCache.generation = 5
		d.storageCache.baseGeneratedAt = time.Now()
		d.storageCache.fullGeneratedAt = time.Now()
		d.storageCache.mu.Unlock()

		dryRep := d.RunManualGC(context.Background(), ManualGCOptions{ArtifactsOnly: true, DryRun: true})
		if len(dryRep.Items) == 0 {
			t.Fatalf("expected dry-run to preview artifact removal, got %+v", dryRep)
		}
		d.storageCache.mu.Lock()
		genAfterDry := d.storageCache.generation
		fullAfterDry := d.storageCache.fullGeneratedAt
		d.storageCache.mu.Unlock()
		if genAfterDry != 5 || fullAfterDry.IsZero() {
			t.Fatalf("dry-run must not invalidate storage cache: gen=%d full=%v", genAfterDry, fullAfterDry)
		}
		if _, err := os.Stat(artifactDir); err != nil {
			t.Fatalf("dry-run removed artifact dir: %v", err)
		}

		// Start an in-flight scan that would otherwise write stale sizes back.
		scanStarted := make(chan struct{})
		releaseScan := make(chan struct{})
		d.storageCache.scanDiskUsageFn = func(_ context.Context, root string, _ []string, _ []string, _ func(int, int)) (DiskUsageReport, error) {
			close(scanStarted)
			<-releaseScan
			return DiskUsageReport{WorkspacesRoot: root, TotalTaskCount: 99}, nil
		}
		staleDone := make(chan struct{})
		go func() {
			defer close(staleDone)
			_, _ = d.BuildStorageReport(context.Background(), StorageReportOptions{IncludeGit: false, Refresh: true})
		}()
		<-scanStarted

		realRep := d.RunManualGC(context.Background(), ManualGCOptions{ArtifactsOnly: true, DryRun: false})
		if len(realRep.Items) == 0 {
			t.Fatalf("expected real artifacts-only GC to remove artifact, got %+v", realRep)
		}
		d.storageCache.mu.Lock()
		genAfterReal := d.storageCache.generation
		baseAfterReal := d.storageCache.baseGeneratedAt
		fullAfterReal := d.storageCache.fullGeneratedAt
		d.storageCache.mu.Unlock()
		if genAfterReal <= 5 || !baseAfterReal.IsZero() || !fullAfterReal.IsZero() {
			t.Fatalf("expected cache invalidated after real delete: gen=%d base=%v full=%v", genAfterReal, baseAfterReal, fullAfterReal)
		}

		// Ensure the stale in-flight scan cannot repopulate cached sizes after release.
		d.storageCache.scanDiskUsageFn = func(_ context.Context, root string, _ []string, _ []string, _ func(int, int)) (DiskUsageReport, error) {
			return DiskUsageReport{WorkspacesRoot: root, TotalTaskCount: 1}, nil
		}
		close(releaseScan)
		<-staleDone
		d.storageCache.mu.Lock()
		staleCount := d.storageCache.baseReport.TotalTaskCount
		d.storageCache.mu.Unlock()
		if staleCount == 99 {
			t.Fatalf("stale scan overwrote cache after artifacts-only GC invalidation")
		}
	})

	t.Run("stopStorageScanWithTimeout returns promptly when scan blocks on mount", func(t *testing.T) {
		d := New(Config{WorkspacesRoot: t.TempDir(), GCClaudeSessionTTL: 0}, slog.Default())
		started := make(chan struct{})
		unblock := make(chan struct{})
		t.Cleanup(func() {
			close(unblock)
		})

		d.storageCache.scanDiskUsageFn = func(_ context.Context, _ string, _ []string, _ []string, _ func(int, int)) (DiskUsageReport, error) {
			close(started)
			<-unblock
			return DiskUsageReport{}, errors.New("unblocked")
		}

		_ = d.GetStorageReportAsync(StorageReportOptions{Refresh: true})
		<-started

		start := time.Now()
		d.stopStorageScanWithTimeout(50 * time.Millisecond)
		elapsed := time.Since(start)
		if elapsed > 500*time.Millisecond {
			t.Fatalf("stopStorageScanWithTimeout hung for %v", elapsed)
		}
	})

	t.Run("concurrent refreshes share Stage 1 and superseded refresh never reuses stale baseSeq", func(t *testing.T) {
		d := New(Config{WorkspacesRoot: t.TempDir(), GCClaudeSessionTTL: 0}, slog.Default())
		defer d.stopStorageScan()

		var scanCalls int
		started := make(chan struct{}, 4)
		release := make(chan struct{})
		d.storageCache.scanDiskUsageFn = func(_ context.Context, root string, _ []string, _ []string, _ func(int, int)) (DiskUsageReport, error) {
			d.storageCache.mu.Lock()
			scanCalls++
			n := scanCalls
			d.storageCache.mu.Unlock()
			select {
			case started <- struct{}{}:
			default:
			}
			<-release
			return DiskUsageReport{WorkspacesRoot: root, TotalTaskCount: n}, nil
		}
		d.storageCache.enrichGitFn = func(_ context.Context, base DiskUsageReport, _ func(int, int)) (DiskUsageReport, error) {
			return cloneDiskUsageReport(base), nil
		}

		res1 := make(chan DiskUsageReport, 1)
		err1 := make(chan error, 1)
		go func() {
			r, err := d.BuildStorageReport(context.Background(), StorageReportOptions{IncludeGit: false, Refresh: true})
			res1 <- r
			err1 <- err
		}()
		<-started

		res2 := make(chan DiskUsageReport, 1)
		err2 := make(chan error, 1)
		go func() {
			r, err := d.BuildStorageReport(context.Background(), StorageReportOptions{IncludeGit: true, Refresh: true})
			res2 <- r
			err2 <- err
		}()
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			d.storageCache.mu.Lock()
			shared := d.storageCache.inFlight != nil && d.storageCache.inFlight.includeGit && d.storageCache.inFlight.waiters >= 2
			d.storageCache.mu.Unlock()
			if shared {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		close(release)

		if err := <-err1; err != nil {
			t.Fatalf("refresh 1 failed: %v", err)
		}
		if err := <-err2; err != nil {
			t.Fatalf("refresh 2 failed: %v", err)
		}
		r1, r2 := <-res1, <-res2
		if r1.TotalTaskCount != 1 || r2.TotalTaskCount != 1 {
			t.Fatalf("expected concurrent refreshes to share single Stage 1 scan (count=1), got r1=%d r2=%d", r1.TotalTaskCount, r2.TotalTaskCount)
		}

		// Verify ensureStorageScanLocked ignores stale precomputed base and supersedes stale in-flight base for wantFresh callers.
		d.storageCache.mu.Lock()
		minSeq := d.storageCache.seq
		staleBase := DiskUsageReport{WorkspacesRoot: d.cfg.WorkspacesRoot, TotalTaskCount: 1}
		staleJob := d.startStorageScanJobLocked(d.storageCache.generation, d.storageBgContextLocked(), false, true, false, &staleBase, minSeq)
		job := d.ensureStorageScanLocked(time.Now(), false, true, false, true, minSeq)
		superseded := staleJob.superseded
		d.storageCache.mu.Unlock()
		if !superseded || job == staleJob || job.fromPrecomputedBase {
			t.Fatalf("expected wantFresh to supersede stale precomputed job: superseded=%v same=%v precomputed=%v", superseded, job == staleJob, job.fromPrecomputedBase)
		}
		<-job.done
		if job.baseSeq <= minSeq {
			t.Fatalf("expected new job baseSeq > %d, got %d", minSeq, job.baseSeq)
		}
	})

	t.Run("invalidated scan cannot publish or return stale Stage 1 or Stage 2 results", func(t *testing.T) {
		// Stage 1: plain non-refresh read from empty cache invalidated mid-scan.
		d1 := New(Config{WorkspacesRoot: t.TempDir(), GCClaudeSessionTTL: 0}, slog.Default())
		defer d1.stopStorageScan()
		s1Started := make(chan struct{})
		s1Release := make(chan struct{})
		var s1Count int
		d1.storageCache.scanDiskUsageFn = func(_ context.Context, root string, _ []string, _ []string, _ func(int, int)) (DiskUsageReport, error) {
			d1.storageCache.mu.Lock()
			s1Count++
			n := s1Count
			d1.storageCache.mu.Unlock()
			if n == 1 {
				close(s1Started)
				<-s1Release
				return DiskUsageReport{WorkspacesRoot: root, TotalTaskCount: 1}, nil
			}
			return DiskUsageReport{WorkspacesRoot: root, TotalTaskCount: 2}, nil
		}

		resCh := make(chan DiskUsageReport, 1)
		errCh := make(chan error, 1)
		go func() {
			rep, err := d1.BuildStorageReport(context.Background(), StorageReportOptions{IncludeGit: false})
			resCh <- rep
			errCh <- err
		}()
		<-s1Started
		d1.invalidateStorageCache()
		close(s1Release)
		if err := <-errCh; err != nil {
			t.Fatalf("plain read after Stage 1 invalidation failed: %v", err)
		}
		if rep := <-resCh; rep.TotalTaskCount != 2 {
			t.Fatalf("expected post-invalidation Stage 1 report count=2, got %d", rep.TotalTaskCount)
		}

		// Stage 2: plain non-refresh Git read invalidated mid-enrich.
		d2 := New(Config{WorkspacesRoot: t.TempDir(), GCClaudeSessionTTL: 0}, slog.Default())
		defer d2.stopStorageScan()
		s2Started := make(chan struct{})
		s2Release := make(chan struct{})
		var s2ScanCount int
		d2.storageCache.scanDiskUsageFn = func(_ context.Context, root string, _ []string, _ []string, _ func(int, int)) (DiskUsageReport, error) {
			d2.storageCache.mu.Lock()
			s2ScanCount++
			n := s2ScanCount
			d2.storageCache.mu.Unlock()
			return DiskUsageReport{WorkspacesRoot: root, TotalTaskCount: n * 10}, nil
		}
		var s2EnrichCount int
		d2.storageCache.enrichGitFn = func(_ context.Context, base DiskUsageReport, _ func(int, int)) (DiskUsageReport, error) {
			d2.storageCache.mu.Lock()
			s2EnrichCount++
			n := s2EnrichCount
			d2.storageCache.mu.Unlock()
			if n == 1 {
				close(s2Started)
				<-s2Release
			}
			return cloneDiskUsageReport(base), nil
		}

		res2Ch := make(chan DiskUsageReport, 1)
		err2Ch := make(chan error, 1)
		go func() {
			rep, err := d2.BuildStorageReport(context.Background(), StorageReportOptions{IncludeGit: true})
			res2Ch <- rep
			err2Ch <- err
		}()
		<-s2Started
		d2.invalidateStorageCache()
		close(s2Release)
		if err := <-err2Ch; err != nil {
			t.Fatalf("plain read after Stage 2 invalidation failed: %v", err)
		}
		if rep := <-res2Ch; rep.TotalTaskCount != 20 {
			t.Fatalf("expected post-invalidation Stage 2 report count=20, got %d", rep.TotalTaskCount)
		}
	})

	t.Run("last sync caller cancellation revokes job so late result is never cached", func(t *testing.T) {
		d := New(Config{WorkspacesRoot: t.TempDir(), GCClaudeSessionTTL: 0}, slog.Default())
		defer d.stopStorageScan()
		started := make(chan struct{})
		release := make(chan struct{})
		exited := make(chan struct{})
		d.storageCache.scanDiskUsageFn = func(_ context.Context, root string, _ []string, _ []string, _ func(int, int)) (DiskUsageReport, error) {
			close(started)
			<-release
			defer close(exited)
			return DiskUsageReport{WorkspacesRoot: root, TotalTaskCount: 42}, nil
		}

		ctx, cancel := context.WithCancel(context.Background())
		errCh := make(chan error, 1)
		go func() {
			_, err := d.BuildStorageReport(ctx, StorageReportOptions{IncludeGit: false})
			errCh <- err
		}()
		<-started
		cancel()
		if err := <-errCh; !errors.Is(err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got %v", err)
		}
		d.storageCache.mu.Lock()
		// Grab job done? It was revoked and removed from inFlight; wait for scan goroutine exit + settle.
		d.storageCache.mu.Unlock()
		close(release)
		<-exited
		// Give runStorageScanJob a moment to finish its post-scan lock section.
		time.Sleep(30 * time.Millisecond)

		d.storageCache.mu.Lock()
		baseAt := d.storageCache.baseGeneratedAt
		fullAt := d.storageCache.fullGeneratedAt
		d.storageCache.mu.Unlock()
		if !baseAt.IsZero() || !fullAt.IsZero() {
			t.Fatalf("late cancelled scan populated cache: baseAt=%v fullAt=%v", baseAt, fullAt)
		}
	})

	t.Run("repeated invalidation hits overall sync deadline and returns HTTP 504", func(t *testing.T) {
		d := New(Config{WorkspacesRoot: t.TempDir(), GCClaudeSessionTTL: 0}, slog.Default())
		defer d.stopStorageScan()
		d.storageCache.syncRequestTimeout = 80 * time.Millisecond

		d.storageCache.scanDiskUsageFn = func(ctx context.Context, root string, _ []string, _ []string, _ func(int, int)) (DiskUsageReport, error) {
			// Hold each scan until invalidated so the request must retry repeatedly.
			go func() {
				time.Sleep(10 * time.Millisecond)
				if ctx.Err() == nil {
					d.invalidateStorageCache()
				}
			}()
			<-ctx.Done()
			return DiskUsageReport{}, ctx.Err()
		}

		req := httptest.NewRequest(http.MethodGet, "/disk-usage?include_git=false", nil)
		rec := httptest.NewRecorder()
		start := time.Now()
		d.diskUsageHandler()(rec, req)
		elapsed := time.Since(start)
		if rec.Code != http.StatusGatewayTimeout {
			t.Fatalf("expected HTTP 504 on overall sync deadline, got %d (%s)", rec.Code, rec.Body.String())
		}
		if elapsed > time.Second {
			t.Fatalf("sync deadline took too long: %v", elapsed)
		}
	})

	t.Run("one waiter timing out does not cancel a shared scan", func(t *testing.T) {
		d := New(Config{WorkspacesRoot: t.TempDir(), GCClaudeSessionTTL: 0}, slog.Default())
		defer d.stopStorageScan()

		var scanCalls int
		started := make(chan struct{})
		release := make(chan struct{})
		d.storageCache.scanDiskUsageFn = func(ctx context.Context, root string, _ []string, _ []string, _ func(int, int)) (DiskUsageReport, error) {
			d.storageCache.mu.Lock()
			scanCalls++
			n := scanCalls
			d.storageCache.mu.Unlock()
			if n == 1 {
				close(started)
			}
			select {
			case <-release:
				return DiskUsageReport{WorkspacesRoot: root, TotalTaskCount: 5}, nil
			case <-ctx.Done():
				return DiskUsageReport{}, ctx.Err()
			}
		}

		err2 := make(chan error, 1)
		rep2 := make(chan DiskUsageReport, 1)
		go func() {
			r, err := d.BuildStorageReport(context.Background(), StorageReportOptions{IncludeGit: false})
			rep2 <- r
			err2 <- err
		}()
		<-started

		ctx1, cancel1 := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel1()
		if _, err := d.BuildStorageReport(ctx1, StorageReportOptions{IncludeGit: false}); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected waiter 1 context.DeadlineExceeded, got %v", err)
		}
		close(release)
		if err := <-err2; err != nil {
			t.Fatalf("waiter 2 failed after waiter 1 timed out: %v", err)
		}
		if r := <-rep2; r.TotalTaskCount != 5 {
			t.Fatalf("expected waiter 2 report count=5, got %d", r.TotalTaskCount)
		}
		d.storageCache.mu.Lock()
		calls := scanCalls
		d.storageCache.mu.Unlock()
		if calls != 1 {
			t.Fatalf("expected shared scan to run once, got %d calls", calls)
		}
	})
}
