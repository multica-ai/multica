//go:build unix

package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

// TestRunTaskAntigravityMissingConversationRetriesFresh dispatches one task
// whose prior conversation agy no longer has. The first launch must pass
// --conversation and fail with agy's "conversation not found" error; the same
// task must then start a new conversation and finish on that id.
func TestRunTaskAntigravityMissingConversationRetriesFresh(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TASK_CONFIG_ROOT", "")
	const gone = "0f1e2d3c-4b5a-4968-8778-a6b5c4d3e2f1"
	dir := t.TempDir()
	attemptFile := filepath.Join(dir, "attempts")
	fakeBin := filepath.Join(dir, "agy")
	script := `#!/bin/sh
case " $* " in
  *" --input-format stream-json "*) cat > /dev/null ;;
  *) exit 0 ;;
esac
case "$*" in
  *--conversation*)
    printf '%s\n' "resume --conversation ` + gone + `" >> "$AGY_ATTEMPTS"
    echo 'error: conversation "` + gone + `" not found' >&2
    printf '%s\n' '{"event":"result","result":{"conversation_id":"` + gone + `","status":"ERROR","error":"conversation \"` + gone + `\" not found"}}'
    exit 1
    ;;
esac
printf '%s\n' "fresh" >> "$AGY_ATTEMPTS"
printf '%s\n' '{"event":"result","result":{"conversation_id":"fresh-session","status":"SUCCESS","response":"done"}}'
exit 0
`
	writeTestExecutable(t, fakeBin, []byte(script))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer srv.Close()
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	d := &Daemon{
		client: NewClient(srv.URL), logger: logger,
		workspaces: make(map[string]*workspaceState), activeEnvRoots: make(map[string]int),
		runtimeIndex: map[string]Runtime{"rt-agy": {ID: "rt-agy", Provider: "antigravity"}},
		cfg: Config{WorkspacesRoot: t.TempDir(), AgentTimeout: 30 * time.Second, ServerBaseURL: srv.URL,
			Agents: map[string]AgentEntry{"antigravity": {Path: fakeBin}}},
	}
	task := Task{
		ID: "task-agy", WorkspaceID: "ws-agy", RuntimeID: "rt-agy", IssueID: "issue-agy",
		AgentID: "agent-agy", AuthToken: "mat_agy_fixture", PriorSessionID: gone,
		Agent: &AgentData{ID: "agent-agy", Name: "Antigravity Agent", CustomEnv: map[string]string{"AGY_ATTEMPTS": attemptFile}},
	}
	prior, err := execenv.Prepare(execenv.PrepareParams{
		WorkspacesRoot: d.cfg.WorkspacesRoot, WorkspaceID: task.WorkspaceID,
		TaskID: "prior-agy", Provider: "antigravity",
		Task: execenv.TaskContextForEnv{AgentID: task.AgentID, IssueID: task.IssueID},
	}, logger)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = prior.Cleanup(true) })
	prior.ReleaseLock()
	task.PriorWorkDir = prior.WorkDir
	if _, ok := shouldReusePriorWorkdir(task, nil, d.cfg.WorkspacesRoot); !ok {
		t.Fatal("fixture did not prepare a reusable session workdir")
	}
	result, err := d.runTask(context.Background(), task, "antigravity", 0, logger)
	if err != nil {
		t.Fatalf("runTask: %v\n%s", err, logs.String())
	}
	attempts, err := os.ReadFile(attemptFile)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(attempts)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "--conversation "+gone) {
		t.Fatalf("attempts = %q, want resume then a fresh launch; logs:\n%s", lines, logs.String())
	}
	if strings.Contains(lines[1], "--conversation") {
		t.Fatalf("fresh launch still resumed the missing conversation: %q", lines[1])
	}
	if result.Status != "completed" || result.SessionID != "fresh-session" || result.RetiredSessionID != gone {
		t.Fatalf("result = %+v, want completed on fresh-session with %s retired; logs:\n%s", result, gone, logs.String())
	}
	if strings.Contains(result.Comment, "not found") {
		t.Fatalf("delivered text still reports the missing conversation: %q", result.Comment)
	}
}

// Chats in one local directory share a working directory and can run at the
// same time. Each must keep its own managed MCP directory path across turns:
// agy reloads the paths a conversation used before, so a shared one would load
// the other chat's servers and credentials (MUL-11997).
func TestRunTaskAntigravityMcpDirIsPerConversation(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_TASK_CONFIG_ROOT", "")
	dir := t.TempDir()
	fakeBin := filepath.Join(dir, "agy")
	writeTestExecutable(t, fakeBin, []byte(`#!/bin/sh
case " $* " in
  *" --input-format "*) ;;
  *) exit 0 ;;
esac
cat > /dev/null
prev=""
for arg in "$@"; do
  if [ "$prev" = "--add-dir" ]; then last="$arg"; fi
  prev="$arg"
done
printf '%s\n' "$last" >> "$AGY_MCP_DIRS"
printf '%s\n' '{"event":"result","result":{"conversation_id":"c","status":"SUCCESS","response":"done"}}'
`))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{}`)) }))
	defer srv.Close()
	logger := slog.New(slog.DiscardHandler)
	d := &Daemon{
		client: NewClient(srv.URL), logger: logger,
		workspaces: make(map[string]*workspaceState), activeEnvRoots: make(map[string]int),
		runtimeIndex:  map[string]Runtime{"rt-agy": {ID: "rt-agy", Provider: "antigravity"}},
		agentVersions: map[string]string{"antigravity": "1.6.3"},
		cfg: Config{DaemonID: "daemon-agy", WorkspacesRoot: t.TempDir(), AgentTimeout: 30 * time.Second, ServerBaseURL: srv.URL,
			Agents: map[string]AgentEntry{"antigravity": {Path: fakeBin}}},
	}
	shared := t.TempDir()
	ref, err := json.Marshal(localDirectoryRef{LocalPath: shared, DaemonID: d.cfg.DaemonID})
	if err != nil {
		t.Fatal(err)
	}
	record := filepath.Join(dir, "mcp-dirs")
	for _, run := range []struct{ task, chat string }{{"task-a1", "chat-a"}, {"task-b1", "chat-b"}, {"task-a2", "chat-a"}} {
		result, err := d.runTask(t.Context(), Task{
			ID: run.task, WorkspaceID: "ws-agy", RuntimeID: "rt-agy", ChatSessionID: run.chat,
			AgentID: "agent-agy", AuthToken: "mat_agy_fixture",
			ProjectResources: []ProjectResourceData{{ID: "dir", ResourceType: localDirectoryResourceType, ResourceRef: ref}},
			Agent: &AgentData{ID: "agent-agy", Name: "Antigravity Agent",
				CustomEnv: map[string]string{"AGY_MCP_DIRS": record},
				McpConfig: json.RawMessage(`{"mcpServers":{"probe":{"command":"probe"}}}`)},
		}, "antigravity", 0, logger)
		if err != nil || result.Status != "completed" {
			t.Fatalf("%s: result = %+v, err = %v", run.task, result, err)
		}
	}
	raw, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	dirs := strings.Fields(string(raw))
	if len(dirs) != 3 || !strings.HasPrefix(filepath.Base(dirs[0]), "multica-agy-mcp-") {
		t.Fatalf("MCP directories = %q", dirs)
	}
	if dirs[1] == dirs[0] {
		t.Fatalf("two chats in one directory share the MCP path %q", dirs[0])
	}
	if dirs[2] != dirs[0] {
		t.Fatalf("the chat's second turn got %q, want its first path %q", dirs[2], dirs[0])
	}
}
