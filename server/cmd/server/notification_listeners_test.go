package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/inbox"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// notificationTest helpers — reuse the integration test fixtures from TestMain
// (testPool, testUserID, testWorkspaceID are set in integration_test.go).

// createNotificationMember gives delivery controls real workspace membership.
// A user account alone is not an eligible notification recipient.
func createNotificationMember(t *testing.T, email string) string {
	t.Helper()
	id := createTestUser(t, email)
	workspaceFixture(t).Member(t, testWorkspaceID, id, "member")
	return id
}

// setNotificationPref merges one preference into a member's stored row and
// deletes the row when the test ends.
func setNotificationPref(t *testing.T, userID, key, value string) {
	t.Helper()
	workspaceFixture(t).Exec(t, `
		INSERT INTO notification_preference (workspace_id, user_id, preferences)
		VALUES ($1, $2, jsonb_build_object($3::text, $4::text))
		ON CONFLICT (workspace_id, user_id) DO UPDATE
		SET preferences = notification_preference.preferences || EXCLUDED.preferences
	`, testWorkspaceID, userID, key, value)
	t.Cleanup(func() {
		testPool.Exec(context.Background(),
			`DELETE FROM notification_preference WHERE workspace_id = $1 AND user_id = $2`,
			testWorkspaceID, userID)
	})
}

// enableStatusChanges turns on status change notifications, which are muted
// by default, for tests about where a status change is routed.
func enableStatusChanges(t *testing.T, userIDs ...string) {
	t.Helper()
	for _, id := range userIDs {
		setNotificationPref(t, id, "status_changes", "all")
	}
}

// inboxItemsForRecipient returns all non-archived inbox items for a given recipient.
func inboxItemsForRecipient(t *testing.T, queries *db.Queries, recipientID string) []db.ListInboxItemsRow {
	t.Helper()
	items, err := queries.ListInboxItems(context.Background(), db.ListInboxItemsParams{
		WorkspaceID:   util.MustParseUUID(testWorkspaceID),
		RecipientType: "member",
		RecipientID:   util.MustParseUUID(recipientID),
		RowLimit:      inbox.ActiveLimit,
	})
	if err != nil {
		t.Fatalf("ListInboxItems: %v", err)
	}
	return items
}

// cleanupInboxForIssue deletes all inbox items related to a given issue.
func cleanupInboxForIssue(t *testing.T, issueID string) {
	t.Helper()
	testPool.Exec(context.Background(), `DELETE FROM inbox_item WHERE issue_id = $1`, issueID)
}

// addTestSubscriber manually inserts a subscriber for an issue.
func addTestSubscriber(t *testing.T, issueID, userType, userID, reason string) {
	t.Helper()
	_, err := testPool.Exec(context.Background(), `
		INSERT INTO issue_subscriber (issue_id, user_type, user_id, reason)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (issue_id, user_type, user_id) DO NOTHING
	`, issueID, userType, userID, reason)
	if err != nil {
		t.Fatalf("addTestSubscriber: %v", err)
	}
}

// createTestSubIssue inserts an issue with parent_issue_id set and returns its UUID.
// Picks the next per-workspace number to avoid colliding with the
// uq_issue_workspace_number unique constraint (parent + sub created in the
// same test would otherwise both default to number=0).
func createTestSubIssue(t *testing.T, workspaceID, creatorID, parentIssueID string) string {
	t.Helper()
	ctx := context.Background()
	var issueID string
	err := testPool.QueryRow(ctx, `
		INSERT INTO issue (workspace_id, title, status, priority, creator_type, creator_id, position, parent_issue_id, number)
		VALUES ($1, 'sub-issue test', 'todo', 'medium', 'member', $2, 0, $3,
		        (SELECT COALESCE(MAX(number), 0) + 1 FROM issue WHERE workspace_id = $1))
		RETURNING id
	`, workspaceID, creatorID, parentIssueID).Scan(&issueID)
	if err != nil {
		t.Fatalf("createTestSubIssue: %v", err)
	}
	return issueID
}

// newNotificationBus creates a bus with subscriber + notification listeners registered.
func newNotificationBus(t *testing.T, queries *db.Queries) *events.Bus {
	t.Helper()
	bus := events.New()
	registerSubscriberListeners(bus, testPool)
	registerNotificationListeners(bus, testPool)
	return bus
}

// TestNotification_IssueCreated_AssigneeNotified verifies that when an issue is
// created with an assignee different from the creator, the assignee receives an
// "issue_assigned" inbox notification and the creator receives nothing.
func TestNotification_IssueCreated_AssigneeNotified(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	assigneeEmail := "notif-assignee-created@multica.ai"
	assigneeID := createNotificationMember(t, assigneeEmail)
	t.Cleanup(func() { cleanupTestUser(t, assigneeEmail) })

	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		cleanupTestIssue(t, issueID)
	})

	// Track inbox:new events
	var inboxEvents []events.Event
	bus.Subscribe(protocol.EventInboxNew, func(e events.Event) {
		inboxEvents = append(inboxEvents, e)
	})

	assigneeType := "member"
	bus.Publish(events.Event{
		Type:        protocol.EventIssueCreated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "member",
		ActorID:     testUserID,
		Payload: map[string]any{
			"issue": handler.IssueResponse{
				ID:           issueID,
				WorkspaceID:  testWorkspaceID,
				Title:        "notif test issue",
				Status:       "todo",
				Priority:     "medium",
				CreatorType:  "member",
				CreatorID:    testUserID,
				AssigneeType: &assigneeType,
				AssigneeID:   &assigneeID,
			},
		},
	})

	// Assignee should have an inbox item
	items := inboxItemsForRecipient(t, queries, assigneeID)
	if len(items) != 1 {
		t.Fatalf("expected 1 inbox item for assignee, got %d", len(items))
	}
	if items[0].Type != "issue_assigned" {
		t.Fatalf("expected type 'issue_assigned', got %q", items[0].Type)
	}
	if items[0].Severity != "action_required" {
		t.Fatalf("expected severity 'action_required', got %q", items[0].Severity)
	}

	// Creator (actor) should NOT have any inbox items
	creatorItems := inboxItemsForRecipient(t, queries, testUserID)
	if len(creatorItems) != 0 {
		t.Fatalf("expected 0 inbox items for creator, got %d", len(creatorItems))
	}

	// At least one inbox:new event should have been published
	if len(inboxEvents) < 1 {
		t.Fatal("expected at least 1 inbox:new event")
	}
}

// TestNotification_IssueCreated_SelfAssign verifies that when the creator
// assigns the issue to themselves, no notification is generated.
func TestNotification_IssueCreated_SelfAssign(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		cleanupTestIssue(t, issueID)
	})

	var inboxEvents []events.Event
	bus.Subscribe(protocol.EventInboxNew, func(e events.Event) {
		inboxEvents = append(inboxEvents, e)
	})

	assigneeType := "member"
	assigneeID := testUserID // self-assign
	bus.Publish(events.Event{
		Type:        protocol.EventIssueCreated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "member",
		ActorID:     testUserID,
		Payload: map[string]any{
			"issue": handler.IssueResponse{
				ID:           issueID,
				WorkspaceID:  testWorkspaceID,
				Title:        "self-assign issue",
				Status:       "todo",
				Priority:     "medium",
				CreatorType:  "member",
				CreatorID:    testUserID,
				AssigneeType: &assigneeType,
				AssigneeID:   &assigneeID,
			},
		},
	})

	items := inboxItemsForRecipient(t, queries, testUserID)
	if len(items) != 0 {
		t.Fatalf("expected 0 inbox items for self-assign, got %d", len(items))
	}
	if len(inboxEvents) != 0 {
		t.Fatalf("expected 0 inbox:new events for self-assign, got %d", len(inboxEvents))
	}
}

// TestNotification_IssueCreated_NoAssignee verifies that when an issue is
// created without an assignee, no notifications are generated.
func TestNotification_IssueCreated_NoAssignee(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		cleanupTestIssue(t, issueID)
	})

	var inboxEvents []events.Event
	bus.Subscribe(protocol.EventInboxNew, func(e events.Event) {
		inboxEvents = append(inboxEvents, e)
	})

	bus.Publish(events.Event{
		Type:        protocol.EventIssueCreated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "member",
		ActorID:     testUserID,
		Payload: map[string]any{
			"issue": handler.IssueResponse{
				ID:          issueID,
				WorkspaceID: testWorkspaceID,
				Title:       "no assignee issue",
				Status:      "todo",
				Priority:    "medium",
				CreatorType: "member",
				CreatorID:   testUserID,
			},
		},
	})

	items := inboxItemsForRecipient(t, queries, testUserID)
	if len(items) != 0 {
		t.Fatalf("expected 0 inbox items for no-assignee issue, got %d", len(items))
	}
	if len(inboxEvents) != 0 {
		t.Fatalf("expected 0 inbox:new events, got %d", len(inboxEvents))
	}
}

// TestNotification_StatusChanged verifies that all subscribers except the actor
// receive a "status_changed" notification when an issue status changes.
func TestNotification_StatusChanged(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	// Create two extra users as subscribers
	sub1Email := "notif-sub1-status@multica.ai"
	sub1ID := createNotificationMember(t, sub1Email)
	t.Cleanup(func() { cleanupTestUser(t, sub1Email) })

	sub2Email := "notif-sub2-status@multica.ai"
	sub2ID := createNotificationMember(t, sub2Email)
	t.Cleanup(func() { cleanupTestUser(t, sub2Email) })
	enableStatusChanges(t, sub1ID, sub2ID)

	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		cleanupTestIssue(t, issueID)
	})

	// Manually add subscribers before the event fires
	addTestSubscriber(t, issueID, "member", testUserID, "creator")
	addTestSubscriber(t, issueID, "member", sub1ID, "assignee")
	addTestSubscriber(t, issueID, "member", sub2ID, "commenter")

	bus.Publish(events.Event{
		Type:        protocol.EventIssueUpdated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "member",
		ActorID:     testUserID, // actor is the creator
		Payload: map[string]any{
			"issue": handler.IssueResponse{
				ID:          issueID,
				WorkspaceID: testWorkspaceID,
				Title:       "status test issue",
				Status:      "in_progress",
				Priority:    "medium",
				CreatorType: "member",
				CreatorID:   testUserID,
			},
			"assignee_changed": false,
			"status_changed":   true,
			"prev_status":      "todo",
		},
	})

	// Actor (testUserID) should NOT get a notification
	actorItems := inboxItemsForRecipient(t, queries, testUserID)
	if len(actorItems) != 0 {
		t.Fatalf("expected 0 inbox items for actor, got %d", len(actorItems))
	}

	// sub1 should get a status_changed notification
	sub1Items := inboxItemsForRecipient(t, queries, sub1ID)
	if len(sub1Items) != 1 {
		t.Fatalf("expected 1 inbox item for sub1, got %d", len(sub1Items))
	}
	if sub1Items[0].Type != "status_changed" {
		t.Fatalf("expected type 'status_changed', got %q", sub1Items[0].Type)
	}
	if sub1Items[0].Severity != "info" {
		t.Fatalf("expected severity 'info', got %q", sub1Items[0].Severity)
	}
	// Title is now just the issue title; details contain from/to
	expectedTitle := "status test issue"
	if sub1Items[0].Title != expectedTitle {
		t.Fatalf("expected title %q, got %q", expectedTitle, sub1Items[0].Title)
	}

	// sub2 should also get a status_changed notification
	sub2Items := inboxItemsForRecipient(t, queries, sub2ID)
	if len(sub2Items) != 1 {
		t.Fatalf("expected 1 inbox item for sub2, got %d", len(sub2Items))
	}
	if sub2Items[0].Type != "status_changed" {
		t.Fatalf("expected type 'status_changed', got %q", sub2Items[0].Type)
	}
}

// TestNotification_StatusChanged_Muted verifies that status changes are muted
// by default (MUL-9449): only a member who turned them on gets a row, and an
// explicit "muted" still drops it.
func TestNotification_StatusChanged_Muted(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	defaultEmail := "notif-default-status@multica.ai"
	defaultID := createNotificationMember(t, defaultEmail)
	t.Cleanup(func() { cleanupTestUser(t, defaultEmail) })

	mutedEmail := "notif-muted-status@multica.ai"
	mutedID := createNotificationMember(t, mutedEmail)
	t.Cleanup(func() { cleanupTestUser(t, mutedEmail) })
	setNotificationPref(t, mutedID, "status_changes", "muted")

	// A stored row without the key still applies the default.
	otherPrefEmail := "notif-other-pref-status@multica.ai"
	otherPrefID := createNotificationMember(t, otherPrefEmail)
	t.Cleanup(func() { cleanupTestUser(t, otherPrefEmail) })
	setNotificationPref(t, otherPrefID, "comments", "muted")

	optedInEmail := "notif-opted-in-status@multica.ai"
	optedInID := createNotificationMember(t, optedInEmail)
	t.Cleanup(func() { cleanupTestUser(t, optedInEmail) })
	enableStatusChanges(t, optedInID)

	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		cleanupTestIssue(t, issueID)
	})

	for _, id := range []string{defaultID, mutedID, otherPrefID, optedInID} {
		addTestSubscriber(t, issueID, "member", id, "commenter")
	}

	publishStatusChange(bus, issueID, "in_progress", "todo")

	for name, c := range map[string]struct {
		id   string
		want int
	}{
		"default":         {defaultID, 0},
		"muted":           {mutedID, 0},
		"other pref only": {otherPrefID, 0},
		"opted in":        {optedInID, 1},
	} {
		if got := len(inboxItemsForRecipient(t, queries, c.id)); got != c.want {
			t.Errorf("%s subscriber: %d inbox items, want %d", name, got, c.want)
		}
	}
}

// TestNotification_ReactionAdded_Muted verifies that reactions="muted" stops
// the reaction_added row an issue creator would otherwise get.
func TestNotification_ReactionAdded_Muted(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	for _, tc := range []struct {
		name  string
		prefs string
		want  int
	}{
		{"reactions muted", `{"reactions":"muted"}`, 0},
		{"comments muted", `{"comments":"muted"}`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			email := "notif-reaction-" + strings.ReplaceAll(tc.name, " ", "-") + "@multica.ai"
			creatorID := createNotificationMember(t, email)
			t.Cleanup(func() { cleanupTestUser(t, email) })

			issueID := createTestIssue(t, testWorkspaceID, creatorID)
			t.Cleanup(func() {
				cleanupInboxForIssue(t, issueID)
				cleanupTestIssue(t, issueID)
			})

			if _, err := testPool.Exec(context.Background(), `
				INSERT INTO notification_preference (workspace_id, user_id, preferences)
				VALUES ($1, $2, $3::jsonb)
			`, testWorkspaceID, creatorID, tc.prefs); err != nil {
				t.Fatalf("seed notification preference: %v", err)
			}

			bus.Publish(events.Event{
				Type:        protocol.EventIssueReactionAdded,
				WorkspaceID: testWorkspaceID,
				ActorType:   "member",
				ActorID:     testUserID,
				Payload: map[string]any{
					"reaction":     handler.IssueReactionResponse{Emoji: "👍"},
					"creator_type": "member",
					"creator_id":   creatorID,
					"issue_id":     issueID,
					"issue_title":  "reaction mute test issue",
					"issue_status": "todo",
				},
			})

			if items := inboxItemsForRecipient(t, queries, creatorID); len(items) != tc.want {
				t.Fatalf("expected %d inbox items for creator, got %d", tc.want, len(items))
			}
		})
	}
}

// TestNotification_CommentMentionIsOneNotification verifies that a subscriber
// @mentioned in a comment gets one `mentioned` row carrying the comment, not a
// `new_comment` row as well, while a subscriber who muted mentions still gets
// the comment.
func TestNotification_CommentMentionIsOneNotification(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	mentionedEmail := "notif-comment-mentioned@multica.ai"
	mentionedID := createNotificationMember(t, mentionedEmail)
	t.Cleanup(func() { cleanupTestUser(t, mentionedEmail) })

	mutedEmail := "notif-comment-mentions-muted@multica.ai"
	mutedID := createNotificationMember(t, mutedEmail)
	t.Cleanup(func() { cleanupTestUser(t, mutedEmail) })

	otherEmail := "notif-comment-other@multica.ai"
	otherID := createNotificationMember(t, otherEmail)
	t.Cleanup(func() { cleanupTestUser(t, otherEmail) })

	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		cleanupTestIssue(t, issueID)
	})

	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO notification_preference (workspace_id, user_id, preferences)
		VALUES ($1, $2, '{"mentions":"muted"}'::jsonb)
	`, testWorkspaceID, mutedID); err != nil {
		t.Fatalf("seed muted notification preference: %v", err)
	}

	addTestSubscriber(t, issueID, "member", mentionedID, "commenter")
	addTestSubscriber(t, issueID, "member", mutedID, "commenter")
	addTestSubscriber(t, issueID, "member", otherID, "commenter")

	content := "[@A](mention://member/" + mentionedID + ") [@B](mention://member/" + mutedID + ") please look"
	bus.Publish(events.Event{
		Type:        protocol.EventCommentCreated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "member",
		ActorID:     testUserID,
		Payload: map[string]any{
			"comment": handler.CommentResponse{
				ID:         "00000000-0000-0000-0000-000000000000",
				IssueID:    issueID,
				AuthorType: "member",
				AuthorID:   testUserID,
				Content:    content,
				Type:       "comment",
			},
			"issue_title":  "comment mention test issue",
			"issue_status": "todo",
		},
	})

	for _, tc := range []struct {
		name        string
		recipientID string
		wantType    string
	}{
		{"mentioned subscriber", mentionedID, "mentioned"},
		{"subscriber who muted mentions", mutedID, "new_comment"},
		{"subscriber not mentioned", otherID, "new_comment"},
	} {
		items := inboxItemsForRecipient(t, queries, tc.recipientID)
		if len(items) != 1 {
			t.Fatalf("%s: expected 1 inbox item, got %d", tc.name, len(items))
		}
		if items[0].Type != tc.wantType {
			t.Fatalf("%s: expected type %q, got %q", tc.name, tc.wantType, items[0].Type)
		}
		if items[0].Body.String != content {
			t.Fatalf("%s: expected the comment as body, got %q", tc.name, items[0].Body.String)
		}
	}
}

// TestNotification_CommentCreated verifies that all subscribers except the
// commenter receive a "new_comment" notification.
func TestNotification_CommentCreated(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	commenterEmail := "notif-commenter@multica.ai"
	commenterID := createNotificationMember(t, commenterEmail)
	t.Cleanup(func() { cleanupTestUser(t, commenterEmail) })

	sub1Email := "notif-sub1-comment@multica.ai"
	sub1ID := createNotificationMember(t, sub1Email)
	t.Cleanup(func() { cleanupTestUser(t, sub1Email) })

	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		cleanupTestIssue(t, issueID)
	})

	// Pre-add subscribers: creator and sub1. The commenter will also be added
	// by subscriber_listeners when the event fires.
	addTestSubscriber(t, issueID, "member", testUserID, "creator")
	addTestSubscriber(t, issueID, "member", sub1ID, "assignee")

	bus.Publish(events.Event{
		Type:        protocol.EventCommentCreated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "member",
		ActorID:     commenterID, // commenter is the actor
		Payload: map[string]any{
			"comment": handler.CommentResponse{
				ID:         "00000000-0000-0000-0000-000000000000",
				IssueID:    issueID,
				AuthorType: "member",
				AuthorID:   commenterID,
				Content:    "test comment content",
				Type:       "comment",
			},
			"issue_title":  "comment test issue",
			"issue_status": "todo",
		},
	})

	// Creator should get a new_comment notification
	creatorItems := inboxItemsForRecipient(t, queries, testUserID)
	if len(creatorItems) != 1 {
		t.Fatalf("expected 1 inbox item for creator, got %d", len(creatorItems))
	}
	if creatorItems[0].Type != "new_comment" {
		t.Fatalf("expected type 'new_comment', got %q", creatorItems[0].Type)
	}
	if creatorItems[0].Severity != "info" {
		t.Fatalf("expected severity 'info', got %q", creatorItems[0].Severity)
	}

	// sub1 should also get a new_comment notification
	sub1Items := inboxItemsForRecipient(t, queries, sub1ID)
	if len(sub1Items) != 1 {
		t.Fatalf("expected 1 inbox item for sub1, got %d", len(sub1Items))
	}
	if sub1Items[0].Type != "new_comment" {
		t.Fatalf("expected type 'new_comment', got %q", sub1Items[0].Type)
	}

	// Commenter (actor) should NOT get a notification
	commenterItems := inboxItemsForRecipient(t, queries, commenterID)
	if len(commenterItems) != 0 {
		t.Fatalf("expected 0 inbox items for commenter, got %d", len(commenterItems))
	}
}

// TestNotification_SystemCommentSkipsInboxAndMentions guards the MUL-2538
// must-fix: a comment with author_type='system' (the platform-generated
// child-done parent notify) must NOT create any inbox rows for parent
// subscribers and must NOT spawn mention-inbox rows even if the body string
// contains markdown mentions. The reviewer's concern was that a child title
// containing `mention://member/<uuid>` would silently light up that member's
// inbox once the title was transcluded into the system comment body —
// because the generic comment:created listener treated all comments
// identically. The fix is to gate at author_type='system'.
func TestNotification_SystemCommentSkipsInboxAndMentions(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	// Subscriber on the issue who would normally receive new_comment.
	subEmail := "notif-system-comment-sub@multica.ai"
	subID := createNotificationMember(t, subEmail)
	t.Cleanup(func() { cleanupTestUser(t, subEmail) })

	// A second member whose UUID we will smuggle into the system-comment
	// body as a fake mention to prove the listener does not parse it.
	targetEmail := "notif-system-comment-target@multica.ai"
	targetID := createNotificationMember(t, targetEmail)
	t.Cleanup(func() { cleanupTestUser(t, targetEmail) })

	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		cleanupTestIssue(t, issueID)
	})

	addTestSubscriber(t, issueID, "member", subID, "manual")

	// Publish a system-authored comment that transcludes a member mention
	// in the body — the exact attack vector the reviewer flagged. If the
	// generic listener path runs, the new_comment row will fire for `sub`
	// and the mention path will fire for `target`.
	bus.Publish(events.Event{
		Type:        protocol.EventCommentCreated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "system",
		ActorID:     "",
		Payload: map[string]any{
			"comment": handler.CommentResponse{
				ID:         "00000000-0000-0000-0000-000000000000",
				IssueID:    issueID,
				AuthorType: "system",
				AuthorID:   "00000000-0000-0000-0000-000000000000",
				Content:    "Sub-issue done — see [@Target](mention://member/" + targetID + ").",
				Type:       "system",
			},
			"issue_title":  "system comment isolation",
			"issue_status": "in_progress",
		},
	})

	if items := inboxItemsForRecipient(t, queries, subID); len(items) != 0 {
		t.Errorf("expected 0 inbox rows for issue subscriber, got %d", len(items))
	}
	if items := inboxItemsForRecipient(t, queries, targetID); len(items) != 0 {
		t.Errorf("expected 0 inbox rows for smuggled @mention target, got %d", len(items))
	}
}

// TestSubscriberSystemCommentDoesNotSubscribe guards the same boundary on
// the subscriber listener: a system-authored comment must NOT be treated as
// "a commenter joined the conversation." The CHECK constraint on
// issue_subscriber.user_type only permits ('member','agent'); without the
// author_type='system' early-return, AddIssueSubscriber would log a noisy
// constraint violation on every child-done event.
func TestSubscriberSystemCommentDoesNotSubscribe(t *testing.T) {
	queries := db.New(testPool)
	bus := events.New()
	registerSubscriberListeners(bus, testPool)

	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() { cleanupTestIssue(t, issueID) })

	bus.Publish(events.Event{
		Type:        protocol.EventCommentCreated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "system",
		ActorID:     "",
		Payload: map[string]any{
			"comment": handler.CommentResponse{
				ID:         "00000000-0000-0000-0000-000000000000",
				IssueID:    issueID,
				AuthorType: "system",
				AuthorID:   "00000000-0000-0000-0000-000000000000",
				Content:    "platform notify",
				Type:       "system",
			},
		},
	})

	if count := subscriberCount(t, queries, issueID); count != 0 {
		t.Fatalf("expected 0 subscribers after system comment, got %d", count)
	}
}

// TestNotification_AssigneeChanged verifies the full assignee change flow:
// - New assignee gets "issue_assigned" (Direct)
// - Old assignee gets "unassigned" (Direct)
// - Other subscribers get "assignee_changed" (Subscriber), excluding actor + old + new
// - Actor gets nothing
func TestNotification_AssigneeChanged(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	oldAssigneeEmail := "notif-old-assignee@multica.ai"
	oldAssigneeID := createNotificationMember(t, oldAssigneeEmail)
	t.Cleanup(func() { cleanupTestUser(t, oldAssigneeEmail) })

	newAssigneeEmail := "notif-new-assignee@multica.ai"
	newAssigneeID := createNotificationMember(t, newAssigneeEmail)
	t.Cleanup(func() { cleanupTestUser(t, newAssigneeEmail) })

	bystanderEmail := "notif-bystander@multica.ai"
	bystanderID := createNotificationMember(t, bystanderEmail)
	t.Cleanup(func() { cleanupTestUser(t, bystanderEmail) })

	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		cleanupTestIssue(t, issueID)
	})

	// Pre-add subscribers: creator, old assignee, bystander
	addTestSubscriber(t, issueID, "member", testUserID, "creator")
	addTestSubscriber(t, issueID, "member", oldAssigneeID, "assignee")
	addTestSubscriber(t, issueID, "member", bystanderID, "commenter")

	newAssigneeType := "member"
	oldAssigneeType := "member"
	bus.Publish(events.Event{
		Type:        protocol.EventIssueUpdated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "member",
		ActorID:     testUserID, // actor is the creator
		Payload: map[string]any{
			"issue": handler.IssueResponse{
				ID:           issueID,
				WorkspaceID:  testWorkspaceID,
				Title:        "assignee change issue",
				Status:       "todo",
				Priority:     "medium",
				CreatorType:  "member",
				CreatorID:    testUserID,
				AssigneeType: &newAssigneeType,
				AssigneeID:   &newAssigneeID,
			},
			"assignee_changed":   true,
			"status_changed":     false,
			"prev_assignee_type": &oldAssigneeType,
			"prev_assignee_id":   &oldAssigneeID,
		},
	})

	// New assignee should get "issue_assigned"
	newItems := inboxItemsForRecipient(t, queries, newAssigneeID)
	if len(newItems) != 1 {
		t.Fatalf("expected 1 inbox item for new assignee, got %d", len(newItems))
	}
	if newItems[0].Type != "issue_assigned" {
		t.Fatalf("expected type 'issue_assigned', got %q", newItems[0].Type)
	}
	if newItems[0].Severity != "action_required" {
		t.Fatalf("expected severity 'action_required', got %q", newItems[0].Severity)
	}

	// Old assignee should get "unassigned"
	oldItems := inboxItemsForRecipient(t, queries, oldAssigneeID)
	if len(oldItems) != 1 {
		t.Fatalf("expected 1 inbox item for old assignee, got %d", len(oldItems))
	}
	if oldItems[0].Type != "unassigned" {
		t.Fatalf("expected type 'unassigned', got %q", oldItems[0].Type)
	}
	if oldItems[0].Severity != "info" {
		t.Fatalf("expected severity 'info', got %q", oldItems[0].Severity)
	}

	// Bystander should get "assignee_changed"
	bystanderItems := inboxItemsForRecipient(t, queries, bystanderID)
	if len(bystanderItems) != 1 {
		t.Fatalf("expected 1 inbox item for bystander, got %d", len(bystanderItems))
	}
	if bystanderItems[0].Type != "assignee_changed" {
		t.Fatalf("expected type 'assignee_changed', got %q", bystanderItems[0].Type)
	}
	if bystanderItems[0].Severity != "info" {
		t.Fatalf("expected severity 'info', got %q", bystanderItems[0].Severity)
	}

	// Actor (testUserID / creator) should NOT get any notification
	actorItems := inboxItemsForRecipient(t, queries, testUserID)
	if len(actorItems) != 0 {
		t.Fatalf("expected 0 inbox items for actor, got %d", len(actorItems))
	}
}

// TestNotification_TaskCompleted verifies that task:completed events do NOT
// create inbox notifications (completion is visible from the status change).
func TestNotification_TaskCompleted(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		cleanupTestIssue(t, issueID)
	})

	// The agent ID (acting as system actor)
	agentID := "00000000-0000-0000-0000-aaaaaaaaaaaa"

	// Pre-add subscribers: creator and the agent
	addTestSubscriber(t, issueID, "member", testUserID, "creator")
	addTestSubscriber(t, issueID, "agent", agentID, "assignee")

	bus.Publish(events.Event{
		Type:        protocol.EventTaskCompleted,
		WorkspaceID: testWorkspaceID,
		ActorType:   "system",
		ActorID:     "",
		Payload: map[string]any{
			"task_id":  "00000000-0000-0000-0000-bbbbbbbbbbbb",
			"agent_id": agentID,
			"issue_id": issueID,
			"status":   "completed",
		},
	})

	// No inbox notification should be created for task:completed
	creatorItems := inboxItemsForRecipient(t, queries, testUserID)
	if len(creatorItems) != 0 {
		t.Fatalf("expected 0 inbox items for creator on task:completed, got %d", len(creatorItems))
	}
}

// TestNotification_TaskFailed verifies that subscribers get a "task_failed"
// notification when a task fails, excluding the agent.
func TestNotification_TaskFailed(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		cleanupTestIssue(t, issueID)
	})

	agentID := "00000000-0000-0000-0000-aaaaaaaaaaaa"

	addTestSubscriber(t, issueID, "member", testUserID, "creator")
	addTestSubscriber(t, issueID, "agent", agentID, "assignee")

	bus.Publish(events.Event{
		Type:        protocol.EventTaskFailed,
		WorkspaceID: testWorkspaceID,
		ActorType:   "system",
		ActorID:     "",
		Payload: map[string]any{
			"task_id":  "00000000-0000-0000-0000-bbbbbbbbbbbb",
			"agent_id": agentID,
			"issue_id": issueID,
			"status":   "failed",
		},
	})

	creatorItems := inboxItemsForRecipient(t, queries, testUserID)
	if len(creatorItems) != 1 {
		t.Fatalf("expected 1 inbox item for creator, got %d", len(creatorItems))
	}
	if creatorItems[0].Type != "task_failed" {
		t.Fatalf("expected type 'task_failed', got %q", creatorItems[0].Type)
	}
	if creatorItems[0].Severity != "action_required" {
		t.Fatalf("expected severity 'action_required', got %q", creatorItems[0].Severity)
	}
	var details map[string]string
	if err := json.Unmarshal(creatorItems[0].Details, &details); err != nil {
		t.Fatalf("unmarshal details: %v", err)
	}
	if details["task_id"] != "00000000-0000-0000-0000-bbbbbbbbbbbb" {
		t.Fatalf("expected details to name the failed task, got %v", details)
	}
}

// TestNotification_PriorityChanged verifies that all subscribers except the actor
// receive a "priority_changed" notification when an issue priority changes.
func TestNotification_PriorityChanged(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	sub1Email := "notif-sub1-priority@multica.ai"
	sub1ID := createNotificationMember(t, sub1Email)
	t.Cleanup(func() { cleanupTestUser(t, sub1Email) })

	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		cleanupTestIssue(t, issueID)
	})

	addTestSubscriber(t, issueID, "member", testUserID, "creator")
	addTestSubscriber(t, issueID, "member", sub1ID, "assignee")

	bus.Publish(events.Event{
		Type:        protocol.EventIssueUpdated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "member",
		ActorID:     testUserID,
		Payload: map[string]any{
			"issue": handler.IssueResponse{
				ID:          issueID,
				WorkspaceID: testWorkspaceID,
				Title:       "priority test issue",
				Status:      "todo",
				Priority:    "high",
				CreatorType: "member",
				CreatorID:   testUserID,
			},
			"assignee_changed": false,
			"status_changed":   false,
			"priority_changed": true,
			"prev_priority":    "medium",
		},
	})

	// Actor should NOT get a notification
	actorItems := inboxItemsForRecipient(t, queries, testUserID)
	if len(actorItems) != 0 {
		t.Fatalf("expected 0 inbox items for actor, got %d", len(actorItems))
	}

	// sub1 should get a priority_changed notification
	sub1Items := inboxItemsForRecipient(t, queries, sub1ID)
	if len(sub1Items) != 1 {
		t.Fatalf("expected 1 inbox item for sub1, got %d", len(sub1Items))
	}
	if sub1Items[0].Type != "priority_changed" {
		t.Fatalf("expected type 'priority_changed', got %q", sub1Items[0].Type)
	}
	if sub1Items[0].Severity != "info" {
		t.Fatalf("expected severity 'info', got %q", sub1Items[0].Severity)
	}
	// Title is now just the issue title; details contain from/to
	expectedTitle := "priority test issue"
	if sub1Items[0].Title != expectedTitle {
		t.Fatalf("expected title %q, got %q", expectedTitle, sub1Items[0].Title)
	}
}

// TestNotification_DueDateChanged verifies that all subscribers except the actor
// receive a "due_date_changed" notification when an issue due date changes.
func TestNotification_DueDateChanged(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	sub1Email := "notif-sub1-duedate@multica.ai"
	sub1ID := createNotificationMember(t, sub1Email)
	t.Cleanup(func() { cleanupTestUser(t, sub1Email) })

	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		cleanupTestIssue(t, issueID)
	})

	addTestSubscriber(t, issueID, "member", testUserID, "creator")
	addTestSubscriber(t, issueID, "member", sub1ID, "assignee")

	dueDate := "2026-04-15"
	bus.Publish(events.Event{
		Type:        protocol.EventIssueUpdated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "member",
		ActorID:     testUserID,
		Payload: map[string]any{
			"issue": handler.IssueResponse{
				ID:          issueID,
				WorkspaceID: testWorkspaceID,
				Title:       "due date test issue",
				Status:      "todo",
				Priority:    "medium",
				CreatorType: "member",
				CreatorID:   testUserID,
				DueDate:     &dueDate,
			},
			"assignee_changed": false,
			"status_changed":   false,
			"due_date_changed": true,
		},
	})

	// Actor should NOT get a notification
	actorItems := inboxItemsForRecipient(t, queries, testUserID)
	if len(actorItems) != 0 {
		t.Fatalf("expected 0 inbox items for actor, got %d", len(actorItems))
	}

	// sub1 should get a due_date_changed notification
	sub1Items := inboxItemsForRecipient(t, queries, sub1ID)
	if len(sub1Items) != 1 {
		t.Fatalf("expected 1 inbox item for sub1, got %d", len(sub1Items))
	}
	if sub1Items[0].Type != "due_date_changed" {
		t.Fatalf("expected type 'due_date_changed', got %q", sub1Items[0].Type)
	}
	if sub1Items[0].Severity != "info" {
		t.Fatalf("expected severity 'info', got %q", sub1Items[0].Severity)
	}
}

// TestNotification_StartDateChanged verifies that subscribers (except the actor)
// receive a "start_date_changed" notification when an issue start date changes.
func TestNotification_StartDateChanged(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	sub1Email := "notif-sub1-startdate@multica.ai"
	sub1ID := createNotificationMember(t, sub1Email)
	t.Cleanup(func() { cleanupTestUser(t, sub1Email) })

	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		cleanupTestIssue(t, issueID)
	})

	addTestSubscriber(t, issueID, "member", testUserID, "creator")
	addTestSubscriber(t, issueID, "member", sub1ID, "assignee")

	startDate := "2026-04-01"
	bus.Publish(events.Event{
		Type:        protocol.EventIssueUpdated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "member",
		ActorID:     testUserID,
		Payload: map[string]any{
			"issue": handler.IssueResponse{
				ID:          issueID,
				WorkspaceID: testWorkspaceID,
				Title:       "start date test issue",
				Status:      "todo",
				Priority:    "medium",
				CreatorType: "member",
				CreatorID:   testUserID,
				StartDate:   &startDate,
			},
			"assignee_changed":   false,
			"status_changed":     false,
			"start_date_changed": true,
		},
	})

	// Actor should NOT get a notification
	actorItems := inboxItemsForRecipient(t, queries, testUserID)
	if len(actorItems) != 0 {
		t.Fatalf("expected 0 inbox items for actor, got %d", len(actorItems))
	}

	sub1Items := inboxItemsForRecipient(t, queries, sub1ID)
	if len(sub1Items) != 1 {
		t.Fatalf("expected 1 inbox item for sub1, got %d", len(sub1Items))
	}
	if sub1Items[0].Type != "start_date_changed" {
		t.Fatalf("expected type 'start_date_changed', got %q", sub1Items[0].Type)
	}
	if sub1Items[0].Severity != "info" {
		t.Fatalf("expected severity 'info', got %q", sub1Items[0].Severity)
	}
}

// TestNotification_ParentBubble_StatusChanged verifies that a status_changed
// event on a sub-issue bubbles to subscribers of the parent issue.
func TestNotification_ParentBubble_StatusChanged(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	parentSubEmail := "notif-parent-sub-status@multica.ai"
	parentSubID := createNotificationMember(t, parentSubEmail)
	t.Cleanup(func() { cleanupTestUser(t, parentSubEmail) })
	enableStatusChanges(t, parentSubID)

	parentID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, parentID)
		cleanupTestIssue(t, parentID)
	})
	subID := createTestSubIssue(t, testWorkspaceID, testUserID, parentID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, subID)
		cleanupTestIssue(t, subID)
	})

	// Subscribe a watcher to the parent only — they should hear about
	// status changes on the sub-issue.
	addTestSubscriber(t, parentID, "member", parentSubID, "manual")

	bus.Publish(events.Event{
		Type:        protocol.EventIssueUpdated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "member",
		ActorID:     testUserID,
		Payload: map[string]any{
			"issue": handler.IssueResponse{
				ID:          subID,
				WorkspaceID: testWorkspaceID,
				Title:       "sub-issue status bubble",
				// Not done: a done issue's notifications are archived at once.
				Status:      "in_review",
				Priority:    "medium",
				CreatorType: "member",
				CreatorID:   testUserID,
			},
			"assignee_changed": false,
			"status_changed":   true,
			"prev_status":      "in_progress",
		},
	})

	items := inboxItemsForRecipient(t, queries, parentSubID)
	if len(items) != 1 {
		t.Fatalf("expected 1 inbox item bubbled to parent subscriber, got %d", len(items))
	}
	if items[0].Type != "status_changed" {
		t.Fatalf("expected type 'status_changed', got %q", items[0].Type)
	}
	// The inbox item should point to the sub-issue, not the parent.
	if util.UUIDToString(items[0].IssueID) != subID {
		t.Fatalf("expected inbox item issue_id=%s (sub-issue), got %s",
			subID, util.UUIDToString(items[0].IssueID))
	}
}

// TestNotification_ParentBubble_ChildOptOut suppresses the parent bubble for
// a user who explicitly unsubscribed from the child, while leaving the bubble
// visible to other parent subscribers.
func TestNotification_ParentBubble_ChildOptOut(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	optedOutEmail := "notif-parent-child-opted-out@multica.ai"
	optedOutID := createNotificationMember(t, optedOutEmail)
	t.Cleanup(func() { cleanupTestUser(t, optedOutEmail) })
	enableStatusChanges(t, optedOutID)

	normalEmail := "notif-parent-child-opted-in@multica.ai"
	normalID := createNotificationMember(t, normalEmail)
	t.Cleanup(func() { cleanupTestUser(t, normalEmail) })
	enableStatusChanges(t, normalID)

	parentID := createTestIssue(t, testWorkspaceID, testUserID)
	childID := createTestSubIssue(t, testWorkspaceID, testUserID, parentID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, parentID)
		cleanupInboxForIssue(t, childID)
		cleanupTestIssue(t, childID)
		cleanupTestIssue(t, parentID)
	})

	addTestSubscriber(t, parentID, "member", optedOutID, "manual")
	addTestSubscriber(t, parentID, "member", normalID, "manual")
	// Create the active child subscription first so the normal unsubscribe path
	// records an opt-out tombstone for this user.
	addTestSubscriber(t, childID, "member", optedOutID, "manual")
	if err := queries.RemoveIssueSubscriber(context.Background(), db.RemoveIssueSubscriberParams{
		IssueID:  parseUUID(childID),
		UserType: "member",
		UserID:   parseUUID(optedOutID),
	}); err != nil {
		t.Fatalf("remove child subscription: %v", err)
	}

	bus.Publish(events.Event{
		Type:        protocol.EventIssueUpdated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "member",
		ActorID:     testUserID,
		Payload: map[string]any{
			"issue": handler.IssueResponse{
				ID:          childID,
				WorkspaceID: testWorkspaceID,
				Title:       "child opt-out",
				Status:      "in_review",
				Priority:    "medium",
				CreatorType: "member",
				CreatorID:   testUserID,
			},
			"status_changed": true,
			"prev_status":    "in_progress",
		},
	})

	if items := inboxItemsForRecipient(t, queries, optedOutID); len(items) != 0 {
		t.Fatalf("expected opted-out parent watcher to receive no child bubble, got %d", len(items))
	}
	if items := inboxItemsForRecipient(t, queries, normalID); len(items) != 1 || items[0].Type != "status_changed" {
		t.Fatalf("expected other parent watcher to receive child status update, got %#v", items)
	}
}

// TestNotification_ParentBubble_ParentOnlyWatcherUnsubscribeAndUndo verifies
// the full flow for a member who watches only the parent issue (no direct child
// or project subscription): unsubscribing from the child via the HTTP endpoint
// writes a synthetic issue-scoped tombstone that silences bubbled updates, and
// undoing removes that tombstone so bubbling resumes with no direct child
// subscription left behind.
func TestNotification_ParentBubble_ParentOnlyWatcherUnsubscribeAndUndo(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)
	h := handler.New(queries, testPool, nil, bus, nil, nil, nil, nil, handler.Config{})

	watcherEmail := "notif-parent-only-watcher-undo@multica.ai"
	watcherID := createNotificationMember(t, watcherEmail)
	t.Cleanup(func() { cleanupTestUser(t, watcherEmail) })
	enableStatusChanges(t, watcherID)

	otherEmail := "notif-parent-only-other@multica.ai"
	otherID := createNotificationMember(t, otherEmail)
	t.Cleanup(func() { cleanupTestUser(t, otherEmail) })
	enableStatusChanges(t, otherID)

	parentID := createTestIssue(t, testWorkspaceID, testUserID)
	childID := createTestSubIssue(t, testWorkspaceID, testUserID, parentID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, parentID)
		cleanupInboxForIssue(t, childID)
		cleanupTestIssue(t, childID)
		cleanupTestIssue(t, parentID)
	})

	// Subscribe both members to the parent only (neither has a row on childID).
	addTestSubscriber(t, parentID, "member", watcherID, "manual")
	addTestSubscriber(t, parentID, "member", otherID, "manual")

	callEndpoint := func(fn http.HandlerFunc, issueID, path, userID string) *testutil.Response {
		t.Helper()
		req := testutil.WithURLParams(testutil.JSONRequest(http.MethodPost, path, nil), "id", issueID)
		req.Header.Set("X-User-ID", userID)
		req.Header.Set("X-Workspace-ID", testWorkspaceID)
		return testutil.Call(t, fn, req)
	}
	publishChildStatus := func(prev, next string) {
		bus.Publish(events.Event{
			Type:        protocol.EventIssueUpdated,
			WorkspaceID: testWorkspaceID,
			ActorType:   "member",
			ActorID:     testUserID,
			Payload: map[string]any{
				"issue": handler.IssueResponse{
					ID:          childID,
					WorkspaceID: testWorkspaceID,
					Title:       "parent-only child opt-out",
					Status:      next,
					Priority:    "medium",
					CreatorType: "member",
					CreatorID:   testUserID,
				},
				"status_changed": true,
				"prev_status":    prev,
			},
		})
	}

	// 1. Unsubscribe from the child via the endpoint.
	callEndpoint(h.UnsubscribeFromIssue, childID, "/api/issues/"+childID+"/unsubscribe", watcherID).Want(http.StatusOK)

	// 2. Child status change stays quiet for watcherID, while bubbling to otherID.
	publishChildStatus("in_progress", "in_review")
	if items := inboxItemsForRecipient(t, queries, watcherID); len(items) != 0 {
		t.Fatalf("expected parent-only watcher to stay quiet after unsubscribing from child, got %d items", len(items))
	}
	if items := inboxItemsForRecipient(t, queries, otherID); len(items) != 1 || items[0].Type != "status_changed" {
		t.Fatalf("expected other parent watcher to receive child status update, got %#v", items)
	}

	// 3. Undo removes the synthetic tombstone and leaves no direct child row.
	var undoBody map[string]any
	callEndpoint(h.UndoUnsubscribeFromIssue, childID, "/api/issues/"+childID+"/unsubscribe/undo", watcherID).Want(http.StatusOK).JSON(&undoBody)
	if undoBody["subscribed"] != false || undoBody["reason"] != "" {
		t.Fatalf("unexpected undo response %v, want subscribed=false and empty reason", undoBody)
	}
	var childRows int
	if err := testPool.QueryRow(context.Background(),
		`SELECT count(*) FROM issue_subscriber WHERE issue_id = $1 AND user_type = 'member' AND user_id = $2`,
		childID, watcherID).Scan(&childRows); err != nil {
		t.Fatalf("count child subscriber rows: %v", err)
	}
	if childRows != 0 {
		t.Fatalf("expected 0 direct child subscriber rows after undo, got %d", childRows)
	}

	// 4. Subsequent child status change bubbles to watcherID again.
	publishChildStatus("in_review", "blocked")
	items := inboxItemsForRecipient(t, queries, watcherID)
	if len(items) != 1 || items[0].Type != "status_changed" || util.UUIDToString(items[0].IssueID) != childID {
		t.Fatalf("expected child status update to bubble again after undo, got %#v", items)
	}
}

// TestNotification_ParentBubble_LeaveTreeThenResubscribeParentOnly verifies
// that after leaving a parent and its sub-issues, re-subscribing to the parent
// alone keeps the opted-out sub-issue quiet until the member subscribes to the
// sub-issue again.
func TestNotification_ParentBubble_LeaveTreeThenResubscribeParentOnly(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)
	h := handler.New(queries, testPool, nil, bus, nil, nil, nil, nil, handler.Config{})

	memberEmail := "notif-leave-tree-resub-parent@multica.ai"
	memberID := createNotificationMember(t, memberEmail)
	t.Cleanup(func() { cleanupTestUser(t, memberEmail) })
	enableStatusChanges(t, memberID)

	parentID := createTestIssue(t, testWorkspaceID, testUserID)
	childID := createTestSubIssue(t, testWorkspaceID, testUserID, parentID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, parentID)
		cleanupInboxForIssue(t, childID)
		cleanupTestIssue(t, childID)
		cleanupTestIssue(t, parentID)
	})

	addTestSubscriber(t, parentID, "member", memberID, "manual")
	addTestSubscriber(t, childID, "member", memberID, "manual")

	callEndpoint := func(fn http.HandlerFunc, issueID, path string) {
		t.Helper()
		req := testutil.WithURLParams(testutil.JSONRequest(http.MethodPost, path, nil), "id", issueID)
		req.Header.Set("X-User-ID", memberID)
		req.Header.Set("X-Workspace-ID", testWorkspaceID)
		testutil.Call(t, fn, req).Want(http.StatusOK)
	}
	publishChildStatus := func(prev, next string) {
		bus.Publish(events.Event{
			Type:        protocol.EventIssueUpdated,
			WorkspaceID: testWorkspaceID,
			ActorType:   "member",
			ActorID:     testUserID,
			Payload: map[string]any{
				"issue": handler.IssueResponse{
					ID:          childID,
					WorkspaceID: testWorkspaceID,
					Title:       "leave tree then resubscribe parent",
					Status:      next,
					Priority:    "medium",
					CreatorType: "member",
					CreatorID:   testUserID,
				},
				"status_changed": true,
				"prev_status":    prev,
			},
		})
	}

	// 1. Leave the whole tree (parent + child), then re-subscribe to parent only.
	callEndpoint(h.UnsubscribeFromIssueSubtree, parentID, "/api/issues/"+parentID+"/unsubscribe/subtree")
	callEndpoint(h.SubscribeToIssue, parentID, "/api/issues/"+parentID+"/subscribe")

	// 2. Child remains opted out and does not bubble through the parent.
	publishChildStatus("in_progress", "in_review")
	if items := inboxItemsForRecipient(t, queries, memberID); len(items) != 0 {
		t.Fatalf("expected opted-out child to stay quiet after re-subscribing to parent only, got %d items", len(items))
	}

	// 3. Subscribing to the child again clears its opt-out and resumes delivery.
	callEndpoint(h.SubscribeToIssue, childID, "/api/issues/"+childID+"/subscribe")
	publishChildStatus("in_review", "blocked")
	items := inboxItemsForRecipient(t, queries, memberID)
	if len(items) != 1 || items[0].Type != "status_changed" || util.UUIDToString(items[0].IssueID) != childID {
		t.Fatalf("expected child notifications to resume after subscribing to child again, got %#v", items)
	}
}

// TestNotification_ParentBubble_NewCommentSuppressed verifies that comments
// on a sub-issue do NOT bubble to subscribers of the parent issue. Comments
// are the loudest signal and we explicitly want to keep them off the parent
// watcher's inbox.
func TestNotification_ParentBubble_NewCommentSuppressed(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	commenterEmail := "notif-parent-bubble-commenter@multica.ai"
	commenterID := createNotificationMember(t, commenterEmail)
	t.Cleanup(func() { cleanupTestUser(t, commenterEmail) })

	parentSubEmail := "notif-parent-sub-comment@multica.ai"
	parentSubID := createNotificationMember(t, parentSubEmail)
	t.Cleanup(func() { cleanupTestUser(t, parentSubEmail) })

	parentID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, parentID)
		cleanupTestIssue(t, parentID)
	})
	subID := createTestSubIssue(t, testWorkspaceID, testUserID, parentID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, subID)
		cleanupTestIssue(t, subID)
	})

	addTestSubscriber(t, parentID, "member", parentSubID, "manual")

	bus.Publish(events.Event{
		Type:        protocol.EventCommentCreated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "member",
		ActorID:     commenterID,
		Payload: map[string]any{
			"comment": handler.CommentResponse{
				ID:         "00000000-0000-0000-0000-000000000000",
				IssueID:    subID,
				AuthorType: "member",
				AuthorID:   commenterID,
				Content:    "comment on sub-issue",
				Type:       "comment",
			},
			"issue_title":  "sub-issue comment bubble",
			"issue_status": "todo",
		},
	})

	items := inboxItemsForRecipient(t, queries, parentSubID)
	if len(items) != 0 {
		t.Fatalf("expected 0 inbox items bubbled to parent subscriber for new_comment, got %d", len(items))
	}
}

// TestNotification_ParentBubble_PriorityChangeSuppressed verifies that a
// priority change on a sub-issue does NOT bubble to parent subscribers.
func TestNotification_ParentBubble_PriorityChangeSuppressed(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	parentSubEmail := "notif-parent-sub-priority@multica.ai"
	parentSubID := createNotificationMember(t, parentSubEmail)
	t.Cleanup(func() { cleanupTestUser(t, parentSubEmail) })

	parentID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, parentID)
		cleanupTestIssue(t, parentID)
	})
	subID := createTestSubIssue(t, testWorkspaceID, testUserID, parentID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, subID)
		cleanupTestIssue(t, subID)
	})

	addTestSubscriber(t, parentID, "member", parentSubID, "manual")

	bus.Publish(events.Event{
		Type:        protocol.EventIssueUpdated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "member",
		ActorID:     testUserID,
		Payload: map[string]any{
			"issue": handler.IssueResponse{
				ID:          subID,
				WorkspaceID: testWorkspaceID,
				Title:       "sub-issue priority bubble",
				Status:      "todo",
				Priority:    "high",
				CreatorType: "member",
				CreatorID:   testUserID,
			},
			"assignee_changed": false,
			"status_changed":   false,
			"priority_changed": true,
			"prev_priority":    "medium",
		},
	})

	items := inboxItemsForRecipient(t, queries, parentSubID)
	if len(items) != 0 {
		t.Fatalf("expected 0 inbox items bubbled to parent subscriber for priority_changed, got %d", len(items))
	}
}

// countInboxByTypeForRecipient counts inbox rows of a given type for a
// recipient, including archived rows. Used to distinguish "row never created"
// from "row archived."
func countInboxByTypeForRecipient(t *testing.T, recipientID, notifType string) (active, archived int) {
	t.Helper()
	rows, err := testPool.Query(context.Background(), `
		SELECT archived FROM inbox_item
		WHERE workspace_id = $1 AND recipient_type = 'member' AND recipient_id = $2 AND type = $3
	`, testWorkspaceID, recipientID, notifType)
	if err != nil {
		t.Fatalf("countInboxByTypeForRecipient: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var isArchived bool
		if err := rows.Scan(&isArchived); err != nil {
			t.Fatalf("countInboxByTypeForRecipient scan: %v", err)
		}
		if isArchived {
			archived++
		} else {
			active++
		}
	}
	return active, archived
}

// publishStatusChange is a small helper to publish the issue:updated event
// shape used by the notification listener for status-only transitions.
func publishStatusChange(bus *events.Bus, issueID, newStatus, prevStatus string) {
	publishStatusChangeBy(bus, issueID, newStatus, prevStatus, "member", testUserID)
}

func publishStatusChangeBy(bus *events.Bus, issueID, newStatus, prevStatus, actorType, actorID string) {
	bus.Publish(events.Event{
		Type:        protocol.EventIssueUpdated,
		WorkspaceID: testWorkspaceID,
		ActorType:   actorType,
		ActorID:     actorID,
		Payload: map[string]any{
			"issue": handler.IssueResponse{
				ID:          issueID,
				WorkspaceID: testWorkspaceID,
				Title:       "task_failed dismiss test",
				Status:      newStatus,
				Priority:    "medium",
				CreatorType: "member",
				CreatorID:   testUserID,
			},
			"assignee_changed": false,
			"status_changed":   true,
			"prev_status":      prevStatus,
		},
	})
}

// TestNotification_StatusChange_ArchivesStaleTaskFailed verifies that when an
// issue transitions into a terminal status (in_review/done/cancelled), any
// existing task_failed inbox rows for that issue are archived for every
// affected member recipient, an inbox:batch-archived event fires per
// recipient, and sibling notifications on the same issue are untouched.
func TestNotification_StatusChange_ArchivesStaleTaskFailed(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	// The actor's own status change would archive every row it has on the
	// issue; this test is about which rows the change retires for everyone.
	setNotificationPref(t, testUserID, "auto_archive_on_status", "muted")

	subEmail := "notif-archive-task-failed-sub@multica.ai"
	subID := createNotificationMember(t, subEmail)
	t.Cleanup(func() { cleanupTestUser(t, subEmail) })

	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		cleanupTestIssue(t, issueID)
	})

	addTestSubscriber(t, issueID, "member", testUserID, "creator")
	addTestSubscriber(t, issueID, "member", subID, "assignee")

	agentID := "00000000-0000-0000-0000-aaaaaaaaaaaa"

	// Two failed runs land before the status flip.
	for i := 0; i < 2; i++ {
		bus.Publish(events.Event{
			Type:        protocol.EventTaskFailed,
			WorkspaceID: testWorkspaceID,
			ActorType:   "system",
			Payload: map[string]any{
				"task_id":  "00000000-0000-0000-0000-bbbbbbbbbbbb",
				"agent_id": agentID,
				"issue_id": issueID,
			},
		})
	}

	// A separate non-task notification on the same issue, so we can prove
	// the archive scope is narrow. Use a comment-like notification by
	// directly inserting a row of a different type.
	_, err := testPool.Exec(context.Background(), `
		INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, type, severity, issue_id, title, details)
		VALUES ($1, 'member', $2, 'new_comment', 'info', $3, 'sibling notification', '{}')
	`, testWorkspaceID, testUserID, issueID)
	if err != nil {
		t.Fatalf("seed sibling notification: %v", err)
	}

	if active, _ := countInboxByTypeForRecipient(t, testUserID, "task_failed"); active != 2 {
		t.Fatalf("precondition: expected 2 active task_failed rows for creator, got %d", active)
	}
	if active, _ := countInboxByTypeForRecipient(t, subID, "task_failed"); active != 2 {
		t.Fatalf("precondition: expected 2 active task_failed rows for sub, got %d", active)
	}

	// Track the batch-archived events fired during the status change.
	var batchArchived []events.Event
	bus.Subscribe(protocol.EventInboxBatchArchived, func(e events.Event) {
		batchArchived = append(batchArchived, e)
	})

	publishStatusChange(bus, issueID, "in_review", "in_progress")

	// task_failed rows are archived for both recipients.
	for _, recipient := range []string{testUserID, subID} {
		active, archived := countInboxByTypeForRecipient(t, recipient, "task_failed")
		if active != 0 {
			t.Fatalf("recipient %s: expected 0 active task_failed rows after terminal status, got %d", recipient, active)
		}
		if archived != 2 {
			t.Fatalf("recipient %s: expected 2 archived task_failed rows after terminal status, got %d", recipient, archived)
		}
	}

	// Sibling notification on the same issue is untouched.
	if active, _ := countInboxByTypeForRecipient(t, testUserID, "new_comment"); active != 1 {
		t.Fatalf("expected sibling new_comment row to remain active, got %d active", active)
	}

	// One inbox:batch-archived event per affected recipient.
	if len(batchArchived) != 2 {
		t.Fatalf("expected 2 inbox:batch-archived events (one per recipient), got %d", len(batchArchived))
	}
	seenRecipients := map[string]bool{}
	for _, e := range batchArchived {
		payload, ok := e.Payload.(map[string]any)
		if !ok {
			t.Fatalf("inbox:batch-archived: unexpected payload type %T", e.Payload)
		}
		recipientID, _ := payload["recipient_id"].(string)
		if recipientID == "" {
			t.Fatalf("inbox:batch-archived: missing recipient_id in payload %+v", payload)
		}
		if payload["issue_id"] != issueID {
			t.Fatalf("inbox:batch-archived: expected issue_id %q, got %v", issueID, payload["issue_id"])
		}
		if payload["reason"] != "issue_status_terminal" {
			t.Fatalf("inbox:batch-archived: expected reason 'issue_status_terminal', got %v", payload["reason"])
		}
		if count, _ := payload["count"].(int64); count != 2 {
			t.Fatalf("inbox:batch-archived: expected count=2 for recipient %s, got %v", recipientID, payload["count"])
		}
		seenRecipients[recipientID] = true
	}
	if !seenRecipients[testUserID] || !seenRecipients[subID] {
		t.Fatalf("expected batch-archived events for both creator and sub, got %v", seenRecipients)
	}
}

// countActiveInboxForIssue counts a recipient's unarchived rows on an issue.
func countActiveInboxForIssue(t *testing.T, recipientID, issueID string) int {
	t.Helper()
	var n int
	if err := testPool.QueryRow(context.Background(), `
		SELECT count(*) FROM inbox_item
		WHERE recipient_type = 'member' AND recipient_id = $1 AND issue_id = $2 AND archived = false
	`, recipientID, issueID).Scan(&n); err != nil {
		t.Fatalf("countActiveInboxForIssue: %v", err)
	}
	return n
}

// TestNotification_StatusChange_DoneArchivesIssueInbox verifies that moving an
// issue to Done archives the actor's own notifications on it, read or unread,
// while every other recipient keeps theirs, including the status_changed row
// that tells them the issue is done.
func TestNotification_StatusChange_DoneArchivesIssueInbox(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	subEmail := "notif-done-archive-sub@multica.ai"
	subID := createNotificationMember(t, subEmail)
	t.Cleanup(func() { cleanupTestUser(t, subEmail) })
	enableStatusChanges(t, subID)

	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		cleanupTestIssue(t, issueID)
	})
	addTestSubscriber(t, issueID, "member", testUserID, "creator")
	addTestSubscriber(t, issueID, "member", subID, "assignee")

	for _, row := range []struct {
		recipient string
		read      bool
	}{{testUserID, false}, {testUserID, true}, {subID, false}} {
		if _, err := testPool.Exec(context.Background(), `
			INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, type, severity, issue_id, title, details, read)
			VALUES ($1, 'member', $2, 'new_comment', 'info', $3, 'done archive test', '{}', $4)
		`, testWorkspaceID, row.recipient, issueID, row.read); err != nil {
			t.Fatalf("seed notification: %v", err)
		}
	}

	var batchArchived []events.Event
	bus.Subscribe(protocol.EventInboxBatchArchived, func(e events.Event) {
		batchArchived = append(batchArchived, e)
	})

	publishStatusChange(bus, issueID, "done", "in_review")

	if active := countActiveInboxForIssue(t, testUserID, issueID); active != 0 {
		t.Fatalf("actor: expected no active inbox rows on an issue they completed, got %d", active)
	}
	// The seeded comment plus the "moved to Done" notification.
	if active := countActiveInboxForIssue(t, subID, issueID); active != 2 {
		t.Fatalf("other recipient: expected 2 active inbox rows, got %d", active)
	}
	seen := map[string]bool{}
	for _, e := range batchArchived {
		payload, _ := e.Payload.(map[string]any)
		if payload["issue_id"] != issueID {
			continue
		}
		recipientID, _ := payload["recipient_id"].(string)
		seen[recipientID] = true
		if count, _ := payload["count"].(int64); count != 2 {
			t.Fatalf("inbox:batch-archived: expected count=2, got %v", payload["count"])
		}
	}
	if len(seen) != 1 || !seen[testUserID] {
		t.Fatalf("expected inbox:batch-archived for the actor only, got %v", seen)
	}
}

// TestNotification_StatusChange_DoneKeepsInboxWhenNotArchivedByActor verifies
// that completing an issue leaves the inbox alone when the actor turned
// auto_archive_completed off, or when an agent made the change.
func TestNotification_StatusChange_DoneKeepsInboxWhenNotArchivedByActor(t *testing.T) {
	queries := db.New(testPool)

	actorEmail := "notif-done-keep-actor@multica.ai"
	actorID := createNotificationMember(t, actorEmail)
	t.Cleanup(func() { cleanupTestUser(t, actorEmail) })
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO notification_preference (workspace_id, user_id, preferences)
		VALUES ($1, $2, '{"auto_archive_completed":"muted"}'::jsonb)
	`, testWorkspaceID, actorID); err != nil {
		t.Fatalf("seed preference: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM notification_preference WHERE user_id = $1`, actorID)
	})

	for _, tc := range []struct {
		name      string
		actorType string
		actorID   string
		recipient string
	}{
		{"setting off", "member", actorID, actorID},
		{"agent actor", "agent", "00000000-0000-0000-0000-aaaaaaaaaaaa", testUserID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bus := newNotificationBus(t, queries)
			issueID := createTestIssue(t, testWorkspaceID, testUserID)
			t.Cleanup(func() {
				cleanupInboxForIssue(t, issueID)
				cleanupTestIssue(t, issueID)
			})
			if _, err := testPool.Exec(context.Background(), `
				INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, type, severity, issue_id, title, details)
				VALUES ($1, 'member', $2, 'new_comment', 'info', $3, 'done keep test', '{}')
			`, testWorkspaceID, tc.recipient, issueID); err != nil {
				t.Fatalf("seed notification: %v", err)
			}

			publishStatusChangeBy(bus, issueID, "done", "in_review", tc.actorType, tc.actorID)

			if active := countActiveInboxForIssue(t, tc.recipient, issueID); active != 1 {
				t.Fatalf("expected the notification to stay in the inbox, got %d active", active)
			}
		})
	}
}

// TestNotification_StatusChange_TerminalArchivesIssueInbox verifies that a
// closed status (cancelled) clears the inbox like done does, while a status
// that is not done or closed keeps the issue's notifications for a member who
// turned off archiving on other status changes.
func TestNotification_StatusChange_TerminalArchivesIssueInbox(t *testing.T) {
	setNotificationPref(t, testUserID, "auto_archive_on_status", "muted")
	for _, tc := range []struct {
		status     string
		wantActive int
	}{
		{"cancelled", 0},
		{"in_review", 1},
	} {
		t.Run(tc.status, func(t *testing.T) {
			queries := db.New(testPool)
			bus := newNotificationBus(t, queries)

			issueID := createTestIssue(t, testWorkspaceID, testUserID)
			t.Cleanup(func() {
				cleanupInboxForIssue(t, issueID)
				cleanupTestIssue(t, issueID)
			})
			addTestSubscriber(t, issueID, "member", testUserID, "creator")

			if _, err := testPool.Exec(context.Background(), `
				INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, type, severity, issue_id, title, details)
				VALUES ($1, 'member', $2, 'new_comment', 'info', $3, 'terminal archive test', '{}')
			`, testWorkspaceID, testUserID, issueID); err != nil {
				t.Fatalf("seed notification: %v", err)
			}

			publishStatusChange(bus, issueID, tc.status, "in_progress")

			if active := countActiveInboxForIssue(t, testUserID, issueID); active != tc.wantActive {
				t.Fatalf("status %s: expected %d active inbox rows, got %d", tc.status, tc.wantActive, active)
			}
		})
	}
}

func seedInboxRow(t *testing.T, recipientID, issueID string) {
	t.Helper()
	if _, err := testPool.Exec(context.Background(), `
		INSERT INTO inbox_item (workspace_id, recipient_type, recipient_id, type, severity, issue_id, title, details)
		VALUES ($1, 'member', $2, 'new_comment', 'info', $3, 'acted archive test', '{}')
	`, testWorkspaceID, recipientID, issueID); err != nil {
		t.Fatalf("seed notification: %v", err)
	}
}

func publishCommentBy(bus *events.Bus, issueID, actorType, actorID string) {
	bus.Publish(events.Event{
		Type:        protocol.EventCommentCreated,
		WorkspaceID: testWorkspaceID,
		ActorType:   actorType,
		ActorID:     actorID,
		Payload: map[string]any{
			"comment": handler.CommentResponse{
				ID:         "00000000-0000-0000-0000-000000000000",
				IssueID:    issueID,
				AuthorType: actorType,
				AuthorID:   actorID,
				Content:    "looks good, merging",
				Type:       "comment",
			},
			"issue_title":  "acted archive test",
			"issue_status": "in_review",
		},
	})
}

func publishIssueFieldsBy(bus *events.Bus, issueID, actorID string, changed ...string) {
	payload := map[string]any{
		"issue": handler.IssueResponse{
			ID:          issueID,
			WorkspaceID: testWorkspaceID,
			Title:       "acted archive test",
			Status:      "in_review",
			Priority:    "high",
			CreatorType: "member",
			CreatorID:   testUserID,
		},
		"prev_status":   "in_review",
		"prev_priority": "medium",
	}
	for _, key := range changed {
		payload[key] = true
	}
	bus.Publish(events.Event{
		Type:        protocol.EventIssueUpdated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "member",
		ActorID:     actorID,
		Payload:     payload,
	})
}

func publishLabelsChangedBy(bus *events.Bus, issueID, actorID string) {
	bus.Publish(events.Event{
		Type:        protocol.EventIssueLabelsChanged,
		WorkspaceID: testWorkspaceID,
		ActorType:   "member",
		ActorID:     actorID,
		Payload:     map[string]any{"issue_id": issueID},
	})
}

// TestNotification_HandlingArchivesIssueInbox verifies that commenting on an
// issue, advancing its status, reassigning it, or tidying it archives the
// actor's own notifications once enabled in preferences, and that other
// recipients keep theirs.
func TestNotification_HandlingArchivesIssueInbox(t *testing.T) {
	queries := db.New(testPool)

	customEmail := "notif-handled-archive-custom@multica.ai"
	customID := createNotificationMember(t, customEmail)
	t.Cleanup(func() { cleanupTestUser(t, customEmail) })
	for _, key := range []string{
		"auto_archive_on_comment",
		"auto_archive_on_status",
		"auto_archive_on_assignee",
		"auto_archive_on_priority",
		"auto_archive_on_project",
		"auto_archive_on_dates",
		"auto_archive_on_labels",
	} {
		setNotificationPref(t, customID, key, "all")
	}

	for _, tc := range []struct {
		name  string
		actor string
		act   func(bus *events.Bus, issueID, actorID string)
	}{
		{"comment", customID, func(bus *events.Bus, issueID, actorID string) { publishCommentBy(bus, issueID, "member", actorID) }},
		{"status", customID, func(bus *events.Bus, issueID, actorID string) {
			publishIssueFieldsBy(bus, issueID, actorID, "status_changed")
		}},
		{"assignee", customID, func(bus *events.Bus, issueID, actorID string) {
			publishIssueFieldsBy(bus, issueID, actorID, "assignee_changed")
		}},
		{"priority", customID, func(bus *events.Bus, issueID, actorID string) {
			publishIssueFieldsBy(bus, issueID, actorID, "priority_changed")
		}},
		{"project", customID, func(bus *events.Bus, issueID, actorID string) {
			publishIssueFieldsBy(bus, issueID, actorID, "project_changed")
		}},
		{"due date", customID, func(bus *events.Bus, issueID, actorID string) {
			publishIssueFieldsBy(bus, issueID, actorID, "due_date_changed")
		}},
		{"labels", customID, publishLabelsChangedBy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bus := newNotificationBus(t, queries)
			issueID := createTestIssue(t, testWorkspaceID, testUserID)
			t.Cleanup(func() {
				cleanupInboxForIssue(t, issueID)
				cleanupTestIssue(t, issueID)
			})
			seedInboxRow(t, tc.actor, issueID)
			seedInboxRow(t, testUserID, issueID)

			var reasons []any
			bus.Subscribe(protocol.EventInboxBatchArchived, func(e events.Event) {
				payload, _ := e.Payload.(map[string]any)
				if payload["issue_id"] == issueID && payload["recipient_id"] == tc.actor {
					reasons = append(reasons, payload["reason"])
				}
			})

			tc.act(bus, issueID, tc.actor)

			if active := countActiveInboxForIssue(t, tc.actor, issueID); active != 0 {
				t.Fatalf("actor: expected no active inbox rows after acting, got %d", active)
			}
			if active := countActiveInboxForIssue(t, testUserID, issueID); active != 1 {
				t.Fatalf("other recipient: expected 1 active inbox row, got %d", active)
			}
			if len(reasons) != 1 || reasons[0] != "actor_acted" {
				t.Fatalf("expected one inbox:batch-archived with reason actor_acted, got %v", reasons)
			}
		})
	}
}

// TestNotification_HandlingKeepsInbox verifies that the inbox stays by default
// for field edits and plain comments that do not trigger an agent, for an
// action the member turned off, and for an agent actor. Moving to an unstarted
// status never archives even when status-advance auto-archive is turned on.
func TestNotification_HandlingKeepsInbox(t *testing.T) {
	queries := db.New(testPool)

	defaultEmail := "notif-handled-keep-default@multica.ai"
	defaultID := createNotificationMember(t, defaultEmail)
	t.Cleanup(func() { cleanupTestUser(t, defaultEmail) })

	statusOnEmail := "notif-handled-keep-status-on@multica.ai"
	statusOnID := createNotificationMember(t, statusOnEmail)
	t.Cleanup(func() { cleanupTestUser(t, statusOnEmail) })
	setNotificationPref(t, statusOnID, "auto_archive_on_status", "all")

	mutedEmail := "notif-handled-keep-muted@multica.ai"
	mutedID := createNotificationMember(t, mutedEmail)
	t.Cleanup(func() { cleanupTestUser(t, mutedEmail) })
	for _, key := range []string{"auto_archive_completed", "auto_archive_on_agent_trigger", "auto_archive_on_comment", "auto_archive_on_assignee"} {
		setNotificationPref(t, mutedID, key, "muted")
	}

	for _, tc := range []struct {
		name      string
		recipient string
		act       func(bus *events.Bus, issueID string)
	}{
		{"comment without agent trigger by default", defaultID, func(bus *events.Bus, issueID string) {
			publishCommentBy(bus, issueID, "member", defaultID)
		}},
		{"status advance without agent trigger by default", defaultID, func(bus *events.Bus, issueID string) {
			publishIssueFieldsBy(bus, issueID, defaultID, "status_changed")
		}},
		{"assignee change without agent trigger by default", defaultID, func(bus *events.Bus, issueID string) {
			publishIssueFieldsBy(bus, issueID, defaultID, "assignee_changed")
		}},
		{"tidying edits by default", defaultID, func(bus *events.Bus, issueID string) {
			publishIssueFieldsBy(bus, issueID, defaultID,
				"title_changed", "priority_changed", "project_changed", "start_date_changed", "due_date_changed")
		}},
		{"labels by default", defaultID, func(bus *events.Bus, issueID string) { publishLabelsChangedBy(bus, issueID, defaultID) }},
		{"agent actor", defaultID, func(bus *events.Bus, issueID string) {
			publishCommentBy(bus, issueID, "agent", "00000000-0000-0000-0000-aaaaaaaaaaaa")
		}},
		{"comment turned off", mutedID, func(bus *events.Bus, issueID string) { publishCommentBy(bus, issueID, "member", mutedID) }},
		{"assignee turned off", mutedID, func(bus *events.Bus, issueID string) {
			publishIssueFieldsBy(bus, issueID, mutedID, "assignee_changed")
		}},
		{"completing turned off", mutedID, func(bus *events.Bus, issueID string) {
			publishStatusChangeBy(bus, issueID, "done", "in_review", "member", mutedID)
		}},
		{"triage from backlog to todo even with status enabled", statusOnID, func(bus *events.Bus, issueID string) {
			publishStatusChangeBy(bus, issueID, "todo", "backlog", "member", statusOnID)
		}},
		{"reopening to todo even with status enabled", statusOnID, func(bus *events.Bus, issueID string) {
			publishStatusChangeBy(bus, issueID, "todo", "done", "member", statusOnID)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bus := newNotificationBus(t, queries)
			issueID := createTestIssue(t, testWorkspaceID, testUserID)
			t.Cleanup(func() {
				cleanupInboxForIssue(t, issueID)
				cleanupTestIssue(t, issueID)
			})
			seedInboxRow(t, tc.recipient, issueID)

			tc.act(bus, issueID)

			if active := countActiveInboxForIssue(t, tc.recipient, issueID); active != 1 {
				t.Fatalf("expected the notification to stay in the inbox, got %d active", active)
			}
		})
	}
}

// TestNotification_StatusChange_NonTerminalKeepsTaskFailed verifies that a
// transition to a non-terminal status (e.g. in_progress) does NOT archive
// existing task_failed inbox rows.
func TestNotification_StatusChange_NonTerminalKeepsTaskFailed(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	// The actor's own status change would archive every row it has on the
	// issue; this test is about which rows the change retires for everyone.
	setNotificationPref(t, testUserID, "auto_archive_on_status", "muted")

	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		cleanupTestIssue(t, issueID)
	})

	addTestSubscriber(t, issueID, "member", testUserID, "creator")

	bus.Publish(events.Event{
		Type:        protocol.EventTaskFailed,
		WorkspaceID: testWorkspaceID,
		ActorType:   "system",
		Payload: map[string]any{
			"task_id":  "00000000-0000-0000-0000-bbbbbbbbbbbb",
			"agent_id": "00000000-0000-0000-0000-aaaaaaaaaaaa",
			"issue_id": issueID,
		},
	})

	if active, _ := countInboxByTypeForRecipient(t, testUserID, "task_failed"); active != 1 {
		t.Fatalf("precondition: expected 1 active task_failed row, got %d", active)
	}

	publishStatusChange(bus, issueID, "in_progress", "todo")

	// task_failed row stays active because in_progress is not terminal.
	active, archived := countInboxByTypeForRecipient(t, testUserID, "task_failed")
	if active != 1 || archived != 0 {
		t.Fatalf("expected task_failed row to remain active after non-terminal transition, got active=%d archived=%d", active, archived)
	}
}

// TestNotification_StatusChange_ReopenSurfacesNewTaskFailed verifies that
// after a terminal-status auto-archive, a status flip back to in_progress
// followed by a new task failure produces a fresh, visible task_failed row.
// This guards the "reopen and rerun" path described in the design.
func TestNotification_StatusChange_ReopenSurfacesNewTaskFailed(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		cleanupTestIssue(t, issueID)
	})

	addTestSubscriber(t, issueID, "member", testUserID, "creator")

	agentID := "00000000-0000-0000-0000-aaaaaaaaaaaa"

	bus.Publish(events.Event{
		Type:        protocol.EventTaskFailed,
		WorkspaceID: testWorkspaceID,
		ActorType:   "system",
		Payload: map[string]any{
			"task_id":  "00000000-0000-0000-0000-bbbbbbbbbbbb",
			"agent_id": agentID,
			"issue_id": issueID,
		},
	})

	// First terminal transition archives the original failure.
	publishStatusChange(bus, issueID, "in_review", "in_progress")
	if active, archived := countInboxByTypeForRecipient(t, testUserID, "task_failed"); active != 0 || archived != 1 {
		t.Fatalf("after terminal transition: expected active=0 archived=1, got active=%d archived=%d", active, archived)
	}

	// Reviewer kicks the issue back; a rerun fails again.
	publishStatusChange(bus, issueID, "in_progress", "in_review")
	bus.Publish(events.Event{
		Type:        protocol.EventTaskFailed,
		WorkspaceID: testWorkspaceID,
		ActorType:   "system",
		Payload: map[string]any{
			"task_id":  "00000000-0000-0000-0000-cccccccccccc",
			"agent_id": agentID,
			"issue_id": issueID,
		},
	})

	// The new failure is visible; the old archived row stays archived.
	active, archived := countInboxByTypeForRecipient(t, testUserID, "task_failed")
	if active != 1 {
		t.Fatalf("expected 1 active task_failed row after reopen+fail, got %d", active)
	}
	if archived != 1 {
		t.Fatalf("expected 1 archived task_failed row preserved from prior cycle, got %d", archived)
	}
}
