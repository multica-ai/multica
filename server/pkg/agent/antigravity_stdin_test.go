package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// antigravityStdinHelperEnv re-executes the test binary as a stand-in `agy`
// for the prompt transport test; its value picks the behavior. The stand-in is
// a native process rather than a shell script so the same cases run on
// Windows, where CreateProcess enforces the command line limit of #9148.
const (
	antigravityStdinHelperEnv = "MULTICA_ANTIGRAVITY_STDIN_HELPER"
	antigravityStdinHelperDir = "MULTICA_ANTIGRAVITY_STDIN_HELPER_DIR"
)

// runFakeAntigravityStdin is dispatched from TestMain.
func runFakeAntigravityStdin(mode string) {
	record := func(name string, data []byte) {
		if err := os.WriteFile(filepath.Join(os.Getenv(antigravityStdinHelperDir), name), data, 0o600); err != nil {
			fmt.Fprintf(os.Stderr, "fake agy: record %s: %v\n", name, err)
			os.Exit(1)
		}
	}
	switch mode {
	case "complete":
		argv, _ := json.Marshal(os.Args[1:])
		record("argv", argv)
		// More than a pipe buffer of output before the first read.
		fmt.Print(strings.Repeat("padding\n", 10000))
		stdin, err := io.ReadAll(os.Stdin) // returns only once the daemon closes stdin
		if err != nil {
			fmt.Fprintf(os.Stderr, "fake agy: read stdin: %v\n", err)
			os.Exit(1)
		}
		record("stdin", stdin)
		fmt.Println(`{"event":"result","result":{"conversation_id":"c-stdin","status":"SUCCESS","response":"ok"}}`)
	case "reject":
		fmt.Println(`{"event":"result","result":{"status":"ERROR","error":"invalid model selection: no-such-model"}}`)
		os.Exit(1)
	case "hang":
		fmt.Println(`{"event":"step_update","step_update":{"conversation_id":"c-stdin","step_index":0,"step_type":"agent_response","state":"ACTIVE","text_delta":"working"}}`)
		time.Sleep(time.Minute)
	case "diagnostic":
		fmt.Println("diagnostic")
	case "silent":
	}
}

// The prompt is one stream-json user frame on stdin, so a frame larger than
// the OS pipe buffer must not deadlock the run: agy drains stdin only while
// the daemon reads its stdout, which the fake fills first to prove it. When
// agy exits before reading stdin — an unknown --model fails that way — the
// closed pipe is not the error; agy's own result is. A run that never took
// the prompt and did not finish its turn fails on the write itself, whatever
// it printed along the way.
func TestAntigravityBackendDeliversPromptOnStdin(t *testing.T) {
	t.Parallel()

	large := strings.Repeat("第一行 \"quoted\" \\ backslash\r\nnext 'line' €🙂\n", 12<<10)
	if len(large) <= 512<<10 {
		t.Fatalf("prompt is %d bytes; it must exceed the pipe buffer and the 128 KiB argv limit", len(large))
	}
	for _, tc := range []struct{ name, mode, prompt, wantStatus, wantError string }{
		{name: "past the Windows command line limit", mode: "complete", prompt: strings.Repeat("x", 34000), wantStatus: "completed"},
		{name: "past the pipe buffer", mode: "complete", prompt: large, wantStatus: "completed"},
		{name: "rejected before reading stdin", mode: "reject", prompt: large, wantStatus: "failed", wantError: "invalid model selection"},
		{name: "cancelled before reading stdin", mode: "hang", prompt: large, wantStatus: "aborted"},
		{name: "exits silently before reading stdin", mode: "silent", prompt: large, wantStatus: "failed", wantError: "write agy prompt"},
		{name: "prints without finishing the turn", mode: "diagnostic", prompt: large, wantStatus: "failed", wantError: "write agy prompt"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			self, err := os.Executable()
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			backend, err := New("antigravity", Config{ExecutablePath: self, Logger: quietAntigravityLogger(),
				Env: map[string]string{antigravityStdinHelperEnv: tc.mode, antigravityStdinHelperDir: dir}})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			session, err := backend.Execute(ctx, tc.prompt, ExecOptions{})
			if err != nil {
				t.Fatal(err)
			}
			for msg := range session.Messages {
				if tc.mode == "hang" && msg.Type == MessageText && msg.Content == "working" {
					cancel()
				}
			}
			result := <-session.Result
			if result.Status != tc.wantStatus || !strings.Contains(result.Error, tc.wantError) {
				t.Fatalf("result = %+v, want status %q and error containing %q", result, tc.wantStatus, tc.wantError)
			}
			if tc.mode != "complete" {
				return
			}

			argv, err := os.ReadFile(filepath.Join(dir, "argv"))
			if err != nil {
				t.Fatal(err)
			}
			var args []string
			if err := json.Unmarshal(argv, &args); err != nil {
				t.Fatal(err)
			}
			if slices.Contains(args, "-p") || len(argv) > 4096 {
				t.Fatalf("prompt leaked into argv (%d bytes): %.200q", len(argv), argv)
			}
			raw, err := os.ReadFile(filepath.Join(dir, "stdin"))
			if err != nil {
				t.Fatal(err)
			}
			var frame struct {
				Event   string
				Message struct{ Content string }
			}
			if err := json.Unmarshal(raw, &frame); err != nil {
				t.Fatalf("stdin is not one JSON frame: %v: %.60q", err, raw)
			}
			if frame.Event != "user" || frame.Message.Content != tc.prompt {
				t.Fatalf("stdin frame event = %q, content bytes = %d, want user and %d", frame.Event, len(frame.Message.Content), len(tc.prompt))
			}
		})
	}
}
