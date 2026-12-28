package handler

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// The conversation auto-created with an issue task must publish
// chat:session_created (with issue_id) after commit. Both the sessions list
// and the issue->session binding cache use staleTime: Infinity and only
// refresh on that event, so without the broadcast an open issue detail page
// never renders its "open conversation" entry point and the chat list hides
// the new session until some other chat event happens to invalidate it.
func TestCreateIssueChatSession_PublishesSessionCreated(t *testing.T) {
	requireDB(t)

	agentID := createHandlerTestAgent(t, "IssueSessionCreatedBroadcastAgent", []byte("[]"))

	got := make(chan events.Event, 4)
	testHandler.Bus.Subscribe(protocol.EventChatSessionCreated, func(e events.Event) {
		select {
		case got <- e:
		default:
		}
	})

	ctx := context.Background()
	issueID := dbid.NewV7()
	if _, err := testPool.Exec(ctx, `
		INSERT INTO issue (id, workspace_id, title, status, priority, assignee_type, assignee_id, creator_id, creator_type, number, position)
		VALUES ($1, $2, 'issue session broadcast fixture', 'in_progress', 'none', 'agent', $3, $4, 'member', 993320, 0)
	`, issueID, testWorkspaceID, agentID, testUserID); err != nil {
		t.Fatalf("setup: insert issue: %v", err)
	}

	session, err := testHandler.createIssueChatSession(ctx, db.Issue{
		ID:          issueID,
		WorkspaceID: parseUUID(testWorkspaceID),
		AssigneeID:  parseUUID(agentID),
		Title:       "issue session broadcast fixture",
	}, parseUUID(testUserID), "")
	t.Cleanup(func() {
		testPool.Exec(context.Background(), testutil.DeleteChatSessionByID, uuidToString(session.ID))
		testPool.Exec(context.Background(), testutil.DeleteIssueByID, issueID)
	})
	if err != nil {
		t.Fatalf("createIssueChatSession: %v", err)
	}

	for {
		select {
		case e := <-got:
			p, ok := e.Payload.(protocol.ChatSessionCreatedPayload)
			if !ok || p.ChatSessionID != uuidToString(session.ID) {
				continue
			}
			if p.WorkspaceID != testWorkspaceID {
				t.Fatalf("payload workspace_id = %q, want %q", p.WorkspaceID, testWorkspaceID)
			}
			if p.IssueID != uuidToString(issueID) {
				t.Fatalf("payload issue_id = %q, want %q", p.IssueID, uuidToString(issueID))
			}
			if p.CreatorID != testUserID {
				t.Fatalf("payload creator_id = %q, want %q", p.CreatorID, testUserID)
			}
			return
		default:
			t.Fatal("createIssueChatSession did not publish chat:session_created for the issue-bound session")
		}
	}
}
