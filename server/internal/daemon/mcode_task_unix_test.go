//go:build unix

package daemon

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/pkg/agent"
)

func TestMcodeTaskUsesExecutionSession(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "mcode")
	writeDaemonTestExecutable(t, bin, []byte(`#!/bin/sh
echo start >> "$0.log"
while IFS= read -r line; do
  echo "$line" >> "$0.log"
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      result='{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}' ;;
    *'"method":"session/new"'*|*'"method":"session/load"'*)
      result='{"sessionId":"s","configOptions":[{"id":"model","category":"model","currentValue":"minimax/example","options":[{"value":"minimax/example","name":"Example"},{"value":"custom_provider:gw/minimax/X#fast","name":"Gateway"},{"value":"minimax/MiniMax-M4","name":"M4"}]}]}' ;;
    *'"value":"minimax/no-effort"'*)
      result='{"configOptions":[{"id":"model","category":"model","currentValue":"minimax/no-effort"}]}' ;;
    *'"method":"session/set_model"'*|*'"method":"session/set_config_option"'*)
      result='{"configOptions":[{"id":"thinkingEffort","category":"thought_level","currentValue":"low","options":[{"value":"low","name":"Low"},{"value":"medium","name":"Medium"}]}]}' ;;
    *'"method":"session/prompt"'*)
      printf '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"done"}}}}\n'
      result='{"stopReason":"end_turn"}' ;;
    *) result='{}' ;;
  esac
  printf '{"jsonrpc":"2.0","id":%s,"result":%s}\n' "$id" "$result"
done
`))
	cmd := agent.Command{Path: bin}
	backend, err := agent.New("mcode", agent.Config{ExecutablePath: bin, Logger: quietTaskLog()})
	if err != nil {
		t.Fatal(err)
	}

	// Exercise the same choices before and after opening the picker. Its
	// gateway model must never capture the native minimax/X#fast selector.
	for _, stage := range []string{"cold", "warm"} {
		if stage == "warm" {
			catalog, err := agent.ListModels(t.Context(), "mcode", cmd)
			if err != nil || len(catalog.Models) != 3 {
				t.Fatalf("picker discovery = %+v, %v", catalog, err)
			}
		}
		for _, tc := range []struct {
			name, resume, model, wantModel, level string
			wantEffort                            bool
			wantReason                            string
		}{
			{"native", "", "minimax/X#fast", "minimax/X#fast", "low", true, ""},
			{"legacy", "s", "m:minimax:MiniMax-M4:v:thinking", "m:minimax:MiniMax-M4:v:thinking", "low", true, ""},
			{"model only", "s", "example", "minimax/example", "", false, ""},
			{"no effort", "", "minimax/no-effort", "minimax/no-effort", "high", false, "the session does not advertise thinking-level control"},
			{"unsupported", "", "example", "minimax/example", "high", false, "the selected model does not support this thinking level"},
			{"different read-back", "s", "example", "minimax/example", "medium", true, `the runtime confirmed "low" instead`},
		} {
			t.Run(stage+"/"+tc.name, func(t *testing.T) {
				if err := os.WriteFile(bin+".log", nil, 0o600); err != nil {
					t.Fatal(err)
				}
				in := taskModelSelection{Model: tc.model, ThinkingLevel: tc.level}
				sel := resolveTaskModelSelection(t.Context(), "mcode", cmd, in, quietTaskLog())
				if sel != in {
					t.Fatalf("daemon changed the session selection: %+v => %+v", in, sel)
				}
				session, err := backend.Execute(t.Context(), "test", agent.ExecOptions{
					Cwd: t.TempDir(), ResumeSessionID: tc.resume, Model: sel.Model, ThinkingLevel: sel.ThinkingLevel,
				})
				if err != nil {
					t.Fatal(err)
				}
				var notices []string
				for msg := range session.Messages {
					if msg.Type == agent.MessageNotice {
						notices = append(notices, msg.Content)
					}
				}
				if result := <-session.Result; result.Status != "completed" {
					t.Fatalf("result = %+v", result)
				}
				log, err := os.ReadFile(bin + ".log")
				if err != nil {
					t.Fatal(err)
				}
				method := "session/new"
				if tc.resume != "" {
					method = "session/load"
				}
				want := []string{"start", "initialize", method, "session/set_config_option model=" + tc.wantModel}
				if tc.wantEffort {
					want = append(want, "session/set_config_option thinkingEffort="+tc.level)
				}
				want = append(want, "session/prompt")
				if got := mcodeRequests(t, string(log)); !slices.Equal(got, want) {
					t.Fatalf("requests = %q, want %q", got, want)
				}
				if tc.wantReason != "" {
					want := `Thinking level "` + tc.level + `" was not applied: ` + tc.wantReason + `. The runtime will use its current or default thinking level.`
					if len(notices) != 1 || notices[0] != want {
						t.Fatalf("expected one fallback warning, got %v", notices)
					}
				} else if len(notices) != 0 {
					t.Fatalf("unexpected notices: %v", notices)
				}
			})
		}
	}
}

func mcodeRequests(t *testing.T, log string) []string {
	t.Helper()
	var calls []string
	for line := range strings.Lines(log) {
		if line == "start\n" {
			calls = append(calls, "start")
			continue
		}
		var req struct {
			Method string
			Params struct{ ConfigID, Value string }
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			t.Fatal(err)
		}
		call := req.Method
		if call == "session/set_config_option" {
			call += " " + req.Params.ConfigID + "=" + req.Params.Value
		}
		calls = append(calls, call)
	}
	return calls
}
