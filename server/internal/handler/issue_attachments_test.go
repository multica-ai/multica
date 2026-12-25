package handler

import (
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
)

// The issue detail an agent reads carries the files the issue page shows: a
// comment's, and those the description references. ListAttachments keeps
// returning every row (MUL-11967).
func TestGetIssueAttachmentsMatchTheIssuePage(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	issueID := dbfx.Issue(t, "attachments on the issue page")
	attachment := func(name string, over testutil.Cols) (id, url string) {
		id = uuid.NewString()
		url = "https://files.example.test/legacy/" + id + "-" + name
		cols := testutil.Cols{
			"id": id, "workspace_id": testWorkspaceID, "issue_id": issueID,
			"uploader_type": "member", "uploader_id": testUserID,
			"filename": name, "url": url, "content_type": "image/png", "size_bytes": 1,
		}
		for k, v := range over {
			cols[k] = v
		}
		dbfx.Insert(t, "attachment", cols)
		return id, url
	}
	commentID := dbfx.Comment(t, issueID, "with files")
	kept, _ := attachment("kept.png", testutil.Cols{"comment_id": commentID})
	dropped, _ := attachment("dropped.png", testutil.Cols{"comment_id": commentID})
	linked, _ := attachment("linked.png", nil)
	legacy, legacyURL := attachment("legacy.png", nil)
	unsent, _ := attachment("unsent.png", nil)

	list := func(handle http.HandlerFunc, path string) []AttachmentResponse {
		t.Helper()
		resp := testutil.Call(t, handle, withURLParam(newRequest(http.MethodGet, path, nil), "id", issueID)).Want(http.StatusOK)
		var all []AttachmentResponse
		if path == "/api/issues/"+issueID+"/attachments" {
			resp.JSON(&all)
			return all
		}
		var issue IssueResponse
		resp.JSON(&issue)
		return issue.Attachments
	}
	want := func(step string, ids ...string) {
		t.Helper()
		slices.Sort(ids)
		for _, query := range []string{"", "?compact=true", "?fields=attachments"} {
			got := []string{}
			for _, a := range list(testHandler.GetIssue, "/api/issues/"+issueID+query) {
				got = append(got, a.ID)
			}
			slices.Sort(got)
			if !slices.Equal(got, ids) {
				t.Fatalf("%s: GET issue%s attachments = %v, want %v", step, query, got, ids)
			}
		}
		if all := list(testHandler.ListAttachments, "/api/issues/"+issueID+"/attachments"); len(all) != 5 {
			t.Fatalf("%s: attachment list has %d rows, want all 5", step, len(all))
		}
	}
	describe := func(body string) {
		t.Helper()
		testutil.Call(t, testHandler.UpdateIssue, withURLParam(newRequest(http.MethodPut, "/api/issues/"+issueID,
			map[string]any{"description": body}), "id", issueID)).Want(http.StatusOK)
	}

	both := "![linked](" + util.AttachmentDownloadPath(linked) + ")\n\n![legacy](" + legacyURL + ")"
	describe(both)
	want("referenced by both link forms", kept, dropped, linked, legacy)

	testutil.Call(t, testHandler.UpdateComment, withURLParam(newRequest(http.MethodPut, "/api/comments/"+commentID,
		map[string]any{"content": "with one file", "attachment_ids": []string{kept}}), "commentId", commentID)).Want(http.StatusOK)
	want("comment edited to drop a file", kept, linked, legacy)

	describe("No files here.")
	want("references removed", kept)

	describe(both + "\n\n![unsent](" + util.AttachmentDownloadPath(unsent) + ")")
	want("references restored", kept, linked, legacy, unsent)
}
