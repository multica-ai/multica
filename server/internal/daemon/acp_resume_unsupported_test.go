package daemon

import (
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

const acpResumeFixture = `#!/bin/sh
case "$*" in *--version*) echo '1.0.0'; exit 0;; esac
while IFS= read -r line; do
  printf '%s\n' "$line" >> "$ACP_CAPTURE"
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*) printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{}}}\n' "$id" ;;
    *'"method":"session/new"'*) printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses-%s"}}\n' "$id" "$$" ;;
    *'"method":"session/prompt"'*)
      sid=$(printf '%s' "$line" | sed -n 's/.*"sessionId":"\([^"]*\)".*/\1/p')
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"%s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"done"}}}}\n' "$sid"
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id" ;;
    *'"method":"session/load"'*) printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32000,"message":"Session expired, please login again"}}\n' "$id" ;;
    *) printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32601,"message":"Method not found"}}\n' "$id" ;;
  esac
done
`

// newACPResumeTestDaemon runs provider against an ACP agent that starts new
// sessions, does not implement session/resume, and answers session/load with
// an expired login. The returned func counts requests for a method.
func newACPResumeTestDaemon(t *testing.T, provider string) (*Daemon, Task, func(method string) int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	t.Setenv("HOME", t.TempDir())
	capture := filepath.Join(t.TempDir(), "requests.jsonl")
	t.Setenv("ACP_CAPTURE", capture)
	fake := filepath.Join(t.TempDir(), provider+"-fixture")
	writeTestExecutable(t, fake, []byte(acpResumeFixture))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)
	d := &Daemon{
		client: NewClient(srv.URL), logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		workspaces: make(map[string]*workspaceState), activeEnvRoots: make(map[string]int),
		runtimeIndex: map[string]Runtime{"test-rt": {ID: "test-rt", Provider: provider}},
		cfg: Config{
			WorkspacesRoot: t.TempDir(), AgentTimeout: 30 * time.Second, ServerBaseURL: srv.URL,
			Agents: map[string]AgentEntry{provider: {Path: fake}},
		},
	}
	task := Task{
		ID: "run-1", WorkspaceID: "test-ws", RuntimeID: "test-rt", IssueID: "test-issue",
		AgentID: "test-agent", AuthToken: "mat_test_resume",
		Agent: &AgentData{ID: "test-agent", Name: "test"},
	}
	return d, task, func(method string) int {
		t.Helper()
		requests, err := os.ReadFile(capture)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Count(string(requests), `"method":"`+method+`"`)
	}
}

// GH #14435: an ACP agent without session/resume answers -32601. Every later
// run on the issue must still complete, on a fresh session, instead of
// replaying the same refused resume.
func TestRunTaskStartsFreshWhenACPAgentLacksResume(t *testing.T) {
	d, task, requests := newACPResumeTestDaemon(t, "kimi")
	for run, id := range []string{"run-1", "run-2", "run-3"} {
		task.ID = id
		prior := task.PriorSessionID
		result, err := d.runTask(t.Context(), task, "kimi", 0, d.logger)
		if err != nil || result.Status != "completed" || result.SessionID == "" || result.SessionID == prior {
			t.Fatalf("%s = %+v, err=%v; want completed on a new session", id, result, err)
		}
		if result.RetiredSessionID != prior {
			t.Errorf("%s retired session %q, want %q", id, result.RetiredSessionID, prior)
		}
		if got := requests("session/resume"); got != run {
			t.Errorf("after %s: %d session/resume requests, want %d", id, got, run)
		}
		task.PriorWorkDir, task.PriorSessionID = result.WorkDir, result.SessionID
	}
}

// An expired login says nothing about the session: the run fails once, and the
// session stays available for the run after the user signs in again.
func TestRunTaskKeepsACPSessionOnExpiredLogin(t *testing.T) {
	d, task, requests := newACPResumeTestDaemon(t, "qwenpaw")
	first, err := d.runTask(t.Context(), task, "qwenpaw", 0, d.logger)
	if err != nil || first.Status != "completed" || first.SessionID == "" {
		t.Fatalf("first run = %+v, err=%v", first, err)
	}
	task.ID, task.PriorWorkDir, task.PriorSessionID = "run-2", first.WorkDir, first.SessionID
	second, err := d.runTask(t.Context(), task, "qwenpaw", 0, d.logger)
	if err != nil || second.Status == "completed" || !strings.Contains(second.Comment, "please login again") {
		t.Fatalf("second run = %+v, err=%v; want the login error", second, err)
	}
	if second.RetiredSessionID != "" {
		t.Errorf("second run retired session %q", second.RetiredSessionID)
	}
	if loads, news := requests("session/load"), requests("session/new"); loads != 1 || news != 1 {
		t.Errorf("session/load=%d session/new=%d, want one each: no fresh retry", loads, news)
	}
}
