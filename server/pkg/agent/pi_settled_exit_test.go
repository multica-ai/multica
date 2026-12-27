package agent

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const (
	piSettledExitHelperEnv = "PI_SETTLED_EXIT_HELPER"
	piSettledExitMarkerEnv = "PI_SETTLED_EXIT_MARKER"
	piSettledExitTestGrace = 900 * time.Millisecond
)

// TestPiSettledExitHelperProcess stands in for a Pi whose run has settled but
// whose process stays alive, as it does when an extension's session_shutdown
// handler never resolves or an extension keeps a timer or socket open.
func TestPiSettledExitHelperProcess(t *testing.T) {
	mode := os.Getenv(piSettledExitHelperEnv)
	if mode == "" {
		return
	}
	emit := func(lines ...string) {
		for _, line := range lines {
			fmt.Println(line)
		}
	}
	turn := func(text string) {
		emit(`{"type":"agent_start"}`, `{"type":"turn_start"}`,
			`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"`+text+`"}}`,
			`{"type":"turn_end","message":{"role":"assistant","stopReason":"stop"}}`,
			`{"type":"agent_end","messages":[]}`)
	}
	const settled = `{"type":"agent_settled","aborted":false}`
	const aborted = `{"type":"agent_settled","aborted":true}`

	if strings.HasPrefix(mode, "rpc") {
		_ = bufio.NewScanner(os.Stdin).Scan()
	} else {
		_, _ = io.Copy(io.Discard, os.Stdin)
	}
	switch mode {
	case "rpc-error":
		emit(`{"type":"agent_start"}`, `{"type":"turn_start"}`,
			`{"type":"turn_end","message":{"role":"assistant","stopReason":"error","errorMessage":"provider down"}}`,
			`{"type":"agent_end","messages":[]}`, settled)
	case "rpc-handled":
		emit(`{"type":"response","id":"initial-prompt","command":"prompt","success":true,"data":{"disposition":"handled"}}`)
	case "rpc-rejected":
		emit(`{"type":"response","id":"initial-prompt","command":"prompt","success":false,"error":"bad model"}`)
	case "rpc-stdout-closed":
		turn("answer")
		emit(settled)
		_ = os.Stdout.Close()
	case "json-continues":
		// An extension can start another run from its agent_settled handler.
		turn("first")
		emit(settled, `{"type":"agent_start"}`)
		time.Sleep(4 * piSettledExitTestGrace)
		turn("second")
		emit(settled)
		os.Exit(0)
	case "json-compacts-then-continues":
		turn("first")
		emit(settled, `{"type":"compaction_start","reason":"threshold"}`)
		time.Sleep(4 * piSettledExitTestGrace)
		emit(`{"type":"compaction_end","reason":"threshold","willRetry":false}`)
		turn("second")
		emit(settled)
	case "json-compacts-only":
		turn("answer")
		emit(settled, `{"type":"compaction_start","reason":"manual"}`, `{"type":"compaction_end","reason":"manual","willRetry":false}`)
	case "json-aborted", "rpc-aborted":
		turn("partial")
		emit(aborted)
	case "json-aborted-then-continues":
		turn("partial")
		emit(aborted)
		turn("second")
		emit(settled)
	case "rpc-slow-shutdown":
		// Pi saves refreshed credentials before it exits.
		turn("answer")
		emit(settled)
		time.Sleep(piSettledExitTestGrace / 3)
		if err := os.WriteFile(os.Getenv(piSettledExitMarkerEnv), []byte("saved"), 0o600); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	default:
		turn("answer")
		emit(settled)
	}
	time.Sleep(time.Minute)
	os.Exit(0)
}

// TestPiExecuteSettledRunDoesNotWaitForProcessExit covers GitHub #13997: Pi
// reports agent_settled once nothing will continue the run, so a process that
// never exits afterwards must not keep the run open or change its outcome.
func TestPiExecuteSettledRunDoesNotWaitForProcessExit(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		mode, status, output, errText string
		saved                         bool
	}{
		{mode: "rpc", status: "completed", output: "answer"},
		{mode: "rpc-stdout-closed", status: "completed", output: "answer"},
		{mode: "rpc-handled", status: "completed"},
		{mode: "rpc-error", status: "failed", errText: "provider down"},
		{mode: "rpc-rejected", status: "failed", errText: "bad model"},
		{mode: "json", status: "completed", output: "answer"},
		{mode: "json-continues", status: "completed", output: "second"},
		{mode: "json-compacts-then-continues", status: "completed", output: "second"},
		{mode: "json-compacts-only", status: "completed", output: "answer"},
		{mode: "json-aborted", status: "aborted", output: "partial", errText: "aborted"},
		{mode: "rpc-aborted", status: "aborted", output: "partial", errText: "aborted"},
		{mode: "json-aborted-then-continues", status: "completed", output: "second"},
		{mode: "rpc-slow-shutdown", status: "completed", output: "answer", saved: true},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			t.Parallel()
			marker := filepath.Join(t.TempDir(), "saved")
			backend, err := New("pi", Config{
				ExecutablePath: executable,
				LaunchPrefix:   []string{"-test.run=^TestPiSettledExitHelperProcess$", "--"},
				Env:            map[string]string{piSettledExitHelperEnv: tc.mode, piSettledExitMarkerEnv: marker},
				Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
			})
			if err != nil {
				t.Fatal(err)
			}
			backend.(*piBackend).settledExitGrace = piSettledExitTestGrace
			backend.(*piBackend).terminateGrace = 100 * time.Millisecond

			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			session, err := backend.Execute(ctx, "initial", ExecOptions{
				Cwd:                  t.TempDir(),
				ResumeSessionID:      filepath.Join(t.TempDir(), "session.jsonl"),
				EnableTaskSupplement: strings.HasPrefix(tc.mode, "rpc"),
			})
			if err != nil {
				t.Fatal(err)
			}
			for range session.Messages {
			}
			result := <-session.Result
			if ctx.Err() != nil {
				t.Fatalf("run stayed open until the test cancelled it: %+v", result)
			}
			if result.Status != tc.status || result.Output != tc.output || !strings.Contains(result.Error, tc.errText) || (tc.errText == "" && result.Error != "") {
				t.Fatalf("result=%+v, want status=%q output=%q error containing %q", result, tc.status, tc.output, tc.errText)
			}
			if _, err := os.Stat(marker); tc.saved && err != nil {
				t.Fatalf("Pi was stopped before it finished saving: %v", err)
			}
			if result.SessionID == "" {
				t.Fatal("result lost the session ID")
			}
		})
	}
}

// Pi allows 15 seconds per OAuth refresh request and saves the rotated token
// before it exits; see defaultPiSettledExitGrace.
func TestPiSettledExitGraceOutlastsCredentialRefresh(t *testing.T) {
	const piOAuthRequestTimeout = 15 * time.Second
	if defaultPiSettledExitGrace < 2*piOAuthRequestTimeout {
		t.Fatalf("grace %s leaves no room for a %s refresh plus lock wait and save", defaultPiSettledExitGrace, piOAuthRequestTimeout)
	}
}
