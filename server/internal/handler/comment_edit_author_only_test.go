package handler

import (
	"net/http"
	"strings"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// TestUpdateComment_OnlyAuthorCanEdit (MUL-11708): an edit keeps the author's
// name on the comment and re-runs its mentions, so an admin editing someone
// else's comment would dispatch agents on words the author never wrote. Admins
// moderate by deleting; the edit is refused and the body is left as written.
func TestUpdateComment_OnlyAuthorCanEdit(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	// The admin's own agent: the admin may invoke it, so only the edit rule
	// stands between the edit and a run.
	adminID := createPermissionTestAdmin(t, "mul11708-admin-"+testWorkspaceID+"@multica.test")
	runtimeID := dbfx.Runtime(t, "author-only edit runtime", testutil.Cols{"owner_id": adminID, "visibility": "public"})
	agentID := dbfx.Agent(t, "author-only edit recipient", runtimeID, testutil.Cols{"owner_id": adminID})
	issueID := dbfx.Issue(t, "author-only edit issue")
	dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE issue_id=$1`, issueID)
	commentID := dbfx.Comment(t, issueID, "Author's original words")

	memberID := createPermissionTestMember(t, "comment-edit-member-"+testWorkspaceID+"@multica.test")
	for _, tc := range []struct {
		userID    string
		moderator bool
	}{
		{adminID, true},
		{memberID, false},
	} {
		var refusal struct{ Code, Error string }
		testutil.Call(t, testHandler.UpdateComment, withURLParam(newRequestAs(tc.userID, http.MethodPut, "/api/comments/"+commentID, map[string]any{
			"content": "[@Recipient](mention://agent/" + agentID + ") do this",
		}), "commentId", commentID)).Want(http.StatusForbidden).JSON(&refusal)
		if refusal.Code != "comment_author_required" || !strings.Contains(refusal.Error, "author") {
			t.Errorf("unexpected refusal: %+v", refusal)
		}
		for _, hint := range []string{"delete", "Refresh", "update the app"} {
			if strings.Contains(refusal.Error, hint) != tc.moderator {
				t.Errorf("moderator=%v: unexpected guidance for %q in %q", tc.moderator, hint, refusal.Error)
			}
		}
	}

	var content string
	var queued int
	dbfx.QueryRow(t, `SELECT content FROM comment WHERE id=$1`, commentID).Scan(&content)
	dbfx.QueryRow(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1`, issueID).Scan(&queued)
	if content != "Author's original words" || queued != 0 {
		t.Fatalf("refused admin edit changed the comment or started a run: content=%q queued=%d", content, queued)
	}

	// The author can still edit their own comment.
	testutil.Call(t, testHandler.UpdateComment, withURLParam(newRequestAs(testUserID, http.MethodPut, "/api/comments/"+commentID, map[string]any{
		"content": "Author's revised words",
	}), "commentId", commentID)).Want(http.StatusOK)

	// The admin keeps the moderation right to delete it.
	testutil.Call(t, testHandler.DeleteComment, withURLParam(newRequestAs(adminID, http.MethodDelete, "/api/comments/"+commentID, nil), "commentId", commentID)).Want(http.StatusNoContent)
}
