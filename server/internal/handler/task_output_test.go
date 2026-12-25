package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/multica-ai/multica/server/internal/storage"
	"github.com/multica-ai/multica/server/internal/testutil"
)

func withTaskOutputLocalStore(t *testing.T) {
	t.Helper()
	t.Setenv("LOCAL_UPLOAD_DIR", t.TempDir())
	t.Setenv("LOCAL_UPLOAD_BASE_URL", "")
	store := storage.NewLocalStorageFromEnv()
	oldStore, oldOutput := testHandler.Storage, testHandler.TaskService.OutputStorage
	testHandler.Storage, testHandler.TaskService.OutputStorage = store, store
	t.Cleanup(func() { testHandler.Storage, testHandler.TaskService.OutputStorage = oldStore, oldOutput })
}

func TestTaskOutputCompletionHTTPDownload(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withTaskOutputLocalStore(t)
	runtime := dbfx.Runtime(t, "Output HTTP runtime")
	agent := dbfx.Agent(t, "Output HTTP producer", runtime)
	for _, size := range []int{1, 1800, 1801, 65536, 200000} {
		issue := dbfx.Issue(t, "Output HTTP issue")
		trigger := dbfx.Comment(t, issue, "Please return the result")
		task := dbfx.Task(t, agent, testutil.Cols{"runtime_id": runtime, "issue_id": issue,
			"status": "running", "started_at": testutil.Raw("now()"), "trigger_comment_id": trigger})
		dbfx.Cleanup(t, "DELETE FROM attachment WHERE task_id=$1", task)
		dbfx.Cleanup(t, "DELETE FROM comment WHERE source_task_id=$1", task)
		body := strings.Repeat("界", size)
		req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/complete", map[string]string{"output": body}), "taskId", task)
		w := httptest.NewRecorder()
		testHandler.CompleteTask(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("complete %d: %d %s", size, w.Code, w.Body.String())
		}
		// Read through the same issue and comment handlers the UI uses.
		read := httptest.NewRecorder()
		testHandler.GetIssue(read, withURLParam(newRequest(http.MethodGet, "/issue?compact=true", nil), "id", issue))
		if read.Code != http.StatusOK {
			t.Fatalf("issue read failed: %s", read.Body.String())
		}
		var issueResponse IssueResponse
		if err := json.Unmarshal(read.Body.Bytes(), &issueResponse); err != nil {
			t.Fatal(err)
		}
		var authorType, authorID string
		if err := dbfx.Pool.QueryRow(context.Background(), "SELECT author_type, author_id::text FROM comment WHERE source_task_id=$1", task).Scan(&authorType, &authorID); err != nil {
			t.Fatal(err)
		}
		if authorType != "agent" || authorID != agent || authorID == testUserID {
			t.Fatalf("size=%d: delivered comment lost producer identity: type=%s author=%s agent=%s", size, authorType, authorID, agent)
		}
		if size <= 1800 {
			if len(issueResponse.Attachments) != 0 {
				t.Fatal("short output unexpectedly created a file")
			}
			continue
		}
		if len(issueResponse.Attachments) != 1 {
			t.Fatalf("size=%d: issue does not expose its output attachment", size)
		}
		a := issueResponse.Attachments[0]
		download := httptest.NewRecorder()
		testHandler.DownloadAttachment(download, withURLParam(newRequest(http.MethodGet, a.DownloadURL, nil), "id", a.ID))
		if download.Code != http.StatusOK || download.Body.String() != body {
			t.Fatalf("size=%d: authenticated download failed or changed bytes: status=%d bytes=%d", size, download.Code, download.Body.Len())
		}
		t.Logf("HTTP completion -> issue attachment -> authenticated download: runes=%d bytes=%d verified=true", size, len(body))
	}
}

func TestTaskOutputRecoveryRejectsWrongIssueAndActiveRun(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtime := dbfx.Runtime(t, "Recovery guard runtime")
	agent := dbfx.Agent(t, "Recovery guard producer", runtime)
	issue := dbfx.Issue(t, "Recovery source")
	other := dbfx.Issue(t, "Unrelated issue")
	task := dbfx.Task(t, agent, testutil.Cols{"runtime_id": runtime, "issue_id": issue, "status": "running", "started_at": testutil.Raw("now()")})
	for _, tc := range []struct {
		issue string
		want  int
	}{{other, http.StatusNotFound}, {issue, http.StatusConflict}} {
		req := newRequest(http.MethodPost, "/recover-output", map[string]bool{"dry_run": false})
		rctx := chi.NewRouteContext()
		rctx.URLParams.Add("id", tc.issue)
		rctx.URLParams.Add("taskId", task)
		req = req.WithContext(context.WithValue(req.Context(), chi.RouteCtxKey, rctx))
		w := httptest.NewRecorder()
		testHandler.RecoverTaskOutput(w, req)
		if w.Code != tc.want {
			t.Fatalf("wrong issue/active task guard: got %d want %d", w.Code, tc.want)
		}
	}
	stored, err := testHandler.Queries.GetAgentTask(context.Background(), parseUUID(task))
	if err != nil || stored.Status != "running" {
		t.Fatal("refused recovery changed the task")
	}
}

func TestTaskOutputUnsuccessfulRuntimeOutputHTTPRejected(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	withTaskOutputLocalStore(t)
	runtime := dbfx.Runtime(t, "Output failure runtime")
	agent := dbfx.Agent(t, "Output failure producer", runtime)
	issue := dbfx.Issue(t, "Output failure issue")
	task := dbfx.Task(t, agent, testutil.Cols{"runtime_id": runtime, "issue_id": issue,
		"status": "running", "started_at": testutil.Raw("now()")})
	dbfx.Cleanup(t, "DELETE FROM comment WHERE source_task_id=$1", task)
	dbfx.Cleanup(t, "DELETE FROM issue_pending_report WHERE owed_by_task_id=$1", task)
	output := `{"runId":"r","status":"error","result":{}}`
	req := withURLParam(newOwnerDaemonRequest(http.MethodPost, "/complete", map[string]string{"output": output}), "taskId", task)
	w := httptest.NewRecorder()
	testHandler.CompleteTask(w, req)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("unsuccessful runtime output accepted: status=%d body=%s", w.Code, w.Body.String())
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND status='running'", task); n != 1 {
		t.Fatal("rejected completion did not leave the task retryable")
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM comment WHERE source_task_id=$1", task); n != 0 {
		t.Fatal("unsuccessful runtime output posted a comment")
	}
}
