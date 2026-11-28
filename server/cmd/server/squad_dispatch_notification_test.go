package main

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// createMemberLedListenerSquad builds a squad whose leader is a workspace
// member and registers cleanup for the roster, squad, and member rows.
func createMemberLedListenerSquad(t *testing.T, name string) (squadID, leaderUserID string) {
	t.Helper()
	fx := workspaceFixture(t)
	leaderUserID = fx.User(t, "Member leader", "squad-dispatch-leader@example.test")
	fx.Member(t, testWorkspaceID, leaderUserID, "member")
	squadID = fx.Squad(t, name, leaderUserID, testutil.Cols{"leader_type": "member"})
	fx.SquadMember(t, squadID, "member", leaderUserID)
	return squadID, leaderUserID
}

func countDispatchRequests(t *testing.T, issueID string) int {
	t.Helper()
	var n int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM inbox_item WHERE type = 'squad_dispatch_requested' AND issue_id = $1`,
		issueID).Scan(&n); err != nil {
		t.Fatalf("count dispatch requests: %v", err)
	}
	return n
}

func dispatchRequestRead(t *testing.T, issueID string) bool {
	t.Helper()
	var read bool
	if err := testPool.QueryRow(context.Background(),
		`SELECT read FROM inbox_item WHERE type = 'squad_dispatch_requested' AND issue_id = $1 ORDER BY created_at DESC LIMIT 1`,
		issueID).Scan(&read); err != nil {
		t.Fatalf("read dispatch request: %v", err)
	}
	return read
}

// Assigning an issue to a member-led squad delivers one dispatch request to
// the human leader; re-triggers merge into the live row, and dispatching the
// issue away completes it.
func TestNotification_SquadDispatchRequested(t *testing.T) {
	queries := db.New(testPool)
	bus := events.New()
	registerSubscriberListeners(bus, testPool)
	registerNotificationListeners(bus, queries)

	squadID, leaderUserID := createMemberLedListenerSquad(t, "Dispatch notification squad")
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		cleanupTestIssue(t, issueID)
	})

	fx := workspaceFixture(t)
	targetAgent := fx.Agent(t, "Dispatch target agent", "")
	assigneeType := "squad"
	publishAssignee := func(aid string) {
		issue := handler.IssueResponse{
			ID:           issueID,
			WorkspaceID:  testWorkspaceID,
			Title:        "Dispatch notification issue",
			Status:       "todo",
			CreatorType:  "member",
			CreatorID:    testUserID,
			AssigneeType: &assigneeType,
			AssigneeID:   &aid,
		}
		bus.Publish(events.Event{
			Type:        protocol.EventIssueCreated,
			WorkspaceID: testWorkspaceID,
			ActorType:   "member",
			ActorID:     testUserID,
			Payload:     map[string]any{"issue": issue},
		})
		bus.Publish(events.Event{
			Type:        protocol.EventIssueUpdated,
			WorkspaceID: testWorkspaceID,
			ActorType:   "member",
			ActorID:     testUserID,
			Payload: map[string]any{
				"issue":            issue,
				"assignee_changed": true,
			},
		})
	}

	publishAssignee(squadID)
	if n := countDispatchRequests(t, issueID); n != 1 {
		t.Fatalf("dispatch request rows = %d, want 1 after assignment", n)
	}
	if read := dispatchRequestRead(t, issueID); read {
		t.Fatal("fresh dispatch request must be unread")
	}

	// A second trigger on the same issue merges into the live row.
	publishAssignee(squadID)
	if n := countDispatchRequests(t, issueID); n != 1 {
		t.Fatalf("dispatch request rows = %d, want 1 after re-trigger", n)
	}

	// The leader dispatches the issue to an agent: the request completes.
	agentType := "agent"
	agentID := targetAgent
	issue := handler.IssueResponse{
		ID:           issueID,
		WorkspaceID:  testWorkspaceID,
		Title:        "Dispatch notification issue",
		Status:       "todo",
		CreatorType:  "member",
		CreatorID:    testUserID,
		AssigneeType: &agentType,
		AssigneeID:   &agentID,
	}
	bus.Publish(events.Event{
		Type:        protocol.EventIssueUpdated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "member",
		ActorID:     testUserID,
		Payload: map[string]any{
			"issue":            issue,
			"assignee_changed": true,
		},
	})
	if read := dispatchRequestRead(t, issueID); !read {
		t.Fatal("dispatch request must be read once the issue leaves the squad")
	}
	_ = leaderUserID
	_ = fx
}

// Agent-led squads keep routing through the leader run: no dispatch request.
func TestNotification_SquadDispatchRequested_AgentLeaderSilent(t *testing.T) {
	queries := db.New(testPool)
	bus := events.New()
	registerSubscriberListeners(bus, testPool)
	registerNotificationListeners(bus, queries)

	fx := workspaceFixture(t)
	agentLeader := fx.Agent(t, "Agent-led listener leader", "")
	squadID := fx.Squad(t, "Agent-led dispatch squad", agentLeader)
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		cleanupTestIssue(t, issueID)
	})

	assigneeType := "squad"
	issue := handler.IssueResponse{
		ID:           issueID,
		WorkspaceID:  testWorkspaceID,
		Title:        "Agent-led dispatch issue",
		Status:       "todo",
		CreatorType:  "member",
		CreatorID:    testUserID,
		AssigneeType: &assigneeType,
		AssigneeID:   &squadID,
	}
	bus.Publish(events.Event{
		Type:        protocol.EventIssueCreated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "member",
		ActorID:     testUserID,
		Payload:     map[string]any{"issue": issue},
	})
	if n := countDispatchRequests(t, issueID); n != 0 {
		t.Fatalf("agent-led squad produced %d dispatch requests, want 0", n)
	}
}

// Dispatching squad work to a direct assignee seats the human leader as a
// delegated watcher, so completion handoffs and failures ride the existing
// delegated tier instead of growing squad-specific receipt plumbing.
func TestNotification_SquadDispatch_WatcherReceipts(t *testing.T) {
	pool := testPool
	bus := events.New()
	registerSubscriberListeners(bus, pool)
	registerNotificationListeners(bus, db.New(pool))

	squadID, leaderUserID := createMemberLedListenerSquad(t, "Watcher receipts squad")
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		cleanupTestIssue(t, issueID)
	})

	fx := workspaceFixture(t)
	targetAgent := fx.Agent(t, "Watcher receipts agent", "")

	newType, newID := "agent", targetAgent
	prevType, prevID := "squad", squadID
	issue := handler.IssueResponse{
		ID:           issueID,
		WorkspaceID:  testWorkspaceID,
		Title:        "Watcher receipts issue",
		Status:       "todo",
		CreatorType:  "member",
		CreatorID:    testUserID,
		AssigneeType: &newType,
		AssigneeID:   &newID,
	}

	// The leader dispatches: the assignee leaves the squad.
	bus.Publish(events.Event{
		Type:        protocol.EventIssueUpdated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "member",
		ActorID:     testUserID,
		Payload: map[string]any{
			"issue":              issue,
			"assignee_changed":   true,
			"prev_assignee_type": &prevType,
			"prev_assignee_id":   &prevID,
		},
	})

	var reason string
	if err := pool.QueryRow(context.Background(),
		`SELECT reason FROM issue_subscriber WHERE issue_id = $1 AND user_type = 'member' AND user_id = $2`,
		issueID, leaderUserID).Scan(&reason); err != nil {
		t.Fatalf("leader watcher subscription missing: %v", err)
	}
	if reason != "delegated" {
		t.Fatalf("watcher reason = %q, want delegated", reason)
	}

	// A status handoff (done) reaches the leader through the delegated tier.
	enableStatusChanges(t, leaderUserID)
	done := "done"
	prevStatus := "todo"
	doneIssue := handler.IssueResponse{
		ID:           issueID,
		WorkspaceID:  testWorkspaceID,
		Title:        "Watcher receipts issue",
		Status:       done,
		CreatorType:  "member",
		CreatorID:    testUserID,
		AssigneeType: &newType,
		AssigneeID:   &newID,
	}
	bus.Publish(events.Event{
		Type:        protocol.EventIssueUpdated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "agent",
		ActorID:     targetAgent,
		Payload: map[string]any{
			"issue":          doneIssue,
			"status_changed": true,
			"prev_status":    &prevStatus,
		},
	})
	var n int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM inbox_item WHERE issue_id = $1 AND type = 'status_changed' AND recipient_id = $2`,
		issueID, leaderUserID).Scan(&n); err != nil {
		t.Fatalf("count receipt rows: %v", err)
	}
	if n != 1 {
		t.Fatalf("leader receipt rows = %d, want 1", n)
	}
}

// An agent-led squad's dispatch seats no watcher: the leader run coordinates.
func TestNotification_SquadDispatch_AgentLeaderNoWatcher(t *testing.T) {
	pool := testPool
	bus := events.New()
	registerSubscriberListeners(bus, pool)

	fx := workspaceFixture(t)
	agentLeader := fx.Agent(t, "Agent-led watcher leader", "")
	squadID := fx.Squad(t, "Agent-led watcher squad", agentLeader)
	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupTestIssue(t, issueID)
	})

	targetAgent := fx.Agent(t, "Agent-led watcher target", "")
	newType, newID := "agent", targetAgent
	prevType, prevID := "squad", squadID
	issue := handler.IssueResponse{
		ID:           issueID,
		WorkspaceID:  testWorkspaceID,
		Title:        "Agent-led watcher issue",
		Status:       "todo",
		CreatorType:  "member",
		CreatorID:    testUserID,
		AssigneeType: &newType,
		AssigneeID:   &newID,
	}
	bus.Publish(events.Event{
		Type:        protocol.EventIssueUpdated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "member",
		ActorID:     testUserID,
		Payload: map[string]any{
			"issue":              issue,
			"assignee_changed":   true,
			"prev_assignee_type": &prevType,
			"prev_assignee_id":   &prevID,
		},
	})
	var n int
	if err := pool.QueryRow(context.Background(),
		`SELECT count(*) FROM issue_subscriber WHERE issue_id = $1 AND user_id = $2`,
		issueID, agentLeader).Scan(&n); err != nil {
		t.Fatalf("count subscriptions: %v", err)
	}
	if n != 0 {
		t.Fatalf("agent-led squad seated %d watchers, want 0", n)
	}
}
