package agent

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestTaskEnvVolatileKeysIncludesProjectID(t *testing.T) {
	if !slices.Contains(TaskEnvVolatileKeys, "MULTICA_PROJECT_ID") {
		t.Fatal("TaskEnvVolatileKeys missing MULTICA_PROJECT_ID")
	}
	if !IsTaskEnvVolatileKey("MULTICA_PROJECT_ID") {
		t.Fatal("IsTaskEnvVolatileKey(MULTICA_PROJECT_ID) = false, want true")
	}

	pooled := PreparePooledChildEnv(map[string]string{
		"MULTICA_WORKSPACE_ID": "ws-1",
		"MULTICA_PROJECT_ID":   "proj-1",
		"MULTICA_TASK_ID":      "task-1",
		"MULTICA_TOKEN":        "mat_1",
	}, "/tmp/task-env.json", "/tmp/session-tmp")
	if _, exists := pooled["MULTICA_PROJECT_ID"]; exists {
		t.Fatalf("PreparePooledChildEnv leaked MULTICA_PROJECT_ID into static env: %q", pooled["MULTICA_PROJECT_ID"])
	}
	if got := pooled["MULTICA_WORKSPACE_ID"]; got != "ws-1" {
		t.Fatalf("PreparePooledChildEnv MULTICA_WORKSPACE_ID = %q, want ws-1", got)
	}
}

func TestTaskEnvFileOverlayProjectIDLifecycle(t *testing.T) {
	envFile := filepath.Join(t.TempDir(), "task-env.json")
	t.Setenv(TaskEnvFileEnv, envFile)
	t.Setenv("MULTICA_PROJECT_ID", "proj-stale")

	// Turn 1: project set.
	if err := WriteTaskEnvFile(envFile, map[string]string{
		"MULTICA_TOKEN":      "mat_turn_1",
		"MULTICA_TASK_ID":    "task-1",
		"MULTICA_PROJECT_ID": "proj-1",
	}); err != nil {
		t.Fatalf("WriteTaskEnvFile turn 1: %v", err)
	}
	if err := ApplyTaskEnvFileOverlay(); err != nil {
		t.Fatalf("ApplyTaskEnvFileOverlay turn 1: %v", err)
	}
	if got, ok := os.LookupEnv("MULTICA_PROJECT_ID"); !ok || got != "proj-1" {
		t.Fatalf("turn 1 MULTICA_PROJECT_ID = (%q, %v), want (\"proj-1\", true)", got, ok)
	}

	// Turn 2: switched to a different project.
	if err := WriteTaskEnvFile(envFile, map[string]string{
		"MULTICA_TOKEN":      "mat_turn_2",
		"MULTICA_TASK_ID":    "task-2",
		"MULTICA_PROJECT_ID": "proj-2",
	}); err != nil {
		t.Fatalf("WriteTaskEnvFile turn 2: %v", err)
	}
	if err := ApplyTaskEnvFileOverlay(); err != nil {
		t.Fatalf("ApplyTaskEnvFileOverlay turn 2: %v", err)
	}
	if got, ok := os.LookupEnv("MULTICA_PROJECT_ID"); !ok || got != "proj-2" {
		t.Fatalf("turn 2 MULTICA_PROJECT_ID = (%q, %v), want (\"proj-2\", true)", got, ok)
	}

	// Turn 3: subsequent warm turn with no project must leave MULTICA_PROJECT_ID unset.
	if err := WriteTaskEnvFile(envFile, map[string]string{
		"MULTICA_TOKEN":   "mat_turn_3",
		"MULTICA_TASK_ID": "task-3",
	}); err != nil {
		t.Fatalf("WriteTaskEnvFile turn 3: %v", err)
	}
	if err := ApplyTaskEnvFileOverlay(); err != nil {
		t.Fatalf("ApplyTaskEnvFileOverlay turn 3: %v", err)
	}
	if got, ok := os.LookupEnv("MULTICA_PROJECT_ID"); ok {
		t.Fatalf("turn 3 MULTICA_PROJECT_ID = %q (set), want unset", got)
	}

	// Turn 4 -> idle clear: ClearTaskEnvFile leaves MULTICA_PROJECT_ID unset.
	if err := WriteTaskEnvFile(envFile, map[string]string{
		"MULTICA_TOKEN":      "mat_turn_4",
		"MULTICA_TASK_ID":    "task-4",
		"MULTICA_PROJECT_ID": "proj-4",
	}); err != nil {
		t.Fatalf("WriteTaskEnvFile turn 4: %v", err)
	}
	if err := ApplyTaskEnvFileOverlay(); err != nil {
		t.Fatalf("ApplyTaskEnvFileOverlay turn 4: %v", err)
	}
	if err := ClearTaskEnvFile(envFile); err != nil {
		t.Fatalf("ClearTaskEnvFile: %v", err)
	}
	if err := ApplyTaskEnvFileOverlay(); err != nil {
		t.Fatalf("ApplyTaskEnvFileOverlay after clear: %v", err)
	}
	if got, ok := os.LookupEnv("MULTICA_PROJECT_ID"); ok {
		t.Fatalf("after clear MULTICA_PROJECT_ID = %q (set), want unset", got)
	}
}
