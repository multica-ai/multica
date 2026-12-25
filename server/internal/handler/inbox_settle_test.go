package handler

import (
	"net/http"
	"sync/atomic"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// A member who keeps notifications when they trigger an agent still has what
// those asked settled, for good and not only while the run is active.
func TestAgentTriggerSettlesKeptInbox(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	agentID := seededReadyAgentID(t)
	otherID := dbfx.User(t, "Settle Other", "settle-other@multica.test")
	dbfx.Exec(t, `
		INSERT INTO notification_preference (workspace_id, user_id, preferences)
		VALUES ($1, $2, '{"auto_archive_on_agent_trigger": "muted"}'::jsonb)
		ON CONFLICT (workspace_id, user_id) DO UPDATE SET preferences = EXCLUDED.preferences
	`, testWorkspaceID, testUserID)
	dbfx.Cleanup(t, `DELETE FROM notification_preference WHERE workspace_id = $1 AND user_id = $2`, testWorkspaceID, testUserID)

	var refreshes atomic.Int32
	testHandler.Bus.Subscribe(protocol.EventInboxBatchRead, func(e events.Event) {
		if payload, _ := e.Payload.(map[string]any); payload["recipient_id"] == testUserID {
			refreshes.Add(1)
		}
	})

	issue := createIssueForTest(t, map[string]any{"title": "settle kept inbox", "status": "backlog"})
	updateIssueForOutcome(t, issue.ID, map[string]any{"assignee_type": "agent", "assignee_id": agentID})
	dbfx.Cleanup(t, `DELETE FROM inbox_item WHERE issue_id = $1`, issue.ID)
	seed := func(recipientID, notifType string) string {
		t.Helper()
		id := uuidToString(dbid.NewV7())
		dbfx.Exec(t, `
			INSERT INTO inbox_item (id, workspace_id, recipient_type, recipient_id, type, severity, issue_id, title, details)
			VALUES ($1, $2, 'member', $3, $4, 'action_required', $5, 'settle test', '{}'::jsonb)
		`, id, testWorkspaceID, recipientID, notifType, issue.ID)
		return id
	}
	settled := func(id string) (is, read, archived bool) {
		t.Helper()
		if err := testPool.QueryRow(t.Context(),
			`SELECT settled_at IS NOT NULL, read, archived FROM inbox_item WHERE id = $1`, id).Scan(&is, &read, &archived); err != nil {
			t.Fatalf("read inbox row: %v", err)
		}
		return is, read, archived
	}
	comment := func(body map[string]any) {
		t.Helper()
		testutil.Call(t, testHandler.CreateComment,
			withURLParam(newRequest("POST", "/api/issues/"+issue.ID+"/comments", body), "id", issue.ID)).Want(http.StatusCreated)
	}

	mention := seed(testUserID, "mentioned")
	question := seed(testUserID, "agent_question")
	others := seed(otherID, "mentioned")

	comment(map[string]any{"content": "/note only a note"})
	if is, _, _ := settled(mention); is {
		t.Fatal("a comment that starts no agent settled the mention")
	}

	refreshes.Store(0)
	comment(map[string]any{"content": "please go on"})
	if is, read, archived := settled(mention); !is || read || archived {
		t.Fatalf("mention settled=%v read=%v archived=%v, want settled, still unread and in the inbox", is, read, archived)
	}
	if is, _, _ := settled(question); is {
		t.Fatal("an open question was settled without an answer")
	}
	if is, _, _ := settled(others); is {
		t.Fatal("another member's mention was settled")
	}
	if refreshes.Load() == 0 {
		t.Fatal("no inbox refresh was sent")
	}

	// The list carries it, only on the row that is settled.
	later := seed(testUserID, "mentioned")
	var listed []InboxItemResponse
	testutil.Call(t, inboxWorkspaceHandler(testHandler.ListInbox), inboxRequest(http.MethodGet, "/api/inbox?fresh=1", testWorkspaceID)).Want(http.StatusOK).JSON(&listed)
	got := map[string]bool{}
	for _, item := range listed {
		got[item.ID] = item.SettledAt != nil
	}
	for id, want := range map[string]bool{mention: true, question: false, later: false} {
		if is, ok := got[id]; !ok || is != want {
			t.Fatalf("row %s listed=%v settled=%v, want settled=%v", id, ok, is, want)
		}
	}

	// A snooze that ended since brings the row back until the next reply.
	dbfx.Exec(t, `UPDATE inbox_item SET settled_at = now() - interval '2 hours', snoozed_until = now() - interval '1 hour' WHERE id = $1`, mention)
	comment(map[string]any{"content": "and once more"})
	var after bool
	if err := testPool.QueryRow(t.Context(), `SELECT settled_at > snoozed_until FROM inbox_item WHERE id = $1`, mention).Scan(&after); err != nil || !after {
		t.Fatalf("reply after the snooze settled=%v err=%v, want settled again", after, err)
	}
}
