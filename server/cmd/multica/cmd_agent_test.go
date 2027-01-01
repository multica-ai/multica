package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

// freshAgentEnvSetCmd returns a standalone cobra.Command with the three
// --custom-env* flags registered identically to agentEnvSetCmd, so
// resolveCustomEnv-shaped tests can mutate flag state without leaking
// across subtests. After MUL-2600 the same three flags are registered
// on `agent create` and `agent env set` (NOT on `agent update`), but
// the parser they drive is shared, so a single fresh-command helper
// covers both call sites.
func freshAgentEnvSetCmd() *cobra.Command {
	c := &cobra.Command{Use: "set"}
	c.Flags().String("custom-env", "", "")
	c.Flags().Bool("custom-env-stdin", false, "")
	c.Flags().String("custom-env-file", "", "")
	return c
}

func newAgentTasksTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "tasks"}
	cmd.Flags().String("output", "json", "")
	cmd.Flags().Int("limit", 200, "")
	cmd.Flags().String("before", "", "")
	cmd.Flags().Bool("with-cursor", false, "")
	cmd.Flags().String("profile", "", "")
	return cmd
}

func TestRunAgentTasksRequestsUsageForJSON(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/agents/agent-123/tasks" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		if got := r.URL.Query().Get("include_usage"); got != "true" {
			t.Errorf("include_usage = %q, want true for JSON output", got)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode([]map[string]any{{
			"id":    "task-1",
			"usage": []map[string]any{{"provider": "openai", "input_tokens": 12}},
		}})
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)

	cmd := newAgentTasksTestCmd()
	out, err := captureStdout(t, func() error { return runAgentTasks(cmd, []string{"agent-123"}) })
	if err != nil {
		t.Fatalf("runAgentTasks: %v", err)
	}
	if !strings.Contains(out, `"input_tokens": 12`) {
		t.Fatalf("JSON output missing usage: %s", out)
	}
}

func TestRunAgentTasksPagination(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")
	cursor := "2026-09-24T01:02:03.123456Z|00000000-0000-0000-0000-000000000001"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("limit") != "7" || r.URL.Query().Get("before") != cursor {
			t.Errorf("pagination query = %s", r.URL.RawQuery)
		}
		w.Header().Set("X-Agent-Tasks-Next-Cursor", cursor)
		_, _ = w.Write([]byte(`[{"id":"task-1"}]`))
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)
	cmd := newAgentTasksTestCmd()
	_ = cmd.Flags().Set("limit", "7")
	_ = cmd.Flags().Set("before", cursor)
	var stderr bytes.Buffer
	cmd.SetErr(&stderr)
	output, err := captureStdout(t, func() error { return runAgentTasks(cmd, []string{"agent-123"}) })
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stderr.String(), "--before") || !strings.Contains(stderr.String(), cursor) {
		t.Fatalf("missing continuation: %s", stderr.String())
	}
	var rows []map[string]any
	if err := json.Unmarshal([]byte(output), &rows); err != nil {
		t.Fatalf("stdout must remain JSON: %s", output)
	}
}

// Contract: with --output json --with-cursor, stdout carries the truncation
// signal as {"tasks": [...], "next_cursor": "<cursor>"}, and the stderr hint
// stays for humans reading the terminal.
func TestRunAgentTasksJSONWithCursorEmitsNextPage(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")
	cursor := "2026-09-24T01:02:03.123456Z|00000000-0000-0000-0000-000000000001"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Agent-Tasks-Next-Cursor", cursor)
		_, _ = w.Write([]byte(`[{"id":"task-1"}]`))
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)

	cmd := newAgentTasksTestCmd()
	if err := cmd.Flags().Set("with-cursor", "true"); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.SetErr(&stderr)
	output, err := captureStdout(t, func() error { return runAgentTasks(cmd, []string{"agent-123"}) })
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Tasks      []map[string]any `json:"tasks"`
		NextCursor *string          `json:"next_cursor"`
	}
	if err := json.Unmarshal([]byte(output), &page); err != nil {
		t.Fatalf("stdout must be the wrapper object: %s", output)
	}
	if len(page.Tasks) != 1 || page.Tasks[0]["id"] != "task-1" {
		t.Fatalf("tasks = %v, want one task-1 row", page.Tasks)
	}
	if page.NextCursor == nil || *page.NextCursor != cursor {
		t.Fatalf("next_cursor = %v, want %q", page.NextCursor, cursor)
	}
	if !strings.Contains(stderr.String(), cursor) {
		t.Fatalf("stderr hint missing cursor: %q", stderr.String())
	}
}

// Contract: on the last page (no next-cursor header) next_cursor is null, so
// scripts can stop their walk on the JSON itself.
func TestRunAgentTasksJSONWithCursorNullOnLastPage(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[{"id":"task-1"}]`))
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)

	cmd := newAgentTasksTestCmd()
	if err := cmd.Flags().Set("with-cursor", "true"); err != nil {
		t.Fatal(err)
	}
	output, err := captureStdout(t, func() error { return runAgentTasks(cmd, []string{"agent-123"}) })
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Tasks      []map[string]any `json:"tasks"`
		NextCursor *string          `json:"next_cursor"`
	}
	if err := json.Unmarshal([]byte(output), &page); err != nil {
		t.Fatalf("stdout must be the wrapper object: %s", output)
	}
	if page.NextCursor != nil {
		t.Fatalf("next_cursor = %v, want null on the last page", *page.NextCursor)
	}
	if len(page.Tasks) != 1 {
		t.Fatalf("tasks = %v, want one row", page.Tasks)
	}
}

// Contract: an empty page under --with-cursor still emits the wrapper object
// ({"tasks": [], "next_cursor": null}), never a bare [] that scripts cannot
// tell apart from a truncated unwrapped page.
func TestRunAgentTasksJSONWithCursorEmptyPage(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)

	cmd := newAgentTasksTestCmd()
	if err := cmd.Flags().Set("with-cursor", "true"); err != nil {
		t.Fatal(err)
	}
	output, err := captureStdout(t, func() error { return runAgentTasks(cmd, []string{"agent-123"}) })
	if err != nil {
		t.Fatal(err)
	}
	var page struct {
		Tasks      []map[string]any `json:"tasks"`
		NextCursor *string          `json:"next_cursor"`
	}
	if err := json.Unmarshal([]byte(output), &page); err != nil {
		t.Fatalf("stdout must be the wrapper object: %s", output)
	}
	if len(page.Tasks) != 0 {
		t.Fatalf("tasks = %v, want empty", page.Tasks)
	}
	if page.NextCursor != nil {
		t.Fatalf("next_cursor = %v, want null on an empty page", *page.NextCursor)
	}
}

func TestRunAgentTasksKeepsTableRequestLightweight(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/agents/agent-123/tasks" {
			t.Fatalf("request = %s %s", r.Method, r.URL.Path)
		}
		if got := r.URL.Query().Get("include_usage"); got != "" {
			t.Errorf("include_usage = %q, want omitted for table output", got)
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{{"id": "task-1", "status": "completed"}})
	}))
	defer srv.Close()
	setCLITestServerEnv(t, srv.URL)

	cmd := newAgentTasksTestCmd()
	if err := cmd.Flags().Set("output", "table"); err != nil {
		t.Fatal(err)
	}

	out, err := captureStdout(t, func() error { return runAgentTasks(cmd, []string{"agent-123"}) })
	if err != nil {
		t.Fatalf("runAgentTasks: %v", err)
	}
	if !strings.Contains(out, "task-1") {
		t.Fatalf("output = %s", out)
	}
}

func chdirWithDaemonTaskMarker(t *testing.T) {
	t.Helper()

	workDir := t.TempDir()
	markerPath := filepath.Join(workDir, execenv.TaskContextMarkerRelPath)
	if err := os.MkdirAll(filepath.Dir(markerPath), 0o755); err != nil {
		t.Fatalf("create marker dir: %v", err)
	}
	// Task-scoped: a real workdir marker always carries the identity of the
	// task that wrote it, and that identity is what separates a leftover from
	// the permanent workspaces root marker, which has managed_by and nothing
	// else (MUL-6132). Writing the bare form here would model the root marker
	// rather than the workdir marker these tests are about.
	data := []byte(`{"managed_by":"` + execenv.TaskContextMarkerManagedBy + `","agent_id":"agent-1","issue_id":"issue-1"}`)
	if err := os.WriteFile(markerPath, data, 0o644); err != nil {
		t.Fatalf("write marker: %v", err)
	}
	nested := filepath.Join(workDir, "repo", "pkg")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatalf("create nested cwd: %v", err)
	}
	prev, err := os.Getwd()
	if err != nil {
		t.Fatalf("get cwd: %v", err)
	}
	if err := os.Chdir(nested); err != nil {
		t.Fatalf("chdir nested: %v", err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(prev); err != nil {
			t.Fatalf("restore cwd: %v", err)
		}
	})
}

func TestHumanLocalCommandDistinguishesPortHintFromTaskIdentity(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")
	t.Setenv(cli.TaskConfigRootEnv, "")
	t.Setenv("MULTICA_DAEMON_PORT", "20032")

	if err := requireHumanLocalCommand("login"); err != nil {
		t.Fatalf("port-only host context rejected login: %v", err)
	}

	t.Setenv(cli.TaskConfigRootEnv, filepath.Join(t.TempDir(), "task-multica"))
	if err := requireHumanLocalCommand("login"); err == nil || !strings.Contains(err.Error(), "daemon-managed task") {
		t.Fatalf("task config root did not reject login: %v", err)
	}
}

func TestHumanLocalCommandRejectsWorkdirTaskMarker(t *testing.T) {
	chdirWithDaemonTaskMarker(t)
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")
	t.Setenv(cli.TaskConfigRootEnv, "")
	t.Setenv("MULTICA_DAEMON_PORT", "")

	if err := requireHumanLocalCommand("daemon stop"); err == nil || !strings.Contains(err.Error(), "daemon-managed task") {
		t.Fatalf("workdir task marker did not reject daemon stop: %v", err)
	}
}

func TestHumanLocalCommandRejectsExplicitTaskIdentity(t *testing.T) {
	for _, tc := range []struct {
		name    string
		envName string
		command string
	}{
		{name: "agent ID blocks setup", envName: "MULTICA_AGENT_ID", command: "setup"},
		{name: "task ID blocks daemon stop", envName: "MULTICA_TASK_ID", command: "daemon stop"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Chdir(t.TempDir())
			t.Setenv("MULTICA_AGENT_ID", "")
			t.Setenv("MULTICA_TASK_ID", "")
			t.Setenv(cli.TaskConfigRootEnv, "")
			t.Setenv("MULTICA_DAEMON_PORT", "")
			t.Setenv(tc.envName, "task-identity")

			if err := requireHumanLocalCommand(tc.command); err == nil || !strings.Contains(err.Error(), "daemon-managed task") {
				t.Fatalf("%s with %s was not rejected: %v", tc.command, tc.envName, err)
			}
		})
	}
}

func TestMissingServerConfigMessageExplainsPortOnlyContext(t *testing.T) {
	t.Chdir(t.TempDir())
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")
	t.Setenv(cli.TaskConfigRootEnv, "")
	t.Setenv("MULTICA_DAEMON_PORT", "20032")

	message := missingServerConfigMessage()
	if !strings.Contains(message, "MULTICA_DAEMON_PORT") || !strings.Contains(message, "remove") {
		t.Fatalf("missing server message = %q, want stale port recovery guidance", message)
	}
}

// TestNewAPIClient_WorkdirParentEscapeFailsClosed reproduces the confirmed
// impersonation escape: a sandbox fault strips every MULTICA_* env var from
// an agent subprocess, which then runs `multica` from the *parent* directory
// of its workdir. The per-workdir marker sits below cwd, so the upward walk
// used to find no daemon signal and silently fell back to the user's config
// PAT, posting agent writes as the workspace owner (author_type=member).
//
// The daemon now writes a persistent marker at the workspaces root
// (execenv.EnsureWorkspacesRootMarker), so every cwd inside the
// daemon-owned tree — task dir, workspace dir, sibling task dirs, the root
// itself — carries the fail-closed signal. This test builds that tree shape
// and asserts the CLI refuses the config-PAT fallback from the escaped cwd.
func TestNewAPIClient_WorkdirParentEscapeFailsClosed(t *testing.T) {
	// Seed a user config with a mul_ PAT that must never be picked up.
	redirectTestHome(t, t.TempDir())
	if err := cli.SaveCLIConfig(cli.CLIConfig{Token: "mul_owner_pat"}); err != nil {
		t.Fatalf("seed config: %v", err)
	}

	// Daemon-owned tree: {root}/.multica marker + {root}/{ws}/{task}/workdir
	// with its own per-workdir marker, exactly as the daemon lays it out.
	root := t.TempDir()
	if err := execenv.EnsureWorkspacesRootMarker(root); err != nil {
		t.Fatalf("write root marker: %v", err)
	}
	taskDir := filepath.Join(root, "ws-1", "task-1")
	workDir := filepath.Join(taskDir, "workdir")
	workdirMarker := filepath.Join(workDir, execenv.TaskContextMarkerRelPath)
	if err := os.MkdirAll(filepath.Dir(workdirMarker), 0o755); err != nil {
		t.Fatalf("create workdir marker dir: %v", err)
	}
	data := []byte(`{"managed_by":"` + execenv.TaskContextMarkerManagedBy + `"}`)
	if err := os.WriteFile(workdirMarker, data, 0o644); err != nil {
		t.Fatalf("write workdir marker: %v", err)
	}

	// The escape: cwd is the workdir's parent, all daemon env vars gone.
	prev, err := os.Getwd()
	if err != nil {
		t.Fatalf("get cwd: %v", err)
	}
	if err := os.Chdir(taskDir); err != nil {
		t.Fatalf("chdir task dir: %v", err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(prev); err != nil {
			t.Fatalf("restore cwd: %v", err)
		}
	})
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")
	t.Setenv("MULTICA_DAEMON_PORT", "")
	t.Setenv("MULTICA_TOKEN", "")
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:8080")

	if got := resolveToken(testCmd()); got != "" {
		t.Fatalf("resolveToken() = %q, want empty (config PAT must not leak into an escaped daemon subprocess)", got)
	}
	if _, err := newAPIClient(testCmd()); err == nil {
		t.Fatal("newAPIClient(): expected fail-closed error from workdir-parent escape, got nil")
	} else if !strings.Contains(err.Error(), "mat_") {
		t.Fatalf("error should demand a task-scoped mat_ token; got %q", err.Error())
	}
}

// TestNewAPIClient_LeftoverMarkerActionableError verifies that a stale
// daemon-task marker with no daemon env (the local_directory crash-leftover
// case) fails closed with an actionable message that names the marker file,
// rather than an opaque "requires mat_ token" error.
func TestNewAPIClient_LeftoverMarkerActionableError(t *testing.T) {
	chdirWithDaemonTaskMarker(t)
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")
	t.Setenv("MULTICA_DAEMON_PORT", "")
	t.Setenv("MULTICA_TOKEN", "")
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:8080")

	if _, err := newAPIClient(testCmd()); err == nil {
		t.Fatal("newAPIClient(): expected error for leftover daemon-task marker, got nil")
	} else if !strings.Contains(err.Error(), execenv.TaskContextMarkerRelPath) {
		t.Fatalf("error should name the marker path; got %q", err.Error())
	} else if !strings.Contains(err.Error(), "leftover") {
		t.Fatalf("error should hint it may be a leftover; got %q", err.Error())
	}
}

// TestResolveWorkspaceID_AgentContextSkipsConfig is a regression test for
// the cross-workspace contamination bug (#1235). Inside a daemon-spawned
// agent task (MULTICA_AGENT_ID / MULTICA_TASK_ID set), the CLI must NOT
// silently read the user-global ~/.multica/config.json to recover a missing
// workspace — that fallback is how agent operations leaked into an
// unrelated workspace when the daemon failed to inject the right value.
//
// Outside agent context, the three-level fallback (flag → env → config) is
// unchanged.
func TestResolveWorkspaceID_AgentContextSkipsConfig(t *testing.T) {
	redirectTestHome(t, t.TempDir())

	// Seed the global CLI config with a workspace_id that must NOT be
	// picked up while running inside an agent task.
	if err := cli.SaveCLIConfig(cli.CLIConfig{WorkspaceID: "config-file-ws"}); err != nil {
		t.Fatalf("seed config: %v", err)
	}

	t.Run("outside agent context falls back to config", func(t *testing.T) {
		t.Setenv("MULTICA_AGENT_ID", "")
		t.Setenv("MULTICA_TASK_ID", "")
		t.Setenv("MULTICA_DAEMON_PORT", "")
		t.Setenv("MULTICA_WORKSPACE_ID", "")

		got := resolveWorkspaceID(testCmd())
		if got != "config-file-ws" {
			t.Fatalf("resolveWorkspaceID() = %q, want %q (config fallback)", got, "config-file-ws")
		}
	})

	t.Run("agent context with explicit env uses env", func(t *testing.T) {
		t.Setenv("MULTICA_AGENT_ID", "agent-123")
		t.Setenv("MULTICA_TASK_ID", "task-456")
		t.Setenv("MULTICA_DAEMON_PORT", "")
		t.Setenv("MULTICA_WORKSPACE_ID", "env-ws")

		got := resolveWorkspaceID(testCmd())
		if got != "env-ws" {
			t.Fatalf("resolveWorkspaceID() = %q, want %q (env)", got, "env-ws")
		}
	})

	t.Run("agent context without env returns empty, never config", func(t *testing.T) {
		t.Setenv("MULTICA_AGENT_ID", "agent-123")
		t.Setenv("MULTICA_TASK_ID", "task-456")
		t.Setenv("MULTICA_DAEMON_PORT", "")
		t.Setenv("MULTICA_WORKSPACE_ID", "")

		got := resolveWorkspaceID(testCmd())
		if got != "" {
			t.Fatalf("resolveWorkspaceID() = %q, want empty (no silent config fallback in agent context)", got)
		}
	})

	t.Run("task marker alone also counts as agent context", func(t *testing.T) {
		t.Setenv("MULTICA_AGENT_ID", "")
		t.Setenv("MULTICA_TASK_ID", "task-456")
		t.Setenv("MULTICA_DAEMON_PORT", "")
		t.Setenv("MULTICA_WORKSPACE_ID", "")

		if got := resolveWorkspaceID(testCmd()); got != "" {
			t.Fatalf("resolveWorkspaceID() = %q, want empty", got)
		}
	})

	t.Run("daemon port marker also skips config", func(t *testing.T) {
		t.Setenv("MULTICA_AGENT_ID", "")
		t.Setenv("MULTICA_TASK_ID", "")
		t.Setenv("MULTICA_DAEMON_PORT", "27182")
		t.Setenv("MULTICA_WORKSPACE_ID", "")

		if got := resolveWorkspaceID(testCmd()); got != "" {
			t.Fatalf("resolveWorkspaceID() = %q, want empty", got)
		}
	})

	t.Run("workdir marker also skips config when env is stripped", func(t *testing.T) {
		chdirWithDaemonTaskMarker(t)
		t.Setenv("MULTICA_AGENT_ID", "")
		t.Setenv("MULTICA_TASK_ID", "")
		t.Setenv("MULTICA_DAEMON_PORT", "")
		t.Setenv("MULTICA_WORKSPACE_ID", "")

		if got := resolveWorkspaceID(testCmd()); got != "" {
			t.Fatalf("resolveWorkspaceID() = %q, want empty", got)
		}
	})

	t.Run("requireWorkspaceID surfaces agent-context error", func(t *testing.T) {
		t.Setenv("MULTICA_AGENT_ID", "agent-123")
		t.Setenv("MULTICA_TASK_ID", "task-456")
		t.Setenv("MULTICA_DAEMON_PORT", "")
		t.Setenv("MULTICA_WORKSPACE_ID", "")

		_, err := requireWorkspaceID(testCmd())
		if err == nil {
			t.Fatal("requireWorkspaceID(): expected error inside agent context with empty env, got nil")
		}
		if !strings.Contains(err.Error(), "agent execution context") {
			t.Fatalf("requireWorkspaceID() error = %q, want it to mention agent execution context", err.Error())
		}
	})
}

func TestResolveToken_AgentContextSkipsConfig(t *testing.T) {
	redirectTestHome(t, t.TempDir())

	if err := cli.SaveCLIConfig(cli.CLIConfig{Token: "mul_profile_token"}); err != nil {
		t.Fatalf("seed config: %v", err)
	}

	t.Run("outside agent context falls back to config", func(t *testing.T) {
		t.Setenv("MULTICA_AGENT_ID", "")
		t.Setenv("MULTICA_TASK_ID", "")
		t.Setenv("MULTICA_DAEMON_PORT", "")
		t.Setenv("MULTICA_TOKEN", "")

		if got := resolveToken(testCmd()); got != "mul_profile_token" {
			t.Fatalf("resolveToken() = %q, want profile token", got)
		}
	})

	t.Run("explicit server URL alone still allows normal config token fallback", func(t *testing.T) {
		t.Setenv("MULTICA_AGENT_ID", "")
		t.Setenv("MULTICA_TASK_ID", "")
		t.Setenv("MULTICA_DAEMON_PORT", "")
		t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:8080")
		t.Setenv("MULTICA_TOKEN", "")
		t.Setenv("MULTICA_DAEMON_PORT", "")

		if got := resolveToken(testCmd()); got != "mul_profile_token" {
			t.Fatalf("resolveToken() = %q, want profile token", got)
		}
	})

	t.Run("agent context without env never reads config", func(t *testing.T) {
		t.Setenv("MULTICA_AGENT_ID", "agent-123")
		t.Setenv("MULTICA_TASK_ID", "task-456")
		t.Setenv("MULTICA_DAEMON_PORT", "")
		t.Setenv("MULTICA_TOKEN", "")

		if got := resolveToken(testCmd()); got != "" {
			t.Fatalf("resolveToken() = %q, want empty in agent context without MULTICA_TOKEN", got)
		}
	})

	t.Run("daemon port marker without env never reads config", func(t *testing.T) {
		t.Setenv("MULTICA_AGENT_ID", "")
		t.Setenv("MULTICA_TASK_ID", "")
		t.Setenv("MULTICA_DAEMON_PORT", "27182")
		t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:8080")
		t.Setenv("MULTICA_TOKEN", "")

		if got := resolveToken(testCmd()); got != "" {
			t.Fatalf("resolveToken() = %q, want empty in daemon-managed context without MULTICA_TOKEN", got)
		}
	})

	t.Run("workdir marker without env never reads config", func(t *testing.T) {
		chdirWithDaemonTaskMarker(t)
		t.Setenv("MULTICA_AGENT_ID", "")
		t.Setenv("MULTICA_TASK_ID", "")
		t.Setenv("MULTICA_DAEMON_PORT", "")
		t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:8080")
		t.Setenv("MULTICA_TOKEN", "")

		if got := resolveToken(testCmd()); got != "" {
			t.Fatalf("resolveToken() = %q, want empty in daemon-managed context without MULTICA_TOKEN", got)
		}
	})

	// A non-regular file at the marker path (here a directory) makes
	// os.ReadFile fail with a non-IsNotExist error. That must NOT be read as a
	// daemon-task signal: a normal user whose ancestor tree happens to contain
	// such a path (or any unreadable one) must still reach their config token,
	// rather than be locked out by a fail-closed guard on an unrelated error.
	t.Run("unreadable marker path does not fail closed", func(t *testing.T) {
		workDir := t.TempDir()
		if err := os.MkdirAll(filepath.Join(workDir, execenv.TaskContextMarkerRelPath), 0o755); err != nil {
			t.Fatalf("create marker-as-dir: %v", err)
		}
		nested := filepath.Join(workDir, "repo")
		if err := os.MkdirAll(nested, 0o755); err != nil {
			t.Fatalf("create nested cwd: %v", err)
		}
		prev, err := os.Getwd()
		if err != nil {
			t.Fatalf("get cwd: %v", err)
		}
		if err := os.Chdir(nested); err != nil {
			t.Fatalf("chdir nested: %v", err)
		}
		t.Cleanup(func() {
			if err := os.Chdir(prev); err != nil {
				t.Fatalf("restore cwd: %v", err)
			}
		})

		t.Setenv("MULTICA_AGENT_ID", "")
		t.Setenv("MULTICA_TASK_ID", "")
		t.Setenv("MULTICA_DAEMON_PORT", "")
		t.Setenv("MULTICA_SERVER_URL", "")
		t.Setenv("MULTICA_TOKEN", "")

		if got := resolveToken(testCmd()); got != "mul_profile_token" {
			t.Fatalf("resolveToken() = %q, want profile token (unreadable marker path must not fail closed)", got)
		}
	})

	t.Run("agent context uses explicit task token env", func(t *testing.T) {
		t.Setenv("MULTICA_AGENT_ID", "agent-123")
		t.Setenv("MULTICA_TASK_ID", "task-456")
		t.Setenv("MULTICA_DAEMON_PORT", "")
		t.Setenv("MULTICA_TOKEN", "mat_task_token")

		if got := resolveToken(testCmd()); got != "mat_task_token" {
			t.Fatalf("resolveToken() = %q, want MULTICA_TOKEN", got)
		}
	})

	t.Run("daemon port set without agent context avoids config fallback", func(t *testing.T) {
		t.Setenv("MULTICA_AGENT_ID", "")
		t.Setenv("MULTICA_TASK_ID", "")
		t.Setenv("MULTICA_TOKEN", "")
		t.Setenv("MULTICA_DAEMON_PORT", "19514")

		if got := resolveToken(testCmd()); got != "" {
			t.Fatalf("resolveToken() = %q, want empty (daemon port set, fail closed)", got)
		}
	})

	t.Run("daemon port set with explicit task token uses task token", func(t *testing.T) {
		t.Setenv("MULTICA_AGENT_ID", "")
		t.Setenv("MULTICA_TASK_ID", "")
		t.Setenv("MULTICA_TOKEN", "mat_task_token")
		t.Setenv("MULTICA_DAEMON_PORT", "19514")

		if got := resolveToken(testCmd()); got != "mat_task_token" {
			t.Fatalf("resolveToken() = %q, want MULTICA_TOKEN (task token wins over daemon signal)", got)
		}
	})

	// MULTICA_SERVER_URL is a user-facing env var that may be set in a
	// normal shell. It is NOT a daemon identity signal — only
	// MULTICA_DAEMON_PORT is. The config fallback must still work when
	// SERVER_URL is set but no daemon signal is present.
	t.Run("MULTICA_SERVER_URL alone does not block config fallback", func(t *testing.T) {
		t.Setenv("MULTICA_AGENT_ID", "")
		t.Setenv("MULTICA_TASK_ID", "")
		t.Setenv("MULTICA_TOKEN", "")
		t.Setenv("MULTICA_DAEMON_PORT", "")
		t.Setenv("MULTICA_SERVER_URL", "https://api.multica.ai")

		if got := resolveToken(testCmd()); got != "mul_profile_token" {
			t.Fatalf("resolveToken() = %q, want profile token (SERVER_URL is not a daemon identity signal)", got)
		}
	})

	// Normal CLI usage: no daemon signals whatsoever. The user-global
	// config token must be reachable. This is the most basic path and
	// must not be broken by any daemon-signal guard expansion.
	t.Run("no daemon signals, normal CLI reads config token", func(t *testing.T) {
		t.Setenv("MULTICA_AGENT_ID", "")
		t.Setenv("MULTICA_TASK_ID", "")
		t.Setenv("MULTICA_TOKEN", "")
		t.Setenv("MULTICA_DAEMON_PORT", "")
		t.Setenv("MULTICA_SERVER_URL", "")

		if got := resolveToken(testCmd()); got != "mul_profile_token" {
			t.Fatalf("resolveToken() = %q, want profile token (normal CLI flow)", got)
		}
	})
}

func TestNewAPIClient_AgentContextRequiresTaskToken(t *testing.T) {
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:8080")
	t.Setenv("MULTICA_WORKSPACE_ID", "workspace-123")
	t.Setenv("MULTICA_AGENT_ID", "agent-123")
	t.Setenv("MULTICA_TASK_ID", "task-456")

	t.Run("missing token fails closed", func(t *testing.T) {
		t.Setenv("MULTICA_TOKEN", "")

		_, err := newAPIClient(testCmd())
		if err == nil {
			t.Fatal("newAPIClient(): expected error without task token")
		}
		if !strings.Contains(err.Error(), "mat_ token") {
			t.Fatalf("newAPIClient() error = %q, want mat_ token guidance", err.Error())
		}
		if strings.Contains(err.Error(), "preserve-env") {
			t.Fatalf("newAPIClient() error = %q, secrets manager hint is only for a replaced mul_ token", err.Error())
		}
	})

	t.Run("member token fails closed", func(t *testing.T) {
		t.Setenv("MULTICA_TOKEN", "mul_member_token")

		_, err := newAPIClient(testCmd())
		if err == nil {
			t.Fatal("newAPIClient(): expected error with member token")
		}
		if !strings.Contains(err.Error(), "mat_ token") {
			t.Fatalf("newAPIClient() error = %q, want mat_ token guidance", err.Error())
		}
		// #7666: a secrets manager wrapping the runtime re-exported a
		// project-level PAT over the injected task token.
		for _, want := range []string{"secrets manager", "--preserve-env=MULTICA_TOKEN", "daemon-runtimes#secrets-managers"} {
			if !strings.Contains(err.Error(), want) {
				t.Fatalf("newAPIClient() error = %q, want %q", err.Error(), want)
			}
		}
		if strings.Contains(err.Error(), "mul_member_token") {
			t.Fatalf("newAPIClient() error leaked the token: %q", err.Error())
		}
	})

	t.Run("task token succeeds", func(t *testing.T) {
		t.Setenv("MULTICA_TOKEN", "mat_task_token")

		client, err := newAPIClient(testCmd())
		if err != nil {
			t.Fatalf("newAPIClient(): %v", err)
		}
		if client.Token != "mat_task_token" {
			t.Fatalf("client token = %q, want task token", client.Token)
		}
	})
}

func TestNewAPIClient_DaemonPortRequiresTaskToken(t *testing.T) {
	t.Chdir(t.TempDir())
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:8080")
	t.Setenv("MULTICA_WORKSPACE_ID", "workspace-123")
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")
	t.Setenv("MULTICA_DAEMON_PORT", "27182")
	t.Setenv("MULTICA_TOKEN", "")

	if err := cli.SaveCLIConfig(cli.CLIConfig{Token: "mul_profile_token", WorkspaceID: "config-file-ws"}); err != nil {
		t.Fatalf("seed config: %v", err)
	}

	_, err := newAPIClient(testCmd())
	if err == nil {
		t.Fatal("newAPIClient(): expected error without task token")
	}
	if !strings.Contains(err.Error(), "mat_ token") {
		t.Fatalf("newAPIClient() error = %q, want mat_ token guidance", err.Error())
	}
	if !strings.Contains(err.Error(), "MULTICA_DAEMON_PORT") || !strings.Contains(err.Error(), "remove") {
		t.Fatalf("newAPIClient() error = %q, want stale port recovery guidance", err.Error())
	}
}

func TestNewAPIClient_WorkdirMarkerRequiresTaskToken(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:8080")
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")
	t.Setenv("MULTICA_DAEMON_PORT", "")
	t.Setenv("MULTICA_TOKEN", "")
	chdirWithDaemonTaskMarker(t)

	if err := cli.SaveCLIConfig(cli.CLIConfig{Token: "mul_profile_token", WorkspaceID: "config-file-ws"}); err != nil {
		t.Fatalf("seed config: %v", err)
	}

	_, err := newAPIClient(testCmd())
	if err == nil {
		t.Fatal("newAPIClient(): expected error without task token")
	}
	if !strings.Contains(err.Error(), "mat_ token") {
		t.Fatalf("newAPIClient() error = %q, want mat_ token guidance", err.Error())
	}
}

// TestParseCustomEnv covers the --custom-env flag parser used by
// `agent create` and `agent env set`. The flag accepts a JSON object
// of string keys and values; the only clear signal is the explicit
// "{}" (server treats a non-nil empty map as a clear). Empty or
// whitespace-only input must error — that path nearly always means an
// upstream failure rather than a deliberate clear, especially via the
// stdin/file channels.
func TestParseCustomEnv(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    map[string]string
		wantErr bool
	}{
		{
			name: "single pair",
			raw:  `{"SECOND_BRAIN_TOKEN":"abc123"}`,
			want: map[string]string{"SECOND_BRAIN_TOKEN": "abc123"},
		},
		{
			name: "multiple pairs",
			raw:  `{"A":"1","B":"2"}`,
			want: map[string]string{"A": "1", "B": "2"},
		},
		{
			name: "explicit empty object clears",
			raw:  `{}`,
			want: map[string]string{},
		},
		{
			name:    "empty string errors",
			raw:     ``,
			wantErr: true,
		},
		{
			name:    "whitespace only errors",
			raw:     `   `,
			wantErr: true,
		},
		{
			name:    "not JSON",
			raw:     `KEY=value`,
			wantErr: true,
		},
		{
			name:    "JSON array not object",
			raw:     `["A","B"]`,
			wantErr: true,
		},
		{
			name:    "non-string value",
			raw:     `{"A":1}`,
			wantErr: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseCustomEnv(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseCustomEnv(%q): expected error, got nil (result=%v)", tc.raw, got)
				}
				if !strings.Contains(err.Error(), "--custom-env") {
					t.Fatalf("parseCustomEnv(%q): error should mention --custom-env, got %v", tc.raw, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseCustomEnv(%q): unexpected error: %v", tc.raw, err)
			}
			if got == nil {
				t.Fatalf("parseCustomEnv(%q): result must be non-nil (empty map, not nil) so the server treats it as clear", tc.raw)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("parseCustomEnv(%q) = %v, want %v", tc.raw, got, tc.want)
			}
		})
	}
}

// TestAgentUpdateNoFieldsErrorPointsAtEnvCommand invokes runAgentUpdate
// with no flags set and asserts the resulting "no fields" error
// directs the user toward the new env subcommand. After MUL-2600 the
// --custom-env* flags are gone from `agent update`; the hint must
// surface their replacement so users discover the new audited path.
func TestAgentUpdateNoFieldsErrorPointsAtEnvCommand(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:0")
	t.Setenv("MULTICA_WORKSPACE_ID", "test-ws")
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")

	cmd := &cobra.Command{Use: "update"}
	cmd.Flags().String("name", "", "")
	cmd.Flags().String("description", "", "")
	cmd.Flags().String("instructions", "", "")
	cmd.Flags().String("runtime-id", "", "")
	cmd.Flags().String("runtime-config", "", "")
	cmd.Flags().String("model", "", "")
	cmd.Flags().String("custom-args", "", "")
	cmd.Flags().String("visibility", "", "")
	cmd.Flags().String("status", "", "")
	cmd.Flags().Int32("max-concurrent-tasks", 0, "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("profile", "", "")

	err := runAgentUpdate(cmd, []string{"agent-id-placeholder"})
	if err == nil {
		t.Fatal("runAgentUpdate with no flags: expected 'no fields' error, got nil")
	}
	msg := err.Error()
	if !strings.Contains(msg, "multica agent env set") {
		t.Fatalf("no-fields error must direct users to `multica agent env set`; got: %q", msg)
	}
}

func TestAgentMaxConcurrentTasksFlagValidation(t *testing.T) {
	previousDir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(previousDir); err != nil {
			t.Errorf("restore working directory: %v", err)
		}
	})

	var requestCount int
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount++
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		json.NewEncoder(w).Encode(map[string]any{"id": "agent-123", "name": "TestAgent"})
	}))
	defer srv.Close()

	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")

	newCreateCmd := func(t *testing.T, value string) *cobra.Command {
		t.Helper()
		cmd := &cobra.Command{Use: "create"}
		cmd.Flags().String("name", "", "")
		cmd.Flags().String("runtime-id", "", "")
		cmd.Flags().Int32("max-concurrent-tasks", 6, "")
		cmd.Flags().String("output", "json", "")
		cmd.Flags().String("profile", "", "")
		if err := cmd.Flags().Set("name", "TestAgent"); err != nil {
			t.Fatal(err)
		}
		if err := cmd.Flags().Set("runtime-id", "runtime-1"); err != nil {
			t.Fatal(err)
		}
		if value != "" {
			if err := cmd.Flags().Set("max-concurrent-tasks", value); err != nil {
				t.Fatal(err)
			}
		}
		return cmd
	}
	newUpdateCmd := func(t *testing.T, value string) *cobra.Command {
		t.Helper()
		cmd := &cobra.Command{Use: "update"}
		cmd.Flags().Int32("max-concurrent-tasks", 0, "")
		cmd.Flags().String("output", "json", "")
		cmd.Flags().String("profile", "", "")
		if err := cmd.Flags().Set("max-concurrent-tasks", value); err != nil {
			t.Fatal(err)
		}
		return cmd
	}

	for _, value := range []string{"0", "-1", "51"} {
		t.Run("create rejects "+value, func(t *testing.T) {
			before := requestCount
			err := runAgentCreate(newCreateCmd(t, value), nil)
			if err == nil || !strings.Contains(err.Error(), "between 1 and 50") {
				t.Fatalf("error = %v, want readable 1-50 validation error", err)
			}
			if requestCount != before {
				t.Fatalf("invalid create sent %d HTTP request(s), want 0", requestCount-before)
			}
		})

		t.Run("update rejects "+value, func(t *testing.T) {
			before := requestCount
			err := runAgentUpdate(newUpdateCmd(t, value), []string{"agent-123"})
			if err == nil || !strings.Contains(err.Error(), "between 1 and 50") {
				t.Fatalf("error = %v, want readable 1-50 validation error", err)
			}
			if requestCount != before {
				t.Fatalf("invalid update sent %d HTTP request(s), want 0", requestCount-before)
			}
		})
	}

	for _, value := range []string{"1", "50"} {
		t.Run("create accepts "+value, func(t *testing.T) {
			gotBody = nil
			if err := runAgentCreate(newCreateCmd(t, value), nil); err != nil {
				t.Fatalf("runAgentCreate: %v", err)
			}
			want := float64(1)
			if value == "50" {
				want = 50
			}
			if gotBody["max_concurrent_tasks"] != want {
				t.Fatalf("body max_concurrent_tasks = %v, want %v", gotBody["max_concurrent_tasks"], want)
			}
		})

		t.Run("update accepts "+value, func(t *testing.T) {
			gotBody = nil
			if err := runAgentUpdate(newUpdateCmd(t, value), []string{"agent-123"}); err != nil {
				t.Fatalf("runAgentUpdate: %v", err)
			}
			want := float64(1)
			if value == "50" {
				want = 50
			}
			if gotBody["max_concurrent_tasks"] != want {
				t.Fatalf("body max_concurrent_tasks = %v, want %v", gotBody["max_concurrent_tasks"], want)
			}
		})
	}

	t.Run("create omission stays omitted", func(t *testing.T) {
		gotBody = nil
		if err := runAgentCreate(newCreateCmd(t, ""), nil); err != nil {
			t.Fatalf("runAgentCreate: %v", err)
		}
		if _, ok := gotBody["max_concurrent_tasks"]; ok {
			t.Fatalf("omitted flag should not be sent: %v", gotBody)
		}
	})
}

// TestParseCustomEnvErrorSanitization guards against future changes
// re-introducing %w wrapping of json.Unmarshal errors. Those errors
// can surface short fragments of the input, which — for a flag that
// carries secret material — must not appear in user-visible error
// messages.
func TestParseCustomEnvErrorSanitization(t *testing.T) {
	// Pick a string that, if echoed, would be obvious. The key is
	// that the error must not contain any substring of the raw input.
	secretish := `{"SECRET_TOKEN":verySensitiveValue}` // invalid JSON, unquoted value
	_, err := parseCustomEnv(secretish)
	if err == nil {
		t.Fatal("expected parse error for invalid JSON")
	}
	msg := err.Error()
	for _, leak := range []string{"SECRET_TOKEN", "verySensitiveValue"} {
		if strings.Contains(msg, leak) {
			t.Fatalf("parseCustomEnv error leaked input fragment %q: %q", leak, msg)
		}
	}
}

// TestParseCustomArgsErrorSanitization mirrors the parseCustomEnv check
// for --custom-args. custom_args is not a dedicated secret channel, but
// callers regularly stuff sensitive values (e.g. "--api-key=…") into the
// list, so json.Unmarshal errors must never echo input fragments here
// either.
func TestParseCustomArgsErrorSanitization(t *testing.T) {
	secretish := `["--api-key=verySensitiveValue", oops]` // invalid JSON, bare oops
	_, err := parseCustomArgs(secretish)
	if err == nil {
		t.Fatal("expected parse error for invalid JSON")
	}
	msg := err.Error()
	for _, leak := range []string{"--api-key", "verySensitiveValue", "oops"} {
		if strings.Contains(msg, leak) {
			t.Fatalf("parseCustomArgs error leaked input fragment %q: %q", leak, msg)
		}
	}
}

// TestResolveCustomEnv exercises the input-channel resolver: inline
// flag, stdin, file, mutual exclusion, and the "not supplied" path.
func TestResolveCustomEnv(t *testing.T) {
	t.Run("not supplied", func(t *testing.T) {
		cmd := freshAgentEnvSetCmd()
		got, ok, err := resolveCustomEnv(cmd)
		if err != nil || ok || got != nil {
			t.Fatalf("unset flags: got=%v ok=%v err=%v", got, ok, err)
		}
	})

	t.Run("inline flag", func(t *testing.T) {
		cmd := freshAgentEnvSetCmd()
		if err := cmd.Flags().Set("custom-env", `{"A":"1"}`); err != nil {
			t.Fatal(err)
		}
		got, ok, err := resolveCustomEnv(cmd)
		if err != nil || !ok {
			t.Fatalf("inline: ok=%v err=%v", ok, err)
		}
		if !reflect.DeepEqual(got, map[string]string{"A": "1"}) {
			t.Fatalf("inline: got %v", got)
		}
	})

	t.Run("stdin", func(t *testing.T) {
		cmd := freshAgentEnvSetCmd()
		if err := cmd.Flags().Set("custom-env-stdin", "true"); err != nil {
			t.Fatal(err)
		}
		cmd.SetIn(bytes.NewBufferString(`{"B":"2"}`))
		got, ok, err := resolveCustomEnv(cmd)
		if err != nil || !ok {
			t.Fatalf("stdin: ok=%v err=%v", ok, err)
		}
		if !reflect.DeepEqual(got, map[string]string{"B": "2"}) {
			t.Fatalf("stdin: got %v", got)
		}
	})

	t.Run("file", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "env.json")
		if err := os.WriteFile(path, []byte(`{"C":"3"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := freshAgentEnvSetCmd()
		if err := cmd.Flags().Set("custom-env-file", path); err != nil {
			t.Fatal(err)
		}
		got, ok, err := resolveCustomEnv(cmd)
		if err != nil || !ok {
			t.Fatalf("file: ok=%v err=%v", ok, err)
		}
		if !reflect.DeepEqual(got, map[string]string{"C": "3"}) {
			t.Fatalf("file: got %v", got)
		}
	})

	t.Run("mutually exclusive: inline + stdin", func(t *testing.T) {
		cmd := freshAgentEnvSetCmd()
		_ = cmd.Flags().Set("custom-env", `{"A":"1"}`)
		_ = cmd.Flags().Set("custom-env-stdin", "true")
		_, _, err := resolveCustomEnv(cmd)
		if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
			t.Fatalf("expected mutual-exclusion error, got %v", err)
		}
	})

	t.Run("mutually exclusive: inline + file", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "env.json")
		if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := freshAgentEnvSetCmd()
		_ = cmd.Flags().Set("custom-env", `{}`)
		_ = cmd.Flags().Set("custom-env-file", path)
		_, _, err := resolveCustomEnv(cmd)
		if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
			t.Fatalf("expected mutual-exclusion error, got %v", err)
		}
	})

	t.Run("mutually exclusive: stdin + file", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "env.json")
		if err := os.WriteFile(path, []byte(`{}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := freshAgentEnvSetCmd()
		_ = cmd.Flags().Set("custom-env-stdin", "true")
		_ = cmd.Flags().Set("custom-env-file", path)
		_, _, err := resolveCustomEnv(cmd)
		if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
			t.Fatalf("expected mutual-exclusion error, got %v", err)
		}
	})

	t.Run("file: missing path surfaces filesystem error", func(t *testing.T) {
		cmd := freshAgentEnvSetCmd()
		_ = cmd.Flags().Set("custom-env-file", filepath.Join(t.TempDir(), "does-not-exist.json"))
		_, _, err := resolveCustomEnv(cmd)
		if err == nil || !strings.Contains(err.Error(), "--custom-env-file") {
			t.Fatalf("expected --custom-env-file error, got %v", err)
		}
	})

	// Empty input on stdin/file almost always means an upstream failure
	// (missing file, set -o pipefail off, etc.), not a deliberate clear.
	// The resolver must reject it with a channel-specific error so the
	// secret map is never silently wiped.
	t.Run("stdin: empty input errors", func(t *testing.T) {
		cmd := freshAgentEnvSetCmd()
		_ = cmd.Flags().Set("custom-env-stdin", "true")
		cmd.SetIn(bytes.NewBufferString(""))
		_, _, err := resolveCustomEnv(cmd)
		if err == nil || !strings.Contains(err.Error(), "--custom-env-stdin") || !strings.Contains(err.Error(), "{}") {
			t.Fatalf("expected --custom-env-stdin empty-input error mentioning '{}', got %v", err)
		}
	})

	t.Run("stdin: whitespace-only input errors", func(t *testing.T) {
		cmd := freshAgentEnvSetCmd()
		_ = cmd.Flags().Set("custom-env-stdin", "true")
		cmd.SetIn(bytes.NewBufferString("   \n\t "))
		_, _, err := resolveCustomEnv(cmd)
		if err == nil || !strings.Contains(err.Error(), "--custom-env-stdin") {
			t.Fatalf("expected --custom-env-stdin empty-input error, got %v", err)
		}
	})

	t.Run("stdin: explicit {} still clears", func(t *testing.T) {
		cmd := freshAgentEnvSetCmd()
		_ = cmd.Flags().Set("custom-env-stdin", "true")
		cmd.SetIn(bytes.NewBufferString("{}"))
		got, ok, err := resolveCustomEnv(cmd)
		if err != nil || !ok {
			t.Fatalf("stdin {}: ok=%v err=%v", ok, err)
		}
		if !reflect.DeepEqual(got, map[string]string{}) {
			t.Fatalf("stdin {}: got %v, want empty map", got)
		}
	})

	t.Run("file: empty contents errors", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "empty.json")
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := freshAgentEnvSetCmd()
		_ = cmd.Flags().Set("custom-env-file", path)
		_, _, err := resolveCustomEnv(cmd)
		if err == nil || !strings.Contains(err.Error(), "--custom-env-file") || !strings.Contains(err.Error(), "{}") {
			t.Fatalf("expected --custom-env-file empty-contents error mentioning '{}', got %v", err)
		}
	})

	t.Run("file: empty path errors instead of being silently swallowed", func(t *testing.T) {
		cmd := freshAgentEnvSetCmd()
		// Mark the flag as Changed with an empty value — previously this
		// was swallowed by the && filePath != "" guard.
		_ = cmd.Flags().Set("custom-env-file", "")
		if !cmd.Flags().Changed("custom-env-file") {
			t.Fatal("setup: expected custom-env-file flag to be marked Changed")
		}
		_, _, err := resolveCustomEnv(cmd)
		if err == nil || !strings.Contains(err.Error(), "--custom-env-file") {
			t.Fatalf("expected --custom-env-file empty-path error, got %v", err)
		}
	})

	t.Run("file: explicit {} still clears", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "clear.json")
		if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := freshAgentEnvSetCmd()
		_ = cmd.Flags().Set("custom-env-file", path)
		got, ok, err := resolveCustomEnv(cmd)
		if err != nil || !ok {
			t.Fatalf("file {}: ok=%v err=%v", ok, err)
		}
		if !reflect.DeepEqual(got, map[string]string{}) {
			t.Fatalf("file {}: got %v, want empty map", got)
		}
	})
}

// freshMcpConfigCmd returns a standalone cobra.Command with the three
// --mcp-config* flags registered identically to `agent create` / `agent
// update`, so resolveMcpConfig-shaped tests can mutate flag state without
// leaking across subtests.
func freshMcpConfigCmd() *cobra.Command {
	c := &cobra.Command{Use: "x"}
	c.Flags().String("mcp-config", "", "")
	c.Flags().Bool("mcp-config-stdin", false, "")
	c.Flags().String("mcp-config-file", "", "")
	return c
}

func TestParseMcpConfig(t *testing.T) {
	cases := []struct {
		name    string
		raw     string
		want    string // expected raw JSON; ignored when wantErr
		wantErr bool
	}{
		{name: "object with servers", raw: `{"mcpServers":{"shortcut":{"command":"npx"}}}`, want: `{"mcpServers":{"shortcut":{"command":"npx"}}}`},
		{name: "explicit empty object is a valid empty set", raw: `{}`, want: `{}`},
		{name: "null clears", raw: `null`, want: `null`},
		{name: "null with surrounding whitespace clears", raw: "  null\n", want: `null`},
		{name: "empty string errors", raw: ``, wantErr: true},
		{name: "whitespace only errors", raw: `   `, wantErr: true},
		{name: "not JSON", raw: `command=npx`, wantErr: true},
		{name: "top-level array rejected", raw: `[{"a":1}]`, wantErr: true},
		{name: "top-level string rejected", raw: `"oops"`, wantErr: true},
		{name: "top-level number rejected", raw: `42`, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseMcpConfig(tc.raw)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("parseMcpConfig(%q): expected error, got nil (result=%s)", tc.raw, got)
				}
				if !strings.Contains(err.Error(), "--mcp-config") {
					t.Fatalf("parseMcpConfig(%q): error should mention --mcp-config, got %v", tc.raw, err)
				}
				return
			}
			if err != nil {
				t.Fatalf("parseMcpConfig(%q): unexpected error: %v", tc.raw, err)
			}
			if string(got) != tc.want {
				t.Fatalf("parseMcpConfig(%q) = %s, want %s", tc.raw, got, tc.want)
			}
		})
	}
}

// TestParseMcpConfigErrorSanitization mirrors the parseCustomEnv check:
// mcp_config carries secret material (MCP entries embed API tokens), so a
// json.Unmarshal failure must never echo fragments of the input.
func TestParseMcpConfigErrorSanitization(t *testing.T) {
	secretish := `{"mcpServers":{"x":{"env":{"TOKEN":verySensitiveValue}}}}` // invalid JSON, unquoted value
	_, err := parseMcpConfig(secretish)
	if err == nil {
		t.Fatal("expected parse error for invalid JSON")
	}
	msg := err.Error()
	for _, leak := range []string{"TOKEN", "verySensitiveValue", "mcpServers"} {
		if strings.Contains(msg, leak) {
			t.Fatalf("parseMcpConfig error leaked input fragment %q: %q", leak, msg)
		}
	}
}

// TestResolveMcpConfig exercises the input-channel resolver: inline flag,
// stdin, file, the `null` clear sentinel, mutual exclusion, and the
// "not supplied" path.
func TestResolveMcpConfig(t *testing.T) {
	t.Run("not supplied", func(t *testing.T) {
		cmd := freshMcpConfigCmd()
		got, ok, err := resolveMcpConfig(cmd)
		if err != nil || ok || got != nil {
			t.Fatalf("unset flags: got=%s ok=%v err=%v", got, ok, err)
		}
	})

	t.Run("inline object", func(t *testing.T) {
		cmd := freshMcpConfigCmd()
		if err := cmd.Flags().Set("mcp-config", `{"mcpServers":{}}`); err != nil {
			t.Fatal(err)
		}
		got, ok, err := resolveMcpConfig(cmd)
		if err != nil || !ok {
			t.Fatalf("inline: ok=%v err=%v", ok, err)
		}
		if string(got) != `{"mcpServers":{}}` {
			t.Fatalf("inline: got %s", got)
		}
	})

	t.Run("inline null clears", func(t *testing.T) {
		cmd := freshMcpConfigCmd()
		_ = cmd.Flags().Set("mcp-config", `null`)
		got, ok, err := resolveMcpConfig(cmd)
		if err != nil || !ok {
			t.Fatalf("null: ok=%v err=%v", ok, err)
		}
		if string(got) != `null` {
			t.Fatalf("null: got %s, want null", got)
		}
	})

	t.Run("stdin", func(t *testing.T) {
		cmd := freshMcpConfigCmd()
		_ = cmd.Flags().Set("mcp-config-stdin", "true")
		cmd.SetIn(bytes.NewBufferString(`{"mcpServers":{"a":{}}}`))
		got, ok, err := resolveMcpConfig(cmd)
		if err != nil || !ok {
			t.Fatalf("stdin: ok=%v err=%v", ok, err)
		}
		if string(got) != `{"mcpServers":{"a":{}}}` {
			t.Fatalf("stdin: got %s", got)
		}
	})

	t.Run("file", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "mcp.json")
		if err := os.WriteFile(path, []byte(`{"mcpServers":{"b":{}}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		cmd := freshMcpConfigCmd()
		_ = cmd.Flags().Set("mcp-config-file", path)
		got, ok, err := resolveMcpConfig(cmd)
		if err != nil || !ok {
			t.Fatalf("file: ok=%v err=%v", ok, err)
		}
		if string(got) != `{"mcpServers":{"b":{}}}` {
			t.Fatalf("file: got %s", got)
		}
	})

	t.Run("mutually exclusive: inline + stdin", func(t *testing.T) {
		cmd := freshMcpConfigCmd()
		_ = cmd.Flags().Set("mcp-config", `{}`)
		_ = cmd.Flags().Set("mcp-config-stdin", "true")
		_, _, err := resolveMcpConfig(cmd)
		if err == nil || !strings.Contains(err.Error(), "mutually exclusive") {
			t.Fatalf("expected mutual-exclusion error, got %v", err)
		}
	})

	// Empty stdin almost always means an upstream failure, not a deliberate
	// clear — it must error rather than silently wipe a secret-bearing field.
	t.Run("stdin: empty input errors", func(t *testing.T) {
		cmd := freshMcpConfigCmd()
		_ = cmd.Flags().Set("mcp-config-stdin", "true")
		cmd.SetIn(bytes.NewBufferString(""))
		_, _, err := resolveMcpConfig(cmd)
		if err == nil || !strings.Contains(err.Error(), "--mcp-config-stdin") || !strings.Contains(err.Error(), "null") {
			t.Fatalf("expected --mcp-config-stdin empty-input error mentioning 'null', got %v", err)
		}
	})

	t.Run("file: missing path surfaces filesystem error", func(t *testing.T) {
		cmd := freshMcpConfigCmd()
		_ = cmd.Flags().Set("mcp-config-file", filepath.Join(t.TempDir(), "nope.json"))
		_, _, err := resolveMcpConfig(cmd)
		if err == nil || !strings.Contains(err.Error(), "--mcp-config-file") {
			t.Fatalf("expected --mcp-config-file error, got %v", err)
		}
	})
}

func TestAgentSkillsAddCallsAdditiveEndpoint(t *testing.T) {
	var gotMethod string
	var gotPath string
	var gotBody map[string][]string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		json.NewEncoder(w).Encode([]map[string]any{
			{"id": "skill-a", "name": "Skill A", "description": ""},
			{"id": "skill-b", "name": "Skill B", "description": ""},
		})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := &cobra.Command{Use: "add"}
	cmd.Flags().StringSlice("skill-ids", nil, "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("profile", "", "")
	if err := cmd.Flags().Set("skill-ids", "skill-a,skill-b"); err != nil {
		t.Fatal(err)
	}

	if err := runAgentSkillsAdd(cmd, []string{"agent-123"}); err != nil {
		t.Fatalf("runAgentSkillsAdd: %v", err)
	}
	if gotMethod != http.MethodPost {
		t.Fatalf("method = %s, want POST", gotMethod)
	}
	if gotPath != "/api/agents/agent-123/skills/add" {
		t.Fatalf("path = %q, want additive endpoint", gotPath)
	}
	if !reflect.DeepEqual(gotBody["skill_ids"], []string{"skill-a", "skill-b"}) {
		t.Fatalf("skill_ids body = %v", gotBody["skill_ids"])
	}
}

func TestAgentSkillsAddRequiresSkillIDs(t *testing.T) {
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:0")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := &cobra.Command{Use: "add"}
	cmd.Flags().StringSlice("skill-ids", nil, "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("profile", "", "")

	err := runAgentSkillsAdd(cmd, []string{"agent-123"})
	if err == nil || !strings.Contains(err.Error(), "--skill-ids is required") {
		t.Fatalf("expected required --skill-ids error, got %v", err)
	}
}

func TestAgentSkillsRemoveCallsPerSkillDeleteEndpoint(t *testing.T) {
	var gotMethods []string
	var gotPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethods = append(gotMethods, r.Method)
		gotPaths = append(gotPaths, r.URL.Path)
		// The server answers each DELETE with the remaining assignments.
		remaining := []map[string]any{
			{"id": "skill-b", "name": "Skill B", "description": ""},
			{"id": "skill-c", "name": "Skill C", "description": ""},
		}
		if len(gotPaths) == 2 {
			remaining = remaining[1:]
		}
		json.NewEncoder(w).Encode(remaining)
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := &cobra.Command{Use: "remove"}
	cmd.Flags().StringSlice("skill-ids", nil, "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("profile", "", "")
	if err := cmd.Flags().Set("skill-ids", "skill-a, ,skill-b"); err != nil {
		t.Fatal(err)
	}

	out, err := captureStdout(t, func() error {
		return runAgentSkillsRemove(cmd, []string{"agent-123"})
	})
	if err != nil {
		t.Fatalf("runAgentSkillsRemove: %v", err)
	}
	if !reflect.DeepEqual(gotMethods, []string{http.MethodDelete, http.MethodDelete}) {
		t.Fatalf("methods = %v, want two DELETEs", gotMethods)
	}
	wantPaths := []string{
		"/api/agents/agent-123/skills/skill-a",
		"/api/agents/agent-123/skills/skill-b",
	}
	if !reflect.DeepEqual(gotPaths, wantPaths) {
		t.Fatalf("paths = %v, want %v", gotPaths, wantPaths)
	}
	var printed []map[string]any
	if err := json.Unmarshal([]byte(out), &printed); err != nil {
		t.Fatalf("decode output %q: %v", out, err)
	}
	if len(printed) != 1 || printed[0]["id"] != "skill-c" {
		t.Fatalf("output = %v, want the list after the last removal", printed)
	}
}

func TestAgentSkillsRemoveStopsOnError(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(http.StatusForbidden)
		json.NewEncoder(w).Encode(map[string]string{"error": "forbidden"})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := &cobra.Command{Use: "remove"}
	cmd.Flags().StringSlice("skill-ids", nil, "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("profile", "", "")
	if err := cmd.Flags().Set("skill-ids", "skill-a,skill-b"); err != nil {
		t.Fatal(err)
	}

	err := runAgentSkillsRemove(cmd, []string{"agent-123"})
	if err == nil || !strings.Contains(err.Error(), "remove skill skill-a from agent") {
		t.Fatalf("expected error naming skill-a, got %v", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1 (stop at the first failure)", calls)
	}
}

// TestAgentSkillsRemoveErrorNamesFailedSkill pins what a user sees by default
// when a later skill fails: FormatError rebuilds the message from the typed
// HTTP error, so the failing skill and the already-removed ones must survive
// that, along with the server's own refusal text and the exit code.
func TestAgentSkillsRemoveErrorNamesFailedSkill(t *testing.T) {
	var gotPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPaths = append(gotPaths, r.URL.Path)
		if strings.HasSuffix(r.URL.Path, "/skill-b") {
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "invalid skill_id"})
			return
		}
		json.NewEncoder(w).Encode([]map[string]any{})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("LC_ALL", "en_US.UTF-8")
	t.Setenv("MULTICA_DEBUG", "")

	cmd := &cobra.Command{Use: "remove"}
	cmd.Flags().StringSlice("skill-ids", nil, "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("profile", "", "")
	if err := cmd.Flags().Set("skill-ids", "skill-a,skill-b,skill-c"); err != nil {
		t.Fatal(err)
	}

	err := runAgentSkillsRemove(cmd, []string{"agent-123"})
	if err == nil {
		t.Fatal("expected an error for skill-b")
	}
	wantPaths := []string{
		"/api/agents/agent-123/skills/skill-a",
		"/api/agents/agent-123/skills/skill-b",
	}
	if !reflect.DeepEqual(gotPaths, wantPaths) {
		t.Fatalf("paths = %v, want %v (skill-c must not be requested)", gotPaths, wantPaths)
	}
	msg := cli.FormatError(err, false)
	for _, want := range []string{"skill-b", "invalid skill_id", "skill-a", "Already processed", "multica agent skills list agent-123"} {
		if !strings.Contains(msg, want) {
			t.Errorf("FormatError output %q does not contain %q", msg, want)
		}
	}
	if got, want := cli.ExitCodeFor(err), cli.ExitCodeFor(&cli.HTTPError{StatusCode: http.StatusBadRequest}); got != want {
		t.Errorf("exit code = %d, want %d (same as the underlying 400)", got, want)
	}
}

// TestAgentSkillsRemoveRejectedTaskTokenSaysStop pins that a rejected task
// token keeps the "Stop here: do not retry" copy (GH #7522) as the last word:
// the failed skill and earlier progress are still named, but there is no
// suggestion to check the list and retry.
func TestAgentSkillsRemoveRejectedTaskTokenSaysStop(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if calls == 2 {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": "unauthorized"})
			return
		}
		json.NewEncoder(w).Encode([]map[string]any{})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "mat_task-token")
	t.Setenv("LC_ALL", "en_US.UTF-8")
	t.Setenv("MULTICA_DEBUG", "")

	cmd := &cobra.Command{Use: "remove"}
	cmd.Flags().StringSlice("skill-ids", nil, "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("profile", "", "")
	if err := cmd.Flags().Set("skill-ids", "skill-a,skill-b,skill-c"); err != nil {
		t.Fatal(err)
	}

	err := runAgentSkillsRemove(cmd, []string{"agent-123"})
	if err == nil {
		t.Fatal("expected an error for skill-b")
	}
	if calls != 2 {
		t.Fatalf("calls = %d, want 2 (skill-c must not be requested)", calls)
	}
	msg := cli.FormatError(err, false)
	for _, want := range []string{"skill-b", "skill-a", "Stop here"} {
		if !strings.Contains(msg, want) {
			t.Errorf("FormatError output %q does not contain %q", msg, want)
		}
	}
	if strings.Contains(msg, "skills list") || strings.Contains(msg, "retrying") {
		t.Errorf("FormatError output %q must not suggest checking and retrying after a rejected task token", msg)
	}
	if got := cli.ExitCodeFor(err); got != cli.ExitAuth {
		t.Errorf("exit code = %d, want %d", got, cli.ExitAuth)
	}
}

func TestAgentSkillsRemoveRequiresSkillIDs(t *testing.T) {
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:0")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	for _, tc := range []struct {
		name  string
		set   bool
		value string
		want  string
	}{
		{name: "flag missing", want: "--skill-ids is required"},
		{name: "flag empty", set: true, value: " , ", want: "at least one skill ID"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := &cobra.Command{Use: "remove"}
			cmd.Flags().StringSlice("skill-ids", nil, "")
			cmd.Flags().String("output", "json", "")
			cmd.Flags().String("profile", "", "")
			if tc.set {
				if err := cmd.Flags().Set("skill-ids", tc.value); err != nil {
					t.Fatal(err)
				}
			}
			err := runAgentSkillsRemove(cmd, []string{"agent-123"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q error, got %v", tc.want, err)
			}
		})
	}
}

// TestAgentAvatarHappyPath verifies the full flow: agent pre-check, file upload,
// and avatar update all succeed.
func TestAgentAvatarHappyPath(t *testing.T) {
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "avatar.png")
	if err := os.WriteFile(pngPath, []byte("fake-png-data"), 0o644); err != nil {
		t.Fatalf("write test png: %v", err)
	}

	var gotPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPaths = append(gotPaths, r.URL.Path)
		switch r.URL.Path {
		case "/api/agents/agent-123":
			if r.Method == http.MethodGet {
				json.NewEncoder(w).Encode(map[string]any{
					"id":   "agent-123",
					"name": "TestAgent",
				})
			} else if r.Method == http.MethodPut {
				var body map[string]any
				json.NewDecoder(r.Body).Decode(&body)
				if body["avatar_url"] != "https://cdn.example.com/avatars/agent-123.png" {
					t.Errorf("unexpected avatar_url: %v", body["avatar_url"])
				}
				json.NewEncoder(w).Encode(map[string]any{
					"id":         "agent-123",
					"name":       "TestAgent",
					"avatar_url": "https://cdn.example.com/avatars/agent-123.png",
				})
			} else {
				t.Errorf("unexpected method: %s", r.Method)
			}
		case "/api/upload-file":
			if r.Method != http.MethodPost {
				t.Errorf("expected POST, got %s", r.Method)
			}
			json.NewEncoder(w).Encode(map[string]any{
				"id":  "att-456",
				"url": "https://cdn.example.com/avatars/agent-123.png",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := &cobra.Command{Use: "avatar"}
	cmd.Flags().String("file", "", "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("profile", "", "")
	if err := cmd.Flags().Set("file", pngPath); err != nil {
		t.Fatal(err)
	}

	if err := runAgentAvatar(cmd, []string{"agent-123"}); err != nil {
		t.Fatalf("runAgentAvatar: %v", err)
	}

	if len(gotPaths) != 3 {
		t.Fatalf("expected 3 API calls, got %d: %v", len(gotPaths), gotPaths)
	}
}

// TestAgentAvatarUnsupportedFormat rejects files with unsupported extensions.
func TestAgentAvatarUnsupportedFormat(t *testing.T) {
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:0")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	dir := t.TempDir()
	txtPath := filepath.Join(dir, "avatar.txt")
	if err := os.WriteFile(txtPath, []byte("not an image"), 0o644); err != nil {
		t.Fatalf("write test txt: %v", err)
	}

	cmd := &cobra.Command{Use: "avatar"}
	cmd.Flags().String("file", "", "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("profile", "", "")
	if err := cmd.Flags().Set("file", txtPath); err != nil {
		t.Fatal(err)
	}

	err := runAgentAvatar(cmd, []string{"agent-123"})
	if err == nil {
		t.Fatal("expected error for unsupported format, got nil")
	}
	if !strings.Contains(err.Error(), "unsupported file format") {
		t.Fatalf("expected 'unsupported file format' error, got: %v", err)
	}
}

// TestAgentAvatarOversizedFile rejects files larger than 5MB.
func TestAgentAvatarOversizedFile(t *testing.T) {
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:0")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	dir := t.TempDir()
	bigPath := filepath.Join(dir, "big.png")
	// Write slightly more than 5MB.
	if err := os.WriteFile(bigPath, make([]byte, 5<<20+1), 0o644); err != nil {
		t.Fatalf("write test file: %v", err)
	}

	cmd := &cobra.Command{Use: "avatar"}
	cmd.Flags().String("file", "", "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("profile", "", "")
	if err := cmd.Flags().Set("file", bigPath); err != nil {
		t.Fatal(err)
	}

	err := runAgentAvatar(cmd, []string{"agent-123"})
	if err == nil {
		t.Fatal("expected error for oversized file, got nil")
	}
	if !strings.Contains(err.Error(), "file too large") {
		t.Fatalf("expected 'file too large' error, got: %v", err)
	}
}

// TestAgentAvatarMissingAgent returns 404 when the agent does not exist.
func TestAgentAvatarMissingAgent(t *testing.T) {
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "avatar.png")
	if err := os.WriteFile(pngPath, []byte("fake-png-data"), 0o644); err != nil {
		t.Fatalf("write test png: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/agents/missing-agent" {
			w.WriteHeader(http.StatusNotFound)
			io.WriteString(w, "agent not found")
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := &cobra.Command{Use: "avatar"}
	cmd.Flags().String("file", "", "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("profile", "", "")
	if err := cmd.Flags().Set("file", pngPath); err != nil {
		t.Fatal(err)
	}

	err := runAgentAvatar(cmd, []string{"missing-agent"})
	if err == nil {
		t.Fatal("expected error for missing agent, got nil")
	}
	if !strings.Contains(err.Error(), "get agent") {
		t.Fatalf("expected 'get agent' error, got: %v", err)
	}
}

// TestAgentAvatarUploadFailure handles upload endpoint returning an error.
func TestAgentAvatarUploadFailure(t *testing.T) {
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "avatar.png")
	if err := os.WriteFile(pngPath, []byte("fake-png-data"), 0o644); err != nil {
		t.Fatalf("write test png: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/agents/agent-123":
			json.NewEncoder(w).Encode(map[string]any{"id": "agent-123", "name": "TestAgent"})
		case "/api/upload-file":
			w.WriteHeader(http.StatusInternalServerError)
			io.WriteString(w, "upload failed")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := &cobra.Command{Use: "avatar"}
	cmd.Flags().String("file", "", "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("profile", "", "")
	if err := cmd.Flags().Set("file", pngPath); err != nil {
		t.Fatal(err)
	}

	err := runAgentAvatar(cmd, []string{"agent-123"})
	if err == nil {
		t.Fatal("expected error for upload failure, got nil")
	}
	if !strings.Contains(err.Error(), "upload avatar") {
		t.Fatalf("expected 'upload avatar' error, got: %v", err)
	}
}

// TestAgentAvatarUpdateFailure handles the PUT update endpoint returning an error.
func TestAgentAvatarUpdateFailure(t *testing.T) {
	dir := t.TempDir()
	pngPath := filepath.Join(dir, "avatar.png")
	if err := os.WriteFile(pngPath, []byte("fake-png-data"), 0o644); err != nil {
		t.Fatalf("write test png: %v", err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/agents/agent-123":
			if r.Method == http.MethodPut {
				w.WriteHeader(http.StatusForbidden)
				io.WriteString(w, "forbidden")
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"id": "agent-123", "name": "TestAgent"})
		case "/api/upload-file":
			json.NewEncoder(w).Encode(map[string]any{
				"id":  "att-456",
				"url": "https://cdn.example.com/avatars/agent-123.png",
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := &cobra.Command{Use: "avatar"}
	cmd.Flags().String("file", "", "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("profile", "", "")
	if err := cmd.Flags().Set("file", pngPath); err != nil {
		t.Fatal(err)
	}

	err := runAgentAvatar(cmd, []string{"agent-123"})
	if err == nil {
		t.Fatal("expected error for update failure, got nil")
	}
	if !strings.Contains(err.Error(), "update agent avatar") {
		t.Fatalf("expected 'update agent avatar' error, got: %v", err)
	}
}

// TestAgentAvatarMissingFileFlag rejects when --file is not provided.
func TestAgentAvatarMissingFileFlag(t *testing.T) {
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:0")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := &cobra.Command{Use: "avatar"}
	cmd.Flags().String("file", "", "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("profile", "", "")

	err := runAgentAvatar(cmd, []string{"agent-123"})
	if err == nil {
		t.Fatal("expected error when --file is missing, got nil")
	}
	if !strings.Contains(err.Error(), "--file is required") {
		t.Fatalf("expected '--file is required' error, got: %v", err)
	}
}

// TestAgentAvatarNonexistentFile rejects when the file path does not exist.
func TestAgentAvatarNonexistentFile(t *testing.T) {
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:0")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := &cobra.Command{Use: "avatar"}
	cmd.Flags().String("file", "", "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("profile", "", "")
	if err := cmd.Flags().Set("file", filepath.Join(t.TempDir(), "does-not-exist.png")); err != nil {
		t.Fatal(err)
	}

	err := runAgentAvatar(cmd, []string{"agent-123"})
	if err == nil {
		t.Fatal("expected error for non-existent file, got nil")
	}
	if !strings.Contains(err.Error(), "file not found") {
		t.Fatalf("expected 'file not found' error, got: %v", err)
	}
}

// TestAgentAvatarSizeBoundary verifies that exactly 5MB passes and 5MB+1 fails.
func TestAgentAvatarSizeBoundary(t *testing.T) {
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:0")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	t.Run("exactly 5MB passes", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "ok.png")
		if err := os.WriteFile(path, make([]byte, 5<<20), 0o644); err != nil {
			t.Fatalf("write test file: %v", err)
		}

		// The command will fail later because no server is running, but
		// the size validation itself should pass.
		cmd := &cobra.Command{Use: "avatar"}
		cmd.Flags().String("file", "", "")
		cmd.Flags().String("output", "json", "")
		cmd.Flags().String("profile", "", "")
		if err := cmd.Flags().Set("file", path); err != nil {
			t.Fatal(err)
		}

		err := runAgentAvatar(cmd, []string{"agent-123"})
		// We expect an error from the network call, not from size validation.
		if err != nil && strings.Contains(err.Error(), "file too large") {
			t.Fatalf("size validation should pass for exactly-5MB file, got: %v", err)
		}
	})

	t.Run("5MB plus one byte is rejected", func(t *testing.T) {
		dir := t.TempDir()
		path := filepath.Join(dir, "big.png")
		if err := os.WriteFile(path, make([]byte, 5<<20+1), 0o644); err != nil {
			t.Fatalf("write test file: %v", err)
		}

		cmd := &cobra.Command{Use: "avatar"}
		cmd.Flags().String("file", "", "")
		cmd.Flags().String("output", "json", "")
		cmd.Flags().String("profile", "", "")
		if err := cmd.Flags().Set("file", path); err != nil {
			t.Fatal(err)
		}

		err := runAgentAvatar(cmd, []string{"agent-123"})
		if err == nil {
			t.Fatal("expected error for 5MB+1 file, got nil")
		}
		if !strings.Contains(err.Error(), "file too large") {
			t.Fatalf("expected 'file too large' error, got: %v", err)
		}
	})
}

// TestAgentAvatarCaseInsensitiveExtension verifies uppercase extensions are accepted.
func TestAgentAvatarCaseInsensitiveExtension(t *testing.T) {
	t.Setenv("MULTICA_SERVER_URL", "http://127.0.0.1:0")
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	for _, ext := range []string{"avatar.PNG", "avatar.JPG", "avatar.JPEG", "avatar.GIF", "avatar.WEBP"} {
		t.Run(ext, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, ext)
			if err := os.WriteFile(path, []byte("fake"), 0o644); err != nil {
				t.Fatalf("write test file: %v", err)
			}

			cmd := &cobra.Command{Use: "avatar"}
			cmd.Flags().String("file", "", "")
			cmd.Flags().String("output", "json", "")
			cmd.Flags().String("profile", "", "")
			if err := cmd.Flags().Set("file", path); err != nil {
				t.Fatal(err)
			}

			err := runAgentAvatar(cmd, []string{"agent-123"})
			// We expect an error from the network call, not from extension validation.
			if err != nil && strings.Contains(err.Error(), "unsupported file format") {
				t.Fatalf("extension validation should pass for %s, got: %v", ext, err)
			}
		})
	}
}

// TestAgentGetTableIncludesAvatarURL verifies the table output includes AVATAR_URL.
func TestAgentGetTableIncludesAvatarURL(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/agents/agent-123" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		json.NewEncoder(w).Encode(map[string]any{
			"id":           "agent-123",
			"name":         "TestAgent",
			"status":       "active",
			"runtime_mode": "cloud",
			"visibility":   "workspace",
			"avatar_url":   "https://cdn.example.com/avatar.png",
			"description":  "A test agent",
		})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")

	cmd := &cobra.Command{Use: "get"}
	cmd.Flags().String("output", "table", "")
	cmd.Flags().String("profile", "", "")

	// Capture stdout.
	old := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	drainCh := make(chan []byte, 1)
	go func() { b, _ := io.ReadAll(r); drainCh <- b }()

	err := runAgentGet(cmd, []string{"agent-123"})

	w.Close()
	os.Stdout = old
	out := <-drainCh

	if err != nil {
		t.Fatalf("runAgentGet: %v", err)
	}
	if !strings.Contains(string(out), "AVATAR_URL") {
		t.Fatalf("table output missing AVATAR_URL header: %s", string(out))
	}
	if !strings.Contains(string(out), "https://cdn.example.com/avatar.png") {
		t.Fatalf("table output missing avatar_url value: %s", string(out))
	}
}

// TestAgentCreateSendsThinkingLevel verifies `agent create --thinking-level`
// puts the value on the top-level `thinking_level` key of the POST body —
// the same field the web inspector and HTTP API already accept. The value is
// passed through verbatim; provider-level validation is the server's job
// (IsKnownThinkingValue), exactly as `--model` defers model validation.
func TestAgentCreateSendsThinkingLevel(t *testing.T) {
	var gotMethod, gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		json.NewEncoder(w).Encode(map[string]any{"id": "agent-123", "name": "TestAgent", "thinking_level": "high"})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")

	cmd := &cobra.Command{Use: "create"}
	cmd.Flags().String("name", "", "")
	cmd.Flags().String("runtime-id", "", "")
	cmd.Flags().String("description", "", "")
	cmd.Flags().String("instructions", "", "")
	cmd.Flags().String("thinking-level", "", "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("profile", "", "")
	_ = cmd.Flags().Set("name", "TestAgent")
	_ = cmd.Flags().Set("runtime-id", "runtime-1")
	_ = cmd.Flags().Set("thinking-level", "high")

	if err := runAgentCreate(cmd, nil); err != nil {
		t.Fatalf("runAgentCreate: %v", err)
	}
	if gotMethod != http.MethodPost {
		t.Fatalf("method = %s, want POST", gotMethod)
	}
	if gotPath != "/api/agents" {
		t.Fatalf("path = %q, want /api/agents", gotPath)
	}
	if gotBody["thinking_level"] != "high" {
		t.Fatalf("thinking_level body = %v, want high", gotBody["thinking_level"])
	}
}

// TestAgentCreateOmitsThinkingLevelWhenUnset guards the Changed-gated send:
// an unset --thinking-level must not appear in the body at all, so the server
// applies its default instead of receiving an explicit empty string.
func TestAgentCreateOmitsThinkingLevelWhenUnset(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		json.NewEncoder(w).Encode(map[string]any{"id": "agent-123", "name": "TestAgent"})
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")

	cmd := &cobra.Command{Use: "create"}
	cmd.Flags().String("name", "", "")
	cmd.Flags().String("runtime-id", "", "")
	cmd.Flags().String("thinking-level", "", "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("profile", "", "")
	_ = cmd.Flags().Set("name", "TestAgent")
	_ = cmd.Flags().Set("runtime-id", "runtime-1")

	if err := runAgentCreate(cmd, nil); err != nil {
		t.Fatalf("runAgentCreate: %v", err)
	}
	if _, ok := gotBody["thinking_level"]; ok {
		t.Fatalf("unset --thinking-level must be omitted from the body; got %v", gotBody)
	}
}

// TestAgentUpdateSendsThinkingLevel covers both update modes that mirror
// --model: setting an explicit level, and passing an empty string to clear
// back to the runtime default. In both cases the key must be present in the
// PUT body — the server reads it as a tri-state pointer (omitted = no change,
// "" = clear, value = set), so the CLI's only job is to send the key when the
// flag was provided.
func TestAgentUpdateSendsThinkingLevel(t *testing.T) {
	cases := []struct {
		name  string
		value string
	}{
		{"set explicit level", "xhigh"},
		{"empty string clears", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotMethod, gotPath string
			var gotBody map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotMethod = r.Method
				gotPath = r.URL.Path
				if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
					t.Errorf("decode request body: %v", err)
				}
				json.NewEncoder(w).Encode(map[string]any{"id": "agent-123", "name": "TestAgent", "thinking_level": tc.value})
			}))
			defer srv.Close()

			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
			t.Setenv("MULTICA_TOKEN", "test-token")
			t.Setenv("MULTICA_AGENT_ID", "")
			t.Setenv("MULTICA_TASK_ID", "")

			cmd := &cobra.Command{Use: "update"}
			cmd.Flags().String("thinking-level", "", "")
			cmd.Flags().String("output", "json", "")
			cmd.Flags().String("profile", "", "")
			if err := cmd.Flags().Set("thinking-level", tc.value); err != nil {
				t.Fatal(err)
			}

			if err := runAgentUpdate(cmd, []string{"agent-123"}); err != nil {
				t.Fatalf("runAgentUpdate: %v", err)
			}
			if gotMethod != http.MethodPut {
				t.Fatalf("method = %s, want PUT", gotMethod)
			}
			if gotPath != "/api/agents/agent-123" {
				t.Fatalf("path = %q, want /api/agents/agent-123", gotPath)
			}
			v, ok := gotBody["thinking_level"]
			if !ok {
				t.Fatalf("body missing thinking_level key; got %v", gotBody)
			}
			if v != tc.value {
				t.Fatalf("thinking_level body = %v, want %q", v, tc.value)
			}
		})
	}
}

func TestAgentServiceTierFlagsAndBodies(t *testing.T) {
	if agentCreateCmd.Flag("service-tier") == nil {
		t.Error("agent create must expose --service-tier")
	}
	if agentUpdateCmd.Flag("service-tier") == nil {
		t.Error("agent update must expose --service-tier")
	}
	for name, usage := range map[string]string{
		"create": agentCreateCmd.Flag("service-tier").Usage,
		"update": agentUpdateCmd.Flag("service-tier").Usage,
	} {
		for _, contract := range []string{"empty", "default", "Standard", "priority", "Fast"} {
			if !strings.Contains(usage, contract) {
				t.Errorf("agent %s --service-tier help = %q, want three-state contract to mention %q", name, usage, contract)
			}
		}
	}

	t.Run("create sends catalog id", func(t *testing.T) {
		var gotBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
				t.Errorf("decode request body: %v", err)
			}
			json.NewEncoder(w).Encode(map[string]any{"id": "agent-123"})
		}))
		defer srv.Close()
		t.Setenv("MULTICA_SERVER_URL", srv.URL)
		t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
		t.Setenv("MULTICA_TOKEN", "test-token")
		t.Setenv("MULTICA_AGENT_ID", "")
		t.Setenv("MULTICA_TASK_ID", "")

		cmd := &cobra.Command{Use: "create"}
		cmd.Flags().String("name", "", "")
		cmd.Flags().String("runtime-id", "", "")
		cmd.Flags().String("service-tier", "", "")
		cmd.Flags().String("output", "json", "")
		cmd.Flags().String("profile", "", "")
		_ = cmd.Flags().Set("name", "FastAgent")
		_ = cmd.Flags().Set("runtime-id", "runtime-1")
		_ = cmd.Flags().Set("service-tier", "priority")

		if err := runAgentCreate(cmd, nil); err != nil {
			t.Fatalf("runAgentCreate: %v", err)
		}
		if gotBody["service_tier"] != "priority" {
			t.Fatalf("service_tier body = %v, want priority", gotBody["service_tier"])
		}
	})

	t.Run("update sends explicit clear", func(t *testing.T) {
		var gotBody map[string]any
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
				t.Errorf("decode request body: %v", err)
			}
			json.NewEncoder(w).Encode(map[string]any{"id": "agent-123"})
		}))
		defer srv.Close()
		t.Setenv("MULTICA_SERVER_URL", srv.URL)
		t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
		t.Setenv("MULTICA_TOKEN", "test-token")
		t.Setenv("MULTICA_AGENT_ID", "")
		t.Setenv("MULTICA_TASK_ID", "")

		cmd := &cobra.Command{Use: "update"}
		cmd.Flags().String("service-tier", "", "")
		cmd.Flags().String("output", "json", "")
		cmd.Flags().String("profile", "", "")
		if err := cmd.Flags().Set("service-tier", ""); err != nil {
			t.Fatal(err)
		}

		if err := runAgentUpdate(cmd, []string{"agent-123"}); err != nil {
			t.Fatalf("runAgentUpdate: %v", err)
		}
		if value, ok := gotBody["service_tier"]; !ok || value != "" {
			t.Fatalf("service_tier clear body = %v (exists=%v), want empty string", value, ok)
		}
	})
}

// TestAgentCreateThinkingLevelServerRejectionSurfaces proves the CLI does not
// own thinking-level validation: a runtime whose provider has no thinking
// concept (or an unknown literal) is rejected server-side with a 400, and that
// message must reach the user rather than being swallowed. This is why the CLI
// can stay a thin pass-through — the server already owns the (provider, model)
// catalog (server/pkg/agent/thinking.go).
func TestAgentCreateThinkingLevelServerRejectionSurfaces(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		io.WriteString(w, `{"error":"thinking_level \"max\" is not a recognised value for runtime \"gemini\""}`)
	}))
	defer srv.Close()

	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")

	cmd := &cobra.Command{Use: "create"}
	cmd.Flags().String("name", "", "")
	cmd.Flags().String("runtime-id", "", "")
	cmd.Flags().String("thinking-level", "", "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("profile", "", "")
	_ = cmd.Flags().Set("name", "TestAgent")
	_ = cmd.Flags().Set("runtime-id", "runtime-gemini")
	_ = cmd.Flags().Set("thinking-level", "max")

	err := runAgentCreate(cmd, nil)
	if err == nil {
		t.Fatal("expected error when server rejects thinking_level, got nil")
	}
	if !strings.Contains(err.Error(), "not a recognised value for runtime") {
		t.Fatalf("server thinking_level rejection should surface to the user; got: %v", err)
	}
}

func TestAgentCreateSendsConversationStarters(t *testing.T) {
	var gotMethod, gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotMethod = r.Method
		gotPath = r.URL.Path
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		json.NewEncoder(w).Encode(map[string]any{"id": "agent-123", "name": "TestAgent"})
	}))
	defer srv.Close()

	t.Chdir(t.TempDir())
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")

	cmd := &cobra.Command{Use: "create"}
	cmd.Flags().String("name", "", "")
	cmd.Flags().String("runtime-id", "", "")
	cmd.Flags().String("conversation-starters", "", "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("profile", "", "")
	_ = cmd.Flags().Set("name", "TestAgent")
	_ = cmd.Flags().Set("runtime-id", "runtime-1")
	_ = cmd.Flags().Set("conversation-starters", `[{"label":"Review a PR","prompt":"Review the open pull request."}]`)

	if err := runAgentCreate(cmd, nil); err != nil {
		t.Fatalf("runAgentCreate: %v", err)
	}
	if gotMethod != http.MethodPost {
		t.Fatalf("method = %s, want POST", gotMethod)
	}
	if gotPath != "/api/agents" {
		t.Fatalf("path = %q, want /api/agents", gotPath)
	}
	got, ok := gotBody["conversation_starters"].([]any)
	if !ok {
		t.Fatalf("conversation_starters body = %v, want array", gotBody["conversation_starters"])
	}
	if !reflect.DeepEqual(got, []any{
		map[string]any{"label": "Review a PR", "prompt": "Review the open pull request."},
	}) {
		t.Fatalf("conversation_starters body = %v", got)
	}
}

func TestAgentCreateOmitsConversationStartersWhenUnset(t *testing.T) {
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
			t.Errorf("decode request body: %v", err)
		}
		json.NewEncoder(w).Encode(map[string]any{"id": "agent-123", "name": "TestAgent"})
	}))
	defer srv.Close()

	t.Chdir(t.TempDir())
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")

	cmd := &cobra.Command{Use: "create"}
	cmd.Flags().String("name", "", "")
	cmd.Flags().String("runtime-id", "", "")
	cmd.Flags().String("conversation-starters", "", "")
	cmd.Flags().String("output", "json", "")
	cmd.Flags().String("profile", "", "")
	_ = cmd.Flags().Set("name", "TestAgent")
	_ = cmd.Flags().Set("runtime-id", "runtime-1")

	if err := runAgentCreate(cmd, nil); err != nil {
		t.Fatalf("runAgentCreate: %v", err)
	}
	if _, ok := gotBody["conversation_starters"]; ok {
		t.Fatalf("unset --conversation-starters must be omitted from the body; got %v", gotBody)
	}
}

func TestAgentUpdateSendsConversationStarters(t *testing.T) {
	cases := []struct {
		name  string
		value string
		want  []any
	}{
		{
			name:  "set explicit starters",
			value: `[{"label":"Review a PR","prompt":"Review the open pull request."}]`,
			want: []any{
				map[string]any{"label": "Review a PR", "prompt": "Review the open pull request."},
			},
		},
		{"empty array clears", "[]", []any{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var gotMethod, gotPath string
			var gotBody map[string]any
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotMethod = r.Method
				gotPath = r.URL.Path
				if err := json.NewDecoder(r.Body).Decode(&gotBody); err != nil {
					t.Errorf("decode request body: %v", err)
				}
				json.NewEncoder(w).Encode(map[string]any{"id": "agent-123", "name": "TestAgent"})
			}))
			defer srv.Close()

			t.Chdir(t.TempDir())
			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
			t.Setenv("MULTICA_TOKEN", "test-token")
			t.Setenv("MULTICA_AGENT_ID", "")
			t.Setenv("MULTICA_TASK_ID", "")

			cmd := &cobra.Command{Use: "update"}
			cmd.Flags().String("conversation-starters", "", "")
			cmd.Flags().String("output", "json", "")
			cmd.Flags().String("profile", "", "")
			if err := cmd.Flags().Set("conversation-starters", tc.value); err != nil {
				t.Fatal(err)
			}

			if err := runAgentUpdate(cmd, []string{"agent-123"}); err != nil {
				t.Fatalf("runAgentUpdate: %v", err)
			}
			if gotMethod != http.MethodPut {
				t.Fatalf("method = %s, want PUT", gotMethod)
			}
			if gotPath != "/api/agents/agent-123" {
				t.Fatalf("path = %q, want /api/agents/agent-123", gotPath)
			}
			got, ok := gotBody["conversation_starters"].([]any)
			if !ok {
				t.Fatalf("body missing conversation_starters array; got %v", gotBody)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("conversation_starters body = %#v, want %#v", got, tc.want)
			}
		})
	}
}

func TestAgentCreateAndUpdateExposeConversationStartersFlag(t *testing.T) {
	if agentCreateCmd.Flag("conversation-starters") == nil {
		t.Error("agent create must expose --conversation-starters")
	}
	if agentUpdateCmd.Flag("conversation-starters") == nil {
		t.Error("agent update must expose --conversation-starters")
	}
	for name, usage := range map[string]string{
		"create": agentCreateCmd.Flag("conversation-starters").Usage,
		"update": agentUpdateCmd.Flag("conversation-starters").Usage,
	} {
		for _, contract := range []string{`{"label","prompt"}`, "3"} {
			if !strings.Contains(usage, contract) {
				t.Errorf("agent %s --conversation-starters help = %q, want %q", name, usage, contract)
			}
		}
	}
	if !strings.Contains(agentUpdateCmd.Flag("conversation-starters").Usage, "[]") {
		t.Errorf("agent update --conversation-starters help must mention [] to clear; got %q", agentUpdateCmd.Flag("conversation-starters").Usage)
	}
}

func TestParseConversationStarters(t *testing.T) {
	t.Run("empty array", func(t *testing.T) {
		got, err := parseConversationStarters("[]")
		if err != nil {
			t.Fatalf("parseConversationStarters([]): %v", err)
		}
		if got == nil || len(got) != 0 {
			t.Fatalf("got %#v, want empty non-nil slice", got)
		}
	})
	t.Run("rejects null", func(t *testing.T) {
		_, err := parseConversationStarters("null")
		if err == nil || !strings.Contains(err.Error(), "[]") {
			t.Fatalf("expected []-to-clear error, got %v", err)
		}
	})
	t.Run("rejects more than three", func(t *testing.T) {
		_, err := parseConversationStarters(`[{"label":"a","prompt":"a"},{"label":"b","prompt":"b"},{"label":"c","prompt":"c"},{"label":"d","prompt":"d"}]`)
		if err == nil || !strings.Contains(err.Error(), "at most 3") {
			t.Fatalf("expected max-3 error, got %v", err)
		}
	})
	t.Run("rejects object", func(t *testing.T) {
		_, err := parseConversationStarters(`{"label":"a","prompt":"a"}`)
		if err == nil || !strings.Contains(err.Error(), "JSON array") {
			t.Fatalf("expected array error, got %v", err)
		}
	})
}

// New instructions that a person still has to confirm must not read as saved.
func TestAgentUpdateSaysWhenInstructionsWaitForConfirmation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		json.NewEncoder(w).Encode(map[string]any{"status": "waiting_for_confirmation", "message": "Not in effect yet.", "agent_id": "agent-123"})
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)
	t.Setenv("MULTICA_WORKSPACE_ID", "ws-1")
	t.Setenv("MULTICA_TOKEN", "test-token")
	t.Setenv("MULTICA_AGENT_ID", "")
	t.Setenv("MULTICA_TASK_ID", "")

	for _, output := range []string{"json", "table"} {
		cmd := &cobra.Command{Use: "update"}
		cmd.Flags().String("name", "", "")
		cmd.Flags().String("output", output, "")
		cmd.Flags().String("profile", "", "")
		if err := cmd.Flags().Set("name", "x"); err != nil {
			t.Fatal(err)
		}
		out, err := captureStdout(t, func() error { return runAgentUpdate(cmd, []string{"agent-123"}) })
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out, "Not in effect yet.") || strings.Contains(out, "Agent updated") {
			t.Errorf("%s output = %q", output, out)
		}
	}
}
