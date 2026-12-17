package main

import (
	"encoding/json"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestNotification_MalformedMemberMentionPreservesValidRecipients(t *testing.T) {
	for _, tc := range []struct {
		name       string
		mentionAll bool
		mapPayload bool
	}{
		{name: "explicit member"},
		{name: "explicit member map payload", mapPayload: true},
		{name: "all members", mentionAll: true},
		{name: "all members map payload", mentionAll: true, mapPayload: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := workspaceFixture(t)
			recipientID := fx.User(t, "Mention recipient", "mention-recipient@multica.ai")
			mutedID := fx.User(t, "Muted recipient", "mention-muted@multica.ai")
			fx.Member(t, testWorkspaceID, recipientID, "member")
			fx.Member(t, testWorkspaceID, mutedID, "member")
			fx.Insert(t, "notification_preference", testutil.Cols{
				"workspace_id": testWorkspaceID,
				"user_id":      mutedID,
				"preferences":  `{"mentions":"muted"}`,
			})
			issueID := fx.Issue(t, "Malformed mention")
			fx.Cleanup(t, `DELETE FROM inbox_item WHERE issue_id = $1`, issueID)
			fx.Cleanup(t, `DELETE FROM issue_subscriber WHERE issue_id = $1`, issueID)

			// These IDs match the markdown parser but are not UUIDs. Keep a
			// valid recipient on either side to exercise the whole batch.
			content := "[@Recipient](mention://member/" + recipientID + ") " +
				"[@Bad](mention://member/deadbeef) [@Bad all](mention://member/all) " +
				"[@Recipient again](mention://member/" + recipientID + ") " +
				"[@Muted](mention://member/" + mutedID + ") " +
				"[@Self](mention://member/" + testUserID + ")"
			if tc.mentionAll {
				content = "[@Bad](mention://member/deadbeef) [@All](mention://all/all)"
			}
			commentID := fx.Comment(t, issueID, content)
			comment := handler.CommentResponse{
				ID: commentID, IssueID: issueID, AuthorType: "member",
				AuthorID: testUserID, Content: content, Type: "comment",
			}
			var commentPayload any = comment
			if tc.mapPayload {
				commentPayload = map[string]any{
					"id": commentID, "issue_id": issueID, "author_type": "member",
					"author_id": testUserID, "content": content, "type": "comment",
				}
			}

			queries := db.New(testPool)
			bus := newNotificationBus(t, queries)
			var inboxEvents []events.Event
			bus.Subscribe(protocol.EventInboxNew, func(e events.Event) {
				inboxEvents = append(inboxEvents, e)
			})
			bus.Publish(events.Event{
				Type: protocol.EventCommentCreated, WorkspaceID: testWorkspaceID,
				ActorType: "member", ActorID: testUserID,
				Payload: map[string]any{
					"comment": commentPayload, "issue_title": "Malformed mention", "issue_status": "todo",
				},
			})

			items := inboxItemsForRecipient(t, queries, recipientID)
			if len(items) != 1 {
				t.Fatalf("valid recipient got %d inbox items, want 1", len(items))
			}
			if items[0].Type != "mentioned" || util.UUIDToString(items[0].IssueID) != issueID {
				t.Fatalf("unexpected mention inbox item: %+v", items[0])
			}
			var details map[string]string
			if err := json.Unmarshal(items[0].Details, &details); err != nil || details["comment_id"] != commentID {
				t.Fatalf("mention details = %s, error = %v; want comment_id %s", items[0].Details, err, commentID)
			}
			if count := fx.Count(t, `SELECT count(*) FROM inbox_item WHERE issue_id = $1`, issueID); count != 1 {
				t.Fatalf("issue has %d inbox items, want only the valid, unmuted recipient", count)
			}
			if len(inboxEvents) != 1 {
				t.Fatalf("got %d inbox:new events, want 1", len(inboxEvents))
			}
			item := inboxEvents[0].Payload.(map[string]any)["item"].(map[string]any)
			if item["recipient_id"] != recipientID || item["type"] != "mentioned" || item["issue_status"] != "todo" {
				t.Fatalf("unexpected inbox:new item: %+v", item)
			}
		})
	}
}

func TestNotifyMentionedMembersOnlyMalformedIDs(t *testing.T) {
	// Call the boundary directly so the event bus cannot hide a panic. With
	// no valid recipients, neither the database nor the bus is needed.
	notifyMentionedMembers(nil, nil, events.Event{},
		parseMentions("[@Bad](mention://member/deadbeef) [@Bad all](mention://member/all)"),
		"", "", "", "", "", nil, nil)
}

func TestNotification_CommentMentionAutoSubscribesFromSubsequentCommentsOnly(t *testing.T) {
	fx := workspaceFixture(t)
	mutedNewID := fx.User(t, "Muted unsubscribed", "mention-muted-new@multica.ai")
	mutedExistingID := fx.User(t, "Muted existing sub", "mention-muted-existing@multica.ai")
	fx.Member(t, testWorkspaceID, mutedNewID, "member")
	fx.Member(t, testWorkspaceID, mutedExistingID, "member")
	for _, uid := range []string{mutedNewID, mutedExistingID} {
		fx.Insert(t, "notification_preference", testutil.Cols{
			"workspace_id": testWorkspaceID,
			"user_id":      uid,
			"preferences":  `{"mentions":"muted"}`,
		})
	}

	issueID := fx.Issue(t, "Comment mention mute boundary")
	fx.Cleanup(t, `DELETE FROM inbox_item WHERE issue_id = $1`, issueID)
	fx.Cleanup(t, `DELETE FROM issue_subscriber WHERE issue_id = $1`, issueID)

	queries := db.New(testPool)
	// Pre-subscribe mutedExistingID before the comment; leave mutedNewID unsubscribed.
	if _, err := queries.AddIssueSubscriber(t.Context(), db.AddIssueSubscriberParams{
		IssueID:  util.MustParseUUID(issueID),
		UserType: "member",
		UserID:   util.MustParseUUID(mutedExistingID),
		Reason:   "manual",
	}); err != nil {
		t.Fatalf("AddIssueSubscriber: %v", err)
	}

	bus := newNotificationBus(t, queries)

	// Comment 1 mentions both muted users.
	c1Content := "[@MutedNew](mention://member/" + mutedNewID + ") [@MutedExisting](mention://member/" + mutedExistingID + ")"
	c1ID := fx.Comment(t, issueID, c1Content)
	payload1 := map[string]any{
		"comment": handler.CommentResponse{
			ID: c1ID, IssueID: issueID, AuthorType: "member",
			AuthorID: testUserID, Content: c1Content, Type: "comment",
		},
		"issue_title":  "Comment mention mute boundary",
		"issue_status": "todo",
	}
	bus.Publish(events.Event{
		Type: protocol.EventCommentCreated, WorkspaceID: testWorkspaceID,
		ActorType: "member", ActorID: testUserID,
		Payload: payload1,
	})

	// Internal tracking key must never survive outbound WS projection.
	projected := projectOutbound(protocol.EventCommentCreated, payload1).(map[string]any)
	if _, leaked := projected[newlySubscribedByCommentMentionKey]; leaked {
		t.Fatalf("outbound projection leaked %s", newlySubscribedByCommentMentionKey)
	}

	// mutedNewID was not subscribed before Comment 1 and muted mentions -> 0 items for Comment 1,
	// yet is now subscribed for subsequent comments.
	if items := inboxItemsForRecipient(t, queries, mutedNewID); len(items) != 0 {
		t.Fatalf("first-time mentioned muted user got %d inbox items on comment 1, want 0: %+v", len(items), items)
	}
	if !isSubscribed(t, queries, issueID, "member", mutedNewID) {
		t.Fatal("expected first-time mentioned member to be subscribed after comment 1")
	}

	// mutedExistingID was already subscribed before Comment 1 -> still receives new_comment.
	if items := inboxItemsForRecipient(t, queries, mutedExistingID); len(items) != 1 || items[0].Type != "new_comment" {
		t.Fatalf("already-subscribed muted user got %+v, want 1 new_comment", items)
	}

	// Comment 2 (plain comment, no mentions) now notifies mutedNewID as a subscriber.
	c2Content := "Follow-up update without mentions"
	c2ID := fx.Comment(t, issueID, c2Content)
	bus.Publish(events.Event{
		Type: protocol.EventCommentCreated, WorkspaceID: testWorkspaceID,
		ActorType: "member", ActorID: testUserID,
		Payload: map[string]any{
			"comment": handler.CommentResponse{
				ID: c2ID, IssueID: issueID, AuthorType: "member",
				AuthorID: testUserID, Content: c2Content, Type: "comment",
			},
			"issue_title":  "Comment mention mute boundary",
			"issue_status": "todo",
		},
	})

	if items := inboxItemsForRecipient(t, queries, mutedNewID); len(items) != 1 || items[0].Type != "new_comment" {
		t.Fatalf("newly subscribed user got %+v on comment 2, want 1 new_comment", items)
	}
}
