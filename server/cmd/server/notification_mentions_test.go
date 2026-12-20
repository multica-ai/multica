package main

import (
	"context"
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

func TestNotification_MentionAllSetting(t *testing.T) {
	for _, tc := range []struct {
		name, settings string
		wantOthers     int
	}{
		{"disabled", `{"mention_all_enabled":false}`, 0},
		{"missing", `{}`, 1},
		{"enabled", `{"mention_all_enabled":true}`, 1},
		{"unreadable", `{"mention_all_enabled":"false"}`, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fx := workspaceFixture(t)
			ctx := context.Background()
			var original []byte
			if err := testPool.QueryRow(ctx, `SELECT settings FROM workspace WHERE id = $1`, testWorkspaceID).Scan(&original); err != nil {
				t.Fatal(err)
			}
			if _, err := testPool.Exec(ctx, `UPDATE workspace SET settings = $1 WHERE id = $2`, tc.settings, testWorkspaceID); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if _, err := testPool.Exec(ctx, `UPDATE workspace SET settings = $1 WHERE id = $2`, original, testWorkspaceID); err != nil {
					t.Errorf("restore workspace settings: %v", err)
				}
			})
			explicitID := fx.User(t, "Explicit recipient", "explicit-recipient@example.com")
			otherID := fx.User(t, "Other recipient", "other-recipient@example.com")
			fx.Member(t, testWorkspaceID, explicitID, "member")
			fx.Member(t, testWorkspaceID, otherID, "member")
			issueID := fx.Issue(t, "Mention setting")
			fx.Cleanup(t, `DELETE FROM inbox_item WHERE issue_id = $1`, issueID)
			content := "[@All](mention://all/all) [@Explicit](mention://member/" + explicitID + ")"
			commentID := fx.Comment(t, issueID, content)
			queries := db.New(testPool)
			bus := newNotificationBus(t, queries)
			bus.Publish(events.Event{
				Type: protocol.EventCommentCreated, WorkspaceID: testWorkspaceID,
				ActorType: "member", ActorID: testUserID,
				Payload: map[string]any{
					"comment": handler.CommentResponse{
						ID: commentID, IssueID: issueID, AuthorType: "member",
						AuthorID: testUserID, Content: content, Type: "comment",
					},
					"issue_title": "Mention setting", "issue_status": "todo",
				},
			})
			if got := fx.Count(t, `SELECT count(*) FROM inbox_item WHERE issue_id = $1 AND recipient_id = $2 AND type = 'mentioned'`, issueID, explicitID); got != 1 {
				t.Errorf("explicit recipient got %d mentions, want 1", got)
			}
			if got := fx.Count(t, `SELECT count(*) FROM inbox_item WHERE issue_id = $1 AND recipient_id = $2 AND type = 'mentioned'`, issueID, otherID); got != tc.wantOthers {
				t.Errorf("other recipient got %d mentions, want %d", got, tc.wantOthers)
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
	projectID := createTestProject(t)

	projectSubID := fx.User(t, "Project sub muted", "mention-project-sub@multica.ai")
	delegatedSubID := fx.User(t, "Delegated sub muted", "mention-delegated-sub@multica.ai")
	manualSubID := fx.User(t, "Manual sub muted", "mention-manual-sub@multica.ai")
	mutedNewID := fx.User(t, "Muted unsubscribed", "mention-muted-new@multica.ai")
	unmutedNewID := fx.User(t, "Unmuted unsubscribed", "mention-unmuted-new@multica.ai")
	optedOutID := fx.User(t, "Opted out muted", "mention-opted-out@multica.ai")

	for _, uid := range []string{projectSubID, delegatedSubID, manualSubID, mutedNewID, unmutedNewID, optedOutID} {
		fx.Member(t, testWorkspaceID, uid, "member")
	}
	// Mute mentions (keeping comments enabled) for every muted test user.
	for _, uid := range []string{projectSubID, delegatedSubID, manualSubID, mutedNewID, optedOutID} {
		fx.Insert(t, "notification_preference", testutil.Cols{
			"workspace_id": testWorkspaceID,
			"user_id":      uid,
			"preferences":  `{"mentions":"muted"}`,
		})
	}

	issueID := fx.Issue(t, "Comment mention subscription matrix", testutil.Cols{
		"project_id": projectID,
	})
	fx.Cleanup(t, `DELETE FROM inbox_item WHERE issue_id = $1`, issueID)
	fx.Cleanup(t, `DELETE FROM issue_subscriber WHERE issue_id = $1`, issueID)
	fx.Cleanup(t, `DELETE FROM project_subscriber WHERE project_id = $1`, projectID)

	queries := db.New(testPool)

	// 1. Project-level subscriber (no issue_subscriber row before Comment 2).
	fx.InsertNoID(t, "project_subscriber", testutil.Cols{
		"project_id":   projectID,
		"workspace_id": testWorkspaceID,
		"user_id":      projectSubID,
	}, "project_id = $1 AND user_id = $2", projectID, projectSubID)

	// 2. Delegated issue subscriber (reason = 'delegated', upgraded on direct mention).
	if _, err := queries.AddIssueSubscriber(t.Context(), db.AddIssueSubscriberParams{
		IssueID:  util.MustParseUUID(issueID),
		UserType: "member",
		UserID:   util.MustParseUUID(delegatedSubID),
		Reason:   "delegated",
	}); err != nil {
		t.Fatalf("AddIssueSubscriber delegated: %v", err)
	}

	// 3. Manual issue subscriber.
	if _, err := queries.AddIssueSubscriber(t.Context(), db.AddIssueSubscriberParams{
		IssueID:  util.MustParseUUID(issueID),
		UserType: "member",
		UserID:   util.MustParseUUID(manualSubID),
		Reason:   "manual",
	}); err != nil {
		t.Fatalf("AddIssueSubscriber manual: %v", err)
	}

	// 4. Opted-out user (unsubscribed tombstone — must stay unsubscribed).
	fx.InsertNoID(t, "issue_subscriber", testutil.Cols{
		"issue_id":        issueID,
		"user_type":       "member",
		"user_id":         optedOutID,
		"reason":          "manual",
		"unsubscribed_at": testutil.Raw("now()"),
		"opt_out_scope":   "issue",
	}, "issue_id = $1 AND user_id = $2", issueID, optedOutID)

	bus := newNotificationBus(t, queries)
	publishComment := func(content string) {
		t.Helper()
		cid := fx.Comment(t, issueID, content)
		bus.Publish(events.Event{
			Type: protocol.EventCommentCreated, WorkspaceID: testWorkspaceID,
			ActorType: "member", ActorID: testUserID,
			Payload: map[string]any{
				"comment": handler.CommentResponse{
					ID: cid, IssueID: issueID, AuthorType: "member",
					AuthorID: testUserID, Content: content, Type: "comment",
				},
				"issue_title":  "Comment mention subscription matrix",
				"issue_status": "todo",
			},
		})
	}

	// Comment 1: plain comment before any mention.
	publishComment("Plain comment 1")

	// Comment 2: first mention of all six users.
	publishComment(
		"[@Proj](mention://member/" + projectSubID + ") " +
			"[@Deleg](mention://member/" + delegatedSubID + ") " +
			"[@Manual](mention://member/" + manualSubID + ") " +
			"[@MutedNew](mention://member/" + mutedNewID + ") " +
			"[@UnmutedNew](mention://member/" + unmutedNewID + ") " +
			"[@OptedOut](mention://member/" + optedOutID + ")",
	)

	// Comment 3: follow-up plain comment after the mention.
	publishComment("Plain comment 3")

	wantTypes := func(label, uid string, want ...string) {
		t.Helper()
		items := inboxItemsForRecipient(t, queries, uid)
		got := make([]string, len(items))
		for i, it := range items {
			got[i] = it.Type
		}
		if len(got) != len(want) {
			t.Fatalf("%s: got %d inbox items %v, want %v", label, len(got), got, want)
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("%s: item[%d] = %q (all=%v), want %v", label, i, got[i], got, want)
			}
		}
	}

	// Existing subscribers (project, delegated, manual) with muted mentions receive
	// all 3 new_comment notifications — none dropped on the first mention.
	wantTypes("project subscriber (muted mentions)", projectSubID, "new_comment", "new_comment", "new_comment")
	wantTypes("delegated subscriber (muted mentions)", delegatedSubID, "new_comment", "new_comment", "new_comment")
	wantTypes("manual subscriber (muted mentions)", manualSubID, "new_comment", "new_comment", "new_comment")

	// Previously unsubscribed + muted mentions: 0 on C1, 0 on C2, 1 new_comment on C3.
	wantTypes("unsubscribed (muted mentions)", mutedNewID, "new_comment")
	if !isSubscribed(t, queries, issueID, "member", mutedNewID) {
		t.Fatal("expected unsubscribed muted user to be subscribed after comment 2")
	}

	// Previously unsubscribed + unmuted mentions: 0 on C1, mentioned on C2, new_comment on C3.
	// (inboxItemsForRecipient orders newest first -> new_comment then mentioned, or verify set/order.)
	unmutedItems := inboxItemsForRecipient(t, queries, unmutedNewID)
	if len(unmutedItems) != 2 {
		t.Fatalf("unsubscribed (unmuted mentions): got %d items %+v, want 2", len(unmutedItems), unmutedItems)
	}
	seenUnmuted := map[string]int{}
	for _, it := range unmutedItems {
		seenUnmuted[it.Type]++
	}
	if seenUnmuted["mentioned"] != 1 || seenUnmuted["new_comment"] != 1 {
		t.Fatalf("unsubscribed (unmuted mentions): got types %v, want 1 mentioned + 1 new_comment", seenUnmuted)
	}

	// Opted-out user: 0 notifications across all 3 comments and stays unsubscribed.
	wantTypes("opted-out (muted mentions)", optedOutID)
	if isSubscribed(t, queries, issueID, "member", optedOutID) {
		t.Fatal("expected opted-out user to stay unsubscribed")
	}
}
