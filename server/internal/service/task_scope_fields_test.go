package service

import (
	"reflect"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestTerminalTaskIssueFieldsOmitsUserAttribution(t *testing.T) {
	got := terminalTaskIssueFields(TaskScope{
		WorkspaceID:      "ws-1",
		IssueRevision:    7,
		IssueCreatorType: "member",
		IssueCreatorID:   "user-a",
		IssueRequesterID: "user-b",
	})
	want := map[string]any{"issue_revision": int64(7)}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("terminalTaskIssueFields() = %#v, want %#v (user IDs must never be on workspace-wide task broadcasts)", got, want)
	}

	if got := terminalTaskIssueFields(TaskScope{WorkspaceID: "ws-1"}); got != nil {
		t.Fatalf("terminalTaskIssueFields() = %#v, want nil", got)
	}
}

func TestPublishTaskOwnerCompletedScopesToMemberOwnersOnly(t *testing.T) {
	task := db.AgentTaskQueue{
		ID:      testUUID(1),
		AgentID: testUUID(2),
		IssueID: testUUID(3),
	}

	t.Run("member creator and distinct requester each get one member-private event", func(t *testing.T) {
		bus := events.New()
		var got []events.Event
		bus.SubscribeAll(func(e events.Event) { got = append(got, e) })
		svc := &TaskService{Bus: bus}

		svc.publishTaskOwnerCompleted(TaskScope{
			WorkspaceID:       "ws-1",
			IssueProjectKnown: true,
			IssueProjectID:    "proj-private",
			IssueCreatorType:  "member",
			IssueCreatorID:    "user-a",
			IssueRequesterID:  "user-b",
		}, task)

		if len(got) != 2 {
			t.Fatalf("got %d events, want 2", len(got))
		}
		for i, wantUser := range []string{"user-a", "user-b"} {
			e := got[i]
			if e.Type != protocol.EventTaskOwnerCompleted {
				t.Errorf("event[%d].Type = %q, want %q", i, e.Type, protocol.EventTaskOwnerCompleted)
			}
			if e.MemberPrivateUserID != wantUser {
				t.Errorf("event[%d].MemberPrivateUserID = %q, want %q", i, e.MemberPrivateUserID, wantUser)
			}
			if !e.IssueProjectKnown || e.IssueProjectID != "proj-private" {
				t.Errorf("event[%d] project = (%v, %q), want (true, proj-private)", i, e.IssueProjectKnown, e.IssueProjectID)
			}
			payload, ok := e.Payload.(map[string]any)
			if !ok {
				t.Fatalf("event[%d].Payload type = %T, want map[string]any", i, e.Payload)
			}
			if _, hasCreator := payload["issue_creator_id"]; hasCreator {
				t.Errorf("event[%d].Payload unexpectedly contains issue_creator_id", i)
			}
			if _, hasRequester := payload["issue_requester_id"]; hasRequester {
				t.Errorf("event[%d].Payload unexpectedly contains issue_requester_id", i)
			}
		}
	})

	t.Run("same creator and requester deduplicates to one event", func(t *testing.T) {
		bus := events.New()
		var got []events.Event
		bus.SubscribeAll(func(e events.Event) { got = append(got, e) })
		svc := &TaskService{Bus: bus}

		svc.publishTaskOwnerCompleted(TaskScope{
			WorkspaceID:      "ws-1",
			IssueCreatorType: "member",
			IssueCreatorID:   "user-a",
			IssueRequesterID: "user-a",
		}, task)

		if len(got) != 1 || got[0].MemberPrivateUserID != "user-a" {
			t.Fatalf("got %+v, want 1 event for user-a", got)
		}
	})

	t.Run("agent creator notifies only human requester", func(t *testing.T) {
		bus := events.New()
		var got []events.Event
		bus.SubscribeAll(func(e events.Event) { got = append(got, e) })
		svc := &TaskService{Bus: bus}

		svc.publishTaskOwnerCompleted(TaskScope{
			WorkspaceID:      "ws-1",
			IssueCreatorType: "agent",
			IssueCreatorID:   "agent-1",
			IssueRequesterID: "user-a",
		}, task)

		if len(got) != 1 || got[0].MemberPrivateUserID != "user-a" {
			t.Fatalf("got %+v, want 1 event for user-a", got)
		}
	})
}
