//go:build unix

package agent

import (
	"context"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOmpSteeringNegotiation(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "omp")
	writeTestExecutable(t, path, []byte(`#!/bin/sh
set -eu
args="$*"
while [ "$#" -gt 0 ]; do
  case "$1" in
    --session) file=$2; test -s "$file"; shift ;;
    --session-dir) file="$2/native.jsonl"; echo '{"type":"session"}' > "$file"; shift ;;
  esac
  shift
done
case "$args" in
  *"-p --mode json"*) test "$(cat)" = original; exit ;;
  *"--mode rpc"*"--no-ui"*) ;;
  *) exit 2 ;;
esac
IFS= read -r setup
case "$setup" in *'"mode":"wait"'*'"type":"set_interrupt_mode"'*) ;; *) exit 3;; esac
echo '{"type":"ready"}'
echo '{"type":"response","id":"wait-mode","command":"set_interrupt_mode","success":true}'
IFS= read -r prompt
case "$prompt" in *'"message":"original"'*'"type":"prompt"'*) ;; *) exit 4;; esac
echo '{"type":"response","id":"initial-prompt","command":"prompt","success":true}'
echo '{"type":"agent_start"}'
IFS= read -r steer
case "$steer" in *'"message":"correction"'*'"type":"steer"'*) ;; *) exit 5;; esac
echo '{"type":"response","command":"steer","id":"steer-1","success":true}'
echo '{"type":"message_start","message":{"role":"user","steering":true,"content":[{"type":"text","text":"correction"}]}}'
echo '{"type":"agent_end","yielded":true}'
echo '{"type":"prompt_result","id":"initial-prompt","status":"completed","sessionSettled":false}'
echo '{"type":"session_settled"}'
test -z "$(cat)"
`))
	for _, tc := range []struct {
		name, version            string
		builtin, negotiated, rpc bool
	}{
		{"old server", "19.8.14", true, false, false},
		{"old binary", "19.8.13", true, true, false},
		{"unknown", "", true, true, false},
		{"custom", "19.8.14", false, true, false},
		{"negotiated", "19.8.14", true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend, err := ResolveBackend("omp", Config{ExecutablePath: path, Logger: slog.Default(), BuiltinRuntime: tc.builtin, CLIVersion: tc.version})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			opts := ExecOptions{Cwd: t.TempDir(), EnableTaskSupplement: tc.negotiated}
			for range 2 {
				session, err := backend.Execute(ctx, "original", opts)
				if err != nil {
					t.Fatal(err)
				}
				if (session.Supplement != nil) != tc.rpc || (session.SupplementReady != nil) != tc.rpc {
					t.Fatal("wrong supplement hooks")
				}
				if tc.rpc {
					// A fresh transcript can be reported during the RPC handshake,
					// before agent_start makes the turn ready for steering.
					for msg := range session.Messages {
						if msg.Type != MessageStatus || filepath.Base(msg.SessionID) != "native.jsonl" {
							t.Fatalf("unexpected startup message: %+v", msg)
						}
						if session.SupplementReady() {
							break
						}
					}
					if !session.SupplementReady() {
						t.Fatal("not ready at agent_start")
					}
					if err := session.Supplement(ctx, "correction"); err != nil {
						t.Fatal(err)
					}
				}
				result := <-session.Result
				if result.Status != "completed" || filepath.Base(result.SessionID) != "native.jsonl" || (opts.ResumeSessionID != "" && result.SessionID != opts.ResumeSessionID) {
					t.Fatalf("session: %+v", result)
				}
				if tc.rpc && (session.SupplementReady() || !errors.Is(session.Supplement(ctx, "late"), ErrSupplementTurnEnded)) {
					t.Fatal("accepted a late steer")
				}
				opts.ResumeSessionID = result.SessionID
			}
		})
	}
}

func TestOmpRPCStartupRejected(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	path := filepath.Join(t.TempDir(), "omp")
	writeTestExecutable(t, path, []byte(`#!/bin/sh
IFS= read -r setup
echo '{"type":"response","command":"set_interrupt_mode","id":"wait-mode","success":false,"error":"unsupported"}'
test -z "$(cat)"
`))
	b, err := ResolveBackend("omp", Config{ExecutablePath: path, BuiltinRuntime: true, CLIVersion: "19.8.14"})
	if err != nil {
		t.Fatal(err)
	}
	session, err := b.Execute(t.Context(), "original", ExecOptions{EnableTaskSupplement: true, Timeout: 5 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	if result := <-session.Result; result.Status != "failed" || !strings.Contains(result.Error, "unsupported") || session.SupplementReady() {
		t.Fatalf("result %+v", result)
	}
}
