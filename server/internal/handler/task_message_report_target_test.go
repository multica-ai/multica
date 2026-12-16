package handler

import (
	"context"
	"net/http"
	"regexp"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/prometheus/client_golang/prometheus"

	"github.com/multica-ai/multica/server/internal/events"
	obsmetrics "github.com/multica-ai/multica/server/internal/metrics"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// MUL-11279: every running task reports its transcript several times a
// second, and each report used to read the task, its issue, its runtime and
// its agent before writing. These tests pin the report to one read plus the
// write for issue and chat runs, and keep the rarer run kinds working through
// the general workspace resolution.

var sqlcQueryName = regexp.MustCompile(`^-- name: (\w+) `)

// queryNameSpy passes every statement through and records the sqlc query
// names in the order they ran.
type queryNameSpy struct {
	db.DBTX
	mu    sync.Mutex
	names []string
}

func (s *queryNameSpy) record(sql string) {
	if m := sqlcQueryName.FindStringSubmatch(sql); m != nil {
		s.mu.Lock()
		s.names = append(s.names, m[1])
		s.mu.Unlock()
	}
}

func (s *queryNameSpy) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	s.record(sql)
	return s.DBTX.Exec(ctx, sql, args...)
}

func (s *queryNameSpy) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	s.record(sql)
	return s.DBTX.Query(ctx, sql, args...)
}

func (s *queryNameSpy) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	s.record(sql)
	return s.DBTX.QueryRow(ctx, sql, args...)
}

func (s *queryNameSpy) take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	names := s.names
	s.names = nil
	return names
}

// handlerOn is testHandler with every query, the task service's included,
// going through pool.
func handlerOn(pool db.DBTX) *Handler {
	h := *testHandler
	h.Queries = db.New(pool)
	h.TaskService = &service.TaskService{Queries: h.Queries}
	return &h
}

func reportOne(t *testing.T, h *Handler, taskID string) *testutil.Response {
	t.Helper()
	return testutil.Call(t, h.ReportTaskMessages, batchMessagesRequest(t, taskID, []any{
		map[string]any{"seq": 1, "type": "text", "content": "hello"},
	}))
}

func TestReportTaskMessagesReadsOnceBeforeWriting(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	// A daemon token, as real daemons report: a member credential adds a
	// membership read whenever the membership cache is cold.
	daemonID := "report-target-" + uuid.NewString()
	runtimeID := dbfx.Runtime(t, "report target runtime", testutil.Cols{"daemon_id": daemonID})
	agentID := dbfx.Agent(t, "report target agent", runtimeID)
	issueID := dbfx.Issue(t, "report target issue")
	chatID := dbfx.ChatSession(t, agentID)

	for _, tc := range []struct{ name, column, id string }{
		{"issue", "issue_id", issueID},
		{"chat", "chat_session_id", chatID},
	} {
		t.Run(tc.name, func(t *testing.T) {
			taskID := dbfx.Task(t, agentID, testutil.Cols{
				"runtime_id": runtimeID, "status": "running", "started_at": testutil.Raw("now()"), tc.column: tc.id,
			})
			spy := &queryNameSpy{DBTX: testPool}
			h := handlerOn(spy)
			h.Metrics = obsmetrics.NewBusinessMetrics()

			req := newDaemonTokenRequest(http.MethodPost, "/api/daemon/tasks/"+taskID+"/messages", map[string]any{
				"messages": []any{
					map[string]any{"seq": 1, "type": "text", "content": "one"},
					map[string]any{"seq": 2, "type": "text", "content": "two"},
				},
			}, testWorkspaceID, daemonID)
			req = testutil.WithURLParams(req, "taskId", taskID)
			req = req.WithContext(middleware.SetClientMetadata(req.Context(), "daemon", "v0.16.2", "macos"))
			testutil.Call(t, h.ReportTaskMessages, req).Want(http.StatusOK)

			got := spy.take()
			want := []string{"GetTaskMessageReportTarget", "CreateTaskMessages"}
			if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
				t.Fatalf("queries = %v, want %v", got, want)
			}
			var rows int
			dbfx.QueryRow(t, `SELECT count(*) FROM task_message WHERE task_id = $1`, taskID).Scan(&rows)
			if rows != 2 {
				t.Fatalf("persisted %d rows, want 2", rows)
			}
			if count, sum := batchRowsObserved(t, h.Metrics, "0.16"); count != 1 || sum != 2 {
				t.Fatalf("batch rows for daemon 0.16: count=%d sum=%v, want one batch of 2", count, sum)
			}
		})
	}
}

// A batch's realtime events carry the issue's project as that request read
// it, so the private project audience follows a move from the next batch on,
// whichever replica handled the move (MUL-11337). A chat run states nothing.
func TestReportTaskMessagesStatesIssueProject(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := handlerTestRuntimeID(t)
	agentID := dbfx.Agent(t, "report project agent", runtimeID)
	issueID := dbfx.Issue(t, "report project issue")
	projectID := dbfx.Project(t, "report project")
	running := func(column, id string) string {
		return dbfx.Task(t, agentID, testutil.Cols{
			"runtime_id": runtimeID, "status": "running", "started_at": testutil.Raw("now()"), column: id,
		})
	}
	issueTask := running("issue_id", issueID)
	chatTask := running("chat_session_id", dbfx.ChatSession(t, agentID))

	h := *testHandler
	h.Bus = events.New()
	var published []events.Event
	h.Bus.Subscribe(protocol.EventTaskMessage, func(e events.Event) { published = append(published, e) })
	report := func(taskID string, seq int) events.Event {
		t.Helper()
		published = nil
		testutil.Call(t, h.ReportTaskMessages, batchMessagesRequest(t, taskID, []any{
			map[string]any{"seq": seq, "type": "text", "content": "x"},
		})).Want(http.StatusOK)
		if len(published) != 1 {
			t.Fatalf("published %d task:message events, want 1", len(published))
		}
		return published[0]
	}

	if e := report(issueTask, 1); !e.IssueProjectKnown || e.IssueProjectID != "" {
		t.Fatalf("issue in no project: known=%v project=%q, want known and empty", e.IssueProjectKnown, e.IssueProjectID)
	}
	dbfx.Exec(t, "UPDATE issue SET project_id = $1 WHERE id = $2", projectID, issueID)
	if e := report(issueTask, 2); !e.IssueProjectKnown || e.IssueProjectID != projectID {
		t.Fatalf("after the move: known=%v project=%q, want %q", e.IssueProjectKnown, e.IssueProjectID, projectID)
	}
	if e := report(chatTask, 1); e.IssueProjectKnown || e.IssueProjectID != "" {
		t.Fatalf("chat run: known=%v project=%q, want nothing stated", e.IssueProjectKnown, e.IssueProjectID)
	}
}

// batchRowsObserved reads the task message batch histogram for one daemon
// version.
func batchRowsObserved(t *testing.T, m *obsmetrics.BusinessMetrics, version string) (uint64, float64) {
	t.Helper()
	registry := prometheus.NewRegistry()
	registry.MustRegister(m.Collectors()...)
	families, err := registry.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	for _, family := range families {
		if family.GetName() != "multica_task_message_batch_rows" {
			continue
		}
		for _, metric := range family.Metric {
			for _, label := range metric.Label {
				if label.GetName() == "daemon_version" && label.GetValue() == version {
					return metric.GetHistogram().GetSampleCount(), metric.GetHistogram().GetSampleSum()
				}
			}
		}
	}
	return 0, 0
}

// Runs whose workspace is not on an issue or chat session still resolve it
// the general way, and a chat run whose session is gone is not found.
func TestReportTaskMessagesResolvesOtherRunKinds(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	runtimeID := handlerTestRuntimeID(t)
	agentID := dbfx.Agent(t, "report fallback agent", runtimeID)
	apID := dbfx.Insert(t, "autopilot", testutil.Cols{
		"workspace_id": testWorkspaceID, "title": "report fallback autopilot",
		"assignee_id": agentID, "status": "paused", "created_by_type": "member", "created_by_id": testUserID,
	})
	runID := dbfx.Insert(t, "autopilot_run", testutil.Cols{"autopilot_id": apID, "source": "manual", "status": "running"})
	running := testutil.Cols{"runtime_id": runtimeID, "status": "running", "started_at": testutil.Raw("now()")}
	with := func(extra testutil.Cols) testutil.Cols {
		cols := testutil.Cols{}
		for k, v := range running {
			cols[k] = v
		}
		for k, v := range extra {
			cols[k] = v
		}
		return cols
	}

	t.Run("autopilot run", func(t *testing.T) {
		taskID := dbfx.Task(t, agentID, with(testutil.Cols{"autopilot_run_id": runID}))
		reportOne(t, testHandler, taskID).Want(http.StatusOK)
	})
	t.Run("quick create", func(t *testing.T) {
		taskID := dbfx.Task(t, agentID, with(testutil.Cols{
			"context": `{"type":"quick_create","workspace_id":"` + testWorkspaceID + `","prompt":"x"}`,
		}))
		reportOne(t, testHandler, taskID).Want(http.StatusOK)
	})
	t.Run("chat session deleted", func(t *testing.T) {
		chatID := dbfx.ChatSession(t, agentID)
		taskID := dbfx.Task(t, agentID, with(testutil.Cols{"chat_session_id": chatID}))
		dbfx.Exec(t, "DELETE FROM chat_session WHERE id = $1", chatID)
		reportOne(t, testHandler, taskID).Want(http.StatusNotFound)
	})
	t.Run("autopilot lookup failure is not a deletion", func(t *testing.T) {
		taskID := dbfx.Task(t, agentID, with(testutil.Cols{"autopilot_run_id": runID}))
		fault := &lookupFaultPool{DBTX: testPool, query: "GetAutopilotRun"}
		reportOne(t, handlerOn(fault), taskID).Want(http.StatusInternalServerError)
		if !fault.called {
			t.Fatal("autopilot run lookup was not exercised")
		}
	})
}

// The daemon interrupts a run on `404 task not found`, so a failed read must
// answer 500 (MUL-7259).
func TestReportTaskMessagesLookupFailureIsNotADeletion(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	taskID := seedBatchTask(t, "report target fault")
	fault := &lookupFaultPool{DBTX: testPool, query: "GetTaskMessageReportTarget"}
	reportOne(t, handlerOn(fault), taskID).Want(http.StatusInternalServerError)
	if !fault.called {
		t.Fatal("report target lookup was not exercised")
	}
	var rows int
	dbfx.QueryRow(t, `SELECT count(*) FROM task_message WHERE task_id = $1`, taskID).Scan(&rows)
	if rows != 0 {
		t.Fatalf("persisted %d rows after a failed lookup", rows)
	}
}
