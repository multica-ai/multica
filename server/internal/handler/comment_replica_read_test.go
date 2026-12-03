package handler

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// The comment list endpoint's roots-only scan and its default full list read
// the replica when one is configured, and so does the thread completion of a
// capped full list. Both still answer from primary when the replica is
// unreachable.
func TestIssueCommentListsReadFromReplica(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	shrinkListCapsForTest(t)
	base := time.Now().UTC().Add(-2 * time.Hour).Truncate(time.Second)

	scanIssueID := createIssueForTimeline(t, "replica comment roots")
	scanRootID := seedComment(t, scanIssueID, base, "scan root", nil)
	seedComment(t, scanIssueID, base.Add(time.Second), "scan reply", &scanRootID)

	// One more comment than the cap, with a fresh reply to the oldest root: the
	// newest window keeps the reply but not its root, which only the thread
	// completion restores.
	cappedIssueID := createIssueForTimeline(t, "replica comment capped list")
	oldRootID := seedComment(t, cappedIssueID, base, "old root", nil)
	bulkSeedComments(t, cappedIssueID, base.Add(time.Minute), commentHardCap)
	freshReplyID := seedComment(t, cappedIssueID, base.Add(time.Hour), "fresh reply", &oldRootID)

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

			var roots []CommentResponse
			req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+scanIssueID+"/comments?roots_only=true", nil), "id", scanIssueID)
			testutil.Call(t, h.ListComments, req).Want(http.StatusOK).JSON(&roots)
			if len(roots) != 1 || roots[0].ID != scanRootID || roots[0].ReplyCount == nil || *roots[0].ReplyCount != 1 {
				t.Fatalf("roots = %+v, want only root %s with one reply", roots, scanRootID)
			}

			var comments []CommentResponse
			req = withURLParam(newRequest(http.MethodGet, "/api/issues/"+cappedIssueID+"/comments", nil), "id", cappedIssueID)
			resp := testutil.Call(t, h.ListComments, req).Want(http.StatusOK)
			resp.JSON(&comments)
			if got := resp.Header().Get(HeaderCommentsTruncated); got != "true" {
				t.Fatalf("%s = %q, want true for a list over the cap", HeaderCommentsTruncated, got)
			}
			listed := ids(comments)
			if !slices.Contains(listed, oldRootID) || !slices.Contains(listed, freshReplyID) {
				t.Fatalf("capped list is missing the old root %s or its fresh reply %s", oldRootID, freshReplyID)
			}
			assertNoOrphanCommentRows(t, comments)
		})
	}

	ran := recording.ran()
	for _, name := range []string{
		"ListRootCommentsForIssue",
		"ListCommentsForIssue",
		"ListCommentsByIDsForIssue",
		"ListChildCommentsForParents",
	} {
		if !slices.Contains(ran, name) {
			t.Errorf("%s did not run on the replica; replica ran %v", name, ran)
		}
	}
}
