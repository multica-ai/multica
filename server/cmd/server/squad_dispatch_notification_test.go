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
