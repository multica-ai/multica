//go:build !windows

package agent

import (
	"context"
	"log/slog"
	"path/filepath"
	"testing"
	"time"
)

func TestHermesSubagentAfterPrompt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "hermes")
	// EOF before the idle snapshot loses the delayed notification. The
	// fixture races stdin against a timer just like an ACP process would.
	writeTestExecutable(t, path, []byte(`#!/bin/bash
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      case "$line" in *'"subagents":{}'*) answer=parent;; *) answer=missing-capability;; esac
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{}}}\n' "$id" ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"root"}}\n' "$id" ;;
    *'"method":"session/prompt"'*)
      echo '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"root","update":{"sessionUpdate":"subagent_update","sessionId":"a","title":"Scout","state":{"state":"running"}}}}'
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"root","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"%s"}}}}\n' "$answer"
      echo '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"a","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"child"}}}}'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
      case "$CHILD_CASE" in
        disconnect) exit 0 ;;
        cancel)
          sleep 0.15
          echo '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"a","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"cancel now"}}}}'
          read -r late
          exit 0 ;;
        cancelled|error)
          printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"root","update":{"sessionUpdate":"subagent_update","sessionId":"a","state":{"state":"idle","stopReason":"%s"}}}}\n' "$CHILD_CASE"
          exit 0 ;;
      esac
      (sleep 0.6; touch "$0.ready") &
      read -r -t 1 late
      [ -f "$0.ready" ] || exit 0
      echo '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"a","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"delayed"}}}}'
      echo '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"root","update":{"sessionUpdate":"subagent_update","sessionId":"a","state":{"state":"idle","stopReason":"end_turn"}}}}'
      exit 0 ;;
  esac
done
`))
	for _, tc := range []struct{ name, status string }{
		{"delayed", "completed"},
		{"cancelled", "completed"},
		{"error", "completed"},
		{"disconnect", "failed"},
		{"cancel", "aborted"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend, err := New("hermes", Config{ExecutablePath: path, Logger: slog.Default(), Env: map[string]string{"CHILD_CASE": tc.name}})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
			defer cancel()
			s, err := backend.Execute(ctx, "prompt", ExecOptions{})
			if err != nil {
				t.Fatal(err)
			}
			var delayed, disconnected bool
			var reason string
			for msg := range s.Messages {
				if msg.Subagent == nil {
					continue
				}
				if msg.Content == "cancel now" {
					cancel()
				}
				if msg.Content == "delayed" {
					delayed = true
				}
				if msg.Subagent.Event == "disconnected" {
					disconnected = true
					if msg.Subagent.State != "" {
						t.Error("confirmed activity after disconnect")
					}
				}
				reason = msg.Subagent.StopReason
			}
			result := <-s.Result
			if result.Output != "parent" || (tc.name == "delayed") != delayed || result.Status != tc.status || (tc.status != "completed") != disconnected {
				t.Fatalf("output=%q delayed=%v disconnected=%v status=%q err=%q", result.Output, delayed, disconnected, result.Status, result.Error)
			}
			if (tc.name == "cancelled" || tc.name == "error") && reason != tc.name {
				t.Fatalf("child reported %q, got %q", tc.name, reason)
			}
		})
	}
}
