//go:build unix

package daemon

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

// Copilot confirms a resume with a session.resume event. If it exits before
// that event, the session is unusable and the task restarts on a new one. If it
// exits after, the session is fine and the failure must keep it.
func TestRunTaskCopilotExitAroundSessionResume(t *testing.T) {
	for _, tc := range []struct {
		name, event  string
		wantAttempts int
	}{
		{name: "before session.resume retries fresh", wantAttempts: 2},
		{name: "after session.resume keeps the session", event: `echo '{"type":"session.resume","data":{"eventCount":25}}'`, wantAttempts: 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			redirectTestHome(t, t.TempDir())
			t.Setenv("MULTICA_TASK_CONFIG_ROOT", "")
			dir := t.TempDir()
			attemptFile := filepath.Join(dir, "attempts")
			fakeBin := filepath.Join(dir, "copilot")
			writeTestExecutable(t, fakeBin, []byte(`#!/bin/sh
cat >/dev/null
printf '%s\n' "$*" >> "$COPILOT_ATTEMPTS"
case "$*" in
  *--resume*)
    `+tc.event+`
    exit 1
    ;;
esac
echo '{"type":"session.start","data":{"sessionId":"fresh-session"}}'
echo '{"type":"assistant.message","data":{"content":"done"}}'
echo '{"type":"result","sessionId":"fresh-session","exitCode":0}'
`))
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
			defer srv.Close()
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			d := &Daemon{
				client: NewClient(srv.URL), logger: logger,
				workspaces: make(map[string]*workspaceState), activeEnvRoots: make(map[string]int),
				runtimeIndex: map[string]Runtime{"rt-copilot": {ID: "rt-copilot", Provider: "copilot"}},
				cfg: Config{WorkspacesRoot: t.TempDir(), AgentTimeout: 10 * time.Second, ServerBaseURL: srv.URL,
					Agents: map[string]AgentEntry{"copilot": {Path: fakeBin}}},
			}
			task := Task{
				ID: "task-copilot", WorkspaceID: "ws-copilot", RuntimeID: "rt-copilot", IssueID: "issue-copilot",
				AgentID: "agent-copilot", AuthToken: "mat_copilot_fixture", PriorSessionID: "prior-session",
				Agent: &AgentData{ID: "agent-copilot", Name: "copilot-agent", CustomEnv: map[string]string{"COPILOT_ATTEMPTS": attemptFile}},
			}
			prior, err := execenv.Prepare(execenv.PrepareParams{
				WorkspacesRoot: d.cfg.WorkspacesRoot, WorkspaceID: task.WorkspaceID,
				TaskID: "prior-copilot", Provider: "copilot",
				Task: execenv.TaskContextForEnv{AgentID: task.AgentID, IssueID: task.IssueID},
			}, logger)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = prior.Cleanup(true) })
			prior.ReleaseLock()
			task.PriorWorkDir = prior.WorkDir

			result, err := d.runTask(t.Context(), task, "copilot", 0, logger)
			if err != nil {
				t.Fatalf("runTask: %v", err)
			}
			raw, err := os.ReadFile(attemptFile)
			if err != nil {
				t.Fatal(err)
			}
			attempts := strings.Split(strings.TrimSpace(string(raw)), "\n")
			if len(attempts) != tc.wantAttempts || !strings.Contains(attempts[0], "prior-session") {
				t.Fatalf("attempts = %q, want %d starting with a resume", attempts, tc.wantAttempts)
			}
			if tc.wantAttempts == 2 {
				if strings.Contains(attempts[1], "--resume") {
					t.Fatalf("retry resumed again: %q", attempts[1])
				}
				if result.Status != "completed" || result.SessionID != "fresh-session" || result.RetiredSessionID != "prior-session" {
					t.Fatalf("result = %+v, want completed on fresh-session with prior-session retired", result)
				}
				return
			}
			if result.Status != "blocked" || result.SessionID != "prior-session" || result.RetiredSessionID != "" {
				t.Fatalf("result = %+v, want a failure that keeps prior-session", result)
			}
		})
	}
}
