//go:build unix

package daemon

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestRunTaskHermesProfileLoginHint replays the frames `hermes acp` v1.0.7
// sends when the selected profile has no login: the remedy arrives as reply
// text, and the JSON-RPC error only says that the turn failed.
func TestRunTaskHermesProfileLoginHint(t *testing.T) {
	const wantCommand = "`hermes -p code-reviewer auth add openai-codex --type oauth`"
	for _, tc := range []struct {
		name       string
		customArgs []string
		wantHint   bool
	}{
		{name: "named profile", customArgs: []string{"-p", "code-reviewer"}, wantHint: true},
		// The command Hermes printed is already right for the default profile.
		{name: "default profile"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			redirectTestHome(t, home)
			t.Setenv("MULTICA_TASK_CONFIG_ROOT", "")
			t.Setenv("HERMES_HOME", "")
			hermesRoot := filepath.Join(home, ".hermes")
			if err := os.MkdirAll(filepath.Join(hermesRoot, "profiles", "code-reviewer"), 0o700); err != nil {
				t.Fatal(err)
			}
			fakeBin := filepath.Join(t.TempDir(), "hermes")
			writeTestExecutable(t, fakeBin, []byte(`#!/bin/sh
case "$*" in *acp*) ;; *) exit 0 ;; esac
while IFS= read -r line; do
  id=$(printf '%s' "$line" | sed -n 's/.*"id":\([0-9]*\).*/\1/p')
  case "$line" in
    *'"method":"initialize"'*) printf '{"jsonrpc":"2.0","id":%s,"result":{"protocolVersion":1}}\n' "$id" ;;
    *'"method":"session/new"'*) printf '{"jsonrpc":"2.0","id":%s,"result":{"sessionId":"ses_1"}}\n' "$id" ;;
    *'"method":"session/prompt"'*)
      printf '%s\n' '{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"ses_1","update":{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"⚠️ No Codex credentials stored. Run `+"`hermes auth add openai-codex --type oauth`"+` to authenticate.\n\nYour request was not processed."}}}}'
      printf '{"jsonrpc":"2.0","id":%s,"error":{"code":-32603,"message":"Internal error","data":{"details":"admitted_turn_failed"}}}\n' "$id" ;;
  esac
done
`))
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
			defer srv.Close()
			d := &Daemon{
				client: NewClient(srv.URL), logger: discardLogger(),
				workspaces: make(map[string]*workspaceState), activeEnvRoots: make(map[string]int), activeStores: make(map[string]int),
				runtimeIndex: map[string]Runtime{"rt-hermes": {ID: "rt-hermes", Provider: "hermes"}},
				cfg: Config{WorkspacesRoot: t.TempDir(), AgentTimeout: 30 * time.Second, ServerBaseURL: srv.URL,
					Agents: map[string]AgentEntry{"hermes": {Path: fakeBin}}},
			}
			result, err := d.runTask(t.Context(), Task{
				ID: "task-hermes", WorkspaceID: "ws-hermes", RuntimeID: "rt-hermes", IssueID: "issue-hermes",
				AgentID: "agent-hermes", AuthToken: "mat_hermes_fixture",
				Agent: &AgentData{ID: "agent-hermes", Name: "hermes-agent", CustomArgs: tc.customArgs,
					// Bound skills are what make the daemon build the isolated home.
					Skills: []SkillData{{ID: "skill-1", Name: "demo", Content: "demo"}}},
			}, "hermes", 0, d.logger)
			if err != nil {
				t.Fatalf("runTask: %v", err)
			}
			if result.Status != "blocked" || !strings.Contains(result.Comment, "admitted_turn_failed") {
				t.Fatalf("the runtime's own failure must be preserved: %+v", result)
			}
			if got := strings.Contains(result.Comment, wantCommand); got != tc.wantHint {
				t.Errorf("profile login command present = %v, want %v; got: %s", got, tc.wantHint, result.Comment)
			}
		})
	}
}
