package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

func newLocalWorktreeReuseTestDaemon(t *testing.T, provider, fakeBin string) (*Daemon, *bytes.Buffer) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)

	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	d := &Daemon{
		client:         NewClient(srv.URL),
		logger:         logger,
		localPathLocks: NewLocalPathLocker(),
		workspaces:     make(map[string]*workspaceState),
		activeEnvRoots: make(map[string]int),
		cfg: Config{
			DaemonID:       "daemon-wt-reuse",
			WorkspacesRoot: t.TempDir(),
			AgentTimeout:   10 * time.Second,
			ServerBaseURL:  srv.URL,
			Agents:         map[string]AgentEntry{provider: {Path: fakeBin}},
		},
	}
	return d, &logs
}

func makeLocalWorktreeTask(daemonID, localPath, taskID, issueID, issueIdent, agentID string, customEnv map[string]string) Task {
	ref, err := json.Marshal(localDirectoryRef{
		LocalPath:     localPath,
		DaemonID:      daemonID,
		ExecutionMode: localDirectoryModeWorktree,
	})
	if err != nil {
		panic(err)
	}
	return Task{
		ID:              taskID,
		WorkspaceID:     "ws-wt-reuse",
		WorkspaceSlug:   "demo",
		IssueID:         issueID,
		IssueIdentifier: issueIdent,
		RuntimeID:       "rt-wt-reuse",
		AgentID:         agentID,
		AuthToken:       "mat_wt_reuse_test",
		Agent: &AgentData{
			ID:        agentID,
			Name:      "wt-agent",
			CustomEnv: customEnv,
		},
		ProjectResources: []ProjectResourceData{{
			ID:           "res-local",
			ResourceType: localDirectoryResourceType,
			ResourceRef:  ref,
		}},
	}
}

func countWorkspaceTaskDirs(t *testing.T, workspacesRoot string) int {
	t.Helper()
	entries, err := os.ReadDir(workspacesRoot)
	if err != nil {
		t.Fatalf("read workspaces root: %v", err)
	}
	total := 0
	for _, ws := range entries {
		if !ws.IsDir() || strings.HasPrefix(ws.Name(), ".") {
			continue
		}
		taskDirs, err := os.ReadDir(filepath.Join(workspacesRoot, ws.Name()))
		if err != nil {
			t.Fatalf("read workspace dir %s: %v", ws.Name(), err)
		}
		for _, td := range taskDirs {
			if td.IsDir() {
				total++
			}
		}
	}
	return total
}

func TestRunTask_LocalWorktreeReusesStablePathAndResumesKiro(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	repo := createDaemonTestRepo(t)
	captureFile := filepath.Join(t.TempDir(), "kiro-requests.txt")
	fakeBin := filepath.Join(t.TempDir(), "kiro-cli")
	writeTestExecutable(t, fakeBin, []byte(`#!/bin/sh
printf 'turn work\n' >> task-work.txt
while IFS= read -r line; do
  printf '%s\n' "$line" >> "$CAPTURE_FILE"
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"kiro-session-1"}}\n' "$id"
      ;;
    *'"method":"session/load"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"kiro-session-1"}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      printf '{"jsonrpc":"2.0","method":"session/notification","params":{"sessionId":"kiro-session-1","update":{"type":"AgentMessageChunk","content":{"type":"text","text":"done"}}}}\n'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
      exit 0
      ;;
  esac
done
`))

	d, logs := newLocalWorktreeReuseTestDaemon(t, "kiro", fakeBin)
	firstTask := makeLocalWorktreeTask(d.cfg.DaemonID, repo, "task-kiro-111111111111", "issue-12301", "MUL-12301", "agent-kiro", map[string]string{
		"CAPTURE_FILE": captureFile,
	})

	first, err := d.runTask(context.Background(), firstTask, "kiro", 0, d.logger)
	if err != nil || first.Status != "completed" || first.SessionID != "kiro-session-1" {
		t.Fatalf("first turn = %+v, err=%v\nlogs:\n%s", first, err, logs.String())
	}
	if _, err := os.Stat(first.WorkDir); !os.IsNotExist(err) {
		t.Fatalf("expected Finalize to remove disposable worktree, stat err=%v", err)
	}

	if err := os.WriteFile(captureFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	secondTask := makeLocalWorktreeTask(d.cfg.DaemonID, repo, "task-kiro-222222222222", "issue-12301", "MUL-12301", "agent-kiro", map[string]string{
		"CAPTURE_FILE": captureFile,
	})
	secondTask.PriorSessionID = first.SessionID
	secondTask.PriorWorkDir = first.WorkDir

	second, err := d.runTask(context.Background(), secondTask, "kiro", 0, d.logger)
	if err != nil || second.Status != "completed" {
		t.Fatalf("second turn = %+v, err=%v\nlogs:\n%s", second, err, logs.String())
	}
	if second.WorkDir != first.WorkDir {
		t.Fatalf("second WorkDir = %q, want stable reused WorkDir %q", second.WorkDir, first.WorkDir)
	}
	if second.EnvRoot != first.EnvRoot {
		t.Fatalf("second EnvRoot = %q, want stable reused EnvRoot %q", second.EnvRoot, first.EnvRoot)
	}
	if strings.Contains(logs.String(), "dropping prior session") {
		t.Fatalf("prior session was dropped despite stable worktree path:\n%s", logs.String())
	}
	if got := countWorkspaceTaskDirs(t, d.cfg.WorkspacesRoot); got != 1 {
		t.Fatalf("workspace task directory count = %d, want 1 (no per-turn directory proliferation)", got)
	}

	capture, err := os.ReadFile(captureFile)
	if err != nil {
		t.Fatal(err)
	}
	foundLoad := false
	for _, line := range strings.Split(string(capture), "\n") {
		var req struct {
			Method string
			Params struct {
				Cwd       string `json:"cwd"`
				SessionID string `json:"sessionId"`
			}
		}
		if json.Unmarshal([]byte(line), &req) != nil {
			continue
		}
		if req.Method == "session/new" {
			t.Fatalf("second turn started a fresh session instead of session/load: %s", line)
		}
		if req.Method == "session/load" {
			foundLoad = true
			if req.Params.Cwd != first.WorkDir || req.Params.SessionID != first.SessionID {
				t.Fatalf("session/load params = %+v, want cwd=%q sessionId=%q", req.Params, first.WorkDir, first.SessionID)
			}
		}
	}
	if !foundLoad {
		t.Fatalf("expected kiro session/load on second turn, captured:\n%s", capture)
	}
}

func TestRunTask_LocalWorktreeReuseRespectsThreadLanes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	repo := createDaemonTestRepo(t)
	fakeBin := filepath.Join(t.TempDir(), "claude")
	writeTestExecutable(t, fakeBin, []byte(`#!/bin/sh
IFS= read -r _
printf 'turn work\n' >> task-work.txt
printf '%s\n' '{"type":"system","session_id":"session-thread"}'
printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"session_id":"session-thread","result":"done"}'
`))
	d, logs := newLocalWorktreeReuseTestDaemon(t, "claude", fakeBin)
	firstTask := makeLocalWorktreeTask(d.cfg.DaemonID, repo, "task-thread-111111111111", "issue-thread", "MUL-12301", "agent-1", nil)
	firstTask.CommentThreadID = "thread-a"
	first, err := d.runTask(context.Background(), firstTask, "claude", 0, d.logger)
	if err != nil || first.Status != "completed" {
		t.Fatalf("first turn = %+v, err=%v\nlogs:\n%s", first, err, logs.String())
	}
	prov, err := execenv.ReadManagedEnvProvenance(first.EnvRoot)
	if err != nil || !prov.ThreadScoped || prov.CommentThreadID != "thread-a" || prov.LocalWorktreeSource == "" {
		t.Fatalf("first turn provenance = %+v, err=%v", prov, err)
	}

	assignment := &localDirectoryAssignment{
		Ref:      localDirectoryRef{LocalPath: repo, DaemonID: d.cfg.DaemonID, ExecutionMode: localDirectoryModeWorktree},
		AbsPath:  repo,
		RealPath: repo,
	}
	follow := makeLocalWorktreeTask(d.cfg.DaemonID, repo, "task-thread-222222222222", "issue-thread", "MUL-12301", "agent-1", nil)
	follow.CommentThreadID = "thread-a"
	follow.PriorWorkDir = first.WorkDir
	follow.PriorSessionID = first.SessionID
	other := follow
	other.ID = "task-thread-333333333333"
	other.CommentThreadID = "thread-b"
	assign := follow
	assign.CommentThreadID = ""
	if _, _, ok := shouldReusePriorLocalWorktreeRoot(follow, assignment, d.cfg.WorkspacesRoot); !ok {
		t.Fatal("same thread could not reuse its worktree root")
	}
	for _, task := range []Task{other, assign} {
		if _, _, ok := shouldReusePriorLocalWorktreeRoot(task, assignment, d.cfg.WorkspacesRoot); ok {
			t.Fatalf("thread %q reused thread-a's worktree root", task.CommentThreadID)
		}
	}

	// A pre-thread-scoping root can be claimed by the server-matched lane,
	// but Prepare must immediately pin it so no other lane can adopt it.
	prov.ThreadScoped = false
	prov.CommentThreadID = ""
	if err := execenv.WriteManagedEnvProvenance(first.EnvRoot, *prov); err != nil {
		t.Fatal(err)
	}
	second, err := d.runTask(context.Background(), follow, "claude", 0, d.logger)
	if err != nil || second.Status != "completed" || second.WorkDir != first.WorkDir {
		t.Fatalf("same-thread follow-up = %+v, err=%v, want workdir %q\nlogs:\n%s", second, err, first.WorkDir, logs.String())
	}
	prov, err = execenv.ReadManagedEnvProvenance(first.EnvRoot)
	if err != nil || !prov.ThreadScoped || prov.CommentThreadID != "thread-a" || prov.LocalWorktreeSource == "" {
		t.Fatalf("follow-up provenance = %+v, err=%v", prov, err)
	}
	for _, task := range []Task{other, assign} {
		if _, _, ok := shouldReusePriorLocalWorktreeRoot(task, assignment, d.cfg.WorkspacesRoot); ok {
			t.Fatalf("thread %q reused the re-pinned worktree root", task.CommentThreadID)
		}
	}
	other.PriorSessionID = ""
	third, err := d.runTask(context.Background(), other, "claude", 0, d.logger)
	if err != nil || third.Status != "completed" || third.WorkDir == first.WorkDir {
		t.Fatalf("other-thread turn = %+v, err=%v, must not use workdir %q\nlogs:\n%s", third, err, first.WorkDir, logs.String())
	}
}

func TestRunTask_LocalWorktreeReusesStablePathAndResumesQoderAfterReadOnlyTurn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	repo := createDaemonTestRepo(t)
	captureFile := filepath.Join(t.TempDir(), "qoder-requests.txt")
	fakeBin := filepath.Join(t.TempDir(), "qodercli")
	// Deliberately makes NO file edits (read-only turn), so Finalize drops the
	// empty branch and turn 2 has LocalWorktree.Continued=false.
	writeTestExecutable(t, fakeBin, []byte(`#!/bin/sh
while IFS= read -r line; do
  printf '%s\n' "$line" >> "$CAPTURE_FILE"
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{}}}\n' "$id"
      ;;
    *'"method":"session/new"'*|*'"method":"session/resume"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"qoder-session-1"}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      printf '{"jsonrpc":"2.0","method":"session/notification","params":{"sessionId":"qoder-session-1","update":{"type":"AgentMessageChunk","content":{"type":"text","text":"done"}}}}\n'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
      exit 0
      ;;
  esac
done
`))

	d, logs := newLocalWorktreeReuseTestDaemon(t, "qoder", fakeBin)
	firstTask := makeLocalWorktreeTask(d.cfg.DaemonID, repo, "task-qoder-111111111111", "issue-qoder", "MUL-12301", "agent-qoder", map[string]string{
		"CAPTURE_FILE": captureFile,
	})
	first, err := d.runTask(context.Background(), firstTask, "qoder", 0, d.logger)
	if err != nil || first.Status != "completed" || first.SessionID != "qoder-session-1" {
		t.Fatalf("first turn = %+v, err=%v\nlogs:\n%s", first, err, logs.String())
	}
	if first.BranchName != "" {
		t.Fatalf("read-only first turn unexpectedly kept branch %q", first.BranchName)
	}
	if err := os.WriteFile(captureFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	secondTask := makeLocalWorktreeTask(d.cfg.DaemonID, repo, "task-qoder-222222222222", "issue-qoder", "MUL-12301", "agent-qoder", map[string]string{
		"CAPTURE_FILE": captureFile,
	})
	secondTask.PriorSessionID = first.SessionID
	secondTask.PriorWorkDir = first.WorkDir

	second, err := d.runTask(context.Background(), secondTask, "qoder", 0, d.logger)
	if err != nil || second.Status != "completed" {
		t.Fatalf("second turn = %+v, err=%v\nlogs:\n%s", second, err, logs.String())
	}
	if second.WorkDir != first.WorkDir {
		t.Fatalf("second WorkDir = %q, want stable reused WorkDir %q", second.WorkDir, first.WorkDir)
	}
	if strings.Contains(logs.String(), "dropping prior session") {
		t.Fatalf("prior qoder session was dropped despite stable worktree path:\n%s", logs.String())
	}
	capture, err := os.ReadFile(captureFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(capture), `"method":"session/resume"`) || strings.Contains(string(capture), `"method":"session/new"`) {
		t.Fatalf("expected qoder session/resume after read-only first turn, captured:\n%s", capture)
	}
}

func TestLocalWorktreeStablePathResumesCodexAfterReadOnlyTurn(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("CODEX_HOME", filepath.Join(home, ".codex"))

	repo := createDaemonTestRepo(t)
	workspacesRoot := t.TempDir()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := &Daemon{
		logger:         logger,
		localPathLocks: NewLocalPathLocker(),
		activeEnvRoots: make(map[string]int),
		cfg: Config{
			DaemonID:       "daemon-codex-wt",
			WorkspacesRoot: workspacesRoot,
			Profile:        "test-wt-codex",
		},
	}
	localAssignment := &localDirectoryAssignment{
		Ref:      localDirectoryRef{LocalPath: repo, DaemonID: d.cfg.DaemonID, ExecutionMode: localDirectoryModeWorktree},
		AbsPath:  repo,
		RealPath: repo,
	}

	task1 := makeLocalWorktreeTask(d.cfg.DaemonID, repo, "task-codex-111111111111", "issue-codex", "MUL-12301", "agent-codex", nil)
	taskCtx1 := execenv.TaskContextForEnv{AgentID: task1.AgentID, IssueID: task1.IssueID}
	claim1, err := execenv.ClaimEnvRoot(taskRootDirParams(workspacesRoot, task1))
	if err != nil {
		t.Fatalf("ClaimEnvRoot turn 1: %v", err)
	}
	env1, err := execenv.Prepare(execenv.PrepareParams{
		WorkspacesRoot:    workspacesRoot,
		Profile:           d.cfg.Profile,
		WorkspaceID:       task1.WorkspaceID,
		WorkspaceSlug:     task1.WorkspaceSlug,
		TaskID:            task1.ID,
		IssueIdentifier:   task1.IssueIdentifier,
		AgentName:         "wt-agent",
		EnvRootPreclaimed: true,
		Provider:          "codex",
		LocalWorktree:     &execenv.LocalWorktreeParams{LocalPath: repo},
		Task:              taskCtx1,
	}, logger)
	if err != nil {
		claim1.Release()
		t.Fatalf("Prepare turn 1: %v", err)
	}
	// Seed a rollout file in turn 1's CODEX_HOME (shared via conversation store).
	const sessionID = "codex-session-12301"
	rollout := filepath.Join(env1.CodexHome, "sessions", "2026", "12", "09", "rollout-2026-12-09T00-00-00-"+sessionID+".jsonl")
	if err := os.MkdirAll(filepath.Dir(rollout), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(rollout, []byte("{}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Read-only turn 1: clean sidecars and finalize (drops the empty branch).
	if err := execenv.CleanupRuntimeConfig(env1.WorkDir, "codex"); err != nil {
		t.Fatal(err)
	}
	if err := execenv.CleanupSidecars(env1.RootDir); err != nil {
		t.Fatal(err)
	}
	outcome, err := env1.LocalWorktree.Finalize(logger)
	claim1.Release()
	if err != nil {
		t.Fatalf("Finalize turn 1: %v", err)
	}
	if outcome.Branch != "" {
		t.Fatalf("expected read-only turn 1 to drop empty branch, got %q", outcome.Branch)
	}

	// Turn 2: reuses the exact same env root and worktree path.
	task2 := makeLocalWorktreeTask(d.cfg.DaemonID, repo, "task-codex-222222222222", "issue-codex", "MUL-12301", "agent-codex", nil)
	task2.PriorSessionID = sessionID
	task2.PriorWorkDir = env1.WorkDir
	claim2, reuseRoot, _, ok, reuseErr := d.lockReusablePriorLocalWorktreeRoot(context.Background(), task2, localAssignment)
	if reuseErr != nil || !ok {
		t.Fatalf("lockReusablePriorLocalWorktreeRoot = ok=%v err=%v, want true/nil", ok, reuseErr)
	}
	defer claim2.Release()

	taskCtx2 := execenv.TaskContextForEnv{AgentID: task2.AgentID, IssueID: task2.IssueID, PriorSessionResumed: true}
	env2, err := execenv.Prepare(execenv.PrepareParams{
		WorkspacesRoot:    workspacesRoot,
		Profile:           d.cfg.Profile,
		WorkspaceID:       task2.WorkspaceID,
		WorkspaceSlug:     task2.WorkspaceSlug,
		TaskID:            task2.ID,
		IssueIdentifier:   task2.IssueIdentifier,
		AgentName:         "wt-agent",
		EnvRootPreclaimed: true,
		ReuseEnvRoot:      reuseRoot,
		Provider:          "codex",
		LocalWorktree:     &execenv.LocalWorktreeParams{LocalPath: repo},
		Task:              taskCtx2,
	}, logger)
	if err != nil {
		t.Fatalf("Prepare turn 2: %v", err)
	}
	defer env2.LocalWorktree.Discard(logger)

	if env2.WorkDir != env1.WorkDir {
		t.Fatalf("turn 2 WorkDir = %q, want %q", env2.WorkDir, env1.WorkDir)
	}
	if env2.LocalWorktree.Continued {
		t.Fatal("expected Continued=false after read-only turn 1 dropped its branch")
	}

	eligible := codexWorktreeResumeEligible(env2, execenv.CodexSessionStorePath(d.cfg.Profile, taskCtx2))
	if eligible {
		t.Fatal("expected codexWorktreeResumeEligible=false when Continued=false; reachability must come from stable workdir")
	}
	reachable := gateResumeToReachableSession(&task2, &taskCtx2, "codex", env2.WorkDir, true, false, eligible, false, logger)
	if !reachable {
		t.Fatal("gateResumeToReachableSession dropped codex session despite identical worktree path")
	}
	gateCodexResumeToRolloutPresence(&task2, &taskCtx2, "codex", env2.CodexHome, logger)
	if task2.PriorSessionID != sessionID || !taskCtx2.PriorSessionResumed || task2.PriorSessionResumeUnavailable {
		t.Fatalf("codex resume state lost: session=%q resumed=%v unavailable=%v",
			task2.PriorSessionID, taskCtx2.PriorSessionResumed, task2.PriorSessionResumeUnavailable)
	}
}

func TestRunTask_LocalWorktreeIsolationAndRecovery(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	fakeBin := filepath.Join(t.TempDir(), "claude")
	writeTestExecutable(t, fakeBin, []byte(`#!/bin/sh
IFS= read -r _
printf '%s\n' '{"type":"system","session_id":"session-wt-iso"}'
printf '%s\n' '{"type":"result","subtype":"success","is_error":false,"session_id":"session-wt-iso","result":"done"}'
`))

	t.Run("reuse_workdir=false creates fresh isolated worktree", func(t *testing.T) {
		repo := createDaemonTestRepo(t)
		d, _ := newLocalWorktreeReuseTestDaemon(t, "claude", fakeBin)
		first, err := d.runTask(context.Background(), makeLocalWorktreeTask(d.cfg.DaemonID, repo, "task-iso-111111111111", "issue-iso", "MUL-10", "agent-1", nil), "claude", 0, d.logger)
		if err != nil || first.Status != "completed" {
			t.Fatalf("first = %+v, %v", first, err)
		}
		// PriorWorkDir intentionally left empty (reuse_workdir=false).
		second, err := d.runTask(context.Background(), makeLocalWorktreeTask(d.cfg.DaemonID, repo, "task-iso-222222222222", "issue-iso", "MUL-10", "agent-1", nil), "claude", 0, d.logger)
		if err != nil || second.Status != "completed" {
			t.Fatalf("second = %+v, %v", second, err)
		}
		if second.WorkDir == first.WorkDir || second.EnvRoot == first.EnvRoot {
			t.Fatalf("reuse_workdir=false reused prior worktree: first=%q second=%q", first.WorkDir, second.WorkDir)
		}
	})

	t.Run("different issues stay isolated on same local_directory", func(t *testing.T) {
		repo := createDaemonTestRepo(t)
		d, _ := newLocalWorktreeReuseTestDaemon(t, "claude", fakeBin)
		first, err := d.runTask(context.Background(), makeLocalWorktreeTask(d.cfg.DaemonID, repo, "task-iss1-111111111111", "issue-1", "MUL-1", "agent-1", nil), "claude", 0, d.logger)
		if err != nil || first.Status != "completed" {
			t.Fatalf("issue-1 = %+v, %v", first, err)
		}
		other := makeLocalWorktreeTask(d.cfg.DaemonID, repo, "task-iss2-222222222222", "issue-2", "MUL-2", "agent-1", nil)
		// Even if an erroneous PriorWorkDir from issue-1 were offered, provenance rejects it.
		other.PriorWorkDir = first.WorkDir
		second, err := d.runTask(context.Background(), other, "claude", 0, d.logger)
		if err != nil || second.Status != "completed" {
			t.Fatalf("issue-2 = %+v, %v", second, err)
		}
		if second.WorkDir == first.WorkDir || second.EnvRoot == first.EnvRoot {
			t.Fatalf("different issue reused issue-1 worktree: first=%q second=%q", first.WorkDir, second.WorkDir)
		}
	})

	t.Run("deleted prior env root recovers cleanly", func(t *testing.T) {
		repo := createDaemonTestRepo(t)
		d, _ := newLocalWorktreeReuseTestDaemon(t, "claude", fakeBin)
		first, err := d.runTask(context.Background(), makeLocalWorktreeTask(d.cfg.DaemonID, repo, "task-del-111111111111", "issue-del", "MUL-20", "agent-1", nil), "claude", 0, d.logger)
		if err != nil || first.Status != "completed" {
			t.Fatalf("first = %+v, %v", first, err)
		}
		if err := os.RemoveAll(first.EnvRoot); err != nil {
			t.Fatalf("delete prior env root: %v", err)
		}
		secondTask := makeLocalWorktreeTask(d.cfg.DaemonID, repo, "task-del-222222222222", "issue-del", "MUL-20", "agent-1", nil)
		secondTask.PriorWorkDir = first.WorkDir
		secondTask.PriorSessionID = first.SessionID
		second, err := d.runTask(context.Background(), secondTask, "claude", 0, d.logger)
		if err != nil || second.Status != "completed" {
			t.Fatalf("second = %+v, %v", second, err)
		}
		if second.EnvRoot == first.EnvRoot || second.WorkDir == first.WorkDir {
			t.Fatalf("expected fresh env root after prior deletion, got %q", second.WorkDir)
		}
	})

	t.Run("preserved worktree from failed finalize is never overwritten", func(t *testing.T) {
		repo := createDaemonTestRepo(t)
		d, _ := newLocalWorktreeReuseTestDaemon(t, "claude", fakeBin)
		first, err := d.runTask(context.Background(), makeLocalWorktreeTask(d.cfg.DaemonID, repo, "task-pres-111111111111", "issue-pres", "MUL-30", "agent-1", nil), "claude", 0, d.logger)
		if err != nil || first.Status != "completed" {
			t.Fatalf("first = %+v, %v", first, err)
		}
		// Simulate a preserved worktree left behind by a failed Finalize.
		preservedFile := filepath.Join(first.EnvRoot, execenv.LocalWorktreeDirName, "unsaved-work.txt")
		if err := os.MkdirAll(filepath.Dir(preservedFile), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(preservedFile, []byte("precious uncommitted edits"), 0o644); err != nil {
			t.Fatal(err)
		}

		secondTask := makeLocalWorktreeTask(d.cfg.DaemonID, repo, "task-pres-222222222222", "issue-pres", "MUL-30", "agent-1", nil)
		secondTask.PriorWorkDir = first.WorkDir
		second, err := d.runTask(context.Background(), secondTask, "claude", 0, d.logger)
		if err != nil || second.Status != "completed" {
			t.Fatalf("second = %+v, %v", second, err)
		}
		if second.EnvRoot == first.EnvRoot {
			t.Fatalf("reused env root holding a preserved worktree: %q", second.EnvRoot)
		}
		data, err := os.ReadFile(preservedFile)
		if err != nil || string(data) != "precious uncommitted edits" {
			t.Fatalf("preserved worktree content altered: %q, err=%v", data, err)
		}
	})

	t.Run("subdirectory local_directory reuses exact nested workdir", func(t *testing.T) {
		repo := createDaemonTestRepo(t)
		subDir := filepath.Join(repo, "services", "api")
		if err := os.MkdirAll(subDir, 0o755); err != nil {
			t.Fatal(err)
		}
		d, _ := newLocalWorktreeReuseTestDaemon(t, "claude", fakeBin)
		first, err := d.runTask(context.Background(), makeLocalWorktreeTask(d.cfg.DaemonID, subDir, "task-sub-111111111111", "issue-sub", "MUL-40", "agent-1", nil), "claude", 0, d.logger)
		if err != nil || first.Status != "completed" {
			t.Fatalf("first = %+v, %v", first, err)
		}
		wantSuffix := filepath.Join(execenv.LocalWorktreeDirName, "services", "api")
		if !strings.HasSuffix(first.WorkDir, wantSuffix) {
			t.Fatalf("first WorkDir = %q, want suffix %q", first.WorkDir, wantSuffix)
		}
		if guardRoot := priorEnvRootForGuard(d.cfg.WorkspacesRoot, first.WorkDir); !sameDir(t, guardRoot, first.EnvRoot) {
			t.Fatalf("priorEnvRootForGuard(%q) = %q, want env root %q", first.WorkDir, guardRoot, first.EnvRoot)
		}

		secondTask := makeLocalWorktreeTask(d.cfg.DaemonID, subDir, "task-sub-222222222222", "issue-sub", "MUL-40", "agent-1", nil)
		secondTask.PriorWorkDir = first.WorkDir
		secondTask.PriorSessionID = first.SessionID
		second, err := d.runTask(context.Background(), secondTask, "claude", 0, d.logger)
		if err != nil || second.Status != "completed" {
			t.Fatalf("second = %+v, %v", second, err)
		}
		if second.WorkDir != first.WorkDir || second.EnvRoot != first.EnvRoot {
			t.Fatalf("second = (%q, %q), want stable (%q, %q)", second.WorkDir, second.EnvRoot, first.WorkDir, first.EnvRoot)
		}
	})

	t.Run("busy prior env root falls back cleanly to fresh worktree", func(t *testing.T) {
		repo := createDaemonTestRepo(t)
		d, _ := newLocalWorktreeReuseTestDaemon(t, "claude", fakeBin)
		d.envRootBusyWait = 50 * time.Millisecond

		first, err := d.runTask(context.Background(), makeLocalWorktreeTask(d.cfg.DaemonID, repo, "task-busy-111111111111", "issue-busy", "MUL-50", "agent-1", nil), "claude", 0, d.logger)
		if err != nil || first.Status != "completed" {
			t.Fatalf("first = %+v, %v", first, err)
		}

		// Hold the reuse lock on first.EnvRoot to simulate an active sibling task.
		localAssignment, _ := findLocalDirectoryAssignment(
			makeLocalWorktreeTask(d.cfg.DaemonID, repo, "holder", "issue-busy", "MUL-50", "agent-1", nil).ProjectResources,
			d.cfg.DaemonID,
		)
		holderTask := makeLocalWorktreeTask(d.cfg.DaemonID, repo, "task-busy-holder", "issue-busy", "MUL-50", "agent-1", nil)
		holderTask.PriorWorkDir = first.WorkDir
		held, _, _, ok, err := d.lockReusablePriorLocalWorktreeRoot(context.Background(), holderTask, localAssignment)
		if err != nil || !ok {
			t.Fatalf("lock holder: ok=%v err=%v", ok, err)
		}
		defer held.Release()

		secondTask := makeLocalWorktreeTask(d.cfg.DaemonID, repo, "task-busy-222222222222", "issue-busy", "MUL-50", "agent-1", nil)
		secondTask.PriorWorkDir = first.WorkDir
		second, err := d.runTask(context.Background(), secondTask, "claude", 0, d.logger)
		if err != nil || second.Status != "completed" {
			t.Fatalf("second = %+v, %v", second, err)
		}
		if second.EnvRoot == first.EnvRoot {
			t.Fatalf("ran in busy env root %q instead of falling back to fresh env root", second.EnvRoot)
		}
	})
}

func TestShouldReusePriorLocalWorktreeRootValidation(t *testing.T) {
	t.Parallel()
	workspacesRoot := t.TempDir()
	repoDir := t.TempDir()
	otherRepoDir := t.TempDir()

	resolvedRepo, err := filepath.EvalSymlinks(repoDir)
	if err != nil {
		resolvedRepo = repoDir
	}

	envRoot := filepath.Join(workspacesRoot, "demo-ws1", "mul-1-aaaa1111")
	if err := os.MkdirAll(envRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := execenv.WriteManagedEnvProvenance(envRoot, execenv.ManagedEnvProvenance{
		WorkspaceID:         "ws-1",
		IssueID:             "issue-1",
		AgentID:             "agent-1",
		LocalWorktreeSource: resolvedRepo,
	}); err != nil {
		t.Fatal(err)
	}

	wtAssign := &localDirectoryAssignment{
		Ref:      localDirectoryRef{LocalPath: repoDir, DaemonID: "d1", ExecutionMode: localDirectoryModeWorktree},
		AbsPath:  repoDir,
		RealPath: resolvedRepo,
	}
	inPlaceAssign := &localDirectoryAssignment{
		Ref:      localDirectoryRef{LocalPath: repoDir, DaemonID: "d1", ExecutionMode: localDirectoryModeInPlace},
		AbsPath:  repoDir,
		RealPath: resolvedRepo,
	}
	otherRepoAssign := &localDirectoryAssignment{
		Ref:      localDirectoryRef{LocalPath: otherRepoDir, DaemonID: "d1", ExecutionMode: localDirectoryModeWorktree},
		AbsPath:  otherRepoDir,
		RealPath: otherRepoDir,
	}
	baseTask := Task{
		ID:           "task-2",
		WorkspaceID:  "ws-1",
		IssueID:      "issue-1",
		AgentID:      "agent-1",
		PriorWorkDir: filepath.Join(envRoot, execenv.LocalWorktreeDirName),
	}

	if _, _, ok := shouldReusePriorLocalWorktreeRoot(baseTask, wtAssign, workspacesRoot); !ok {
		t.Fatal("expected valid worktree prior env root to be reusable")
	}

	// Subdirectory prior workdir under the same env root is also accepted.
	subTask := baseTask
	subTask.PriorWorkDir = filepath.Join(envRoot, execenv.LocalWorktreeDirName, "services", "api")
	if _, _, ok := shouldReusePriorLocalWorktreeRoot(subTask, wtAssign, workspacesRoot); !ok {
		t.Fatal("expected subdirectory worktree prior env root to be reusable")
	}

	// Reject in-place assignment, nil assignment, changed repo, wrong scope/agent/workspace,
	// non-worktree shape, path traversal, and symlink escape.
	cases := []struct {
		name   string
		task   Task
		assign *localDirectoryAssignment
	}{
		{"empty prior workdir", func() Task { tk := baseTask; tk.PriorWorkDir = ""; return tk }(), wtAssign},
		{"in_place assignment", baseTask, inPlaceAssign},
		{"nil assignment", baseTask, nil},
		{"different local_directory path", baseTask, otherRepoAssign},
		{"different issue", func() Task { tk := baseTask; tk.IssueID = "issue-2"; return tk }(), wtAssign},
		{"different agent", func() Task { tk := baseTask; tk.AgentID = "agent-2"; return tk }(), wtAssign},
		{"different workspace", func() Task { tk := baseTask; tk.WorkspaceID = "ws-2"; return tk }(), wtAssign},
		{"managed workdir shape", func() Task { tk := baseTask; tk.PriorWorkDir = filepath.Join(envRoot, "workdir"); return tk }(), wtAssign},
		{"traversal out of root", func() Task {
			tk := baseTask
			tk.PriorWorkDir = filepath.Join(envRoot, execenv.LocalWorktreeDirName, "..", "..", "other")
			return tk
		}(), wtAssign},
	}
	for _, tc := range cases {
		if _, _, ok := shouldReusePriorLocalWorktreeRoot(tc.task, tc.assign, workspacesRoot); ok {
			t.Errorf("%s: unexpectedly accepted reuse", tc.name)
		}
	}

	// Standard managed provenance without LocalWorktreeSource must be rejected.
	legacyRoot := filepath.Join(workspacesRoot, "demo-ws1", "mul-1-legacy00")
	if err := os.MkdirAll(legacyRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := execenv.WriteManagedEnvProvenance(legacyRoot, execenv.ManagedEnvProvenance{
		WorkspaceID: "ws-1",
		IssueID:     "issue-1",
		AgentID:     "agent-1",
	}); err != nil {
		t.Fatal(err)
	}
	legacyTask := baseTask
	legacyTask.PriorWorkDir = filepath.Join(legacyRoot, execenv.LocalWorktreeDirName)
	if _, _, ok := shouldReusePriorLocalWorktreeRoot(legacyTask, wtAssign, workspacesRoot); ok {
		t.Fatal("accepted env root missing LocalWorktreeSource provenance")
	}

	// Symlink escape outside workspacesRoot must be rejected.
	outside := t.TempDir()
	if err := execenv.WriteManagedEnvProvenance(outside, execenv.ManagedEnvProvenance{
		WorkspaceID:         "ws-1",
		IssueID:             "issue-1",
		AgentID:             "agent-1",
		LocalWorktreeSource: resolvedRepo,
	}); err != nil {
		t.Fatal(err)
	}
	symlinkRoot := filepath.Join(workspacesRoot, "demo-ws1", "mul-1-symlink0")
	if err := os.Symlink(outside, symlinkRoot); err == nil {
		symTask := baseTask
		symTask.PriorWorkDir = filepath.Join(symlinkRoot, execenv.LocalWorktreeDirName)
		if _, _, ok := shouldReusePriorLocalWorktreeRoot(symTask, wtAssign, workspacesRoot); ok {
			t.Fatal("accepted symlinked env root escaping WorkspacesRoot")
		}
	}

	threadCases := []struct {
		name, priorThread, taskThread string
		scoped, wantReuse             bool
	}{
		{"legacy root", "", "thread-a", false, true},
		{"assignment lane", "", "", true, true},
		{"assignment to thread", "", "thread-a", true, false},
		{"same thread", "thread-a", "thread-a", true, true},
		{"different thread", "thread-a", "thread-b", true, false},
		{"thread to assignment", "thread-a", "", true, false},
		{"thread marker without scoped flag", "thread-a", "thread-b", false, false},
	}
	for _, tc := range threadCases {
		if err := execenv.WriteManagedEnvProvenance(envRoot, execenv.ManagedEnvProvenance{
			WorkspaceID:         baseTask.WorkspaceID,
			IssueID:             baseTask.IssueID,
			AgentID:             baseTask.AgentID,
			CommentThreadID:     tc.priorThread,
			ThreadScoped:        tc.scoped,
			LocalWorktreeSource: resolvedRepo,
		}); err != nil {
			t.Fatal(err)
		}
		task := baseTask
		task.CommentThreadID = tc.taskThread
		if _, _, got := shouldReusePriorLocalWorktreeRoot(task, wtAssign, workspacesRoot); got != tc.wantReuse {
			t.Errorf("%s: reuse = %v, want %v", tc.name, got, tc.wantReuse)
		}
	}
}

func TestLockReusablePriorLocalWorktreeRootRejectsRetargetAndRespectsCancel(t *testing.T) {
	base := t.TempDir()
	root := filepath.Join(base, "workspaces")
	outside := filepath.Join(base, "outside")
	repoDir := t.TempDir()
	resolvedRepo, err := filepath.EvalSymlinks(repoDir)
	if err != nil {
		resolvedRepo = repoDir
	}
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	envRoot := filepath.Join(root, "ws-1", "mul-1-aaaa1111")
	if err := os.MkdirAll(envRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := execenv.WriteManagedEnvProvenance(envRoot, execenv.ManagedEnvProvenance{
		WorkspaceID:         "ws-1",
		IssueID:             "issue-1",
		AgentID:             "agent-1",
		LocalWorktreeSource: resolvedRepo,
	}); err != nil {
		t.Fatal(err)
	}
	wtAssign := &localDirectoryAssignment{
		Ref:      localDirectoryRef{LocalPath: repoDir, DaemonID: "d1", ExecutionMode: localDirectoryModeWorktree},
		AbsPath:  repoDir,
		RealPath: resolvedRepo,
	}
	task := Task{
		ID:           "task-retarget",
		WorkspaceID:  "ws-1",
		IssueID:      "issue-1",
		AgentID:      "agent-1",
		PriorWorkDir: filepath.Join(envRoot, execenv.LocalWorktreeDirName),
	}

	d := &Daemon{logger: discardLogger(), envRootBusyWait: time.Hour}
	d.cfg.WorkspacesRoot = root

	// Retarget envRoot to a symlink outside workspacesRoot between validation and lock.
	reuseLockTestHook = func() {
		if err := os.Rename(envRoot, envRoot+"-moved"); err != nil {
			t.Fatalf("rename envRoot: %v", err)
		}
		if err := os.Symlink(outside, envRoot); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
	}
	t.Cleanup(func() { reuseLockTestHook = nil })

	claim, _, _, ok, err := d.lockReusablePriorLocalWorktreeRoot(context.Background(), task, wtAssign)
	if claim != nil {
		claim.Release()
	}
	if err != nil || ok {
		t.Fatalf("retargeted root accepted: ok=%v err=%v", ok, err)
	}
	if locks := findTaskLocks(t, outside); len(locks) > 0 {
		t.Fatalf("wrote lock outside workspacesRoot: %v", locks)
	}

	// Restore envRoot and verify cancellation while waiting on a busy lock propagates context.Canceled.
	reuseLockTestHook = nil
	if err := os.Remove(envRoot); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(envRoot+"-moved", envRoot); err != nil {
		t.Fatal(err)
	}
	held, _, _, ok, err := d.lockReusablePriorLocalWorktreeRoot(context.Background(), task, wtAssign)
	if err != nil || !ok {
		t.Fatalf("acquire holder lock: ok=%v err=%v", ok, err)
	}
	defer held.Release()

	ctx, cancel := context.WithCancel(context.Background())
	d.logger = slog.New(slog.NewTextHandler(&cancelOnLogWriter{
		trigger: []byte("prior workdir is still held by the previous run"),
		cancel:  cancel,
	}, nil))
	secondClaim, _, _, ok, err := d.lockReusablePriorLocalWorktreeRoot(ctx, task, wtAssign)
	if secondClaim != nil {
		secondClaim.Release()
	}
	if ok || !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled wait = (ok=%v, err=%v), want (false, context.Canceled)", ok, err)
	}
}
