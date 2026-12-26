package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/rundiff"
)

// directoryRootChanges is a ready collection with one directory-root file
// whose body is stored inline, so a body read needs no runtime.
func directoryRootChanges() rundiff.Collection {
	c := rundiff.Empty(uuid.NewString(), "ready", "")
	c.Roots = []rundiff.Root{{ID: "d", Label: "workdir", Kind: "directory", Coverage: "complete"}}
	before, after := "old\n", "new\nmore\n"
	ins, del := int64(2), int64(1)
	c.Files = []rundiff.File{{
		ID: "d1", RootID: "d", Path: "src/private/notes.txt", Change: "modified",
		BeforeBytes: int64(len(before)), AfterBytes: int64(len(after)), BodyStatus: "available",
		Before: &before, After: &after, Insertions: &ins, Deletions: &del,
	}}
	c.FilesTotal = 1
	c.InsertionsTotal, c.DeletionsTotal = ins, del
	return c
}

func fileChangesAs(id, userID, suffix string) *http.Request {
	return asUser(diffGet(id, testWorkspaceID, suffix), userID)
}

func fileBodyAs(id, userID, fileID string) *http.Request {
	return testutil.WithURLParams(fileChangesAs(id, userID, "/"+fileID), "taskId", id, "fileId", fileID)
}

// Clearing a run's log removes secrets from it, and the files a run changed
// are tool output: the clear deletes them in the same transaction, a late
// upload cannot bring them back, and nothing is served afterwards.
func TestPurgeTaskTranscript_DeletesRunFileChanges(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	id := seedBatchTask(t, "purge-file-changes")
	dbfx.Cleanup(t, "DELETE FROM run_file_change WHERE task_id=$1", id)
	c := directoryRootChanges()
	testutil.Call(t, testHandler.SaveRunFileChanges, diffPost(t, id, c)).Want(http.StatusOK)
	finishTask(t, id)
	testutil.Decode[rundiff.File](t, testHandler.GetRunFileChange, fileBodyAs(id, testUserID, "d1"), http.StatusOK)

	if rec := purgeTranscript(t, id, testUserID); rec.Code != http.StatusOK {
		t.Fatalf("purge = %d %s", rec.Code, rec.Body.String())
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM run_file_change WHERE task_id = $1`, id); n != 0 {
		t.Fatalf("%d file-change rows survived the clear", n)
	}

	// A retried upload is acknowledged and dropped, like a late message batch.
	testutil.Call(t, testHandler.SaveRunFileChanges, diffPost(t, id, c)).Want(http.StatusOK)
	if n := dbfx.Count(t, `SELECT count(*) FROM run_file_change WHERE task_id = $1`, id); n != 0 {
		t.Fatalf("a re-upload after the clear stored %d rows", n)
	}

	got := testutil.Decode[rundiff.Collection](t, testHandler.ListRunFileChanges, fileChangesAs(id, testUserID, ""), http.StatusOK)
	if got.Status != "unavailable" || got.Reason != fileChangeReasonLogCleared || len(got.Files) != 0 || got.FilesTotal != 0 {
		t.Fatalf("list after clear = %+v", got)
	}
	testutil.Call(t, testHandler.GetRunFileChange, fileBodyAs(id, testUserID, "d1")).Want(http.StatusNotFound)

	// Even a row a racing writer left behind is never served for a cleared run.
	dbfx.Exec(t, `INSERT INTO run_file_change (workspace_id, task_id, collection_id, manifest, bodies)
		SELECT a.workspace_id, q.id, $2, '{"status":"ready","files":[{"id":"d1"}]}'::jsonb, '{"d1":{"id":"d1"}}'::jsonb
		FROM agent_task_queue q JOIN agent a ON a.id = q.agent_id WHERE q.id = $1`, id, uuid.NewString())
	testutil.Call(t, testHandler.GetRunFileChange, fileBodyAs(id, testUserID, "d1")).Want(http.StatusNotFound)
	got = testutil.Decode[rundiff.Collection](t, testHandler.ListRunFileChanges, fileChangesAs(id, testUserID, ""), http.StatusOK)
	if got.Reason != fileChangeReasonLogCleared || len(got.Files) != 0 {
		t.Fatalf("list served a leftover row after the clear: %+v", got)
	}
}

// For an agent whose tool details are restricted, the files a run changed
// follow the same audience as its tool calls: readers see everything, anyone
// else sees the count and line totals only and can read no body.
func TestRunFileChangesFollowRestrictedToolDetails(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	id, agentOwner := restrictedTranscript(t, "file-changes-restricted")
	dbfx.Cleanup(t, "DELETE FROM run_file_change WHERE task_id=$1", id)
	testutil.Call(t, testHandler.SaveRunFileChanges, diffPost(t, id, directoryRootChanges())).Want(http.StatusOK)
	admin := createTestUserAndMember(t, "admin")
	member := createTestUserAndMember(t, "member")

	for _, tc := range []struct {
		name    string
		userID  string
		headers map[string]string
		reader  bool
	}{
		{name: "agent owner", userID: agentOwner, reader: true},
		{name: "workspace owner", userID: testUserID, reader: true},
		{name: "workspace admin", userID: admin, reader: true},
		{name: "plain member", userID: member},
		{name: "an agent acting for the workspace owner", userID: testUserID,
			headers: map[string]string{"X-Actor-Source": "task_token", "X-Agent-ID": "00000000-0000-0000-0000-000000000001"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			list := fileChangesAs(id, tc.userID, "")
			body := fileBodyAs(id, tc.userID, "d1")
			for k, v := range tc.headers {
				list.Header.Set(k, v)
				body.Header.Set(k, v)
			}
			got := testutil.Decode[rundiff.Collection](t, testHandler.ListRunFileChanges, list, http.StatusOK)
			if got.FilesTotal != 1 || got.InsertionsTotal != 2 || got.DeletionsTotal != 1 || got.Status != "ready" {
				t.Fatalf("totals = %+v", got)
			}
			if tc.reader {
				if got.DetailsHidden || len(got.Files) != 1 || got.Files[0].Path != "src/private/notes.txt" {
					t.Fatalf("reader got %+v, want the whole list", got)
				}
				testutil.Call(t, testHandler.GetRunFileChange, body).Want(http.StatusOK)
				return
			}
			if !got.DetailsHidden || len(got.Files) != 0 || len(got.Roots) != 0 || got.NextCursor != nil || got.Digest != "" {
				t.Fatalf("non-reader got %+v, want counts only", got)
			}
			rec := testutil.Call(t, testHandler.GetRunFileChange, body).Want(http.StatusForbidden)
			var e map[string]string
			rec.JSON(&e)
			if e["code"] != fileChangeCodeDetailsHidden {
				t.Fatalf("403 code = %+v", e)
			}
		})
	}

	dbfx.Exec(t, `UPDATE agent SET tool_details_visibility = 'everyone'
		WHERE id = (SELECT agent_id FROM agent_task_queue WHERE id = $1)`, id)
	if got := testutil.Decode[rundiff.Collection](t, testHandler.ListRunFileChanges, fileChangesAs(id, member, ""), http.StatusOK); got.DetailsHidden || len(got.Files) != 1 {
		t.Errorf("an unrestricted agent hid its file changes from a member: %+v", got)
	}
}

// When the audience cannot be read, body reads are denied.
func TestRunFileChangeBodyFailsClosedWithoutAudience(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	task := db.AgentTaskQueue{AgentID: parseUUID(uuid.NewString())}
	if testHandler.allowsRunFileDetails(asUser(req, testUserID), task, parseUUID(testWorkspaceID)) {
		t.Fatal("an unreadable audience allowed file details")
	}
}
