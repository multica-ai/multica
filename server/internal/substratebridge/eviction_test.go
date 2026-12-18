package substratebridge

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
	"testing"
	"time"
)

// directTaskForIssue builds a claimed task for an arbitrary (workspace,
// issue) pair so the eviction tests can drive N issues × M runs. Identical
// shape to directTask, with the issue identity parameterized.
func directTaskForIssue(taskID, workspaceID, issueID string) *claimedTask {
	var body map[string]any
	_ = json.Unmarshal([]byte(`{
		"id": "`+taskID+`",
		"issue_id": "`+issueID+`",
		"issue_identifier": "INFRA-1234",
		"issue_title": "Do the thing",
		"workspace_id": "`+workspaceID+`",
		"attempt": 1,
		"trigger_comment_content": "please fix it",
		"repos": [{"url": "https://example.com/repo.git", "ref": "main"}],
		"agent": {
			"id": "agent-1",
			"name": "Eng Agent",
			"instructions": "Be concise.",
			"model": "openai/gpt-5",
			"custom_env": {"FOO": "bar"}
		}
	}`), &body)
	data, _ := json.Marshal(body)
	var t claimedTask
	_ = json.Unmarshal(data, &t)
	return &t
}

// issueRunCounts reads the bridge bookkeeping map sizes under b.mu so the
// assertions stay race-free against concurrent runs.
func (b *Bridge) issueRunCounts() (issueRuns, actorOwner, activeRuns, idleAt int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.issueRuns), len(b.actorOwner), len(b.activeRuns), len(b.idleAt)
}

// TestIssueRunsAndActorOwnerEvictedAfterRuns pins the M2-review W5 finding
//: the per-issue guard channel and the actor-owner mapping must
// not survive their run. N issues × M runs must leave issueRuns and
// actorOwner empty after every run completes — the maps grow one entry per
// distinct issue/actor for the process lifetime otherwise. With the idle
// reaper disabled (ActorIdleTTL=0), markIdle must not accumulate idleAt
// entries either (round-5 re-flag): nothing would ever consume them.
func TestIssueRunsAndActorOwnerEvictedAfterRuns(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, func(c *Config) {
		c.ActorIdleTTL = 0 // reaper disabled: the idleAt accumulation surface
	})

	const (
		issues       = 3
		runsPerIssue = 3
	)
	for i := 0; i < issues; i++ {
		workspace := fmt.Sprintf("aaaaaaaa-bbbb-cccc-dddd-%012d", i)
		issue := fmt.Sprintf("11111111-2222-3333-4444-%012d", i)
		for j := 0; j < runsPerIssue; j++ {
			task := directTaskForIssue(fmt.Sprintf("task-%d-%d", i, j), workspace, issue)
			requireNoError(t, b.executeRun(context.Background(), task), "executeRun")

			issueRuns, actorOwner, activeRuns, idleAt := b.issueRunCounts()
			if issueRuns != 0 || actorOwner != 0 || activeRuns != 0 {
				t.Fatalf("run %d/%d left bookkeeping behind: issueRuns=%d actorOwner=%d activeRuns=%d",
					i, j, issueRuns, actorOwner, activeRuns)
			}
			if idleAt != 0 {
				t.Fatalf("ActorIdleTTL=0 must not accumulate idleAt entries, got %d", idleAt)
			}
		}
	}
}

// TestIssueGuardEvictsEntryAfterLastReleaseUnderContention pins the
// refcount-and-delete shape for issueRuns under contention: concurrent
// waiters keep the entry alive, the guard still serializes (exactly one
// holder), and the entry is deleted when the last holder releases
// uncontended. Guards the resolve fence against the delete-on-release
// racing a still-queued waiter.
func TestIssueGuardEvictsEntryAfterLastReleaseUnderContention(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, nil)

	const (
		workers    = 8
		iterations = 50
	)
	var (
		mu        sync.Mutex
		inside    int
		maxInside int
		wg        sync.WaitGroup
	)
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < iterations; i++ {
				release := b.issueGuard("issue-guard-stress")
				mu.Lock()
				inside++
				if inside > maxInside {
					maxInside = inside
				}
				mu.Unlock()
				mu.Lock()
				inside--
				mu.Unlock()
				release()
			}
		}()
	}
	wg.Wait()

	issueRuns, _, _, _ := b.issueRunCounts()
	if issueRuns != 0 {
		t.Fatalf("issueRuns must be empty after every guard was released, got %d entries", issueRuns)
	}
	if maxInside != 1 {
		t.Fatalf("guard must serialize (one holder at a time), observed %d concurrent holders", maxInside)
	}
}

// TestIdleTTLZeroLeavesNoIdleEntryAfterRun pins the round-5 addendum end to
// end: with the idle reaper disabled, a completed run must not leave an
// idleAt entry behind (previously markIdle wrote one that nothing ever
// cleared, since sweepIdle returns early).
func TestIdleTTLZeroLeavesNoIdleEntryAfterRun(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, func(c *Config) {
		c.ActorIdleTTL = 0
	})

	task := directTask("task-idle-disabled")
	requireNoError(t, b.executeRun(context.Background(), task), "executeRun")

	_, _, _, idleAt := b.issueRunCounts()
	if idleAt != 0 {
		t.Fatalf("ActorIdleTTL=0 must not accumulate idleAt entries, got %d", idleAt)
	}
}

// TestIdleEntryStillWrittenWithReaperEnabled pins that the W5 change did
// not break the enabled-reaper path: with a TTL configured, a completed run
// still records the idle entry (the reaper's input), and a subsequent claim
// clears it again via markActive.
func TestIdleEntryStillWrittenWithReaperEnabled(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, func(c *Config) {
		c.ActorIdleTTL = time.Hour // reaper enabled; nothing ages in this test
	})

	task := directTask("task-idle-enabled")
	requireNoError(t, b.executeRun(context.Background(), task), "executeRun")

	name := actorName(task.WorkspaceID, task.IssueID, DigestFor(&b.cfg, stableConfigFromTask(task)))
	b.mu.Lock()
	_, present := b.idleAt[name]
	b.mu.Unlock()
	if !present {
		t.Fatal("with the reaper enabled, run completion must record the idle entry")
	}

	// A fresh claim on the same issue marks the actor active again.
	b.markActive(name)
	_, _, _, idleAt := b.issueRunCounts()
	if idleAt != 0 {
		t.Fatalf("markActive must clear the idle entry, got %d", idleAt)
	}
}
