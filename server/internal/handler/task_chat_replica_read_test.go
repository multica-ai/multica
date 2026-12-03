package handler

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// queryRecordingReplica stands in for a replica on the test database and
// records the sqlc name of every query run on it.
type queryRecordingReplica struct {
	*pgxpool.Pool
	mu    sync.Mutex
	names []string
}

func (p *queryRecordingReplica) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	p.record(sql)
	return p.Pool.Query(ctx, sql, args...)
}

func (p *queryRecordingReplica) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	p.record(sql)
	return p.Pool.QueryRow(ctx, sql, args...)
}

func (p *queryRecordingReplica) record(sql string) {
	name, ok := strings.CutPrefix(sql, "-- name: ")
	if !ok {
		return
	}
	name, _, _ = strings.Cut(name, " ")
	p.mu.Lock()
	defer p.mu.Unlock()
	p.names = append(p.names, name)
}

func (p *queryRecordingReplica) ran() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.names)
}

// The issue run history, the agent run history with its usage, and the full
// chat session list read the replica when one is configured, and still answer
// from primary when it is unreachable.
func TestTaskAndChatHistoryListsReadFromReplica(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	agentID := createHandlerTestAgent(t, "ReplicaHistoryAgent", []byte("[]"))
	issueID := dbfx.Issue(t, "replica history issue")
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": handlerTestRuntimeID(t),
		"issue_id":   issueID,
		"status":     "completed",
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
	sessionID := createHandlerTestChatSession(t, agentID)

	unreachable, err := pgxpool.New(context.Background(), "postgres://multica:multica@127.0.0.1:1/multica?sslmode=disable&connect_timeout=1")
	if err != nil {
		t.Fatalf("create unreachable pool: %v", err)
	}
	t.Cleanup(unreachable.Close)
	recording := &queryRecordingReplica{Pool: testPool}

	for _, tc := range []struct {
		name    string
		replica dbreader.ReplicaPool
	}{
		{name: "replica", replica: recording},
		{name: "unreachable replica", replica: unreachable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := *testHandler
			h.ReadSelector = dbreader.New(h.Queries, tc.replica, nil)

			var issueRuns []AgentTaskResponse
			req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+issueID+"/task-runs", nil), "id", issueID)
			testutil.Call(t, h.ListTasksByIssue, req).Want(http.StatusOK).JSON(&issueRuns)
			if len(issueRuns) != 1 || issueRuns[0].ID != taskID {
				t.Fatalf("issue runs = %+v, want only task %s", issueRuns, taskID)
			}

			var agentRuns []AgentTaskResponse
			req = withURLParam(newRequest(http.MethodGet, "/api/agents/"+agentID+"/tasks?include_usage=true", nil), "id", agentID)
			testutil.Call(t, h.ListAgentTasks, req).Want(http.StatusOK).JSON(&agentRuns)
			if len(agentRuns) != 1 || agentRuns[0].ID != taskID || len(agentRuns[0].Usage) != 1 {
				t.Fatalf("agent runs = %+v, want task %s with its one usage row", agentRuns, taskID)
			}

			var sessions []ChatSessionResponse
			req = withChatTestWorkspaceCtx(t, newRequest(http.MethodGet, "/api/chat/sessions?status=all", nil))
			testutil.Call(t, h.ListChatSessions, req).Want(http.StatusOK).JSON(&sessions)
			if !slices.ContainsFunc(sessions, func(s ChatSessionResponse) bool { return s.ID == sessionID }) {
				t.Fatalf("chat session %s missing from %d listed", sessionID, len(sessions))
			}
		})
	}

	ran := recording.ran()
	for _, name := range []string{"ListTasksByIssue", "ListAgentTasks", "ListAgentTaskUsage", "ListAllChatSessionsByCreator"} {
		if !slices.Contains(ran, name) {
			t.Errorf("%s did not run on the replica; replica ran %v", name, ran)
		}
	}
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
	if _, err := testPool.Exec(ctx, `DELETE FROM issue WHERE id = $1`, f.secretIssue); err != nil {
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
