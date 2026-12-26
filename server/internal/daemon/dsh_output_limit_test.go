package daemon

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/cli"
)

func TestRunTaskDshChatOutputLimit(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	t.Setenv(cli.TaskConfigRootEnv, t.TempDir())
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte("{}"))
	}))
	t.Cleanup(srv.Close)

	const (
		partial = "Here is the start of the answer.\n\n```text\nunfinished"
		notice  = "The agent reached the output limit. This reply may be incomplete.\n\n"
		failure = "DeepSeek Harness reached the output limit before producing a reply."
	)
	for _, tc := range []struct {
		name, status, reason, output string
		wantStatus, wantComment      string
	}{
		{"reasoning only", "completed", "max-tokens", "", "blocked", failure},
		{"whitespace only", "completed", "max-tokens", " \n", "blocked", failure},
		{"partial reply", "completed", "max-tokens", partial, "completed", notice + partial},
		{"escaped partial reply", "completed", "max-tokens", `First paragraph.\n\nSecond`, "completed", notice + "First paragraph.\n\nSecond"},
		{"partial reply quoting a fallback", "completed", "max-tokens", "The log reads: I reached the iteration limit", "completed", notice + "The log reads: I reached the iteration limit"},
		{"normal reply", "completed", "completed", "done", "completed", "done"},
		{"normal empty result", "completed", "completed", "", "completed", ""},
		{"cancelled", "cancelled", "cancelled", "", "cancelled", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			output, err := json.Marshal(tc.output)
			if err != nil {
				t.Fatal(err)
			}
			fake := filepath.Join(t.TempDir(), "dsh-fixture")
			writeTestExecutable(t, fake, []byte(fmt.Sprintf(`#!/bin/sh
case "$*" in
  *--version*) echo '0.2.2'; exit 0;;
  *--list-models*) echo '{"v":1,"type":"models","models":[{"id":"test/model","label":"Test model"}]}'; exit 0;;
esac
printf '%%s\n' '{"v":1,"type":"ready","runtime":"dsh"}'
IFS= read -r execute
printf '%%s\n' '{"v":1,"type":"session","request_id":"test-task","session_id":"test-session"}'
printf '%%s\n' '{"v":1,"type":"thinking","request_id":"test-task","content":"thinking"}'
printf '%%s\n' '{"v":1,"type":"result","request_id":"test-task","status":%q,"stop_reason":%q,"output":%s}'
`, tc.status, tc.reason, output)))
			logger := slog.Default()
			d := &Daemon{
				client: NewClient(srv.URL), logger: logger,
				workspaces: make(map[string]*workspaceState), activeEnvRoots: make(map[string]int),
				runtimeIndex: map[string]Runtime{"test-rt": {ID: "test-rt", Provider: "dsh"}},
				cfg: Config{
					WorkspacesRoot: t.TempDir(), AgentTimeout: 5 * time.Second, ServerBaseURL: srv.URL,
					Agents: map[string]AgentEntry{"dsh": {Path: fake}},
				},
			}
			task := Task{
				ID: "test-task", WorkspaceID: "test-ws", RuntimeID: "test-rt", ChatSessionID: "test-chat",
				AgentID: "test-agent", AuthToken: "mat_test_dsh",
				Agent: &AgentData{ID: "test-agent", Name: "test", Model: "test/model"},
			}
			result, err := d.runTask(t.Context(), task, "dsh", 0, logger)
			if err != nil {
				t.Fatal(err)
			}
			if result.Status != tc.wantStatus || result.Comment != tc.wantComment || result.SessionID != "test-session" {
				t.Fatalf("got status=%q, comment=%q, session=%q, want %q, %q, test-session", result.Status, result.Comment, result.SessionID, tc.wantStatus, tc.wantComment)
			}
		})
	}
}
