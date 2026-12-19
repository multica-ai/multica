package handler

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func pinCommentCall(t *testing.T, h *Handler, method, commentID string) *testutil.Response {
	t.Helper()
	handler := h.PinComment
	if method == http.MethodDelete {
		handler = h.UnpinComment
	}
	return testutil.Call(t, handler, withURLParam(newRequest(method, "/api/comments/"+commentID+"/pin", nil), "commentId", commentID))
}

func listPinnedComments(t *testing.T, issueID string) []CommentResponse {
	t.Helper()
	var resp []CommentResponse
	testutil.Call(t, testHandler.ListPinnedComments,
		withURLParam(newRequest(http.MethodGet, "/api/issues/"+issueID+"/pinned-comments", nil), "id", issueID)).
		Want(http.StatusOK).JSON(&resp)
	return resp
}

func pinnedIDs(comments []CommentResponse) []string {
	ids := make([]string, len(comments))
	for i, c := range comments {
		ids[i] = c.ID
	}
	return ids
}

func TestPinComment_PinsListsAndUnpins(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newResolveTestFixture(t)
	rec := newCommentEventRecorder()

	var pinned CommentResponse
	pinCommentCall(t, rec.h, http.MethodPost, fx.A1).Want(http.StatusOK).JSON(&pinned)
	if pinned.PinnedAt == nil || pinned.PinnedByType == nil || *pinned.PinnedByType != "member" ||
		pinned.PinnedByID == nil || *pinned.PinnedByID != testUserID {
		t.Fatalf("pin response = %+v, want pinned by the member", pinned)
	}
	if len(rec.events) != 1 || rec.events[0].Type != protocol.EventCommentUpdated {
		t.Fatalf("pin events = %+v, want one comment:updated", rec.events)
	}

	// Re-pinning keeps the original pin and stays silent.
	rec.events = nil
	var again CommentResponse
	pinCommentCall(t, rec.h, http.MethodPost, fx.A1).Want(http.StatusOK).JSON(&again)
	if again.PinnedAt == nil || *again.PinnedAt != *pinned.PinnedAt || again.Revision != pinned.Revision {
		t.Fatalf("re-pin = %+v, want the original pin unchanged", again)
	}
	if len(rec.events) != 0 {
		t.Fatalf("re-pin published %d events, want none", len(rec.events))
	}

	// The list is in thread order, not pin order.
	pinCommentCall(t, rec.h, http.MethodPost, fx.Root1).Want(http.StatusOK)
	got := pinnedIDs(listPinnedComments(t, fx.IssueID))
	if len(got) != 2 || got[0] != fx.Root1 || got[1] != fx.A1 {
		t.Fatalf("pinned list = %v, want [root1 a1]", got)
	}

	rec.events = nil
	var unpinned CommentResponse
	pinCommentCall(t, rec.h, http.MethodDelete, fx.A1).Want(http.StatusOK).JSON(&unpinned)
	if unpinned.PinnedAt != nil || unpinned.PinnedByType != nil || unpinned.PinnedByID != nil {
		t.Fatalf("unpin response = %+v, want no pin", unpinned)
	}
	if len(rec.events) != 1 || rec.events[0].Type != protocol.EventCommentUpdated {
		t.Fatalf("unpin events = %+v, want one comment:updated", rec.events)
	}
	if got := pinnedIDs(listPinnedComments(t, fx.IssueID)); len(got) != 1 || got[0] != fx.Root1 {
		t.Fatalf("pinned list after unpin = %v, want [root1]", got)
	}
}

// TestGetIssue_IncludePinnedComments pins MUL-11318: GetIssue returns the
// pinned comments only when asked, so `multica issue get` needs no second
// request, and the list matches the pinned-comments endpoint.
func TestGetIssue_IncludePinnedComments(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newResolveTestFixture(t)

	getIssue := func(query string) map[string]json.RawMessage {
		t.Helper()
		var resp map[string]json.RawMessage
		testutil.Call(t, testHandler.GetIssue,
			withURLParam(newRequest(http.MethodGet, "/api/issues/"+fx.IssueID+query, nil), "id", fx.IssueID)).
			Want(http.StatusOK).JSON(&resp)
		return resp
	}

	if raw, present := getIssue("")["pinned_comments"]; present {
		t.Fatalf("pinned_comments without include = %s, want the field absent", raw)
	}
	if raw := getIssue("?include=pinned_comments")["pinned_comments"]; string(raw) != "[]" {
		t.Fatalf("pinned_comments with no pins = %s, want []", raw)
	}

	pinCommentCall(t, testHandler, http.MethodPost, fx.A1).Want(http.StatusOK)
	pinCommentCall(t, testHandler, http.MethodPost, fx.Root1).Want(http.StatusOK)
	var pinned []CommentResponse
	if err := json.Unmarshal(getIssue("?include=pinned_comments")["pinned_comments"], &pinned); err != nil {
		t.Fatalf("decode pinned_comments: %v", err)
	}
	got, want := pinnedIDs(pinned), pinnedIDs(listPinnedComments(t, fx.IssueID))
	if len(got) != 2 || got[0] != fx.Root1 || got[1] != fx.A1 || len(want) != 2 || want[0] != got[0] || want[1] != got[1] {
		t.Fatalf("include pinned = %v, endpoint = %v, want both [root1 a1]", got, want)
	}
}

func TestPinComment_AllowsMoreThanThreePinsPerIssue(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newResolveTestFixture(t)

	all := []string{fx.Root1, fx.A1, fx.B1, fx.Root2, fx.A2}
	for _, id := range all {
		pinCommentCall(t, testHandler, http.MethodPost, id).Want(http.StatusOK)
	}
	// Re-pinning an already-pinned comment stays idempotent.
	pinCommentCall(t, testHandler, http.MethodPost, fx.A1).Want(http.StatusOK)

	got := pinnedIDs(listPinnedComments(t, fx.IssueID))
	if len(got) != len(all) {
		t.Fatalf("pinned list = %v, want %d comments (%v)", got, len(all), all)
	}
	for i, want := range all {
		if got[i] != want {
			t.Fatalf("pinned list = %v, want %v", got, all)
		}
	}
}

func TestPinComment_DeletedCommentLeavesPinnedList(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newResolveTestFixture(t)
	rec := newCommentEventRecorder()

	pinCommentCall(t, testHandler, http.MethodPost, fx.Root1).Want(http.StatusOK)
	pinCommentCall(t, testHandler, http.MethodPost, fx.A2).Want(http.StatusOK)

	// root1 has replies, so it becomes a tombstone; a2 is a leaf and goes.
	rec.delete(t, fx.Root1).Want(http.StatusNoContent)
	rec.delete(t, fx.A2).Want(http.StatusNoContent)

	if got := listPinnedComments(t, fx.IssueID); len(got) != 0 {
		t.Fatalf("pinned list after deletes = %v, want empty", pinnedIDs(got))
	}
	var tombstonePinned bool
	if err := testPool.QueryRow(t.Context(), `SELECT pinned_at IS NOT NULL FROM comment WHERE id = $1`, fx.Root1).Scan(&tombstonePinned); err != nil {
		t.Fatalf("load tombstone: %v", err)
	}
	if tombstonePinned {
		t.Fatalf("tombstone kept its pin")
	}
	pinCommentCall(t, testHandler, http.MethodPost, fx.Root1).Want(http.StatusNotFound)
}

func TestPinComment_TimelineAndEditKeepPin(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newResolveTestFixture(t)
	pinCommentCall(t, testHandler, http.MethodPost, fx.B1).Want(http.StatusOK)

	var edited CommentResponse
	testutil.Call(t, testHandler.UpdateComment, withURLParam(newRequest(http.MethodPut, "/api/comments/"+fx.B1, map[string]any{
		"content": "b1 edited",
	}), "commentId", fx.B1)).Want(http.StatusOK).JSON(&edited)
	if edited.PinnedAt == nil {
		t.Fatalf("edit response dropped the pin: %+v", edited)
	}

	var entries []TimelineEntry
	testutil.Call(t, testHandler.ListTimeline,
		withURLParam(newRequest(http.MethodGet, "/api/issues/"+fx.IssueID+"/timeline", nil), "id", fx.IssueID)).
		Want(http.StatusOK).JSON(&entries)
	found := false
	for _, e := range entries {
		if e.ID == fx.B1 {
			found = true
			if e.PinnedAt == nil || e.PinnedByType == nil || *e.PinnedByType != "member" {
				t.Fatalf("timeline entry for b1 = %+v, want pinned", e)
			}
		}
	}
	if !found {
		t.Fatalf("b1 missing from timeline")
	}
}
