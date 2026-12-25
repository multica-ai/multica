package daemon

import (
	"context"
	"encoding/json"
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
)

// Run through task preparation and the actual ACP backend with a local fake
// CLI, so migration and launch must agree on the effective configuration.
func TestRunTask_QoderWorktreeResume(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	for _, tt := range []struct {
		name       string
		quotedArgs bool
		missing    bool
	}{
		{name: "task environment overrides inherited config"},
		{name: "quoted CLI config overrides environment", quotedArgs: true},
		{name: "missing history starts a fresh session", missing: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			home, configDir := t.TempDir(), t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("USERPROFILE", home)
			t.Setenv("QODER_CONFIG_DIR", filepath.Join(home, "inherited-config"))
			repo := createDaemonTestRepo(t)
			captureFile := filepath.Join(t.TempDir(), "requests.txt")
			fakeBin := filepath.Join(t.TempDir(), "qodercli")
			writeTestExecutable(t, fakeBin, []byte(`#!/bin/sh
printf '%s\n' "$@" > "$CAPTURE_FILE"
printf '%s\n' "$QODER_CONFIG_DIR" "$HOME" >> "$CAPTURE_FILE"
printf 'test change\n' > task-work.txt
while IFS= read -r line; do
  printf '%s\n' "$line" >> "$CAPTURE_FILE"
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{}}}\n' "$id"
      ;;
    *'"method":"session/new"'*|*'"method":"session/resume"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"session-configured"}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      printf '{"jsonrpc":"2.0","method":"session/notification","params":{"sessionId":"session-configured","update":{"type":"AgentMessageChunk","content":{"type":"text","text":"done"}}}}\n'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
      exit 0
      ;;
  esac
done
`))
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{}`))
			}))
			t.Cleanup(srv.Close)
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			d := &Daemon{
				client: NewClient(srv.URL), logger: logger, localPathLocks: NewLocalPathLocker(),
				workspaces: make(map[string]*workspaceState), activeEnvRoots: make(map[string]int),
				cfg: Config{
					DaemonID: "daemon-config", WorkspacesRoot: t.TempDir(), AgentTimeout: 5 * time.Second,
					ServerBaseURL: srv.URL, Agents: map[string]AgentEntry{"qoder": {Path: fakeBin}},
				},
			}
			ref, err := json.Marshal(localDirectoryRef{LocalPath: repo, DaemonID: d.cfg.DaemonID, ExecutionMode: localDirectoryModeWorktree})
			if err != nil {
				t.Fatal(err)
			}
			task := Task{
				ID: "task-config-first", WorkspaceID: "ws-config", IssueID: "issue-config",
				RuntimeID: "runtime-config", AgentID: "agent-config", AuthToken: "mat_config_test",
				Agent: &AgentData{ID: "agent-config", Name: "config-agent", CustomEnv: map[string]string{
					"QODER_CONFIG_DIR": configDir, "HOME": filepath.Join(home, "blocked-home"), "CAPTURE_FILE": captureFile,
				}},
				ProjectResources: []ProjectResourceData{{ID: "repo-config", ResourceType: localDirectoryResourceType, ResourceRef: ref}},
			}
			if tt.quotedArgs {
				task.Agent.CustomEnv["QODER_CONFIG_DIR"] = filepath.Join(home, "task-config")
				task.Agent.CustomArgs = []string{"--config-dir='" + configDir + "'"}
			}
			first, err := d.runTask(context.Background(), task, "qoder", 0, logger)
			if err != nil || first.Status != "completed" || first.BranchName == "" || first.SessionID == "" {
				t.Fatalf("first turn = %+v, %v", first, err)
			}
			if _, err := os.Stat(first.WorkDir); !os.IsNotExist(err) {
				t.Fatalf("prior worktree was not removed: %v", err)
			}
			// Remove the prior env root so the second turn falls back to a fresh
			// worktree path and exercises cross-worktree transcript migration.
			if err := os.RemoveAll(first.EnvRoot); err != nil {
				t.Fatalf("remove prior env root: %v", err)
			}
			const transcript = "{\"type\":\"user\",\"message\":{\"content\":\"prior discussion\"}}\n"
			if !tt.missing {
				src := filepath.Join(configDir, "projects", encodeTranscriptCwd(first.WorkDir), first.SessionID+".jsonl")
				if err := os.MkdirAll(filepath.Dir(src), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(src, []byte(transcript), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			task.ID, task.PriorSessionID, task.PriorWorkDir = "task-config-second", first.SessionID, first.WorkDir
			second, err := d.runTask(context.Background(), task, "qoder", 0, logger)
			if err != nil || second.Status != "completed" || second.BranchName != first.BranchName {
				t.Fatalf("second turn = %+v, %v", second, err)
			}
			capture, err := os.ReadFile(captureFile)
			if err != nil {
				t.Fatal(err)
			}
			text := string(capture)
			if !strings.Contains(text, task.Agent.CustomEnv["QODER_CONFIG_DIR"]+"\n"+home+"\n") {
				t.Fatalf("subprocess received unexpected environment: %s", text)
			}
			if tt.quotedArgs && !strings.Contains(text, "--config-dir="+configDir+"\n") {
				t.Fatalf("CLI config argument was not normalized: %s", text)
			}
			wantMethod := "session/resume"
			if tt.missing {
				wantMethod = "session/new"
			}
			setups := 0
			for _, line := range strings.Split(text, "\n") {
				var request struct {
					Method string
					Params struct{ Cwd, SessionID string }
				}
				if json.Unmarshal([]byte(line), &request) != nil ||
					(request.Method != "session/new" && request.Method != "session/resume") {
					continue
				}
				setups++
				if request.Method != wantMethod || request.Params.Cwd != second.WorkDir ||
					(!tt.missing && request.Params.SessionID != first.SessionID) {
					t.Fatalf("unexpected session setup: %+v", request)
				}
			}
			if setups != 1 {
				t.Fatalf("got %d session setup requests, want one", setups)
			}
			dst := filepath.Join(configDir, "projects", encodeTranscriptCwd(second.WorkDir), first.SessionID+".jsonl")
			data, err := os.ReadFile(dst)
			if tt.missing {
				if !os.IsNotExist(err) {
					t.Fatalf("missing history created a transcript: %q, %v", data, err)
				}
			} else if err != nil || string(data) != transcript {
				t.Fatalf("second turn transcript = %q, %v", data, err)
			}
		})
	}
}
