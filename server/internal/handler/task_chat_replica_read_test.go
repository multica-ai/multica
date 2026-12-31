package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// queryRecordingReplica stands in for a replica on the test database and
// records the sqlc name of every query run on it. The query named by failOn
// fails with a connection error instead of running.
type queryRecordingReplica struct {
	*pgxpool.Pool
	failOn string
	mu     sync.Mutex
	names  []string
}

func (p *queryRecordingReplica) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if name := p.record(sql); name != "" && name == p.failOn {
		return nil, &pgconn.PgError{Code: "08006", Message: "connection failure"}
	}
	return p.Pool.Query(ctx, sql, args...)
}

func (p *queryRecordingReplica) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	p.record(sql)
	return p.Pool.QueryRow(ctx, sql, args...)
}

func (p *queryRecordingReplica) record(sql string) string {
	name, ok := strings.CutPrefix(sql, "-- name: ")
	if !ok {
		return ""
	}
	name, _, _ = strings.Cut(name, " ")
	p.mu.Lock()
	defer p.mu.Unlock()
	p.names = append(p.names, name)
	return name
}

func (p *queryRecordingReplica) ran() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.names)
}

// The issue run history, the agent run history with its usage, the runs'
// supplement metadata, and the full chat session list read the replica when
// one is configured, and still answer from primary when it is unreachable or
// when only a supplement metadata read fails on it.
func TestTaskAndChatHistoryListsReadFromReplica(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	agentID := createHandlerTestAgent(t, "ReplicaHistoryAgent", []byte("[]"))
	issueID := dbfx.Issue(t, "replica history issue")
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": handlerTestRuntimeID(t),
		"issue_id":   issueID,
		"status":     "running",
	})
	dbfx.Insert(t, "task_usage", testutil.Cols{
		"task_id":            taskID,
		"provider":           "anthropic",
		"model":              "replica-history-model",
		"input_tokens":       10,
		"output_tokens":      20,
		"cache_read_tokens":  0,
		"cache_write_tokens": 0,
	})
	dbfx.Exec(t, `
		INSERT INTO task_supplement_capability (task_id, workspace_id, issue_id, capability)
		VALUES ($1, $2, $3, $4)
	`, taskID, testWorkspaceID, issueID, protocol.DaemonCapabilityTaskSupplementV1)
	dbfx.Cleanup(t, `DELETE FROM task_supplement_capability WHERE task_id = $1`, taskID)
	sessionID := createHandlerTestChatSession(t, agentID)

	unreachable, err := pgxpool.New(context.Background(), "postgres://multica:multica@127.0.0.1:1/multica?sslmode=disable&connect_timeout=1")
	if err != nil {
		t.Fatalf("create unreachable pool: %v", err)
	}
	t.Cleanup(unreachable.Close)
	recording := &queryRecordingReplica{Pool: testPool}
	// The metadata reads always follow a run-list read, which opens the
	// replica circuit when the whole replica is unreachable. Failing only one
	// metadata read makes it fall back on its own.
	commentIDsFail := &queryRecordingReplica{Pool: testPool, failOn: "ListTaskSupplementCommentIDs"}
	capabilitiesFail := &queryRecordingReplica{Pool: testPool, failOn: "ListTaskSupplementCapabilities"}

	for _, tc := range []struct {
		name    string
		replica dbreader.ReplicaPool
	}{
		{name: "replica", replica: recording},
		{name: "unreachable replica", replica: unreachable},
		{name: "supplement comment IDs fail on replica", replica: commentIDsFail},
		{name: "supplement capabilities fail on replica", replica: capabilitiesFail},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := *testHandler
			// Each endpoint starts with a closed circuit, so its first read on
			// the replica is not skipped because an earlier endpoint failed.
			freshSelector := func() { h.ReadSelector = dbreader.New(h.Queries, tc.replica, nil) }

			freshSelector()
			var issueRuns []AgentTaskResponse
			req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+issueID+"/task-runs", nil), "id", issueID)
			testutil.Call(t, h.ListTasksByIssue, req).Want(http.StatusOK).JSON(&issueRuns)
			if len(issueRuns) != 1 || issueRuns[0].ID != taskID || issueRuns[0].SupplementCapability != protocol.DaemonCapabilityTaskSupplementV1 {
				t.Fatalf("issue runs = %+v, want only task %s with its supplement capability", issueRuns, taskID)
			}

			freshSelector()
			var agentRuns []AgentTaskResponse
			req = withURLParam(newRequest(http.MethodGet, "/api/agents/"+agentID+"/tasks?include_usage=true", nil), "id", agentID)
			testutil.Call(t, h.ListAgentTasks, req).Want(http.StatusOK).JSON(&agentRuns)
			if len(agentRuns) != 1 || agentRuns[0].ID != taskID || len(agentRuns[0].Usage) != 1 ||
				agentRuns[0].SupplementCapability != protocol.DaemonCapabilityTaskSupplementV1 {
				t.Fatalf("agent runs = %+v, want task %s with its one usage row and supplement capability", agentRuns, taskID)
			}

			freshSelector()
			var sessions []ChatSessionResponse
			req = withChatTestWorkspaceCtx(t, newRequest(http.MethodGet, "/api/chat/sessions?status=all", nil))
			testutil.Call(t, h.ListChatSessions, req).Want(http.StatusOK).JSON(&sessions)
			if !slices.ContainsFunc(sessions, func(s ChatSessionResponse) bool { return s.ID == sessionID }) {
				t.Fatalf("chat session %s missing from %d listed", sessionID, len(sessions))
			}
		})
	}

	ran := recording.ran()
	for _, name := range []string{"ListTasksByIssue", "ListAgentTasks", "ListTaskUsageByIDs", "ListTaskSupplementCommentIDs", "ListTaskSupplementCapabilities", "ListAllChatSessionsByCreator"} {
		if !slices.Contains(ran, name) {
			t.Errorf("%s did not run on the replica; replica ran %v", name, ran)
		}
	}
	// Both run histories tried the metadata on the failing replica before
	// returning the capability from primary.
	for _, replica := range []*queryRecordingReplica{commentIDsFail, capabilitiesFail} {
		tried, attempts := replica.ran(), 0
		for _, name := range tried {
			if name == replica.failOn {
				attempts++
			}
		}
		if attempts != 2 {
			t.Errorf("%s reached the failing replica %d times, want 2; replica ran %v", replica.failOn, attempts, tried)
		}
	}
}

// Both run histories return steering comments for every run, but look up and
// return the capability only for a running one.
func TestRunHistoryReadsSupplementCapabilityOnlyForRunningTasks(t *testing.T) {
	f := newSupplementFixture(t, "codex", "running", true)
	var first, second CommentResponse
	supplementRequest(t, f, "0199a4e8-22ce-7b01-bba5-111111111111", "first").Want(http.StatusCreated).JSON(&first)
	supplementRequest(t, f, "0199a4e8-22ce-7b01-bba5-222222222222", "second").Want(http.StatusCreated).JSON(&second)

	check := func(status, capability string, canSupplement, wantCapabilityRead bool) {
		t.Helper()
		for _, endpoint := range []struct {
			path, id string
			handler  func(*Handler) http.HandlerFunc
		}{
			{"/api/issues/" + f.issueID + "/task-runs", f.issueID, func(h *Handler) http.HandlerFunc { return h.ListTasksByIssue }},
			{"/api/agents/" + f.agentID + "/tasks", f.agentID, func(h *Handler) http.HandlerFunc { return h.ListAgentTasks }},
		} {
			replica := &queryRecordingReplica{Pool: testPool}
			h := *testHandler
			h.ReadSelector = dbreader.New(h.Queries, replica, nil)
			var runs []AgentTaskResponse
			req := withURLParam(newRequest(http.MethodGet, endpoint.path, nil), "id", endpoint.id)
			testutil.Call(t, endpoint.handler(&h), req).Want(http.StatusOK).JSON(&runs)
			if len(runs) != 1 || runs[0].ID != f.taskID || runs[0].Status != status {
				t.Fatalf("%s: runs = %+v, want only %s run %s", endpoint.path, runs, status, f.taskID)
			}
			if got, want := runs[0].SupplementCommentIDs, []string{first.ID, second.ID}; !slices.Equal(got, want) {
				t.Errorf("%s: %s run supplement_comment_ids = %v, want %v", endpoint.path, status, got, want)
			}
			if runs[0].SupplementCapability != capability || runs[0].CanSupplement != canSupplement {
				t.Errorf("%s: %s run capability %q can_supplement %v, want %q %v", endpoint.path, status,
					runs[0].SupplementCapability, runs[0].CanSupplement, capability, canSupplement)
			}
			if got := slices.Contains(replica.ran(), "ListTaskSupplementCapabilities"); got != wantCapabilityRead {
				t.Errorf("%s: %s run read capabilities = %v, want %v", endpoint.path, status, got, wantCapabilityRead)
			}
		}
	}
	check("running", protocol.DaemonCapabilityTaskSupplementV1, true, true)
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)
	check("completed", "", false, false)
}

// A replica that has not replayed an issue's deletion still lists the issue's
// runs, while the primary can no longer say which project the issue was in. A
// viewer who cannot see some project gets such a run redacted.
func TestAgentHistoryRedactsReplicaRunWhoseIssueIsGone(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	f := newPrivateProjectFixture(t)
	agentID := createHandlerTestAgent(t, "ReplicaDeletedIssueAgent", []byte("[]"))
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": handlerTestRuntimeID(t),
		"issue_id":   f.secretIssue,
		"status":     "completed",
		"result":     testutil.Raw(`'{"output":"secret result"}'::jsonb`),
	})

	// A snapshot taken before the deletion stands in for the lagging replica.
	// Its first statement fixes the snapshot.
	replica, err := testPool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatalf("begin replica snapshot: %v", err)
	}
	t.Cleanup(func() { _ = replica.Rollback(context.Background()) })
	if _, err := replica.Exec(ctx, "SELECT 1"); err != nil {
		t.Fatalf("fix replica snapshot: %v", err)
	}
	if _, err := testPool.Exec(ctx, testutil.DeleteIssueByID, f.secretIssue); err != nil {
		t.Fatalf("delete issue on primary: %v", err)
	}

	h := *testHandler
	h.ReadSelector = dbreader.New(h.Queries, replica, nil)
	req := withURLParam(asUser(newRequest(http.MethodGet, "/api/agents/"+agentID+"/tasks", nil), f.outsider), "id", agentID)
	var runs []AgentTaskResponse
	testutil.Call(t, h.ListAgentTasks, req).Want(http.StatusOK).JSON(&runs)
	i := slices.IndexFunc(runs, func(run AgentTaskResponse) bool { return run.ID == taskID })
	if i < 0 {
		t.Fatalf("run %s missing from the replica's history of %d runs", taskID, len(runs))
	}
	if !runs[i].Restricted || runs[i].Result != nil || runs[i].IssueID != "" {
		t.Fatalf("run = restricted %v result %v issue %q; want a redacted run", runs[i].Restricted, runs[i].Result, runs[i].IssueID)
	}
}

// A replica that has not replayed a run's end still offers the composer that
// run as steerable. Adding a message re-checks the run on primary, so the
// stale offer cannot bind a message to the ended run.
func TestReplicaSteerableRunIsRecheckedOnPrimary(t *testing.T) {
	f := newSupplementFixture(t, "codex", "running", true)
	ctx := context.Background()
	// A snapshot taken before the run ends stands in for the lagging replica.
	// Its first statement fixes the snapshot.
	replica, err := testPool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		t.Fatalf("begin replica snapshot: %v", err)
	}
	t.Cleanup(func() { _ = replica.Rollback(context.Background()) })
	if _, err := replica.Exec(ctx, "SELECT 1"); err != nil {
		t.Fatalf("fix replica snapshot: %v", err)
	}
	dbfx.Exec(t, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, f.taskID)

	h := *testHandler
	h.ReadSelector = dbreader.New(h.Queries, replica, nil)
	var runs []AgentTaskResponse
	req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+f.issueID+"/task-runs", nil), "id", f.issueID)
	testutil.Call(t, h.ListTasksByIssue, req).Want(http.StatusOK).JSON(&runs)
	if len(runs) != 1 || runs[0].Status != "running" || !runs[0].CanSupplement {
		t.Fatalf("replica runs = %+v, want the run still offered as steerable", runs)
	}

	res := supplementRequest(t, f, "0199a4e8-22ce-7b01-bba5-999999999999", "Too late.").Want(http.StatusConflict)
	if code := res.Map()["code"]; code != "task_supplement_turn_ended" {
		t.Fatalf("error code = %v, want task_supplement_turn_ended", code)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM task_supplement WHERE task_id = $1`, f.taskID); n != 0 {
		t.Fatalf("ended run got %d supplements, want none", n)
	}
}

// A task's full transcript reads the replica when one is configured, through
// the web and daemon readers, and still answers from primary when the replica
// is unreachable. The plugin reader stays on primary: a plugin may archive the
// transcript it fetches once on task.completed.
func TestTaskTranscriptsReadFromReplica(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	withPluginsV1Flag(t, testHandler, true)
	cleanupPluginInstallations(t)
	withCallbackTokens(t)
	installationID := installTaskReaderPlugin(t)
	taskID, _ := seedTranscript(t, "replica-transcript")
	token := taskCallbackToken(t, installationID, "")

	memberRequest := func() *http.Request {
		req := testutil.WithURLParams(testutil.JSONRequest(http.MethodGet, "/api/tasks/"+taskID+"/messages", nil), "taskId", taskID)
		req.Header.Set("X-User-ID", testUserID)
		return req.WithContext(middleware.SetMemberContext(req.Context(), testWorkspaceID, db.Member{}))
	}
	readers := []struct {
		name    string
		replica bool
		read    func(t *testing.T, h *Handler) int
	}{
		{name: "web", replica: true, read: func(t *testing.T, h *Handler) int {
			var messages []protocol.TaskMessagePayload
			testutil.Call(t, h.ListTaskMessagesByUser, memberRequest()).Want(http.StatusOK).JSON(&messages)
			return len(messages)
		}},
		{name: "daemon", replica: true, read: func(t *testing.T, h *Handler) int {
			var messages []protocol.TaskMessagePayload
			testutil.Call(t, h.ListTaskMessages, memberRequest()).Want(http.StatusOK).JSON(&messages)
			return len(messages)
		}},
		{name: "plugin", read: func(t *testing.T, h *Handler) int {
			recorder := httptest.NewRecorder()
			h.ListPluginTaskMessages(recorder, pluginTaskMessagesRequest(token, taskID, ""))
			if recorder.Code != http.StatusOK {
				t.Fatalf("status=%d body=%s", recorder.Code, recorder.Body.String())
			}
			return len(decodeTaskMessages(t, recorder).Messages)
		}},
	}

	unreachable, err := pgxpool.New(context.Background(), "postgres://multica:multica@127.0.0.1:1/multica?sslmode=disable&connect_timeout=1")
	if err != nil {
		t.Fatalf("create unreachable pool: %v", err)
	}
	t.Cleanup(unreachable.Close)
	recording := &queryRecordingReplica{Pool: testPool}

	for _, tc := range []struct {
		name    string
		replica dbreader.ReplicaPool
		// Roles the transcript read is routed to, in order.
		roles []string
	}{
		{name: "replica", replica: recording, roles: []string{"replica"}},
		{name: "unreachable replica", replica: unreachable, roles: []string{"replica", "primary"}},
	} {
		for _, reader := range readers {
			t.Run(tc.name+"/"+reader.name, func(t *testing.T) {
				h := *testHandler
				routes := &readRouteRecorder{}
				h.ReadSelector = dbreader.New(h.Queries, tc.replica, routes)
				if n := reader.read(t, &h); n != 3 {
					t.Fatalf("transcript has %d messages, want 3", n)
				}
				var want []string
				for _, role := range tc.roles {
					if reader.replica {
						want = append(want, "task_messages/"+role)
					}
				}
				if !slices.Equal(routes.routes, want) {
					t.Fatalf("routes = %v, want %v", routes.routes, want)
				}
			})
		}
	}

	ran := recording.ran()
	if n := len(slices.DeleteFunc(ran, func(name string) bool { return name != "ListTaskMessages" })); n != 2 {
		t.Errorf("ListTaskMessages ran on the replica %d times, want once each for web and daemon", n)
	}
}
