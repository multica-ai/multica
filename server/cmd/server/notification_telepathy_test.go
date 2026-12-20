package main

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// A Telepathy ask is an action item for the person the run works for; a share
// only informs them. A reply retires either one.
func TestNotification_TelepathyAskNeedsActionShareInforms(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	personEmail := "notif-telepathy-person@multica.ai"
	personID := createNotificationMember(t, personEmail)
	t.Cleanup(func() { cleanupTestUser(t, personEmail) })

	for _, tc := range []struct {
		kind, severity, carrierID, telepathyID, replyID string
	}{
		{"ask", "action_required", "00000000-0000-4000-8000-0000000000d1", "00000000-0000-4000-8000-0000000000e1", "00000000-0000-4000-8000-0000000000f1"},
		{"share", "info", "00000000-0000-4000-8000-0000000000d2", "00000000-0000-4000-8000-0000000000e2", "00000000-0000-4000-8000-0000000000f2"},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			issueID := createTestIssue(t, testWorkspaceID, testUserID)
			t.Cleanup(func() {
				cleanupInboxForIssue(t, issueID)
				cleanupTestIssue(t, issueID)
			})
			const agentID = "00000000-0000-4000-8000-0000000000a2"
			if _, err := testPool.Exec(context.Background(), `
				INSERT INTO telepathy_message (id, workspace_id, task_id, agent_id, issue_id, comment_id, recipient_id, source, kind)
				VALUES ($1, $2, gen_random_uuid(), $3, $4, $5, $6, 'tool', $7)
			`, tc.telepathyID, testWorkspaceID, agentID, issueID, tc.carrierID, personID, tc.kind); err != nil {
				t.Fatalf("insert telepathy message: %v", err)
			}
			t.Cleanup(func() {
				testPool.Exec(context.Background(), `DELETE FROM telepathy_message WHERE id = $1`, tc.telepathyID)
			})

			bus.Publish(events.Event{
				Type: protocol.EventCommentCreated, WorkspaceID: testWorkspaceID, ActorType: "agent", ActorID: agentID,
				Payload: map[string]any{
					"comment": handler.CommentResponse{
						ID: tc.carrierID, IssueID: issueID, AuthorType: "agent", AuthorID: agentID,
						Content: "Telepathy " + tc.kind, Type: "comment",
						Telepathy: &handler.TelepathyResponse{ID: tc.telepathyID, Kind: tc.kind, Status: "open"},
					},
					"issue_title": "telepathy test issue", "issue_status": "in_progress",
				},
			})
			if active, _ := countInboxByTypeForRecipient(t, personID, "telepathy"); active != 1 {
				t.Fatalf("the person should get one telepathy item, got %d", active)
			}
			for _, item := range inboxItemsForRecipient(t, queries, personID) {
				if item.Type == "telepathy" && item.Severity != tc.severity {
					t.Fatalf("telepathy %s severity = %q, want %s", tc.kind, item.Severity, tc.severity)
				}
			}

			carrier := tc.carrierID
			bus.Publish(events.Event{
				Type: protocol.EventCommentCreated, WorkspaceID: testWorkspaceID, ActorType: "member", ActorID: personID,
				Payload: map[string]any{
					"comment": handler.CommentResponse{
						ID: tc.replyID, IssueID: issueID, AuthorType: "member", AuthorID: personID,
						Content: "ok", Type: "comment", ParentID: &carrier,
						TelepathyReply: &handler.TelepathyReplyRef{TelepathyID: tc.telepathyID, Delivery: "run"},
					},
					"issue_title": "telepathy test issue", "issue_status": "in_progress",
				},
			})
			if active, archived := countInboxByTypeForRecipient(t, personID, "telepathy"); active != 0 || archived != 1 {
				t.Fatalf("a reply should archive the item, active=%d archived=%d", active, archived)
			}
		})
	}
}
