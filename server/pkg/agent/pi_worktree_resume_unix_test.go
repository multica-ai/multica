//go:build unix

package agent

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPiExecuteRelocatesManagedWorktreeSession(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	store, err := PiSessionDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, oldExists := range []bool{false, true} {
		t.Run(fmt.Sprintf("old-directory-exists=%v", oldExists), func(t *testing.T) {
			oldCwd := filepath.Join(t.TempDir(), "old-worktree")
			if oldExists {
				if err := os.Mkdir(oldCwd, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			newCwd := t.TempDir()
			header, _ := json.Marshal(map[string]any{"type": "session", "version": 3, "id": "same-conversation", "cwd": oldCwd, "extension": map[string]string{"keep": "yes"}})
			history := []byte("{\"type\":\"message\",\"id\":\"prior-turn\",\"message\":{\"role\":\"user\",\"content\":\"remember this\"}}\r\n")
			sessionPath := filepath.Join(store, fmt.Sprintf("session-%v.jsonl", oldExists))
			if err := os.WriteFile(sessionPath, append(append(header, '\n'), history...), 0o600); err != nil {
				t.Fatal(err)
			}
			seen := filepath.Join(t.TempDir(), "seen.jsonl")
			fake := filepath.Join(t.TempDir(), "pi")
			writeTestExecutable(t, fake, []byte(fmt.Sprintf("#!/bin/sh\ncat >/dev/null\ncp %q %q\nprintf '%%s\\n' '{\"type\":\"agent_start\"}' '{\"type\":\"turn_end\",\"message\":{\"role\":\"assistant\",\"model\":\"test\"}}'\n", sessionPath, seen)))
			backend, err := New("pi", Config{ExecutablePath: fake, BuiltinRuntime: true, Logger: slog.Default()})
			if err != nil {
				t.Fatal(err)
			}
			session, err := backend.Execute(t.Context(), "follow-up", ExecOptions{Cwd: newCwd, ResumeSessionID: sessionPath, RelocatePiSessionCwd: true, Timeout: 10 * time.Second})
			if err != nil {
				t.Fatal(err)
			}
			for range session.Messages {
			}
			result := <-session.Result
			if result.Status != "completed" || result.SessionID != sessionPath {
				t.Fatalf("result = %+v", result)
			}
			data, err := os.ReadFile(seen)
			if err != nil {
				t.Fatal(err)
			}
			line, tail, found := bytes.Cut(data, []byte{'\n'})
			if !found || !bytes.Equal(tail, history) {
				t.Fatalf("history changed: %q", data)
			}
			var got map[string]any
			if err := json.Unmarshal(line, &got); err != nil {
				t.Fatal(err)
			}
			if got["cwd"] != newCwd || got["id"] != "same-conversation" || got["version"] != float64(3) || !strings.Contains(string(line), `"keep":"yes"`) {
				t.Fatalf("provider received header %s; want cwd %q and preserved identity", line, newCwd)
			}
			claim, locked, err := tryLockPiSessionFile(sessionPath)
			if err != nil || !locked {
				t.Fatalf("session still locked after result: %v, %v", locked, err)
			}
			releasePiSessionFileLock(claim)
		})
	}
}

func TestPiExecuteRejectsResumeWhenWorktreeRelocationFails(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	store, err := PiSessionDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	sessionPath := filepath.Join(store, "malformed.jsonl")
	if err := os.WriteFile(sessionPath, []byte("not JSON\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	fake := filepath.Join(t.TempDir(), "pi")
	writeTestExecutable(t, fake, []byte("#!/bin/sh\nexit 99\n"))
	backend, err := New("pi", Config{ExecutablePath: fake, BuiltinRuntime: true, Logger: slog.Default()})
	if err != nil {
		t.Fatal(err)
	}
	session, err := backend.Execute(t.Context(), "follow-up", ExecOptions{
		Cwd:                  t.TempDir(),
		ResumeSessionID:      sessionPath,
		RelocatePiSessionCwd: true,
		Timeout:              10 * time.Second,
	})
	if err != nil {
		t.Fatalf("Execute returned an error instead of a resume rejection: %v", err)
	}
	for range session.Messages {
	}
	result := <-session.Result
	if result.Status != "failed" || !result.ResumeRejected || result.ResumeRejectedTransient || result.SessionID != "" {
		t.Fatalf("result = %+v, want permanent resume rejection without a session ID", result)
	}
	if !strings.Contains(result.Error, "session working directory") {
		t.Fatalf("error = %q, want a working directory diagnostic", result.Error)
	}

	claim, locked, err := tryLockPiSessionFile(sessionPath)
	if err != nil || !locked {
		t.Fatalf("session still locked after rejection: %v, %v", locked, err)
	}
	releasePiSessionFileLock(claim)
}

func TestPiSessionLockRejectsReplacedInode(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	store, err := PiSessionDir()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(store, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store, "session.jsonl")
	if err := os.WriteFile(path, []byte(`{"type":"session","cwd":"old"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// This caller opens before the writer acquires its lock, then is delayed
	// until the writer has replaced the transcript and finished its run.
	stale, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer stale.Close()
	original, locked, err := tryLockPiSessionFile(path)
	if err != nil || !locked {
		t.Fatalf("original lock: %v, %v", locked, err)
	}
	defer releasePiSessionFileLock(original)
	replacement, err := relocatePiSessionCwd(path, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer releasePiSessionFileLock(replacement)
	releasePiSessionFileLock(replacement)
	releasePiSessionFileLock(original)
	claim, locked, err := tryLockPiSessionFileHandle(stale, path)
	defer releasePiSessionFileLock(claim)
	if err != nil || locked {
		t.Fatalf("stale inode accepted as transcript lock: %v, %v", locked, err)
	}
}
