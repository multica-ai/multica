package handler

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// roundTripSpy records every database round trip by sqlc query name. A pgx
// batch is one round trip and is recorded as its statements joined by "+".
type roundTripSpy struct {
	pool  *pgxpool.Pool
	mu    sync.Mutex
	trips []string
}

func (s *roundTripSpy) record(names ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.trips = append(s.trips, strings.Join(names, "+"))
}

func sqlcName(sql string) string {
	if m := sqlcQueryName.FindStringSubmatch(sql); m != nil {
		return m[1]
	}
	return sql
}

func (s *roundTripSpy) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	s.record(sqlcName(sql))
	return s.pool.Exec(ctx, sql, args...)
}

func (s *roundTripSpy) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	s.record(sqlcName(sql))
	return s.pool.Query(ctx, sql, args...)
}

func (s *roundTripSpy) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	s.record(sqlcName(sql))
	return s.pool.QueryRow(ctx, sql, args...)
}

func (s *roundTripSpy) SendBatch(ctx context.Context, b *pgx.Batch) pgx.BatchResults {
	names := make([]string, len(b.QueuedQueries))
	for i, qq := range b.QueuedQueries {
		names[i] = sqlcName(qq.SQL)
	}
	s.record(names...)
	return s.pool.SendBatch(ctx, b)
}

func (s *roundTripSpy) take() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	trips := s.trips
	s.trips = nil
	return trips
}

// getIssueThroughMiddleware serves GET /api/issues/{ref} the way the router
// does: Auth for a task token, then the workspace member middleware, with
// every query going through q.
func getIssueThroughMiddleware(t *testing.T, h *Handler, q *db.Queries, ref, token string) *testutil.Response {
	t.Helper()
	serve := middleware.RequireWorkspaceMember(q)(http.HandlerFunc(h.GetIssue))
	req := testutil.WithHeaders(testutil.JSONRequest(http.MethodGet, "/api/issues/"+ref, nil), "X-Workspace-ID", testWorkspaceID)
	req = testutil.WithURLParams(req, "id", ref)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
		return testutil.Call(t, middleware.Auth(q, nil, nil)(serve).ServeHTTP, req)
	}
	// A cached PAT or a session reaches the workspace middleware without a
	// database read.
	req.Header.Set("X-User-ID", testUserID)
	return testutil.Call(t, serve.ServeHTTP, req)
}

// MUL-11329: GET /api/issues/{id} is the most read detail endpoint. It read
// the caller's hidden projects and the workspace row two or three times each
// and sent six independent reads one after another, 12 round trips for a plain
// issue. These cases pin each request shape's round trips, the workspace
// membership check included.
func TestGetIssueRoundTrips(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	const (
		member   = "GetMemberByUserAndWorkspace"
		issue    = "GetIssueInWorkspace"
		hidden   = "ListHiddenProjectIDsForUser"
		private  = "ListPrivateProjectIDs"
		prefix   = "GetWorkspace"
		token    = "GetTaskTokenByHash"
		statuses = "ListIssueStatusEntries"
		detail   = "GetIssueSourceContextByIssue+ListIssueBlockersForIssue+ListIssueDependents+ListLabelsForIssues+ListIssueReactions+ListAttachmentsByIssue"
	)

	plain := dbfx.Issue(t, "round trips plain")
	var number int
	dbfx.QueryRow(t, `SELECT number FROM issue WHERE id = $1`, plain).Scan(&number)
	runtimeID := dbfx.Runtime(t, "round trips runtime")
	agentID := dbfx.Agent(t, "round trips agent", runtimeID)
	taskID := dbfx.Task(t, agentID, testutil.Cols{
		"runtime_id": runtimeID, "issue_id": plain, "status": "running",
		"originator_user_id": testUserID, "accountable_user_id": testUserID,
	})
	taskToken := inboxTaskCredential(t, taskID, agentID, testWorkspaceID, testUserID)

	trips := func(t *testing.T, ref, token string, want ...string) []string {
		t.Helper()
		spy := &roundTripSpy{pool: testPool}
		h := *testHandler
		h.Queries = db.New(spy)
		getIssueThroughMiddleware(t, &h, h.Queries, ref, token).Want(http.StatusOK)
		got := spy.take()
		if strings.Join(got, " ") != strings.Join(want, " ") {
			t.Fatalf("round trips (%d):\n  got  %v\n  want %v", len(got), got, want)
		}
		return got
	}
	check := func(t *testing.T, ref, token string, want ...string) {
		t.Helper()
		if got := trips(t, ref, token, want...); len(got) > 6 {
			t.Fatalf("%d round trips, want at most 6", len(got))
		}
	}

	t.Run("member by id", func(t *testing.T) {
		check(t, plain, "", member, issue, hidden, prefix, detail)
	})
	t.Run("member by key", func(t *testing.T) {
		// The workspace read that checks the key's prefix also renders it.
		check(t, "HAN-"+strconv.Itoa(number), "", member, prefix, "GetIssueByNumber", hidden, detail)
	})
	t.Run("task token", func(t *testing.T) {
		check(t, plain, taskToken, token, member, issue, private, prefix, detail)
	})
	t.Run("custom status", func(t *testing.T) {
		createTestCustomStatus(t, "round_trips_custom", "started")
		custom := dbfx.Issue(t, "round trips custom", testutil.Cols{"status": "round_trips_custom"})
		check(t, custom, "", member, issue, hidden, prefix, detail, statuses)
	})
	t.Run("private project", func(t *testing.T) {
		projectID := dbfx.Project(t, "round trips private", testutil.Cols{"visibility": projectaccess.VisibilityPrivate})
		addProjectMemberRow(t, projectID, testUserID)
		secret := dbfx.Issue(t, "round trips secret", testutil.Cols{"project_id": projectID})
		// The issue loader's visibility check reads the hidden projects; the
		// rest of the request reuses them.
		check(t, secret, "", member, issue, hidden, prefix, detail)

		// A run's hidden projects take their own chain of reads once the
		// workspace has a private project. It is read once per request now,
		// not once per step (three times for this issue before).
		runHidden := []string{private, "GetAgentTask", "GetAgent", private, member, hidden}
		trips(t, secret, taskToken, append(append([]string{token, member, issue}, runHidden...), prefix, detail)...)
	})
}
