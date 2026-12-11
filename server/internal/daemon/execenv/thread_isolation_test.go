package execenv

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestCodexSessionStoreKeyThreadIsolation(t *testing.T) {
	base := TaskContextForEnv{
		AgentID: "agent-1",
		IssueID: "issue-1",
	}
	assignKey := codexSessionStoreKey("default", base)
	if !strings.HasSuffix(assignKey, filepath.Join("agent-1", "issue-1")) {
		t.Fatalf("expected assignment key to preserve issue-only suffix, got %q", assignKey)
	}

	threadA := base
	threadA.CommentThreadID = "thread-aaa"
	keyA := codexSessionStoreKey("default", threadA)

	threadB := base
	threadB.CommentThreadID = "thread-bbb"
	keyB := codexSessionStoreKey("default", threadB)

	if keyA == assignKey || keyB == assignKey || keyA == keyB {
		t.Fatalf("expected distinct store keys per thread: assign=%q threadA=%q threadB=%q", assignKey, keyA, keyB)
	}
	if !strings.HasSuffix(keyA, filepath.Join("agent-1", "issue-1_t_thread-aaa")) {
		t.Fatalf("unexpected threadA key %q", keyA)
	}
}

func TestHermesConversationSegmentThreadIsolation(t *testing.T) {
	assign := hermesConversationSegment(TaskContextForEnv{IssueID: "issue-1"})
	if assign != "issue-1" {
		t.Fatalf("expected assignment segment %q, got %q", "issue-1", assign)
	}
	threadA := hermesConversationSegment(TaskContextForEnv{IssueID: "issue-1", CommentThreadID: "thread-aaa"})
	threadB := hermesConversationSegment(TaskContextForEnv{IssueID: "issue-1", CommentThreadID: "thread-bbb"})
	if threadA != "issue-1_t_thread-aaa" {
		t.Fatalf("unexpected threadA segment %q", threadA)
	}
	if threadA == assign || threadB == assign || threadA == threadB {
		t.Fatalf("expected distinct Hermes shards per thread: assign=%q threadA=%q threadB=%q", assign, threadA, threadB)
	}
}

func TestLocalWorktreeConversationThreadIsolation(t *testing.T) {
	assignKey, assignID := localWorktreeConversation(PrepareParams{
		IssueIdentifier: "MUL-11008",
		Task:            TaskContextForEnv{IssueID: "issue-uuid-1"},
	})
	if assignKey != "MUL-11008" || assignID != "issue-uuid-1" {
		t.Fatalf("expected assignment conversation (MUL-11008, issue-uuid-1), got (%q, %q)", assignKey, assignID)
	}

	keyA, idA := localWorktreeConversation(PrepareParams{
		IssueIdentifier: "MUL-11008",
		Task:            TaskContextForEnv{IssueID: "issue-uuid-1", CommentThreadID: "11111111-2222-3333-4444-555555555555"},
	})
	keyB, idB := localWorktreeConversation(PrepareParams{
		IssueIdentifier: "MUL-11008",
		Task:            TaskContextForEnv{IssueID: "issue-uuid-1", CommentThreadID: "aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"},
	})

	if keyA == assignKey || keyB == assignKey || keyA == keyB {
		t.Fatalf("expected distinct worktree branch keys: assign=%q A=%q B=%q", assignKey, keyA, keyB)
	}
	if idA == assignID || idB == assignID || idA == idB {
		t.Fatalf("expected distinct worktree conversation ids: assign=%q A=%q B=%q", assignID, idA, idB)
	}
	if !strings.HasPrefix(keyA, "MUL-11008-") {
		t.Fatalf("expected thread worktree key to preserve issue prefix, got %q", keyA)
	}
}
