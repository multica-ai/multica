//go:build !windows

package daemon

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A long OpenCode run whose closing answer is one short sentence quoting a
// fallback notice is a success; the same run ending on the notice itself is
// still blocked. The run's result is only the closing text, so nothing but that
// sentence is left for the classifier to judge.
func TestRunTaskOpenCodeQuotedNoticeIsNotPoisoned(t *testing.T) {
	for _, tc := range []struct {
		name, answer, wantStatus, wantReason string
	}{
		{"answer quotes the notice", "Fixed the “I reached the iteration limit” warning. Tests pass.", "completed", ""},
		{"run ends on the notice", "I reached the iteration limit and couldn't generate a summary.", "blocked", FailureReasonIterationLimit},
	} {
		t.Run(tc.name, func(t *testing.T) {
			redirectTestHome(t, t.TempDir())
			t.Setenv("MULTICA_OPENCODE_TRANSPORT", "run")
			bin := filepath.Join(t.TempDir(), "opencode")
			script := `#!/bin/sh
[ "$1" = run ] || exit 0
cat > /dev/null
i=0
while [ $i -lt 20 ]; do
  printf '%s\n' '{"type":"step_start","sessionID":"ses","part":{"type":"step-start"}}'
  printf '%s\n' '{"type":"text","sessionID":"ses","part":{"type":"text","text":"Let me check the next file before changing anything."}}'
  printf '%s\n' '{"type":"tool_use","sessionID":"ses","part":{"type":"tool","tool":"bash","callID":"c1","state":{"status":"completed","input":{"command":"ls"},"output":"ok"}}}'
  printf '%s\n' '{"type":"step_finish","sessionID":"ses","part":{"type":"step-finish","reason":"tool-calls","tokens":{"input":1,"output":1}}}'
  i=$((i+1))
done
printf '%s\n' '{"type":"step_start","sessionID":"ses","part":{"type":"step-start"}}'
printf '{"type":"text","sessionID":"ses","part":{"type":"text","text":"%s"}}\n' "$FAKE_ANSWER"
printf '%s\n' '{"type":"step_finish","sessionID":"ses","part":{"type":"step-finish","reason":"stop","tokens":{"input":1,"output":1}}}'
`
			if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"status":"running"}`))
			}))
			defer srv.Close()
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			d := &Daemon{
				client: NewClient(srv.URL), logger: logger,
				workspaces:     make(map[string]*workspaceState),
				runtimeIndex:   map[string]Runtime{"rt-quote": {ID: "rt-quote", Provider: "opencode"}},
				activeEnvRoots: make(map[string]int),
				agentVersions:  make(map[string]string),
				cfg:            Config{WorkspacesRoot: t.TempDir(), AgentTimeout: 20 * time.Second, ServerBaseURL: srv.URL, Agents: map[string]AgentEntry{"opencode": {Path: bin}}},
			}
			d.setAgentVersion("opencode", "1.18.31")
			task := Task{ID: "task-quote", WorkspaceID: "ws-quote", RuntimeID: "rt-quote", IssueID: "issue-quote", AgentID: "agent-quote", AuthToken: "mat_quote", Agent: &AgentData{ID: "agent-quote", Name: "quote-agent", CustomEnv: map[string]string{"FAKE_ANSWER": tc.answer}}}
			result, err := d.runTask(context.Background(), task, "opencode", 0, logger)
			if err != nil {
				t.Fatal(err)
			}
			if result.Status != tc.wantStatus || result.FailureReason != tc.wantReason || result.Comment != tc.answer {
				t.Fatalf("status = %q, reason = %q, comment = %q, want %q, %q, %q", result.Status, result.FailureReason, result.Comment, tc.wantStatus, tc.wantReason, tc.answer)
			}
		})
	}
}
