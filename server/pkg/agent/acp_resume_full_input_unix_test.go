//go:build unix

package agent

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// An ACP agent can silently serve a different session for session/load or
// session/resume. That session has none of the previous conversation, so its
// first prompt must carry the complete input, as it does for Hermes.
func TestACPBackendsRestoreFullInputWhenResumeStartsNewSession(t *testing.T) {
	t.Parallel()
	providers := []string{"devin", "dim", "grok", "kimi", "kiro", "mcode", "opencode", "qoder", "qwenpaw", "reasonix", "traecli", "zeroclaw"}
	const (
		short  = "short resumed input"
		full   = "full original request with earlier correction"
		notice = "CONTINUITY NOTICE: "
	)
	for _, provider := range providers {
		for _, tc := range []struct {
			name, resume, loadResult, wantSession, wantPrompt string
			wantFallback                                      int32
		}{
			{name: "changed", resume: "ses_previous", loadResult: `{"sessionId":"ses_replacement"}`, wantSession: "ses_replacement", wantPrompt: notice + full, wantFallback: 1},
			{name: "same", resume: "ses_previous", loadResult: `{"sessionId":"ses_previous"}`, wantSession: "ses_previous", wantPrompt: short},
			{name: "omitted", resume: "ses_previous", loadResult: `{}`, wantSession: "ses_previous", wantPrompt: short},
			{name: "fresh", loadResult: `{}`, wantSession: "ses_new", wantPrompt: short},
		} {
			t.Run(provider+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				script := strings.Replace(`#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "1.0.0"
  exit 0
fi
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentInfo":{"name":"fake","version":"1.0.0"},"authMethods":[{"id":"cached_token","name":"Cached token"}],"agentCapabilities":{"loadSession":true,"sessionCapabilities":{"resume":{}}}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses_new"}}\n' "$id"
      ;;
    *'"method":"session/load"'*|*'"method":"session/resume"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":LOAD}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      printf '%s' "$line" > "$ACP_TEST_CAPTURE"
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id"
      ;;
    *)
      if [ -n "$id" ]; then
        printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
      fi
      ;;
  esac
done
`, "LOAD", tc.loadResult, 1)
				dir := t.TempDir()
				fakePath := filepath.Join(dir, provider)
				capture := filepath.Join(dir, "prompt.json")
				writeTestExecutable(t, fakePath, []byte(script))
				backend, err := New(provider, Config{
					ExecutablePath: fakePath,
					Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
					Env:            map[string]string{"HOME": dir, "ACP_TEST_CAPTURE": capture},
				})
				if err != nil {
					t.Fatalf("new %s backend: %v", provider, err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
				defer cancel()
				var fallbacks atomic.Int32
				opts := ExecOptions{
					Cwd:                    dir,
					ResumeSessionID:        tc.resume,
					ResumeExpected:         tc.resume != "",
					ResumeContinuityNotice: notice,
					FreshFallbackPrompt: func() (string, *SkillInvocation) {
						fallbacks.Add(1)
						return full, nil
					},
					Timeout: 10 * time.Second,
				}
				var session *Session
				if provider == "opencode" {
					b, ok := backend.(*opencodeBackend)
					if !ok {
						t.Fatalf("opencode backend has type %T", backend)
					}
					session, err = b.executeACP(ctx, fakePath, short, opts)
				} else {
					session, err = backend.Execute(ctx, short, opts)
				}
				if err != nil {
					t.Fatalf("execute: %v", err)
				}
				for range session.Messages {
				}
				result := <-session.Result
				captured, err := os.ReadFile(capture)
				if err != nil {
					t.Fatalf("read captured prompt: %v; result status=%q error=%q", err, result.Status, result.Error)
				}
				var frame struct {
					Params struct {
						SessionID string `json:"sessionId"`
						Prompt    []struct {
							Text string `json:"text"`
						} `json:"prompt"`
					} `json:"params"`
				}
				if err := json.Unmarshal(captured, &frame); err != nil {
					t.Fatalf("parse captured prompt %q: %v", captured, err)
				}
				if result.Status != "completed" {
					t.Errorf("status = %q, error = %q", result.Status, result.Error)
				}
				if frame.Params.SessionID != tc.wantSession {
					t.Errorf("prompt session = %q, want %q", frame.Params.SessionID, tc.wantSession)
				}
				var texts []string
				for _, block := range frame.Params.Prompt {
					texts = append(texts, block.Text)
				}
				if got := strings.Join(texts, ""); got != tc.wantPrompt {
					t.Errorf("prompt = %q, want %q", got, tc.wantPrompt)
				}
				if got := fallbacks.Load(); got != tc.wantFallback {
					t.Errorf("fallback renders = %d, want %d", got, tc.wantFallback)
				}
			})
		}
	}
}
