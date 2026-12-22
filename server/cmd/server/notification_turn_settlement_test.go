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
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/service"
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
		if _, err := sweepPendingIssueNotifications(context.Background(), testPool, db.New(testPool), dbreader.NewPrimaryOnly(db.New(testPool)), bus); err != nil {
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
			if _, err := sweepPendingIssueNotifications(context.Background(), testPool, db.New(testPool), reads, bus); err != nil {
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

	t.Run("sweeper never force-settles past 60m while task or continuation wakeup is active (A1)", func(t *testing.T) {
		issueID := fx.f.Issue(t, "long healthy run past 60m")
		t.Cleanup(func() {
			cleanupInboxForIssue(t, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_wakeup WHERE issue_id = $1`, issueID)
		})
		addTestSubscriber(t, issueID, "member", userID, "manual")

		// Another agent is still actively running on the issue.
		runningTask := fx.f.Task(t, fx.workerB, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running",
		})
		taskA := fx.f.Task(t, fx.workerA, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "completed",
		})
		commentA := fx.f.Comment(t, issueID, "approve pending CI", testutil.Cols{
			"author_type": "agent", "author_id": fx.workerA, "source_task_id": taskA,
		})
		publishAgentCommentEvent(bus, issueID, commentA, fx.workerA, "approve pending CI", "comment", &taskA)
		publishTaskCompletedEvent(bus, issueID, fx.workerA, taskA)

		// Age pending_since past 60m (reproducing MUL-11552 / MUL-11659).
		_, _ = testPool.Exec(context.Background(), `
			UPDATE issue_notify_cursor SET pending_since = now() - interval '65 minutes' WHERE issue_id = $1
		`, issueID)
		if _, err := sweepPendingIssueNotifications(context.Background(), testPool, db.New(testPool), dbreader.NewPrimaryOnly(db.New(testPool)), bus); err != nil {
			t.Fatalf("sweep failed: %v", err)
		}
		if got := countInboxRowsByType(t, userID, issueID, "new_comment"); got != 0 {
			t.Fatalf("sweeper must not force-settle while running task is active, got %d", got)
		}
		if got := issueUnreadRows(t, issueID); len(got) != 0 {
			t.Fatalf("sweeper must not mark unread while running task is active, got %v", got)
		}

		// Transition from running task to an unexpired CI continuation wakeup (reproducing MUL-11633).
		wakeupID := util.UUIDToString(dbid.NewV7())
		fx.f.Insert(t, "issue_wakeup", testutil.Cols{
			"id": wakeupID, "workspace_id": testWorkspaceID, "issue_id": issueID,
			"agent_id": fx.leaderID, "created_by": testUserID, "source_task_id": runningTask,
			"instruction": "wait CI", "kind": "event", "mode": "once",
			"expires_at": time.Now().Add(time.Hour), "enabled": true,
		})
		_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed' WHERE id = $1`, runningTask)
		if _, err := sweepPendingIssueNotifications(context.Background(), testPool, db.New(testPool), dbreader.NewPrimaryOnly(db.New(testPool)), bus); err != nil {
			t.Fatalf("sweep with wakeup failed: %v", err)
		}
		if got := countInboxRowsByType(t, userID, issueID, "new_comment"); got != 0 {
			t.Fatalf("sweeper must not force-settle past 60m while continuation wakeup is active, got %d", got)
		}

		// Once the wakeup ends and the issue is truly idle, sweeper settles once.
		_, _ = testPool.Exec(context.Background(), `UPDATE issue_wakeup SET expires_at = now() - interval '1 minute' WHERE id = $1`, wakeupID)
		if _, err := sweepPendingIssueNotifications(context.Background(), testPool, db.New(testPool), dbreader.NewPrimaryOnly(db.New(testPool)), bus); err != nil {
			t.Fatalf("idle sweep failed: %v", err)
		}
		if got := countInboxRowsByType(t, userID, issueID, "new_comment"); got != 1 {
			t.Fatalf("expected 1 settled row once truly idle, got %d", got)
		}
	})

	t.Run("one-shot at wakeup and bounded agent condition wakeup hold settlement (A3)", func(t *testing.T) {
		// 1. kind="at" (forbids expires_at) with future next_fire_at holds until due time passes.
		atIssue := fx.f.Issue(t, "at wakeup gate")
		t.Cleanup(func() {
			cleanupInboxForIssue(t, atIssue)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, atIssue)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, atIssue)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_wakeup WHERE issue_id = $1`, atIssue)
		})
		addTestSubscriber(t, atIssue, "member", userID, "manual")

		atTask := fx.f.Task(t, fx.leaderID, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": atIssue, "status": "completed",
		})
		atComment := fx.f.Comment(t, atIssue, "will check back in 10m", testutil.Cols{
			"author_type": "agent", "author_id": fx.leaderID, "source_task_id": atTask,
		})
		atWakeupID := util.UUIDToString(dbid.NewV7())
		fx.f.Insert(t, "issue_wakeup", testutil.Cols{
			"id": atWakeupID, "workspace_id": testWorkspaceID, "issue_id": atIssue,
			"agent_id": fx.leaderID, "created_by": testUserID, "source_task_id": atTask,
			"instruction": "recheck", "kind": "at", "mode": "once",
			"next_fire_at": time.Now().Add(10 * time.Minute), "enabled": true,
		})
		publishAgentCommentEvent(bus, atIssue, atComment, fx.leaderID, "will check back in 10m", "comment", &atTask)
		publishTaskCompletedEvent(bus, atIssue, fx.leaderID, atTask)
		if got := countInboxRowsByType(t, userID, atIssue, "new_comment"); got != 0 {
			t.Fatalf("future kind=at wakeup must hold settlement, got %d", got)
		}
		if got := issueUnreadRows(t, atIssue); len(got) != 0 {
			t.Fatalf("future kind=at wakeup must hold unread dot, got %v", got)
		}
		_, _ = testPool.Exec(context.Background(), `UPDATE issue_wakeup SET next_fire_at = now() - interval '1 minute' WHERE id = $1`, atWakeupID)
		if _, err := sweepPendingIssueNotifications(context.Background(), testPool, db.New(testPool), dbreader.NewPrimaryOnly(db.New(testPool)), bus); err != nil {
			t.Fatalf("at sweep failed: %v", err)
		}
		if got := countInboxRowsByType(t, userID, atIssue, "new_comment"); got != 1 {
			t.Fatalf("past kind=at wakeup should settle via sweeper, got %d", got)
		}

		// 2. Agent-created one-shot platform condition wakeup without expires_at
		//    stays active past 24h in lockstep with ListDueWakeups until disabled
		//    or expired, then settles cleanly once disabled (A1/A3).
		condIssue := fx.f.Issue(t, "agent condition wakeup without expires_at")
		t.Cleanup(func() {
			cleanupInboxForIssue(t, condIssue)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, condIssue)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, condIssue)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_wakeup WHERE issue_id = $1`, condIssue)
		})
		addTestSubscriber(t, condIssue, "member", userID, "manual")

		condTask := fx.f.Task(t, fx.leaderID, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": condIssue, "status": "completed",
		})
		condComment := fx.f.Comment(t, condIssue, "waiting on PR checks", testutil.Cols{
			"author_type": "agent", "author_id": fx.leaderID, "source_task_id": condTask,
		})
		condWakeupID := util.UUIDToString(dbid.NewV7())
		fx.f.Insert(t, "issue_wakeup", testutil.Cols{
			"id": condWakeupID, "workspace_id": testWorkspaceID, "issue_id": condIssue,
			"agent_id": fx.leaderID, "created_by": testUserID, "source_task_id": condTask,
			"instruction": "check PR", "kind": "event", "mode": "once",
			"condition": `{"type":"pull_request","event":"checks_finished"}`,
			"next_fire_at": time.Now().Add(20 * time.Second), "enabled": true,
		})
		publishAgentCommentEvent(bus, condIssue, condComment, fx.leaderID, "waiting on PR checks", "comment", &condTask)
		publishTaskCompletedEvent(bus, condIssue, fx.leaderID, condTask)
		if got := countInboxRowsByType(t, userID, condIssue, "new_comment"); got != 0 {
			t.Fatalf("fresh agent-created condition wakeup must hold settlement, got %d", got)
		}
		_, _ = testPool.Exec(context.Background(), `
			UPDATE issue_wakeup SET created_at = now() - interval '25 hours', next_fire_at = now() - interval '1 second' WHERE id = $1
		`, condWakeupID)
		if _, err := sweepPendingIssueNotifications(context.Background(), testPool, db.New(testPool), dbreader.NewPrimaryOnly(db.New(testPool)), bus); err != nil {
			t.Fatalf("aged condition sweep failed: %v", err)
		}
		if got := countInboxRowsByType(t, userID, condIssue, "new_comment"); got != 0 {
			t.Fatalf("enabled condition wakeup without expires_at must stay quiet past 24h, got %d", got)
		}
		if got := issueUnreadRows(t, condIssue); len(got) != 0 {
			t.Fatalf("enabled condition wakeup without expires_at must not mark unread past 24h, got %v", got)
		}
		_, _ = testPool.Exec(context.Background(), `UPDATE issue_wakeup SET enabled = false WHERE id = $1`, condWakeupID)
		if _, err := sweepPendingIssueNotifications(context.Background(), testPool, db.New(testPool), dbreader.NewPrimaryOnly(db.New(testPool)), bus); err != nil {
			t.Fatalf("disabled condition sweep failed: %v", err)
		}
		if got := countInboxRowsByType(t, userID, condIssue, "new_comment"); got != 1 {
			t.Fatalf("disabled condition wakeup should settle cleanly, got %d", got)
		}
	})

	t.Run("child_done holds parent when open child is waiting on a continuation wakeup (A3)", func(t *testing.T) {
		parentID := fx.f.Issue(t, "parent waiting on child wakeup")
		childID := fx.f.Issue(t, "child waiting on CI", testutil.Cols{"parent_issue_id": parentID, "status": "in_progress"})
		t.Cleanup(func() {
			cleanupInboxForIssue(t, parentID)
			cleanupInboxForIssue(t, childID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id IN ($1, $2)`, parentID, childID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id IN ($1, $2)`, parentID, childID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_wakeup WHERE issue_id IN ($1, $2)`, parentID, childID)
		})
		addTestSubscriber(t, parentID, "member", userID, "manual")

		fx.f.Insert(t, "issue_wakeup", testutil.Cols{
			"id": util.UUIDToString(dbid.NewV7()), "workspace_id": testWorkspaceID, "issue_id": parentID,
			"agent_id": fx.leaderID, "created_by": testUserID,
			"instruction": "child done", "kind": "event", "mode": "continuous",
			"system_rule": "child_done", "enabled": true,
		})
		childWakeupID := util.UUIDToString(dbid.NewV7())
		fx.f.Insert(t, "issue_wakeup", testutil.Cols{
			"id": childWakeupID, "workspace_id": testWorkspaceID, "issue_id": childID,
			"agent_id": fx.workerB, "created_by": testUserID,
			"instruction": "wait child CI", "kind": "event", "mode": "once",
			"expires_at": time.Now().Add(time.Hour), "enabled": true,
		})

		parentTask := fx.f.Task(t, fx.leaderID, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": parentID, "status": "completed",
		})
		parentComment := fx.f.Comment(t, parentID, "waiting for child", testutil.Cols{
			"author_type": "agent", "author_id": fx.leaderID, "source_task_id": parentTask,
		})
		publishAgentCommentEvent(bus, parentID, parentComment, fx.leaderID, "waiting for child", "comment", &parentTask)
		publishTaskCompletedEvent(bus, parentID, fx.leaderID, parentTask)

		if got := countInboxRowsByType(t, userID, parentID, "new_comment"); got != 0 {
			t.Fatalf("open child waiting on continuation wakeup must hold parent settlement, got %d", got)
		}

		_, _ = testPool.Exec(context.Background(), `UPDATE issue_wakeup SET expires_at = now() - interval '1 minute' WHERE id = $1`, childWakeupID)
		if _, err := sweepPendingIssueNotifications(context.Background(), testPool, db.New(testPool), dbreader.NewPrimaryOnly(db.New(testPool)), bus); err != nil {
			t.Fatalf("parent sweep after child wakeup expiry failed: %v", err)
		}
		if got := countInboxRowsByType(t, userID, parentID, "new_comment"); got != 1 {
			t.Fatalf("parent should settle once child continuation wakeup ends, got %d", got)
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

		threadRoot := fx.f.Comment(t, issueID, "please summarize")

		task1 := fx.f.Task(t, fx.workerA, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running",
		})
		task2 := fx.f.Task(t, fx.workerB, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running",
		})

		// T1 posts older C1 in the thread.
		c1 := fx.f.Comment(t, issueID, "earlier partial note", testutil.Cols{
			"author_type": "agent", "author_id": fx.workerA, "source_task_id": task1, "parent_id": threadRoot,
		})
		publishAgentCommentEvent(bus, issueID, c1, fx.workerA, "earlier partial note", "comment", &task1)

		// T2 posts newer explicit @member C2 in the same thread and finishes first.
		c2Body := memberMention(userID) + " complete summary"
		c2 := fx.f.Comment(t, issueID, c2Body, testutil.Cols{
			"author_type": "agent", "author_id": fx.workerB, "source_task_id": task2, "parent_id": threadRoot,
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

func publishTaskCancelledEvent(bus *events.Bus, issueID, agentID, taskID string) {
	bus.Publish(events.Event{
		Type:        protocol.EventTaskCancelled,
		WorkspaceID: testWorkspaceID,
		ActorType:   "member",
		Payload:     map[string]any{"task_id": taskID, "agent_id": agentID, "issue_id": issueID},
	})
}

// TestTurnSettlement_AgentHandoffsAndAbortedTurnsNeverSettle verifies A2
// (MUL-11687):
//   - Explicit @agent / @squad handoff comments never become squad_result even
//     if the downstream run fails, is cancelled, or has an offline runtime, and
//     clear any earlier superseded pending comment in the same turn.
//   - A legacy in-flight cursor row pointing at an @agent comment is rejected
//     and cleared by trySettleIssueTurn / sweeper (mixed-version safety).
//   - Unrecovered terminal task:failed and task:cancelled clear stale pending
//     state once no active work remains so the sweeper does not follow up with
//     a bogus squad_result, while delegated failures with active recovery keep
//     the pending state untouched.
func TestTurnSettlement_AgentHandoffsAndAbortedTurnsNeverSettle(t *testing.T) {
	bus := newTurnTestBus(t)
	fx := newTurnSettlementFixture(t)

	quietEmail := "turn-a2-quiet@multica.ai"
	quietID := createNotificationMember(t, quietEmail)
	t.Cleanup(func() { cleanupTestUser(t, quietEmail) })

	verboseEmail := "turn-a2-verbose@multica.ai"
	verboseID := createNotificationMember(t, verboseEmail)
	t.Cleanup(func() { cleanupTestUser(t, verboseEmail) })
	setNotificationPref(t, verboseID, inbox.SquadHandoffsPref, "all")

	t.Run("explicit @agent handoff never settles and clears prior superseded pending comment", func(t *testing.T) {
		issueID := fx.f.Issue(t, "agent handoff never settles", testutil.Cols{
			"assignee_type": "squad", "assignee_id": fx.squadID,
		})
		t.Cleanup(func() {
			cleanupInboxForIssue(t, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issueID)
		})
		addTestSubscriber(t, issueID, "member", quietID, "creator")
		addTestSubscriber(t, issueID, "member", verboseID, "manual")

		// Step 1: Worker posts a non-mention handback ("Approve pending CI"), queued for leader.
		taskW := fx.f.Task(t, fx.workerA, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "completed",
		})
		cPending := fx.f.Comment(t, issueID, "Approved, waiting on CI", testutil.Cols{
			"author_type": "agent", "author_id": fx.workerA, "source_task_id": taskW,
		})
		taskLeader := fx.f.Task(t, fx.leaderID, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running",
			"is_leader_task": true, "squad_id": fx.squadID, "trigger_comment_id": cPending,
		})
		publishAgentCommentEvent(bus, issueID, cPending, fx.workerA, "Approved, waiting on CI", "comment", &taskW)
		publishTaskCompletedEvent(bus, issueID, fx.workerA, taskW)

		// Step 2: Leader dispatches @workerB to merge; workerB is queued on an OFFLINE runtime.
		dispatchBody := agentMention(fx.workerB) + " please merge PR #99"
		cDispatch := fx.f.Comment(t, issueID, dispatchBody, testutil.Cols{
			"author_type": "agent", "author_id": fx.leaderID, "source_task_id": taskLeader,
		})
		fx.f.Task(t, fx.workerB, testutil.Cols{
			"runtime_id": fx.offlineRuntime, "issue_id": issueID, "status": "queued",
		})
		publishAgentCommentEvent(bus, issueID, cDispatch, fx.leaderID, dispatchBody, "comment", &taskLeader)
		_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed' WHERE id = $1`, taskLeader)
		publishTaskCompletedEvent(bus, issueID, fx.leaderID, taskLeader)

		if _, err := sweepPendingIssueNotifications(context.Background(), testPool, db.New(testPool), dbreader.NewPrimaryOnly(db.New(testPool)), bus); err != nil {
			t.Fatalf("sweep failed: %v", err)
		}

		// Quiet user gets ZERO squad_result (neither the old "waiting on CI" nor "@workerB please merge").
		if got := countInboxRowsByType(t, quietID, issueID, "new_comment"); got != 0 {
			t.Fatalf("quiet user got %d new_comment rows for @agent dispatch, want 0", got)
		}
		// Verbose opt-in user received both live.
		if got := countInboxRowsByType(t, verboseID, issueID, "new_comment"); got != 2 {
			t.Fatalf("verbose user got %d new_comment rows, want 2", got)
		}
	})

	t.Run("legacy cursor row pointing at @agent comment is rejected and cleared by sweeper", func(t *testing.T) {
		issueID := fx.f.Issue(t, "legacy cursor @agent defense")
		t.Cleanup(func() {
			cleanupInboxForIssue(t, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issueID)
		})
		addTestSubscriber(t, issueID, "member", quietID, "manual")

		taskA := fx.f.Task(t, fx.leaderID, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "completed",
		})
		cHandoff := fx.f.Comment(t, issueID, agentMention(fx.workerA)+" fix conflicts", testutil.Cols{
			"author_type": "agent", "author_id": fx.leaderID, "source_task_id": taskA,
		})
		// Seed a pre-deploy cursor pointing directly at the @agent handoff comment.
		_, err := testPool.Exec(context.Background(), `
			INSERT INTO issue_notify_cursor (issue_id, workspace_id, pending_since, pending_comment_id, updated_at)
			VALUES ($1, $2, now() - interval '10 minutes', $3, now())
		`, issueID, testWorkspaceID, cHandoff)
		if err != nil {
			t.Fatalf("seed legacy cursor: %v", err)
		}

		if _, err := sweepPendingIssueNotifications(context.Background(), testPool, db.New(testPool), dbreader.NewPrimaryOnly(db.New(testPool)), bus); err != nil {
			t.Fatalf("sweep failed: %v", err)
		}
		if got := countInboxRowsByType(t, quietID, issueID, "new_comment"); got != 0 {
			t.Fatalf("legacy @agent cursor leaked %d new_comment rows, want 0", got)
		}
		var pendingCount int
		if err := testPool.QueryRow(context.Background(), `SELECT count(*) FROM issue_notify_cursor WHERE issue_id = $1 AND pending_since IS NOT NULL`, issueID).Scan(&pendingCount); err != nil {
			t.Fatalf("check cursor cleared: %v", err)
		}
		if pendingCount != 0 {
			t.Fatalf("expected legacy @agent pending cursor to be cleared, still have %d", pendingCount)
		}
		var settledID *string
		if err := testPool.QueryRow(context.Background(), `SELECT last_settled_comment_id::text FROM issue_notify_cursor WHERE issue_id = $1`, issueID).Scan(&settledID); err != nil {
			t.Fatalf("check settled cursor: %v", err)
		}
		if settledID != nil {
			t.Fatalf("legacy @agent cursor should not be marked settled, got %s", *settledID)
		}
	})

	t.Run("terminal failure clears pending comment so sweeper does not send stale squad_result", func(t *testing.T) {
		issueID := fx.f.Issue(t, "MUL-11659 failure clears pending", testutil.Cols{
			"assignee_type": "squad", "assignee_id": fx.squadID,
		})
		t.Cleanup(func() {
			cleanupInboxForIssue(t, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issueID)
		})
		addTestSubscriber(t, issueID, "member", quietID, "creator")

		// Worker hands back without @mention; leader starts running to handle it.
		taskW := fx.f.Task(t, fx.workerA, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "completed",
		})
		cHandback := fx.f.Comment(t, issueID, "Request Changes, handing back to leader", testutil.Cols{
			"author_type": "agent", "author_id": fx.workerA, "source_task_id": taskW,
		})
		taskLeader := fx.f.Task(t, fx.leaderID, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running",
			"is_leader_task": true, "squad_id": fx.squadID, "trigger_comment_id": cHandback,
		})
		publishAgentCommentEvent(bus, issueID, cHandback, fx.workerA, "Request Changes, handing back to leader", "comment", &taskW)
		publishTaskCompletedEvent(bus, issueID, fx.workerA, taskW)

		// Leader fails terminally (no delegated recovery).
		_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'failed' WHERE id = $1`, taskLeader)
		publishTaskFailedEvent(bus, issueID, fx.leaderID, taskLeader, false)

		if got := countInboxRowsByType(t, quietID, issueID, "task_failed"); got != 1 {
			t.Fatalf("expected 1 task_failed row, got %d", got)
		}
		if _, err := sweepPendingIssueNotifications(context.Background(), testPool, db.New(testPool), dbreader.NewPrimaryOnly(db.New(testPool)), bus); err != nil {
			t.Fatalf("sweep after terminal failure failed: %v", err)
		}
		if got := countInboxRowsByType(t, quietID, issueID, "new_comment"); got != 0 {
			t.Fatalf("sweeper leaked %d stale squad_result rows after terminal failure, want 0", got)
		}
	})

	t.Run("task cancellation clears pending comment when idle", func(t *testing.T) {
		issueID := fx.f.Issue(t, "cancelled turn clears pending")
		t.Cleanup(func() {
			cleanupInboxForIssue(t, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issueID)
		})
		addTestSubscriber(t, issueID, "member", quietID, "manual")

		taskW := fx.f.Task(t, fx.workerA, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "completed",
		})
		cHandback := fx.f.Comment(t, issueID, "intermediate handback", testutil.Cols{
			"author_type": "agent", "author_id": fx.workerA, "source_task_id": taskW,
		})
		taskNext := fx.f.Task(t, fx.leaderID, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running",
		})
		publishAgentCommentEvent(bus, issueID, cHandback, fx.workerA, "intermediate handback", "comment", &taskW)
		publishTaskCompletedEvent(bus, issueID, fx.workerA, taskW)

		// User cancels the follow-up task.
		_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'cancelled', completed_at = now() WHERE id = $1`, taskNext)
		publishTaskCancelledEvent(bus, issueID, fx.leaderID, taskNext)

		if _, err := sweepPendingIssueNotifications(context.Background(), testPool, db.New(testPool), dbreader.NewPrimaryOnly(db.New(testPool)), bus); err != nil {
			t.Fatalf("sweep after cancel failed: %v", err)
		}
		if got := countInboxRowsByType(t, quietID, issueID, "new_comment"); got != 0 {
			t.Fatalf("sweeper leaked %d stale squad_result rows after cancel, want 0", got)
		}
	})

	t.Run("sweep during failure delivery or before cancel listener never leaks stale handoff", func(t *testing.T) {
		// 1. Sweep interleaved during task_failed inbox delivery.
		failBus := newTurnTestBus(t)
		failIssue := fx.f.Issue(t, "sweep during failure delivery", testutil.Cols{
			"assignee_type": "squad", "assignee_id": fx.squadID,
		})
		t.Cleanup(func() {
			cleanupInboxForIssue(t, failIssue)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, failIssue)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, failIssue)
		})
		addTestSubscriber(t, failIssue, "member", quietID, "creator")

		taskW := fx.f.Task(t, fx.workerA, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": failIssue, "status": "running",
		})
		cHandback := fx.f.Comment(t, failIssue, "Request Changes, handing back to leader", testutil.Cols{
			"author_type": "agent", "author_id": fx.workerA, "source_task_id": taskW,
		})
		publishAgentCommentEvent(failBus, failIssue, cHandback, fx.workerA, "Request Changes, handing back to leader", "comment", &taskW)
		taskL := fx.f.Task(t, fx.leaderID, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": failIssue, "status": "running",
			"is_leader_task": true, "squad_id": fx.squadID,
		})
		_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, taskW)
		publishTaskCompletedEvent(failBus, failIssue, fx.workerA, taskW)

		sweptDuringFail := false
		failBus.Subscribe(protocol.EventInboxNew, func(e events.Event) {
			item, _ := e.Payload.(map[string]any)["item"].(map[string]any)
			if !sweptDuringFail && item["type"] == "task_failed" {
				sweptDuringFail = true
				if _, err := sweepPendingIssueNotifications(context.Background(), testPool, db.New(testPool), dbreader.NewPrimaryOnly(db.New(testPool)), failBus); err != nil {
					t.Errorf("interleaved sweep failed: %v", err)
				}
			}
		})
		_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'failed', completed_at = now() WHERE id = $1`, taskL)
		publishTaskFailedEvent(failBus, failIssue, fx.leaderID, taskL, false)
		if !sweptDuringFail {
			t.Fatalf("expected task_failed inbox delivery callback to trigger")
		}
		if got := countInboxRowsByType(t, quietID, failIssue, "new_comment"); got != 0 {
			t.Fatalf("interleaved sweep during failure delivery leaked %d stale new_comment rows, want 0", got)
		}

		// 2. Sweep after cancel commits in DB but before EventTaskCancelled runs.
		cancelIssue := fx.f.Issue(t, "sweep before cancel listener", testutil.Cols{
			"assignee_type": "squad", "assignee_id": fx.squadID,
		})
		t.Cleanup(func() {
			cleanupInboxForIssue(t, cancelIssue)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, cancelIssue)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, cancelIssue)
		})
		addTestSubscriber(t, cancelIssue, "member", quietID, "creator")

		taskW2 := fx.f.Task(t, fx.workerA, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": cancelIssue, "status": "running",
		})
		cHandback2 := fx.f.Comment(t, cancelIssue, "Request Changes, handing back to leader", testutil.Cols{
			"author_type": "agent", "author_id": fx.workerA, "source_task_id": taskW2,
		})
		publishAgentCommentEvent(bus, cancelIssue, cHandback2, fx.workerA, "Request Changes, handing back to leader", "comment", &taskW2)
		taskL2 := fx.f.Task(t, fx.leaderID, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": cancelIssue, "status": "running",
			"is_leader_task": true, "squad_id": fx.squadID,
		})
		_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, taskW2)
		publishTaskCompletedEvent(bus, cancelIssue, fx.workerA, taskW2)

		_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'cancelled', completed_at = now() WHERE id = $1`, taskL2)
		if _, err := sweepPendingIssueNotifications(context.Background(), testPool, db.New(testPool), dbreader.NewPrimaryOnly(db.New(testPool)), bus); err != nil {
			t.Fatalf("sweep before cancel listener failed: %v", err)
		}
		publishTaskCancelledEvent(bus, cancelIssue, fx.leaderID, taskL2)
		if got := countInboxRowsByType(t, quietID, cancelIssue, "new_comment"); got != 0 {
			t.Fatalf("sweep before cancel listener leaked %d stale new_comment rows, want 0", got)
		}
	})
}

// TestTurnSettlement_PerRecipientHumanMentionIsolation verifies A4 (MUL-11687):
//   - Directed @member ("cc @recipient") inside a task notifies ONLY recipient
//     (and verbose squad_handoffs="all" subscribers); quiet bystander gets
//     neither a live new_comment, a settled squad_result, nor an issue_unread dot.
//   - If recipient muted mentions, recipient still receives new_comment via
//     bypassHandoff while quiet bystander still gets 0 rows.
//   - Task-authored agent_question notifies ONLY its target recipient in quiet
//     mode (even when the target left the workspace) and never settles as
//     squad_result or lights unread for bystanders.
//   - A parallel thread's "cc @recipient" does NOT clobber the main thread's
//     pending turn cursor regardless of completion order or top-level layout.
func TestTurnSettlement_PerRecipientHumanMentionIsolation(t *testing.T) {
	bus := newTurnTestBus(t)
	fx := newTurnSettlementFixture(t)

	bystanderEmail := "turn-a4-bystander@multica.ai"
	bystanderID := createNotificationMember(t, bystanderEmail)
	t.Cleanup(func() { cleanupTestUser(t, bystanderEmail) })

	recipientEmail := "turn-a4-recipient@multica.ai"
	recipientID := createNotificationMember(t, recipientEmail)
	t.Cleanup(func() { cleanupTestUser(t, recipientEmail) })

	verboseEmail := "turn-a4-verbose@multica.ai"
	verboseID := createNotificationMember(t, verboseEmail)
	t.Cleanup(func() { cleanupTestUser(t, verboseEmail) })
	setNotificationPref(t, verboseID, inbox.SquadHandoffsPref, "all")

	t.Run("directed @member does not notify or mark unread for quiet bystander", func(t *testing.T) {
		issueID := fx.f.Issue(t, "MUL-11659 directed mention isolation", testutil.Cols{
			"assignee_type": "squad", "assignee_id": fx.squadID,
		})
		t.Cleanup(func() {
			cleanupInboxForIssue(t, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issueID)
		})
		addTestSubscriber(t, issueID, "member", bystanderID, "manual")
		addTestSubscriber(t, issueID, "member", recipientID, "manual")
		addTestSubscriber(t, issueID, "member", verboseID, "manual")

		taskID := fx.f.Task(t, fx.workerA, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running",
		})
		body := "cc " + memberMention(recipientID) + " summary of PR changes"
		commentID := fx.f.Comment(t, issueID, body, testutil.Cols{
			"author_type": "agent", "author_id": fx.workerA, "source_task_id": taskID,
		})
		publishAgentCommentEvent(bus, issueID, commentID, fx.workerA, body, "comment", &taskID)

		_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, taskID)
		publishTaskCompletedEvent(bus, issueID, fx.workerA, taskID)

		if got := countInboxRowsByType(t, recipientID, issueID, "mentioned"); got != 1 {
			t.Fatalf("recipient got %d mentioned rows, want 1", got)
		}
		if got := countInboxRowsByType(t, recipientID, issueID, "new_comment"); got != 0 {
			t.Fatalf("recipient got %d duplicate new_comment rows, want 0", got)
		}
		if got := countInboxRowsByType(t, bystanderID, issueID, "new_comment"); got != 0 {
			t.Fatalf("quiet bystander got %d new_comment rows for directed mention, want 0", got)
		}
		if got := countInboxRowsByType(t, verboseID, issueID, "new_comment"); got != 1 {
			t.Fatalf("verbose subscriber got %d live new_comment rows, want 1", got)
		}
		unread := issueUnreadRows(t, issueID)
		if _, ok := unread[bystanderID]; ok {
			t.Fatalf("quiet bystander got unexpected issue_unread row %v for directed mention", unread[bystanderID])
		}
		if _, ok := unread[recipientID]; !ok {
			t.Fatalf("directed recipient should be marked unread, got %v", unread)
		}
		if _, ok := unread[verboseID]; !ok {
			t.Fatalf("verbose subscriber should be marked unread, got %v", unread)
		}
	})

	t.Run("targeted member who muted mentions still receives new_comment while quiet bystander stays silent", func(t *testing.T) {
		mutedRecipientEmail := "turn-a4-muted-recipient@multica.ai"
		mutedRecipientID := createNotificationMember(t, mutedRecipientEmail)
		t.Cleanup(func() { cleanupTestUser(t, mutedRecipientEmail) })
		setNotificationPref(t, mutedRecipientID, "mentions", "muted")

		issueID := fx.f.Issue(t, "muted mention targeted fallback", testutil.Cols{
			"assignee_type": "squad", "assignee_id": fx.squadID,
		})
		t.Cleanup(func() {
			cleanupInboxForIssue(t, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issueID)
		})
		addTestSubscriber(t, issueID, "member", bystanderID, "manual")
		addTestSubscriber(t, issueID, "member", mutedRecipientID, "manual")

		taskID := fx.f.Task(t, fx.workerA, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running",
		})
		body := memberMention(mutedRecipientID) + " please check permissions"
		commentID := fx.f.Comment(t, issueID, body, testutil.Cols{
			"author_type": "agent", "author_id": fx.workerA, "source_task_id": taskID,
		})
		publishAgentCommentEvent(bus, issueID, commentID, fx.workerA, body, "comment", &taskID)

		if got := countInboxRowsByType(t, mutedRecipientID, issueID, "mentioned"); got != 0 {
			t.Fatalf("muted-mentions recipient got %d mentioned rows, want 0", got)
		}
		if got := countInboxRowsByType(t, mutedRecipientID, issueID, "new_comment"); got != 1 {
			t.Fatalf("muted-mentions recipient should fall back to 1 new_comment, got %d", got)
		}
		if got := countInboxRowsByType(t, bystanderID, issueID, "new_comment"); got != 0 {
			t.Fatalf("quiet bystander got %d new_comment rows, want 0", got)
		}
	})

	t.Run("task-authored agent_question stays isolated to recipient in quiet mode", func(t *testing.T) {
		issueID := fx.f.Issue(t, "task question per-recipient isolation", testutil.Cols{
			"assignee_type": "squad", "assignee_id": fx.squadID,
		})
		t.Cleanup(func() {
			cleanupInboxForIssue(t, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issueID)
		})
		addTestSubscriber(t, issueID, "member", bystanderID, "manual")
		addTestSubscriber(t, issueID, "member", recipientID, "manual")
		addTestSubscriber(t, issueID, "member", verboseID, "manual")

		recipientAsk := fx.f.Comment(t, issueID, "please configure permissions", testutil.Cols{"author_id": recipientID})
		taskID := fx.f.Task(t, fx.workerA, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running", "trigger_comment_id": recipientAsk,
		})
		questionJSON := json.RawMessage(`{"questions":[{"id":"q1","type":"single","title":"Which org?","options":[{"id":"a","label":"Org A"},{"id":"b","label":"Org B"}]}]}`)
		qCommentID := fx.f.Comment(t, issueID, "**Which org?**", testutil.Cols{
			"author_type": "agent", "author_id": fx.workerA, "source_task_id": taskID,
			"parent_id": recipientAsk, "question": string(questionJSON),
		})
		bus.Publish(events.Event{
			Type:        protocol.EventCommentCreated,
			WorkspaceID: testWorkspaceID,
			ActorType:   "agent",
			ActorID:     fx.workerA,
			Payload: map[string]any{
				"comment": handler.CommentResponse{
					ID: qCommentID, IssueID: issueID, AuthorType: "agent",
					AuthorID: fx.workerA, Content: "**Which org?**", Type: "comment",
					ParentID: &recipientAsk, SourceTaskID: &taskID, Question: questionJSON,
				},
				"issue_title":  "task question",
				"issue_status": "in_progress",
			},
		})
		_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, taskID)
		publishTaskCompletedEvent(bus, issueID, fx.workerA, taskID)

		if got := countInboxRowsByType(t, recipientID, issueID, "agent_question"); got != 1 {
			t.Fatalf("recipient got %d agent_question rows, want 1", got)
		}
		if got := countInboxRowsByType(t, bystanderID, issueID, "new_comment"); got != 0 {
			t.Fatalf("quiet bystander got %d new_comment rows for addressed question, want 0", got)
		}
		if got := countInboxRowsByType(t, verboseID, issueID, "new_comment"); got != 1 {
			t.Fatalf("verbose subscriber got %d live new_comment rows, want 1", got)
		}
		if _, ok := issueUnreadRows(t, issueID)[bystanderID]; ok {
			t.Fatalf("quiet bystander should not be marked unread for another member's agent_question")
		}
	})

	t.Run("agent_question for departed member does not leak to quiet bystander", func(t *testing.T) {
		formerEmail := "turn-a4-former@multica.ai"
		formerID := createNotificationMember(t, formerEmail)
		t.Cleanup(func() { cleanupTestUser(t, formerEmail) })

		issueID := fx.f.Issue(t, "question after recipient left", testutil.Cols{
			"assignee_type": "squad", "assignee_id": fx.squadID,
		})
		t.Cleanup(func() {
			cleanupInboxForIssue(t, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issueID)
		})
		addTestSubscriber(t, issueID, "member", bystanderID, "manual")

		formerAsk := fx.f.Comment(t, issueID, "help with config", testutil.Cols{"author_id": formerID})
		_, _ = testPool.Exec(context.Background(), `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, formerID)

		taskID := fx.f.Task(t, fx.workerA, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running", "trigger_comment_id": formerAsk,
		})
		questionJSON := json.RawMessage(`{"questions":[{"id":"q1","type":"single","title":"Which?","options":[{"id":"a","label":"A"},{"id":"b","label":"B"}]}]}`)
		qCommentID := fx.f.Comment(t, issueID, "Which?", testutil.Cols{
			"author_type": "agent", "author_id": fx.workerA, "source_task_id": taskID,
			"parent_id": formerAsk, "question": string(questionJSON),
		})
		bus.Publish(events.Event{
			Type:        protocol.EventCommentCreated,
			WorkspaceID: testWorkspaceID,
			ActorType:   "agent",
			ActorID:     fx.workerA,
			Payload: map[string]any{
				"comment": handler.CommentResponse{
					ID: qCommentID, IssueID: issueID, AuthorType: "agent",
					AuthorID: fx.workerA, Content: "Which?", Type: "comment",
					ParentID: &formerAsk, SourceTaskID: &taskID, Question: questionJSON,
				},
				"issue_title":  "departed question",
				"issue_status": "in_progress",
			},
		})
		_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, taskID)
		publishTaskCompletedEvent(bus, issueID, fx.workerA, taskID)

		if got := countInboxRowsByType(t, bystanderID, issueID, "new_comment"); got != 0 {
			t.Fatalf("quiet bystander got %d new_comment rows for departed member's question, want 0", got)
		}
		if _, ok := issueUnreadRows(t, issueID)[bystanderID]; ok {
			t.Fatalf("quiet bystander should not be marked unread for departed member's question")
		}
	})

	for _, mode := range []string{"side_first", "main_first", "two_roots"} {
		t.Run("parallel directed mention preserves main receipt ("+mode+")", func(t *testing.T) {
			issueID := fx.f.Issue(t, "parallel cursor preservation "+mode, testutil.Cols{
				"assignee_type": "squad", "assignee_id": fx.squadID,
			})
			t.Cleanup(func() {
				cleanupInboxForIssue(t, issueID)
				_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
				_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issueID)
			})
			addTestSubscriber(t, issueID, "member", bystanderID, "creator")
			addTestSubscriber(t, issueID, "member", recipientID, "manual")

			var mainRoot, sideRoot string
			if mode != "two_roots" {
				mainRoot = fx.f.Comment(t, issueID, "please merge", testutil.Cols{"author_id": bystanderID})
				sideRoot = fx.f.Comment(t, issueID, "separate request", testutil.Cols{"author_id": bystanderID})
			}

			taskMainWorker := fx.f.Task(t, fx.workerB, testutil.Cols{
				"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running",
			})
			mainCols := testutil.Cols{"author_type": "agent", "author_id": fx.workerB, "source_task_id": taskMainWorker}
			if mainRoot != "" {
				mainCols["parent_id"] = mainRoot
			}
			cMainWrap := fx.f.Comment(t, issueID, "Merged, not deployed.", mainCols)
			publishAgentCommentEvent(bus, issueID, cMainWrap, fx.workerB, "Merged, not deployed.", "comment", &taskMainWorker)

			taskMainLeader := fx.f.Task(t, fx.leaderID, testutil.Cols{
				"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running",
				"is_leader_task": true, "squad_id": fx.squadID, "trigger_comment_id": cMainWrap,
			})
			_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, taskMainWorker)
			publishTaskCompletedEvent(bus, issueID, fx.workerB, taskMainWorker)

			taskSide := fx.f.Task(t, fx.workerA, testutil.Cols{
				"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running",
			})

			finishMain := func() {
				noActionDetails, _ := json.Marshal(map[string]string{
					"squad_id": fx.squadID, "task_id": taskMainLeader, "outcome": "no_action", "reason": "done",
				})
				fx.f.Insert(t, "activity_log", testutil.Cols{
					"id": util.UUIDToString(dbid.NewV7()), "workspace_id": testWorkspaceID, "issue_id": issueID,
					"actor_type": "agent", "actor_id": fx.leaderID, "action": "squad_leader_evaluated", "details": string(noActionDetails),
				})
				_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, taskMainLeader)
				publishTaskCompletedEvent(bus, issueID, fx.leaderID, taskMainLeader)
			}

			if mode == "main_first" {
				finishMain()
			}

			cSideBody := "cc " + memberMention(recipientID) + " summary"
			sideCols := testutil.Cols{"author_type": "agent", "author_id": fx.workerA, "source_task_id": taskSide}
			if sideRoot != "" {
				sideCols["parent_id"] = sideRoot
			}
			cSide := fx.f.Comment(t, issueID, cSideBody, sideCols)
			publishAgentCommentEvent(bus, issueID, cSide, fx.workerA, cSideBody, "comment", &taskSide)
			_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, taskSide)
			publishTaskCompletedEvent(bus, issueID, fx.workerA, taskSide)

			if mode != "main_first" {
				finishMain()
			}

			if _, err := sweepPendingIssueNotifications(context.Background(), testPool, db.New(testPool), dbreader.NewPrimaryOnly(db.New(testPool)), bus); err != nil {
				t.Fatalf("sweep failed: %v", err)
			}

			if got := countInboxRowsByType(t, recipientID, issueID, "mentioned"); got != 1 {
				t.Fatalf("%s: recipient got %d mentioned rows, want 1", mode, got)
			}
			if got := countInboxRowsByType(t, bystanderID, issueID, "new_comment"); got != 1 {
				t.Fatalf("%s: quiet bystander got %d main receipt rows, want 1", mode, got)
			}
			if row := issueUnreadRows(t, issueID)[bystanderID]; row != [2]string{"completed", taskMainWorker} {
				t.Fatalf("%s: bystander unread = %v, want [completed %s]", mode, row, taskMainWorker)
			}
		})
	}

	t.Run("mixed @member + @agent comment notifies only named member and clears prior pending without settling", func(t *testing.T) {
		issueID := fx.f.Issue(t, "mixed human and agent handoff", testutil.Cols{
			"assignee_type": "squad", "assignee_id": fx.squadID,
		})
		t.Cleanup(func() {
			cleanupInboxForIssue(t, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
			_, _ = testPool.Exec(context.Background(), `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issueID)
		})
		addTestSubscriber(t, issueID, "member", bystanderID, "creator")
		addTestSubscriber(t, issueID, "member", recipientID, "manual")
		addTestSubscriber(t, issueID, "member", verboseID, "manual")

		task1 := fx.f.Task(t, fx.workerA, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "completed",
		})
		c1 := fx.f.Comment(t, issueID, "initial work report", testutil.Cols{
			"author_type": "agent", "author_id": fx.workerA, "source_task_id": task1,
		})
		task2 := fx.f.Task(t, fx.leaderID, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running",
			"is_leader_task": true, "squad_id": fx.squadID, "trigger_comment_id": c1,
		})
		publishAgentCommentEvent(bus, issueID, c1, fx.workerA, "initial work report", "comment", &task1)
		publishTaskCompletedEvent(bus, issueID, fx.workerA, task1)

		mixedBody := "cc " + memberMention(recipientID) + " and " + agentMention(fx.workerB) + " please continue"
		c2 := fx.f.Comment(t, issueID, mixedBody, testutil.Cols{
			"author_type": "agent", "author_id": fx.leaderID, "source_task_id": task2,
		})
		publishAgentCommentEvent(bus, issueID, c2, fx.leaderID, mixedBody, "comment", &task2)
		_, _ = testPool.Exec(context.Background(), `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, task2)
		publishTaskCompletedEvent(bus, issueID, fx.leaderID, task2)

		if got := countInboxRowsByType(t, recipientID, issueID, "mentioned"); got != 1 {
			t.Fatalf("recipient got %d mentioned rows, want 1", got)
		}
		if got := countInboxRowsByType(t, bystanderID, issueID, "new_comment"); got != 0 {
			t.Fatalf("quiet bystander got %d rows for mixed mention + @agent, want 0", got)
		}
		if got := countInboxRowsByType(t, verboseID, issueID, "new_comment"); got != 2 {
			t.Fatalf("verbose subscriber got %d live rows, want 2", got)
		}
		if _, ok := issueUnreadRows(t, issueID)[bystanderID]; ok {
			t.Fatalf("quiet bystander should not be marked unread for mixed mention + @agent")
		}
		var settledID *string
		if err := testPool.QueryRow(context.Background(), `SELECT last_settled_comment_id::text FROM issue_notify_cursor WHERE issue_id = $1`, issueID).Scan(&settledID); err != nil {
			t.Fatalf("read cursor: %v", err)
		}
		if settledID != nil {
			t.Fatalf("mixed @agent handoff must clear pending without stamping last_settled_comment_id, got %s", *settledID)
		}
	})
}

// TestTurnSettlement_SweeperResumesPastWaitingBacklog verifies A1 (MUL-11687):
// when more than issueNotifySweepMaxRows (1,000) older pending cursors are
// actively waiting on future wakeups, subsequent sweeps resume from the saved
// keyset cursor so newer idle issues settle without starvation, then wrap
// around once the tail is reached.
func TestTurnSettlement_SweeperResumesPastWaitingBacklog(t *testing.T) {
	bus := newTurnTestBus(t)
	fx := newTurnSettlementFixture(t)
	ctx := context.Background()
	q := db.New(testPool)

	userEmail := "turn-sweeper-progress@multica.ai"
	userID := createNotificationMember(t, userEmail)
	t.Cleanup(func() { cleanupTestUser(t, userEmail) })

	// Reset sweep bookmark before/after test for isolation.
	_, _ = testPool.Exec(ctx, `DELETE FROM issue_notify_sweep_state`)
	t.Cleanup(func() {
		_, _ = testPool.Exec(ctx, `DELETE FROM issue_notify_sweep_state`)
	})

	fx.f.Exec(t, `WITH issues AS (
		INSERT INTO issue(workspace_id, number, title, status, creator_id, creator_type, position)
		SELECT $1, n, 'waiting-backlog', 'in_progress', $2, 'member', 0
		FROM generate_series(20001, 21000) n RETURNING id
	), tasks AS (
		INSERT INTO agent_task_queue(agent_id, runtime_id, issue_id, status, priority)
		SELECT $3, $4, id, 'completed', 0 FROM issues RETURNING id, issue_id
	), reports AS (
		INSERT INTO comment(issue_id, workspace_id, author_type, author_id, source_task_id, content, type)
		SELECT issue_id, $1, 'agent', $3, id, 'checking later', 'comment' FROM tasks RETURNING id, issue_id
	), rules AS (
		INSERT INTO issue_wakeup(id, workspace_id, issue_id, agent_id, created_by, source_task_id, instruction, kind, mode, next_fire_at, enabled)
		SELECT gen_random_uuid(), $1, issue_id, $3, $2, id, 'check', 'at', 'once', now() + interval '3 days', true FROM tasks
	)
	INSERT INTO issue_notify_cursor(issue_id, workspace_id, pending_since, pending_comment_id)
	SELECT issue_id, $1, now() - interval '2 hours', id FROM reports`,
		testWorkspaceID, userID, fx.workerA, fx.onlineRuntime)
	t.Cleanup(func() {
		for _, table := range []string{"issue_notify_cursor", "issue_wakeup", "comment", "agent_task_queue"} {
			_, _ = testPool.Exec(ctx, "DELETE FROM "+table+" WHERE issue_id IN (SELECT id FROM issue WHERE workspace_id = $1 AND number BETWEEN 20001 AND 21000)", testWorkspaceID)
		}
		_, _ = testPool.Exec(ctx, "DELETE FROM issue WHERE workspace_id = $1 AND number BETWEEN 20001 AND 21000", testWorkspaceID)
	})

	idleIssue := fx.f.Issue(t, "idle behind 1000 waiting rows", testutil.Cols{
		"assignee_type": "squad", "assignee_id": fx.squadID, "status": "in_progress",
	})
	t.Cleanup(func() {
		cleanupInboxForIssue(t, idleIssue)
		_, _ = testPool.Exec(ctx, `DELETE FROM issue_unread WHERE issue_id = $1`, idleIssue)
		_, _ = testPool.Exec(ctx, `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, idleIssue)
	})
	addTestSubscriber(t, idleIssue, "member", userID, "manual")

	idleTask := fx.f.Task(t, fx.workerA, testutil.Cols{
		"runtime_id": fx.onlineRuntime, "issue_id": idleIssue, "status": "running",
	})
	idleComment := fx.f.Comment(t, idleIssue, "done behind backlog", testutil.Cols{
		"author_type": "agent", "author_id": fx.workerA, "source_task_id": idleTask,
	})
	publishAgentCommentEvent(bus, idleIssue, idleComment, fx.workerA, "done behind backlog", "comment", &idleTask)
	_, _ = testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, idleTask)

	for i := 0; i < 3; i++ {
		if _, err := sweepPendingIssueNotifications(ctx, testPool, q, dbreader.NewPrimaryOnly(q), bus); err != nil {
			t.Fatalf("sweep %d failed: %v", i, err)
		}
	}
	if got := countInboxRowsByType(t, userID, idleIssue, "new_comment"); got != 1 {
		t.Fatalf("idle issue behind 1000 waiting rows got %d settled rows after 3 sweeps, want 1", got)
	}
}

type beforeLockTracer struct {
	issue  pgtype.UUID
	before func()
}

func (b beforeLockTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if strings.Contains(d.SQL, "LockIssueNotifyCursor") && len(d.Args) == 1 && d.Args[0] == b.issue {
		b.before()
	}
	return ctx
}

func (b beforeLockTracer) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// TestTurnSettlement_ParallelAbortionWakeupLineageAndLockRecheck verifies
// combined concurrency & lineage scenarios (MUL-11687):
//   - Main leader failing/cancelling while an unrelated side task runs still
//     clears main's stale progress comment even when the side task later
//     completes cleanly; conversely, an unrelated side task cancelling never
//     drops a cleanly completed main wrap-up receipt.
//   - A leader wakeup continuation without --parent traces back through
//     issue_wakeup.source_task_id / delegated_from_task_id to the original
//     trigger comment (in a thread or top-level), whereas an unrelated leader
//     wakeup without source_task_id does not wipe a top-level wrap-up receipt.
//   - A new task starting and posting a progress comment between the sweeper's
//     idle pre-check and LockIssueNotifyCursor is detected inside the lock and
//     left pending instead of being settled mid-run.
func TestTurnSettlement_ParallelAbortionWakeupLineageAndLockRecheck(t *testing.T) {
	ctx := context.Background()
	fx := newTurnSettlementFixture(t)
	q := db.New(testPool)

	bystanderEmail := "turn-r2-bystander@multica.ai"
	bystanderID := createNotificationMember(t, bystanderEmail)
	t.Cleanup(func() { cleanupTestUser(t, bystanderEmail) })

	recipientEmail := "turn-r2-recipient@multica.ai"
	recipientID := createNotificationMember(t, recipientEmail)
	t.Cleanup(func() { cleanupTestUser(t, recipientEmail) })

	newIssue := func(t *testing.T) string {
		id := fx.f.Issue(t, t.Name(), testutil.Cols{
			"assignee_type": "squad", "assignee_id": fx.squadID, "status": "in_progress",
		})
		addTestSubscriber(t, id, "member", bystanderID, "manual")
		addTestSubscriber(t, id, "member", recipientID, "manual")
		t.Cleanup(func() {
			cleanupInboxForIssue(t, id)
			_, _ = testPool.Exec(ctx, `DELETE FROM issue_unread WHERE issue_id = $1`, id)
			_, _ = testPool.Exec(ctx, `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, id)
			_, _ = testPool.Exec(ctx, `DELETE FROM issue_wakeup WHERE issue_id = $1`, id)
		})
		return id
	}

	for _, mode := range []string{"main_failed", "main_cancelled", "side_cancelled"} {
		t.Run("parallel_abort_"+mode, func(t *testing.T) {
			bus := newTurnTestBus(t)
			issueID := newIssue(t)
			root := fx.f.Comment(t, issueID, "Main request", testutil.Cols{"author_id": bystanderID})
			sideRoot := fx.f.Comment(t, issueID, "Separate request", testutil.Cols{"author_id": bystanderID})

			taskA := fx.f.Task(t, fx.workerA, testutil.Cols{
				"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running",
			})
			report := "Review done, waiting for checks"
			want := 0
			if mode == "side_cancelled" {
				report = "Merged, not deployed."
				want = 1
			}
			cMain := fx.f.Comment(t, issueID, report, testutil.Cols{
				"author_type": "agent", "author_id": fx.workerA, "source_task_id": taskA, "parent_id": root,
			})
			publishAgentCommentEvent(bus, issueID, cMain, fx.workerA, report, "comment", &taskA)

			taskLeader := fx.f.Task(t, fx.leaderID, testutil.Cols{
				"issue_id": issueID, "trigger_comment_id": cMain, "runtime_id": fx.onlineRuntime,
				"status": "running", "is_leader_task": true, "squad_id": fx.squadID,
			})
			_, _ = testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, taskA)
			publishTaskCompletedEvent(bus, issueID, fx.workerA, taskA)

			taskSide := fx.f.Task(t, fx.workerB, testutil.Cols{
				"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running",
			})

			switch mode {
			case "main_failed":
				_, _ = testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'failed', completed_at = now() WHERE id = $1`, taskLeader)
				publishTaskFailedEvent(bus, issueID, fx.leaderID, taskLeader, false)
			case "main_cancelled":
				_, _ = testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'cancelled', completed_at = now() WHERE id = $1`, taskLeader)
				publishTaskCancelledEvent(bus, issueID, fx.leaderID, taskLeader)
			case "side_cancelled":
				fx.f.Insert(t, "activity_log", testutil.Cols{
					"id": util.UUIDToString(dbid.NewV7()), "workspace_id": testWorkspaceID, "issue_id": issueID,
					"actor_type": "agent", "actor_id": fx.leaderID, "action": "squad_leader_evaluated",
					"details": fmt.Sprintf(`{"squad_id":"%s","task_id":"%s","outcome":"no_action","reason":"done"}`, fx.squadID, taskLeader),
				})
				_, _ = testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, taskLeader)
				publishTaskCompletedEvent(bus, issueID, fx.leaderID, taskLeader)
			}

			sideBody := "cc " + memberMention(recipientID) + " summary"
			cSide := fx.f.Comment(t, issueID, sideBody, testutil.Cols{
				"author_type": "agent", "author_id": fx.workerB, "source_task_id": taskSide, "parent_id": sideRoot,
			})
			publishAgentCommentEvent(bus, issueID, cSide, fx.workerB, sideBody, "comment", &taskSide)

			if mode == "side_cancelled" {
				_, _ = testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'cancelled', completed_at = now() WHERE id = $1`, taskSide)
				publishTaskCancelledEvent(bus, issueID, fx.workerB, taskSide)
			} else {
				_, _ = testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, taskSide)
				publishTaskCompletedEvent(bus, issueID, fx.workerB, taskSide)
			}

			if _, err := sweepPendingIssueNotifications(ctx, testPool, q, dbreader.NewPrimaryOnly(q), bus); err != nil {
				t.Fatalf("sweep failed: %v", err)
			}
			if got := countInboxRowsByType(t, bystanderID, issueID, "new_comment"); got != want {
				t.Fatalf("%s: quiet bystander new_comment=%d, want %d", mode, got, want)
			}
			if got := countInboxRowsByType(t, recipientID, issueID, "mentioned"); got != 1 {
				t.Fatalf("%s: recipient mentioned=%d, want 1", mode, got)
			}
		})
	}

	for _, mode := range []string{"resume_thread", "resume_root", "separate_leader_wakeup"} {
		t.Run("wakeup_lineage_"+mode, func(t *testing.T) {
			bus := newTurnTestBus(t)
			issueID := newIssue(t)
			var root string
			if mode == "resume_thread" {
				root = fx.f.Comment(t, issueID, "Please review", testutil.Cols{"author_id": bystanderID})
			}

			taskA := fx.f.Task(t, fx.workerA, testutil.Cols{
				"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running",
			})
			report := "Approved, waiting for CI"
			want := 0
			if mode == "separate_leader_wakeup" {
				report = "Merged, not deployed."
				want = 1
			}
			cols := testutil.Cols{"author_type": "agent", "author_id": fx.workerA, "source_task_id": taskA}
			if root != "" {
				cols["parent_id"] = root
			}
			cMain := fx.f.Comment(t, issueID, report, cols)
			publishAgentCommentEvent(bus, issueID, cMain, fx.workerA, report, "comment", &taskA)

			taskLeader := fx.f.Task(t, fx.leaderID, testutil.Cols{
				"issue_id": issueID, "trigger_comment_id": cMain, "runtime_id": fx.onlineRuntime,
				"status": "running", "is_leader_task": true, "squad_id": fx.squadID,
			})
			_, _ = testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, taskA)
			publishTaskCompletedEvent(bus, issueID, fx.workerA, taskA)

			var source pgtype.UUID
			if mode == "separate_leader_wakeup" {
				fx.f.Insert(t, "activity_log", testutil.Cols{
					"id": util.UUIDToString(dbid.NewV7()), "workspace_id": testWorkspaceID, "issue_id": issueID,
					"actor_type": "agent", "actor_id": fx.leaderID, "action": "squad_leader_evaluated",
					"details": fmt.Sprintf(`{"squad_id":"%s","task_id":"%s","outcome":"no_action","reason":"done"}`, fx.squadID, taskLeader),
				})
			} else {
				source = parseUUID(taskLeader)
			}
			wID := fx.f.Insert(t, "issue_wakeup", testutil.Cols{
				"id": util.UUIDToString(dbid.NewV7()), "workspace_id": testWorkspaceID, "issue_id": issueID,
				"agent_id": fx.leaderID, "created_by": bystanderID, "source_task_id": source,
				"instruction": "Continue", "kind": "at", "mode": "once",
				"enabled": true, "next_fire_at": time.Now().Add(time.Minute),
			})
			_, _ = testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, taskLeader)
			publishTaskCompletedEvent(bus, issueID, fx.leaderID, taskLeader)

			nextTask, err := q.CreateWakeupTask(ctx, db.CreateWakeupTaskParams{
				ID: dbid.NewV7(), AgentID: parseUUID(fx.leaderID), RuntimeID: parseUUID(fx.onlineRuntime), IssueID: parseUUID(issueID),
				IsLeaderTask: pgtype.Bool{Bool: true, Valid: true}, SquadID: parseUUID(fx.squadID), UsageSquadID: parseUUID(fx.squadID),
				OriginatorUserID: parseUUID(bystanderID), AccountableUserID: parseUUID(bystanderID),
				OriginatorSource:    pgtype.Text{String: "trigger_owner", Valid: true},
				TriggerEvidenceKind: pgtype.Text{String: "issue_wakeup", Valid: true}, TriggerEvidenceRefID: parseUUID(wID),
				DelegatedFromTaskID: source,
				WakeupContext:       []byte(fmt.Sprintf(`{"wakeup_id":"%s","wakeup_revision":1}`, wID)),
			})
			if err != nil {
				t.Fatalf("create wakeup task: %v", err)
			}
			taskNext := util.UUIDToString(nextTask.ID)
			_, _ = testPool.Exec(ctx, `UPDATE issue_wakeup SET enabled = false, last_task_id = $1 WHERE id = $2`, taskNext, wID)
			_, _ = testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'running' WHERE id = $1`, taskNext)

			nextBody := "Please confirm " + memberMention(recipientID)
			cNext := fx.f.Comment(t, issueID, nextBody, testutil.Cols{
				"author_type": "agent", "author_id": fx.leaderID, "source_task_id": taskNext,
			})
			publishAgentCommentEvent(bus, issueID, cNext, fx.leaderID, nextBody, "comment", &taskNext)
			_, _ = testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, taskNext)
			publishTaskCompletedEvent(bus, issueID, fx.leaderID, taskNext)

			if _, err := sweepPendingIssueNotifications(ctx, testPool, q, dbreader.NewPrimaryOnly(q), bus); err != nil {
				t.Fatalf("sweep failed: %v", err)
			}
			if got := countInboxRowsByType(t, bystanderID, issueID, "new_comment"); got != want {
				t.Fatalf("%s: quiet bystander new_comment=%d, want %d", mode, got, want)
			}
		})
	}

	t.Run("sweep rechecks active work and candidate inside advisory lock", func(t *testing.T) {
		bus := newTurnTestBus(t)
		issueID := newIssue(t)
		taskA := fx.f.Task(t, fx.workerA, testutil.Cols{
			"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running",
		})
		cPrev := fx.f.Comment(t, issueID, "Previous report", testutil.Cols{
			"author_type": "agent", "author_id": fx.workerA, "source_task_id": taskA,
		})
		publishAgentCommentEvent(bus, issueID, cPrev, fx.workerA, "Previous report", "comment", &taskA)
		_, _ = testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, taskA)

		var cNew string
		cfg := testPool.Config()
		cfg.ConnConfig.Tracer = beforeLockTracer{issue: parseUUID(issueID), before: func() {
			if cNew != "" {
				return
			}
			taskB := fx.f.Task(t, fx.workerB, testutil.Cols{
				"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running",
			})
			cNew = fx.f.Comment(t, issueID, "Started checking CI", testutil.Cols{
				"author_type": "agent", "author_id": fx.workerB, "source_task_id": taskB,
			})
			publishAgentCommentEvent(bus, issueID, cNew, fx.workerB, "Started checking CI", "comment", &taskB)
		}}
		tracedPool, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatalf("traced pool: %v", err)
		}
		defer tracedPool.Close()
		qs := db.New(tracedPool)
		if _, err := sweepPendingIssueNotifications(ctx, tracedPool, qs, dbreader.NewPrimaryOnly(qs), bus); err != nil {
			t.Fatalf("traced sweep failed: %v", err)
		}
		if cNew == "" {
			t.Fatalf("sweep did not reach settlement lock")
		}
		cur, err := q.GetIssueNotifyCursor(ctx, parseUUID(issueID))
		if err != nil {
			t.Fatalf("get cursor: %v", err)
		}
		if got := countInboxRowsByType(t, bystanderID, issueID, "new_comment"); got != 0 || cur.PendingCommentID != parseUUID(cNew) {
			t.Fatalf("in-flight run leaked: new_comment=%d, pending=%v, want 0 and pending=%s", got, cur.PendingCommentID, cNew)
		}
	})
}

// TestTurnSettlement_RetryChainActiveHandlerAndStaleCancelEvent verifies
// recovery and event-ordering edge cases (MUL-11687):
//   - A leader's automatic retry succeeding with no_action settles the worker's
//     wrap-up receipt (the intermediate timed-out attempt does not abort it),
//     while retry exhaustion delivers only task_failed and no stale receipt.
//   - Cancelling an unrelated queued issue-level rerun while the leader is
//     still running (or after it completes) preserves the main wrap-up receipt.
//   - A late-arriving task:cancelled event from an earlier task in the same
//     thread that terminated before the new report was created does not clear
//     the new report.
func TestTurnSettlement_RetryChainActiveHandlerAndStaleCancelEvent(t *testing.T) {
	ctx := context.Background()
	q := db.New(testPool)
	fx := newTurnSettlementFixture(t)
	f := fx.f

	userEmail := "turn-r3-subscriber@multica.ai"
	userID := createNotificationMember(t, userEmail)
	t.Cleanup(func() { cleanupTestUser(t, userEmail) })

	modes := []string{
		"clean",
		"leader_retry_succeeds",
		"leader_retry_exhausts",
		"cancel_side_before_leader_done",
		"cancel_side_after_leader_done",
		"cancel_distinct_thread",
		"prior_cancel_event_before_report",
		"prior_cancel_event_after_report",
	}
	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			bus := newTurnTestBus(t)
			svc := service.NewTaskService(q, testPool, nil, bus)
			issueID := f.Issue(t, t.Name(), testutil.Cols{
				"assignee_type": "squad", "assignee_id": fx.squadID, "status": "in_progress",
			})
			addTestSubscriber(t, issueID, "member", userID, "manual")
			t.Cleanup(func() {
				cleanupInboxForIssue(t, issueID)
				_, _ = testPool.Exec(ctx, `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
				_, _ = testPool.Exec(ctx, `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issueID)
				_, _ = testPool.Exec(ctx, `DELETE FROM agent_task_queue WHERE issue_id = $1 AND retry_of_task_id IS NOT NULL`, issueID)
			})

			root := f.Comment(t, issueID, "Please merge", testutil.Cols{"author_id": userID})
			var priorEvent events.Event
			if mode == "prior_cancel_event_before_report" || mode == "prior_cancel_event_after_report" {
				earlier := f.Task(t, fx.workerB, testutil.Cols{
					"runtime_id": fx.onlineRuntime, "issue_id": issueID, "trigger_comment_id": root, "status": "running",
				})
				capture := events.New()
				capture.Subscribe(protocol.EventTaskCancelled, func(e events.Event) { priorEvent = e })
				canceller := service.NewTaskService(q, testPool, nil, capture)
				if _, err := canceller.CancelTaskByUser(ctx, parseUUID(earlier), service.TaskCancellationActor{Type: "member", ID: parseUUID(userID)}); err != nil {
					t.Fatalf("cancel earlier task: %v", err)
				}
				if mode == "prior_cancel_event_before_report" {
					bus.Publish(priorEvent)
				}
			}

			var side string
			if mode == "cancel_distinct_thread" {
				sideRoot := f.Comment(t, issueID, "Separate request", testutil.Cols{"author_id": userID})
				side = f.Task(t, fx.workerB, testutil.Cols{
					"runtime_id": fx.onlineRuntime, "issue_id": issueID, "status": "running", "trigger_comment_id": sideRoot,
				})
			}

			worker := f.Task(t, fx.workerA, testutil.Cols{
				"issue_id": issueID, "runtime_id": fx.onlineRuntime, "status": "running", "trigger_comment_id": root,
			})
			report := f.Comment(t, issueID, "Merged, no deploy.", testutil.Cols{
				"parent_id": root, "author_type": "agent", "author_id": fx.workerA, "source_task_id": worker,
			})
			publishAgentCommentEvent(bus, issueID, report, fx.workerA, "Merged, no deploy.", "comment", &worker)
			leader := f.Task(t, fx.leaderID, testutil.Cols{
				"issue_id": issueID, "trigger_comment_id": report, "runtime_id": fx.onlineRuntime,
				"status": "running", "is_leader_task": true, "squad_id": fx.squadID, "attempt": 1, "max_attempts": 2,
			})
			f.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, worker)
			publishTaskCompletedEvent(bus, issueID, fx.workerA, worker)

			if mode == "prior_cancel_event_after_report" {
				bus.Publish(priorEvent)
			}

			if mode == "cancel_side_before_leader_done" || mode == "cancel_side_after_leader_done" {
				rerun, err := svc.RerunIssue(ctx, parseUUID(issueID), pgtype.UUID{}, pgtype.UUID{}, parseUUID(userID), false, nil)
				if err != nil {
					t.Fatalf("rerun issue: %v", err)
				}
				side = util.UUIDToString(rerun.ID)
				t.Cleanup(func() {
					_, _ = testPool.Exec(ctx, `DELETE FROM agent_task_queue WHERE issue_id = $1 AND id = $2`, issueID, side)
				})
			}

			cancelSide := func() {
				t.Helper()
				if _, err := svc.CancelTaskByUser(ctx, parseUUID(side), service.TaskCancellationActor{Type: "member", ID: parseUUID(userID)}); err != nil {
					t.Fatalf("cancel side task: %v", err)
				}
			}
			if side != "" && mode != "cancel_side_after_leader_done" {
				cancelSide()
			}

			if mode == "leader_retry_succeeds" || mode == "leader_retry_exhausts" {
				if _, err := svc.FailTask(ctx, parseUUID(leader), "timed out", "", "", "", "timeout", false, "", ""); err != nil {
					t.Fatalf("fail attempt 1: %v", err)
				}
				var retry string
				if err := testPool.QueryRow(ctx, `
					SELECT id::text FROM agent_task_queue
					WHERE issue_id = $1 AND retry_of_task_id = $2 AND status = 'queued' AND trigger_comment_id = $3 AND is_leader_task
				`, issueID, leader, report).Scan(&retry); err != nil {
					t.Fatalf("find retry task: %v", err)
				}
				leader = retry
				f.Exec(t, `UPDATE agent_task_queue SET status = 'running', started_at = now() WHERE id = $1`, leader)
			}

			wantReceipts, wantAlerts := 1, 0
			if mode == "leader_retry_exhausts" {
				wantReceipts, wantAlerts = 0, 1
				if _, err := svc.FailTask(ctx, parseUUID(leader), "timed out", "", "", "", "timeout", false, "", ""); err != nil {
					t.Fatalf("fail attempt 2: %v", err)
				}
			} else {
				f.Insert(t, "activity_log", testutil.Cols{
					"id": util.UUIDToString(dbid.NewV7()), "workspace_id": testWorkspaceID, "issue_id": issueID,
					"actor_type": "agent", "actor_id": fx.leaderID, "action": "squad_leader_evaluated",
					"details": fmt.Sprintf(`{"squad_id":"%s","task_id":"%s","outcome":"no_action","reason":"done"}`, fx.squadID, leader),
				})
				f.Exec(t, `UPDATE issue SET status = 'done' WHERE id = $1`, issueID)
				if _, err := svc.CompleteTask(ctx, parseUUID(leader), []byte(`{"output":"done"}`), "", "", "", false, "", ""); err != nil {
					t.Fatalf("complete leader: %v", err)
				}
			}

			if mode == "cancel_side_after_leader_done" {
				cancelSide()
			}
			if _, err := sweepPendingIssueNotifications(ctx, testPool, q, dbreader.NewPrimaryOnly(q), bus); err != nil {
				t.Fatalf("sweep: %v", err)
			}

			gotReceipts := countInboxRowsByType(t, userID, issueID, "new_comment")
			gotAlerts := countInboxRowsByType(t, userID, issueID, "task_failed")
			cur, err := q.GetIssueNotifyCursor(ctx, parseUUID(issueID))
			if err != nil {
				t.Fatalf("get cursor: %v", err)
			}
			if gotReceipts != wantReceipts || gotAlerts != wantAlerts || (cur.LastSettledCommentID == parseUUID(report)) != (wantReceipts == 1) {
				t.Fatalf("%s: new_comment=%d (want %d), task_failed=%d (want %d), settled=%t, pending=%t",
					mode, gotReceipts, wantReceipts, gotAlerts, wantAlerts, cur.LastSettledCommentID == parseUUID(report), cur.PendingCommentID.Valid)
			}
		})
	}
}

// TestTurnSettlement_DeferredReconnectRetryHoldsPending verifies that an
// in-flight automatic retry (including a runtime_offline retry waiting in
// deferred while its runtime is offline) holds its own lineage's pending
// comment until the retry settles, expires, or is cancelled, without letting
// unrelated offline tasks block other tracks on the same issue (MUL-11687).
func TestTurnSettlement_DeferredReconnectRetryHoldsPending(t *testing.T) {
	ctx := context.Background()
	q := db.New(testPool)

	userEmail := "turn-r4-reconnect-subscriber@multica.ai"
	userID := createNotificationMember(t, userEmail)
	t.Cleanup(func() { cleanupTestUser(t, userEmail) })

	modes := []string{
		"author_retry_expires",
		"leader_retry_expires",
		"author_retry_recovers",
		"leader_retry_recovers_no_action",
		"retry_cancelled_while_deferred",
		"side_cancel_while_retry_deferred",
		"side_complete_while_retry_deferred",
		"unrelated_offline_retry_does_not_block",
	}

	for _, mode := range modes {
		t.Run(mode, func(t *testing.T) {
			fx := newTurnSettlementFixture(t)
			f := fx.f
			bus := newTurnTestBus(t)
			svc := service.NewTaskService(q, testPool, nil, bus)

			issueID := f.Issue(t, t.Name(), testutil.Cols{
				"assignee_type": "squad", "assignee_id": fx.squadID, "status": "in_progress",
			})
			addTestSubscriber(t, issueID, "member", userID, "manual")
			t.Cleanup(func() {
				cleanupInboxForIssue(t, issueID)
				_, _ = testPool.Exec(ctx, `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
				_, _ = testPool.Exec(ctx, `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issueID)
				_, _ = testPool.Exec(ctx, `DELETE FROM agent_task_queue WHERE issue_id = $1 AND retry_of_task_id IS NOT NULL`, issueID)
			})

			sweep := func() {
				t.Helper()
				if _, err := sweepPendingIssueNotifications(ctx, testPool, q, dbreader.NewPrimaryOnly(q), bus); err != nil {
					t.Fatalf("sweep: %v", err)
				}
			}
			postAgent := func(agentID, taskID, parentID, body string) string {
				t.Helper()
				c := f.Comment(t, issueID, body, testutil.Cols{
					"author_type": "agent", "author_id": agentID, "source_task_id": taskID, "parent_id": parentID,
				})
				publishAgentCommentEvent(bus, issueID, c, agentID, body, "comment", &taskID)
				return c
			}

			if mode == "unrelated_offline_retry_does_not_block" {
				// Side thread has an offline deferred retry + unrelated offline queued task;
				// main thread completes cleanly and must still settle its 1 receipt.
				sideRoot := f.Comment(t, issueID, "Side request", testutil.Cols{"author_id": userID})
				sideWorker := f.Task(t, fx.workerB, testutil.Cols{
					"issue_id": issueID, "trigger_comment_id": sideRoot,
					"runtime_id": fx.offlineRuntime, "status": "failed",
					"failure_reason": "runtime_offline", "attempt": 1, "max_attempts": 2,
				})
				f.Task(t, fx.workerB, testutil.Cols{
					"issue_id": issueID, "trigger_comment_id": sideRoot,
					"runtime_id": fx.offlineRuntime, "status": "deferred",
					"parent_task_id": sideWorker, "retry_of_task_id": sideWorker,
					"attempt": 2, "max_attempts": 2,
				})
				f.Task(t, fx.workerB, testutil.Cols{
					"issue_id": issueID, "runtime_id": fx.offlineRuntime, "status": "queued",
				})

				mainRoot := f.Comment(t, issueID, "Main request", testutil.Cols{"author_id": userID})
				mainWorker := f.Task(t, fx.workerA, testutil.Cols{
					"issue_id": issueID, "trigger_comment_id": mainRoot,
					"runtime_id": fx.onlineRuntime, "status": "running",
				})
				mainReport := postAgent(fx.workerA, mainWorker, mainRoot, "Main work finished.")
				f.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, mainWorker)
				publishTaskCompletedEvent(bus, issueID, fx.workerA, mainWorker)

				if got := countInboxRowsByType(t, userID, issueID, "new_comment"); got != 1 {
					t.Fatalf("main track blocked by unrelated offline retry/queued task: new_comment=%d, want 1", got)
				}
				cur, err := q.GetIssueNotifyCursor(ctx, parseUUID(issueID))
				if err != nil || cur.LastSettledCommentID != parseUUID(mainReport) {
					t.Fatalf("main report not settled: err=%v cur=%+v", err, cur)
				}
				return
			}

			root := f.Comment(t, issueID, "Review this change", testutil.Cols{"author_id": userID})
			worker := f.Task(t, fx.workerA, testutil.Cols{
				"issue_id": issueID, "trigger_comment_id": root,
				"runtime_id": fx.onlineRuntime, "status": "running",
				"attempt": 1, "max_attempts": 2,
			})
			interim := postAgent(fx.workerA, worker, root, "Review in progress, waiting on CI")

			parent := worker
			if mode == "leader_retry_expires" || mode == "leader_retry_recovers_no_action" {
				parent = f.Task(t, fx.leaderID, testutil.Cols{
					"issue_id": issueID, "trigger_comment_id": interim,
					"runtime_id": fx.onlineRuntime, "status": "running",
					"attempt": 1, "max_attempts": 2, "is_leader_task": true, "squad_id": fx.squadID,
				})
				f.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, worker)
				publishTaskCompletedEvent(bus, issueID, fx.workerA, worker)
			}

			// Drop the runtime offline and trigger the real reconnect-retry sweeper.
			setAgentRuntimeOffline(t, fx.workerA, defaultRuntimeReconnectGrace+time.Minute)
			sweepOfflineRuntimeTasks(ctx, q, svc, defaultRuntimeReconnectGrace)

			var retry string
			if err := testPool.QueryRow(ctx, `
				SELECT r.id::text
				FROM agent_task_queue r
				JOIN agent_task_queue p ON p.id = r.retry_of_task_id
				JOIN agent_runtime rt ON rt.id = r.runtime_id
				WHERE p.id = $1 AND p.issue_id = $2
				  AND p.status = 'failed' AND p.failure_reason = 'runtime_offline'
				  AND r.status = 'deferred' AND rt.status = 'offline'
			`, parent, issueID).Scan(&retry); err != nil {
				t.Fatalf("expected deferred reconnect retry: %v", err)
			}
			t.Cleanup(func() {
				_, _ = testPool.Exec(ctx, `DELETE FROM comment WHERE issue_id = $1 AND source_task_id = $2`, issueID, retry)
			})

			// Run a periodic notification sweep while the retry is deferred offline.
			f.Exec(t, `UPDATE agent_task_queue SET fire_at = now() - interval '5 minutes' WHERE id = $1`, retry)
			sweep()

			// Optionally run an unrelated side-thread completion or cancellation
			// while the main retry is still deferred offline.
			if mode == "side_cancel_while_retry_deferred" || mode == "side_complete_while_retry_deferred" {
				otherOnline := f.Runtime(t, "turn-r4-side-online", testutil.Cols{"status": "online"})
				sideRoot := f.Comment(t, issueID, "Unrelated side question", testutil.Cols{"author_id": userID})
				sideTask := f.Task(t, fx.workerB, testutil.Cols{
					"issue_id": issueID, "trigger_comment_id": sideRoot,
					"runtime_id": otherOnline, "status": "running",
				})
				if mode == "side_cancel_while_retry_deferred" {
					if _, err := svc.CancelTaskByUser(ctx, parseUUID(sideTask), service.TaskCancellationActor{Type: "member", ID: parseUUID(userID)}); err != nil {
						t.Fatalf("cancel side task: %v", err)
					}
				} else {
					f.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, sideTask)
					publishTaskCompletedEvent(bus, issueID, fx.workerB, sideTask)
				}
			}

			cur, err := q.GetIssueNotifyCursor(ctx, parseUUID(issueID))
			if err != nil {
				t.Fatalf("get cursor while deferred: %v", err)
			}
			if got := countInboxRowsByType(t, userID, issueID, "new_comment"); got != 0 {
				t.Fatalf("while deferred: new_comment=%d, want 0", got)
			}
			if cur.PendingCommentID != parseUUID(interim) || cur.LastSettledCommentID == parseUUID(interim) {
				t.Fatalf("while deferred: expected pending=%s unsettled, got pending=%v settled=%v",
					interim, cur.PendingCommentID, cur.LastSettledCommentID)
			}
			if unread := issueUnreadRows(t, issueID); len(unread) != 0 {
				t.Fatalf("while deferred: unexpected unread rows %v", unread)
			}

			wantComments, wantFailures := 0, 1
			var wantSettled string
			switch mode {
			case "author_retry_recovers", "leader_retry_recovers_no_action":
				wantComments, wantFailures = 1, 0
				f.Exec(t, `UPDATE agent_runtime SET status = 'online', last_seen_at = now() WHERE id = $1`, fx.onlineRuntime)
				claimed, err := svc.ClaimTaskForRuntime(ctx, parseUUID(fx.onlineRuntime))
				if err != nil || claimed == nil || claimed.ID != parseUUID(retry) {
					t.Fatalf("claim reconnected retry: err=%v claimed=%v", err, claimed)
				}
				if _, err := svc.StartTask(ctx, claimed.ID); err != nil {
					t.Fatalf("start retry: %v", err)
				}
				if mode == "author_retry_recovers" {
					wantSettled = postAgent(fx.workerA, retry, root, "All checks passed. Review complete.")
				} else {
					wantSettled = interim
					f.Insert(t, "activity_log", testutil.Cols{
						"id": util.UUIDToString(dbid.NewV7()), "workspace_id": testWorkspaceID, "issue_id": issueID,
						"actor_type": "agent", "actor_id": fx.leaderID, "action": "squad_leader_evaluated",
						"details": fmt.Sprintf(`{"squad_id":"%s","task_id":"%s","outcome":"no_action","reason":"done"}`, fx.squadID, retry),
					})
					f.Exec(t, `UPDATE issue SET status = 'done' WHERE id = $1`, issueID)
				}
				if _, err := svc.CompleteTask(ctx, parseUUID(retry), []byte(`{"output":"done"}`), "", "", "", false, "", ""); err != nil {
					t.Fatalf("complete retry: %v", err)
				}
			case "retry_cancelled_while_deferred":
				wantComments, wantFailures = 0, 0
				if _, err := svc.CancelTaskByUser(ctx, parseUUID(retry), service.TaskCancellationActor{Type: "member", ID: parseUUID(userID)}); err != nil {
					t.Fatalf("cancel deferred retry: %v", err)
				}
			default:
				f.Exec(t, `UPDATE agent_task_queue SET fire_at = now() - make_interval(secs => $2) WHERE id = $1`,
					retry, (defaultRuntimeReconnectGrace + time.Minute).Seconds())
				sweepExpiredRuntimeReconnectRetries(ctx, q, svc, defaultRuntimeReconnectGrace)
				row, err := q.GetAgentTask(ctx, parseUUID(retry))
				if err != nil || row.Status != "failed" || row.FailureReason.String != "runtime_reconnect_timeout" {
					t.Fatalf("expected runtime_reconnect_timeout, got status=%q reason=%q err=%v",
						row.Status, row.FailureReason.String, err)
				}
			}

			sweep()
			gotComments := countInboxRowsByType(t, userID, issueID, "new_comment")
			gotFailures := countInboxRowsByType(t, userID, issueID, "task_failed")
			if gotComments != wantComments || gotFailures != wantFailures {
				t.Fatalf("%s: final new_comment=%d (want %d), task_failed=%d (want %d)",
					mode, gotComments, wantComments, gotFailures, wantFailures)
			}
			if wantSettled != "" {
				cur, err := q.GetIssueNotifyCursor(ctx, parseUUID(issueID))
				if err != nil || cur.LastSettledCommentID != parseUUID(wantSettled) {
					t.Fatalf("%s: expected settled=%s, got err=%v cur=%+v", mode, wantSettled, err, cur)
				}
			} else {
				cur, err := q.GetIssueNotifyCursor(ctx, parseUUID(issueID))
				if err != nil || cur.PendingCommentID.Valid {
					t.Fatalf("%s: expected pending cleared, got err=%v cur=%+v", mode, err, cur)
				}
			}
		})
	}
}

type retryExpiryOverlapTracer struct {
	issue  pgtype.UUID
	before bool
	expire func()
	fired  bool
}

type retryExpiryOverlapCtxKey struct{}

func (tr *retryExpiryOverlapTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	if tr.fired || len(d.Args) != 1 || d.Args[0] != tr.issue || !strings.Contains(d.SQL, "ListAbortedTasksForIssue") {
		return ctx
	}
	tr.fired = true
	if tr.before {
		tr.expire()
		return ctx
	}
	return context.WithValue(ctx, retryExpiryOverlapCtxKey{}, true)
}

func (tr *retryExpiryOverlapTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	if ctx.Value(retryExpiryOverlapCtxKey{}) != nil {
		tr.expire()
	}
}

// TestTurnSettlement_OverlappingReconnectRetryExpiry verifies that a reconnect
// retry transitioning from deferred -> failed (runtime_reconnect_timeout)
// either just before or just after ListAbortedTasksForIssue cannot slip
// between READ COMMITTED snapshots and settle an interim progress comment
// (MUL-11687).
func TestTurnSettlement_OverlappingReconnectRetryExpiry(t *testing.T) {
	ctx := context.Background()
	q := db.New(testPool)

	userEmail := "turn-r5-overlap-subscriber@multica.ai"
	userID := createNotificationMember(t, userEmail)
	t.Cleanup(func() { cleanupTestUser(t, userEmail) })

	for _, mode := range []string{"author_before_read", "author_after_read", "leader_before_read", "leader_after_read"} {
		t.Run(mode, func(t *testing.T) {
			fx := newTurnSettlementFixture(t)
			f := fx.f
			bus := newTurnTestBus(t)
			svc := service.NewTaskService(q, testPool, nil, bus)

			issueID := f.Issue(t, t.Name(), testutil.Cols{
				"assignee_type": "squad", "assignee_id": fx.squadID, "status": "in_progress",
			})
			addTestSubscriber(t, issueID, "member", userID, "manual")
			t.Cleanup(func() {
				cleanupInboxForIssue(t, issueID)
				_, _ = testPool.Exec(ctx, `DELETE FROM issue_unread WHERE issue_id = $1`, issueID)
				_, _ = testPool.Exec(ctx, `DELETE FROM issue_notify_cursor WHERE issue_id = $1`, issueID)
				_, _ = testPool.Exec(ctx, `DELETE FROM agent_task_queue WHERE issue_id = $1 AND retry_of_task_id IS NOT NULL`, issueID)
			})

			root := f.Comment(t, issueID, "Review this change", testutil.Cols{"author_id": userID})
			worker := f.Task(t, fx.workerA, testutil.Cols{
				"issue_id": issueID, "trigger_comment_id": root,
				"runtime_id": fx.onlineRuntime, "status": "running",
				"attempt": 1, "max_attempts": 2,
			})
			interim := f.Comment(t, issueID, "Review in progress, waiting on CI", testutil.Cols{
				"author_type": "agent", "author_id": fx.workerA, "source_task_id": worker, "parent_id": root,
			})
			publishAgentCommentEvent(bus, issueID, interim, fx.workerA, "Review in progress, waiting on CI", "comment", &worker)

			parent := worker
			if strings.HasPrefix(mode, "leader") {
				parent = f.Task(t, fx.leaderID, testutil.Cols{
					"issue_id": issueID, "trigger_comment_id": interim,
					"runtime_id": fx.onlineRuntime, "status": "running",
					"attempt": 1, "max_attempts": 2, "is_leader_task": true, "squad_id": fx.squadID,
				})
				f.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, worker)
				publishTaskCompletedEvent(bus, issueID, fx.workerA, worker)
			}

			setAgentRuntimeOffline(t, fx.workerA, defaultRuntimeReconnectGrace+time.Minute)
			sweepOfflineRuntimeTasks(ctx, q, svc, defaultRuntimeReconnectGrace)

			var retry string
			if err := testPool.QueryRow(ctx, `
				SELECT r.id::text
				FROM agent_task_queue r
				JOIN agent_task_queue p ON p.id = r.retry_of_task_id
				JOIN agent_runtime rt ON rt.id = r.runtime_id
				WHERE p.id = $1 AND p.issue_id = $2
				  AND p.status = 'failed' AND p.failure_reason = 'runtime_offline'
				  AND r.status = 'deferred' AND rt.status = 'offline'
			`, parent, issueID).Scan(&retry); err != nil {
				t.Fatalf("expected reconnect retry: %v", err)
			}
			t.Cleanup(func() {
				_, _ = testPool.Exec(ctx, `DELETE FROM comment WHERE issue_id = $1 AND source_task_id = $2`, issueID, retry)
			})

			f.Exec(t, `UPDATE agent_task_queue SET fire_at = now() - make_interval(secs => $2) WHERE id = $1`,
				retry, (defaultRuntimeReconnectGrace + time.Minute).Seconds())

			runCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			done := make(chan struct{})
			expired := false
			cfg := testPool.Config()
			tracer := &retryExpiryOverlapTracer{
				issue:  parseUUID(issueID),
				before: strings.Contains(mode, "before"),
				expire: func() {
					go func() {
						defer close(done)
						sweepExpiredRuntimeReconnectRetries(runCtx, q, svc, defaultRuntimeReconnectGrace)
					}()
					tick := time.NewTicker(time.Millisecond)
					defer tick.Stop()
					for {
						row, err := q.GetAgentTask(runCtx, parseUUID(retry))
						if err != nil {
							return
						}
						if row.Status == "failed" && row.FailureReason.String == "runtime_reconnect_timeout" {
							expired = true
							return
						}
						select {
						case <-runCtx.Done():
							return
						case <-tick.C:
						}
					}
				},
			}
			cfg.ConnConfig.Tracer = tracer
			tracedPool, err := pgxpool.NewWithConfig(runCtx, cfg)
			if err != nil {
				t.Fatalf("create traced pool: %v", err)
			}
			defer tracedPool.Close()
			tracedQ := db.New(tracedPool)

			_, sweepErr := sweepPendingIssueNotifications(runCtx, tracedPool, tracedQ, dbreader.NewPrimaryOnly(tracedQ), bus)
			if tracer.fired {
				<-done
			}
			if sweepErr != nil || !tracer.fired || !expired || runCtx.Err() != nil {
				t.Fatalf("%s: overlap failed sweepErr=%v fired=%v expired=%v ctxErr=%v",
					mode, sweepErr, tracer.fired, expired, runCtx.Err())
			}

			if _, err := sweepPendingIssueNotifications(ctx, testPool, q, dbreader.NewPrimaryOnly(q), bus); err != nil {
				t.Fatalf("follow-up sweep: %v", err)
			}
			cur, err := q.GetIssueNotifyCursor(ctx, parseUUID(issueID))
			if err != nil {
				t.Fatalf("get cursor: %v", err)
			}
			gotComments := countInboxRowsByType(t, userID, issueID, "new_comment")
			gotFailures := countInboxRowsByType(t, userID, issueID, "task_failed")
			if cur.LastSettledCommentID == parseUUID(interim) || cur.PendingCommentID.Valid || gotComments != 0 || gotFailures != 1 {
				t.Fatalf("%s: settledInterim=%v pending=%v new_comment=%d (want 0) task_failed=%d (want 1)",
					mode, cur.LastSettledCommentID == parseUUID(interim), cur.PendingCommentID.Valid, gotComments, gotFailures)
			}
		})
	}
}
