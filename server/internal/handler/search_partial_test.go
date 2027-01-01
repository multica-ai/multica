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
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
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
	configureSearchTimeoutForTest(t, "")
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

// searchLookups passes the queries around a search through to the database. It
// reports each one to before, whose error stands in for the query's result.
type searchLookups struct {
	db.DBTX
	before func(ctx context.Context, query string) error
}

var queryName = regexp.MustCompile(`^-- name: (\w+)`)

func (l searchLookups) report(ctx context.Context, sql string) error {
	name := sql
	if match := queryName.FindStringSubmatch(sql); match != nil {
		name = match[1]
	}
	return l.before(ctx, name)
}

func (l searchLookups) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	if err := l.report(ctx, sql); err != nil {
		return nil, err
	}
	return l.DBTX.Query(ctx, sql, args...)
}

func (l searchLookups) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if err := l.report(ctx, sql); err != nil {
		return errRow{err}
	}
	return l.DBTX.QueryRow(ctx, sql, args...)
}

// partialSearchHandler returns a handler whose comment searches time out. before
// sees every database access of a request: a lookup by its query name, and the
// connections of the searches as "search 1" and "search 2".
func partialSearchHandler(before func(ctx context.Context, access string) error) *Handler {
	h := *testHandler
	h.Queries = db.New(searchLookups{DBTX: testPool, before: before})
	h.ReadSelector = dbreader.NewPrimaryOnly(h.Queries)
	h.TxStarter = &searchTimeoutStarter{txStarter: testPool, beforeBegin: func(ctx context.Context, n int) error {
		return before(ctx, fmt.Sprintf("search %d", n))
	}}
	return &h
}

// partialSearchAccesses are the database accesses of a partial search that
// finds one issue, up to repeats.
var partialSearchAccesses = []string{
	"ListIssueStatusKeysByCategories",
	"ListPrivateProjectIDs",
	"GetWorkspace",
	"search 1",
	"search 2",
	"ListIssueBlockersForIssue",
}

// Every database access of a partial request runs under one deadline. An access
// without it could hold the response past the configured deadline.
func TestSearchIssuesPartialRequestHasOneDeadline(t *testing.T) {
	configureSearchTimeoutForTest(t, "")
	if testHandler == nil || testPool == nil {
		t.Skip("requires DB")
	}
	token := "deadline" + strings.ReplaceAll(uuid.NewString(), "-", "")
	dbfx.Issue(t, token)

	t.Run("partial results accepted", func(t *testing.T) {
		seen := map[string]bool{}
		var shared time.Time
		h := partialSearchHandler(func(ctx context.Context, access string) error {
			seen[access] = true
			deadline, ok := ctx.Deadline()
			if !ok {
				t.Errorf("%s has no deadline", access)
				return nil
			}
			if shared.IsZero() {
				shared = deadline
			}
			if !deadline.Equal(shared) {
				t.Errorf("%s has deadline %s, want the shared %s", access, deadline, shared)
			}
			return nil
		})
		params := url.Values{"q": {token}, "allow_partial": {"true"}}
		start := time.Now()
		var partial partialSearchResponse
		testutil.Call(t, h.SearchIssues, newRequest(http.MethodGet, searchIssuesPath(params), nil)).Want(http.StatusOK).JSON(&partial)
		end := time.Now()

		if len(partial.Issues) != 1 || partial.CommentsIncomplete == nil {
			t.Fatalf("got %d issues, comments_incomplete set = %t, want one partial result", len(partial.Issues), partial.CommentsIncomplete != nil)
		}
		const want = 11 * time.Second
		if shared.Before(start.Add(want)) || shared.After(end.Add(want)) {
			t.Errorf("deadline = %s after the request started, want %s", shared.Sub(start), want)
		}
		for _, access := range partialSearchAccesses {
			if !seen[access] {
				t.Errorf("%s was not observed, saw %v", access, seen)
			}
		}
	})

	t.Run("configured budget", func(t *testing.T) {
		configureSearchTimeoutForTest(t, "20")
		var shared time.Time
		h := partialSearchHandler(func(ctx context.Context, _ string) error {
			deadline, ok := ctx.Deadline()
			if !ok {
				t.Fatal("missing partial request deadline")
			}
			if shared.IsZero() {
				shared = deadline
			}
			if !deadline.Equal(shared) {
				t.Fatal("partial searches have different deadlines")
			}
			return nil
		})
		start := time.Now()
		params := url.Values{"q": {token}, "allow_partial": {"true"}}
		var partial partialSearchResponse
		testutil.Call(t, h.SearchIssues, newRequest(http.MethodGet, searchIssuesPath(params), nil)).Want(http.StatusOK).JSON(&partial)
		end := time.Now()
		if shared.Before(start.Add(23*time.Second)) || shared.After(end.Add(23*time.Second)) {
			t.Fatalf("partial request deadline = %s after start, want 23s", shared.Sub(start))
		}
		if partial.CommentsIncomplete == nil || !*partial.CommentsIncomplete {
			t.Fatal("expected partial results after the full search timed out")
		}
		timeouts := h.TxStarter.(*searchTimeoutStarter).timeouts
		if len(timeouts) != 2 || timeouts[0] != "20000" || timeouts[1] != "3000" {
			t.Fatalf("statement timeouts = %v, want [20000 3000]", timeouts)
		}
	})

	t.Run("caller did not opt in", func(t *testing.T) {
		h := partialSearchHandler(func(ctx context.Context, access string) error {
			if deadline, ok := ctx.Deadline(); ok {
				t.Errorf("%s has deadline %s, want none", access, deadline)
			}
			return nil
		})
		h.TxStarter = testPool
		var complete partialSearchResponse
		testutil.Call(t, h.SearchIssues, newRequest(http.MethodGet, searchIssuesPath(url.Values{"q": {token}}), nil)).Want(http.StatusOK).JSON(&complete)
		if len(complete.Issues) != 1 {
			t.Fatalf("got %d issues, want 1", len(complete.Issues))
		}
	})
}

// expiringContext reaches its deadline when expire is called, so a test can run
// out of time at an exact point instead of racing a clock.
type expiringContext struct {
	context.Context
	done chan struct{}
}

func newExpiringContext(parent context.Context) (ctx expiringContext, expire func()) {
	ctx = expiringContext{Context: parent, done: make(chan struct{})}
	return ctx, sync.OnceFunc(func() { close(ctx.done) })
}

func (c expiringContext) Done() <-chan struct{} { return c.done }

func (c expiringContext) Err() error {
	select {
	case <-c.done:
		return context.DeadlineExceeded
	default:
		return nil
	}
}

// Whichever access is the one that waits, running out of time is a 503 and a
// client that leaves is a 499. Neither counts as a partial result.
func TestSearchIssuesPartialStuckAccess(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("requires DB")
	}
	token := "stuck" + strings.ReplaceAll(uuid.NewString(), "-", "")
	dbfx.Issue(t, token)
	params := url.Values{"q": {token}, "allow_partial": {"true"}}

	for _, stuck := range partialSearchAccesses {
		for _, tc := range []struct {
			name    string
			context func(context.Context) (context.Context, func())
			want    int
		}{
			{"out of time", func(parent context.Context) (context.Context, func()) { return newExpiringContext(parent) }, http.StatusServiceUnavailable},
			{"client leaves", func(parent context.Context) (context.Context, func()) { return context.WithCancel(parent) }, middleware.StatusClientClosedRequest},
		} {
			t.Run(stuck+"/"+tc.name, func(t *testing.T) {
				logs := captureSearchLogs(t)
				reached := false
				requestCtx, end := tc.context(t.Context())
				defer end()
				h := partialSearchHandler(func(ctx context.Context, access string) error {
					if access != stuck {
						return nil
					}
					reached = true
					end()
					<-ctx.Done()
					return ctx.Err()
				})
				testutil.Call(t, h.SearchIssues, newRequest(http.MethodGet, searchIssuesPath(params), nil).WithContext(requestCtx)).Want(tc.want)
				if !reached {
					t.Fatalf("%s was never reached", stuck)
				}
				if strings.Contains(logs.String(), "returned partial results") {
					t.Errorf("logged a partial result:\n%s", logs)
				}
				if got, want := strings.Contains(logs.String(), "search issues timed out"), tc.want == http.StatusServiceUnavailable; got != want {
					t.Errorf("timeout logged = %t, want %t:\n%s", got, want, logs)
				}
				if strings.Contains(logs.String(), token) {
					t.Errorf("log carries the query:\n%s", logs)
				}
			})
		}
	}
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
	configureSearchTimeoutForTest(t, "")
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
