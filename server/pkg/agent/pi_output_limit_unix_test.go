//go:build !windows

package agent

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

func TestPiExecuteOutputTokenLimit(t *testing.T) {
	t.Parallel()
	const length = `{"role":"assistant","model":"test","stopReason":"length"}`
	const stop = `{"role":"assistant","model":"test","stopReason":"stop"}`
	const partial = `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"partial reply"}}`
	for _, tc := range []struct {
		name      string
		events    []string
		failed    bool
		output    string
		runtimeID string
		rpc       bool
	}{
		{"partial answer", []string{
			`{"type":"turn_start"}`, partial,
			`{"type":"turn_end","message":` + length + `}`,
			`{"type":"agent_end","messages":[` + length + `]}`,
		}, true, "partial reply", "pi", false},
		{"terminal message only", []string{
			`{"type":"agent_end","messages":[` + length + `]}`,
		}, true, "", "pi", false},
		{"turn end only", []string{
			`{"type":"turn_end","message":` + length + `}`,
			`{"type":"agent_end","messages":[]}`,
		}, true, "", "pi", false},
		{"recovered answer", []string{
			`{"type":"turn_start"}`, partial,
			`{"type":"turn_end","message":` + length + `}`,
			`{"type":"agent_end","messages":[` + length + `]}`,
			`{"type":"turn_start"}`,
			`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"complete reply"}}`,
			`{"type":"turn_end","message":` + stop + `}`,
			`{"type":"agent_end","messages":[` + stop + `]}`,
		}, false, "complete reply", "pi", false},
		{"recovered answer without stop reason", []string{
			`{"type":"turn_start"}`, partial,
			`{"type":"turn_end","message":` + length + `}`,
			`{"type":"turn_start"}`,
			`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"complete reply"}}`,
			`{"type":"turn_end","message":{"role":"assistant","model":"test"}}`,
			`{"type":"agent_end","messages":[{"role":"assistant","model":"test"}]}`,
		}, false, "complete reply", "pi", false},
		{"recovered after automatic retry", []string{
			`{"type":"turn_end","message":` + length + `}`,
			`{"type":"auto_retry_start"}`,
			`{"type":"auto_retry_end","success":true}`,
			`{"type":"agent_end","messages":[{"role":"assistant","model":"test"}]}`,
		}, false, "", "pi", false},
		{"Pi RPC settlement", []string{
			`{"type":"agent_start"}`,
			`{"type":"turn_start"}`, partial,
			`{"type":"turn_end","message":` + length + `}`,
			`{"type":"agent_end","messages":[` + length + `]}`,
			`{"type":"agent_settled","aborted":false}`,
		}, true, "partial reply", "pi", true},
		{"OMP print", []string{
			`{"type":"turn_start"}`, partial,
			`{"type":"turn_end","message":` + length + `}`,
			`{"type":"agent_end","messages":[` + length + `]}`,
		}, true, "partial reply", "omp", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			script := piEventStreamScript(tc.events)
			if tc.rpc {
				script = strings.Replace(script, "cat > /dev/null\n", "IFS= read -r initial || exit 21\n", 1)
				script += "cat >/dev/null\n"
			}
			dir := t.TempDir()
			fake := filepath.Join(dir, tc.runtimeID)
			writeTestExecutable(t, fake, []byte(script))
			sessionPath := filepath.Join(dir, "session.jsonl")
			if err := os.WriteFile(sessionPath, []byte("{}\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			backend, err := ResolveBackend(tc.runtimeID, Config{ExecutablePath: fake, Logger: slog.Default()})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			session, err := backend.Execute(ctx, "fixture prompt", ExecOptions{Cwd: dir, ResumeSessionID: sessionPath, EnableTaskSupplement: tc.rpc})
			if err != nil {
				t.Fatal(err)
			}
			result := waitPiResult(t, session, 5*time.Second)
			wantStatus := "completed"
			if tc.failed {
				wantStatus = "failed"
			}
			if result.Status != wantStatus || result.Output != tc.output {
				t.Fatalf("result=%+v; want %s with output %q", result, wantStatus, tc.output)
			}
			if tc.failed && !strings.Contains(result.Error, "output length limit") {
				t.Fatalf("error=%q; want output length limit", result.Error)
			}
			// A truncated reply is not evidence of an oversized history, so it
			// must not retire the session as a context overflow would.
			if tc.failed {
				if reason := taskfailure.Classify(result.Error); reason != taskfailure.ReasonAgentUnknown {
					t.Fatalf("failure reason=%q; want generic agent failure", reason)
				}
			}
			if !tc.failed && result.Error != "" {
				t.Fatalf("recovered run retains error %q", result.Error)
			}
		})
	}
}
