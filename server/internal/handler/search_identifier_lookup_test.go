package handler

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const (
	queryIssueByNumber = "-- name: GetIssueByNumber :one"
	textSearchMarker   = "issue_matches AS"
	commentScanMarker  = "lowered_comment"
)

// searchSQLRecorder records every statement a handler sends to PostgreSQL.
type searchSQLRecorder struct {
	mu  sync.Mutex
	sql []string
}

func (r *searchSQLRecorder) TraceQueryStart(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryStartData) context.Context {
	r.mu.Lock()
	r.sql = append(r.sql, data.SQL)
	r.mu.Unlock()
	return ctx
}

func (r *searchSQLRecorder) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

func (r *searchSQLRecorder) reset() {
	r.mu.Lock()
	r.sql = nil
	r.mu.Unlock()
}

// count returns how many recorded statements contain marker.
func (r *searchSQLRecorder) count(marker string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, sql := range r.sql {
		if strings.Contains(sql, marker) {
			n++
		}
	}
	return n
}

// textSearchSQL returns the recorded text-search statement, or "".
func (r *searchSQLRecorder) textSearchSQL() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, sql := range r.sql {
		if strings.Contains(sql, textSearchMarker) {
			return sql
		}
	}
	return ""
}

// newRecordingSearchHandler returns a handler whose primary and search
// transactions both run on a pool that records every statement.
func newRecordingSearchHandler(t *testing.T) (*Handler, *searchSQLRecorder) {
	t.Helper()
	if testHandler == nil {
		t.Skip("database not available")
	}
	recorder := &searchSQLRecorder{}
	config := testPool.Config()
	config.ConnConfig.Tracer = recorder
	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	h := New(db.New(pool), pool, testHandler.Hub, testHandler.Bus, testHandler.EmailService,
		nil, nil, analytics.NoopClient{}, Config{})
	return h, recorder
}

func searchResultIDs(issues []SearchIssueResponse) []string {
	var ids []string
	for _, issue := range issues {
		ids = append(ids, issue.ID)
	}
	return ids
}

func TestIssueSearch_IdentifierPointLookup(t *testing.T) {
	h, recorder := newRecordingSearchHandler(t)
	workspaceID := dbfx.Workspace(t, "Identifier lookup", "identifier-lookup-"+uuid.NewString(), testutil.Cols{"issue_prefix": "PL"})
	dbfx.Member(t, workspaceID, testUserID, "owner")
	projectID := dbfx.Project(t, "Lookup project", testutil.Cols{"workspace_id": workspaceID})
	otherProjectID := dbfx.Project(t, "Other lookup project", testutil.Cols{"workspace_id": workspaceID})
	targetID := dbfx.Issue(t, "Lookup target", testutil.Cols{
		"workspace_id": workspaceID, "number": 7, "project_id": projectID,
	})
	closedID := dbfx.Issue(t, "Finished work", testutil.Cols{
		"workspace_id": workspaceID, "number": 8, "status": "done",
	})
	// Text matches for PL-7 that a point lookup must not return.
	mentionID := dbfx.Issue(t, "Notes about PL-7 and ZZ-7", testutil.Cols{"workspace_id": workspaceID})
	dbfx.Comment(t, mentionID, "Blocked on PL-7", testutil.Cols{"workspace_id": workspaceID})

	for _, tc := range []struct {
		name   string
		query  string
		params string
		want   []string
		lookup bool
	}{
		{name: "identifier", query: "PL-7", want: []string{targetID}, lookup: true},
		{name: "case and spaces", query: "  pl-7 ", want: []string{targetID}, lookup: true},
		{name: "second page", query: "PL-7", params: "&offset=1", lookup: true},
		{name: "missing number", query: "PL-404", lookup: true},
		{name: "closed excluded", query: "PL-8", lookup: true},
		{name: "closed included", query: "PL-8", params: "&include_closed=true", want: []string{closedID}, lookup: true},
		{name: "matching project", query: "PL-7", params: "&project_id=" + projectID, want: []string{targetID}, lookup: true},
		{name: "other project", query: "PL-7", params: "&project_id=" + otherProjectID, lookup: true},
		// Another prefix may be text in a title, so it keeps the text search,
		// where its number still ranks this workspace's #7 first.
		{name: "foreign prefix", query: "ZZ-7", want: []string{targetID, mentionID}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder.reset()
			req := newRequest(http.MethodGet, "/api/issues/search?q="+url.QueryEscape(tc.query)+tc.params, nil)
			req.Header.Set("X-Workspace-ID", workspaceID)
			var response struct {
				Issues []SearchIssueResponse `json:"issues"`
			}
			testutil.Call(t, h.SearchIssues, req).Want(http.StatusOK).JSON(&response)

			if got := searchResultIDs(response.Issues); fmt.Sprint(got) != fmt.Sprint(tc.want) {
				t.Fatalf("search %q%s = %v, want %v", tc.query, tc.params, got, tc.want)
			}
			for _, issue := range response.Issues {
				if tc.lookup && issue.MatchSource != "title" {
					t.Errorf("identifier hit match_source = %q, want title", issue.MatchSource)
				}
			}

			lookups := 0
			if tc.lookup && tc.params != "&offset=1" {
				lookups = 1
			}
			if got := recorder.count(queryIssueByNumber); got != lookups {
				t.Errorf("number lookups = %d, want %d", got, lookups)
			}
			if got := recorder.textSearchSQL() != ""; got == tc.lookup {
				t.Errorf("text search ran = %t, want %t", got, !tc.lookup)
			}
		})
	}
}

func TestIssueSearch_IdentifierPointLookupHidesPrivateProjects(t *testing.T) {
	f := newPrivateProjectFixture(t)
	var identifier string
	if err := testPool.QueryRow(context.Background(), `
		SELECT w.issue_prefix || '-' || i.number
		FROM issue i JOIN workspace w ON w.id = i.workspace_id
		WHERE i.id = $1
	`, f.secretIssue).Scan(&identifier); err != nil {
		t.Fatalf("load secret identifier: %v", err)
	}

	for _, tc := range []struct {
		userID string
		want   []string
	}{
		{f.insider, []string{f.secretIssue}},
		{f.outsider, nil},
		{f.outsideAdmin, nil},
	} {
		req := asUser(newRequest(http.MethodGet, "/api/issues/search?include_closed=true&q="+url.QueryEscape(identifier), nil), tc.userID)
		var response struct {
			Issues []SearchIssueResponse `json:"issues"`
		}
		testutil.Call(t, testHandler.SearchIssues, req).Want(http.StatusOK).JSON(&response)
		if got := searchResultIDs(response.Issues); fmt.Sprint(got) != fmt.Sprint(tc.want) {
			t.Fatalf("search %q as %s = %v, want %v", identifier, tc.userID, got, tc.want)
		}
	}
}

func TestIssueSearch_DigitsOnlySkipsComments(t *testing.T) {
	h, recorder := newRecordingSearchHandler(t)
	workspaceID := dbfx.Workspace(t, "Digits search", "digits-search-"+uuid.NewString(), testutil.Cols{"issue_prefix": "DG"})
	dbfx.Member(t, workspaceID, testUserID, "owner")
	numberID := dbfx.Issue(t, "Numbered issue", testutil.Cols{"workspace_id": workspaceID, "number": 4242})
	titleID := dbfx.Issue(t, "Port 4242 conflicts", testutil.Cols{"workspace_id": workspaceID})
	descriptionID := dbfx.Issue(t, "Startup failure", testutil.Cols{
		"workspace_id": workspaceID, "description": "listening on 4242",
	})
	commentID := dbfx.Issue(t, "Unrelated", testutil.Cols{"workspace_id": workspaceID})
	dbfx.Comment(t, commentID, "Also seen on DG-4242", testutil.Cols{"workspace_id": workspaceID})

	search := func(query string) []string {
		t.Helper()
		recorder.reset()
		req := newRequest(http.MethodGet, "/api/issues/search?include_closed=true&q="+url.QueryEscape(query), nil)
		req.Header.Set("X-Workspace-ID", workspaceID)
		var response struct {
			Issues []SearchIssueResponse `json:"issues"`
		}
		testutil.Call(t, h.SearchIssues, req).Want(http.StatusOK).JSON(&response)
		return searchResultIDs(response.Issues)
	}

	// The number match ranks first, then title before description; the
	// comment-only match is gone.
	if got, want := search("4242"), []string{numberID, titleID, descriptionID}; fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("digits search = %v, want %v", got, want)
	}
	sql := recorder.textSearchSQL()
	if sql == "" || strings.Contains(sql, commentScanMarker) {
		t.Fatalf("digits search should run the text search without a comment scan:\n%s", sql)
	}

	// Any other text still matches comments.
	if got := search("dg-4242 also"); fmt.Sprint(got) != fmt.Sprint([]string{commentID}) {
		t.Fatalf("text search = %v, want comment match %s", got, commentID)
	}
	if !strings.Contains(recorder.textSearchSQL(), commentScanMarker) {
		t.Fatal("non-digit search should scan comments")
	}
}
