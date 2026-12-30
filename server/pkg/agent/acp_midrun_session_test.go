//go:build unix

package agent

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The daemon pins a task's resume pointer when it receives a MessageStatus
// carrying a session ID. The fake agent never answers session/prompt, so the
// session ID has to be reported while the turn is still in flight.
func TestACPBackendsReportSessionIDBeforePromptCompletes(t *testing.T) {
	t.Parallel()
	providers := []string{"kimi", "qoder", "qwenpaw", "reasonix", "traecli", "mcode"}
	for _, provider := range providers {
		for _, tc := range []struct {
			name, resume, want, model string
			failSetup                 bool
		}{
			{name: "fresh", want: "ses_new"},
			{name: "resumed", resume: "ses_previous", want: "ses_previous"},
			{name: "setup failure", model: "bogus-model", failSetup: true},
		} {
			if tc.failSetup && (provider == "qwenpaw" || provider == "mcode") {
				continue
			}
			t.Run(provider+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				setup := `printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"`
				if tc.failSetup {
					setup = `printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"model not available"}}\n' "$id"`
				}
				script := strings.Replace(`#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true,"sessionCapabilities":{"resume":{}}}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses_new"}}\n' "$id"
      ;;
    *'"method":"session/load"'*|*'"method":"session/resume"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
      ;;
    *'"method":"session/set_model"'*|*'"method":"session/set_config_option"'*)
      SETUP
      ;;
    *'"method":"session/prompt"'*)
      printf '{"jsonrpc":"2.0","method":"session/notification","params":{"sessionId":"ses_new","update":{"sessionUpdate":"agent_message_chunk","type":"AgentMessageChunk","content":{"type":"text","text":"prompt in flight"}}}}\n'
      ;;
    *)
      if [ -n "$id" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
      fi
      ;;
  esac
done
`, "SETUP", setup, 1)
				dir := t.TempDir()
				fakePath := filepath.Join(dir, provider)
				writeTestExecutable(t, fakePath, []byte(script))
				backend, err := New(provider, Config{
					ExecutablePath: fakePath,
					Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
					Env:            map[string]string{"HOME": dir},
				})
				if err != nil {
					t.Fatalf("new %s backend: %v", provider, err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				session, err := backend.Execute(ctx, "long task", ExecOptions{
					Cwd:             dir,
					ResumeSessionID: tc.resume,
					Model:           tc.model,
					Timeout:         10 * time.Second,
				})
				if err != nil {
					t.Fatalf("execute: %v", err)
				}

				var reported []string
				timer := time.NewTimer(8 * time.Second)
				defer timer.Stop()
			loop:
				for {
					select {
					case msg, ok := <-session.Messages:
						if !ok {
							break loop
						}
						if msg.Type == MessageText && msg.Content == "prompt in flight" {
							break loop
						}
						if msg.Type == MessageStatus && msg.SessionID != "" {
							reported = append(reported, msg.SessionID)
						}
					case <-timer.C:
						t.Fatal("timed out waiting for an in-flight session id")
					}
				}
				cancel()
				for range session.Messages {
				}
				result := <-session.Result
				if tc.failSetup {
					if result.Status != "failed" {
						t.Errorf("status = %q, want failed (error=%q)", result.Status, result.Error)
					}
					if len(reported) != 0 {
						t.Errorf("reported session ids %v after setup failure, want none", reported)
					}
					return
				}
				if len(reported) != 1 || reported[0] != tc.want {
					t.Fatalf("reported session ids = %v, want [%s]; result status=%q error=%q", reported, tc.want, result.Status, result.Error)
				}
			})
		}
	}
}
