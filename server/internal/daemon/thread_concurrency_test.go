package daemon

import (
	"encoding/json"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

func TestBuildPromptActiveSiblingRuns(t *testing.T) {
	baseTask := Task{
		ID:               "task-current",
		AgentID:          "agent-lambda",
		IssueID:          "issue-11008",
		TriggerCommentID: "comment-b",
		TriggerThreadID:  "thread-b",
		CommentThreadID:  "thread-b",
		ActiveSiblingRuns: []ActiveSiblingRunData{
			{
				TaskID:          "task-a",
				AgentID:         "agent-lambda",
				AgentName:       "Lambda",
				Status:          "running",
				CommentThreadID: "thread-a",
				TriggerSummary:  "Check landing page\nstatus and copy",
			},
			{
				TaskID:         "task-assign",
				AgentID:        "agent-emacs",
				AgentName:      "Emacs",
				Status:         "dispatched",
				TriggerSummary: "Investigate release timeline",
			},
			{
				TaskID:          "task-wakeup-thread",
				AgentID:         "agent-lambda",
				AgentName:       "Lambda",
				Status:          "running",
				CommentThreadID: "thread-c",
				WakeupID:        "wakeup-uuid-1",
				TriggerSummary:  "Wakeup: check CI",
			},
			{
				TaskID:         "task-wakeup-top",
				AgentID:        "agent-emacs",
				AgentName:      "Emacs",
				Status:         "running",
				WakeupID:       "wakeup-uuid-2",
				TriggerSummary: "Wakeup: daily summary",
			},
		},
	}

	prompt := BuildPrompt(baseTask, "claude")
	if !strings.Contains(prompt, "## Concurrent Runs On This Issue") {
		t.Fatalf("expected concurrent runs section in prompt:\n%s", prompt)
	}
	if !strings.Contains(prompt, "**Lambda (same agent)** · thread `thread-a` (running): Check landing page status and copy") {
		t.Fatalf("expected same-agent sibling thread line with sanitized summary:\n%s", prompt)
	}
	if !strings.Contains(prompt, "**Emacs** · assignment run (dispatched): Investigate release timeline") {
		t.Fatalf("expected other-agent assignment sibling line:\n%s", prompt)
	}
	if !strings.Contains(prompt, "**Lambda (same agent)** · wakeup run in thread `thread-c` (running): Wakeup: check CI") {
		t.Fatalf("expected thread-bound wakeup sibling line using real thread id:\n%s", prompt)
	}
	if !strings.Contains(prompt, "**Emacs** · wakeup run (running): Wakeup: daily summary") {
		t.Fatalf("expected top-level wakeup sibling line:\n%s", prompt)
	}
	if strings.Contains(prompt, "wakeup-uuid-1") || strings.Contains(prompt, "wakeup-uuid-2") {
		t.Fatalf("expected wakeup UUIDs never to be rendered as thread ids:\n%s", prompt)
	}

	// Empty sibling list renders nothing extra.
	noSiblings := baseTask
	noSiblings.ActiveSiblingRuns = nil
	if strings.Contains(BuildPrompt(noSiblings, "claude"), "## Concurrent Runs On This Issue") {
		t.Fatalf("did not expect concurrent runs section when ActiveSiblingRuns is empty")
	}

	// Chat tasks never render issue sibling runs.
	chatTask := baseTask
	chatTask.ChatSessionID = "chat-1"
	if strings.Contains(BuildPrompt(chatTask, "claude"), "## Concurrent Runs On This Issue") {
		t.Fatalf("did not expect concurrent runs section on chat tasks")
	}
}

func TestShouldReusePriorWorkdirThreadIsolation(t *testing.T) {
	wsRoot := t.TempDir()
	envRoot := filepath.Join(wsRoot, "ws-1", "task-1")
	workDir := filepath.Join(envRoot, "workdir")
	if err := os.MkdirAll(filepath.Join(workDir, ".multica"), 0o755); err != nil {
		t.Fatal(err)
	}

	writeEnv := func(prov execenv.ManagedEnvProvenance, markerThread string) {
		t.Helper()
		if err := execenv.WriteManagedEnvProvenance(envRoot, prov); err != nil {
			t.Fatal(err)
		}
		marker := map[string]string{
			"managed_by":        execenv.TaskContextMarkerManagedBy,
			"agent_id":          prov.AgentID,
			"issue_id":          prov.IssueID,
			"comment_thread_id": markerThread,
		}
		data, err := json.Marshal(marker)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(workDir, execenv.TaskContextMarkerRelPath), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}

	// 1. Thread-scoped env for thread-a: allows thread-a, rejects thread-b and assignment lane.
	writeEnv(execenv.ManagedEnvProvenance{
		WorkspaceID:     "ws-1",
		IssueID:         "issue-1",
		CommentThreadID: "thread-a",
		ThreadScoped:    true,
		AgentID:         "agent-1",
	}, "thread-a")

	taskA := Task{WorkspaceID: "ws-1", IssueID: "issue-1", AgentID: "agent-1", CommentThreadID: "thread-a", PriorWorkDir: workDir}
	if _, ok := shouldReusePriorWorkdir(taskA, nil, wsRoot); !ok {
		t.Fatal("expected thread-a to reuse its own thread-scoped workdir")
	}
	taskB := taskA
	taskB.CommentThreadID = "thread-b"
	if _, ok := shouldReusePriorWorkdir(taskB, nil, wsRoot); ok {
		t.Fatal("expected thread-b to be rejected from thread-a workdir")
	}
	taskAssign := taskA
	taskAssign.CommentThreadID = ""
	if _, ok := shouldReusePriorWorkdir(taskAssign, nil, wsRoot); ok {
		t.Fatal("expected assignment lane to be rejected from thread-a workdir")
	}

	// 2. New thread-scoped assignment env (ThreadScoped=true, CommentThreadID=""):
	// allows assignment lane, rejects thread-b.
	writeEnv(execenv.ManagedEnvProvenance{
		WorkspaceID:  "ws-1",
		IssueID:      "issue-1",
		ThreadScoped: true,
		AgentID:      "agent-1",
	}, "")
	if _, ok := shouldReusePriorWorkdir(taskAssign, nil, wsRoot); !ok {
		t.Fatal("expected assignment lane to reuse its own assignment workdir")
	}
	if _, ok := shouldReusePriorWorkdir(taskB, nil, wsRoot); ok {
		t.Fatal("expected thread-b to be rejected from new thread-scoped assignment workdir")
	}

	// 3. Pre-upgrade env (ThreadScoped=false, CommentThreadID=""):
	// Turn 2 (marker empty) allows thread-a, and Turn 3 (after Reuse stamps marker="thread-a")
	// still allows thread-a while blocking thread-b.
	writeEnv(execenv.ManagedEnvProvenance{
		WorkspaceID: "ws-1",
		IssueID:     "issue-1",
		AgentID:     "agent-1",
	}, "")
	if _, ok := shouldReusePriorWorkdir(taskA, nil, wsRoot); !ok {
		t.Fatal("expected pre-upgrade env to remain reusable on turn 2")
	}
	writeEnv(execenv.ManagedEnvProvenance{
		WorkspaceID: "ws-1",
		IssueID:     "issue-1",
		AgentID:     "agent-1",
	}, "thread-a")
	if _, ok := shouldReusePriorWorkdir(taskA, nil, wsRoot); !ok {
		t.Fatal("expected pre-upgrade env to remain reusable on turn 3 after marker stamped thread-a")
	}
	if _, ok := shouldReusePriorWorkdir(taskB, nil, wsRoot); ok {
		t.Fatal("expected pre-upgrade env stamped with marker thread-a to reject thread-b")
	}

	// 4. Reusing a pre-upgrade env for the assignment lane immediately refreshes
	// .managed_env.json with ThreadScoped=true so Thread A cannot later reuse it.
	writeEnv(execenv.ManagedEnvProvenance{
		WorkspaceID: "ws-1",
		IssueID:     "issue-1",
		AgentID:     "agent-1",
	}, "")
	reused := execenv.Reuse(execenv.ReuseParams{
		WorkspacesRoot: wsRoot,
		WorkspaceID:    "ws-1",
		WorkDir:        workDir,
		Provider:       "claude",
		Task: execenv.TaskContextForEnv{
			IssueID:         "issue-1",
			AgentID:         "agent-1",
			AgentName:       "Lambda",
			CommentThreadID: "",
		},
	}, slog.Default())
	if reused == nil {
		t.Fatal("expected execenv.Reuse to succeed")
	}
	if _, ok := shouldReusePriorWorkdir(taskAssign, nil, wsRoot); !ok {
		t.Fatal("expected assignment lane to continue reusing its pinned env")
	}
	if _, ok := shouldReusePriorWorkdir(taskA, nil, wsRoot); ok {
		t.Fatal("expected thread-a to be rejected after assignment lane reused pre-upgrade env")
	}
}
