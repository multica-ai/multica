//go:build unix

package agent

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestAntigravityACPForwardsManagedMCPOnNewAndLoad(t *testing.T) {
	for _, resumeID := range []string{"", "conversation-1"} {
		name := "new"
		if resumeID != "" {
			name = "load"
		}
		t.Run(name, func(t *testing.T) {
			cwd := t.TempDir()
			bin := filepath.Join(cwd, "agy")
			writeTestExecutable(t, bin, []byte(fakeAntigravityACP))
			backend, err := New("antigravity", Config{ExecutablePath: bin, Logger: quietAntigravityLogger()})
			if err != nil {
				t.Fatal(err)
			}
			session, err := backend.Execute(t.Context(), "Use test tools", ExecOptions{
				Cwd: cwd, Timeout: 5 * time.Second, ResumeSessionID: resumeID,
				CustomArgs: []string{"--effort=high", `--settings={"agentMode":"plan"}`},
				ExtraArgs:  []string{"--settings", "missing-daemon-settings.json"},
				SkillInvocation: &SkillInvocation{Prompt: "Use test tools", Skills: []ExplicitSkill{
					{Name: "fixture-skill", Directory: cwd, Body: "REQUIREMENT_FROM_SELECTED_SKILL"},
				}},
				McpConfig: json.RawMessage(`{"mcpServers":{
					"fixture-stdio":{"command":"fixture","args":["serve"],"env":{"FIXTURE":"yes"}},
					"fixture-http":{"type":"http","url":"http://localhost:1234/mcp","headers":{"X-Fixture":"yes"}},
					"fixture-sse":{"type":"sse","url":"http://localhost:1234/sse"},
					"disabled":{"command":"fixture","enabled":false}
				}}`),
			})
			if err != nil {
				t.Fatal(err)
			}
			for range session.Messages {
			}
			result := <-session.Result
			if result.Status != "completed" || result.SessionID != "conversation-1" || result.Output != "fixture response" {
				t.Fatalf("unexpected result: %+v", result)
			}
			wire, err := os.ReadFile(filepath.Join(cwd, "setup.json"))
			if err != nil {
				t.Fatal(err)
			}
			var got, want any
			if err := json.Unmarshal(wire, &got); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal([]byte(`[
				{"type":"http","name":"fixture-http","url":"http://localhost:1234/mcp","headers":[{"name":"X-Fixture","value":"yes"}]},
				{"name":"fixture-stdio","command":"fixture","args":["serve"],"env":[{"name":"FIXTURE","value":"yes"}]}
			]`), &want); err != nil {
				t.Fatal(err)
			}
			params := got.(map[string]any)["params"].(map[string]any)
			if !reflect.DeepEqual(params["mcpServers"], want) || params["cwd"] != cwd {
				t.Fatalf("setup = %s", wire)
			}
			if got.(map[string]any)["method"] != "session/"+name {
				t.Fatalf("setup = %s, want session/%s", wire, name)
			}
			if resumeID != "" && params["sessionId"] != resumeID {
				t.Fatalf("setup = %s, want sessionId %s", wire, resumeID)
			}
			if args, err := os.ReadFile(filepath.Join(cwd, "args")); err != nil || !strings.Contains(string(args), "--dangerously-skip-permissions") {
				t.Fatalf("ACP args = %q, err = %v", args, err)
			}
			if effort, err := os.ReadFile(filepath.Join(cwd, "effort.json")); err != nil || !strings.Contains(string(effort), `"value":"high"`) {
				t.Fatalf("ACP effort = %q, err = %v", effort, err)
			}
			if mode, err := os.ReadFile(filepath.Join(cwd, "mode.json")); err != nil || !strings.Contains(string(mode), `"value":"plan"`) {
				t.Fatalf("ACP mode = %q, err = %v", mode, err)
			}
			if frame, err := os.ReadFile(filepath.Join(cwd, "prompt.json")); err != nil || !strings.Contains(string(frame), "REQUIREMENT_FROM_SELECTED_SKILL") {
				t.Fatalf("ACP prompt dropped the selected skill: %q, err = %v", frame, err)
			}
		})
	}
}

func TestAntigravityACPCancelsPrompt(t *testing.T) {
	cwd := t.TempDir()
	bin := filepath.Join(cwd, "agy")
	writeTestExecutable(t, bin, []byte(fakeAntigravityACP))
	backend, err := New("antigravity", Config{
		ExecutablePath: bin, Logger: quietAntigravityLogger(), Env: map[string]string{"FIXTURE_CANCEL": "1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	session, err := backend.Execute(ctx, "cancel this turn", ExecOptions{
		Cwd: cwd, Timeout: 5 * time.Second, McpConfig: json.RawMessage(`{"mcpServers":{}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	for msg := range session.Messages {
		if msg.Type == MessageText {
			cancel()
		}
	}
	result := <-session.Result
	if result.Status != "aborted" || result.SessionID != "conversation-1" {
		t.Fatalf("unexpected cancellation result: %+v", result)
	}
	frame, err := os.ReadFile(filepath.Join(cwd, "cancel.json"))
	if err != nil || !strings.Contains(string(frame), `"sessionId":"conversation-1"`) {
		t.Fatalf("cancel frame = %q, err = %v", frame, err)
	}
}

func TestAntigravityACPReportsUnsupportedAgentSettings(t *testing.T) {
	cwd := t.TempDir()
	bin := filepath.Join(cwd, "agy")
	writeTestExecutable(t, bin, []byte(fakeAntigravityACP))
	backend, err := New("antigravity", Config{ExecutablePath: bin, Logger: quietAntigravityLogger()})
	if err != nil {
		t.Fatal(err)
	}
	session, err := backend.Execute(t.Context(), "This prompt must not run under different settings", ExecOptions{
		Cwd: cwd, Timeout: 5 * time.Second, McpConfig: json.RawMessage(`{"mcpServers":{}}`),
		CustomArgs: []string{"--settings", `{"orchestrator":{"planner":"Planner (High)","executor":"Executor (Low)"}}`},
	})
	if session != nil {
		for range session.Messages {
		}
		<-session.Result
	}
	if err == nil || !strings.Contains(err.Error(), "orchestrator") || strings.Contains(err.Error(), "Planner (High)") {
		t.Fatalf("expected a user-facing error naming the unsupported setting, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(cwd, "args")); !os.IsNotExist(err) {
		t.Fatalf("agy was launched despite unsupported settings: %v", err)
	}
}

func TestAntigravityACPSettingsRejectsFIFOWithoutWriter(t *testing.T) {
	cwd := t.TempDir()
	const name = "settings.json"
	path := filepath.Join(cwd, name)
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := antigravityACPSettingsMode(cwd, name)
		result <- err
	}()
	select {
	case err := <-result:
		if err == nil || !strings.Contains(err.Error(), "not a regular file") {
			t.Fatalf("FIFO returned error %v, want regular-file rejection", err)
		}
	case <-time.After(2 * time.Second):
		// Release a regressed reader so the failure leaves no blocked open.
		if writer, err := os.OpenFile(path, os.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
			_ = writer.Close()
		}
		t.Fatal("settings read blocked on a FIFO with no writer")
	}
}

const fakeAntigravityACP = `#!/bin/sh
[ "$1 $2" = "acp --stdio" ] || exit 42
printf '%s\n' "$@" > args
for arg do case "$arg" in --effort*|--mode*|--settings*) exit 43 ;; esac; done
thinking='{"id":"thought_level","category":"thought_level","type":"select","currentValue":"high","options":[{"value":"low"},{"value":"high"}]}'
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/^{"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*)
      printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1,"agentCapabilities":{"loadSession":true}}}\n' "$id" ;;
    *'"method":"session/new"'*)
      printf '%s\n' "$line" > setup.json
      printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"conversation-1","configOptions":[%s]}}\n' "$id" "$thinking" ;;
    *'"method":"session/load"'*)
      printf '%s\n' "$line" > setup.json
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"conversation-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"previous turn"}}}}'
      printf '{"jsonrpc":"2.0","id":%s,"result":{"configOptions":[%s]}}\n' "$id" "$thinking" ;;
    *'"method":"session/set_config_option"'*'"configId":"mode"'*)
      printf '%s\n' "$line" > mode.json
      printf '{"jsonrpc":"2.0","id":%s,"result":{"configOptions":[{"id":"mode","currentValue":"plan"}]}}\n' "$id" ;;
    *'"method":"session/set_config_option"'*)
      printf '%s\n' "$line" > effort.json
      printf '{"jsonrpc":"2.0","id":%s,"result":{"configOptions":[%s]}}\n' "$id" "$thinking" ;;
    *'"method":"session/prompt"'*)
      printf '%s\n' "$line" > prompt.json
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"conversation-1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"fixture response"}}}}'
      if [ "$FIXTURE_CANCEL" = 1 ]; then prompt_id=$id; continue; fi
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"end_turn"}}\n' "$id" ;;
    *'"method":"session/cancel"'*)
      printf '%s\n' "$line" > cancel.json
      printf '{"jsonrpc":"2.0","id":%s,"result":{"stopReason":"cancelled"}}\n' "$prompt_id" ;;
  esac
done
`
