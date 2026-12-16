package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type turnSettlementFixture struct {
	f              *testutil.Fixture
	onlineRuntime  string
	offlineRuntime string
	squadID        string
	leaderID       string
	workerA        string
	workerB        string
	outsideID      string
}

func newTurnSettlementFixture(t *testing.T) turnSettlementFixture {
	t.Helper()
	f := workspaceFixture(t)
	onlineRuntime := f.Runtime(t, "turn-settle-online", testutil.Cols{"status": "online"})
	offlineRuntime := f.Runtime(t, "turn-settle-offline", testutil.Cols{"status": "offline"})
	leaderID := f.Agent(t, "turn-settle-leader", onlineRuntime)
	workerA := f.Agent(t, "turn-settle-worker-a", onlineRuntime)
	workerB := f.Agent(t, "turn-settle-worker-b", onlineRuntime)
	outsideID := f.Agent(t, "turn-settle-outside", onlineRuntime)
	squadID := f.Squad(t, "turn-settle-squad", leaderID)
	f.SquadMember(t, squadID, "agent", leaderID)
	f.SquadMember(t, squadID, "agent", workerA)
	f.SquadMember(t, squadID, "agent", workerB)
	return turnSettlementFixture{
		f: f, onlineRuntime: onlineRuntime, offlineRuntime: offlineRuntime,
		squadID: squadID, leaderID: leaderID, workerA: workerA, workerB: workerB, outsideID: outsideID,
	}
}

func agentMention(id string) string  { return fmt.Sprintf("[@A](mention://agent/%s)", id) }
func memberMention(id string) string { return fmt.Sprintf("[@M](mention://member/%s)", id) }

func publishAgentCommentEvent(bus *events.Bus, issueID, commentID, authorID, content, commentType string, sourceTaskID *string) {
	if commentType == "" {
		commentType = "comment"
	}
	bus.Publish(events.Event{
		Type:        protocol.EventCommentCreated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "agent",
		ActorID:     authorID,
		Payload: map[string]any{
			"comment": handler.CommentResponse{
				ID: commentID, IssueID: issueID, AuthorType: "agent",
				AuthorID: authorID, Content: content, Type: commentType,
				SourceTaskID: sourceTaskID,
			},
			"issue_title":  "turn settlement",
			"issue_status": "in_progress",
		},
	})
}

func publishTaskCompletedEvent(bus *events.Bus, issueID, agentID, taskID string) {
	bus.Publish(events.Event{
		Type:        protocol.EventTaskCompleted,
		WorkspaceID: testWorkspaceID,
		ActorType:   "system",
		Payload:     map[string]any{"task_id": taskID, "agent_id": agentID, "issue_id": issueID},
	})
}

func publishTaskFailedEvent(bus *events.Bus, issueID, agentID, taskID string, retryPending bool) {
	bus.Publish(events.Event{
		Type:        protocol.EventTaskFailed,
		WorkspaceID: testWorkspaceID,
		ActorType:   "system",
		Payload: map[string]any{
			"task_id":       taskID,
			"agent_id":      agentID,
			"issue_id":      issueID,
			"retry_pending": retryPending,
		},
	})
}

func countInboxRowsByType(t *testing.T, recipientID, issueID, notifType string) int {
	t.Helper()
	var n int
	if err := testPool.QueryRow(context.Background(), `
		SELECT count(*) FROM inbox_item
		WHERE recipient_type = 'member' AND recipient_id = $1 AND issue_id = $2 AND type = $3
	`, recipientID, issueID, notifType).Scan(&n); err != nil {
		t.Fatalf("count inbox rows: %v", err)
	}
	return n
}

func newTurnTestBus(t *testing.T) *events.Bus {
	t.Helper()
	bus := events.New()
	registerSubscriberListeners(bus, testPool)
	registerNotificationListeners(bus, testPool)
	registerIssueUnreadListeners(bus, db.New(testPool))
	return bus
}

// TestTurnSettlement_DirectHandoffAndMultiHopChain verifies the core
// Turn-Boundary guarantee (MUL-10815):
//   - Human reply triggers workerA -> workerA hands off to @workerB (queued)
//     -> silent for default user (0 inbox, 0 unread); live for opt-in user.
//   - workerB hands off to outsideID (queued) -> still silent for default user.
//   - outsideID finishes -> hands back to leader (queued) -> leader exits with
//     no_action and no more active work -> settles ONCE delivering outsideID's
//     final report to default user, zero duplicates for opt-in user, and lights
//     issue_unread attributed to outsideID's run.
func TestTurnSettlement_DirectHandoffAndMultiHopChain(t *testing.T) {
	bus := newTurnTestBus(t)
	fx := newTurnSettlementFixture(t)

	quietEmail := "turn-settle-quiet@multica.ai"
	quietID := createNotificationMember(t, quietEmail)
	t.Cleanup(func() { cleanupTestUser(t, quietEmail) })

	verboseEmail := "turn-settle-verbose@multica.ai"
	verboseID := createNotificationMember(t, verboseEmail)
	t.Cleanup(func() { cleanupTestUser(t, verboseEmail) })
	setNotificationPref(t, verboseID, inbox.SquadHandoffsPref, "all")

	issueID := fx.f.Issue(t, "direct handoff chain", testutil.Cols{
		"assignee_type": "squad", "assignee_id": fx.squadID,
	})
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issueID)
	})
	// Default user is creator under default others_issues=key_updates (tests
	// bystander tier fix too: creator never commented in the handoff thread).
	addTestSubscriber(t, issueID, "member", quietID, "creator")
	addTestSubscriber(t, issueID, "member", verboseID, "manual")

	// Human replies to workerA; workerA runs and hands off to @workerB.
	humanAsk := fx.f.Comment(t, issueID, "go with option A", testutil.Cols{"author_id": verboseID})
	taskA := fx.f.Task(t, fx.workerA, testutil.Cols{
		"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "completed", "trigger_comment_id": humanAsk,
	})
	commentA := fx.f.Comment(t, issueID, agentMention(fx.workerB)+" please review", testutil.Cols{
		"author_type": "agent", "author_id": fx.workerA, "source_task_id": taskA,
	})
	taskB := fx.f.Task(t, fx.workerB, testutil.Cols{
		"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "queued", "trigger_comment_id": commentA,
	})
	publishAgentCommentEvent(bus, issueID, commentA, fx.workerA, agentMention(fx.workerB)+" please review", "comment", &taskA)
	publishTaskCompletedEvent(bus, issueID, fx.workerA, taskA)

	if got := countInboxRowsByType(t, quietID, issueID, "new_comment"); got != 0 {
		t.Fatalf("quiet user got %d inbox rows during handoff to workerB, want 0", got)
	}
	if got := countInboxRowsByType(t, verboseID, issueID, "new_comment"); got != 1 {
		t.Fatalf("verbose user got %d inbox rows, want 1", got)
	}
	if got := issueUnreadRows(t, issueID); len(got) != 0 {
		t.Fatalf("issue marked unread while workerB is queued: %v", got)
	}

	// workerB finishes and hands off to outsideID.
	_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed' WHERE id = $1`, taskB)
	commentB := fx.f.Comment(t, issueID, agentMention(fx.outsideID)+" run final check", testutil.Cols{
		"author_type": "agent", "author_id": fx.workerB, "source_task_id": taskB,
	})
	taskOut := fx.f.Task(t, fx.outsideID, testutil.Cols{
		"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running", "trigger_comment_id": commentB,
	})
	publishAgentCommentEvent(bus, issueID, commentB, fx.workerB, agentMention(fx.outsideID)+" run final check", "comment", &taskB)
	publishTaskCompletedEvent(bus, issueID, fx.workerB, taskB)

	if got := countInboxRowsByType(t, quietID, issueID, "new_comment"); got != 0 {
		t.Fatalf("quiet user got %d inbox rows while outsideID is running, want 0", got)
	}

	// outsideID finishes and posts final report; leader is queued to wrap up.
	_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed' WHERE id = $1`, taskOut)
	finalReport := "PR #42 merged and verified."
	commentOut := fx.f.Comment(t, issueID, finalReport, testutil.Cols{
		"author_type": "agent", "author_id": fx.outsideID, "source_task_id": taskOut,
	})
	taskLeader := fx.f.Task(t, fx.leaderID, testutil.Cols{
		"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running",
		"is_leader_task": true, "squad_id": fx.squadID, "trigger_comment_id": commentOut,
	})
	publishAgentCommentEvent(bus, issueID, commentOut, fx.outsideID, finalReport, "comment", &taskOut)
	publishTaskCompletedEvent(bus, issueID, fx.outsideID, taskOut)

	if got := countInboxRowsByType(t, quietID, issueID, "new_comment"); got != 0 {
		t.Fatalf("quiet user got %d inbox rows while leader is running, want 0", got)
	}

	// Leader records no_action and completes: active work drops to 0 -> settle once!
	noActionDetails, _ := json.Marshal(map[string]string{
		"squad_id": fx.squadID, "task_id": taskLeader, "outcome": "no_action", "reason": "wrapped up",
	})
	fx.f.Insert(t, "activity_log", testutil.Cols{
		"id": util.UUIDToString(dbid.NewV7()), "workspace_id": testWorkspaceID, "issue_id": issueID,
		"actor_type": "agent", "actor_id": fx.leaderID, "action": "squad_leader_evaluated", "details": string(noActionDetails),
	})
	_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed' WHERE id = $1`, taskLeader)
	publishTaskCompletedEvent(bus, issueID, fx.leaderID, taskLeader)

	if got := countInboxRowsByType(t, quietID, issueID, "new_comment"); got != 1 {
		t.Fatalf("quiet creator got %d settled rows, want 1", got)
	}
	// Verbose user received commentA, commentB, commentOut live (3), and must NOT
	// receive a 4th duplicate on settlement.
	if got := countInboxRowsByType(t, verboseID, issueID, "new_comment"); got != 3 {
		t.Fatalf("verbose user got %d rows, want 3 (no settlement duplicate)", got)
	}
	unread := issueUnreadRows(t, issueID)
	if row := unread[quietID]; row != [2]string{"completed", taskOut} {
		t.Fatalf("quiet unread = %v, want [completed %s] (attributed to worker report)", row, taskOut)
	}
}

// TestTurnSettlement_ExplicitMentionAndNullSourceTaskDeliverImmediately verifies
// that explicit @member callouts and taskless (source_task_id IS NULL) agent
// comments deliver right away and do not duplicate on task completion.
func TestTurnSettlement_ExplicitMentionAndNullSourceTaskDeliverImmediately(t *testing.T) {
	bus := newTurnTestBus(t)
	fx := newTurnSettlementFixture(t)

	userEmail := "turn-settle-immediate@multica.ai"
	userID := createNotificationMember(t, userEmail)
	t.Cleanup(func() { cleanupTestUser(t, userEmail) })

	// Case 1: explicit @member mention delivers immediately and does not double-notify on completion.
	issue1 := fx.f.Issue(t, "explicit mention")
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issue1)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, issue1)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issue1)
	})
	addTestSubscriber(t, issue1, "member", userID, "manual")

	task1 := fx.f.Task(t, fx.workerA, testutil.Cols{
		"runtime_id": fx.onlineRuntime, "issue_id": issue1, "status": "running",
	})
	content1 := memberMention(userID) + " please approve"
	comment1 := fx.f.Comment(t, issue1, content1, testutil.Cols{
		"author_type": "agent", "author_id": fx.workerA, "source_task_id": task1,
	})
	publishAgentCommentEvent(bus, issue1, comment1, fx.workerA, content1, "comment", &task1)

	if got := countInboxRowsByType(t, userID, issue1, "mentioned"); got != 1 {
		t.Fatalf("expected 1 immediate mentioned row, got %d", got)
	}
	_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed' WHERE id = $1`, task1)
	publishTaskCompletedEvent(bus, issue1, fx.workerA, task1)

	if got := countInboxRowsByType(t, userID, issue1, "new_comment"); got != 0 {
		t.Fatalf("explicit mention must not duplicate as new_comment on settlement, got %d", got)
	}

	// Case 2: source_task_id IS NULL agent comment delivers immediately (MUL-10815).
	issue2 := fx.f.Issue(t, "null source task")
	t.Cleanup(func() { cleanupInboxForIssue(t, issue2) })
	addTestSubscriber(t, issue2, "member", userID, "manual")

	comment2 := fx.f.Comment(t, issue2, "out-of-band agent note", testutil.Cols{
		"author_type": "agent", "author_id": fx.workerA,
	})
	publishAgentCommentEvent(bus, issue2, comment2, fx.workerA, "out-of-band agent note", "comment", nil)

	if got := countInboxRowsByType(t, userID, issue2, "new_comment"); got != 1 {
		t.Fatalf("agent comment with source_task_id IS NULL must notify immediately, got %d", got)
	}
}

// TestTurnSettlement_ActiveWorkGating verifies active-work gating rules
// (MUL-10815):
//   - unexpired one-shot wakeup with expires_at blocks settlement & unread;
//   - wakeup without expires_at or continuous wakeup does NOT block;
//   - queued task on offline runtime does NOT block;
//   - child_done blocks only while an open child has an active task.
func TestTurnSettlement_ActiveWorkGating(t *testing.T) {
	bus := newTurnTestBus(t)
	fx := newTurnSettlementFixture(t)

	userEmail := "turn-settle-gating@multica.ai"
	userID := createNotificationMember(t, userEmail)
	t.Cleanup(func() { cleanupTestUser(t, userEmail) })

	t.Run("one-shot wakeup with expires_at holds settlement, then sweeper settles after expiry", func(t *testing.T) {
		issueID := fx.f.Issue(t, "ci wakeup gate")
		t.Cleanup(func() {
			cleanupInboxForIssue(t, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issueID)
		})
		addTestSubscriber(t, issueID, "member", userID, "manual")

		taskID := fx.f.Task(t, fx.leaderID, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "completed",
		})
		commentID := fx.f.Comment(t, issueID, "waiting on CI", testutil.Cols{
			"author_type": "agent", "author_id": fx.leaderID, "source_task_id": taskID,
		})
		wakeupID := util.UUIDToString(dbid.NewV7())
		fx.f.Insert(t, "issue_wakeup", testutil.Cols{
			"id": wakeupID, "workspace_id": testWorkspaceID, "issue_id": issueID,
			"agent_id": fx.leaderID, "created_by": testUserID, "source_task_id": taskID,
			"instruction": "check CI", "kind": "event", "mode": "once",
			"expires_at": time.Now().Add(time.Hour), "enabled": true,
		})

		publishAgentCommentEvent(bus, issueID, commentID, fx.leaderID, "waiting on CI", "comment", &taskID)
		publishTaskCompletedEvent(bus, issueID, fx.leaderID, taskID)

		if got := countInboxRowsByType(t, userID, issueID, "new_comment"); got != 0 {
			t.Fatalf("unexpired one-shot wakeup must hold settlement, got %d", got)
		}
		if got := issueUnreadRows(t, issueID); len(got) != 0 {
			t.Fatalf("unexpired one-shot wakeup must suppress unread dot, got %v", got)
		}

		// Once the wakeup expires (without firing a task), the sweeper self-heals.
		_, _ = testPool.Exec(context.Background(), `UPDATE issue_wakeup SET expires_at = now() - interval '1 minute' WHERE id = $1`, wakeupID)
		if _, err := sweepPendingIssueNotifications(context.Background(), testPool, db.New(testPool), dbreader.NewPrimaryOnly(db.New(testPool)), bus, time.Now()); err != nil {
			t.Fatalf("sweeper failed: %v", err)
		}
		if got := countInboxRowsByType(t, userID, issueID, "new_comment"); got != 1 {
			t.Fatalf("expected 1 settled row after wakeup expiry, got %d", got)
		}
		if got := issueUnreadRows(t, issueID); len(got) != 1 {
			t.Fatalf("expected unread dot after sweeper settlement, got %v", got)
		}
	})

	t.Run("wakeup without expires_at and offline-runtime queued task do not block settlement", func(t *testing.T) {
		issueID := fx.f.Issue(t, "stale wakeup and offline queue")
		t.Cleanup(func() {
			cleanupInboxForIssue(t, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issueID)
		})
		addTestSubscriber(t, issueID, "member", userID, "manual")

		// Stale wakeup with NO expires_at (must be ignored).
		fx.f.Insert(t, "issue_wakeup", testutil.Cols{
			"id": util.UUIDToString(dbid.NewV7()), "workspace_id": testWorkspaceID, "issue_id": issueID,
			"agent_id": fx.leaderID, "created_by": testUserID,
			"instruction": "stale", "kind": "event", "mode": "once", "enabled": true,
		})
		// Queued task on an OFFLINE runtime (must not block settlement).
		fx.f.Task(t, fx.workerB, testutil.Cols{
			"runtime_id": fx.offlineRuntime, "issue_id": issueID, "status": "queued",
		})

		taskID := fx.f.Task(t, fx.workerA, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "completed",
		})
		commentID := fx.f.Comment(t, issueID, "done!", testutil.Cols{
			"author_type": "agent", "author_id": fx.workerA, "source_task_id": taskID,
		})
		publishAgentCommentEvent(bus, issueID, commentID, fx.workerA, "done!", "comment", &taskID)
		publishTaskCompletedEvent(bus, issueID, fx.workerA, taskID)

		if got := countInboxRowsByType(t, userID, issueID, "new_comment"); got != 1 {
			t.Fatalf("stale wakeup / offline queued task must not block settlement, got %d", got)
		}
	})

	t.Run("undispatched delegated recovery signal does not hold settlement", func(t *testing.T) {
		issueID := fx.f.Issue(t, "stale recovery signal")
		t.Cleanup(func() {
			cleanupInboxForIssue(t, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issueID)
		})
		addTestSubscriber(t, issueID, "member", userID, "manual")

		// An earlier worker failure left a recovery signal that was never
		// dispatched (no recovery task exists), so recovery_settled_at stays
		// NULL (MUL-10967).
		failedTask := fx.f.Task(t, fx.workerA, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "failed",
		})
		fx.f.Comment(t, issueID, "Delegated task failed; recovering", testutil.Cols{
			"author_type": "system", "author_id": "00000000-0000-0000-0000-000000000000",
			"type": "progress_update", "source_task_id": failedTask,
		})

		taskID := fx.f.Task(t, fx.leaderID, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "completed",
		})
		commentID := fx.f.Comment(t, issueID, "final report", testutil.Cols{
			"author_type": "agent", "author_id": fx.leaderID, "source_task_id": taskID,
		})
		publishAgentCommentEvent(bus, issueID, commentID, fx.leaderID, "final report", "comment", &taskID)
		publishTaskCompletedEvent(bus, issueID, fx.leaderID, taskID)

		if got := countInboxRowsByType(t, userID, issueID, "new_comment"); got != 1 {
			t.Fatalf("undispatched recovery signal must not hold settlement, got %d", got)
		}
		if row := issueUnreadRows(t, issueID)[userID]; row != [2]string{"completed", taskID} {
			t.Fatalf("unread = %v, want [completed %s]", row, taskID)
		}
	})

	t.Run("sweeper confirms an idle replica answer on primary and waits on check errors", func(t *testing.T) {
		issueID := fx.f.Issue(t, "lagging replica")
		t.Cleanup(func() {
			cleanupInboxForIssue(t, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issueID)
		})
		addTestSubscriber(t, issueID, "member", userID, "manual")

		running := fx.f.Task(t, fx.workerB, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running",
		})
		taskA := fx.f.Task(t, fx.workerA, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "completed",
		})
		commentA := fx.f.Comment(t, issueID, "handing off", testutil.Cols{
			"author_type": "agent", "author_id": fx.workerA, "source_task_id": taskA,
		})
		publishAgentCommentEvent(bus, issueID, commentA, fx.workerA, "handing off", "comment", &taskA)
		publishTaskCompletedEvent(bus, issueID, fx.workerA, taskA)

		sweep := func(replica fakeReplica) {
			t.Helper()
			reads := dbreader.New(db.New(testPool), replica, nil)
			if _, err := sweepPendingIssueNotifications(context.Background(), testPool, db.New(testPool), reads, bus, time.Now()); err != nil {
				t.Fatalf("sweep: %v", err)
			}
		}

		// The replica has not seen the running task yet; primary has.
		sweep(fakeReplica{})
		if got := countInboxRowsByType(t, userID, issueID, "new_comment"); got != 0 {
			t.Fatalf("a lagging replica must not settle a busy issue, got %d", got)
		}

		// The work is done, but the check fails on the replica without a
		// primary fallback (statement timeout): wait for the next sweep.
		_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed' WHERE id = $1`, running)
		sweep(fakeReplica{err: &pgconn.PgError{Code: "57014", Message: "canceling statement due to statement timeout"}})
		if got := countInboxRowsByType(t, userID, issueID, "new_comment"); got != 0 {
			t.Fatalf("a failed active-work check must not settle, got %d", got)
		}

		sweep(fakeReplica{})
		if got := countInboxRowsByType(t, userID, issueID, "new_comment"); got != 1 {
			t.Fatalf("idle on replica and primary must settle once, got %d", got)
		}
	})

	t.Run("max-silence 60m sweeper force-settles even with active task", func(t *testing.T) {
		issueID := fx.f.Issue(t, "max silence fallback")
		t.Cleanup(func() {
			cleanupInboxForIssue(t, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issueID)
		})
		addTestSubscriber(t, issueID, "member", userID, "manual")

		// Another agent is still running on the issue.
		fx.f.Task(t, fx.workerB, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running",
		})
		taskA := fx.f.Task(t, fx.workerA, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "completed",
		})
		commentA := fx.f.Comment(t, issueID, "part 1 finished", testutil.Cols{
			"author_type": "agent", "author_id": fx.workerA, "source_task_id": taskA,
		})
		publishAgentCommentEvent(bus, issueID, commentA, fx.workerA, "part 1 finished", "comment", &taskA)
		publishTaskCompletedEvent(bus, issueID, fx.workerA, taskA)

		if got := countInboxRowsByType(t, userID, issueID, "new_comment"); got != 0 {
			t.Fatalf("expected held before 60m, got %d", got)
		}

		// Simulate pending_since > 60m ago.
		_, _ = testPool.Exec(context.Background(), `
			UPDATE issue_notify_cursor SET pending_since = now() - interval '61 minutes' WHERE issue_id = $1
		`, issueID)
		if _, err := sweepPendingIssueNotifications(context.Background(), testPool, db.New(testPool), dbreader.NewPrimaryOnly(db.New(testPool)), bus, time.Now()); err != nil {
			t.Fatalf("max-silence sweep failed: %v", err)
		}
		if got := countInboxRowsByType(t, userID, issueID, "new_comment"); got != 1 {
			t.Fatalf("expected 1 force-settled row after 60m, got %d", got)
		}
	})

	t.Run("child_done system rule holds settlement only while an open child has an active task", func(t *testing.T) {
		parentID := fx.f.Issue(t, "parent with child_done")
		childID := fx.f.Issue(t, "open child", testutil.Cols{"parent_issue_id": parentID, "status": "in_progress"})
		t.Cleanup(func() {
			cleanupInboxForIssue(t, parentID)
			cleanupInboxForIssue(t, childID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id IN ($1, $2)`, parentID, childID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id IN ($1, $2)`, parentID, childID)
		})
		addTestSubscriber(t, parentID, "member", userID, "manual")

		fx.f.Insert(t, "issue_wakeup", testutil.Cols{
			"id": util.UUIDToString(dbid.NewV7()), "workspace_id": testWorkspaceID, "issue_id": parentID,
			"agent_id": fx.leaderID, "created_by": testUserID,
			"instruction": "child done", "kind": "event", "mode": "continuous",
			"system_rule": "child_done", "enabled": true,
		})
		childTask := fx.f.Task(t, fx.workerB, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": childID, "status": "running",
		})

		parentTask := fx.f.Task(t, fx.leaderID, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": parentID, "status": "completed",
		})
		parentComment := fx.f.Comment(t, parentID, "dispatched child", testutil.Cols{
			"author_type": "agent", "author_id": fx.leaderID, "source_task_id": parentTask,
		})
		publishAgentCommentEvent(bus, parentID, parentComment, fx.leaderID, "dispatched child", "comment", &parentTask)
		publishTaskCompletedEvent(bus, parentID, fx.leaderID, parentTask)

		if got := countInboxRowsByType(t, userID, parentID, "new_comment"); got != 0 {
			t.Fatalf("active child task under child_done must hold parent settlement, got %d", got)
		}

		// Once the child task finishes (even if child stays open in in_review),
		// parent is no longer autonomously continuing and settles cleanly.
		_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed' WHERE id = $1`, childTask)
		_, _ = testPool.Exec(context.Background(), `UPDATE issue SET status = 'in_review' WHERE id = $1`, childID)
		publishTaskCompletedEvent(bus, parentID, fx.leaderID, parentTask)

		if got := countInboxRowsByType(t, userID, parentID, "new_comment"); got != 1 {
			t.Fatalf("idle open child must not hold parent settlement, got %d", got)
		}
	})
}

// TestTurnSettlement_ConcurrentCompletionsIdempotent verifies that two tasks
// completing concurrently on the same issue settle the cursor once (MUL-10815).
func TestTurnSettlement_ConcurrentCompletionsIdempotent(t *testing.T) {
	bus := newTurnTestBus(t)
	fx := newTurnSettlementFixture(t)

	userEmail := "turn-settle-race@multica.ai"
	userID := createNotificationMember(t, userEmail)
	t.Cleanup(func() { cleanupTestUser(t, userEmail) })

	issueID := fx.f.Issue(t, "concurrent settle")
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issueID)
	})
	addTestSubscriber(t, issueID, "member", userID, "manual")

	taskA := fx.f.Task(t, fx.workerA, testutil.Cols{
		"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "completed",
	})
	taskB := fx.f.Task(t, fx.workerB, testutil.Cols{
		"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "completed",
	})
	commentB := fx.f.Comment(t, issueID, "final answer", testutil.Cols{
		"author_type": "agent", "author_id": fx.workerB, "source_task_id": taskB,
	})
	publishAgentCommentEvent(bus, issueID, commentB, fx.workerB, "final answer", "comment", &taskB)

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		publishTaskCompletedEvent(bus, issueID, fx.workerA, taskA)
	}()
	go func() {
		defer wg.Done()
		publishTaskCompletedEvent(bus, issueID, fx.workerB, taskB)
	}()
	wg.Wait()

	if got := countInboxRowsByType(t, userID, issueID, "new_comment"); got != 1 {
		t.Fatalf("concurrent completions produced %d inbox rows, want exactly 1", got)
	}
}

// TestTurnSettlement_FailureBoundaries verifies retry_pending, delegated
// recovery suppression, system diagnostic comment suppression, and terminal
// failure delivery.
func TestTurnSettlement_FailureBoundaries(t *testing.T) {
	bus := newTurnTestBus(t)
	fx := newTurnSettlementFixture(t)

	quietEmail := "turn-fail-quiet@multica.ai"
	quietID := createNotificationMember(t, quietEmail)
	t.Cleanup(func() { cleanupTestUser(t, quietEmail) })

	verboseEmail := "turn-fail-verbose@multica.ai"
	verboseID := createNotificationMember(t, verboseEmail)
	t.Cleanup(func() { cleanupTestUser(t, verboseEmail) })
	setNotificationPref(t, verboseID, inbox.SquadHandoffsPref, "all")

	issueID := fx.f.Issue(t, "failure boundaries", testutil.Cols{
		"assignee_type": "squad", "assignee_id": fx.squadID,
	})
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
	})
	addTestSubscriber(t, issueID, "member", quietID, "creator")
	addTestSubscriber(t, issueID, "member", verboseID, "manual")

	// 1. retry_pending=true: silent for everyone.
	taskRetry := fx.f.Task(t, fx.workerA, testutil.Cols{
		"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "failed",
	})
	publishTaskFailedEvent(bus, issueID, fx.workerA, taskRetry, true)
	if got := countInboxRowsByType(t, quietID, issueID, "task_failed"); got != 0 {
		t.Fatalf("retry_pending=true created %d quiet rows, want 0", got)
	}
	if got := countInboxRowsByType(t, verboseID, issueID, "task_failed"); got != 0 {
		t.Fatalf("retry_pending=true created %d verbose rows, want 0", got)
	}

	// 2. Delegated worker failure with active recovery outbox comment: quiet
	// for default user and no unread dot; visible for verbose opt-in user.
	taskDelegated := fx.f.Task(t, fx.workerA, testutil.Cols{
		"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "failed",
	})
	fx.f.Comment(t, issueID, "Delegated task failed; recovering", testutil.Cols{
		"author_type": "system", "author_id": "00000000-0000-0000-0000-000000000000",
		"type": "progress_update", "source_task_id": taskDelegated,
	})
	// FailTask also writes a type="system" diagnostic comment with author_type="agent".
	diagComment := fx.f.Comment(t, issueID, "exit status 1", testutil.Cols{
		"author_type": "agent", "author_id": fx.workerA, "type": "system", "source_task_id": taskDelegated,
	})
	publishAgentCommentEvent(bus, issueID, diagComment, fx.workerA, "exit status 1", "system", &taskDelegated)
	publishTaskFailedEvent(bus, issueID, fx.workerA, taskDelegated, false)

	if got := countInboxRowsByType(t, quietID, issueID, "new_comment"); got != 0 {
		t.Fatalf("system-type diagnostic comment must not create new_comment, got %d", got)
	}
	if got := countInboxRowsByType(t, quietID, issueID, "task_failed"); got != 0 {
		t.Fatalf("delegated recovery failure must stay silent for quiet user, got %d", got)
	}
	if got := countInboxRowsByType(t, verboseID, issueID, "task_failed"); got != 1 {
		t.Fatalf("delegated recovery failure must reach verbose opt-in user, got %d", got)
	}
	if got := issueUnreadRows(t, issueID); len(got) != 0 {
		t.Fatalf("delegated recovery failure must not mark unread, got %v", got)
	}

	// 3. Unrecovered terminal failure (e.g. leader fails): reaches quiet creator & marks unread!
	taskTerminal := fx.f.Task(t, fx.leaderID, testutil.Cols{
		"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "failed",
	})
	publishTaskFailedEvent(bus, issueID, fx.leaderID, taskTerminal, false)
	if got := countInboxRowsByType(t, quietID, issueID, "task_failed"); got != 1 {
		t.Fatalf("unrecovered terminal failure must reach squad issue creator, got %d", got)
	}
	if row := issueUnreadRows(t, issueID)[quietID]; row != [2]string{"failed", taskTerminal} {
		t.Fatalf("terminal failure unread = %v, want [failed %s]", row, taskTerminal)
	}
}

// TestTurnSettlement_CursorDoesNotFallBackOrRegress verifies that:
//  1. When a squad leader replies to a worker handoff (C1) with an explicit
//     @member report (C2), completing the leader task does NOT fall through to
//     TriggerCommentID (C1) or regress last_settled_comment_id back to C1.
//  2. When concurrent task T1 wrote an older comment (C1) and T2 settled a
//     newer explicit @member comment (C2), T1 completing afterward does NOT
//     re-deliver C1.
func TestTurnSettlement_CursorDoesNotFallBackOrRegress(t *testing.T) {
	bus := newTurnTestBus(t)
	fx := newTurnSettlementFixture(t)

	userEmail := "turn-settle-cursor-monotonic@multica.ai"
	userID := createNotificationMember(t, userEmail)
	t.Cleanup(func() { cleanupTestUser(t, userEmail) })

	t.Run("leader @member report after worker handoff does not resend worker comment", func(t *testing.T) {
		issueID := fx.f.Issue(t, "leader mention after handoff", testutil.Cols{
			"assignee_type": "squad", "assignee_id": fx.squadID,
		})
		t.Cleanup(func() {
			cleanupInboxForIssue(t, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issueID)
		})
		addTestSubscriber(t, issueID, "member", userID, "creator")

		// Worker posts C1 (queued leader keeps active work > 0).
		taskWorker := fx.f.Task(t, fx.workerA, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "completed",
		})
		c1 := fx.f.Comment(t, issueID, "worker handoff details", testutil.Cols{
			"author_type": "agent", "author_id": fx.workerA, "source_task_id": taskWorker,
		})
		taskLeader := fx.f.Task(t, fx.leaderID, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running",
			"is_leader_task": true, "squad_id": fx.squadID, "trigger_comment_id": c1,
		})
		publishAgentCommentEvent(bus, issueID, c1, fx.workerA, "worker handoff details", "comment", &taskWorker)
		publishTaskCompletedEvent(bus, issueID, fx.workerA, taskWorker)

		// Leader posts explicit @member report C2 -> delivers mentioned & settles cursor at C2.
		c2Body := memberMention(userID) + " ready for your decision"
		c2 := fx.f.Comment(t, issueID, c2Body, testutil.Cols{
			"author_type": "agent", "author_id": fx.leaderID, "source_task_id": taskLeader,
		})
		publishAgentCommentEvent(bus, issueID, c2, fx.leaderID, c2Body, "comment", &taskLeader)

		// Leader completes.
		_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed' WHERE id = $1`, taskLeader)
		publishTaskCompletedEvent(bus, issueID, fx.leaderID, taskLeader)

		if got := countInboxRowsByType(t, userID, issueID, "mentioned"); got != 1 {
			t.Fatalf("expected 1 mentioned row for C2, got %d", got)
		}
		if got := countInboxRowsByType(t, userID, issueID, "new_comment"); got != 0 {
			t.Fatalf("leader completion must not resend worker C1 as new_comment, got %d", got)
		}
		var settledID string
		if err := testPool.QueryRow(context.Background(),
			`SELECT last_settled_comment_id::text FROM issue_notify_cursor WHERE issue_id = $1`, issueID,
		).Scan(&settledID); err != nil {
			t.Fatalf("read cursor: %v", err)
		}
		if settledID != c2 {
			t.Fatalf("last_settled_comment_id = %s, want %s (must not regress to C1)", settledID, c2)
		}
	})

	t.Run("older concurrent task completing after newer settled mention does not deliver stale comment", func(t *testing.T) {
		issueID := fx.f.Issue(t, "concurrent monotonic cursor")
		t.Cleanup(func() {
			cleanupInboxForIssue(t, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issueID)
		})
		addTestSubscriber(t, issueID, "member", userID, "manual")

		task1 := fx.f.Task(t, fx.workerA, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running",
		})
		task2 := fx.f.Task(t, fx.workerB, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running",
		})

		// T1 posts older C1.
		c1 := fx.f.Comment(t, issueID, "earlier partial note", testutil.Cols{
			"author_type": "agent", "author_id": fx.workerA, "source_task_id": task1,
		})
		publishAgentCommentEvent(bus, issueID, c1, fx.workerA, "earlier partial note", "comment", &task1)

		// T2 posts newer explicit @member C2 and finishes first.
		c2Body := memberMention(userID) + " complete summary"
		c2 := fx.f.Comment(t, issueID, c2Body, testutil.Cols{
			"author_type": "agent", "author_id": fx.workerB, "source_task_id": task2,
		})
		publishAgentCommentEvent(bus, issueID, c2, fx.workerB, c2Body, "comment", &task2)
		_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed' WHERE id = $1`, task2)
		publishTaskCompletedEvent(bus, issueID, fx.workerB, task2)

		// T1 finishes afterward; C1 predates settled C2 and must not fire.
		_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed' WHERE id = $1`, task1)
		publishTaskCompletedEvent(bus, issueID, fx.workerA, task1)

		if got := countInboxRowsByType(t, userID, issueID, "mentioned"); got != 1 {
			t.Fatalf("expected 1 mentioned row for C2, got %d", got)
		}
		if got := countInboxRowsByType(t, userID, issueID, "new_comment"); got != 0 {
			t.Fatalf("stale C1 must not be delivered after newer C2 settled, got %d", got)
		}
	})
}

// fakeReplica stands in for a read replica: every query answers with one fixed
// IssueHasActiveWork result (false by default, like a replica that has not yet
// seen new work) or with err.
type fakeReplica struct {
	active bool
	err    error
}

func (r fakeReplica) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("fakeReplica: unexpected Exec")
}

func (r fakeReplica) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("fakeReplica: unexpected Query")
}

func (r fakeReplica) QueryRow(context.Context, string, ...any) pgx.Row { return fakeReplicaRow(r) }

func (r fakeReplica) Begin(context.Context) (pgx.Tx, error) { return fakeReplicaTx{r: r}, nil }

// fakeReplicaTx answers the active-work check inside its own transaction the
// way fakeReplica does. Other pgx.Tx methods are not used and would panic.
type fakeReplicaTx struct {
	pgx.Tx
	r fakeReplica
}

func (tx fakeReplicaTx) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, nil
}

func (tx fakeReplicaTx) QueryRow(context.Context, string, ...any) pgx.Row {
	return fakeReplicaRow(tx.r)
}

func (tx fakeReplicaTx) Commit(context.Context) error   { return nil }
func (tx fakeReplicaTx) Rollback(context.Context) error { return nil }

type fakeReplicaRow fakeReplica

func (r fakeReplicaRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	*dest[0].(*bool) = r.active
	return nil
}

// IssueHasActiveWork is expensive to plan, and plan_cache_mode = auto can keep
// choosing a fresh custom plan for it on every call (MUL-11205). The helper
// must reuse one generic plan per connection from the first call and must not
// leave the forced mode on the connection.
func TestIssueHasActiveWorkReusesGenericPlan(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	// A dedicated connection starts with an empty statement cache, so the
	// plan counters below belong to these calls only.
	conn, err := pgx.ConnectConfig(ctx, testPool.Config().ConnConfig.Copy())
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer conn.Close(context.Background())

	const calls = 8
	for i := 0; i < calls; i++ {
		params := db.IssueHasActiveWorkParams{IssueID: dbid.NewV7()}
		if active, err := issueHasActiveWork(ctx, conn, params); err != nil || active {
			t.Fatalf("call %d: active=%v err=%v, want idle for an unknown issue", i, active, err)
		}
	}

	var statement string
	var genericPlans, customPlans int64
	if err := conn.QueryRow(ctx, `
		SELECT statement, generic_plans, custom_plans FROM pg_prepared_statements
		WHERE statement LIKE '-- name: IssueHasActiveWork %'
	`).Scan(&statement, &genericPlans, &customPlans); err != nil {
		t.Fatalf("read plan counters: %v", err)
	}
	if customPlans != 0 || genericPlans != calls {
		t.Fatalf("plans: generic=%d custom=%d, want generic=%d custom=0", genericPlans, customPlans, calls)
	}
	// Every ANALYZE or VACUUM of a table the cached plan reads invalidates it,
	// and autovacuum processes the heartbeat-churned agent_runtime far more
	// often than a pooled connection runs this check (MUL-11289).
	if strings.Contains(statement, "agent_runtime") {
		t.Fatalf("IssueHasActiveWork must not read agent_runtime; leave the runtime check to AnyAgentRuntimeOnline")
	}

	var mode string
	if err := conn.QueryRow(ctx, `SHOW plan_cache_mode`).Scan(&mode); err != nil {
		t.Fatalf("show plan_cache_mode: %v", err)
	}
	if mode != "auto" {
		t.Fatalf("plan_cache_mode leaked past the transaction: %q", mode)
	}
	if err := conn.QueryRow(ctx, `SHOW transaction_isolation`).Scan(&mode); err != nil {
		t.Fatalf("show transaction_isolation: %v", err)
	}
	if mode != "read committed" {
		t.Fatalf("isolation level leaked past the transaction: %q", mode)
	}
}

// IssueHasActiveWork leaves the runtime check to AnyAgentRuntimeOnline
// (MUL-11289). In each place the check looks for work (the issue itself, an
// open child under child_done, an open blocker under blockers_done), queued
// work must count only while its runtime is online or when it has no runtime.
func TestIssueHasActiveWorkRuntimeStatus(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	fx := newTurnSettlementFixture(t)
	systemWakeup := func(t *testing.T, issueID, rule string) {
		fx.f.Insert(t, "issue_wakeup", testutil.Cols{
			"id": util.UUIDToString(dbid.NewV7()), "workspace_id": testWorkspaceID, "issue_id": issueID,
			"agent_id": fx.leaderID, "created_by": testUserID,
			"instruction": rule, "kind": "event", "mode": "continuous",
			"system_rule": rule, "enabled": true,
		})
	}
	// Each place returns the issue to check and the issue that holds the task.
	places := []struct {
		name  string
		setup func(t *testing.T) (checked, holder string)
	}{
		{"own task", func(t *testing.T) (string, string) {
			issueID := fx.f.Issue(t, "active work: own")
			return issueID, issueID
		}},
		{"child_done child", func(t *testing.T) (string, string) {
			parentID := fx.f.Issue(t, "active work: parent")
			childID := fx.f.Issue(t, "active work: child", testutil.Cols{"parent_issue_id": parentID, "status": "in_progress"})
			systemWakeup(t, parentID, "child_done")
			return parentID, childID
		}},
		{"blockers_done blocker", func(t *testing.T) (string, string) {
			blockedID := fx.f.Issue(t, "active work: blocked")
			blockerID := fx.f.Issue(t, "active work: blocker", testutil.Cols{"status": "in_progress"})
			fx.f.InsertNoID(t, "issue_blocker", testutil.Cols{
				"workspace_id": testWorkspaceID, "issue_id": blockedID, "blocker_issue_id": blockerID,
				"created_by_type": "member", "created_by_id": testUserID,
			}, "issue_id = $1 AND blocker_issue_id = $2", blockedID, blockerID)
			// Adding a blocker creates the blockers_done rule.
			fx.f.Cleanup(t, `DELETE FROM issue_wakeup WHERE issue_id = $1`, blockedID)
			return blockedID, blockerID
		}},
	}
	tasks := []struct {
		name   string
		cols   testutil.Cols
		active bool
	}{
		{"queued on online runtime", testutil.Cols{"status": "queued", "runtime_id": fx.onlineRuntime}, true},
		{"queued on offline runtime", testutil.Cols{"status": "queued", "runtime_id": fx.offlineRuntime}, false},
		// agent_task_queue_active_requires_runtime admits a runtime-less task
		// only with completed_at set; older rows may still lack a runtime.
		{"queued without runtime", testutil.Cols{"status": "queued", "runtime_id": nil, "completed_at": testutil.Raw("now()")}, true},
		{"running on offline runtime", testutil.Cols{"status": "running", "runtime_id": fx.offlineRuntime}, true},
	}
	for _, place := range places {
		for _, task := range tasks {
			t.Run(place.name+"/"+task.name, func(t *testing.T) {
				checked, holder := place.setup(t)
				cols := testutil.Cols{"issue_id": holder}
				for k, v := range task.cols {
					cols[k] = v
				}
				fx.f.Task(t, fx.workerA, cols)

				active, err := issueHasActiveWork(t.Context(), testPool, db.IssueHasActiveWorkParams{IssueID: parseUUID(checked)})
				if err != nil {
					t.Fatalf("issueHasActiveWork: %v", err)
				}
				if active != task.active {
					t.Fatalf("active = %v, want %v", active, task.active)
				}
			})
		}
	}

	// Once some work is definitely active the runtime list is not needed, and
	// collecting it would read every child's and blocker's tasks.
	t.Run("definitely active work skips the runtime list", func(t *testing.T) {
		parentID, childID := places[1].setup(t)
		fx.f.Task(t, fx.workerA, testutil.Cols{"issue_id": parentID, "status": "running", "runtime_id": fx.onlineRuntime})
		fx.f.Task(t, fx.workerB, testutil.Cols{"issue_id": childID, "status": "queued", "runtime_id": fx.onlineRuntime})

		row, err := db.New(testPool).IssueHasActiveWork(t.Context(), db.IssueHasActiveWorkParams{IssueID: parseUUID(parentID)})
		if err != nil {
			t.Fatalf("IssueHasActiveWork: %v", err)
		}
		if !row.DefinitelyActive || len(row.PendingRuntimeIds) != 0 {
			t.Fatalf("got definitely_active=%v pending_runtime_ids=%v, want true and empty", row.DefinitelyActive, row.PendingRuntimeIds)
		}
	})
}
