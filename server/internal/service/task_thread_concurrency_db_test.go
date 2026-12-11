package service

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestClaimAgentTaskThreadConcurrency(t *testing.T) {
	f := newClaimDecisionFixture(t, 4)
	ctx := context.Background()

	commentA := f.fx.Comment(t, f.issueID, "Thread A question")
	commentB := f.fx.Comment(t, f.issueID, "Thread B question")
	replyA := f.fx.Comment(t, f.issueID, "Thread A reply", testutil.Cols{"parent_id": commentA})

	// Task A is already running in Thread A.
	f.fx.Task(t, util.UUIDToString(f.agentID), testutil.Cols{
		"runtime_id":         util.UUIDToString(f.runtimeID),
		"issue_id":           f.issueID,
		"status":             "running",
		"trigger_comment_id": commentA,
	})
	// Queue a follow-up in Thread A (same thread) and a task in Thread B (different thread).
	taskB := f.fx.Task(t, util.UUIDToString(f.agentID), testutil.Cols{
		"runtime_id":         util.UUIDToString(f.runtimeID),
		"issue_id":           f.issueID,
		"status":             "queued",
		"trigger_comment_id": commentB,
	})
	f.fx.Task(t, util.UUIDToString(f.agentID), testutil.Cols{
		"runtime_id":         util.UUIDToString(f.runtimeID),
		"issue_id":           f.issueID,
		"status":             "queued",
		"trigger_comment_id": replyA,
	})

	// Legacy daemon (allow_thread_concurrency=false) remains serialized per (issue, agent).
	claimedLegacy, err := f.svc.ClaimTaskForRuntime(WithThreadConcurrency(ctx, false), f.runtimeID)
	if err != nil {
		t.Fatalf("legacy claim failed: %v", err)
	}
	if claimedLegacy != nil {
		t.Fatalf("expected legacy claim to serialize per (issue, agent), got task %s", util.UUIDToString(claimedLegacy.ID))
	}

	// Capable daemon (allow_thread_concurrency=true) claims Thread B concurrently while Thread A is running.
	claimedB, err := f.svc.ClaimTaskForRuntime(WithThreadConcurrency(ctx, true), f.runtimeID)
	if err != nil {
		t.Fatalf("thread-concurrent claim failed: %v", err)
	}
	if claimedB == nil || util.UUIDToString(claimedB.ID) != taskB {
		t.Fatalf("expected to claim Thread B task %s, got %+v", taskB, claimedB)
	}

	// Same-thread follow-up in Thread A must still remain blocked while Thread A is running.
	claimedSameThread, err := f.svc.ClaimTaskForRuntime(WithThreadConcurrency(ctx, true), f.runtimeID)
	if err != nil {
		t.Fatalf("second thread-concurrent claim failed: %v", err)
	}
	if claimedSameThread != nil {
		t.Fatalf("expected same-thread follow-up to stay serialized, got %s", util.UUIDToString(claimedSameThread.ID))
	}

	// Assignment-level task (NULL comment_thread_id) is its own lane and can run concurrently with comment threads.
	assignTask := f.fx.Task(t, util.UUIDToString(f.agentID), testutil.Cols{
		"runtime_id": util.UUIDToString(f.runtimeID),
		"issue_id":   f.issueID,
		"status":     "queued",
	})
	claimedAssign, err := f.svc.ClaimTaskForRuntime(WithThreadConcurrency(ctx, true), f.runtimeID)
	if err != nil {
		t.Fatalf("assignment lane claim failed: %v", err)
	}
	if claimedAssign == nil || util.UUIDToString(claimedAssign.ID) != assignTask {
		t.Fatalf("expected assignment lane task %s to run concurrently with comment threads, got %+v", assignTask, claimedAssign)
	}
}

func TestThreadScopedSessionAndSiblingQueries(t *testing.T) {
	f := newClaimDecisionFixture(t, 4)
	ctx := context.Background()
	q := db.New(f.pool)

	commentA := f.fx.Comment(t, f.issueID, "Thread A root")
	commentB := f.fx.Comment(t, f.issueID, "Thread B root")
	replyB := f.fx.Comment(t, f.issueID, "Thread B reply", testutil.Cols{"parent_id": commentB})

	// Completed session in Thread A, followed by a missing-rollout failure in Thread A.
	f.fx.Task(t, util.UUIDToString(f.agentID), testutil.Cols{
		"runtime_id":         util.UUIDToString(f.runtimeID),
		"issue_id":           f.issueID,
		"status":             "completed",
		"session_id":         "sess-thread-a",
		"work_dir":           "/ws/thread-a/workdir",
		"trigger_comment_id": commentA,
		"started_at":         testutil.Raw("now() - interval '5 minutes'"),
		"completed_at":       testutil.Raw("now() - interval '4 minutes'"),
	})
	f.fx.Task(t, util.UUIDToString(f.agentID), testutil.Cols{
		"runtime_id":              util.UUIDToString(f.runtimeID),
		"issue_id":                f.issueID,
		"status":                  "failed",
		"failure_reason":          "codex_resume_oversized",
		"session_rollout_missing": true,
		"trigger_comment_id":      commentA,
		"started_at":              testutil.Raw("now() - interval '3 minutes'"),
		"completed_at":            testutil.Raw("now() - interval '2 minutes'"),
	})

	// Completed healthy session in Thread B BEFORE Thread A's overflow failure.
	f.fx.Task(t, util.UUIDToString(f.agentID), testutil.Cols{
		"runtime_id":         util.UUIDToString(f.runtimeID),
		"issue_id":           f.issueID,
		"status":             "completed",
		"session_id":         "sess-thread-b",
		"work_dir":           "/ws/thread-b/workdir",
		"trigger_comment_id": commentB,
		"started_at":         testutil.Raw("now() - interval '6 minutes'"),
		"completed_at":       testutil.Raw("now() - interval '5 minutes'"),
	})

	issueUUID := util.MustParseUUID(f.issueID)
	threadAUUID := util.MustParseUUID(commentA)
	threadBUUID := util.MustParseUUID(commentB)

	// Thread B's session is unaffected by Thread A's overflow/rollout-missing failure.
	priorB, err := q.GetLastTaskSession(ctx, db.GetLastTaskSessionParams{
		AgentID:         f.agentID,
		IssueID:         issueUUID,
		ThreadScoped:    true,
		CommentThreadID: threadBUUID,
	})
	if err != nil {
		t.Fatalf("expected Thread B session to survive Thread A overflow, got err=%v", err)
	}
	if priorB.SessionID.String != "sess-thread-b" || priorB.WorkDir.String != "/ws/thread-b/workdir" {
		t.Fatalf("unexpected Thread B prior session: %+v", priorB)
	}

	// Thread A's session is excluded by its own overflow failure.
	if _, err := q.GetLastTaskSession(ctx, db.GetLastTaskSessionParams{
		AgentID:         f.agentID,
		IssueID:         issueUUID,
		ThreadScoped:    true,
		CommentThreadID: threadAUUID,
	}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected Thread A session to be excluded after overflow, got err=%v", err)
	}

	// Assignment lane (NULL comment_thread_id) starts fresh and does not borrow Thread B's session.
	if _, err := q.GetLastTaskSession(ctx, db.GetLastTaskSessionParams{
		AgentID:      f.agentID,
		IssueID:      issueUUID,
		ThreadScoped: true,
	}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected NULL assignment lane not to borrow Thread B session, got err=%v", err)
	}

	// Rollout missing flag is also scoped by thread.
	missingB, err := q.GetLatestTaskRolloutMissing(ctx, db.GetLatestTaskRolloutMissingParams{
		AgentID:         f.agentID,
		IssueID:         issueUUID,
		ThreadScoped:    true,
		CommentThreadID: threadBUUID,
	})
	if err != nil || missingB {
		t.Fatalf("expected Thread B rollout_missing=false, got missing=%v err=%v", missingB, err)
	}
	missingA, err := q.GetLatestTaskRolloutMissing(ctx, db.GetLatestTaskRolloutMissingParams{
		AgentID:         f.agentID,
		IssueID:         issueUUID,
		ThreadScoped:    true,
		CommentThreadID: threadAUUID,
	})
	if err != nil || !missingA {
		t.Fatalf("expected Thread A rollout_missing=true, got missing=%v err=%v", missingA, err)
	}

	// ListActiveIssueSiblingTasks returns other active tasks on the issue and excludes self + queued.
	runA := f.fx.Task(t, util.UUIDToString(f.agentID), testutil.Cols{
		"runtime_id":         util.UUIDToString(f.runtimeID),
		"issue_id":           f.issueID,
		"status":             "running",
		"trigger_comment_id": commentA,
		"trigger_summary":    "Working on Thread A",
		"started_at":         testutil.Raw("now() - interval '20 seconds'"),
	})
	runB := f.fx.Task(t, util.UUIDToString(f.agentID), testutil.Cols{
		"runtime_id":         util.UUIDToString(f.runtimeID),
		"issue_id":           f.issueID,
		"status":             "running",
		"trigger_comment_id": commentB,
		"trigger_summary":    "Working on Thread B",
		"started_at":         testutil.Raw("now() - interval '10 seconds'"),
	})
	wsUUID := util.MustParseUUID(f.fx.WorkspaceID)
	siblings, err := q.ListActiveIssueSiblingTasks(ctx, db.ListActiveIssueSiblingTasksParams{
		IssueID:       issueUUID,
		ExcludeTaskID: util.MustParseUUID(runB),
		WorkspaceID:   wsUUID,
	})
	if err != nil {
		t.Fatalf("ListActiveIssueSiblingTasks failed: %v", err)
	}
	if len(siblings) != 1 || util.UUIDToString(siblings[0].ID) != runA || siblings[0].TriggerSummary.String != "Working on Thread A" {
		t.Fatalf("unexpected active sibling tasks: %+v", siblings)
	}

	// GetRunningTaskForAgentOnIssue prefers the running task in the comment's own thread
	// even when another thread started more recently.
	for _, tid := range []string{runA, runB} {
		if _, err := f.pool.Exec(ctx,
			`INSERT INTO task_supplement_capability (task_id, workspace_id, issue_id, capability) VALUES ($1, $2, $3, 'task-supplement-v1')`,
			tid, f.fx.WorkspaceID, f.issueID,
		); err != nil {
			t.Fatalf("insert supplement capability: %v", err)
		}
	}
	// Reply inside Thread A should prefer runA even though runB started later.
	replyA := f.fx.Comment(t, f.issueID, fmt.Sprintf("steer A %d", time.Now().UnixNano()), testutil.Cols{"parent_id": commentA})
	pickedA, err := q.GetRunningTaskForAgentOnIssue(ctx, db.GetRunningTaskForAgentOnIssueParams{
		IssueID:   issueUUID,
		AgentID:   f.agentID,
		CommentID: util.MustParseUUID(replyA),
	})
	if err != nil || util.UUIDToString(pickedA) != runA {
		t.Fatalf("expected Thread A comment to pick runA (%s), got %s (err=%v)", runA, util.UUIDToString(pickedA), err)
	}
	// Reply inside Thread B should pick runB.
	pickedB, err := q.GetRunningTaskForAgentOnIssue(ctx, db.GetRunningTaskForAgentOnIssueParams{
		IssueID:   issueUUID,
		AgentID:   f.agentID,
		CommentID: util.MustParseUUID(replyB),
	})
	if err != nil || util.UUIDToString(pickedB) != runB {
		t.Fatalf("expected Thread B comment to pick runB (%s), got %s (err=%v)", runB, util.UUIDToString(pickedB), err)
	}
	_ = pgtype.UUID{}
}
