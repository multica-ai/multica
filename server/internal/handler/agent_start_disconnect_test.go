package handler

import (
	"context"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// A comment or an issue that has been saved starts its agent even when the
// client goes away before the run is queued. Nothing retries that step, so the
// agent would otherwise never answer.
func TestSavedWriteStartsAgentAfterClientDisconnects(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	agentID := dbfx.Agent(t, "disconnect agent", dbfx.Runtime(t, "disconnect runtime"))
	mention := "[@Agent](mention://agent/" + agentID + ") please look"

	// The update event is published synchronously, after the write commits and
	// before the agent is started.
	send := func(t *testing.T, eventType string, call func(*Handler) http.HandlerFunc, req *http.Request, wantStatus int) *testutil.Response {
		t.Helper()
		ctx, cancel := context.WithCancel(req.Context())
		defer cancel()
		bus := events.New()
		bus.Subscribe(eventType, func(events.Event) { cancel() })
		h := *testHandler
		h.Bus = bus
		issues := *testHandler.IssueService
		issues.Bus = bus
		h.IssueService = &issues
		res := testutil.Call(t, call(&h), req.WithContext(ctx)).Want(wantStatus)
		if ctx.Err() == nil {
			t.Fatal("request was not cancelled after the write")
		}
		return res
	}
	wantOneRun := func(t *testing.T, issueID string) {
		t.Helper()
		var runs int
		dbfx.QueryRow(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2 AND status = 'queued'`, issueID, agentID).Scan(&runs)
		if runs != 1 {
			t.Errorf("queued runs = %d, want 1", runs)
		}
	}

	t.Run("new comment", func(t *testing.T) {
		issueID := dbfx.Issue(t, "disconnect after comment")
		send(t, protocol.EventCommentCreated, func(h *Handler) http.HandlerFunc { return h.CreateComment },
			withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{"content": mention}), "id", issueID),
			http.StatusCreated)
		wantOneRun(t, issueID)
	})

	t.Run("edited comment", func(t *testing.T) {
		issueID := dbfx.Issue(t, "disconnect after comment edit")
		commentID := dbfx.Comment(t, issueID, "no mention yet")
		send(t, protocol.EventCommentUpdated, func(h *Handler) http.HandlerFunc { return h.UpdateComment },
			withURLParam(newRequest(http.MethodPut, "/api/comments/"+commentID, map[string]any{"content": mention}), "commentId", commentID),
			http.StatusOK)
		wantOneRun(t, issueID)
	})

	t.Run("new issue", func(t *testing.T) {
		var created IssueResponse
		send(t, protocol.EventIssueCreated, func(h *Handler) http.HandlerFunc { return h.CreateIssue },
			newRequest(http.MethodPost, "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
				"title": "disconnect after create", "assignee_type": "agent", "assignee_id": agentID,
			}), http.StatusCreated).JSON(&created)
		t.Cleanup(func() { dbfx.Exec(t, `DELETE FROM issue WHERE id = $1`, created.ID) })
		wantOneRun(t, created.ID)
	})
}
