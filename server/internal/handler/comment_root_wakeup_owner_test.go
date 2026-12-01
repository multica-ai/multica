package handler

import (
	"context"
	"fmt"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// An issue wakeup anchored to a thread (--parent) only decides where the woken
// run replies. Its trigger_comment_id must not make the woken agent an owner of
// the member's root, or a plain reply in that thread starts both agents (#11890).
func TestConversationRootOwnersIgnoreWakeupThreadAnchor(t *testing.T) {
	if testHandler == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	leader := createHandlerTestAgent(t, "Wakeup anchor leader", nil)
	worker := createHandlerTestAgent(t, "Wakeup anchor worker", nil)
	issueID := dbfx.Issue(t, "Wakeup thread anchor")
	issue, err := testHandler.Queries.GetIssue(ctx, parseUUID(issueID))
	if err != nil {
		t.Fatal(err)
	}
	wakeupTask := func(rootID string, cols testutil.Cols) {
		t.Helper()
		base := testutil.Cols{
			"issue_id": issueID, "trigger_comment_id": rootID, "runtime_id": handlerTestRuntimeID(t), "status": "completed",
			"trigger_evidence_kind": "issue_wakeup", "trigger_evidence_ref_id": testutil.Raw("gen_random_uuid()"),
		}
		for k, v := range cols {
			base[k] = v
		}
		dbfx.Task(t, worker, base)
	}

	// The leader answered the member's root; a wakeup for the worker was then
	// anchored to the same thread and fired.
	rootID := dbfx.Comment(t, issueID, "Member root without a mention")
	dbfx.Task(t, leader, testutil.Cols{"issue_id": issueID, "trigger_comment_id": rootID, "runtime_id": handlerTestRuntimeID(t), "status": "completed"})
	wakeupTask(rootID, nil)
	root, err := testHandler.Queries.GetComment(ctx, parseUUID(rootID))
	if err != nil {
		t.Fatal(err)
	}
	got, owned := testHandler.routeConversationOwnersForRoot(ctx, issue, root, testUserID, commentTriggerComputeOptions{})
	if !owned || len(got) != 1 || uuidToString(got[0].Agent.ID) != leader {
		ids := make([]string, 0, len(got))
		for _, trigger := range got {
			ids = append(ids, uuidToString(trigger.Agent.ID))
		}
		t.Fatalf("owned=%t owners=%v, want only the leader %s", owned, ids, leader)
	}

	// A root whose only task is an anchored wakeup has no conversation owner.
	anchorOnlyID := dbfx.Comment(t, issueID, "Root only used as a wakeup anchor")
	wakeupTask(anchorOnlyID, nil)
	anchorOnly, err := testHandler.Queries.GetComment(ctx, parseUUID(anchorOnlyID))
	if err != nil {
		t.Fatal(err)
	}
	if got, owned := testHandler.routeConversationOwnersForRoot(ctx, issue, anchorOnly, testUserID, commentTriggerComputeOptions{}); owned || len(got) != 0 {
		t.Fatalf("anchor-only root invented an owner: owned=%t triggers=%d", owned, len(got))
	}

	// A member comment the wakeup run actually received still makes it the
	// owner: folded into the queued wakeup task, or delivered as a supplement.
	foldedID := dbfx.Comment(t, issueID, "Root folded into a queued wakeup")
	wakeupTask(anchorOnlyID, testutil.Cols{"coalesced_comment_ids": testutil.Raw(fmt.Sprintf("ARRAY['%s']::uuid[]", foldedID))})
	folded, err := testHandler.Queries.GetComment(ctx, parseUUID(foldedID))
	if err != nil {
		t.Fatal(err)
	}
	if got, owned := testHandler.routeConversationOwnersForRoot(ctx, issue, folded, testUserID, commentTriggerComputeOptions{}); !owned || len(got) != 1 || uuidToString(got[0].Agent.ID) != worker {
		t.Fatalf("root folded into a wakeup lost its owner: owned=%t triggers=%d", owned, len(got))
	}
}
