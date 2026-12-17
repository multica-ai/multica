package service

import (
	"reflect"
	"testing"
)

func TestTerminalTaskIssueFieldsIncludesMemberOwnershipAndRequester(t *testing.T) {
	t.Run("member creator and requester", func(t *testing.T) {
		got := terminalTaskIssueFields(TaskScope{
			WorkspaceID:      "ws-1",
			IssueRevision:    7,
			IssueCreatorType: "member",
			IssueCreatorID:   "user-a",
			IssueRequesterID: "user-b",
		})
		want := map[string]any{
			"issue_revision":     int64(7),
			"issue_creator_id":   "user-a",
			"issue_requester_id": "user-b",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("terminalTaskIssueFields() = %#v, want %#v", got, want)
		}
	})

	t.Run("agent creator omits issue_creator_id but preserves requester", func(t *testing.T) {
		got := terminalTaskIssueFields(TaskScope{
			WorkspaceID:      "ws-1",
			IssueRevision:    3,
			IssueCreatorType: "agent",
			IssueCreatorID:   "agent-1",
			IssueRequesterID: "user-a",
		})
		want := map[string]any{
			"issue_revision":     int64(3),
			"issue_requester_id": "user-a",
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("terminalTaskIssueFields() = %#v, want %#v", got, want)
		}
	})

	t.Run("non-issue task returns nil", func(t *testing.T) {
		if got := terminalTaskIssueFields(TaskScope{WorkspaceID: "ws-1"}); got != nil {
			t.Fatalf("terminalTaskIssueFields() = %#v, want nil", got)
		}
	})
}
