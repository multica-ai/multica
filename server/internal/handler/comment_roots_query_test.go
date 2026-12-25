package handler

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// rootQueryWant is the expected projection of one ListRootComments* row.
type rootQueryWant struct {
	id           string
	replies      int32
	lastActivity time.Time
	resolutionID string // "" means no resolution
	resolution   string
}

// TestListRootCommentsQueries_ThreadShapes pins the SQL contract of
// ListRootCommentsForIssue and ListRootCommentsSinceForIssue (MUL-11290
// rewrote both to walk a materialized copy of the issue's comments): deep
// reply chains, branching threads, the latest-resolved reply winning with a
// created_at tie-break, the row_limit window, the since cut, and rows from
// another issue or workspace staying out of the walk.
func TestListRootCommentsQueries_ThreadShapes(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	q := testHandler.Queries

	newIssue := func(title string) string {
		t.Helper()
		var id string
		if err := testPool.QueryRow(ctx, `
			INSERT INTO issue (workspace_id, creator_type, creator_id, title, number)
			VALUES ($1, 'member', $2, $3,
				(SELECT COALESCE(MAX(number), 90000) + 1 FROM issue WHERE workspace_id = $1))
			RETURNING id
		`, testWorkspaceID, testUserID, title).Scan(&id); err != nil {
			t.Fatalf("create issue: %v", err)
		}
		t.Cleanup(func() { testPool.Exec(context.Background(), testutil.DeleteIssueByID, id) })
		return id
	}
	issueID := newIssue("roots query fixture")
	otherIssueID := newIssue("roots query neighbour")
	otherWorkspaceID := createOtherTestWorkspace(t)

	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	at := func(min int) time.Time { return base.Add(time.Duration(min) * time.Minute) }
	insert := func(issue, workspace string, parent *string, min int, body string) string {
		t.Helper()
		var id string
		if err := testPool.QueryRow(ctx, `
			INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, type, parent_id, created_at)
			VALUES ($1, $2, 'member', $3, $4, 'comment', $5, $6)
			RETURNING id
		`, issue, workspace, testUserID, body, parent, at(min)).Scan(&id); err != nil {
			t.Fatalf("insert comment %q: %v", body, err)
		}
		return id
	}
	reply := func(parent string, min int, body string) string {
		return insert(issueID, testWorkspaceID, &parent, min, body)
	}

	// Thread A: a 4-deep chain. a2 and a4 resolve at the same instant, so the
	// older reply (a2) must win the created_at tie-break.
	rootA := insert(issueID, testWorkspaceID, nil, 0, "rootA")
	a1 := reply(rootA, 1, "a1")
	a2 := reply(a1, 2, "a2")
	a3 := reply(a2, 3, "a3")
	a4 := reply(a3, 4, "a4")
	setCommentResolvedAt(t, a2, at(50))
	setCommentResolvedAt(t, a4, at(50))

	// Thread B: branching at two levels; the later resolved_at (b21) wins over
	// the earlier one (b11) regardless of depth order.
	rootB := insert(issueID, testWorkspaceID, nil, 10, "rootB")
	b1 := reply(rootB, 11, "b1")
	b2 := reply(rootB, 12, "b2")
	b11 := reply(b1, 13, "b11")
	reply(b1, 17, "b12")
	b21 := reply(b2, 15, "b21")
	setCommentResolvedAt(t, b11, at(51))
	setCommentResolvedAt(t, b21, at(52))
	// Rows that are not part of this issue's thread B: a reply stored on
	// another issue and a reply stored in another workspace. Neither may count.
	insert(otherIssueID, testWorkspaceID, &b1, 30, "cross-issue reply")
	insert(issueID, otherWorkspaceID, &b2, 31, "cross-workspace reply")

	// Thread C: the root itself is resolved and so is a reply. The SQL still
	// reports the reply; the handler decides that a resolved root wins.
	rootC := insert(issueID, testWorkspaceID, nil, 20, "rootC")
	c1 := reply(rootC, 21, "c1")
	setCommentResolvedAt(t, c1, at(53))
	setCommentResolvedAt(t, rootC, at(54))

	// Thread D: a lone root.
	rootD := insert(issueID, testWorkspaceID, nil, 25, "rootD")

	// A root on this issue but in another workspace is never returned.
	insert(issueID, otherWorkspaceID, nil, 26, "cross-workspace root")

	wantA := rootQueryWant{id: rootA, replies: 4, lastActivity: at(4), resolutionID: a2, resolution: "a2"}
	wantB := rootQueryWant{id: rootB, replies: 5, lastActivity: at(17), resolutionID: b21, resolution: "b21"}
	wantC := rootQueryWant{id: rootC, replies: 1, lastActivity: at(21), resolutionID: c1, resolution: "c1"}
	wantD := rootQueryWant{id: rootD, replies: 0, lastActivity: at(25)}

	all := func(limit int32) []db.ListRootCommentsForIssueRow {
		t.Helper()
		rows, err := q.ListRootCommentsForIssue(ctx, db.ListRootCommentsForIssueParams{
			IssueID: parseUUID(issueID), WorkspaceID: parseUUID(testWorkspaceID), RowLimit: limit,
		})
		if err != nil {
			t.Fatalf("ListRootCommentsForIssue: %v", err)
		}
		return rows
	}
	since := func(min int, limit int32) []db.ListRootCommentsSinceForIssueRow {
		t.Helper()
		rows, err := q.ListRootCommentsSinceForIssue(ctx, db.ListRootCommentsSinceForIssueParams{
			IssueID: parseUUID(issueID), WorkspaceID: parseUUID(testWorkspaceID),
			Since: pgtype.Timestamptz{Time: at(min), Valid: true}, RowLimit: limit,
		})
		if err != nil {
			t.Fatalf("ListRootCommentsSinceForIssue: %v", err)
		}
		return rows
	}

	type got struct {
		id           pgtype.UUID
		replies      int32
		lastActivity pgtype.Timestamptz
		resolutionID pgtype.UUID
		resolution   pgtype.Text
	}
	check := func(label string, rows []got, want ...rootQueryWant) {
		t.Helper()
		if len(rows) != len(want) {
			t.Fatalf("%s: got %d rows, want %d", label, len(rows), len(want))
		}
		for i, w := range want {
			r := rows[i]
			if uuidToString(r.id) != w.id {
				t.Fatalf("%s: row %d id=%s, want %s", label, i, uuidToString(r.id), w.id)
			}
			if r.replies != w.replies || !r.lastActivity.Valid || !r.lastActivity.Time.Equal(w.lastActivity) {
				t.Fatalf("%s: %s stats replies=%d last=%v, want %d %v", label, w.id, r.replies, r.lastActivity.Time, w.replies, w.lastActivity)
			}
			if w.resolutionID == "" {
				if r.resolutionID.Valid || r.resolution.Valid {
					t.Fatalf("%s: %s unexpected resolution %s", label, w.id, uuidToString(r.resolutionID))
				}
				continue
			}
			if uuidToString(r.resolutionID) != w.resolutionID || r.resolution.String != w.resolution {
				t.Fatalf("%s: %s resolution=%s %q, want %s %q", label, w.id, uuidToString(r.resolutionID), r.resolution.String, w.resolutionID, w.resolution)
			}
		}
	}
	fromAll := func(rows []db.ListRootCommentsForIssueRow) []got {
		out := make([]got, len(rows))
		for i, r := range rows {
			out[i] = got{r.Comment.ID, r.ReplyCount, r.LastActivityAt, r.ResolutionID, r.ResolutionContent}
		}
		return out
	}
	fromSince := func(rows []db.ListRootCommentsSinceForIssueRow) []got {
		out := make([]got, len(rows))
		for i, r := range rows {
			out[i] = got{r.Comment.ID, r.ReplyCount, r.LastActivityAt, r.ResolutionID, r.ResolutionContent}
		}
		return out
	}

	check("all roots", fromAll(all(100)), wantA, wantB, wantC, wantD)
	// row_limit keeps the newest roots, returned oldest first.
	check("row_limit window", fromAll(all(2)), wantC, wantD)
	// since keeps the oldest roots after the cut, still with full-subtree stats.
	check("since + row_limit", fromSince(since(5, 2)), wantB, wantC)
	check("since all", fromSince(since(5, 100)), wantB, wantC, wantD)
	check("since past last root", fromSince(since(25, 100)))
}
