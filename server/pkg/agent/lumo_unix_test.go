//go:build unix

package agent

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeFakeLumoACP writes a `lumo` stand-in that records its argv and every
// JSON-RPC request, and answers the ACP calls the backend makes.
func writeFakeLumoACP(t *testing.T, loadSession bool) (bin, requests, args string) {
	t.Helper()
	dir := t.TempDir()
	bin = filepath.Join(dir, "lumo")
	requests = filepath.Join(dir, "requests.jsonl")
	args = filepath.Join(dir, "args.txt")
	script := fmt.Sprintf(`#!/bin/sh
printf '%%s\n' "$*" > %q
while IFS= read -r line; do
  printf '%%s\n' "$line" >> %q
  id=$(printf '%%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":%t,"mcpCapabilities":{"http":true,"sse":true}}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"sessionId":"lumo-session-new"}}\n' "$id"
      ;;
    *'"method":"session/load"'*)
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"lumo-session-old","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"replayed history"}}}}\n'
      printf '{"jsonrpc":"2.0","id":%%s,"result":{}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"lumo-session-new","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"Lumo completed the task"}}}}\n'
      printf '{"jsonrpc":"2.0","id":%%s,"result":{"stopReason":"end_turn"}}\n' "$id"
      ;;
    *)
      printf '{"jsonrpc":"2.0","id":%%s,"error":{"code":-32601,"message":"method not found"}}\n' "$id"
      ;;
  esac
done
`, args, requests, loadSession)
	writeTestExecutable(t, bin, []byte(script))
	return bin, requests, args
}

func runFakeLumo(t *testing.T, bin string, opts ExecOptions) (Result, string) {
	t.Helper()
	backend, err := New("lumo", Config{ExecutablePath: bin, Logger: slog.Default()})
	if err != nil {
		t.Fatalf("New(lumo): %v", err)
	}
	if opts.Cwd == "" {
		opts.Cwd = t.TempDir()
	}
	session, err := backend.Execute(context.Background(), "ship it", opts)
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}
	var text strings.Builder
	for msg := range session.Messages {
		if msg.Type == MessageText {
			text.WriteString(msg.Content)
		}
	}
	return <-session.Result, text.String()
}

func TestLumoNewSessionStreamsAndCompletes(t *testing.T) {
	t.Parallel()
	bin, requestsFile, argsFile := writeFakeLumoACP(t, true)
	result, text := runFakeLumo(t, bin, ExecOptions{Model: "lumo-max", CustomArgs: []string{"--mode", "auto-edit"}})
	if result.Status != "completed" {
		t.Fatalf("result = %+v", result)
	}
	if result.SessionID != "lumo-session-new" {
		t.Fatalf("SessionID = %q, want lumo-session-new", result.SessionID)
	}
	if !strings.Contains(text, "Lumo completed the task") {
		t.Fatalf("streamed text = %q", text)
	}
	argv, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatalf("read args: %v", err)
	}
	if got, want := strings.TrimSpace(string(argv)), "--model lumo-max --mode auto-edit acp"; got != want {
		t.Fatalf("argv = %q, want %q", got, want)
	}
	requests, err := os.ReadFile(requestsFile)
	if err != nil {
		t.Fatalf("read requests: %v", err)
	}
	if strings.Contains(string(requests), `"method":"session/load"`) {
		t.Fatalf("a fresh run must not load a session:\n%s", requests)
	}
}

func TestLumoResumeLoadsSessionWithoutStreamingReplay(t *testing.T) {
	t.Parallel()
	bin, requestsFile, _ := writeFakeLumoACP(t, true)
	result, text := runFakeLumo(t, bin, ExecOptions{ResumeSessionID: "lumo-session-old"})
	if result.Status != "completed" {
		t.Fatalf("result = %+v", result)
	}
	if result.SessionID != "lumo-session-old" {
		t.Fatalf("SessionID = %q, want lumo-session-old", result.SessionID)
	}
	if strings.Contains(text, "replayed history") {
		t.Fatalf("session/load replay leaked into the current turn: %q", text)
	}
	requests, err := os.ReadFile(requestsFile)
	if err != nil {
		t.Fatalf("read requests: %v", err)
	}
	raw := string(requests)
	if !strings.Contains(raw, `"method":"session/load"`) || !strings.Contains(raw, `"sessionId":"lumo-session-old"`) {
		t.Fatalf("resume did not load the prior session:\n%s", raw)
	}
	if strings.Contains(raw, `"method":"session/new"`) {
		t.Fatalf("resume must not start a new session:\n%s", raw)
	}
}

func TestLumoUnsupportedResumeRequestsFreshRetry(t *testing.T) {
	t.Parallel()
	bin, _, _ := writeFakeLumoACP(t, false)
	result, _ := runFakeLumo(t, bin, ExecOptions{ResumeSessionID: "lumo-session-old"})
	if result.Status != "failed" || !result.ResumeRejected {
		t.Fatalf("result = %+v, want failed ResumeRejected", result)
	}
}
