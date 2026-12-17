package daemon

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"
)

func TestShellPollWatchdog(t *testing.T) {
	t.Parallel()
	const pidPoll = `cd repo && for i in 1 2 3 4 5 6; do sleep 100; T=$(ps -p 42 >/dev/null && ps -o time= -p 42 || echo done); echo "tsc:$T"; if [ "$T" = done ]; then break; fi; done; uptime; tail -20 logs/typecheck.log`
	const logPoll = `for i in $(seq 1 55); do grep -q "EXIT=" repo/vitest.log 2>/dev/null && break; sleep 10; done; tail -25 repo/vitest.log`
	for _, tc := range []struct {
		name, command string
		output        func(int) string
		wantStop      bool
	}{
		{
			name:    "changing process time and uptime without build output",
			command: pidPoll,
			output: func(i int) string {
				payload, _ := json.Marshal(map[string]any{"structuredContent": map[string]any{
					"output":            fmt.Sprintf("tsc: 0:%02d.23\n 6:%02d up 31 days,  load averages: 8.35\n", i, i),
					"wall_time_seconds": 600 + i,
				}})
				return string(payload)
			},
			wantStop: true,
		},
		{
			name:     "repeated waiting for the same test log",
			command:  logPoll,
			output:   func(int) string { return "RUN v4.1.0" },
			wantStop: true,
		},
		{
			name:    "the poll prints a timestamp separately from an unchanged log",
			command: `for i in 1 2 3; do sleep 58; if grep -q "DONE" build.log; then break; fi; done; date +%T; tail -30 build.log`,
			output: func(i int) string {
				return fmt.Sprintf("06:34:%02d\n=== go build ===", i)
			},
			wantStop: true,
		},
		{
			name:    "slow test keeps delivering new results",
			command: logPoll,
			output:  func(i int) string { return fmt.Sprintf("passed %d suites", i) },
		},
		{
			name:    "a foreground test retried by the agent",
			command: "pnpm exec vitest run",
			output:  func(int) string { return "" },
		},
		{
			name:    "a loop that runs tests itself",
			command: "for i in 1 2 3; do sleep 60; go test ./... >> build.log; tail -3 build.log; done",
			output:  func(int) string { return "" },
		},
		{
			name:    "the watched test already reported its exit",
			command: logPoll,
			output:  func(int) string { return "Test Files 1 failed\nEXIT=1\n" },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newShellPollWatchdog(45 * time.Minute)
			for i := range 7 {
				at := time.Duration(i) * 10 * time.Minute
				id := fmt.Sprint(i)
				p.observeUse(id, "bash", map[string]any{"command": tc.command})
				got := p.observeResult(id, tc.output(i), at)
				if tc.wantStop && i >= 5 {
					if got == "" {
						t.Fatalf("expected shell polling to stop at poll %d, got %+v", i+1, got)
					}
				} else if got != "" {
					t.Fatalf("unexpected stop at poll %d: %+v", i+1, got)
				}
			}
		})
	}
}

func TestShellPollWatchdogDisabled(t *testing.T) {
	t.Parallel()
	watchdog := newShellPollWatchdog(0)
	watchdog.observeUse("poll", "bash", map[string]any{
		"command": "for i in 1 2 3; do sleep 10; tail -3 test.log; done",
	})
	if len(watchdog.inFlight) != 0 || watchdog.observeResult("poll", "", time.Hour) != "" {
		t.Fatal("a disabled tool watchdog must not track shell polls")
	}
}
