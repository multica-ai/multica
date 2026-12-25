package handler

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// searchTimeoutStarter runs searches on the real database, except that a
// statement which reads comments (or every statement, with all set) hits a real
// statement timeout. That aborts its transaction the way a slow search does,
// without depending on how fast the query happens to run.
type searchTimeoutStarter struct {
	txStarter
	all bool
	// beforeBegin, when set, stands in for waiting on a connection. It gets the
	// number of the transaction being started, from 1.
	beforeBegin func(ctx context.Context, n int) error
	begun       int
	// timeouts holds the statement timeout each transaction asked for.
	timeouts []string
}

func (s *searchTimeoutStarter) Begin(ctx context.Context) (pgx.Tx, error) {
	s.begun++
	if s.beforeBegin != nil {
		if err := s.beforeBegin(ctx, s.begun); err != nil {
			return nil, err
		}
	}
	tx, err := s.txStarter.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return searchTimeoutTx{Tx: tx, starter: s}, nil
}

type searchTimeoutTx struct {
	pgx.Tx
	starter *searchTimeoutStarter
}

func (tx searchTimeoutTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	if value, ok := strings.CutPrefix(sql, "SET LOCAL statement_timeout = "); ok {
		tx.starter.timeouts = append(tx.starter.timeouts, value)
	}
	return tx.Tx.Exec(ctx, sql, args...)
}

func (tx searchTimeoutTx) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if !tx.starter.all && !commentTable.MatchString(sql) {
		return tx.Tx.Query(ctx, sql, args...)
	}
	if _, err := tx.Tx.Exec(ctx, "SET LOCAL statement_timeout = 10"); err != nil {
		return nil, err
	}
	return tx.Tx.Query(ctx, "SELECT pg_sleep(30)")
}

// commentTable matches a scan of or join to the comment table, not the
// comment_matches CTE.
var commentTable = regexp.MustCompile(`(FROM|JOIN) comment\b`)

type partialSearchResponse struct {
	Issues             []SearchIssueResponse `json:"issues"`
	CommentsIncomplete *bool                 `json:"comments_incomplete"`
}

func (r partialSearchResponse) ids() []string {
	ids := make([]string, 0, len(r.Issues))
	for _, issue := range r.Issues {
		ids = append(ids, issue.ID)
	}
	slices.Sort(ids)
	return ids
}

func (r partialSearchResponse) sources() map[string]string {
	sources := make(map[string]string, len(r.Issues))
	for _, issue := range r.Issues {
		sources[issue.ID] = issue.MatchSource
	}
	return sources
}

func searchIssuesPath(params url.Values) string {
	return "/api/issues/search?" + params.Encode()
}

func TestSearchIssuesReturnsPartialResultsWhenCommentsTimeOut(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("requires DB")
	}
	token := "partial" + strings.ReplaceAll(uuid.NewString(), "-", "")
	projectID := dbfx.Project(t, "Partial search project")

	title := dbfx.Issue(t, token+" alpha in the title", testutil.Cols{"project_id": projectID})
	description := dbfx.Issue(t, "description hit", testutil.Cols{"description": "about " + token + " alpha"})
	acrossFields := dbfx.Issue(t, token+" across fields", testutil.Cols{"description": "then alpha"})
	closed := dbfx.Issue(t, token+" alpha closed", testutil.Cols{"status": "done", "project_id": projectID})
	commentOnly := dbfx.Issue(t, "comment hit", testutil.Cols{"project_id": projectID})
	dbfx.Comment(t, commentOnly, token+" alpha in a comment")
	// One term in the title and the other only in a comment.
	halfInComment := dbfx.Issue(t, token+" half in a comment")
	dbfx.Comment(t, halfInComment, "the missing alpha")
	// The field each issue is found by when comments are not searched.
	partialSources := map[string]string{
		title:         "title",
		description:   "description",
		acrossFields:  "title",
		closed:        "title",
		halfInComment: "title",
	}

	for _, tc := range []struct {
		name     string
		params   url.Values
		partial  []string
		complete []string
	}{
		{
			name:     "one term",
			params:   url.Values{"q": {token}, "include_closed": {"true"}},
			partial:  []string{title, description, acrossFields, closed, halfInComment},
			complete: []string{title, description, acrossFields, closed, halfInComment, commentOnly},
		},
		{
			name:     "several terms",
			params:   url.Values{"q": {"alpha " + token}, "include_closed": {"true"}},
			partial:  []string{title, description, acrossFields, closed},
			complete: []string{title, description, acrossFields, closed, halfInComment, commentOnly},
		},
		{
			name:     "project filter",
			params:   url.Values{"q": {"alpha " + token}, "include_closed": {"true"}, "project_id": {projectID}},
			partial:  []string{title, closed},
			complete: []string{title, closed, commentOnly},
		},
		{
			name:     "open issues only",
			params:   url.Values{"q": {"alpha " + token}},
			partial:  []string{title, description, acrossFields},
			complete: []string{title, description, acrossFields, halfInComment, commentOnly},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.params.Set("allow_partial", "true")
			req := func() *http.Request { return newRequest(http.MethodGet, searchIssuesPath(tc.params), nil) }
			slices.Sort(tc.partial)
			slices.Sort(tc.complete)

			var complete partialSearchResponse
			testutil.Call(t, testHandler.SearchIssues, req()).Want(http.StatusOK).JSON(&complete)
			if got := complete.ids(); !slices.Equal(got, tc.complete) {
				t.Errorf("complete search = %v, want %v", got, tc.complete)
			}
			if complete.CommentsIncomplete != nil {
				t.Errorf("complete search set comments_incomplete = %t, want it absent", *complete.CommentsIncomplete)
			}

			starter := &searchTimeoutStarter{txStarter: testPool}
			h := *testHandler
			h.TxStarter = starter
			var partial partialSearchResponse
			testutil.Call(t, h.SearchIssues, req()).Want(http.StatusOK).JSON(&partial)
			if got := partial.ids(); !slices.Equal(got, tc.partial) {
				t.Errorf("partial search = %v, want %v", got, tc.partial)
			}
			for id, got := range partial.sources() {
				if want := partialSources[id]; got != want {
					t.Errorf("partial search match_source of %s = %q, want %q", id, got, want)
				}
			}
			if partial.CommentsIncomplete == nil || !*partial.CommentsIncomplete {
				t.Error("partial search did not set comments_incomplete")
			}
			if want := []string{"8000", "3000"}; !slices.Equal(starter.timeouts, want) {
				t.Errorf("statement timeouts = %v ms, want %v", starter.timeouts, want)
			}
		})
	}
}

// A number hit carries no title or description match, but it must not be
// labelled as a comment match when no comment was searched.
func TestSearchIssuesPartialNumberHitIsNotACommentMatch(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("requires DB")
	}
	id := dbfx.Issue(t, "found by its number")
	var number int
	if err := testPool.QueryRow(t.Context(), "SELECT number FROM issue WHERE id = $1", id).Scan(&number); err != nil {
		t.Fatalf("read issue number: %v", err)
	}
	h := *testHandler
	h.TxStarter = &searchTimeoutStarter{txStarter: testPool}
	params := url.Values{"q": {fmt.Sprintf("otherprefix-%d", number)}, "allow_partial": {"true"}}
	var partial partialSearchResponse
	testutil.Call(t, h.SearchIssues, newRequest(http.MethodGet, searchIssuesPath(params), nil)).Want(http.StatusOK).JSON(&partial)
	if got := partial.sources()[id]; got != "title" {
		t.Errorf("match_source = %q, want %q", got, "title")
	}
}

// Both searches of a partial request run under one deadline. Without it, the
// wait for the second connection would come on top of the 11 seconds.
func TestSearchIssuesPartialSharesOneDeadline(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("requires DB")
	}
	const query = "needle-in-the-log"
	partialParams := url.Values{"q": {query}, "allow_partial": {"true"}}

	t.Run("exhausted while waiting for the second connection", func(t *testing.T) {
		logs := captureSearchLogs(t)
		var deadlines []time.Time
		starter := &searchTimeoutStarter{txStarter: testPool, beforeBegin: func(ctx context.Context, n int) error {
			deadline, ok := ctx.Deadline()
			if !ok {
				t.Errorf("search %d has no deadline", n)
			}
			deadlines = append(deadlines, deadline)
			if n == 1 {
				return nil
			}
			// The error the pool returns when the deadline passes in its queue.
			return fmt.Errorf("acquire: %w", context.DeadlineExceeded)
		}}
		h := *testHandler
		h.TxStarter = starter
		start := time.Now()
		testutil.Call(t, h.SearchIssues, newRequest(http.MethodGet, searchIssuesPath(partialParams), nil)).
			Want(http.StatusServiceUnavailable)
		end := time.Now()

		if len(deadlines) != 2 || !deadlines[0].Equal(deadlines[1]) {
			t.Fatalf("deadlines = %v, want the same one twice", deadlines)
		}
		const want = 11 * time.Second
		if deadlines[0].Before(start.Add(want)) || deadlines[0].After(end.Add(want)) {
			t.Errorf("deadline = %s after the request started, want %s", deadlines[0].Sub(start), want)
		}
		if !strings.Contains(logs.String(), `msg="search issues timed out without comments"`) {
			t.Errorf("timeout was not logged:\n%s", logs)
		}
		if strings.Contains(logs.String(), query) {
			t.Errorf("timeout log carries the query:\n%s", logs)
		}
	})

	t.Run("client leaves while waiting for the second connection", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		h := *testHandler
		h.TxStarter = &searchTimeoutStarter{txStarter: testPool, beforeBegin: func(ctx context.Context, n int) error {
			if n == 1 {
				return nil
			}
			cancel()
			<-ctx.Done()
			return fmt.Errorf("acquire: %w", ctx.Err())
		}}
		testutil.Call(t, h.SearchIssues, newRequest(http.MethodGet, searchIssuesPath(partialParams), nil).WithContext(ctx)).
			Want(middleware.StatusClientClosedRequest)
	})

	t.Run("callers that did not opt in get none", func(t *testing.T) {
		h := *testHandler
		h.TxStarter = &searchTimeoutStarter{txStarter: testPool, beforeBegin: func(ctx context.Context, n int) error {
			if deadline, ok := ctx.Deadline(); ok {
				t.Errorf("search %d has deadline %s, want none", n, deadline)
			}
			return nil
		}}
		testutil.Call(t, h.SearchIssues, newRequest(http.MethodGet, searchIssuesPath(url.Values{"q": {query}}), nil)).
			Want(http.StatusServiceUnavailable)
	})
}

func TestSearchStatementTimeoutStaysWithinDeadline(t *testing.T) {
	if got := searchStatementTimeoutMs(context.Background(), 5*time.Second); got != 5000 {
		t.Errorf("without a deadline = %d ms, want 5000", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if got := searchStatementTimeoutMs(ctx, 5*time.Second); got != 5000 {
		t.Errorf("with time to spare = %d ms, want 5000", got)
	}
	if got := searchStatementTimeoutMs(ctx, time.Hour); got <= 0 || got > 60_000 {
		t.Errorf("with less time left = %d ms, want at most the 60000 that remain", got)
	}
	expired, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	// 0 would mean no timeout at all.
	if got := searchStatementTimeoutMs(expired, 5*time.Second); got != 1 {
		t.Errorf("after the deadline = %d ms, want 1", got)
	}
}

func TestSearchIssuesTimeoutStays503(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("requires DB")
	}
	const query = "needle-in-the-log"
	for _, tc := range []struct {
		name     string
		params   url.Values
		all      bool
		timeouts []string
		log      string
		logQuery bool
	}{
		{"caller did not opt in", url.Values{"q": {query}}, false, []string{"8000"}, "search issues timed out", true},
		{"later page", url.Values{"q": {query}, "allow_partial": {"true"}, "offset": {"20"}}, false, []string{"8000"}, "search issues timed out", true},
		{"digits only", url.Values{"q": {"987654"}, "allow_partial": {"true"}}, true, []string{"8000"}, "search issues timed out", false},
		{"title and description search times out too", url.Values{"q": {query}, "allow_partial": {"true"}}, true, []string{"8000", "3000"}, "search issues timed out without comments", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			logs := captureSearchLogs(t)
			starter := &searchTimeoutStarter{txStarter: testPool, all: tc.all}
			h := *testHandler
			h.TxStarter = starter
			testutil.Call(t, h.SearchIssues, newRequest(http.MethodGet, searchIssuesPath(tc.params), nil)).
				Want(http.StatusServiceUnavailable)
			if !slices.Equal(starter.timeouts, tc.timeouts) {
				t.Errorf("statement timeouts = %v ms, want %v", starter.timeouts, tc.timeouts)
			}
			if !strings.Contains(logs.String(), fmt.Sprintf("msg=%q", tc.log)) {
				t.Errorf("missing log %q in:\n%s", tc.log, logs)
			}
			if got := strings.Contains(logs.String(), query); got != tc.logQuery {
				t.Errorf("query in log = %t, want %t:\n%s", got, tc.logQuery, logs)
			}
		})
	}
}

func TestSearchIssuesPartialResultsLogOmitsQuery(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("requires DB")
	}
	logs := captureSearchLogs(t)
	h := *testHandler
	h.TxStarter = &searchTimeoutStarter{txStarter: testPool}
	params := url.Values{"q": {"needle-in-the-log"}, "allow_partial": {"true"}}
	testutil.Call(t, h.SearchIssues, newRequest(http.MethodGet, searchIssuesPath(params), nil)).Want(http.StatusOK)
	if !strings.Contains(logs.String(), `msg="search issues returned partial results"`) {
		t.Errorf("partial results were not logged:\n%s", logs)
	}
	if strings.Contains(logs.String(), "needle-in-the-log") {
		t.Errorf("partial results log carries the query:\n%s", logs)
	}
}

func captureSearchLogs(t *testing.T) *bytes.Buffer {
	t.Helper()
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &logs
}
