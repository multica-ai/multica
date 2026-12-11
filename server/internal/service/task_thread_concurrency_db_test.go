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

	// Must-fix #1: CountNewCommentsSince in thread-scoped mode counts same-agent
	// comments from OTHER threads while still excluding same-agent comments from
	// the resumed thread's own lane.
	var sinceAnchor pgtype.Timestamptz
	if err := f.pool.QueryRow(ctx, `SELECT now() + interval '1 millisecond'`).Scan(&sinceAnchor); err != nil {
		t.Fatalf("sample db anchor: %v", err)
	}
	agentReplyInA := f.fx.Comment(t, f.issueID, "Lambda reply in A", testutil.Cols{
		"parent_id":      commentA,
		"author_type":    "agent",
		"author_id":      util.UUIDToString(f.agentID),
		"source_task_id": runA,
		"created_at":     testutil.Raw("now() + interval '10 milliseconds'"),
	})
	agentReplyInB := f.fx.Comment(t, f.issueID, "Lambda conclusion in B", testutil.Cols{
		"parent_id":      commentB,
		"author_type":    "agent",
		"author_id":      util.UUIDToString(f.agentID),
		"source_task_id": runB,
		"created_at":     testutil.Raw("now() + interval '20 milliseconds'"),
	})
	_ = agentReplyInA
	_ = agentReplyInB
	userFollowUpA := f.fx.Comment(t, f.issueID, "Follow up in A", testutil.Cols{
		"parent_id":  commentA,
		"created_at": testutil.Raw("now() + interval '30 milliseconds'"),
	})

	cntThreadScoped, err := q.CountNewCommentsSince(ctx, db.CountNewCommentsSinceParams{
		IssueID:         issueUUID,
		WorkspaceID:     wsUUID,
		Since:           sinceAnchor,
		AnchorID:        util.MustParseUUID(userFollowUpA),
		AuthorID:        f.agentID,
		ThreadScoped:    true,
		CommentThreadID: threadAUUID,
	})
	if err != nil || cntThreadScoped != 1 {
		t.Fatalf("expected thread-scoped CountNewCommentsSince to count Thread B same-agent comment (1), got %d (err=%v)", cntThreadScoped, err)
	}
	cntLegacy, err := q.CountNewCommentsSince(ctx, db.CountNewCommentsSinceParams{
		IssueID:     issueUUID,
		WorkspaceID: wsUUID,
		Since:       sinceAnchor,
		AnchorID:    util.MustParseUUID(userFollowUpA),
		AuthorID:    f.agentID,
	})
	if err != nil || cntLegacy != 0 {
		t.Fatalf("expected legacy CountNewCommentsSince to exclude all own-agent comments (0), got %d (err=%v)", cntLegacy, err)
	}

	// Must-fix #2: ListActiveIssueSiblingTasks resolves a wakeup task's real
	// comment thread root from trigger_comment_id instead of exposing wakeup_id
	// as comment_thread_id.
	wakeupThreadID := "11111111-1111-7111-8111-111111111111"
	wakeupTopID := "22222222-2222-7222-8222-222222222222"
	wakeupThreadRun := f.fx.Task(t, util.UUIDToString(f.agentID), testutil.Cols{
		"runtime_id":         util.UUIDToString(f.runtimeID),
		"issue_id":           f.issueID,
		"status":             "running",
		"trigger_comment_id": replyA,
		"trigger_summary":    "Wakeup: monitor Thread A",
		"context":            fmt.Sprintf(`{"wakeup_id":%q}`, wakeupThreadID),
		"started_at":         testutil.Raw("now()"),
	})
	wakeupTopRun := f.fx.Task(t, util.UUIDToString(f.agentID), testutil.Cols{
		"runtime_id":      util.UUIDToString(f.runtimeID),
		"issue_id":        f.issueID,
		"status":          "running",
		"trigger_summary": "Wakeup: monitor issue",
		"context":         fmt.Sprintf(`{"wakeup_id":%q}`, wakeupTopID),
		"started_at":      testutil.Raw("now()"),
	})
	siblingsWithWakeups, err := q.ListActiveIssueSiblingTasks(ctx, db.ListActiveIssueSiblingTasksParams{
		IssueID:       issueUUID,
		ExcludeTaskID: util.MustParseUUID(runB),
		WorkspaceID:   wsUUID,
	})
	if err != nil {
		t.Fatalf("ListActiveIssueSiblingTasks with wakeups failed: %v", err)
	}
	foundWakeupThread, foundWakeupTop := false, false
	for _, s := range siblingsWithWakeups {
		switch util.UUIDToString(s.ID) {
		case wakeupThreadRun:
			foundWakeupThread = true
			if s.WakeupID != wakeupThreadID {
				t.Fatalf("expected wakeup_id=%s, got %q", wakeupThreadID, s.WakeupID)
			}
			if util.UUIDToString(s.CommentThreadID) != commentA {
				t.Fatalf("expected thread-bound wakeup comment_thread_id=%s (not wakeup_id), got %q", commentA, util.UUIDToString(s.CommentThreadID))
			}
		case wakeupTopRun:
			foundWakeupTop = true
			if s.WakeupID != wakeupTopID {
				t.Fatalf("expected wakeup_id=%s, got %q", wakeupTopID, s.WakeupID)
			}
			if s.CommentThreadID.Valid {
				t.Fatalf("expected top-level wakeup comment_thread_id to be NULL, got %q", util.UUIDToString(s.CommentThreadID))
			}
		}
	}
	if !foundWakeupThread || !foundWakeupTop {
		t.Fatalf("expected both wakeup sibling runs in results, foundThread=%v foundTop=%v", foundWakeupThread, foundWakeupTop)
	}

	// Must-fix #3: GetLastTaskSession excludes a pre-upgrade shared session
	// when another lane that historically used it currently has an active task
	// (even while dispatched before session_id is pinned).
	f2 := newClaimDecisionFixture(t, 4)
	issue2UUID := util.MustParseUUID(f2.issueID)
	thread2A := f2.fx.Comment(t, f2.issueID, "Shared history thread A")
	thread2AUUID := util.MustParseUUID(thread2A)
	// Both assignment lane (NULL) and Thread A share historical session S1.
	f2.fx.Task(t, util.UUIDToString(f2.agentID), testutil.Cols{
		"runtime_id":   util.UUIDToString(f2.runtimeID),
		"issue_id":     f2.issueID,
		"status":       "completed",
		"session_id":   "sess-shared-preupgrade",
		"work_dir":     "/ws/shared/workdir",
		"started_at":   testutil.Raw("now() - interval '10 minutes'"),
		"completed_at": testutil.Raw("now() - interval '9 minutes'"),
	})
	f2.fx.Task(t, util.UUIDToString(f2.agentID), testutil.Cols{
		"runtime_id":         util.UUIDToString(f2.runtimeID),
		"issue_id":           f2.issueID,
		"status":             "completed",
		"session_id":         "sess-shared-preupgrade",
		"work_dir":           "/ws/shared/workdir",
		"trigger_comment_id": thread2A,
		"started_at":         testutil.Raw("now() - interval '8 minutes'"),
		"completed_at":       testutil.Raw("now() - interval '7 minutes'"),
	})
	// Assignment lane is now dispatched (session_id still NULL mid-startup).
	f2.fx.Task(t, util.UUIDToString(f2.agentID), testutil.Cols{
		"runtime_id": util.UUIDToString(f2.runtimeID),
		"issue_id":   f2.issueID,
		"status":     "dispatched",
	})
	if _, err := q.GetLastTaskSession(ctx, db.GetLastTaskSessionParams{
		AgentID:         f2.agentID,
		IssueID:         issue2UUID,
		ThreadScoped:    true,
		CommentThreadID: thread2AUUID,
	}); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("expected shared session to be excluded while other lane is active, got err=%v", err)
	}
	_ = pgtype.UUID{}
}

func TestClaimTasksForRuntimes_ThreadConcurrencyRoundRobin(t *testing.T) {
	ctx := context.Background()

	// 1. Burst of 3 distinct queued comment threads + 1 queued follow-up on an
	// already-running thread for the same agent on one issue: a
	// thread-concurrency-capable daemon claims all 3 distinct threads in ONE
	// batch call while leaving the same-thread follow-up serialized in queued.
	f := newClaimDecisionFixture(t, 6)
	c0 := f.fx.Comment(t, f.issueID, "Running thread 0")
	c0Reply := f.fx.Comment(t, f.issueID, "Running thread 0 follow-up", testutil.Cols{"parent_id": c0})
	c1 := f.fx.Comment(t, f.issueID, "Burst thread 1")
	c2 := f.fx.Comment(t, f.issueID, "Burst thread 2")
	c3 := f.fx.Comment(t, f.issueID, "Burst thread 3")

	f.fx.Task(t, util.UUIDToString(f.agentID), testutil.Cols{
		"runtime_id":         util.UUIDToString(f.runtimeID),
		"issue_id":           f.issueID,
		"status":             "running",
		"trigger_comment_id": c0,
	})
	t0Followup := f.fx.Task(t, util.UUIDToString(f.agentID), testutil.Cols{
		"runtime_id":         util.UUIDToString(f.runtimeID),
		"issue_id":           f.issueID,
		"status":             "queued",
		"trigger_comment_id": c0Reply,
	})
	t1 := f.fx.Task(t, util.UUIDToString(f.agentID), testutil.Cols{
		"runtime_id":         util.UUIDToString(f.runtimeID),
		"issue_id":           f.issueID,
		"status":             "queued",
		"trigger_comment_id": c1,
	})
	t2 := f.fx.Task(t, util.UUIDToString(f.agentID), testutil.Cols{
		"runtime_id":         util.UUIDToString(f.runtimeID),
		"issue_id":           f.issueID,
		"status":             "queued",
		"trigger_comment_id": c2,
	})
	t3 := f.fx.Task(t, util.UUIDToString(f.agentID), testutil.Cols{
		"runtime_id":         util.UUIDToString(f.runtimeID),
		"issue_id":           f.issueID,
		"status":             "queued",
		"trigger_comment_id": c3,
	})

	claimed, _, err := f.svc.ClaimTasksForRuntimes(WithThreadConcurrency(ctx, true), []pgtype.UUID{f.runtimeID}, 10)
	if err != nil {
		t.Fatalf("batch claim failed: %v", err)
	}
	if len(claimed) != 3 {
		t.Fatalf("expected 3 distinct threads claimed in a single batch, got %d", len(claimed))
	}
	claimedIDs := map[string]bool{}
	for _, task := range claimed {
		claimedIDs[util.UUIDToString(task.ID)] = true
	}
	for _, want := range []string{t1, t2, t3} {
		if !claimedIDs[want] {
			t.Fatalf("expected task %s in single-batch claim, got %v", want, claimedIDs)
		}
	}
	if claimedIDs[t0Followup] {
		t.Fatalf("expected same-thread follow-up %s to stay serialized, but it was claimed", t0Followup)
	}

	// 2. Cross-agent fairness: Agent A has 3 queued threads, Agent B has 1 queued
	// task, and maxTasks = 2. Pass 1 must serve both agents once before Pass 2
	// grants Agent A a second task.
	fFair := newClaimDecisionFixture(t, 6)
	agentBStr := fFair.fx.Agent(t, "Fair Agent B", util.UUIDToString(fFair.runtimeID), testutil.Cols{
		"max_concurrent_tasks": 4,
	})
	fairC1 := fFair.fx.Comment(t, fFair.issueID, "Fair A thread 1")
	fairC2 := fFair.fx.Comment(t, fFair.issueID, "Fair A thread 2")
	fairC3 := fFair.fx.Comment(t, fFair.issueID, "Fair A thread 3")
	fairBComment := fFair.fx.Comment(t, fFair.issueID, "Fair B thread")

	for _, cid := range []string{fairC1, fairC2, fairC3} {
		fFair.fx.Task(t, util.UUIDToString(fFair.agentID), testutil.Cols{
			"runtime_id":         util.UUIDToString(fFair.runtimeID),
			"issue_id":           fFair.issueID,
			"status":             "queued",
			"trigger_comment_id": cid,
		})
	}
	fFair.fx.Task(t, agentBStr, testutil.Cols{
		"runtime_id":         util.UUIDToString(fFair.runtimeID),
		"issue_id":           fFair.issueID,
		"status":             "queued",
		"trigger_comment_id": fairBComment,
	})

	fairClaimed, _, err := fFair.svc.ClaimTasksForRuntimes(WithThreadConcurrency(ctx, true), []pgtype.UUID{fFair.runtimeID}, 2)
	if err != nil {
		t.Fatalf("fairness batch claim failed: %v", err)
	}
	if len(fairClaimed) != 2 {
		t.Fatalf("expected 2 claimed tasks under maxTasks=2, got %d", len(fairClaimed))
	}
	perAgent := map[string]int{}
	for _, task := range fairClaimed {
		perAgent[util.UUIDToString(task.AgentID)]++
	}
	if perAgent[util.UUIDToString(fFair.agentID)] != 1 || perAgent[agentBStr] != 1 {
		t.Fatalf("expected round-robin fairness (1 for A, 1 for B), got %v", perAgent)
	}

	// 3. Legacy caller (thread-concurrency capability absent) retains the
	// single-pass one-attempt-per-agent behavior.
	fLegacy := newClaimDecisionFixture(t, 6)
	lc1 := fLegacy.fx.Comment(t, fLegacy.issueID, "Legacy thread 1")
	lc2 := fLegacy.fx.Comment(t, fLegacy.issueID, "Legacy thread 2")
	fLegacy.fx.Task(t, util.UUIDToString(fLegacy.agentID), testutil.Cols{
		"runtime_id":         util.UUIDToString(fLegacy.runtimeID),
		"issue_id":           fLegacy.issueID,
		"status":             "queued",
		"trigger_comment_id": lc1,
	})
	fLegacy.fx.Task(t, util.UUIDToString(fLegacy.agentID), testutil.Cols{
		"runtime_id":         util.UUIDToString(fLegacy.runtimeID),
		"issue_id":           fLegacy.issueID,
		"status":             "queued",
		"trigger_comment_id": lc2,
	})
	legacyClaimed, _, err := fLegacy.svc.ClaimTasksForRuntimes(ctx, []pgtype.UUID{fLegacy.runtimeID}, 10)
	if err != nil {
		t.Fatalf("legacy batch claim failed: %v", err)
	}
	if len(legacyClaimed) != 1 {
		t.Fatalf("expected legacy batch claim to take 1 task per agent, got %d", len(legacyClaimed))
	}
}
