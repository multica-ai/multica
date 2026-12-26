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
// capped full list. Each still answers from primary when the replica is
// unreachable. A thread read stays on primary: comment edits take their
// expected revision from it.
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
		// Roles each list read is routed to, in order: one replica attempt,
		// plus the fallback when the replica is unreachable.
		roles []string
	}{
		{name: "replica", replica: recording, roles: []string{"replica"}},
		{name: "unreachable replica", replica: unreachable, roles: []string{"replica", "primary"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A fresh selector per read, so a connection failure in one mode
			// cannot open the circuit for the next and skip its replica
			// attempt.
			h := *testHandler
			routes := &readRouteRecorder{}
			fresh := func() *Handler {
				h.ReadSelector = dbreader.New(h.Queries, tc.replica, routes)
				return &h
			}

			var roots []CommentResponse
			req := withURLParam(newRequest(http.MethodGet, "/api/issues/"+scanIssueID+"/comments?roots_only=true", nil), "id", scanIssueID)
			testutil.Call(t, fresh().ListComments, req).Want(http.StatusOK).JSON(&roots)
			if len(roots) != 1 || roots[0].ID != scanRootID || roots[0].ReplyCount == nil || *roots[0].ReplyCount != 1 {
				t.Fatalf("roots = %+v, want only root %s with one reply", roots, scanRootID)
			}

			var comments []CommentResponse
			req = withURLParam(newRequest(http.MethodGet, "/api/issues/"+cappedIssueID+"/comments?fold=true", nil), "id", cappedIssueID)
			resp := testutil.Call(t, fresh().ListComments, req).Want(http.StatusOK)
			resp.JSON(&comments)
			if got := resp.Header().Get(HeaderCommentsTruncated); got != "true" {
				t.Fatalf("%s = %q, want true for a list over the cap", HeaderCommentsTruncated, got)
			}
			listed := ids(comments)
			if !slices.Contains(listed, oldRootID) || !slices.Contains(listed, freshReplyID) {
				t.Fatalf("capped list is missing the old root %s or its fresh reply %s", oldRootID, freshReplyID)
			}
			assertNoOrphanCommentRows(t, comments)

			var thread []CommentResponse
			req = withURLParam(newRequest(http.MethodGet, "/api/issues/"+scanIssueID+"/comments?thread="+scanRootID, nil), "id", scanIssueID)
			testutil.Call(t, fresh().ListComments, req).Want(http.StatusOK).JSON(&thread)
			if len(thread) != 2 || thread[0].ID != scanRootID {
				t.Fatalf("thread = %+v, want root %s and its reply", thread, scanRootID)
			}

			var want []string
			for _, business := range []string{"issue_comment_roots", "issue_comment_list"} {
				for _, role := range tc.roles {
					want = append(want, business+"/"+role)
				}
			}
			if !slices.Equal(routes.routes, want) {
				t.Fatalf("routes = %v, want %v", routes.routes, want)
			}
		})
	}

	ran := recording.ran()
	for _, name := range []string{
		"ListRootCommentsForIssue",
		"ListCommentsForIssue",
		"ListCommentAncestorsForIssue",
		"ListCommentDescendantsForRoots",
	} {
		if !slices.Contains(ran, name) {
			t.Errorf("%s did not run on the replica; replica ran %v", name, ran)
		}
	}
	if slices.Contains(ran, "ListThreadCommentsForIssuePaged") {
		t.Errorf("the thread read ran on the replica; it must read primary")
	}
}
