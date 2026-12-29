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

func TestOmpResumeRejectsAmbiguousDaemonSessionDir(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	control := t.TempDir()

	// Fresh run writes A.jsonl, waits for the test to observe the mid-run pin,
	// then writes a second non-empty B.jsonl and exits. A resumed run must be
	// rejected before launching the child process.
	script := "#!/bin/sh\n" +
		"dir=\"\"\n" +
		"while [ \"$#\" -gt 0 ]; do\n" +
		"  if [ \"$1\" = \"--session-dir\" ]; then dir=\"$2\"; shift; fi\n" +
		"  shift\n" +
		"done\n" +
		"cat > /dev/null\n" +
		"if [ -n \"$dir\" ]; then\n" +
		"  echo '{\"type\":\"session\",\"id\":\"a\"}' > \"$dir/A.jsonl\"\n" +
		"  echo '{\"type\":\"agent_start\"}'\n" +
		"  while [ ! -e '" + control + "/write-b' ]; do sleep 0.01; done\n" +
		"  echo '{\"type\":\"session\",\"id\":\"b\"}' > \"$dir/B.jsonl\"\n" +
		"  echo '{\"type\":\"agent_end\",\"messages\":[]}'\n" +
		"  exit 0\n" +
		"fi\n" +
		"echo '{\"type\":\"agent_start\"}'\n" +
		"echo '{\"type\":\"agent_end\",\"messages\":[]}'\n"

	fake := filepath.Join(t.TempDir(), "omp")
	writeTestExecutable(t, fake, []byte(script))
	backend, err := ResolveBackend("omp", Config{ExecutablePath: fake, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	if err != nil {
		t.Fatal(err)
	}

	session, err := backend.Execute(context.Background(), "hello", ExecOptions{Timeout: 10 * time.Second})
	if err != nil {
		t.Fatal(err)
	}

	var pinnedA string
	for msg := range session.Messages {
		if msg.Type == MessageStatus && msg.SessionID != "" {
			pinnedA = msg.SessionID
			if err := os.WriteFile(filepath.Join(control, "write-b"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
	}
	result := <-session.Result
	if pinnedA == "" {
		t.Fatalf("expected A.jsonl to be reported mid-run; result=%+v", result)
	}
	if result.SessionID != "" {
		t.Fatalf("expected empty final SessionID after B.jsonl was written, got %q", result.SessionID)
	}
	if result.Status != "failed" {
		t.Fatalf("expected failed fresh run after B.jsonl was written, got %+v", result)
	}

	// Resuming A.jsonl must now be rejected with ResumeRejected so the daemon
	// starts a fresh session instead of continuing an incomplete history.
	resumeSession, err := backend.Execute(context.Background(), "follow up", ExecOptions{
		ResumeSessionID: pinnedA,
		Timeout:         10 * time.Second,
	})
	if err != nil {
		t.Fatalf("Execute(resume): %v", err)
	}
	for range resumeSession.Messages {
	}
	resumeResult := <-resumeSession.Result
	if !resumeResult.ResumeRejected {
		t.Fatalf("expected ResumeRejected=true when B.jsonl exists alongside A.jsonl, got %+v", resumeResult)
	}
	if resumeResult.ResumeRejectedTransient {
		t.Fatalf("expected ResumeRejectedTransient=false, got %+v", resumeResult)
	}
	if resumeResult.Status != "failed" {
		t.Fatalf("expected failed resume result, got %+v", resumeResult)
	}

	// Lock must have been released after rejecting the resume.
	contender, locked, err := tryLockPiSessionFile(pinnedA)
	if err != nil {
		t.Fatalf("tryLockPiSessionFile(%q) after rejected resume: %v", pinnedA, err)
	}
	if !locked {
		t.Fatalf("transcript %q remained locked after rejected resume", pinnedA)
	}
	releasePiSessionFileLock(contender)

	// Removing B.jsonl leaves A.jsonl as the sole non-empty transcript, so
	// resuming A.jsonl succeeds again.
	if err := os.Remove(filepath.Join(filepath.Dir(pinnedA), "B.jsonl")); err != nil {
		t.Fatal(err)
	}
	okSession, err := backend.Execute(context.Background(), "follow up ok", ExecOptions{
		ResumeSessionID: pinnedA,
		Timeout:         10 * time.Second,
	})
	if err != nil {
		t.Fatalf("Execute(resume valid): %v", err)
	}
	for range okSession.Messages {
	}
	okResult := <-okSession.Result
	if okResult.ResumeRejected || okResult.Status != "completed" {
		t.Fatalf("expected valid resume to complete without rejection, got %+v", okResult)
	}
}
