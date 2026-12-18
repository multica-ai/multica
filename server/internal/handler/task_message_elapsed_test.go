package handler

import (
	"errors"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestListTaskMessagesByUserElapsed(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	const header = "X-Multica-Run-Elapsed-Seconds"
	taskID := seedBatchTask(t, "elapsed")
	read := func(t *testing.T, h *Handler, workspace, query string, status int) *testutil.Response {
		t.Helper()
		req := withURLParam(newRequest(http.MethodGet, "/api/tasks/"+taskID+"/messages"+query, nil), "taskId", taskID)
		req = req.WithContext(middleware.SetMemberContext(req.Context(), workspace, db.Member{}))
		return testutil.Call(t, h.ListTaskMessagesByUser, req).Want(status)
	}

	for _, age := range []time.Duration{2 * time.Minute, 6 * time.Minute} {
		t.Run(age.String(), func(t *testing.T) {
			start := time.Now().Add(-age).Truncate(time.Microsecond)
			dbfx.Exec(t, "UPDATE agent_task_queue SET started_at = $1 WHERE id = $2", start, taskID)
			resp := read(t, testHandler, testWorkspaceID, "", http.StatusOK)
			if resp.Text() != "[]\n" {
				t.Fatalf("body = %q", resp.Text())
			}
			got, err := strconv.Atoi(resp.Header().Get(header))
			if err != nil || got < int(age/time.Second) || got > int(time.Since(start)/time.Second) {
				t.Errorf("elapsed = %q, want seconds since %v", resp.Header().Get(header), start)
			}
		})
	}

	past := time.Now().Add(-time.Hour)
	for _, tc := range []struct {
		name, status string
		start        any
		query        string
		code         int
	}{
		{"missing start", "running", nil, "", 200},
		{"zero start", "running", time.Time{}, "", 200},
		{"future start", "running", time.Now().Add(time.Hour), "", 200},
		{"queued", "queued", past, "", 200},
		{"dispatched", "dispatched", past, "", 200},
		{"waiting", "waiting_local_directory", past, "", 200},
		{"completed", "completed", past, "", 200},
		{"failed", "failed", past, "", 200},
		{"cancelled", "cancelled", past, "", 200},
		{"incremental", "running", past, "?since=5", 200},
		{"since zero", "running", past, "?since=0", 200},
		{"empty since", "running", past, "?since=", 200},
		{"bad since", "running", past, "?since=abc", 400},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dbfx.Exec(t, "UPDATE agent_task_queue SET status = $1, started_at = $2 WHERE id = $3", tc.status, tc.start, taskID)
			resp := read(t, testHandler, testWorkspaceID, tc.query, tc.code)
			if resp.Header().Values(header) != nil || (tc.code == 200 && resp.Text() != "[]\n") {
				t.Errorf("unexpected elapsed %q or body %q", resp.Header().Values(header), resp.Text())
			}
		})
	}

	dbfx.Exec(t, "UPDATE agent_task_queue SET status = 'running', started_at = $1 WHERE id = $2", past, taskID)
	if read(t, testHandler, uuid.NewString(), "", http.StatusNotFound).Header().Values(header) != nil {
		t.Error("elapsed exposed to another workspace")
	}
	for _, tc := range []struct {
		query string
		err   error
		code  int
	}{
		{"ListTaskMessages", errors.New("messages unavailable"), 500},
		{"GetAgentToolDetailsReaders", errors.New("audience unavailable"), 500},
		{"GetAgentToolDetailsReaders", pgx.ErrNoRows, 200},
	} {
		h := *testHandler
		h.Queries = db.New(failQueryDBTX{DBTX: testPool, failOn: "-- name: " + tc.query, err: tc.err})
		h.ReadSelector = dbreader.NewPrimaryOnly(h.Queries)
		if read(t, &h, testWorkspaceID, "", tc.code).Header().Values(header) != nil {
			t.Errorf("elapsed exposed after %s returned %v", tc.query, tc.err)
		}
	}

	dbfx.Insert(t, "task_message", testutil.Cols{"task_id": taskID, "seq": 1, "type": "text", "content": "hello"})
	if read(t, testHandler, testWorkspaceID, "", http.StatusOK).Header().Values(header) != nil {
		t.Error("elapsed returned with messages")
	}
}
