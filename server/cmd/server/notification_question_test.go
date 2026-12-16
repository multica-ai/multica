package main

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/handler"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// An agent question (MUL-7067) is an action item for the member whose comment
// started the run, instead of that member's new_comment; other subscribers see
// the comment as usual. Answering it archives the item.
func TestNotification_AgentQuestionGoesToAskerAndRetiresOnAnswer(t *testing.T) {
	queries := db.New(testPool)
	bus := newNotificationBus(t, queries)

	askerEmail := "notif-question-asker@multica.ai"
	askerID := createNotificationMember(t, askerEmail)
	t.Cleanup(func() { cleanupTestUser(t, askerEmail) })

	issueID := createTestIssue(t, testWorkspaceID, testUserID)
	t.Cleanup(func() {
		cleanupInboxForIssue(t, issueID)
		cleanupTestIssue(t, issueID)
	})
	addTestSubscriber(t, issueID, "member", testUserID, "creator")
	addTestSubscriber(t, issueID, "member", askerID, "commenter")

	var triggerID string
	if err := testPool.QueryRow(context.Background(), `
		INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, type)
		VALUES ($1, $2, 'member', $3, 'please export the orders', 'comment')
		RETURNING id
	`, issueID, testWorkspaceID, askerID).Scan(&triggerID); err != nil {
		t.Fatalf("create trigger comment: %v", err)
	}

	const agentID = "00000000-0000-4000-8000-0000000000a1"
	const questionID = "00000000-0000-4000-8000-0000000000b1"
	bus.Publish(events.Event{
		Type:        protocol.EventCommentCreated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "agent",
		ActorID:     agentID,
		Payload: map[string]any{
			"comment": handler.CommentResponse{
				ID:         questionID,
				IssueID:    issueID,
				AuthorType: "agent",
				AuthorID:   agentID,
				Content:    "**Which orders?**\n- Current filter\n- All orders",
				Type:       "comment",
				ParentID:   &triggerID,
				Question:   json.RawMessage(`{"questions":[{"id":"scope","type":"single","title":"Which orders?","options":[{"id":"a","label":"Current filter"},{"id":"b","label":"All orders"}],"allow_other":true}]}`),
			},
			"issue_title":  "question test issue",
			"issue_status": "in_progress",
		},
	})

	if active, _ := countInboxByTypeForRecipient(t, askerID, "agent_question"); active != 1 {
		t.Fatalf("asker should get one agent_question, got %d", active)
	}
	if active, _ := countInboxByTypeForRecipient(t, askerID, "new_comment"); active != 0 {
		t.Fatalf("asker must not also get new_comment, got %d", active)
	}
	for _, item := range inboxItemsForRecipient(t, queries, askerID) {
		if item.Type == "agent_question" && item.Severity != "action_required" {
			t.Fatalf("agent_question severity = %q, want action_required", item.Severity)
		}
	}
	if active, _ := countInboxByTypeForRecipient(t, testUserID, "new_comment"); active != 1 {
		t.Fatalf("other subscribers should see the question as a comment, got %d", active)
	}

	// Anyone's answer retires the asker's item.
	questionRef := questionID
	bus.Publish(events.Event{
		Type:        protocol.EventCommentCreated,
		WorkspaceID: testWorkspaceID,
		ActorType:   "member",
		ActorID:     testUserID,
		Payload: map[string]any{
			"comment": handler.CommentResponse{
				ID:             "00000000-0000-4000-8000-0000000000c1",
				IssueID:        issueID,
				AuthorType:     "member",
				AuthorID:       testUserID,
				Content:        "**Which orders?**\n- Current filter (`a`)",
				Type:           "comment",
				ParentID:       &questionRef,
				QuestionAnswer: json.RawMessage(`{"question_comment_id":"` + questionID + `","answers":[{"question_id":"scope","option_ids":["a"]}]}`),
			},
			"issue_title":  "question test issue",
			"issue_status": "in_progress",
		},
	})
	if active, archived := countInboxByTypeForRecipient(t, askerID, "agent_question"); active != 0 || archived != 1 {
		t.Fatalf("answer should archive the asker's agent_question, active=%d archived=%d", active, archived)
	}
}
