//go:build !windows

package daemon

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/localenv"
)

// TestEnvironmentFileServerHelper is the environment under test: the test
// binary re-run as a server of the files in its working directory, the way a
// dev server serves a checkout.
func TestEnvironmentFileServerHelper(t *testing.T) {
	addrFile := os.Getenv("ENVIRONMENT_FILE_SERVER")
	if addrFile == "" {
		t.Skip("runs only as the environment another test starts")
	}
	dir, err := os.Getwd()
	if err != nil {
		os.Exit(2)
	}
	// Not MULTICA_PORT: the localenv tests hand out the same range in another
	// process, and could take the port between its allocation and this.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		os.Exit(2)
	}
	if os.WriteFile(addrFile+".tmp", []byte(ln.Addr().String()), 0o600) != nil || os.Rename(addrFile+".tmp", addrFile) != nil {
		os.Exit(2)
	}
	http.Serve(ln, http.FileServer(http.Dir(dir)))
}

// waitForFile returns the trimmed content of a file another process writes.
func waitForFile(path string) (string, error) {
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if data, err := os.ReadFile(path); err == nil {
			return strings.TrimSpace(string(data)), nil
		}
	}
	return "", errors.New("timed out waiting for " + filepath.Base(path))
}

func fetchStatus(t *testing.T, url string) (int, string) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(body)
}

// A run in a local_directory worktree starts a preview and ends. The preview
// has to keep serving its files, the branch has to stay available to the next
// run, and the worktree has to go once the preview stops (GH #11153).
func TestRunTask_LocalWorktreeOutlivesTheRunForItsEnvironment(t *testing.T) {
	repo := createDaemonTestRepo(t)
	if err := os.MkdirAll(filepath.Join(repo, ".multica"), 0o755); err != nil {
		t.Fatal(err)
	}
	addrFile := filepath.Join(t.TempDir(), "preview-address")
	config := "[environments.preview]\nurl = \"\"\nstart = \"ENVIRONMENT_FILE_SERVER='" + addrFile + "' exec '" + os.Args[0] + "' -test.run='^TestEnvironmentFileServerHelper$'\"\n"
	if err := os.WriteFile(filepath.Join(repo, ".multica", "environments.toml"), []byte(config), 0o644); err != nil {
		t.Fatal(err)
	}
	gitOK(t, repo, "add", "-A")
	gitOK(t, repo, "-c", "user.name=test", "-c", "user.email=test@test.com", "commit", "-m", "declare a preview")

	// The agent writes a page, then waits until the test has started the
	// preview from its worktree.
	fakeBin := filepath.Join(t.TempDir(), "kiro-cli")
	writeTestExecutable(t, fakeBin, []byte(`#!/bin/sh
printf '%s\n' "$PAGE" >> page.txt
if [ -n "$READY_FILE" ]; then
  pwd > "$READY_FILE.tmp" && mv "$READY_FILE.tmp" "$READY_FILE"
  while [ ! -f "$READY_FILE.go" ]; do sleep 0.05; done
fi
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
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
	d.cfg.AgentTimeout = time.Minute
	d.environments = newEnvironmentService(d.cfg, &recordingEnvironmentReporter{}, nil, d.logger)

	readyFile := filepath.Join(t.TempDir(), "ready")
	firstTask := makeLocalWorktreeTask(d.cfg.DaemonID, repo, "task-kiro-111111111111", "issue-11153", "MUL-9813", "agent-kiro", map[string]string{
		"PAGE": "first", "READY_FILE": readyFile,
	})
	owner := localenv.Task{TaskID: firstTask.ID, IssueID: firstTask.IssueID, WorkspaceID: firstTask.WorkspaceID}
	started := make(chan error, 1)
	var previewURL string
	go func() {
		started <- func() error {
			defer os.WriteFile(readyFile+".go", nil, 0o600)
			workDir, err := waitForFile(readyFile)
			if err != nil {
				return err
			}
			task := owner
			task.RootDir = workDir
			if _, err := d.environments.manager.Start(task, workDir, "preview", os.Getenv("PATH")); err != nil {
				return err
			}
			addr, err := waitForFile(addrFile)
			previewURL = "http://" + addr
			return err
		}()
	}()
	t.Cleanup(func() { d.environments.manager.Stop(owner, "preview") })

	first, err := d.runTask(context.Background(), firstTask, "kiro", 0, d.logger)
	if startErr := <-started; startErr != nil {
		t.Fatalf("start preview: %v", startErr)
	}
	if err != nil || first.Status != "completed" || first.BranchName == "" || first.DurableWorkDir != repo {
		t.Fatalf("first run = %+v, err=%v\nlogs:\n%s", first, err, logs.String())
	}
	if status, body := fetchStatus(t, previewURL+"/page.txt"); status != http.StatusOK || body != "first\n" {
		t.Fatalf("preview after the run = %d %q, want its page", status, body)
	}

	// The next run continues the same branch while the preview still shows what
	// the first one delivered.
	secondTask := makeLocalWorktreeTask(d.cfg.DaemonID, repo, "task-kiro-222222222222", "issue-11153", "MUL-9813", "agent-kiro", map[string]string{
		"PAGE": "second",
	})
	secondTask.PriorWorkDir = first.WorkDir
	second, err := d.runTask(context.Background(), secondTask, "kiro", 0, d.logger)
	if err != nil || second.Status != "completed" || second.BranchName != first.BranchName {
		t.Fatalf("second run = %+v, err=%v, want it on branch %q\nlogs:\n%s", second, err, first.BranchName, logs.String())
	}
	if got := gitOK(t, repo, "show", first.BranchName+":page.txt"); got != "first\nsecond" {
		t.Fatalf("page on the branch = %q, want both runs' lines", got)
	}
	if status, body := fetchStatus(t, previewURL+"/page.txt"); status != http.StatusOK || body != "first\n" {
		t.Fatalf("preview after the second run = %d %q, want the first run's page", status, body)
	}

	// A daemon that restarted meanwhile adopts the preview, and removes the
	// worktree only after stopping it.
	restarted := newEnvironmentService(d.cfg, &recordingEnvironmentReporter{}, nil, d.logger)
	trashed := filepath.Join(t.TempDir(), "worktree")
	restarted.trashPath = func(string) (string, error) { return trashed, nil }
	if err := restarted.manager.Load(); err != nil {
		t.Fatal(err)
	}
	restarted.releaseWorktrees()
	if status, _ := fetchStatus(t, previewURL+"/page.txt"); status != http.StatusOK {
		t.Fatalf("preview after a daemon restart = %d", status)
	}
	if _, err := restarted.manager.Stop(owner, "preview"); err != nil {
		t.Fatal(err)
	}
	restarted.releaseWorktrees()
	for deadline := time.Now().Add(20 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, err := os.Lstat(first.WorkDir); os.IsNotExist(err) && !restarted.releasing.Load() {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the worktree is still there after its preview stopped\nlogs:\n%s", logs.String())
		}
	}
	if got := gitOK(t, repo, "worktree", "list", "--porcelain"); strings.Count(got, "worktree ") != 1 {
		t.Fatalf("worktrees still registered:\n%s", got)
	}
}
