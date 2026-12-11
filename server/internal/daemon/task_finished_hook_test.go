package daemon

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// taskFinishedHookKeys is every variable the hook is promised. Kept here, not
// derived from the implementation, so dropping one fails a test.
var taskFinishedHookKeys = []string{
	"MULTICA_HOOK_EVENT",
	"MULTICA_TASK_ID",
	"MULTICA_TASK_STATUS",
	"MULTICA_TASK_DURATION_MS",
	"MULTICA_WORKSPACE_ID",
	"MULTICA_WORKSPACE_SLUG",
	"MULTICA_ISSUE_ID",
	"MULTICA_ISSUE_IDENTIFIER",
	"MULTICA_CHAT_SESSION_ID",
	"MULTICA_AGENT_ID",
	"MULTICA_AGENT_NAME",
	"MULTICA_AGENT_PROVIDER",
	"MULTICA_RUNTIME_ID",
}

func hookEnvMap(t *testing.T, env []string) map[string]string {
	t.Helper()
	out := make(map[string]string, len(env))
	for _, kv := range env {
		key, value, ok := strings.Cut(kv, "=")
		if !ok {
			t.Fatalf("hook env entry %q has no '='", kv)
		}
		if _, dup := out[key]; dup {
			t.Fatalf("hook env sets %s twice", key)
		}
		out[key] = value
	}
	return out
}

func TestTaskFinishedHookEnv_DescribesIssueTask(t *testing.T) {
	t.Parallel()

	task := Task{
		ID:              "task-1",
		AgentID:         "agent-1",
		RuntimeID:       "runtime-1",
		IssueID:         "issue-1",
		IssueIdentifier: "MUL-7",
		WorkspaceID:     "ws-1",
		WorkspaceSlug:   "acme",
		Agent:           &AgentData{ID: "agent-1", Name: "Reviewer"},
	}
	got := hookEnvMap(t, taskFinishedHookEnv(task, "claude", "completed", 1500*time.Millisecond))

	want := map[string]string{
		"MULTICA_HOOK_EVENT":       "task_finished",
		"MULTICA_TASK_ID":          "task-1",
		"MULTICA_TASK_STATUS":      "completed",
		"MULTICA_TASK_DURATION_MS": "1500",
		"MULTICA_WORKSPACE_ID":     "ws-1",
		"MULTICA_WORKSPACE_SLUG":   "acme",
		"MULTICA_ISSUE_ID":         "issue-1",
		"MULTICA_ISSUE_IDENTIFIER": "MUL-7",
		"MULTICA_CHAT_SESSION_ID":  "",
		"MULTICA_AGENT_ID":         "agent-1",
		"MULTICA_AGENT_NAME":       "Reviewer",
		"MULTICA_AGENT_PROVIDER":   "claude",
		"MULTICA_RUNTIME_ID":       "runtime-1",
	}
	if len(got) != len(want) {
		t.Fatalf("hook env has %d variables, want %d: %v", len(got), len(want), got)
	}
	for key, value := range want {
		if got[key] != value {
			t.Errorf("%s = %q, want %q", key, got[key], value)
		}
	}
}

// A chat task has no issue and may carry no agent data. Every key must still
// be present, and empty, so a variable the daemon inherited under the same
// name cannot leak into the hook as if it described this task.
func TestTaskFinishedHookEnv_SetsEveryKeyEvenWhenEmpty(t *testing.T) {
	t.Parallel()

	got := hookEnvMap(t, taskFinishedHookEnv(Task{ID: "task-2", ChatSessionID: "chat-1"}, "codex", "failed", 0))

	for _, key := range taskFinishedHookKeys {
		if _, ok := got[key]; !ok {
			t.Errorf("%s is not set", key)
		}
	}
	for _, key := range []string{"MULTICA_ISSUE_ID", "MULTICA_ISSUE_IDENTIFIER", "MULTICA_AGENT_NAME", "MULTICA_WORKSPACE_SLUG"} {
		if got[key] != "" {
			t.Errorf("%s = %q, want empty for a chat task", key, got[key])
		}
	}
	if got["MULTICA_CHAT_SESSION_ID"] != "chat-1" {
		t.Errorf("MULTICA_CHAT_SESSION_ID = %q, want chat-1", got["MULTICA_CHAT_SESSION_ID"])
	}
}

func TestLoadConfig_TaskFinishedHookPrecedence(t *testing.T) {
	stageFakeAgent(t)
	redirectTestHome(t, t.TempDir())
	t.Setenv("SHELL", filepath.Join(t.TempDir(), "missing-shell"))
	t.Setenv(TaskFinishedHookEnv, "")
	base := Overrides{ServerURL: "http://localhost:0", WorkspacesRoot: t.TempDir()}

	cfg, err := LoadConfig(base)
	if err != nil {
		t.Fatalf("LoadConfig default: %v", err)
	}
	if cfg.TaskFinishedHook != "" {
		t.Fatalf("default TaskFinishedHook = %q, want empty (the hook is opt-in)", cfg.TaskFinishedHook)
	}

	t.Setenv(TaskFinishedHookEnv, "  notify-from-env  ")
	cfg, err = LoadConfig(base)
	if err != nil {
		t.Fatalf("LoadConfig env: %v", err)
	}
	if cfg.TaskFinishedHook != "notify-from-env" {
		t.Fatalf("env TaskFinishedHook = %q, want trimmed notify-from-env", cfg.TaskFinishedHook)
	}

	base.TaskFinishedHook = "notify-from-flag"
	cfg, err = LoadConfig(base)
	if err != nil {
		t.Fatalf("LoadConfig override: %v", err)
	}
	if cfg.TaskFinishedHook != "notify-from-flag" {
		t.Fatalf("override TaskFinishedHook = %q, want notify-from-flag", cfg.TaskFinishedHook)
	}
}

func TestCappedBuffer_KeepsTheFirstBytesAndReportsFullWrites(t *testing.T) {
	t.Parallel()

	b := &cappedBuffer{limit: 5}
	for _, chunk := range []string{"abc", "defgh", "ij"} {
		n, err := b.Write([]byte(chunk))
		if err != nil || n != len(chunk) {
			t.Fatalf("Write(%q) = %d, %v; want %d, nil", chunk, n, err, len(chunk))
		}
	}
	if got := b.String(); got != "abcde …(truncated)" {
		t.Fatalf("String() = %q, want the first 5 bytes plus a truncation mark", got)
	}

	small := &cappedBuffer{limit: 5}
	small.Write([]byte(" ok\n"))
	if got := small.String(); got != "ok" {
		t.Fatalf("String() = %q, want trimmed ok without a truncation mark", got)
	}
}
