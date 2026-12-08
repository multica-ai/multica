package execenv

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestEnsureWorkspacesRootMarker covers the root-level daemon marker that
// protects the whole workspaces tree. Regression for the confirmed escape
// where a sandboxed subprocess lost every MULTICA_* env var and ran
// `multica` from the workdir's *parent* directory: the per-workdir marker
// sits below cwd, so the CLI's upward walk found no daemon signal and fell
// back to the user's config PAT, misattributing agent writes to a member.
func TestEnsureWorkspacesRootMarker(t *testing.T) {
	t.Run("writes a valid marker into an empty root", func(t *testing.T) {
		root := t.TempDir()
		if err := EnsureWorkspacesRootMarker(root); err != nil {
			t.Fatalf("EnsureWorkspacesRootMarker: %v", err)
		}
		data, err := os.ReadFile(filepath.Join(root, TaskContextMarkerRelPath))
		if err != nil {
			t.Fatalf("read root marker: %v", err)
		}
		var marker struct {
			ManagedBy string `json:"managed_by"`
		}
		if err := json.Unmarshal(data, &marker); err != nil {
			t.Fatalf("unmarshal root marker: %v\n%s", err, string(data))
		}
		if marker.ManagedBy != TaskContextMarkerManagedBy {
			t.Fatalf("managed_by = %q, want %q", marker.ManagedBy, TaskContextMarkerManagedBy)
		}
	})

	t.Run("is idempotent when a matching marker exists", func(t *testing.T) {
		root := t.TempDir()
		if err := EnsureWorkspacesRootMarker(root); err != nil {
			t.Fatalf("first EnsureWorkspacesRootMarker: %v", err)
		}
		if err := EnsureWorkspacesRootMarker(root); err != nil {
			t.Fatalf("second EnsureWorkspacesRootMarker: %v", err)
		}
	})

	t.Run("refuses to overwrite a foreign file", func(t *testing.T) {
		root := t.TempDir()
		path := filepath.Join(root, TaskContextMarkerRelPath)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		foreign := []byte(`{"managed_by":"someone-else"}`)
		if err := os.WriteFile(path, foreign, 0o644); err != nil {
			t.Fatalf("write foreign file: %v", err)
		}
		if err := EnsureWorkspacesRootMarker(root); err == nil {
			t.Fatal("expected error for foreign file at marker path, got nil")
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("re-read foreign file: %v", err)
		}
		if string(data) != string(foreign) {
			t.Fatalf("foreign file was clobbered: %s", string(data))
		}
	})

	t.Run("self-heals a corrupt marker from a torn write", func(t *testing.T) {
		// A daemon killed mid os.WriteFile leaves an empty or truncated marker.
		// The old code treated any unparseable file like a foreign one and
		// refused it forever, leaving the whole node without a root guard. The
		// unparseable content is our own torn write, so it must be reclaimed.
		for _, corrupt := range []string{"", "{", "not-json", `{"managed_by":`} {
			root := t.TempDir()
			path := filepath.Join(root, TaskContextMarkerRelPath)
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatalf("mkdir: %v", err)
			}
			if err := os.WriteFile(path, []byte(corrupt), 0o644); err != nil {
				t.Fatalf("seed corrupt marker %q: %v", corrupt, err)
			}
			if err := EnsureWorkspacesRootMarker(root); err != nil {
				t.Fatalf("reclaim corrupt marker %q: unexpected error %v", corrupt, err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read reclaimed marker: %v", err)
			}
			var marker struct {
				ManagedBy string `json:"managed_by"`
			}
			if err := json.Unmarshal(data, &marker); err != nil {
				t.Fatalf("reclaimed marker not valid JSON for input %q: %v\n%s", corrupt, err, string(data))
			}
			if marker.ManagedBy != TaskContextMarkerManagedBy {
				t.Fatalf("managed_by = %q, want %q (input %q)", marker.ManagedBy, TaskContextMarkerManagedBy, corrupt)
			}
		}
	})

	t.Run("rejects empty root", func(t *testing.T) {
		if err := EnsureWorkspacesRootMarker(""); err == nil {
			t.Fatal("expected error for empty workspaces root, got nil")
		}
	})
}

// TestPrepare_WritesWorkspacesRootMarker verifies Prepare self-heals the
// root-level marker on every task start, so a marker deleted while the
// daemon is running is restored before the next agent spawns.
func TestPrepare_WritesWorkspacesRootMarker(t *testing.T) {
	root := t.TempDir()
	env, err := Prepare(PrepareParams{
		WorkspacesRoot: root,
		WorkspaceID:    "ws-test-001",
		TaskID:         "a1b2c3d4-e5f6-7890-abcd-ef1234567890",
		AgentName:      "Test Agent",
		Task: TaskContextForEnv{
			IssueID: "a1b2c3d4-e5f6-7890-abcd-ef1234567890",
		},
	}, testLogger())
	if err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	defer env.Cleanup(true)

	data, err := os.ReadFile(filepath.Join(root, TaskContextMarkerRelPath))
	if err != nil {
		t.Fatalf("read root marker after Prepare: %v", err)
	}
	if !strings.Contains(string(data), TaskContextMarkerManagedBy) {
		t.Fatalf("root marker missing managed_by discriminator: %s", string(data))
	}
}

// TestReuse_SelfHealsWorkspacesRootMarker verifies the root marker is restored
// on the reuse path too: a marker deleted while the daemon runs must be back
// before a reused task spawns, not only after the next fresh Prepare.
func TestReuse_SelfHealsWorkspacesRootMarker(t *testing.T) {
	root := t.TempDir()
	env, err := Prepare(PrepareParams{
		WorkspacesRoot: root,
		WorkspaceID:    "ws-reuse-001",
		TaskID:         "b2c3d4e5-f6a7-8901-bcde-f23456789012",
		AgentName:      "Reuse Agent",
		Task:           TaskContextForEnv{IssueID: "b2c3d4e5-f6a7-8901-bcde-f23456789012"},
	}, testLogger())
	if err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	defer env.Cleanup(true)

	rootMarker := filepath.Join(root, TaskContextMarkerRelPath)
	if err := os.Remove(rootMarker); err != nil {
		t.Fatalf("remove root marker: %v", err)
	}

	reused := Reuse(ReuseParams{
		WorkspacesRoot: root,
		WorkDir:        env.WorkDir,
		Task:           TaskContextForEnv{IssueID: "b2c3d4e5-f6a7-8901-bcde-f23456789012"},
	}, testLogger())
	if reused == nil {
		t.Fatal("Reuse returned nil for an existing workdir")
	}
	if _, err := os.Stat(rootMarker); err != nil {
		t.Fatalf("Reuse did not restore the root marker: %v", err)
	}
}

func TestTaskContextMarkerProjectID(t *testing.T) {
	readMarkerMap := func(t *testing.T, workDir string) map[string]any {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(workDir, TaskContextMarkerRelPath))
		if err != nil {
			t.Fatalf("read task context marker: %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatalf("unmarshal task context marker: %v\n%s", err, string(data))
		}
		return m
	}

	t.Run("Prepare writes trimmed project_id and Reuse updates and clears it", func(t *testing.T) {
		root := t.TempDir()
		env, err := Prepare(PrepareParams{
			WorkspacesRoot: root,
			WorkspaceID:    "ws-proj-001",
			TaskID:         "c1d2e3f4-a5b6-7890-abcd-ef1234567890",
			AgentName:      "Project Agent",
			Task: TaskContextForEnv{
				AgentID:         "agent-1",
				IssueID:         "issue-1",
				ProjectID:       "  proj-1  ",
				CommentThreadID: "thread-1",
			},
		}, testLogger())
		if err != nil {
			t.Fatalf("Prepare failed: %v", err)
		}
		defer env.Cleanup(true)

		// Root marker must never carry per-task fields such as project_id.
		rootMarker := readMarkerMap(t, root)
		if _, exists := rootMarker["project_id"]; exists {
			t.Fatalf("workspaces root marker unexpectedly contains project_id: %#v", rootMarker)
		}

		// Initial workdir marker has trimmed project_id.
		m := readMarkerMap(t, env.WorkDir)
		if got, ok := m["project_id"]; !ok || got != "proj-1" {
			t.Fatalf("initial marker project_id = (%v, %v), want (\"proj-1\", true)", got, ok)
		}
		if got := m["comment_thread_id"]; got != "thread-1" {
			t.Fatalf("initial marker comment_thread_id = %v, want thread-1", got)
		}

		// Reusing the workdir with a different project updates project_id.
		reused := Reuse(ReuseParams{
			WorkspacesRoot: root,
			WorkDir:        env.WorkDir,
			Task: TaskContextForEnv{
				AgentID:         "agent-1",
				IssueID:         "issue-1",
				ProjectID:       "proj-2",
				CommentThreadID: "thread-1",
			},
		}, testLogger())
		if reused == nil {
			t.Fatal("Reuse returned nil when updating project_id")
		}
		m = readMarkerMap(t, env.WorkDir)
		if got, ok := m["project_id"]; !ok || got != "proj-2" {
			t.Fatalf("updated marker project_id = (%v, %v), want (\"proj-2\", true)", got, ok)
		}

		// Reusing the workdir with no project omits project_id cleanly.
		reused = Reuse(ReuseParams{
			WorkspacesRoot: root,
			WorkDir:        env.WorkDir,
			Task: TaskContextForEnv{
				AgentID:         "agent-1",
				IssueID:         "issue-1",
				CommentThreadID: "thread-1",
			},
		}, testLogger())
		if reused == nil {
			t.Fatal("Reuse returned nil when clearing project_id")
		}
		m = readMarkerMap(t, env.WorkDir)
		if val, exists := m["project_id"]; exists {
			t.Fatalf("cleared marker still contains project_id=%v", val)
		}
		if got := m["comment_thread_id"]; got != "thread-1" {
			t.Fatalf("after clearing project_id, comment_thread_id = %v, want thread-1", got)
		}
	})

	t.Run("Prepare omits project_id when empty or whitespace", func(t *testing.T) {
		for _, projectID := range []string{"", "   "} {
			root := t.TempDir()
			env, err := Prepare(PrepareParams{
				WorkspacesRoot: root,
				WorkspaceID:    "ws-noproj-001",
				TaskID:         "d2e3f4a5-b6c7-8901-bcde-f12345678901",
				AgentName:      "No Project Agent",
				Task: TaskContextForEnv{
					AgentID:       "agent-1",
					ChatSessionID: "chat-1",
					ProjectID:     projectID,
				},
			}, testLogger())
			if err != nil {
				t.Fatalf("Prepare failed: %v", err)
			}
			m := readMarkerMap(t, env.WorkDir)
			env.Cleanup(true)
			if val, exists := m["project_id"]; exists {
				t.Fatalf("marker with projectID=%q unexpectedly has project_id=%v", projectID, val)
			}
		}
	})

	t.Run("refreshing a pre-existing daemon marker overwrites and clears project_id", func(t *testing.T) {
		workDir := t.TempDir()
		if err := writeTaskContextMarker(workDir, TaskContextForEnv{
			AgentID:       "agent-1",
			ChatSessionID: "chat-1",
			ProjectID:     "proj-initial",
		}, nil); err != nil {
			t.Fatalf("initial writeTaskContextMarker: %v", err)
		}
		m := readMarkerMap(t, workDir)
		if got, ok := m["project_id"]; !ok || got != "proj-initial" {
			t.Fatalf("initial marker project_id = (%v, %v), want (\"proj-initial\", true)", got, ok)
		}

		// Overwrite in place without prior cleanup (e.g. reused workdir or crash recovery).
		if err := writeTaskContextMarker(workDir, TaskContextForEnv{
			AgentID:       "agent-1",
			ChatSessionID: "chat-1",
			ProjectID:     "proj-next",
		}, nil); err != nil {
			t.Fatalf("update writeTaskContextMarker: %v", err)
		}
		m = readMarkerMap(t, workDir)
		if got, ok := m["project_id"]; !ok || got != "proj-next" {
			t.Fatalf("refreshed marker project_id = (%v, %v), want (\"proj-next\", true)", got, ok)
		}

		// Overwrite with empty project clears project_id cleanly.
		if err := writeTaskContextMarker(workDir, TaskContextForEnv{
			AgentID:       "agent-1",
			ChatSessionID: "chat-1",
		}, nil); err != nil {
			t.Fatalf("clear writeTaskContextMarker: %v", err)
		}
		m = readMarkerMap(t, workDir)
		if val, exists := m["project_id"]; exists {
			t.Fatalf("cleared refreshed marker still contains project_id=%v", val)
		}
	})
}
