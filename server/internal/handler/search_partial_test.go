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

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// searchTimeoutStarter runs searches on the real database, except that a
// statement which reads comments (or every statement, with all set) hits a real
// statement timeout. That aborts its transaction the way a slow search does,
// without depending on how fast the query happens to run.
type searchTimeoutStarter struct {
	txStarter
	all bool
	// timeouts holds the statement timeout each transaction asked for.
	timeouts []string
}

func (s *searchTimeoutStarter) Begin(ctx context.Context) (pgx.Tx, error) {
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
			if partial.CommentsIncomplete == nil || !*partial.CommentsIncomplete {
				t.Error("partial search did not set comments_incomplete")
			}
			if want := []string{"5000", "3000"}; !slices.Equal(starter.timeouts, want) {
				t.Errorf("statement timeouts = %v ms, want %v", starter.timeouts, want)
			}
		})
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
		{"title and description search times out too", url.Values{"q": {query}, "allow_partial": {"true"}}, true, []string{"5000", "3000"}, "search issues timed out without comments", false},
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
