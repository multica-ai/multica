//go:build unix

package agent

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestOmpFreshRunReportsPersistedSessionMidRun(t *testing.T) {
	for _, tc := range []struct {
		name    string
		files   []string
		wantPin bool
	}{
		{name: "lazy transcript", files: []string{"chosen.jsonl"}, wantPin: true},
		{name: "ambiguous transcripts", files: []string{"a.jsonl", "b.jsonl"}},
		{name: "no transcript"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			control := t.TempDir()

			// OMP writes a fresh transcript lazily, after agent_start. The
			// fixture waits for the test before persisting it.
			script := "#!/bin/sh\n" +
				"while [ \"$#\" -gt 0 ]; do\n" +
				"  if [ \"$1\" = \"--session-dir\" ]; then dir=\"$2\"; shift; fi\n" +
				"  shift\n" +
				"done\n" +
				"cat > /dev/null\n" +
				"echo '{\"type\":\"agent_start\"}'\n" +
				"while [ ! -e '" + control + "/persist' ]; do sleep 0.01; done\n" +
				": > \"$dir/empty.jsonl\"\n"
			for _, name := range tc.files {
				script += "echo '{\"type\":\"session\",\"id\":\"test\"}' > \"$dir/" + name + "\"\n"
			}
			script += "echo '{\"type\":\"tool_execution_start\",\"toolCallId\":\"c1\",\"toolName\":\"read\"}'\n" +
				"echo '{\"type\":\"tool_execution_end\",\"toolCallId\":\"c1\"}'\n" +
				"exec sleep 300\n"

			fake := filepath.Join(t.TempDir(), "omp")
			writeTestExecutable(t, fake, []byte(script))
			backend, err := ResolveBackend("omp", Config{ExecutablePath: fake, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			session, err := backend.Execute(ctx, "hello", ExecOptions{Timeout: 10 * time.Second})
			if err != nil {
				t.Fatal(err)
			}

			var pinned []string
			sawToolEnd := false
			for msg := range session.Messages {
				switch msg.Type {
				case MessageStatus:
					if msg.SessionID == "" {
						if err := os.WriteFile(filepath.Join(control, "persist"), nil, 0o600); err != nil {
							t.Error(err)
						}
					} else {
						pinned = append(pinned, msg.SessionID)
						contender, locked, err := tryLockPiSessionFile(msg.SessionID)
						if err != nil {
							t.Errorf("tryLockPiSessionFile(%q) while running: %v", msg.SessionID, err)
						}
						if locked {
							releasePiSessionFileLock(contender)
							t.Errorf("transcript %q was not locked when reported mid-run", msg.SessionID)
						}
					}
				case MessageToolUse:
					if tc.wantPin && len(pinned) == 0 {
						t.Error("fresh omp run started a tool without reporting its persisted session")
					}
				case MessageToolResult:
					sawToolEnd = true
					cancel()
				}
			}
			result := <-session.Result
			if !sawToolEnd {
				t.Fatalf("run did not reach the end of the tool call: %+v", result)
			}
			if !tc.wantPin {
				if len(pinned) != 0 {
					t.Fatalf("pinned %v, want no mid-run session", pinned)
				}
				return
			}
			matches, err := filepath.Glob(filepath.Join(home, ".multica", "pi-sessions", "omp-*", "chosen.jsonl"))
			if err != nil || len(matches) != 1 {
				t.Fatalf("transcripts = %v, err = %v", matches, err)
			}
			want := matches[0]
			if len(pinned) != 1 || pinned[0] != want {
				t.Fatalf("mid-run sessions = %v, want [%s]", pinned, want)
			}
			if result.SessionID != want {
				t.Fatalf("result session = %q, want %q", result.SessionID, want)
			}
			contender, locked, err := tryLockPiSessionFile(result.SessionID)
			if err != nil {
				t.Fatalf("tryLockPiSessionFile(%q) after exit: %v", result.SessionID, err)
			}
			if !locked {
				t.Fatalf("transcript %q is still locked after result arrived", result.SessionID)
			}
			releasePiSessionFileLock(contender)
		})
	}
}
