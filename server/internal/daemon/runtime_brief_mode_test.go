package daemon

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestRunTaskMinimalBriefFollowsAgentRuntimeConfig drives claim -> environment
// -> brief -> prompt -> backend twice with one issue comment: an agent whose
// runtime_config selects the minimal brief gets the minimal brief file and the
// minimal message, and an agent without the setting gets the full ones.
func TestRunTaskMinimalBriefFollowsAgentRuntimeConfig(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell-script agent fixture is POSIX-only")
	}
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CLAUDE_CONFIG_DIR", t.TempDir())
	capture := t.TempDir()
	t.Setenv("BRIEF_CAPTURE", capture)
	fake := filepath.Join(t.TempDir(), "claude-fixture")
	writeTestExecutable(t, fake, []byte(`#!/bin/sh
case "$*" in *--version*) echo '2.1.292'; exit 0;; esac
IFS= read -r input
case "$input" in
  *'"type":"control_request"'*)
    printf '%s\n' '{"type":"control_response","response":{"subtype":"success","request_id":"multica-supplement-initialize","response":{"commands":[]}}}'
    IFS= read -r input;;
esac
printf '%s\n' "$input" > "$BRIEF_CAPTURE/input.json"
printf '%s\n' '{"type":"result","subtype":"success","session_id":"brief-session","result":"done"}'
cat >/dev/null
`))
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	run := func(taskID string, runtimeConfig json.RawMessage) (brief, prompt string) {
		t.Helper()
		d := &Daemon{
			client: NewClient(srv.URL), logger: logger,
			workspaces: make(map[string]*workspaceState), activeEnvRoots: make(map[string]int),
			runtimeIndex: map[string]Runtime{"test-rt": {ID: "test-rt", Provider: "claude"}},
			cfg: Config{
				WorkspacesRoot: t.TempDir(), AgentTimeout: 5 * time.Second, ServerBaseURL: srv.URL,
				Agents: map[string]AgentEntry{"claude": {Path: fake}},
			},
		}
		result, err := d.runTask(t.Context(), Task{
			ID: taskID, WorkspaceID: "test-ws", RuntimeID: "test-rt",
			AgentID: "test-agent", AuthToken: "mat_test_brief",
			IssueID: "issue-1", IssueIdentifier: "MUL-1",
			TriggerCommentID: "comment-1", TriggerAuthorType: "member", TriggerCommentContent: "Fix the login page.",
			Agent: &AgentData{ID: "test-agent", Name: "Builder", Instructions: "Always write tests first.", RuntimeConfig: runtimeConfig},
		}, "claude", 0, logger)
		if err != nil || result.Status != "completed" {
			t.Fatalf("run %s = %+v, err = %v", taskID, result, err)
		}
		file, err := os.ReadFile(filepath.Join(result.WorkDir, "CLAUDE.md"))
		if err != nil {
			t.Fatal(err)
		}
		wire, err := os.ReadFile(filepath.Join(capture, "input.json"))
		if err != nil {
			t.Fatal(err)
		}
		var input struct {
			Message struct{ Content []struct{ Text string } }
		}
		if err := json.Unmarshal(wire, &input); err != nil {
			t.Fatal(err)
		}
		if len(input.Message.Content) != 1 {
			t.Fatalf("run %s sent %d content blocks, want 1: %s", taskID, len(input.Message.Content), wire)
		}
		return string(file), input.Message.Content[0].Text
	}

	brief, prompt := run("minimal-task", json.RawMessage(`{"runtime_brief":"minimal"}`))
	wantPrompt := "A user commented on Multica issue MUL-1:\n\n<user-comment>\nFix the login page.\n</user-comment>\n\nRead the issue with `multica issue get issue-1 --compact --output json`.\n"
	if prompt != wantPrompt {
		t.Errorf("minimal run prompt:\n got: %q\nwant: %q", prompt, wantPrompt)
	}
	for _, want := range []string{"When you need to interact with Multica, use the `multica` CLI", "Always write tests first."} {
		if !strings.Contains(brief, want) {
			t.Errorf("minimal run brief lacks %q:\n%s", want, brief)
		}
	}
	for _, gone := range []string{"### Workflow", "## Available Commands", "## Output"} {
		if strings.Contains(brief, gone) {
			t.Errorf("minimal run brief still carries %q", gone)
		}
	}

	brief, prompt = run("full-task", nil)
	if !strings.Contains(prompt, "Your assigned issue ID is: issue-1") || !strings.Contains(prompt, "multica issue comment add issue-1") {
		t.Errorf("run without the setting lost the standard prompt:\n%s", prompt)
	}
	for _, want := range []string{"### Workflow", "## Available Commands", "## Output", "Always write tests first."} {
		if !strings.Contains(brief, want) {
			t.Errorf("run without the setting lacks %q in its brief", want)
		}
	}
}
