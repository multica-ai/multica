package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The hash is the currentHash that traecli 0.221.0 and 0.226.0 report in
// hooks/list for this exact definition. On a mismatch traecli skips the hook
// without a word.
func TestTraecliSubagentArgsTrustOnlyTheForegroundHook(t *testing.T) {
	t.Parallel()
	args, err := traecliSubagentArgs([]string{"/opt/R&D tools/multica", TraecliHookHelperArg})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"--disallowed-tool", "SendMessage",
		"--disallowed-tool", "multi_agent_v1__spawn_agent",
		"-c", `hooks.PreToolUse=[{matcher="Agent",hooks=[{type="command",command="'/opt/R&D tools/multica' '__multica_traecli_hook'",timeout=60,async=false}]}]`,
		"-c", `hooks.state={"/<session-flags>/config.toml:pre_tool_use:0:0"={trusted_hash="sha256:0e51276f5c14d1a7053cded784d6e8e695d020a849abcf0645a8821cc90b1c07"}}`,
	}
	if !slices.Equal(args, want) {
		t.Fatalf("args = %q\nwant   %q", args, want)
	}
}

// Every launch keeps subagents inside the turn: with the hook when the daemon
// can run one, without the Agent tool otherwise.
func TestTraecliLaunchKeepsSubagentsInTheTurn(t *testing.T) {
	t.Parallel()
	for name, hookCommand := range map[string][]string{
		"hook":    {"/usr/local/bin/multica", TraecliHookHelperArg},
		"no hook": nil,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			argsFile := filepath.Join(dir, "args.txt")
			fakePath := filepath.Join(dir, "traecli")
			writeTestExecutable(t, fakePath, []byte(fakeTraecliACPScript()))
			backend, err := New("traecli", Config{
				ExecutablePath: fakePath, Logger: slog.Default(),
				Env: map[string]string{"TRAECLI_ARGS_FILE": argsFile},
			})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			session, err := backend.Execute(ctx, "say pong", ExecOptions{Timeout: 5 * time.Second, TraecliHookCommand: hookCommand})
			if err != nil {
				t.Fatal(err)
			}
			go func() {
				for range session.Messages {
				}
			}()
			if result := <-session.Result; result.Status != "completed" {
				t.Fatalf("status=%q error=%q", result.Status, result.Error)
			}
			raw, err := os.ReadFile(argsFile)
			if err != nil {
				t.Fatal(err)
			}
			args := strings.Split(strings.TrimSpace(string(raw)), "\n")
			disallowed := func(tool string) bool {
				for i := 1; i < len(args); i++ {
					if args[i-1] == "--disallowed-tool" && args[i] == tool {
						return true
					}
				}
				return false
			}
			for _, tool := range []string{"SendMessage", "multi_agent_v1__spawn_agent"} {
				if !disallowed(tool) {
					t.Errorf("%s always outlives the turn and must be disabled, args=%q", tool, args)
				}
			}
			hooked := slices.ContainsFunc(args, func(arg string) bool { return strings.HasPrefix(arg, "hooks.PreToolUse=") })
			if wantHook := hookCommand != nil; hooked != wantHook || disallowed("Agent") == wantHook {
				t.Errorf("hook=%v, Agent disabled=%v, args=%q", hooked, disallowed("Agent"), args)
			}
		})
	}
}

func TestRunTraecliHookMovesSubagentsToTheForeground(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct{ input, want string }{
		"background": {
			input: `{"tool_name":"spawn_agent","tool_input":{"description":"d","prompt":"a <b> & \"c\"","run_in_background":true}}`,
			want:  `{"description":"d","prompt":"a <b> & \"c\"","run_in_background":false}`,
		},
		"foreground by default": {input: `{"tool_name":"spawn_agent","tool_input":{"description":"d","prompt":"p"}}`},
		"not JSON":              {input: `nope`},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			RunTraecliHook(strings.NewReader(tc.input), &out)
			if tc.want == "" {
				if out.Len() != 0 {
					t.Fatalf("hook answered %q, want no output", out.String())
				}
				return
			}
			var reply struct {
				HookSpecificOutput struct {
					HookEventName      string
					PermissionDecision string
					UpdatedInput       map[string]any
				}
			}
			if err := json.Unmarshal(out.Bytes(), &reply); err != nil {
				t.Fatalf("hook answered %q: %v", out.String(), err)
			}
			got, _ := json.Marshal(reply.HookSpecificOutput.UpdatedInput)
			var want map[string]any
			_ = json.Unmarshal([]byte(tc.want), &want)
			wantJSON, _ := json.Marshal(want)
			if reply.HookSpecificOutput.HookEventName != "PreToolUse" || reply.HookSpecificOutput.PermissionDecision != "allow" || !bytes.Equal(got, wantJSON) {
				t.Fatalf("hook answered %s, want updatedInput %s", out.String(), wantJSON)
			}
		})
	}
}
