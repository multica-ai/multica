package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
	"github.com/multica-ai/multica/server/internal/testutil"
	publicapiv1 "github.com/multica-ai/multica/server/pkg/publicapi/v1"
)

const commentMax = fieldlimit.CommentContentMaxChars

func wantCommentTooLong(t *testing.T, resp *testutil.Response, actual int) {
	t.Helper()
	body := resp.Want(http.StatusRequestEntityTooLarge).Map()
	if body["code"] != "field_too_long" || body["field"] != "content" || body["max_chars"] != float64(commentMax) || body["actual_chars"] != float64(actual) {
		t.Fatalf("too-long response = %v", body)
	}
	if !strings.Contains(body["error"].(string), "attachment") {
		t.Fatalf("error does not point to attachments: %v", body["error"])
	}
}

func postCommentForTest(t *testing.T, issueID, content string) *testutil.Response {
	t.Helper()
	return testutil.Call(t, testHandler.CreateComment, withURLParam(newRequest(http.MethodPost, "/api/issues/"+issueID+"/comments", map[string]any{
		"content": content,
	}), "id", issueID))
}

func putCommentForTest(t *testing.T, commentID, content string) *testutil.Response {
	t.Helper()
	return testutil.Call(t, testHandler.UpdateComment, withURLParam(newRequest(http.MethodPut, "/api/comments/"+commentID, map[string]any{
		"content": content,
	}), "commentId", commentID))
}

func commentContentForTest(t *testing.T, commentID string) string {
	t.Helper()
	var content string
	if err := testPool.QueryRow(context.Background(), `SELECT content FROM comment WHERE id = $1`, commentID).Scan(&content); err != nil {
		t.Fatalf("load comment: %v", err)
	}
	return content
}

func TestCreateCommentContentLimit(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	issueID := dbfx.Issue(t, "comment limit")
	t.Cleanup(func() { dbfx.Exec(t, `DELETE FROM comment WHERE issue_id = $1`, issueID) })
	// Counted in characters: CJK and Latin text get the same allowance.
	for _, unit := range []string{"a", "界"} {
		var created CommentResponse
		postCommentForTest(t, issueID, strings.Repeat(unit, commentMax)).Want(http.StatusCreated).JSON(&created)
		if n := utf8.RuneCountInString(created.Content); n != commentMax {
			t.Fatalf("%q: stored %d characters", unit, n)
		}
		wantCommentTooLong(t, postCommentForTest(t, issueID, strings.Repeat(unit, commentMax+1)), commentMax+1)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM comment WHERE issue_id = $1`, issueID); n != 2 {
		t.Fatalf("comments stored = %d, want only the two at the limit", n)
	}

	// A body far past any comment the limit allows is refused before it is read.
	resp := postCommentForTest(t, issueID, strings.Repeat("a", commentBodyMaxBytes))
	if body := resp.Want(http.StatusRequestEntityTooLarge).Map(); body["code"] == "field_too_long" {
		t.Fatalf("oversized body was decoded: %v", body)
	}
}

func TestUpdateCommentContentLimit(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	issueID := dbfx.Issue(t, "comment edit limit")
	id := dbfx.Comment(t, issueID, "short")
	wantCommentTooLong(t, putCommentForTest(t, id, strings.Repeat("界", commentMax+1)), commentMax+1)
	if got := commentContentForTest(t, id); got != "short" {
		t.Fatalf("a refused edit changed the comment: %q", got)
	}
	putCommentForTest(t, id, strings.Repeat("界", commentMax)).Want(http.StatusOK)

	// A comment stored before the limit existed can be cut down, not grown.
	stored := strings.Repeat("a", commentMax+100)
	old := dbfx.Comment(t, issueID, stored)
	wantCommentTooLong(t, putCommentForTest(t, old, stored+"b"), commentMax+101)
	putCommentForTest(t, old, stored[:commentMax+50]).Want(http.StatusOK)
	if n := len(commentContentForTest(t, old)); n != commentMax+50 {
		t.Fatalf("stored %d characters after shrinking", n)
	}

	resp := putCommentForTest(t, id, strings.Repeat("a", commentBodyMaxBytes))
	if body := resp.Want(http.StatusRequestEntityTooLarge).Map(); body["code"] == "field_too_long" {
		t.Fatalf("oversized body was decoded: %v", body)
	}
}

func TestPluginCommentContentLimit(t *testing.T) {
	installationID := installPluginForAction(t, []string{"issues:read", "comments:write"})
	issueID := createTestIssue(t, "Plugin comment limit", "todo", "none")
	t.Cleanup(func() { dbfx.Exec(t, `DELETE FROM comment WHERE issue_id = $1`, issueID) })
	post := func(content string) *httptest.ResponseRecorder {
		recorder := httptest.NewRecorder()
		testHandler.CreatePluginComment(recorder, pluginActionRequest(http.MethodPost, "/comments", installationID,
			map[string]any{"content": content}, map[string]string{"issue_ref": issueID}))
		return recorder
	}
	if rec := post(strings.Repeat("界", commentMax)); rec.Code != http.StatusCreated {
		t.Fatalf("at the limit: status=%d body=%s", rec.Code, rec.Body.String())
	}
	rec := post(strings.Repeat("界", commentMax+1))
	var problem publicapiv1.Problem
	if err := json.Unmarshal(rec.Body.Bytes(), &problem); err != nil || rec.Code != http.StatusBadRequest {
		t.Fatalf("one over: status=%d body=%s", rec.Code, rec.Body.String())
	}
	if want := (&fieldlimit.TooLongError{Field: "content", Max: commentMax, Actual: commentMax + 1}).Error(); problem.Error != want {
		t.Fatalf("problem = %q, want %q", problem.Error, want)
	}
	if rec := post(strings.Repeat("a", commentBodyMaxBytes)); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body: status=%d", rec.Code)
	}
}

// Trigger-failure notices are written by the system, so an oversized one is
// cut to the limit and still lands.
func TestTriggerFailureNoticeIsTruncated(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	issueID := dbfx.Issue(t, "notice limit")
	t.Cleanup(func() { dbfx.Exec(t, `DELETE FROM comment WHERE issue_id = $1`, issueID) })
	issue, err := testHandler.Queries.GetIssue(context.Background(), parseUUID(issueID))
	if err != nil {
		t.Fatal(err)
	}
	testHandler.noteTriggerFailure(context.Background(), issue, strings.Repeat("界", commentMax+10), pgtype.UUID{})
	var content string
	if err := testPool.QueryRow(context.Background(), `SELECT content FROM comment WHERE issue_id = $1 AND author_type = 'system'`, issueID).Scan(&content); err != nil {
		t.Fatalf("notice was not written: %v", err)
	}
	if n := utf8.RuneCountInString(content); n != commentMax || !strings.HasSuffix(content, "(truncated)") {
		t.Fatalf("notice: %d characters, suffix %q", n, content[len(content)-20:])
	}
}
