package daemon

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// A daemon restart while a completed runtime's result is still queued must
// replay the exact output once for both OpenClaw and OpenCode runs, and a
// second replay must not duplicate it.
func TestTerminalReportReplaysLargeOutputAfterDaemonRestart(t *testing.T) {
	for _, provider := range []string{"openclaw", "opencode"} {
		t.Run(provider, func(t *testing.T) {
			cfg := Config{
				ServerBaseURL:  "https://api.example.test",
				WorkspacesRoot: t.TempDir(),
				Profile:        "restart-output-" + provider,
				DaemonID:       "daemon-restart-" + provider,
			}
			logger := slog.New(slog.NewTextHandler(io.Discard, nil))
			output := strings.Repeat("界", 200000)
			report := terminalTaskReport{
				kind:      terminalTaskReportComplete,
				taskID:    "task-" + provider,
				output:    output,
				sessionID: "session-" + provider,
				workDir:   "/work/" + provider,
			}

			beforeRestart := New(cfg, logger)
			beforeRestart.terminalReportSend = func(context.Context, terminalTaskReport, []time.Duration) error {
				return errors.New("network unavailable")
			}
			if err := beforeRestart.reportTerminalTask(context.Background(), report); err == nil {
				t.Fatal("terminal report unexpectedly succeeded before restart")
			}

			afterRestart := New(cfg, logger)
			var replayed []terminalTaskReport
			afterRestart.terminalReportSend = func(_ context.Context, got terminalTaskReport, schedule []time.Duration) error {
				if schedule != nil {
					t.Fatalf("replay schedule = %v, want one HTTP attempt", schedule)
				}
				replayed = append(replayed, got)
				return nil
			}
			pending, delivered := afterRestart.replayPendingTerminalReports(context.Background())
			if pending != 0 || delivered != 1 {
				t.Fatalf("restart replay pending=%d delivered=%d, want 0/1", pending, delivered)
			}
			if len(replayed) != 1 || replayed[0] != report || replayed[0].output != output {
				t.Fatalf("restart replay lost or changed the complete output: %d records", len(replayed))
			}
			pending, delivered = afterRestart.replayPendingTerminalReports(context.Background())
			if pending != 0 || delivered != 0 || len(replayed) != 1 {
				t.Fatalf("second replay duplicated the result: pending=%d delivered=%d records=%d", pending, delivered, len(replayed))
			}
		})
	}
}
