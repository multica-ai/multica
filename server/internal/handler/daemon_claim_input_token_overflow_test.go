package handler

import (
	"context"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// inputTokenOverflowError is what Claude Code reports when the resumed
// transcript no longer fits the model. Rows written before the classifier knew
// this wording carry agent_error.unknown.
const inputTokenOverflowError = "API Error: 400 This request has ~1234567 input tokens, but claude-opus-5-5 supports up to 1000000 tokens."

// TestClaimRerun_DoesNotResumeInputTokenOverflowSource: a manual rerun reads
// its exact source task, not GetLastTaskSession. Resuming that source replays
// the request the provider just refused, so the rerun must start a fresh
// session while still reusing the workdir. TestClaimRerun_ResumesHealthySourceSession
// is the control.
func TestClaimRerun_DoesNotResumeInputTokenOverflowSource(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	agentID, runtimeID, daemonID := createRuntimeGuardAgent(t, ctx)
	issueID := dbfx.Issue(t, "rerun after input token overflow")
	sourceID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":     runtimeID,
		"issue_id":       issueID,
		"status":         "failed",
		"session_id":     "ses_overfull",
		"failure_reason": "agent_error.unknown",
		"error":          inputTokenOverflowError,
		"work_dir":       "/tmp/input-token-overflow-workdir",
		"started_at":     testutil.Raw("now() - interval '10 minutes'"),
		"completed_at":   testutil.Raw("now() - interval '9 minutes'"),
	})
	dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":          runtimeID,
		"issue_id":            issueID,
		"rerun_of_task_id":    sourceID,
		"force_fresh_session": true,
	})

	var response struct {
		Task *AgentTaskResponse `json:"task"`
	}
	claimForRuntimeExpecting(t, testHandler, runtimeID, daemonID, http.StatusOK).JSON(&response)
	if response.Task == nil {
		t.Fatal("no task claimed")
	}
	if response.Task.PriorSessionID != "" {
		t.Fatalf("manual rerun resumed the over-full session: PriorSessionID=%q", response.Task.PriorSessionID)
	}
	if response.Task.PriorWorkDir != "/tmp/input-token-overflow-workdir" {
		t.Fatalf("PriorWorkDir = %q, want the source workdir reused", response.Task.PriorWorkDir)
	}
}

// TestClaimFollowUp_DoesNotResumeInputTokenOverflowSession: the next run on
// the issue (a new comment, not a rerun) resolves its session through
// GetLastTaskSession and must not pick the over-full one either.
func TestClaimFollowUp_DoesNotResumeInputTokenOverflowSession(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	agentID, runtimeID, daemonID := createRuntimeGuardAgent(t, ctx)
	issueID := dbfx.Issue(t, "follow-up after input token overflow")
	dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id":     runtimeID,
		"issue_id":       issueID,
		"status":         "failed",
		"session_id":     "ses_overfull",
		"failure_reason": "agent_error.unknown",
		"error":          inputTokenOverflowError,
		"started_at":     testutil.Raw("now() - interval '10 minutes'"),
		"completed_at":   testutil.Raw("now() - interval '9 minutes'"),
	})
	dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID,
		"issue_id":   issueID,
	})

	var response struct {
		Task *AgentTaskResponse `json:"task"`
	}
	claimForRuntimeExpecting(t, testHandler, runtimeID, daemonID, http.StatusOK).JSON(&response)
	if response.Task == nil {
		t.Fatal("no task claimed")
	}
	if response.Task.PriorSessionID != "" {
		t.Fatalf("follow-up resumed the over-full session: PriorSessionID=%q", response.Task.PriorSessionID)
	}
}
