package handler

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// The comment-list endpoint shares ListCommentsForIssue with the timeline, so the
// newest-N window (MUL-5492) can cut a thread in half here too: an old root
// outside the window, a fresh reply inside it.
//
// Two separate properties are at stake:
//
//   - PARENT-CHAIN CLOSURE makes a reply renderable.
//   - THREAD COMPLETENESS is what foldResolvedThreads needs. Closure does NOT
//     provide it: older siblings and descendants of a retained reply stay outside
//     the window.
//
// completeCommentThreads now handles both: it restores a whole affected thread
// within explicit budgets or drops that thread as one unit. A completed default
// window is therefore safe to fold even though the endpoint still advertises
// that unrelated older comments were truncated.

// seedCommentRow inserts one comment at an exact timestamp and returns its id.
// resolvedAt marks it as the thread's resolution when non-nil.
func seedCommentRow(t *testing.T, issueID string, at time.Time, content string, parentID *string, resolvedAt *time.Time) string {
	t.Helper()
	var id string
	err := testPool.QueryRow(context.Background(), `
		INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, type,
		                     created_at, updated_at, parent_id, resolved_at, resolved_by_type, resolved_by_id)
		VALUES ($1, $2, 'member', $3, $4, 'comment', $5, $5, $6, $7,
		        CASE WHEN $7::timestamptz IS NULL THEN NULL ELSE 'member' END,
		        CASE WHEN $7::timestamptz IS NULL THEN NULL ELSE $3::uuid END)
		RETURNING id
	`, issueID, testWorkspaceID, testUserID, content, at, parentID, resolvedAt).Scan(&id)
	if err != nil {
		t.Fatalf("seed comment %q: %v", content, err)
	}
	return id
}

// assertNoOrphanCommentRows pins the invariant the UI depends on: every returned
// reply's parent is in the same response.
func assertNoOrphanCommentRows(t *testing.T, rows []CommentResponse) {
	t.Helper()
	present := make(map[string]struct{}, len(rows))
	for _, c := range rows {
		present[c.ID] = struct{}{}
	}
	for _, c := range rows {
		if c.ParentID == nil || *c.ParentID == "" {
			continue
		}
		if _, ok := present[*c.ParentID]; !ok {
			t.Errorf("comment %s references parent %s absent from the response", c.ID, *c.ParentID)
		}
	}
}

// TestListComments_ExactlyAtCapStillFolds pins the probe read. An issue holding
// exactly commentHardCap comments is complete, so the fold must still run —
// inferring truncation from the row count would silently stop folding here.
func TestListComments_ExactlyAtCapStillFolds(t *testing.T) {
	shrinkListCapsForTest(t)
	issueID := createIssueForTimeline(t, "exactly at cap still folds")

	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	rootID := seedCommentRow(t, issueID, base, "root question", nil, nil)
	seedCommentRow(t, issueID, base.Add(time.Second), "chatter", &rootID, nil)
	resolvedAt := base.Add(2 * time.Second)
	seedCommentRow(t, issueID, resolvedAt, "the conclusion", &rootID, &resolvedAt)
	// Fill to exactly the cap.
	bulkSeedComments(t, issueID, base.Add(time.Minute), commentHardCap-3)

	w, rows := listComments(t, issueID, "fold=true")
	if rows == nil {
		t.Fatal("ListComments returned no rows")
	}
	if got := w.Header().Get(HeaderCommentsTruncated); got != "" {
		t.Errorf("%s = %q, want unset at exact cap", HeaderCommentsTruncated, got)
	}
	var root *CommentResponse
	for i := range rows {
		if rows[i].ID == rootID {
			root = &rows[i]
		}
	}
	if root == nil {
		t.Fatal("thread root missing")
	}
	if root.ThreadResolved == nil || !*root.ThreadResolved {
		t.Error("thread_resolved not set: exactly-at-cap is complete, so the fold must run")
	}
}

// TestListComments_TruncatedCompleteThreadStillFolds covers the review finding. The
// resolution reply is inside the window while older ordinary replies on the same
// thread are outside it. completeCommentThreads restores those replies before
// folding, so folded_count reflects the complete thread rather than a partial
// window.
func TestListComments_TruncatedCompleteThreadStillFolds(t *testing.T) {
	shrinkListCapsForTest(t)
	issueID := createIssueForTimeline(t, "truncated complete thread still folds")

	base := time.Now().UTC().Add(-4 * time.Hour).Truncate(time.Second)
	rootID := seedCommentRow(t, issueID, base, "root question", nil, nil)
	// Older ordinary replies that the window will cut away.
	for i := 0; i < 3; i++ {
		seedCommentRow(t, issueID, base.Add(time.Duration(i+1)*time.Second), "old reply", &rootID, nil)
	}

	// Push root + the old replies out of the newest-cap window.
	bulkSeedComments(t, issueID, base.Add(time.Minute), commentHardCap+50)

	// Inside the window: an ordinary reply the fold would discard, plus the
	// resolution that would make the fold fire.
	now := time.Now().UTC().Truncate(time.Second)
	keptReplyID := seedCommentRow(t, issueID, now, "fresh ordinary reply", &rootID, nil)
	resolvedAt := now.Add(time.Second)
	conclusionID := seedCommentRow(t, issueID, resolvedAt, "the conclusion", &rootID, &resolvedAt)

	w, rows := listComments(t, issueID, "fold=true")
	if rows == nil {
		t.Fatal("ListComments returned no rows")
	}
	if got := w.Header().Get(HeaderCommentsTruncated); got != "true" {
		t.Errorf("%s = %q, want true", HeaderCommentsTruncated, got)
	}

	byID := make(map[string]CommentResponse, len(rows))
	for _, c := range rows {
		byID[c.ID] = c
	}

	// Thread completion restores the root and every old reply before folding.
	root, ok := byID[rootID]
	if !ok {
		t.Fatal("the old thread root was not backfilled")
	}
	if _, ok := byID[conclusionID]; !ok {
		t.Error("the resolution reply is missing")
	}
	if _, ok := byID[keptReplyID]; ok {
		t.Error("fresh ordinary reply was not folded from a completed resolved thread")
	}
	if root.ThreadResolved == nil || !*root.ThreadResolved {
		t.Error("thread_resolved missing after the truncated window was completed")
	}
	if root.FoldedCount == nil {
		t.Error("folded_count missing, want 4 complete ordinary replies")
	} else if *root.FoldedCount != 4 {
		t.Errorf("folded_count = %d, want 4 complete ordinary replies", *root.FoldedCount)
	}
	assertNoOrphanCommentRows(t, rows)
}

// TestListComments_RootResolvedTruncatedUsesCompleteFoldedCount is the
// root-resolved variant: completion restores all six replies before folding.
func TestListComments_RootResolvedTruncatedUsesCompleteFoldedCount(t *testing.T) {
	shrinkListCapsForTest(t)
	issueID := createIssueForTimeline(t, "root resolved truncated")

	base := time.Now().UTC().Add(-4 * time.Hour).Truncate(time.Second)
	resolvedAt := base
	rootID := seedCommentRow(t, issueID, base, "settled topic", nil, &resolvedAt)
	for i := 0; i < 5; i++ {
		seedCommentRow(t, issueID, base.Add(time.Duration(i+1)*time.Second), "old reply", &rootID, nil)
	}

	bulkSeedComments(t, issueID, base.Add(time.Minute), commentHardCap+50)
	seedCommentRow(t, issueID, time.Now().UTC().Truncate(time.Second), "fresh reply", &rootID, nil)

	w, rows := listComments(t, issueID, "fold=true")
	if rows == nil {
		t.Fatal("ListComments returned no rows")
	}
	if got := w.Header().Get(HeaderCommentsTruncated); got != "true" {
		t.Errorf("%s = %q, want true", HeaderCommentsTruncated, got)
	}
	foundRoot := false
	for _, c := range rows {
		if c.ID != rootID {
			continue
		}
		foundRoot = true
		if c.FoldedCount == nil {
			t.Error("folded_count missing, want all 6 replies")
		} else if *c.FoldedCount != 6 {
			t.Errorf("folded_count = %d, want all 6 replies", *c.FoldedCount)
		}
		if c.ThreadResolved == nil || !*c.ThreadResolved {
			t.Error("thread_resolved missing after completion")
		}
	}
	if !foundRoot {
		t.Fatal("resolved root missing")
	}
	assertNoOrphanCommentRows(t, rows)
}

// TestListComments_RootsOnlyHardCapKeepsNewestRoots pins the roots-only window:
// the API must not retain the oldest commentHardCap roots and silently lose new
// discussion.
func TestListComments_RootsOnlyHardCapKeepsNewestRoots(t *testing.T) {
	shrinkListCapsForTest(t)
	issueID := createIssueForTimeline(t, "roots only keeps newest")

	base := time.Now().UTC().Add(-4 * time.Hour).Truncate(time.Second)
	oldestID := seedCommentRow(t, issueID, base, "oldest root", nil, nil)
	bulkSeedComments(t, issueID, base.Add(time.Second), commentHardCap+20)
	newestID := seedCommentRow(t, issueID, base.Add(2*time.Hour), "newest root", nil, nil)

	w, rows := listComments(t, issueID, "roots_only=true")
	if rows == nil {
		t.Fatal("ListComments returned no rows")
	}
	if got := w.Header().Get(HeaderCommentsTruncated); got != "true" {
		t.Errorf("%s = %q, want true", HeaderCommentsTruncated, got)
	}
	if len(rows) != commentHardCap {
		t.Fatalf("root count = %d, want %d", len(rows), commentHardCap)
	}
	present := make(map[string]struct{}, len(rows))
	for _, row := range rows {
		present[row.ID] = struct{}{}
	}
	if _, ok := present[oldestID]; ok {
		t.Error("oldest root survived the newest-root cap")
	}
	if _, ok := present[newestID]; !ok {
		t.Error("newest root was dropped by the roots-only cap")
	}
}

// TestListComments_RootsOnlyCursorReadsPastTheCap pins the root cursor: the
// window's oldest root, at full timestamp precision, reads the roots the cap
// left out, so every root is reachable exactly once even when several share a
// second.
func TestListComments_RootsOnlyCursorReadsPastTheCap(t *testing.T) {
	shrinkListCapsForTest(t)
	issueID := createIssueForTimeline(t, "roots only cursor")

	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	var want []string
	for i := 0; i < 2*commentHardCap+5; i++ {
		want = append(want, seedCommentRow(t, issueID, base.Add(time.Duration(i)*time.Millisecond), "root", nil, nil))
	}

	var pages [][]string
	query := "roots_only=true"
	for len(pages) < 10 {
		w, rows := listComments(t, issueID, query)
		if rows == nil {
			t.Fatalf("query %q failed: %d %s", query, w.Code, w.Body.String())
		}
		pages = append(pages, ids(rows))
		before, beforeID := nextThreadCursor(w)
		if before == "" {
			break
		}
		if beforeID != rows[0].ID {
			t.Fatalf("cursor id = %s, want the window's oldest root %s", beforeID, rows[0].ID)
		}
		query = "roots_only=true&" + cursorQuery(0, before, beforeID)
	}
	if len(pages) != 3 {
		t.Fatalf("read %d windows, want 3 for %d roots under a cap of %d", len(pages), len(want), commentHardCap)
	}
	var got []string
	for i := len(pages) - 1; i >= 0; i-- {
		got = append(got, pages[i]...)
	}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("windows joined to %d roots, want all %d once and in order", len(got), len(want))
	}
}

func TestListComments_RootsOnlyExactCapIsNotTruncated(t *testing.T) {
	shrinkListCapsForTest(t)
	issueID := createIssueForTimeline(t, "roots only exact cap")
	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	bulkSeedComments(t, issueID, base, commentHardCap)

	w, rows := listComments(t, issueID, "roots_only=true")
	if len(rows) != commentHardCap {
		t.Fatalf("root count = %d, want %d", len(rows), commentHardCap)
	}
	if got := w.Header().Get(HeaderCommentsTruncated); got != "" {
		t.Errorf("%s = %q, want unset at exact cap", HeaderCommentsTruncated, got)
	}
}

// TestListComments_UntailedThreadHardCapKeepsNewestReplies proves that a plain
// --thread read cannot lose the newest resolution reply. The returned thread is
// partial, so fold must remain suppressed even though the resolution is visible.
func TestListComments_UntailedThreadHardCapKeepsNewestReplies(t *testing.T) {
	shrinkListCapsForTest(t)
	issueID := createIssueForTimeline(t, "thread keeps newest replies")

	base := time.Now().UTC().Add(-4 * time.Hour).Truncate(time.Second)
	rootID := seedCommentRow(t, issueID, base, "thread root", nil, nil)
	oldestReplyID := seedCommentRow(t, issueID, base.Add(time.Second), "oldest reply", &rootID, nil)
	bulkSeedReplies(t, issueID, rootID, base.Add(2*time.Second), commentHardCap)
	resolvedAt := base.Add(2 * time.Hour)
	newestReplyID := seedCommentRow(t, issueID, resolvedAt, "newest resolution", &rootID, &resolvedAt)

	w, rows := listComments(t, issueID, "thread="+rootID+"&fold=true")
	if rows == nil {
		t.Fatal("ListComments returned no rows")
	}
	if got := w.Header().Get(HeaderCommentsTruncated); got != "true" {
		t.Errorf("%s = %q, want true", HeaderCommentsTruncated, got)
	}
	if len(rows) != commentHardCap {
		t.Fatalf("thread row count = %d, want %d", len(rows), commentHardCap)
	}
	present := make(map[string]CommentResponse, len(rows))
	for _, row := range rows {
		present[row.ID] = row
	}
	if _, ok := present[rootID]; !ok {
		t.Error("thread root missing")
	}
	if _, ok := present[oldestReplyID]; ok {
		t.Error("oldest reply survived the newest-reply cap")
	}
	if _, ok := present[newestReplyID]; !ok {
		t.Error("newest resolution reply was dropped")
	}
	if root := present[rootID]; root.ThreadResolved != nil || root.FoldedCount != nil {
		t.Error("partial oversized thread was folded")
	}
}

func TestListComments_UntailedThreadExactCapStillFolds(t *testing.T) {
	shrinkListCapsForTest(t)
	issueID := createIssueForTimeline(t, "thread exact cap still folds")

	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	resolvedAt := base
	rootID := seedCommentRow(t, issueID, base, "resolved root", nil, &resolvedAt)
	bulkSeedReplies(t, issueID, rootID, base.Add(time.Second), commentHardCap-1)

	w, rows := listComments(t, issueID, "thread="+rootID+"&fold=true")
	if got := w.Header().Get(HeaderCommentsTruncated); got != "" {
		t.Errorf("%s = %q, want unset at exact cap", HeaderCommentsTruncated, got)
	}
	if len(rows) != 1 || rows[0].ID != rootID {
		t.Fatalf("exact-cap resolved thread did not fold to its root: ids=%v", ids(rows))
	}
	if rows[0].FoldedCount == nil || *rows[0].FoldedCount != commentHardCap-1 {
		t.Fatalf("folded_count = %v, want %d", rows[0].FoldedCount, commentHardCap-1)
	}
}

// TestListComments_DeepChainBeyondBudgetPreservesNewestRepliesAndPagesCompletely
// exercises the depth budget on ListComments. When a verified same-tenant reply
// chain is deeper than commentThreadMaxDepth, ListComments must stay bounded,
// retain the window's replies (advertising X-Comments-Context-Incomplete), and
// yield every comment across --before pages without dropping the newest page to [].
func TestListComments_DeepChainBeyondBudgetPreservesNewestRepliesAndPagesCompletely(t *testing.T) {
	shrinkListCapsForTest(t)
	issueID := createIssueForTimeline(t, "deep chain beyond budget")

	base := time.Now().UTC().Add(-6 * time.Hour).Truncate(time.Second)
	totalChain := commentDefaultListLimit + commentThreadMaxDepth + 5
	var chainIDs []string
	var parent *string
	for i := 0; i < totalChain; i++ {
		id := seedCommentRow(t, issueID, base.Add(time.Duration(i)*time.Second), "chain link", parent, nil)
		chainIDs = append(chainIDs, id)
		p := id
		parent = &p
	}
	deepReplyID := chainIDs[len(chainIDs)-1]

	w, rows := listComments(t, issueID, "fold=true")
	if len(rows) == 0 {
		t.Fatal("deep same-tenant reply chain dropped the newest page to []")
	}
	if len(rows) > commentDefaultListLimit+commentThreadContextBudget {
		t.Errorf("returned %d comments, exceeds the provable bound of %d",
			len(rows), commentDefaultListLimit+commentThreadContextBudget)
	}
	if got := w.Header().Get(HeaderCommentsContextIncomplete); got != "true" {
		t.Errorf("%s = %q, want true", HeaderCommentsContextIncomplete, got)
	}
	foundDeep := false
	seenAcrossPages := make(map[string]struct{})
	for _, c := range rows {
		seenAcrossPages[c.ID] = struct{}{}
		if c.ID == deepReplyID {
			foundDeep = true
		}
	}
	if !foundDeep {
		t.Error("newest deep reply was omitted from the first page")
	}

	before, beforeID := nextThreadCursor(w)
	for steps := 0; before != "" && steps < 10; steps++ {
		wp, pageRows := listComments(t, issueID, "fold=true&"+cursorQuery(0, before, beforeID))
		for _, c := range pageRows {
			seenAcrossPages[c.ID] = struct{}{}
		}
		before, beforeID = nextThreadCursor(wp)
	}
	if len(seenAcrossPages) != len(chainIDs) {
		t.Fatalf("cursor walk visited %d unique comments, want all %d", len(seenAcrossPages), len(chainIDs))
	}
}

// TestListComments_SharedAncestorFetchedOnce checks the dedup in the walk: many
// replies pointing at one old root must not duplicate that root.
func TestListComments_SharedAncestorFetchedOnce(t *testing.T) {
	shrinkListCapsForTest(t)
	issueID := createIssueForTimeline(t, "shared ancestor")

	base := time.Now().UTC().Add(-4 * time.Hour).Truncate(time.Second)
	rootID := seedCommentRow(t, issueID, base, "shared root", nil, nil)
	bulkSeedComments(t, issueID, base.Add(time.Minute), commentHardCap+50)

	now := time.Now().UTC().Truncate(time.Second)
	var replies []string
	for i := 0; i < 3; i++ {
		replies = append(replies, seedCommentRow(t, issueID, now.Add(time.Duration(i)*time.Second), "sibling reply", &rootID, nil))
	}

	_, rows := listComments(t, issueID, "")
	if rows == nil {
		t.Fatal("ListComments returned no rows")
	}

	seen := 0
	present := make(map[string]struct{}, len(rows))
	for _, c := range rows {
		present[c.ID] = struct{}{}
		if c.ID == rootID {
			seen++
		}
	}
	if seen != 1 {
		t.Errorf("shared root appears %d times, want exactly 1", seen)
	}
	for _, id := range replies {
		if _, ok := present[id]; !ok {
			t.Errorf("reply %s missing", id)
		}
	}
	assertNoOrphanCommentRows(t, rows)
}

// TestListComments_CrossIssueParentNeverCrossesBoundary is the negative tenant
// test. parent_id carries a foreign key to comment(id) but NOT to a matching
// issue, so a stray cross-issue parent reference is representable in stored data.
// The walk filters on issue_id and workspace_id at every level, so the foreign
// comment must never appear and the anomalous reply must be pruned.
func TestListComments_CrossIssueParentNeverCrossesBoundary(t *testing.T) {
	shrinkListCapsForTest(t)
	otherIssueID := createIssueForTimeline(t, "other issue")
	issueID := createIssueForTimeline(t, "cross issue parent")

	foreignID := seedCommentRow(t, otherIssueID, time.Now().UTC().Add(-time.Hour).Truncate(time.Second),
		"comment belonging to another issue", nil, nil)

	base := time.Now().UTC().Add(-4 * time.Hour).Truncate(time.Second)
	bulkSeedComments(t, issueID, base, commentHardCap+50)
	// A reply in THIS issue whose parent lives in the other issue.
	strayID := seedCommentRow(t, issueID, time.Now().UTC().Truncate(time.Second),
		"reply with a foreign parent", &foreignID, nil)

	_, rows := listComments(t, issueID, "")
	if rows == nil {
		t.Fatal("ListComments returned no rows")
	}

	for _, c := range rows {
		if c.ID == foreignID {
			t.Error("a comment from another issue leaked into this issue's response")
		}
		if c.ID == strayID {
			t.Error("the reply with an out-of-issue parent was returned as an orphan")
		}
	}
	assertNoOrphanCommentRows(t, rows)
}

// TestListComments_CrossWorkspaceParentNeverCrossesBoundary independently pins
// the workspace predicate. The parent deliberately carries the target issue_id
// but a different workspace_id, so retaining issue_id filtering while removing
// workspace_id filtering must still make this test fail.
func TestListComments_CrossWorkspaceParentNeverCrossesBoundary(t *testing.T) {
	shrinkListCapsForTest(t)
	ctx := context.Background()
	issueID := createIssueForTimeline(t, "cross workspace parent")

	var otherWorkspaceID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO workspace (name, slug, description, issue_prefix)
		VALUES ('Comment parent boundary', 'comment-parent-boundary-' || gen_random_uuid()::text,
		        'Foreign workspace', 'CPB')
		RETURNING id
	`).Scan(&otherWorkspaceID); err != nil {
		t.Fatalf("insert foreign workspace: %v", err)
	}

	var foreignID string
	t.Cleanup(func() {
		if foreignID != "" {
			// Deleting the foreign parent cascades to the anomalous reply below.
			testPool.Exec(ctx, `DELETE FROM comment WHERE id = $1`, foreignID)
		}
		testPool.Exec(ctx, testutil.DeleteWorkspaceByID, otherWorkspaceID)
	})
	if err := testPool.QueryRow(ctx, `
		INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, type,
		                     created_at, updated_at)
		VALUES ($1, $2, 'member', $3, 'comment belonging to another workspace', 'comment',
		        $4, $4)
		RETURNING id
	`, issueID, otherWorkspaceID, testUserID, time.Now().UTC().Add(-time.Hour)).Scan(&foreignID); err != nil {
		t.Fatalf("seed foreign-workspace comment: %v", err)
	}

	base := time.Now().UTC().Add(-4 * time.Hour).Truncate(time.Second)
	bulkSeedComments(t, issueID, base, commentHardCap+50)
	strayID := seedCommentRow(
		t,
		issueID,
		time.Now().UTC().Truncate(time.Second),
		"reply with a foreign-workspace parent",
		&foreignID,
		nil,
	)

	_, rows := listComments(t, issueID, "")
	if rows == nil {
		t.Fatal("ListComments returned no rows")
	}

	for _, c := range rows {
		if c.ID == foreignID {
			t.Error("a comment from another workspace leaked into this workspace's response")
		}
		if c.ID == strayID {
			t.Error("the reply with an out-of-workspace parent was returned as an orphan")
		}
	}
	assertNoOrphanCommentRows(t, rows)
}

// TestListComments_CrossWorkspaceDescendantNeverCrossesBoundary covers the
// downward half of completeCommentThreads. The restored root belongs to this
// workspace, but one of its stored children does not; the batched descendant
// query must not pull that child into the response.
func TestListComments_CrossWorkspaceDescendantNeverCrossesBoundary(t *testing.T) {
	shrinkListCapsForTest(t)
	ctx := context.Background()
	issueID := createIssueForTimeline(t, "cross workspace descendant")

	var otherWorkspaceID string
	if err := testPool.QueryRow(ctx, `
		INSERT INTO workspace (name, slug, description, issue_prefix)
		VALUES ('Comment descendant boundary', 'comment-descendant-boundary-' || gen_random_uuid()::text,
		        'Foreign workspace', 'CDB')
		RETURNING id
	`).Scan(&otherWorkspaceID); err != nil {
		t.Fatalf("insert foreign workspace: %v", err)
	}

	base := time.Now().UTC().Add(-4 * time.Hour).Truncate(time.Second)
	rootID := seedCommentRow(t, issueID, base, "old local root", nil, nil)
	var foreignChildID string
	t.Cleanup(func() {
		if foreignChildID != "" {
			testPool.Exec(ctx, `DELETE FROM comment WHERE id = $1`, foreignChildID)
		}
		testPool.Exec(ctx, testutil.DeleteWorkspaceByID, otherWorkspaceID)
	})
	if err := testPool.QueryRow(ctx, `
		INSERT INTO comment (issue_id, workspace_id, author_type, author_id, content, type,
		                     created_at, updated_at, parent_id)
		VALUES ($1, $2, 'member', $3, 'foreign-workspace child', 'comment', $4, $4, $5)
		RETURNING id
	`, issueID, otherWorkspaceID, testUserID, base.Add(time.Second), rootID).Scan(&foreignChildID); err != nil {
		t.Fatalf("seed foreign-workspace child: %v", err)
	}

	bulkSeedComments(t, issueID, base.Add(time.Minute), commentHardCap+50)
	freshReplyID := seedCommentRow(
		t,
		issueID,
		time.Now().UTC().Truncate(time.Second),
		"fresh local reply",
		&rootID,
		nil,
	)

	_, rows := listComments(t, issueID, "")
	if rows == nil {
		t.Fatal("ListComments returned no rows")
	}

	present := make(map[string]struct{}, len(rows))
	for _, c := range rows {
		present[c.ID] = struct{}{}
	}
	if _, leaked := present[foreignChildID]; leaked {
		t.Error("a descendant from another workspace leaked into the response")
	}
	if _, ok := present[rootID]; !ok {
		t.Error("the same-workspace root was not restored")
	}
	if _, ok := present[freshReplyID]; !ok {
		t.Error("the same-workspace fresh reply is missing")
	}
	assertNoOrphanCommentRows(t, rows)
}

func TestListComments_DefaultLimitBoundsUnscopedReadsAndHonorsExplicitLimit(t *testing.T) {
	if commentDefaultListLimit != 200 || commentHardCap != 2000 {
		t.Fatalf("production caps = (%d, %d), want (200, 2000)", commentDefaultListLimit, commentHardCap)
	}
	shrinkListCapsForTest(t)
	commentDefaultListLimit = 10
	commentHardCap = 30

	issueID := createIssueForTimeline(t, "default limit vs explicit limit")
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)
	var allIDs []string
	for i := 0; i < 25; i++ {
		allIDs = append(allIDs, seedCommentRow(t, issueID, base.Add(time.Duration(i)*time.Second), "entry", nil, nil))
	}

	w, rows := listComments(t, issueID, "fold=true")
	if len(rows) != 10 {
		t.Fatalf("default list len = %d, want 10", len(rows))
	}
	if got := w.Header().Get(HeaderCommentsTruncated); got != "true" {
		t.Errorf("%s = %q, want true", HeaderCommentsTruncated, got)
	}
	nb, nbid := nextThreadCursor(w)
	if nb == "" || nbid != allIDs[15] {
		t.Fatalf("cursor = (%q, %q), want oldest retained row %s", nb, nbid, allIDs[15])
	}
	eqIDs(t, ids(rows), allIDs[15:], "newest 10 comments")

	// Explicit ?limit= expands up to commentHardCap.
	wFull, rowsFull := listComments(t, issueID, "limit=25&fold=true")
	if len(rowsFull) != 25 {
		t.Fatalf("explicit limit=25 len = %d, want 25", len(rowsFull))
	}
	if got := wFull.Header().Get(HeaderCommentsTruncated); got != "" {
		t.Errorf("limit=25 %s = %q, want unset", HeaderCommentsTruncated, got)
	}
}

// TestListComments_OversizedCutThreadPreservesRootAndNewestReplies guards
// against the drop-whole-thread failure mode when a single long discussion
// exceeds window + sibling budget: the response must keep the thread root and
// newest replies (never returning []), leave the partial mega-thread unfolded,
// and still fold unrelated complete resolved threads inside the window.
func TestListComments_OversizedCutThreadPreservesRootAndNewestReplies(t *testing.T) {
	shrinkListCapsForTest(t)
	commentDefaultListLimit = 10
	commentDefaultThreadSiblingBudget = 5

	issueID := createIssueForTimeline(t, "oversized single thread")
	base := time.Now().UTC().Add(-4 * time.Hour).Truncate(time.Second)

	megaRootID := seedCommentRow(t, issueID, base, "mega thread root", nil, nil)
	oldestReplyID := seedCommentRow(t, issueID, base.Add(time.Second), "oldest mega reply", &megaRootID, nil)
	// 20 older replies exceed commentDefaultThreadSiblingBudget (5), so full
	// sibling backfill cannot complete the thread.
	for i := 0; i < 20; i++ {
		resolvedAt := base.Add(time.Duration(i+2) * time.Second)
		var resPtr *time.Time
		if i == 10 {
			resPtr = &resolvedAt
		}
		seedCommentRow(t, issueID, resolvedAt, "older mega reply", &megaRootID, resPtr)
	}

	// Inside the newest-10 window: one complete resolved 3-comment thread, plus
	// 7 fresh replies on the mega-thread.
	winStart := base.Add(time.Hour)
	smallRootID := seedCommentRow(t, issueID, winStart, "small thread root", nil, nil)
	smallChatterID := seedCommentRow(t, issueID, winStart.Add(time.Second), "small chatter", &smallRootID, nil)
	smallConclusionAt := winStart.Add(2 * time.Second)
	smallConclusionID := seedCommentRow(t, issueID, smallConclusionAt, "small conclusion", &smallRootID, &smallConclusionAt)

	var freshMegaReplies []string
	for i := 0; i < 7; i++ {
		freshMegaReplies = append(freshMegaReplies, seedCommentRow(
			t, issueID, winStart.Add(time.Duration(10+i)*time.Second), "fresh mega reply", &megaRootID, nil,
		))
	}

	w, rows := listComments(t, issueID, "fold=true")
	if len(rows) == 0 {
		t.Fatal("oversized cut thread returned an empty comment list")
	}
	if got := w.Header().Get(HeaderCommentsTruncated); got != "true" {
		t.Errorf("%s = %q, want true", HeaderCommentsTruncated, got)
	}
	assertNoOrphanCommentRows(t, rows)

	// Expected: megaRoot (1) + smallRoot + smallConclusion (2, smallChatter folded) + 7 fresh mega replies = 10 rows.
	if len(rows) != 10 {
		t.Fatalf("returned %d rows, want 10 (bounded by window + restored root, minus folded chatter)", len(rows))
	}
	present := byID(rows)
	if _, ok := present[megaRootID]; !ok {
		t.Fatal("mega thread root was not preserved")
	}
	if _, ok := present[oldestReplyID]; ok {
		t.Error("oldest mega reply outside window should not have been backfilled")
	}
	for _, id := range freshMegaReplies {
		if _, ok := present[id]; !ok {
			t.Errorf("fresh mega reply %s missing", id)
		}
	}
	// Partial mega-thread must not invent fold metadata.
	assertNotFolded(t, present[megaRootID], "partial mega-thread root")
	// Complete resolved thread inside the window still folds normally.
	if _, ok := present[smallChatterID]; ok {
		t.Error("complete resolved thread inside window did not fold its chatter reply")
	}
	if _, ok := present[smallConclusionID]; !ok {
		t.Error("complete resolved thread lost its conclusion")
	}
	assertFolded(t, present[smallRootID], 1, "complete resolved thread inside window")
}

func TestListComments_DefaultWindowCursorPaginatesOlderComments(t *testing.T) {
	shrinkListCapsForTest(t)
	commentDefaultListLimit = 4

	issueID := createIssueForTimeline(t, "default cursor paging")
	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	var want []string
	for i := 0; i < 10; i++ {
		want = append(want, seedCommentRow(t, issueID, base.Add(time.Duration(i)*time.Millisecond), "row", nil, nil))
	}

	var pages [][]string
	query := "fold=true"
	for len(pages) < 10 {
		w, rows := listComments(t, issueID, query)
		if rows == nil {
			t.Fatalf("query %q failed: %d %s", query, w.Code, w.Body.String())
		}
		assertNoOrphanCommentRows(t, rows)
		pages = append(pages, ids(rows))
		before, beforeID := nextThreadCursor(w)
		if before == "" {
			if got := w.Header().Get(HeaderCommentsTruncated); got != "" {
				t.Errorf("final page advertised %s=%q", HeaderCommentsTruncated, got)
			}
			break
		}
		query = "fold=true&" + cursorQuery(0, before, beforeID)
	}
	if len(pages) != 3 {
		t.Fatalf("read %d pages, want 3 for 10 comments at window 4", len(pages))
	}
	var got []string
	for i := len(pages) - 1; i >= 0; i-- {
		got = append(got, pages[i]...)
	}
	eqIDs(t, got, want, "cursor-paged full set")
}

func TestListComments_UnresolvedFlatThreadDoesNotInflateSmallLimitWithSiblings(t *testing.T) {
	shrinkListCapsForTest(t)
	issueID := createIssueForTimeline(t, "flat thread small limit")
	base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)

	rootID := seedCommentRow(t, issueID, base, "root", nil, nil)
	var replies []string
	for i := 0; i < 5; i++ {
		replies = append(replies, seedCommentRow(t, issueID, base.Add(time.Duration(i+1)*time.Second), "flat reply", &rootID, nil))
	}

	_, rows := listComments(t, issueID, "limit=1&fold=true")
	// Only the newest reply plus its restored root should be returned, not all 4 older siblings.
	eqIDs(t, ids(rows), []string{rootID, replies[4]}, "limit=1 on flat unresolved thread")
}

// TestListComments_DeepChainUsesBoundedSQLRoundTrips reproduces the 264-comment
// nested reply chain benchmark (window 200 + max ancestor depth 64). Previously
// ListComments ran 130 comment SQL queries (1 window + 64 ancestor + 65
// descendant — even when fold=false discarded the descendant walk). With
// batched recursive CTEs and the upfront !fold check, fold=false runs 2 comment
// queries and fold=true runs 3.
func TestListComments_DeepChainUsesBoundedSQLRoundTrips(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	issueID := createIssueForTimeline(t, "264-deep chain SQL budget")
	base := time.Now().UTC().Add(-6 * time.Hour).Truncate(time.Second)

	const totalChain = 264
	if _, err := testPool.Exec(context.Background(), `
		WITH RECURSIVE chain(idx, id, parent_id) AS (
			SELECT 0, gen_random_uuid(), NULL::uuid
			UNION ALL
			SELECT idx + 1, gen_random_uuid(), id
			FROM chain
			WHERE idx < $5::int - 1
		)
		INSERT INTO comment (id, issue_id, workspace_id, author_type, author_id, content, type, created_at, updated_at, parent_id)
		SELECT id, $1, $2, 'member', $3, 'chain-' || idx, 'comment',
		       $4::timestamptz + (idx * interval '1 second'),
		       $4::timestamptz + (idx * interval '1 second'),
		       parent_id
		FROM chain
		ORDER BY idx ASC
	`, issueID, testWorkspaceID, testUserID, base, totalChain); err != nil {
		t.Fatalf("bulk seed %d-deep chain: %v", totalChain, err)
	}

	runAndRecord := func(rawQuery string) ([]CommentResponse, []string) {
		t.Helper()
		recReplica := &queryRecordingReplica{Pool: testPool}
		h := *testHandler
		h.ReadSelector = dbreader.New(h.Queries, recReplica, nil)

		target := "/api/issues/" + issueID + "/comments"
		if rawQuery != "" {
			target += "?" + rawQuery
		}
		req := withURLParam(newRequest(http.MethodGet, target, nil), "id", issueID)
		var rows []CommentResponse
		resp := testutil.Call(t, h.ListComments, req).Want(http.StatusOK)
		resp.JSON(&rows)
		return rows, recReplica.ran()
	}

	unfoldedRows, unfoldedQueries := runAndRecord("")
	if len(unfoldedRows) != totalChain {
		t.Fatalf("fold=false returned %d rows, want all %d", len(unfoldedRows), totalChain)
	}
	assertNoOrphanCommentRows(t, unfoldedRows)
	wantUnfolded := []string{"ListCommentsForIssue", "ListCommentAncestorsForIssue"}
	if !slices.Equal(unfoldedQueries, wantUnfolded) {
		t.Fatalf("fold=false comment SQL queries = %v (%d queries), want %v", unfoldedQueries, len(unfoldedQueries), wantUnfolded)
	}

	foldedRows, foldedQueries := runAndRecord("fold=true")
	if len(foldedRows) != totalChain {
		t.Fatalf("fold=true returned %d rows, want all %d", len(foldedRows), totalChain)
	}
	assertNoOrphanCommentRows(t, foldedRows)
	wantFolded := []string{"ListCommentsForIssue", "ListCommentAncestorsForIssue", "ListCommentDescendantsForRoots"}
	if !slices.Equal(foldedQueries, wantFolded) {
		t.Fatalf("fold=true comment SQL queries = %v (%d queries), want %v", foldedQueries, len(foldedQueries), wantFolded)
	}
}

// TestListComments_ThreadSinceOverCapContinuesViaTailCursorWithoutLosingOldestReplies
// pins the server half of --thread <id> --since <t> continuation when matching
// replies exceed commentHardCap: untailed thread+since keeps the newest
// commentHardCap-1 replies and sets X-Comments-Truncated, while re-reading with
// the original since + tail and paging --before recovers every matching reply
// including the oldest omitted ones.
func TestListComments_ThreadSinceOverCapContinuesViaTailCursorWithoutLosingOldestReplies(t *testing.T) {
	shrinkListCapsForTest(t)
	issueID := createIssueForTimeline(t, "thread since over cap continuation")
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)

	rootID := seedCommentRow(t, issueID, base, "thread root", nil, nil)
	since := base.Add(10 * time.Second)
	// One pre-since reply that must never match, followed by commentHardCap+1 post-since replies.
	preSinceID := seedCommentRow(t, issueID, base.Add(5*time.Second), "pre-since reply", &rootID, nil)
	var wantPostSince []string
	for i := 0; i < commentHardCap+1; i++ {
		wantPostSince = append(wantPostSince, seedCommentRow(
			t, issueID, since.Add(time.Duration(i+1)*time.Millisecond), "post-since reply", &rootID, nil,
		))
	}

	sinceParam := "since=" + since.UTC().Format(time.RFC3339Nano)
	w, untailed := listComments(t, issueID, "thread="+rootID+"&"+sinceParam)
	if got := w.Header().Get(HeaderCommentsTruncated); got != "true" {
		t.Fatalf("untailed thread+since %s = %q, want true", HeaderCommentsTruncated, got)
	}
	if len(untailed) != commentHardCap-1 {
		t.Fatalf("untailed thread+since count = %d, want newest %d replies", len(untailed), commentHardCap-1)
	}

	// Follow the CLI guidance: keep original since, add tail=7, and walk before/before_id.
	collected := make(map[string]struct{})
	query := "thread=" + rootID + "&" + sinceParam + "&tail=7"
	for page := 0; page < 10; page++ {
		wp, rows := listComments(t, issueID, query)
		for _, r := range rows {
			if r.ID == rootID {
				continue
			}
			collected[r.ID] = struct{}{}
		}
		nb, nbid := nextThreadCursor(wp)
		if nb == "" {
			break
		}
		query = "thread=" + rootID + "&" + sinceParam + "&tail=7&" + cursorQuery(0, nb, nbid)
	}
	if _, leaked := collected[preSinceID]; leaked {
		t.Error("pre-since reply leaked into post-since continuation")
	}
	if len(collected) != len(wantPostSince) {
		t.Fatalf("tail+before continuation recovered %d replies, want all %d (including oldest 2 omitted by untailed cap)", len(collected), len(wantPostSince))
	}
	for _, wantID := range wantPostSince {
		if _, ok := collected[wantID]; !ok {
			t.Errorf("missing post-since reply %s after tail+before continuation", wantID)
		}
	}
}

// TestListComments_SinceOverCapWithTiedBoundaryRecoversAllViaUnfoldedBeforePaging
// reproduces the plain --since timestamp-tie boundary: when rows #cap and
// #(cap+1) share the exact same whole-second created_at, advancing since to the
// last returned created_at would skip #(cap+1) under strict `>`. Dropping since
// and paging backward from the newest comments with fold=false (--full) down to
// the original since timestamp (deduplicating by id) recovers every row.
func TestListComments_SinceOverCapWithTiedBoundaryRecoversAllViaUnfoldedBeforePaging(t *testing.T) {
	shrinkListCapsForTest(t)
	commentDefaultListLimit = 7
	issueID := createIssueForTimeline(t, "plain since tied boundary continuation")
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)

	preSinceID := seedCommentRow(t, issueID, base, "pre-since", nil, nil)
	since := base.Add(5 * time.Second)

	var wantPostSince []string
	// First commentHardCap-1 comments at distinct seconds after since.
	for i := 0; i < commentHardCap-1; i++ {
		wantPostSince = append(wantPostSince, seedCommentRow(
			t, issueID, since.Add(time.Duration(i+1)*time.Second), "post-since", nil, nil,
		))
	}
	// Rows #commentHardCap and #(commentHardCap+1) share the exact same whole-second created_at.
	tiedAt := since.Add(time.Duration(commentHardCap) * time.Second)
	wantPostSince = append(wantPostSince,
		seedCommentRow(t, issueID, tiedAt, "tied-1", nil, nil),
		seedCommentRow(t, issueID, tiedAt, "tied-2", nil, nil),
	)

	sinceParam := "since=" + since.UTC().Format(time.RFC3339Nano)
	w, firstPage := listComments(t, issueID, sinceParam)
	if got := w.Header().Get(HeaderCommentsTruncated); got != "true" {
		t.Fatalf("since over cap %s = %q, want true", HeaderCommentsTruncated, got)
	}
	if len(firstPage) != commentHardCap {
		t.Fatalf("first since page count = %d, want %d", len(firstPage), commentHardCap)
	}

	collected := make(map[string]struct{}, len(wantPostSince))
	for _, c := range firstPage {
		collected[c.ID] = struct{}{}
	}

	// Follow the CLI guidance: drop --since, read unfolded (--full => no fold param),
	// and walk --before / --before-id down to the original since boundary.
	query := ""
	for page := 0; page < 10; page++ {
		wp, rows := listComments(t, issueID, query)
		reachedBoundary := false
		for _, r := range rows {
			ts, err := time.Parse(time.RFC3339Nano, r.CreatedAt)
			if err != nil {
				t.Fatalf("parse created_at %q: %v", r.CreatedAt, err)
			}
			if !ts.After(since) {
				reachedBoundary = true
				continue
			}
			collected[r.ID] = struct{}{}
		}
		nb, nbid := nextThreadCursor(wp)
		if nb == "" || reachedBoundary {
			break
		}
		query = cursorQuery(0, nb, nbid)
	}

	if _, leaked := collected[preSinceID]; leaked {
		t.Error("pre-since comment leaked past original since boundary")
	}
	if len(collected) != len(wantPostSince) {
		t.Fatalf("recovered %d post-since comments across tied timestamp boundary, want all %d", len(collected), len(wantPostSince))
	}
	for _, wantID := range wantPostSince {
		if _, ok := collected[wantID]; !ok {
			t.Errorf("missing post-since comment %s", wantID)
		}
	}
}
