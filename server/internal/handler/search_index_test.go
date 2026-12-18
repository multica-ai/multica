package handler

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/featureflags"
	"github.com/multica-ai/multica/server/internal/projectaccess"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/featureflag"
)

// searchIndexWorkspace creates an isolated workspace so manifest and snapshot
// totals are not affected by rows other tests leave in the shared workspace.
func searchIndexWorkspace(t *testing.T, prefix string) string {
	t.Helper()
	token := fmt.Sprintf("%d", time.Now().UnixNano())
	wsID := dbfx.Workspace(t, "Search index "+token, "search-index-"+token, testutil.Cols{"issue_prefix": prefix})
	// Registered before any fixture row, so it runs after their cleanups and
	// also removes the change rows those deletes log.
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM search_index_change WHERE workspace_id = $1`, wsID)
	})
	return wsID
}

func searchIndexRequest(method, path, wsID string, body any) *http.Request {
	req := newRequest(method, path, body)
	req.Header.Set("X-Workspace-ID", wsID)
	return req
}

func searchIndexManifest(t *testing.T, wsID string) SearchIndexManifestResponse {
	t.Helper()
	return testutil.Decode[SearchIndexManifestResponse](t, testHandler.GetSearchIndexManifest,
		searchIndexRequest(http.MethodGet, "/api/search-index/manifest", wsID, nil), http.StatusOK)
}

func searchIndexChanges(t *testing.T, wsID, cursor string, limit int) SearchIndexChangesResponse {
	t.Helper()
	return testutil.Decode[SearchIndexChangesResponse](t, testHandler.ListSearchIndexChanges,
		searchIndexRequest(http.MethodPost, "/api/search-index/changes", wsID, map[string]any{"cursor": cursor, "limit": limit}),
		http.StatusOK)
}

func issueIDs(issues []SearchIndexIssue) []string {
	out := make([]string, 0, len(issues))
	for _, is := range issues {
		out = append(out, is.ID)
	}
	sort.Strings(out)
	return out
}

func commentIDs(comments []SearchIndexComment) []string {
	out := make([]string, 0, len(comments))
	for _, c := range comments {
		out = append(out, c.ID)
	}
	sort.Strings(out)
	return out
}

func sortedIDs(ids ...string) []string {
	out := append([]string(nil), ids...)
	sort.Strings(out)
	return out
}

func assertIDs(t *testing.T, label string, got, want []string) {
	t.Helper()
	if fmt.Sprint(got) != fmt.Sprint(sortedIDs(want...)) {
		t.Fatalf("%s = %v, want %v", label, got, sortedIDs(want...))
	}
}

func TestSearchIndexBootstrapThenCatchUp(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wsID := searchIndexWorkspace(t, "SIX")
	first := dbfx.Issue(t, "First indexed issue", testutil.Cols{"workspace_id": wsID, "description": "alpha body"})
	second := dbfx.Issue(t, "Second indexed issue", testutil.Cols{"workspace_id": wsID, "description": nil})
	liveComment := dbfx.Comment(t, first, "first comment", testutil.Cols{"workspace_id": wsID})
	editedComment := dbfx.Comment(t, first, "comment to edit", testutil.Cols{"workspace_id": wsID})
	dbfx.Comment(t, first, "", testutil.Cols{"workspace_id": wsID, "deleted_at": time.Now()})
	project := dbfx.Project(t, "Indexed project", testutil.Cols{"workspace_id": wsID, "description": "project body"})

	manifest := searchIndexManifest(t, wsID)
	if manifest.IssueCount != 2 || manifest.CommentCount != 2 || manifest.ProjectCount != 1 {
		t.Fatalf("manifest counts = %+v, want 2 issues, 2 live comments, 1 project", manifest)
	}
	wantBytes := int64(len("First indexed issue") + len("alpha body") + len("Second indexed issue") +
		len("first comment") + len("comment to edit") + len("Indexed project") + len("project body"))
	if manifest.TextBytes != wantBytes {
		t.Fatalf("manifest text_bytes = %d, want %d", manifest.TextBytes, wantBytes)
	}

	page := testutil.Decode[SearchIndexSnapshotResponse](t, testHandler.GetSearchIndexSnapshot,
		searchIndexRequest(http.MethodGet, "/api/search-index/snapshot?limit=1", wsID, nil), http.StatusOK)
	assertIDs(t, "first page issues", issueIDs(page.Issues), []string{first})
	assertIDs(t, "first page comments", commentIDs(page.Comments), []string{liveComment, editedComment})
	if len(page.Projects) != 1 || page.Projects[0].ID != project {
		t.Fatalf("first page projects = %+v, want %s", page.Projects, project)
	}
	if page.Done || page.NextAfterNumber != 1 {
		t.Fatalf("first page done=%v next=%d, want more after number 1", page.Done, page.NextAfterNumber)
	}
	if page.Issues[0].Identifier != "SIX-1" || page.Issues[0].SearchUpdatedAt == "" {
		t.Fatalf("issue record = %+v, want identifier SIX-1 and a precise updated_at", page.Issues[0])
	}

	page = testutil.Decode[SearchIndexSnapshotResponse](t, testHandler.GetSearchIndexSnapshot,
		searchIndexRequest(http.MethodGet, "/api/search-index/snapshot?after_number=1&limit=1", wsID, nil), http.StatusOK)
	assertIDs(t, "second page issues", issueIDs(page.Issues), []string{second})
	if len(page.Projects) != 0 {
		t.Fatalf("projects belong to the first page only, got %d", len(page.Projects))
	}
	page = testutil.Decode[SearchIndexSnapshotResponse](t, testHandler.GetSearchIndexSnapshot,
		searchIndexRequest(http.MethodGet, "/api/search-index/snapshot?after_number=2&limit=1", wsID, nil), http.StatusOK)
	if !page.Done || len(page.Issues) != 0 {
		t.Fatalf("last page = %+v, want done with no issues", page)
	}

	// Nothing was written after the manifest snapshot.
	quiet := searchIndexChanges(t, wsID, manifest.Cursor, 100)
	if len(quiet.Issues)+len(quiet.Comments)+len(quiet.Projects)+len(quiet.Deleted.Issues)+len(quiet.Deleted.Comments) != 0 || quiet.HasMore {
		t.Fatalf("changes right after the manifest = %+v, want none", quiet)
	}

	dbfx.Exec(t, `UPDATE issue SET title = 'First indexed issue renamed' WHERE id = $1`, first)
	dbfx.Exec(t, `UPDATE comment SET content = 'comment edited' WHERE id = $1`, editedComment)
	dbfx.Exec(t, `UPDATE comment SET content = '', deleted_at = now() WHERE id = $1`, liveComment)
	laterComment := dbfx.Comment(t, second, "comment on a doomed issue", testutil.Cols{"workspace_id": wsID})
	dbfx.Exec(t, `DELETE FROM issue WHERE id = $1`, second)
	third := dbfx.Issue(t, "Third indexed issue", testutil.Cols{"workspace_id": wsID})
	dbfx.Exec(t, `UPDATE project SET title = 'Indexed project renamed' WHERE id = $1`, project)

	changes := searchIndexChanges(t, wsID, quiet.Cursor, 100)
	assertIDs(t, "upserted issues", issueIDs(changes.Issues), []string{first, third})
	assertIDs(t, "upserted comments", commentIDs(changes.Comments), []string{editedComment})
	assertIDs(t, "deleted issues", sortedIDs(changes.Deleted.Issues...), []string{second})
	// The tombstone and the comment cascaded away with its issue both count as deleted.
	assertIDs(t, "deleted comments", sortedIDs(changes.Deleted.Comments...), []string{liveComment, laterComment})
	if len(changes.Projects) != 1 || changes.Projects[0].Title != "Indexed project renamed" {
		t.Fatalf("upserted projects = %+v, want the renamed project", changes.Projects)
	}
	for _, is := range changes.Issues {
		if is.ID == first && is.Title != "First indexed issue renamed" {
			t.Fatalf("upserted issue carries stale title %q", is.Title)
		}
	}

	settled := searchIndexChanges(t, wsID, changes.Cursor, 100)
	if len(settled.Issues)+len(settled.Comments)+len(settled.Deleted.Issues)+len(settled.Deleted.Comments) != 0 {
		t.Fatalf("second catch-up = %+v, want nothing new", settled)
	}
}

func TestSearchIndexChangesBatchesCommentProjects(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	f := newPrivateProjectFixture(t)
	project := dbfx.Project(t, "visible project")
	issue := dbfx.Issue(t, "visible issue", testutil.Cols{"project_id": project})
	cursor := func(user string) string {
		return testutil.Decode[SearchIndexManifestResponse](t, testHandler.GetSearchIndexManifest,
			asUser(searchIndexRequest(http.MethodGet, "/api/search-index/manifest", testWorkspaceID, nil), user), http.StatusOK).Cursor
	}
	inside, outside := cursor(f.insider), cursor(f.outsider)
	first := dbfx.Comment(t, issue, "first")
	secret := dbfx.Comment(t, f.secretIssue, "private")
	unassigned := dbfx.Comment(t, f.publicIssue, "no project")
	second := dbfx.Comment(t, issue, "second")
	removed := dbfx.Comment(t, issue, "removed")
	dbfx.Exec(t, "UPDATE comment SET deleted_at = now() WHERE id = $1", removed)

	request := func(user, since string) *http.Request {
		return asUser(searchIndexRequest(http.MethodPost, "/api/search-index/changes", testWorkspaceID,
			map[string]any{"cursor": since}), user)
	}
	for _, tc := range []struct {
		name, user, since string
		live, deleted     []string
		lookups           int
	}{
		{"hidden project", f.outsider, outside, []string{first, second, unassigned}, []string{secret, removed}, 1},
		{"all projects visible", f.insider, inside, []string{first, second, secret, unassigned}, []string{removed}, 0},
		{"no changes", f.outsider, cursor(f.outsider), nil, nil, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spy := &queryNameSpy{DBTX: testPool}
			got := testutil.Decode[SearchIndexChangesResponse](t, handlerOn(spy).ListSearchIndexChanges,
				request(tc.user, tc.since), http.StatusOK)
			assertIDs(t, "live comments", commentIDs(got.Comments), tc.live)
			assertIDs(t, "deleted comments", sortedIDs(got.Deleted.Comments...), tc.deleted)
			lookups := 0
			for _, name := range spy.take() {
				if name == "GetIssueProjectID" || name == "ListIssueProjectIDs" {
					lookups++
				}
			}
			if lookups != tc.lookups {
				t.Errorf("issue project lookups = %d, want %d", lookups, tc.lookups)
			}
		})
	}

	broken := handlerOn(failQueryDBTX{DBTX: testPool, failOn: "IssueProjectID", err: fmt.Errorf("lookup failed")})
	testutil.Call(t, broken.ListSearchIndexChanges, request(f.outsider, outside)).Want(http.StatusInternalServerError)
}

func TestSearchIndexChangesPagesThroughKeyset(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wsID := searchIndexWorkspace(t, "SIP")
	issue := dbfx.Issue(t, "Paged issue", testutil.Cols{"workspace_id": wsID})
	cursor := searchIndexManifest(t, wsID).Cursor

	var want []string
	for i := 0; i < 5; i++ {
		want = append(want, dbfx.Comment(t, issue, fmt.Sprintf("paged comment %d", i), testutil.Cols{"workspace_id": wsID}))
	}

	seen := map[string]int{}
	for pages := 0; ; pages++ {
		if pages > 5 {
			t.Fatal("catch-up did not terminate")
		}
		resp := searchIndexChanges(t, wsID, cursor, 2)
		for _, c := range resp.Comments {
			seen[c.ID]++
		}
		cursor = resp.Cursor
		if !resp.HasMore {
			break
		}
	}
	for _, id := range want {
		if seen[id] != 1 {
			t.Fatalf("comment %s delivered %d times across pages, want once (seen=%v)", id, seen[id], seen)
		}
	}
}

func TestSearchIndexChangesScopeToWorkspace(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wsID := searchIndexWorkspace(t, "SIA")
	otherWS := searchIndexWorkspace(t, "SIB")
	cursor := searchIndexManifest(t, wsID).Cursor
	dbfx.Issue(t, "Other workspace issue", testutil.Cols{"workspace_id": otherWS})

	resp := searchIndexChanges(t, wsID, cursor, 100)
	if len(resp.Issues) != 0 || len(resp.Deleted.Issues) != 0 {
		t.Fatalf("changes leaked another workspace: %+v", resp)
	}
}

// A writer that took its xid before the reader's snapshot but committed after
// it must still be delivered by the next catch-up. A watermark such as
// updated_at or the snapshot xmin alone would skip or stall on it.
func TestSearchIndexChangesDeliverLateCommits(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	wsID := searchIndexWorkspace(t, "SIL")
	issue := dbfx.Issue(t, "Late commit issue", testutil.Cols{"workspace_id": wsID})
	cursor := searchIndexManifest(t, wsID).Cursor

	slow, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin slow writer: %v", err)
	}
	defer slow.Rollback(ctx)
	var lateID string
	if err := slow.QueryRow(ctx, `
		INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, type)
		VALUES ($1, $2, 'member', $3, 'late comment', 'comment') RETURNING id
	`, issue, wsID, testUserID).Scan(&lateID); err != nil {
		t.Fatalf("insert late comment: %v", err)
	}
	t.Cleanup(func() { testPool.Exec(context.Background(), `DELETE FROM comment WHERE id = $1`, lateID) })
	early := dbfx.Comment(t, issue, "early comment", testutil.Cols{"workspace_id": wsID})

	first := searchIndexChanges(t, wsID, cursor, 100)
	assertIDs(t, "comments before the slow commit", commentIDs(first.Comments), []string{early})

	if err := slow.Commit(ctx); err != nil {
		t.Fatalf("commit slow writer: %v", err)
	}
	second := searchIndexChanges(t, wsID, first.Cursor, 100)
	assertIDs(t, "comments after the slow commit", commentIDs(second.Comments), []string{lateID})
}

// searchIndexChangesBySnapshotDefinition is the catch-up read as first
// written: every change of the workspace from the since snapshot's xmin up,
// kept when the since snapshot does not see it and the target snapshot does.
const searchIndexChangesBySnapshotDefinition = `
SELECT c.entity_type, c.entity_id::text, c.change_xid::text
FROM search_index_change c
WHERE c.workspace_id = $1
  AND c.change_xid >= pg_snapshot_xmin(($2::text)::pg_snapshot)
  AND c.change_xid < pg_snapshot_xmax(($3::text)::pg_snapshot)
  AND NOT pg_visible_in_snapshot(c.change_xid, ($2::text)::pg_snapshot)
  AND pg_visible_in_snapshot(c.change_xid, ($3::text)::pg_snapshot)
  AND (c.change_xid, c.entity_type, c.entity_id) > (($4::text)::xid8, $5::text, $6::uuid)
ORDER BY c.change_xid, c.entity_type, c.entity_id
LIMIT $7`

// ListSearchIndexChanges reads the since snapshot's xmax onward and its
// in-progress xids separately. Between real snapshots taken around open
// writers, it must return the same pages, row for row, as the plain
// definition, including pages that cross from one part into the other.
func TestSearchIndexChangesMatchSnapshotDefinition(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	wsID := searchIndexWorkspace(t, "SIQ")
	issue := dbfx.Issue(t, "Snapshot definition issue", testutil.Cols{"workspace_id": wsID})
	snapshot := func() string {
		var s string
		if err := testPool.QueryRow(ctx, `SELECT pg_current_snapshot()::text`).Scan(&s); err != nil {
			t.Fatalf("snapshot: %v", err)
		}
		return s
	}
	// openWriter starts a transaction that writes n comments and stays open.
	openWriter := func(n int) (pgx.Tx, string, []string) {
		tx, err := testPool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin writer: %v", err)
		}
		t.Cleanup(func() { tx.Rollback(context.Background()) })
		var ids []string
		for i := 0; i < n; i++ {
			var id string
			if err := tx.QueryRow(ctx, `
				INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, type)
				VALUES ($1, $2, 'member', $3, 'open writer comment', 'comment') RETURNING id
			`, issue, wsID, testUserID).Scan(&id); err != nil {
				t.Fatalf("insert open comment: %v", err)
			}
			t.Cleanup(func() { testPool.Exec(context.Background(), `DELETE FROM comment WHERE id = $1`, id) })
			ids = append(ids, id)
		}
		var xid string
		if err := tx.QueryRow(ctx, `SELECT pg_current_xact_id()::text`).Scan(&xid); err != nil {
			t.Fatalf("writer xid: %v", err)
		}
		return tx, xid, ids
	}

	snaps := []string{snapshot()}
	a, aXid, aComments := openWriter(2)
	dbfx.Comment(t, issue, "committed 1", testutil.Cols{"workspace_id": wsID})
	dbfx.Exec(t, `UPDATE issue SET title = 'Snapshot definition issue renamed' WHERE id = $1`, issue)
	snaps = append(snaps, snapshot()) // a in progress
	b, _, _ := openWriter(3)
	dbfx.Comment(t, issue, "committed 2", testutil.Cols{"workspace_id": wsID})
	snaps = append(snaps, snapshot()) // a and b in progress
	if err := a.Commit(ctx); err != nil {
		t.Fatalf("commit a: %v", err)
	}
	dbfx.Comment(t, issue, "committed 3", testutil.Cols{"workspace_id": wsID})
	snaps = append(snaps, snapshot()) // b in progress
	if err := b.Commit(ctx); err != nil {
		t.Fatalf("commit b: %v", err)
	}
	dbfx.Comment(t, issue, "committed 4", testutil.Cols{"workspace_id": wsID})
	snaps = append(snaps, snapshot())
	if !strings.Contains(","+strings.SplitN(snaps[1], ":", 3)[2]+",", ","+aXid+",") {
		t.Fatalf("snapshot %s does not list writer %s as in progress", snaps[1], aXid)
	}

	q := db.New(testPool)
	pages := func(since, target string, limit int32, fromDefinition bool) []string {
		var out []string
		after := []string{"0", "", "00000000-0000-0000-0000-000000000000"}
		for n := 0; ; n++ {
			if n > 50 {
				t.Fatal("paging did not terminate")
			}
			var page []string
			if fromDefinition {
				rows, err := testPool.Query(ctx, searchIndexChangesBySnapshotDefinition, wsID, since, target, after[0], after[1], after[2], limit)
				if err != nil {
					t.Fatalf("definition query: %v", err)
				}
				for rows.Next() {
					var typ, id, xid string
					if err := rows.Scan(&typ, &id, &xid); err != nil {
						t.Fatalf("scan definition row: %v", err)
					}
					page = append(page, xid+"/"+typ+"/"+id)
				}
				if err := rows.Err(); err != nil {
					t.Fatalf("definition rows: %v", err)
				}
			} else {
				afterID, _ := parseUUIDStrict(after[2])
				rows, err := q.ListSearchIndexChanges(ctx, db.ListSearchIndexChangesParams{
					WorkspaceID: parseUUID(wsID), SinceSnapshot: since, TargetSnapshot: target,
					AfterXid: after[0], AfterType: after[1], AfterID: afterID, PageLimit: limit,
				})
				if err != nil {
					t.Fatalf("ListSearchIndexChanges: %v", err)
				}
				for _, r := range rows {
					page = append(page, r.ChangeXid+"/"+r.EntityType+"/"+uuidToString(r.EntityID))
				}
			}
			out = append(out, strings.Join(page, " "))
			if len(page) < int(limit) {
				return out
			}
			after = strings.SplitN(page[len(page)-1], "/", 3)
		}
	}

	for i := range snaps {
		for j := i; j < len(snaps); j++ {
			for _, limit := range []int32{1, 2, 3, 100} {
				want := pages(snaps[i], snaps[j], limit, true)
				got := pages(snaps[i], snaps[j], limit, false)
				if fmt.Sprint(got) != fmt.Sprint(want) {
					t.Fatalf("since %d, target %d, limit %d:\n got  %q\n want %q", i, j, limit, got, want)
				}
			}
		}
	}
	// The writer that was open at snapshot 1 is delivered from its
	// in-progress xid once it has committed.
	delivered := strings.Join(pages(snaps[1], snaps[3], 100, false), " ")
	for _, id := range aComments {
		if !strings.Contains(delivered, aXid+"/comment/"+id) {
			t.Fatalf("comment %s of writer %s missing from %q", id, aXid, delivered)
		}
	}
}

// A catch-up seeks straight to what it returns: it neither walks the
// workspace's consumed history nor rereads the changes before the keyset
// when a page ends inside one xid's changes (a project-wide touch writes
// thousands under one xid).
func TestSearchIndexChangesSeekInsteadOfRescanning(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	wsID := searchIndexWorkspace(t, "SIH")
	// Made-up xids, read through made-up snapshots below, so the counts do
	// not depend on the database's own xids or on other tests' writers:
	// 50,000 consumed changes, then 5,000 under xid 55000 and 5,000 under
	// xid 70000.
	dbfx.Exec(t, `
		INSERT INTO search_index_change (entity_type, entity_id, workspace_id, change_xid)
		SELECT 'comment', gen_random_uuid(), $1::uuid, (1000 + g)::text::xid8 FROM generate_series(1, 50000) g
		UNION ALL
		SELECT 'comment', gen_random_uuid(), $1::uuid, x::text::xid8 FROM generate_series(1, 5000), (VALUES (55000), (70000)) v(x)
	`, wsID)
	dbfx.Exec(t, `ANALYZE search_index_change`)

	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback(ctx)
	for _, stmt := range []string{"SET LOCAL enable_seqscan = off", "SET LOCAL enable_bitmapscan = off"} {
		if _, err := tx.Exec(ctx, stmt); err != nil {
			t.Fatalf("%s: %v", stmt, err)
		}
	}
	// Every page this backend has read of the table and its indexes.
	blocks := func() int64 {
		var n int64
		if err := tx.QueryRow(ctx, `
			SELECT sum(pg_stat_get_xact_blocks_fetched(oid))::bigint FROM pg_class
			WHERE oid = 'search_index_change'::regclass
			   OR oid IN (SELECT indexrelid FROM pg_index WHERE indrelid = 'search_index_change'::regclass)
		`).Scan(&n); err != nil {
			t.Fatalf("blocks fetched: %v", err)
		}
		return n
	}
	// keysetAt returns the keyset of the 4,900th change under xid.
	keysetAt := func(xid string) db.ListSearchIndexChangesParams {
		var typ, id string
		if err := tx.QueryRow(ctx, `
			SELECT entity_type, entity_id::text FROM search_index_change
			WHERE workspace_id = $1 AND change_xid = $2::xid8
			ORDER BY entity_type, entity_id OFFSET 4899 LIMIT 1
		`, wsID, xid).Scan(&typ, &id); err != nil {
			t.Fatalf("keyset under %s: %v", xid, err)
		}
		return db.ListSearchIndexChangesParams{AfterXid: xid, AfterType: typ, AfterID: parseUUID(id)}
	}
	for _, tc := range []struct {
		name          string
		since, target string
		after         db.ListSearchIndexChangesParams
		wantXid       string
	}{
		{"nothing new after a long history", "52000:52000:", "52000:52000:",
			db.ListSearchIndexChangesParams{AfterXid: "0", AfterID: pgtype.UUID{Valid: true}}, ""},
		{"page ends inside an xid past xmax", "60000:60000:", "80000:80000:", keysetAt("70000"), "70000"},
		{"page ends inside an in-progress xid", "55000:60000:55000", "80000:80000:", keysetAt("55000"), "55000"},
	} {
		params := tc.after
		params.WorkspaceID = parseUUID(wsID)
		params.SinceSnapshot = tc.since
		params.TargetSnapshot = tc.target
		params.PageLimit = 1
		before := blocks()
		rows, err := db.New(tx).ListSearchIndexChanges(ctx, params)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		read := blocks() - before
		if tc.wantXid == "" && len(rows) != 0 || tc.wantXid != "" && (len(rows) != 1 || rows[0].ChangeXid != tc.wantXid) {
			t.Fatalf("%s: got %+v, want one change under %q", tc.name, rows, tc.wantXid)
		}
		// Rescanning thousands of index entries reads hundreds of blocks.
		if read > 30 {
			t.Fatalf("%s: read %d blocks, want a seek", tc.name, read)
		}
	}
}

func TestSearchIndexChangesExpireAfterPruning(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	wsID := searchIndexWorkspace(t, "SIE")
	cursor := searchIndexManifest(t, wsID).Cursor

	var previous *string
	_ = testPool.QueryRow(ctx, `SELECT pruned_through_xid::text FROM search_index_prune_mark`).Scan(&previous)
	t.Cleanup(func() {
		if previous == nil {
			testPool.Exec(context.Background(), `DELETE FROM search_index_prune_mark`)
			return
		}
		testPool.Exec(context.Background(), `UPDATE search_index_prune_mark SET pruned_through_xid = $1::xid8`, *previous)
	})
	dbfx.Exec(t, `
		INSERT INTO search_index_prune_mark (singleton, pruned_through_xid)
		VALUES (TRUE, pg_current_xact_id())
		ON CONFLICT (singleton) DO UPDATE SET pruned_through_xid = EXCLUDED.pruned_through_xid
	`)

	testutil.Call(t, testHandler.ListSearchIndexChanges,
		searchIndexRequest(http.MethodPost, "/api/search-index/changes", wsID, map[string]any{"cursor": cursor})).
		Want(http.StatusGone)
}

// xidAheadOfDatabase returns an xid far above any this database has assigned,
// like one a logical dump carries over from a database further along.
func xidAheadOfDatabase(t *testing.T) uint64 {
	t.Helper()
	var xmax string
	if err := testPool.QueryRow(context.Background(), `SELECT pg_snapshot_xmax(pg_current_snapshot())::text`).Scan(&xmax); err != nil {
		t.Fatalf("read xmax: %v", err)
	}
	n, err := strconv.ParseUint(xmax, 10, 64)
	if err != nil {
		t.Fatalf("parse xmax %q: %v", xmax, err)
	}
	return n + 1_000_000_000
}

// A logical dump restored into a database with fewer xids used carries a
// prune mark above every snapshot the new database issues. It must not expire
// the cursor a fresh manifest hands out, or every client rebuilds forever.
func TestSearchIndexChangesIgnorePruneMarkAheadOfDatabase(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	wsID := searchIndexWorkspace(t, "SIM")

	// The mark is one row shared by every package's tests, and the prune job
	// resets a mark like this one. Shadow it on a connection of this test's
	// own instead: a temporary table comes first on the search path.
	conn, err := pgx.ConnectConfig(ctx, testPool.Config().ConnConfig.Copy())
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	if _, err := conn.Exec(ctx, `CREATE TEMP TABLE search_index_prune_mark (LIKE public.search_index_prune_mark)`); err != nil {
		t.Fatalf("shadow prune mark: %v", err)
	}
	if _, err := conn.Exec(ctx, `INSERT INTO search_index_prune_mark (singleton, pruned_through_xid) VALUES (TRUE, $1::text::xid8)`,
		strconv.FormatUint(xidAheadOfDatabase(t), 10)); err != nil {
		t.Fatalf("set mark ahead: %v", err)
	}
	h := *testHandler
	h.TxStarter = conn

	cursor := searchIndexManifest(t, wsID).Cursor
	testutil.Call(t, h.ListSearchIndexChanges,
		searchIndexRequest(http.MethodPost, "/api/search-index/changes", wsID, map[string]any{"cursor": cursor})).
		Want(http.StatusOK)
}

// The same restore carries member_search_access markers above every snapshot
// the new database issues; they must not expire a fresh cursor either.
func TestSearchIndexChangesIgnoreAccessMarkerAheadOfDatabase(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wsID := searchIndexWorkspace(t, "SIA")
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM member_search_access WHERE workspace_id = $1`, wsID)
	})
	dbfx.Exec(t, `
		INSERT INTO member_search_access (workspace_id, user_id, changed_xid)
		VALUES ($1, $2, $3::text::xid8)
	`, wsID, testUserID, strconv.FormatUint(xidAheadOfDatabase(t), 10))

	cursor := searchIndexManifest(t, wsID).Cursor
	searchIndexChanges(t, wsID, cursor, 0)
}

// A cursor ahead of the database was issued under xids it does not share
// (before a logical restore, or on a timeline a recovery dropped). Catching up
// from it would treat changes made since as already seen, so it is expired.
func TestSearchIndexChangesExpireCursorAheadOfDatabase(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wsID := searchIndexWorkspace(t, "SIC")
	since := searchIndexManifest(t, wsID).Cursor
	cur, err := decodeSearchIndexCursor(since)
	if err != nil {
		t.Fatalf("decode manifest cursor: %v", err)
	}
	ahead := strconv.FormatUint(xidAheadOfDatabase(t), 10)
	aheadSnapshot := ahead + ":" + ahead + ":"

	for name, cursor := range map[string]searchIndexCursor{
		"since ahead": {Since: aheadSnapshot},
		"target ahead": {
			Since: cur.Since, Target: aheadSnapshot,
			AfterXid: "1", AfterType: "issue", AfterID: "00000000-0000-0000-0000-000000000000",
		},
	} {
		t.Run(name, func(t *testing.T) {
			testutil.Call(t, testHandler.ListSearchIndexChanges,
				searchIndexRequest(http.MethodPost, "/api/search-index/changes", wsID,
					map[string]any{"cursor": encodeSearchIndexCursor(cursor)})).
				Want(http.StatusGone)
		})
	}
	searchIndexChanges(t, wsID, since, 0)
}

func TestSearchIndexChangesRejectInvalidCursors(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	encode := func(v any) string {
		raw, _ := json.Marshal(v)
		return base64.RawURLEncoding.EncodeToString(raw)
	}
	for name, cursor := range map[string]string{
		"not base64":        "%%%",
		"wrong version":     encode(map[string]any{"v": 9, "s": "1:1:"}),
		"malformed since":   encode(map[string]any{"v": 1, "s": "1;DROP TABLE"}),
		"xmin above xmax":   encode(map[string]any{"v": 1, "s": "9:3:"}),
		"zero xmin":         encode(map[string]any{"v": 1, "s": "0:3:"}),
		"xip below xmin":    encode(map[string]any{"v": 1, "s": "3:9:1"}),
		"unsorted xips":     encode(map[string]any{"v": 1, "s": "3:9:5,4"}),
		"partial keyset":    encode(map[string]any{"v": 1, "s": "1:1:", "x": "5"}),
		"bad keyset type":   encode(map[string]any{"v": 1, "s": "1:1:", "t": "1:2:", "x": "1", "e": "user", "i": "00000000-0000-0000-0000-000000000000"}),
		"missing keyset id": encode(map[string]any{"v": 1, "s": "1:1:", "t": "1:2:", "x": "1", "e": "issue"}),
	} {
		t.Run(name, func(t *testing.T) {
			testutil.Call(t, testHandler.ListSearchIndexChanges,
				newRequest(http.MethodPost, "/api/search-index/changes", map[string]any{"cursor": cursor})).
				Want(http.StatusBadRequest)
		})
	}
}

func TestSearchIndexTriggersIgnoreUnsearchableCommentUpdates(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wsID := searchIndexWorkspace(t, "SIR")
	issue := dbfx.Issue(t, "Revision issue", testutil.Cols{"workspace_id": wsID})
	comment := dbfx.Comment(t, issue, "revised", testutil.Cols{"workspace_id": wsID})
	cursor := searchIndexManifest(t, wsID).Cursor

	dbfx.Exec(t, `UPDATE comment SET revision = revision + 1 WHERE id = $1`, comment)
	resp := searchIndexChanges(t, wsID, cursor, 100)
	if len(resp.Comments) != 0 {
		t.Fatalf("a revision bump changes nothing searchable, got %+v", resp.Comments)
	}
}

func TestDeleteWorkspace_ClearsSearchIndexChanges(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	const slug = "handler-tests-delete-search-index"
	_, _ = testPool.Exec(ctx, `DELETE FROM workspace WHERE slug = $1`, slug)
	var wsID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO workspace (name, slug, description) VALUES ('Search Index Teardown', $1, '') RETURNING id
	`, slug).Scan(&wsID); err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	t.Cleanup(func() {
		testPool.Exec(context.Background(), `DELETE FROM search_index_change WHERE workspace_id = $1`, wsID)
		testPool.Exec(context.Background(), `DELETE FROM workspace WHERE id = $1`, wsID)
	})
	if _, err := testPool.Exec(ctx, `INSERT INTO member (workspace_id, user_id, role) VALUES ($1, $2, 'owner')`, wsID, testUserID); err != nil {
		t.Fatalf("create owner member: %v", err)
	}
	issue := dbfx.Issue(t, "Teardown issue", testutil.Cols{"workspace_id": wsID})
	dbfx.Comment(t, issue, "teardown comment", testutil.Cols{"workspace_id": wsID})
	if n := dbfx.Count(t, `SELECT count(*) FROM search_index_change WHERE workspace_id = $1`, wsID); n == 0 {
		t.Fatal("writes should have logged search index changes")
	}
	if _, err := testPool.Exec(ctx, `INSERT INTO member_search_access (workspace_id, user_id, changed_xid) VALUES ($1, $2, pg_current_xact_id())`, wsID, testUserID); err != nil {
		t.Fatalf("record search access marker: %v", err)
	}

	w := httptest.NewRecorder()
	testHandler.DeleteWorkspace(w, withURLParam(newRequest(http.MethodDelete, "/api/workspaces/"+wsID, nil), "id", wsID))
	if w.Code != http.StatusNoContent {
		t.Fatalf("DeleteWorkspace: expected 204, got %d: %s", w.Code, w.Body.String())
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM search_index_change WHERE workspace_id = $1`, wsID); n != 0 {
		t.Fatalf("workspace teardown left %d search index change rows", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM member_search_access WHERE workspace_id = $1`, wsID); n != 0 {
		t.Fatalf("workspace teardown left %d search access markers", n)
	}
}

func TestRequireLocalSearchIndexHonorsKillSwitch(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	guarded := testHandler.RequireLocalSearchIndex(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	testutil.Call(t, guarded.ServeHTTP, newRequest(http.MethodGet, "/api/search-index/manifest", nil)).Want(http.StatusOK)

	withFeatureFlag(t, testHandler, featureflags.LocalSearchIndex, false)
	testutil.Call(t, guarded.ServeHTTP, newRequest(http.MethodGet, "/api/search-index/manifest", nil)).Want(http.StatusNotFound)
}

// withSearchIndexSlotWait shortens how long a request waits for a slot, for a
// test that holds every slot and expects the request to be shed.
func withSearchIndexSlotWait(t *testing.T, wait time.Duration) {
	t.Helper()
	previous := searchIndexSlotWait
	searchIndexSlotWait = wait
	t.Cleanup(func() { searchIndexSlotWait = previous })
}

func TestSearchIndexBootstrapReadsShedLoadWhenSaturated(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wsID := searchIndexWorkspace(t, "SIS")
	withSearchIndexSlotWait(t, 100*time.Millisecond)
	// Occupy every slot, as a fleet of clients bootstrapping at once would.
	for i := 0; i < cap(searchIndexBootstrapSlots); i++ {
		searchIndexBootstrapSlots <- struct{}{}
	}
	t.Cleanup(func() {
		for i := 0; i < cap(searchIndexBootstrapSlots); i++ {
			<-searchIndexBootstrapSlots
		}
	})

	resp := testutil.Call(t, testHandler.GetSearchIndexManifest,
		searchIndexRequest(http.MethodGet, "/api/search-index/manifest", wsID, nil)).Want(http.StatusServiceUnavailable)
	if resp.Header().Get("Retry-After") == "" {
		t.Fatal("a shed request must tell the client when to retry")
	}
	testutil.Call(t, testHandler.GetSearchIndexSnapshot,
		searchIndexRequest(http.MethodGet, "/api/search-index/snapshot", wsID, nil)).Want(http.StatusServiceUnavailable)
}

// withSearchIndexChangesPageBytes shrinks the catch-up page budget so a test
// can cross it with small fixtures.
func withSearchIndexChangesPageBytes(t *testing.T, budget int64) {
	t.Helper()
	previous := searchIndexChangesPageBytes
	searchIndexChangesPageBytes = budget
	t.Cleanup(func() { searchIndexChangesPageBytes = previous })
}

// A run of large comments used to land in one catch-up page however large
// they were; pages are now cut by the text they carry, and every comment still
// arrives exactly once.
func TestSearchIndexChangesBoundPagesByBytes(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wsID := searchIndexWorkspace(t, "SIZ")
	issue := dbfx.Issue(t, "Long thread", testutil.Cols{"workspace_id": wsID})
	cursor := searchIndexManifest(t, wsID).Cursor
	// Each comment estimates at ~9.8 KiB, so two fit in 20 KiB and a third does not.
	withSearchIndexChangesPageBytes(t, 20<<10)
	body := strings.Repeat("x", 8<<10)
	var want []string
	for i := 0; i < 5; i++ {
		want = append(want, dbfx.Comment(t, issue, fmt.Sprintf("%d %s", i, body), testutil.Cols{"workspace_id": wsID}))
	}

	seen := map[string]int{}
	for pages := 0; ; pages++ {
		if pages > 6 {
			t.Fatal("catch-up did not terminate")
		}
		resp := searchIndexChanges(t, wsID, cursor, 500)
		if len(resp.Comments) > 2 {
			t.Fatalf("page %d carries %d comments, want at most 2 within the byte budget", pages, len(resp.Comments))
		}
		for _, c := range resp.Comments {
			seen[c.ID]++
		}
		cursor = resp.Cursor
		if !resp.HasMore {
			break
		}
	}
	for _, id := range want {
		if seen[id] != 1 {
			t.Fatalf("comment %s delivered %d times, want once (seen=%v)", id, seen[id], seen)
		}
	}
}

// An entity larger than the whole budget is served on a page of its own, so
// the cursor still advances past it, and only while an oversized slot is free.
func TestSearchIndexChangesServeOversizedEntityAlone(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wsID := searchIndexWorkspace(t, "SIO")
	issue := dbfx.Issue(t, "Huge comment", testutil.Cols{"workspace_id": wsID})
	cursor := searchIndexManifest(t, wsID).Cursor
	withSearchIndexChangesPageBytes(t, 4<<10)
	huge := dbfx.Comment(t, issue, strings.Repeat("y", 16<<10), testutil.Cols{"workspace_id": wsID})
	small := dbfx.Comment(t, issue, "small", testutil.Cols{"workspace_id": wsID})

	held := 0
	for ; held < cap(searchIndexOversizedSlots); held++ {
		searchIndexOversizedSlots <- struct{}{}
	}
	releaseHeld := func() {
		for ; held > 0; held-- {
			<-searchIndexOversizedSlots
		}
	}
	t.Cleanup(releaseHeld)
	busy := testutil.Call(t, testHandler.ListSearchIndexChanges,
		searchIndexRequest(http.MethodPost, "/api/search-index/changes", wsID, map[string]any{"cursor": cursor})).
		Want(http.StatusServiceUnavailable)
	if busy.Header().Get("Retry-After") == "" {
		t.Fatal("a shed catch-up must tell the client when to retry")
	}
	releaseHeld()

	first := searchIndexChanges(t, wsID, cursor, 500)
	assertIDs(t, "first page", commentIDs(first.Comments), []string{huge})
	if !first.HasMore {
		t.Fatal("first page dropped the rest of the catch-up")
	}
	second := searchIndexChanges(t, wsID, first.Cursor, 500)
	assertIDs(t, "second page", commentIDs(second.Comments), []string{small})
	if second.HasMore {
		t.Fatal("catch-up should be complete after the second page")
	}
	if len(searchIndexOversizedSlots) != 0 {
		t.Fatalf("oversized slots still held after the request: %d", len(searchIndexOversizedSlots))
	}
}

func TestSearchIndexChangesShedLoadWhenSaturated(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wsID := searchIndexWorkspace(t, "SIQ")
	cursor := searchIndexManifest(t, wsID).Cursor
	withSearchIndexSlotWait(t, 100*time.Millisecond)
	for i := 0; i < cap(searchIndexChangesSlots); i++ {
		searchIndexChangesSlots <- struct{}{}
	}
	t.Cleanup(func() {
		for i := 0; i < cap(searchIndexChangesSlots); i++ {
			<-searchIndexChangesSlots
		}
	})
	resp := testutil.Call(t, testHandler.ListSearchIndexChanges,
		searchIndexRequest(http.MethodPost, "/api/search-index/changes", wsID, map[string]any{"cursor": cursor})).
		Want(http.StatusServiceUnavailable)
	if resp.Header().Get("Retry-After") == "" {
		t.Fatal("a shed catch-up must tell the client when to retry")
	}
}

func TestFitSearchIndexChangesPage(t *testing.T) {
	row := func(bytes int64) db.ListSearchIndexChangesRow {
		return db.ListSearchIndexChangesRow{StoredBytes: bytes}
	}
	size := func(bytes int64) int64 { return bytes + bytes/10 + searchIndexEntityOverhead }

	kept, total, cut := fitSearchIndexChangesPage([]db.ListSearchIndexChangesRow{row(1000), row(1000), row(1000)}, 2*size(1000))
	if len(kept) != 2 || total != 2*size(1000) || !cut {
		t.Fatalf("got %d kept, %d bytes, cut=%v; want the two that fit", len(kept), total, cut)
	}
	// The first entity is always kept, so a catch-up advances past it.
	kept, total, cut = fitSearchIndexChangesPage([]db.ListSearchIndexChangesRow{row(1 << 20), row(10)}, 4<<10)
	if len(kept) != 1 || total != size(1<<20) || !cut {
		t.Fatalf("got %d kept, %d bytes, cut=%v; want the oversized entity alone", len(kept), total, cut)
	}
	kept, _, cut = fitSearchIndexChangesPage([]db.ListSearchIndexChangesRow{row(10), row(0)}, 4<<10)
	if len(kept) != 2 || cut {
		t.Fatalf("got %d kept, cut=%v; want everything", len(kept), cut)
	}
}

func searchIndexSnapshot(t *testing.T, wsID string, afterNumber int32, limit int) SearchIndexSnapshotResponse {
	t.Helper()
	return testutil.Decode[SearchIndexSnapshotResponse](t, testHandler.GetSearchIndexSnapshot,
		searchIndexRequest(http.MethodGet, fmt.Sprintf("/api/search-index/snapshot?after_number=%d&limit=%d", afterNumber, limit), wsID, nil),
		http.StatusOK)
}

// withSearchIndexSnapshotBounds shrinks the snapshot page budget and the
// largest unit a workspace may hold, so a test can cross them with small
// fixtures.
func withSearchIndexSnapshotBounds(t *testing.T, pageBytes, unitMaxBytes int64) {
	t.Helper()
	previousPage, previousUnit := searchIndexSnapshotPageBytes, searchIndexUnitMaxBytes
	searchIndexSnapshotPageBytes, searchIndexUnitMaxBytes = pageBytes, unitMaxBytes
	t.Cleanup(func() { searchIndexSnapshotPageBytes, searchIndexUnitMaxBytes = previousPage, previousUnit })
}

// A run of large issues used to land in one snapshot page however large they
// were; pages are now cut by the text they carry, and every issue still
// arrives exactly once, with its comments.
func TestSearchIndexSnapshotBoundPagesByBytes(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wsID := searchIndexWorkspace(t, "SNB")
	// Each issue estimates at ~9.9 KiB, so two fit in 20 KiB and a third does not.
	withSearchIndexSnapshotBounds(t, 20<<10, 16<<20)
	body := strings.Repeat("x", 8<<10)
	var want []string
	for i := 0; i < 5; i++ {
		want = append(want, dbfx.Issue(t, fmt.Sprintf("Large issue %d", i), testutil.Cols{"workspace_id": wsID, "description": body}))
	}
	commentA := dbfx.Comment(t, want[3], "first comment", testutil.Cols{"workspace_id": wsID})
	commentB := dbfx.Comment(t, want[3], "second comment", testutil.Cols{"workspace_id": wsID})

	seen := map[string]int{}
	commentsOf := map[string][]string{}
	after := int32(0)
	for pages := 0; ; pages++ {
		if pages > 5 {
			t.Fatal("snapshot did not terminate")
		}
		page := searchIndexSnapshot(t, wsID, after, 200)
		if len(page.Issues) > 2 {
			t.Fatalf("page %d carries %d issues, want at most 2 within the byte budget", pages, len(page.Issues))
		}
		for _, is := range page.Issues {
			seen[is.ID]++
		}
		for _, c := range page.Comments {
			commentsOf[c.IssueID] = append(commentsOf[c.IssueID], c.ID)
		}
		if page.Done {
			break
		}
		if page.NextAfterNumber <= after {
			t.Fatalf("page %d next_after_number = %d, want past %d", pages, page.NextAfterNumber, after)
		}
		after = page.NextAfterNumber
	}
	for _, id := range want {
		if seen[id] != 1 {
			t.Fatalf("issue %s delivered %d times, want once (seen=%v)", id, seen[id], seen)
		}
	}
	assertIDs(t, "comments", sortedIDs(commentsOf[want[3]]...), []string{commentA, commentB})
}

// An issue whose comments alone exceed the budget is served on a page of its
// own, so the snapshot still advances past it; a page of exactly limit issues
// with nothing after it is the last one.
func TestSearchIndexSnapshotServesLargeUnitAlone(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wsID := searchIndexWorkspace(t, "SNL")
	withSearchIndexSnapshotBounds(t, 4<<10, 16<<20)
	large := dbfx.Issue(t, "Long thread", testutil.Cols{"workspace_id": wsID})
	huge := dbfx.Comment(t, large, strings.Repeat("y", 16<<10), testutil.Cols{"workspace_id": wsID})
	second := dbfx.Issue(t, "Second", testutil.Cols{"workspace_id": wsID})
	third := dbfx.Issue(t, "Third", testutil.Cols{"workspace_id": wsID})

	first := searchIndexSnapshot(t, wsID, 0, 2)
	assertIDs(t, "first page issues", issueIDs(first.Issues), []string{large})
	assertIDs(t, "first page comments", commentIDs(first.Comments), []string{huge})
	if first.Done {
		t.Fatal("first page ended the snapshot early")
	}
	rest := searchIndexSnapshot(t, wsID, first.NextAfterNumber, 2)
	assertIDs(t, "second page issues", issueIDs(rest.Issues), []string{second, third})
	if !rest.Done {
		t.Fatal("a page holding the last limit issues must be the last page")
	}
}

// An issue whose comments carry it past the unit bound is sent without them,
// and one too large on its own is not sent; the rest of the workspace still
// gets a local copy, and the manifest counts only what the snapshot sends.
func TestSearchIndexSendsOversizedUnitWithoutComments(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wsID := searchIndexWorkspace(t, "SND")
	withSearchIndexSnapshotBounds(t, 4<<20, 64<<10)
	thread := dbfx.Issue(t, "Growing thread", testutil.Cols{"workspace_id": wsID})
	dbfx.Comment(t, thread, strings.Repeat("z", 40<<10), testutil.Cols{"workspace_id": wsID})
	small := dbfx.Issue(t, "Small issue", testutil.Cols{"workspace_id": wsID})
	kept := dbfx.Comment(t, small, "short comment", testutil.Cols{"workspace_id": wsID})
	page := searchIndexSnapshot(t, wsID, 0, 200)
	if len(page.Comments) != 2 {
		t.Fatalf("got %d comments, want both while the thread fits", len(page.Comments))
	}

	// Two comments that each fit can still add up past the bound.
	dbfx.Comment(t, thread, strings.Repeat("z", 40<<10), testutil.Cols{"workspace_id": wsID})
	dbfx.Issue(t, "Huge description", testutil.Cols{"workspace_id": wsID, "description": strings.Repeat("d", 80<<10)})

	manifest := searchIndexManifest(t, wsID)
	if manifest.IssueCount != 2 || manifest.CommentCount != 1 {
		t.Fatalf("manifest counts %d issues and %d comments, want 2 and 1", manifest.IssueCount, manifest.CommentCount)
	}
	if want := int64(len("Growing thread") + len("Small issue") + len("short comment")); manifest.TextBytes != want {
		t.Fatalf("manifest text_bytes = %d, want %d", manifest.TextBytes, want)
	}
	page = searchIndexSnapshot(t, wsID, 0, 200)
	if !page.Done {
		t.Fatal("snapshot did not finish in one page")
	}
	assertIDs(t, "issues", issueIDs(page.Issues), sortedIDs(thread, small))
	assertIDs(t, "comments", commentIDs(page.Comments), []string{kept})
}

// Declining 404s carry a code, so clients can tell them from a disabled index.
func TestSearchIndexDeclineCodes(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	wsID := searchIndexWorkspace(t, "SNC")
	withSearchIndexSnapshotBounds(t, 4<<20, 1<<10)
	dbfx.Project(t, "Long project", testutil.Cols{"workspace_id": wsID, "description": strings.Repeat("p", 2<<10)})
	for _, call := range []http.HandlerFunc{testHandler.GetSearchIndexManifest, testHandler.GetSearchIndexSnapshot} {
		rec := testutil.Call(t, call, searchIndexRequest(http.MethodGet, "/api/search-index/manifest", wsID, nil)).Want(http.StatusNotFound)
		if got := decodeErrorCode(t, rec.ResponseRecorder); got != searchIndexTooLargeCode {
			t.Fatalf("code = %q, want %q", got, searchIndexTooLargeCode)
		}
	}
}

// The flag is evaluated per user, so a percent rollout turns the index on for
// some users and not others, the same way on every request.
func TestRequireLocalSearchIndexBucketsByUser(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	t.Setenv("FF_LOCAL_SEARCH_INDEX", "50%")
	h := *testHandler
	h.FeatureFlags = featureflag.NewService(featureflag.NewEnvProvider("FF_"))
	guarded := h.RequireLocalSearchIndex(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := featureflag.EvalContextFrom(r.Context()).UserID; got != r.Header.Get("X-User-ID") {
			t.Errorf("handler sees eval user %q, want %q", got, r.Header.Get("X-User-ID"))
		}
		w.WriteHeader(http.StatusOK)
	}))
	statuses := map[int]int{}
	for i := 0; i < 40; i++ {
		userID := fmt.Sprintf("00000000-0000-4000-8000-%012d", i)
		status := testutil.Call(t, guarded.ServeHTTP, asUser(newRequest(http.MethodGet, "/api/search-index/manifest", nil), userID)).Code
		again := testutil.Call(t, guarded.ServeHTTP, asUser(newRequest(http.MethodGet, "/api/search-index/manifest", nil), userID)).Code
		if status != again {
			t.Fatalf("user %s got %d then %d, want a stable decision", userID, status, again)
		}
		statuses[status]++
	}
	if statuses[http.StatusOK] == 0 || statuses[http.StatusNotFound] == 0 {
		t.Fatalf("statuses = %v, want some users in and some out of a 50%% rollout", statuses)
	}
}

func TestFitSearchIndexSnapshotPage(t *testing.T) {
	unit := func(number int32, text int64) db.ListSearchIndexIssueSizesRow {
		return db.ListSearchIndexIssueSizesRow{Number: number, TextBytes: text}
	}
	size := searchIndexUnitBytes(unit(0, 1000))
	visible := projectaccess.Hidden{}

	kept, largest, cut := fitSearchIndexSnapshotPage([]db.ListSearchIndexIssueSizesRow{unit(1, 1000), unit(2, 1000), unit(3, 1000)}, visible, 0, 2*size)
	if len(kept) != 2 || largest != size || !cut {
		t.Fatalf("got %d kept, largest %d, cut=%v; want the two that fit", len(kept), largest, cut)
	}
	// Projects already on the page leave less room for issues.
	kept, _, cut = fitSearchIndexSnapshotPage([]db.ListSearchIndexIssueSizesRow{unit(1, 1000), unit(2, 1000)}, visible, size, 2*size)
	if len(kept) != 1 || !cut {
		t.Fatalf("got %d kept, cut=%v; want one beside the projects", len(kept), cut)
	}
	// The first unit is always kept, so a snapshot advances past it.
	kept, largest, cut = fitSearchIndexSnapshotPage([]db.ListSearchIndexIssueSizesRow{unit(1, 1<<20), unit(2, 10)}, visible, 0, 4<<10)
	if len(kept) != 1 || largest != searchIndexUnitBytes(unit(0, 1<<20)) || !cut {
		t.Fatalf("got %d kept, largest %d, cut=%v; want the large unit alone", len(kept), largest, cut)
	}
	// Comments count toward the unit, each with its encoded fields.
	withComments := db.ListSearchIndexIssueSizesRow{TextBytes: 100, CommentBytes: 900, CommentCount: 3}
	if got, want := searchIndexUnitBytes(withComments), int64(1000+100+searchIndexEntityOverhead+3*searchIndexCommentOverhead); got != want {
		t.Fatalf("unit estimate = %d, want %d", got, want)
	}
}

func TestSearchIndexUnitPlan(t *testing.T) {
	withSearchIndexSnapshotBounds(t, 4<<20, 64<<10)
	fits := db.ListSearchIndexIssueSizesRow{TextBytes: 1 << 10, CommentBytes: 8 << 10, CommentCount: 2}
	if part, size := searchIndexUnitPlan(fits); part != searchIndexSendAll || size != searchIndexUnitBytes(fits) {
		t.Fatalf("got part %d size %d, want the whole unit", part, size)
	}
	longThread := db.ListSearchIndexIssueSizesRow{TextBytes: 1 << 10, CommentBytes: 80 << 10, CommentCount: 2}
	issueOnly := db.ListSearchIndexIssueSizesRow{TextBytes: 1 << 10}
	if part, size := searchIndexUnitPlan(longThread); part != searchIndexSendIssueOnly || size != searchIndexUnitBytes(issueOnly) {
		t.Fatalf("got part %d size %d, want the issue without its comments", part, size)
	}
	hugeIssue := db.ListSearchIndexIssueSizesRow{TextBytes: 80 << 10, CommentBytes: 10, CommentCount: 1}
	if part, size := searchIndexUnitPlan(hugeIssue); part != searchIndexSendNothing || size != 0 {
		t.Fatalf("got part %d size %d, want nothing sent", part, size)
	}
	// A skipped unit costs a page nothing, so the next one still fits beside it.
	kept, _, cut := fitSearchIndexSnapshotPage([]db.ListSearchIndexIssueSizesRow{fits, hugeIssue, fits}, projectaccess.Hidden{}, 0, 2*searchIndexUnitBytes(fits))
	if len(kept) != 3 || cut {
		t.Fatalf("got %d kept, cut=%v; want all three", len(kept), cut)
	}
}

func TestSizeSearchIndexSnapshotUnits(t *testing.T) {
	withSearchIndexSnapshotBounds(t, 1<<20, 16<<20)
	// A workspace of 1000 issues, each unit estimating at size(text).
	sizer := func(text int64, requested *[]int) func(int32, int) ([]db.ListSearchIndexIssueSizesRow, error) {
		return func(after int32, n int) ([]db.ListSearchIndexIssueSizesRow, error) {
			*requested = append(*requested, n)
			var rows []db.ListSearchIndexIssueSizesRow
			for number := after + 1; number <= 1000 && len(rows) < n; number++ {
				rows = append(rows, db.ListSearchIndexIssueSizesRow{Number: number, TextBytes: text})
			}
			return rows, nil
		}
	}

	// Small issues: batches grow until one more than the page limit is held.
	var requested []int
	units, err := sizeSearchIndexSnapshotUnits(0, 200, projectaccess.Hidden{}, 0, sizer(10, &requested))
	if err != nil || len(units) != 201 || units[200].Number != 201 {
		t.Fatalf("got %d units (err %v), want 201 in number order", len(units), err)
	}
	if fmt.Sprint(requested) != "[16 32 64 89]" {
		t.Fatalf("requested batches %v, want [16 32 64 89]", requested)
	}

	// Long threads: sizing stops at the first batch that overflows the budget.
	requested = nil
	units, err = sizeSearchIndexSnapshotUnits(0, 200, projectaccess.Hidden{}, 0, sizer(100<<10, &requested))
	if err != nil || len(units) != 16 || fmt.Sprint(requested) != "[16]" {
		t.Fatalf("got %d units after batches %v (err %v), want one batch of 16", len(units), requested, err)
	}

	// The workspace runs out before the page limit.
	requested = nil
	units, err = sizeSearchIndexSnapshotUnits(990, 200, projectaccess.Hidden{}, 0, sizer(10, &requested))
	if err != nil || len(units) != 10 || fmt.Sprint(requested) != "[16]" {
		t.Fatalf("got %d units after batches %v (err %v), want the last 10", len(units), requested, err)
	}
}

// A workspace whose manifest runs past the statement timeout is declined like
// a disabled index, and then for a while without reading it again.
func TestSearchIndexManifestDeclinesAfterTimeout(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	slow := searchIndexWorkspace(t, "SNT")
	other := searchIndexWorkspace(t, "SNU")
	t.Cleanup(func() {
		searchIndexTimedOut.Lock()
		delete(searchIndexTimedOut.until, parseUUID(slow))
		searchIndexTimedOut.Unlock()
	})
	h := *testHandler
	h.TxStarter = requestCancellationTxStarter{txStarter: testPool, fault: requestCancellationDB{
		query: "ListSearchIndexWorkspaceIssueSizes",
		err:   &pgconn.PgError{Code: "57014"},
	}}
	rec := testutil.Call(t, h.GetSearchIndexManifest,
		searchIndexRequest(http.MethodGet, "/api/search-index/manifest", slow, nil)).Want(http.StatusNotFound)
	if got := decodeErrorCode(t, rec.ResponseRecorder); got != searchIndexTimedOutCode {
		t.Fatalf("code = %q, want %q", got, searchIndexTimedOutCode)
	}

	// The real database would answer now; the decline holds without reading it.
	rec = testutil.Call(t, testHandler.GetSearchIndexManifest,
		searchIndexRequest(http.MethodGet, "/api/search-index/manifest", slow, nil)).Want(http.StatusNotFound)
	if got := decodeErrorCode(t, rec.ResponseRecorder); got != searchIndexTimedOutCode {
		t.Fatalf("held decline code = %q, want %q", got, searchIndexTimedOutCode)
	}
	searchIndexManifest(t, other)

	searchIndexTimedOut.Lock()
	searchIndexTimedOut.until[parseUUID(slow)] = time.Now().Add(-time.Second)
	searchIndexTimedOut.Unlock()
	searchIndexManifest(t, slow)
}
