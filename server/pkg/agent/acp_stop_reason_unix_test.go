//go:build unix

package agent

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// fakeACPStopReasonScript is a minimal ACP agent: it answers the handshake
// (with the agent version dim checks and the login grok authenticates with),
// streams one line of interim narration ($ACP_CHUNK when set), then ends
// session/prompt with the stopReason in $ACP_STOP_REASON. Any other request
// gets an empty result.
func fakeACPStopReasonScript() string {
	return `#!/bin/sh
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  [ -n "$id" ] || continue
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentInfo":{"name":"fake-acp","version":"99.0.0"},"authMethods":[{"id":"cached_token","name":"Cached login"}],"agentCapabilities":{"loadSession":true}}}\n' "$id"
      ;;
    *'"method":"session/new"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses_stop"}}\n' "$id"
      ;;
    *'"method":"session/prompt"'*)
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_stop","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"%s"}}}}\n' "${ACP_CHUNK:-Working through the repository...}"
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"%s"}}\n' "$id" "$ACP_STOP_REASON"
      ;;
    *'"method":"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{}}\n' "$id"
      ;;
  esac
done
`
}

// Every ACP backend must fail a turn its agent ended on a refusal, an output
// cap or a request budget, and must still complete an end_turn and abort a
// cancelled turn. A provider failure the backend already detected keeps its
// own, more specific error. This drives the real Execute path of each backend,
// so a backend that stops calling failACPRunOnStopReason fails here.
func TestACPBackendsFailAbnormalStopReason(t *testing.T) {
	t.Parallel()

	backends := []string{"kimi", "hermes", "kiro", "devin", "dim", "qoder", "traecli", "zeroclaw", "qwenpaw", "grok", "areal", "mcode", "reasonix", "opencode"}
	cases := []struct {
		name       string
		stopReason string
		chunk      string
		wantStatus string
		wantError  string // "%s" is the backend name; "" with "aborted" skips the check
	}{
		{name: "end_turn", stopReason: "end_turn", wantStatus: "completed"},
		{name: "cancelled", stopReason: "cancelled", wantStatus: "aborted"},
		{name: "refusal", stopReason: "refusal", wantStatus: "failed", wantError: "%s stopped: the provider refused the request"},
		{name: "max_tokens", stopReason: "max_tokens", wantStatus: "failed", wantError: "%s stopped: the model hit its output length limit"},
		{name: "max_turn_requests", stopReason: "max_turn_requests", wantStatus: "failed", wantError: "%s stopped: the turn reached its maximum number of model requests"},
		{name: "unknown", stopReason: "error", wantStatus: "failed", wantError: "%s ended the turn with stopReason=error"},
		{
			name:       "provider_error_wins",
			stopReason: "refusal",
			chunk:      "API call failed after 3 retries: HTTP 429",
			wantStatus: "failed",
			wantError:  "API call failed after 3 retries",
		},
	}
	for _, name := range backends {
		for _, tc := range cases {
			t.Run(name+"/"+tc.name, func(t *testing.T) {
				t.Parallel()
				fakePath := filepath.Join(t.TempDir(), name)
				writeTestExecutable(t, fakePath, []byte(fakeACPStopReasonScript()))
				backend, err := New(name, Config{
					ExecutablePath: fakePath,
					// Built-in OpenCode 1.15+ is the one driven over ACP.
					BuiltinRuntime: true,
					CLIVersion:     "1.15.0",
					Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
					Env: map[string]string{
						"MULTICA_TASK_CONFIG_ROOT": t.TempDir(),
						"MULTICA_CLI_PATH":         fakePath,
						"ACP_STOP_REASON":          tc.stopReason,
						"ACP_CHUNK":                tc.chunk,
						"HOME":                     t.TempDir(),
						"KIMI_CODE_HOME":           t.TempDir(),
						// Pin OpenCode to ACP even if the host selects the run transport.
						opencodeTransportEnv: "",
					},
				})
				if err != nil {
					t.Fatalf("new %s backend: %v", name, err)
				}
				ctx, cancel := context.WithTimeout(context.Background(), testFallbackTimeout)
				defer cancel()
				session, err := backend.Execute(ctx, "summarize status", ExecOptions{Timeout: testFallbackTimeout})
				if err != nil {
					t.Fatalf("execute: %v", err)
				}
				go func() {
					for range session.Messages {
					}
				}()
				result := <-session.Result
				wantError := strings.ReplaceAll(tc.wantError, "%s", name)
				switch {
				case result.Status != tc.wantStatus:
					t.Errorf("status=%q error=%q, want status=%q", result.Status, result.Error, tc.wantStatus)
				case tc.chunk != "":
					if !strings.Contains(result.Error, wantError) {
						t.Errorf("error=%q, want the provider error containing %q", result.Error, wantError)
					}
				case tc.wantStatus != "aborted" && result.Error != wantError:
					t.Errorf("error=%q, want %q", result.Error, wantError)
				}
			})
		}
	}
}

// Kimi answers stopReason=refusal both for a response the provider filtered and
// for a prompt a local hook blocked before the model was called. Only the first
// is a provider content filter (GH #13909).
func TestKimiBackendRefusalCause(t *testing.T) {
	t.Parallel()

	const bareRefusal = "kimi stopped: the provider refused the request"
	const filtered = `{"type":"turn.ended","agentId":"main","turnId":0,"reason":"failed","error":{"code":"provider.filtered","message":"Provider safety policy blocked the response.","name":"ProviderFilteredError","details":{"finishReason":"filtered"},"retryable":false},"time":0}`
	const blocked = `{"type":"turn.ended","agentId":"main","turnId":0,"reason":"blocked","error":{"code":"prompt.blocked","message":"No secrets, please.","name":"Error2","retryable":false},"promptIds":["p1"],"time":0}`

	for _, tc := range []struct {
		name       string
		records    []string
		resume     string
		wantError  string
		wantReason taskfailure.Reason
	}{
		{
			name: "provider filter", records: []string{filtered},
			wantError:  "kimi turn failed: [provider.filtered] Provider safety policy blocked the response.",
			wantReason: taskfailure.ReasonAgentProviderContentFilter,
		},
		{name: "local hook", records: []string{blocked}, wantError: bareRefusal, wantReason: taskfailure.ReasonAgentUnknown},
		{name: "hook after an earlier filtered turn", records: []string{filtered, blocked}, wantError: bareRefusal, wantReason: taskfailure.ReasonAgentUnknown},
		{name: "no record", wantError: bareRefusal, wantReason: taskfailure.ReasonAgentUnknown},
		{
			name: "filter from a previous run", records: []string{strings.Replace(filtered, `"time":0`, `"time":1000`, 1)},
			resume: "ses_stop", wantError: bareRefusal, wantReason: taskfailure.ReasonAgentUnknown,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			home := t.TempDir()
			writeKimiWireLog(t, home, "ses_stop", "main", tc.records...)
			fakePath := filepath.Join(t.TempDir(), "kimi")
			writeTestExecutable(t, fakePath, []byte(fakeACPStopReasonScript()))
			result := runKimiThinkingTest(t, fakePath,
				map[string]string{"KIMI_CODE_HOME": home, "ACP_STOP_REASON": "refusal"},
				ExecOptions{ResumeSessionID: tc.resume, Timeout: testFallbackTimeout})
			if result.Status != "failed" || result.Error != tc.wantError {
				t.Fatalf("status=%q error=%q, want failed with %q", result.Status, result.Error, tc.wantError)
			}
			if got := taskfailure.Classify(result.Error); got != tc.wantReason {
				t.Errorf("Classify(%q) = %q, want %q", result.Error, got, tc.wantReason)
			}
		})
	}
}
