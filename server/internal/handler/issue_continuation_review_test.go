package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/eventcontract"
)

// The pair is armed by the create and assign writes, so these tests drive those
// two handlers rather than the armer: the failure being removed is a card that
// was created or re-assigned and never had a reviewer wired. Reading the pair
// back through GET /api/issues/<id>/wakeups is the same read the board does.

var continuationReviewSeq atomic.Int64

type reviewPairWorkspace struct {
	workspace string
	reviewer  string
	coder     string
	other     string
	// foreign is an agent this card is never assigned to: the armer must leave a
	// watcher it armed alone.
	foreign string
}

// newReviewPairWorkspace builds a workspace that names its reviewer, with a
// runtime and three agents (reviewer, coder, second coder). It is a workspace of
// its own because "who reviews" is a workspace setting, and the shared handler
// test workspace must keep its own settings for every other test.
func newReviewPairWorkspace(t *testing.T, settings func(r reviewPairWorkspace) map[string]any) reviewPairWorkspace {
	t.Helper()
	n := continuationReviewSeq.Add(1)
	wsID := dbfx.Workspace(t, fmt.Sprintf("review pair %d", n), fmt.Sprintf("review-pair-%d", n))
	dbfx.Member(t, wsID, testUserID, "owner")
	if err := testHandler.Queries.SeedIssueStatusEntries(context.Background(), parseUUID(wsID)); err != nil {
		t.Fatal(err)
	}
	runtimeID := dbfx.Runtime(t, fmt.Sprintf("review-pair-rt-%d", n), testutil.Cols{
		"workspace_id": wsID, "owner_id": testUserID,
	})
	agent := func(name string) string {
		return dbfx.Agent(t, name, runtimeID, testutil.Cols{"workspace_id": wsID, "owner_id": testUserID})
	}
	r := reviewPairWorkspace{
		workspace: wsID,
		reviewer:  agent(fmt.Sprintf("review-pair-reviewer-%d", n)),
		coder:     agent(fmt.Sprintf("review-pair-coder-%d", n)),
		other:     agent(fmt.Sprintf("review-pair-coder-b-%d", n)),
		foreign:   agent(fmt.Sprintf("review-pair-foreign-%d", n)),
	}
	raw, err := json.Marshal(settings(r))
	if err != nil {
		t.Fatal(err)
	}
	dbfx.Exec(t, "UPDATE workspace SET settings=$1::jsonb WHERE id=$2", string(raw), wsID)
	return r
}

func reviewerSetting(r reviewPairWorkspace) map[string]any {
	return map[string]any{service.WorkspaceSettingContinuationReviewReviewer: r.reviewer}
}

// createCard posts the card through POST /api/issues, the flow a person or an
// agent actually uses, and returns its id.
func (r reviewPairWorkspace) createCard(t *testing.T, title, assignee string) string {
	t.Helper()
	rec := httptest.NewRecorder()
	req := newRequest("POST", "/api/issues?workspace_id="+r.workspace, map[string]any{
		"title": title, "status": "todo", "assignee_type": "agent", "assignee_id": assignee,
	})
	req.Header.Set("X-Workspace-ID", r.workspace)
	testHandler.CreateIssue(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create card %d: %s", rec.Code, rec.Body.String())
	}
	var issue IssueResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &issue); err != nil {
		t.Fatal(err)
	}
	dbfx.Cleanup(t, "DELETE FROM agent_task_queue WHERE issue_id=$1", issue.ID)
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup_receipt WHERE wakeup_id IN(SELECT id FROM issue_wakeup WHERE issue_id=$1)", issue.ID)
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", issue.ID)
	dbfx.Cleanup(t, "DELETE FROM issue WHERE id=$1", issue.ID)
	return issue.ID
}

func (r reviewPairWorkspace) wakeups(t *testing.T, issueID string) []db.ListIssueWakeupsRow {
	t.Helper()
	rec := httptest.NewRecorder()
	req := newRequest("GET", "/api/issues/"+issueID+"/wakeups", nil)
	req.Header.Set("X-Workspace-ID", r.workspace)
	testHandler.ListIssueWakeups(rec, withURLParam(req, "id", issueID))
	if rec.Code != http.StatusOK {
		t.Fatalf("list wakeups %d: %s", rec.Code, rec.Body.String())
	}
	var rows []db.ListIssueWakeupsRow
	if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	return rows
}

// pairFromRead splits the board's own read into the two halves and fails on any
// other shape: zero halves is the un-armed card this change exists to remove, and
// more than one of either is the duplicate-watch failure.
func pairFromRead(t *testing.T, rows []db.ListIssueWakeupsRow) (forward, mirror db.ListIssueWakeupsRow) {
	t.Helper()
	for _, row := range rows {
		switch {
		case slices.Contains(row.EventTypes, eventcontract.EventTaskCompleted):
			forward = row
		case slices.Contains(row.EventTypes, eventcontract.EventCommentCreated):
			mirror = row
		default:
			t.Fatalf("card carries a watcher this change did not arm: %+v", row)
		}
	}
	if !forward.ID.Valid || !mirror.ID.Valid {
		t.Fatalf("card carries %d watchers, want the forward and mirror pair", len(rows))
	}
	if len(rows) != 2 {
		t.Fatalf("card carries %d watchers, want exactly 2", len(rows))
	}
	return forward, mirror
}

func TestCreateAndAssignArmTheContinuationReviewPair(t *testing.T) {
	r := newReviewPairWorkspace(t, reviewerSetting)
	issueID := r.createCard(t, "born assigned to a coder", r.coder)

	forward, mirror := pairFromRead(t, r.wakeups(t, issueID))
	if uuidToString(forward.AgentID) != r.reviewer {
		t.Fatalf("the created card wakes %s, not its reviewer", uuidToString(forward.AgentID))
	}
	if uuidToString(forward.FilterAgentID) != r.coder {
		t.Fatalf("the created card's forward watcher is not filtered to the assignee: %+v", forward.FilterAgentID)
	}
	if uuidToString(mirror.AgentID) != r.coder || uuidToString(mirror.FilterActorID) != r.reviewer {
		t.Fatalf("the created card's mirror watcher is not the assignee woken by the reviewer: %+v", mirror)
	}
	if forward.MaxFires.Int32 != 10 || mirror.MaxFires.Int32 != 200 {
		t.Fatalf("pair max_fires = %v/%v, want 10/200", forward.MaxFires, mirror.MaxFires)
	}
	// No expiry may ever be set on these rules: an armed pair that quietly stops
	// firing is the same failure as never arming one.
	if forward.ExpiresAt.Valid || mirror.ExpiresAt.Valid {
		t.Fatalf("armed pair carries an expiry: %v / %v", forward.ExpiresAt, mirror.ExpiresAt)
	}

	// Re-assignment moves the pair with the card instead of arming a second one.
	rec := httptest.NewRecorder()
	patch := newRequest("PATCH", "/api/issues/"+issueID, map[string]any{"assignee_type": "agent", "assignee_id": r.other})
	patch.Header.Set("X-Workspace-ID", r.workspace)
	testHandler.UpdateIssue(rec, withURLParams(patch, "id", issueID))
	if rec.Code != http.StatusOK {
		t.Fatalf("re-assign %d: %s", rec.Code, rec.Body.String())
	}
	newForward, newMirror := pairFromRead(t, r.wakeups(t, issueID))
	if uuidToString(newForward.ID) != uuidToString(forward.ID) || uuidToString(newMirror.ID) != uuidToString(mirror.ID) {
		t.Fatal("re-assignment replaced the pair instead of re-pointing it")
	}
	if uuidToString(newForward.FilterAgentID) != r.other {
		t.Fatalf("after re-assignment the forward watcher still filters %s, not %s", uuidToString(newForward.FilterAgentID), r.other)
	}
	if uuidToString(newMirror.AgentID) != r.other {
		t.Fatalf("after re-assignment the mirror watcher still wakes %s, not %s", uuidToString(newMirror.AgentID), r.other)
	}
	if newMirror.ExpiresAt.Valid || newForward.ExpiresAt.Valid {
		t.Fatalf("re-assignment set an expiry on the pair: %v / %v", newForward.ExpiresAt, newMirror.ExpiresAt)
	}
}

func TestCreateArmsNoPairForAnExcludedAssignee(t *testing.T) {
	r := newReviewPairWorkspace(t, func(r reviewPairWorkspace) map[string]any {
		return map[string]any{
			service.WorkspaceSettingContinuationReviewReviewer: r.reviewer,
			service.WorkspaceSettingContinuationReviewExcluded: []string{r.coder},
		}
	})
	issueID := r.createCard(t, "assigned to a do-not-watch agent", r.coder)
	if rows := r.wakeups(t, issueID); len(rows) != 0 {
		t.Fatalf("an excluded assignee was armed with %d watchers: %+v", len(rows), rows)
	}
}

// reassign moves the card through PATCH /api/issues and hands back the response so a
// test can name the status and body a failed arming produced.
func (r reviewPairWorkspace) reassign(t *testing.T, issueID, assignee string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	req := newRequest("PATCH", "/api/issues/"+issueID, map[string]any{"assignee_type": "agent", "assignee_id": assignee})
	req.Header.Set("X-Workspace-ID", r.workspace)
	testHandler.UpdateIssue(rec, withURLParams(req, "id", issueID))
	return rec
}

func TestClosingAndReassigningKeepsContinuationWakeupsDisabled(t *testing.T) {
	for _, status := range []string{"done", "cancelled"} {
		t.Run(status, func(t *testing.T) {
			r := newReviewPairWorkspace(t, reviewerSetting)
			issueID := r.createCard(t, "card about to close", r.coder)
			if n := dbfx.Count(t, "SELECT count(*) FROM issue_wakeup WHERE issue_id=$1 AND enabled", issueID); n != 2 {
				t.Fatalf("enabled wakeups before close = %d, want 2", n)
			}

			rec := httptest.NewRecorder()
			req := newRequest("PATCH", "/api/issues/"+issueID, map[string]any{
				"status": status, "assignee_type": "agent", "assignee_id": r.other,
			})
			req.Header.Set("X-Workspace-ID", r.workspace)
			testHandler.UpdateIssue(rec, withURLParams(req, "id", issueID))
			if rec.Code != http.StatusOK {
				t.Fatalf("close and reassign answered %d: %s", rec.Code, rec.Body.String())
			}
			if n := dbfx.Count(t, "SELECT count(*) FROM issue_wakeup WHERE issue_id=$1 AND enabled", issueID); n != 0 {
				t.Fatalf("enabled wakeups after close = %d, want 0", n)
			}
		})
	}
}

// mirrorFaultSeq keeps every fault trigger's name unique: the handler suite shares one
// database, and a globally named trigger would leak into whichever test runs next.
var mirrorFaultSeq atomic.Int64

// installMirrorWriteFailure makes every write of this workspace's mirror half raise —
// fault injection at the layer the armer actually fails at, on the second half only.
// The forward half is written first, so only an all-or-nothing commit can keep a
// forward-only pair out of the database. The returned drop lets the test retry once the
// fault is gone, which is the recovery the caller has to have.
func installMirrorWriteFailure(t *testing.T, ctx context.Context, workspaceID string) func() {
	t.Helper()
	n := mirrorFaultSeq.Add(1)
	fn := fmt.Sprintf("reviewwatch_fail_mirror_%d", n)
	trg := fmt.Sprintf("reviewwatch_fail_mirror_trg_%d", n)
	drop := func() {
		testPool.Exec(ctx, `DROP TRIGGER IF EXISTS `+trg+` ON issue_wakeup`)
		testPool.Exec(ctx, `DROP FUNCTION IF EXISTS `+fn)
	}
	if _, err := testPool.Exec(ctx, `CREATE OR REPLACE FUNCTION `+fn+` () RETURNS trigger AS $f$
		BEGIN RAISE EXCEPTION 'injected mirror write failure'; END
		$f$ LANGUAGE plpgsql`); err != nil {
		t.Fatalf("create fault function: %v", err)
	}
	if _, err := testPool.Exec(ctx, `CREATE TRIGGER `+trg+` BEFORE INSERT OR UPDATE ON issue_wakeup
		FOR EACH ROW WHEN (NEW.review_watch = 'mirror' AND NEW.workspace_id = '`+workspaceID+`'::uuid)
		EXECUTE FUNCTION `+fn+`()`); err != nil {
		t.Fatalf("create fault trigger: %v", err)
	}
	t.Cleanup(drop)
	return drop
}

// A create whose mirror half cannot be written fails the create. The pair and the card
// are one commit, so the caller is never handed a 201 for a card whose reviewer was
// only half wired, and nothing is left behind for the retry to trip over.
func TestCreateIsRefusedAndLeavesNothingWhenTheMirrorCannotBeWritten(t *testing.T) {
	ctx := context.Background()
	r := newReviewPairWorkspace(t, reviewerSetting)
	dropFault := installMirrorWriteFailure(t, ctx, r.workspace)

	rec := httptest.NewRecorder()
	req := newRequest("POST", "/api/issues?workspace_id="+r.workspace, map[string]any{
		"title": "card whose mirror half cannot be armed", "status": "todo",
		"assignee_type": "agent", "assignee_id": r.coder,
	})
	req.Header.Set("X-Workspace-ID", r.workspace)
	testHandler.CreateIssue(rec, req)
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "failed to arm continuation review") {
		t.Fatalf("a create whose mirror failed answered %d: %s", rec.Code, rec.Body.String())
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM issue WHERE workspace_id=$1", r.workspace); n != 0 {
		t.Fatalf("the refused create left %d cards behind, want none", n)
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM issue_wakeup WHERE workspace_id=$1", r.workspace); n != 0 {
		t.Fatalf("the refused create left %d wakeups behind, want a rolled-back pair", n)
	}

	// The retry is the same endpoint and now arms the whole pair.
	dropFault()
	issueID := r.createCard(t, "retry after the refused create", r.coder)
	forward, mirror := pairFromRead(t, r.wakeups(t, issueID))
	if uuidToString(forward.FilterAgentID) != r.coder || uuidToString(mirror.AgentID) != r.coder {
		t.Fatalf("the retried create armed the wrong pair: forward filters %s, mirror wakes %s",
			uuidToString(forward.FilterAgentID), uuidToString(mirror.AgentID))
	}
}

// A re-assignment whose mirror half cannot be written fails the re-assignment: the card
// stays where it was and its pair stays whole, instead of the card moving while only the
// forward half follows it.
func TestReassignIsRefusedAndKeepsThePairWholeWhenTheMirrorCannotBeWritten(t *testing.T) {
	ctx := context.Background()
	r := newReviewPairWorkspace(t, reviewerSetting)
	issueID := r.createCard(t, "card about to move", r.coder)
	forward, mirror := pairFromRead(t, r.wakeups(t, issueID))

	dropFault := installMirrorWriteFailure(t, ctx, r.workspace)
	rec := r.reassign(t, issueID, r.other)
	if rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "failed to arm continuation review") {
		t.Fatalf("a re-assign whose mirror failed answered %d: %s", rec.Code, rec.Body.String())
	}
	if n := dbfx.Count(t, "SELECT count(*) FROM issue WHERE id=$1 AND assignee_id=$2", issueID, r.coder); n != 1 {
		t.Fatal("the refused re-assignment moved the card it could not arm")
	}
	keptForward, keptMirror := pairFromRead(t, r.wakeups(t, issueID))
	if uuidToString(keptForward.ID) != uuidToString(forward.ID) || uuidToString(keptMirror.ID) != uuidToString(mirror.ID) {
		t.Fatal("the refused re-assignment replaced the pair instead of rolling it back")
	}
	if uuidToString(keptForward.FilterAgentID) != r.coder || uuidToString(keptMirror.AgentID) != r.coder {
		t.Fatalf("the refused re-assignment half-moved the pair: forward filters %s, mirror wakes %s",
			uuidToString(keptForward.FilterAgentID), uuidToString(keptMirror.AgentID))
	}

	// The same PATCH is the retry: same endpoint, same pair, same two rule ids.
	dropFault()
	if rec := r.reassign(t, issueID, r.other); rec.Code != http.StatusOK {
		t.Fatalf("retrying the re-assign answered %d: %s", rec.Code, rec.Body.String())
	}
	retriedForward, retriedMirror := pairFromRead(t, r.wakeups(t, issueID))
	if uuidToString(retriedForward.ID) != uuidToString(forward.ID) || uuidToString(retriedMirror.ID) != uuidToString(mirror.ID) {
		t.Fatal("the retry created a new pair instead of re-pointing the one that exists")
	}
	if uuidToString(retriedForward.FilterAgentID) != r.other || uuidToString(retriedMirror.AgentID) != r.other {
		t.Fatalf("the retry left the pair on the old assignee: %+v / %+v", retriedForward.FilterAgentID, retriedMirror.AgentID)
	}
}

// seedHandArmedWatcher writes the watcher the pre-tagging arming wave wrote: the same
// events, reviewer and assignee filter as the platform's pair, but no review_watch tag —
// which is exactly why the pair's unique indexes do not see it, and why a re-assignment
// used to add a second rule of the same kind beside it.
func (r reviewPairWorkspace) seedHandArmedForward(t *testing.T, issueID, assignee string) string {
	t.Helper()
	var id string
	dbfx.QueryRow(t, `INSERT INTO issue_wakeup
			(id, workspace_id, issue_id, agent_id, created_by, instruction, kind, mode,
			 event_types, filter_agent_id, max_fires, enabled)
			VALUES (gen_random_uuid(), $1,$2,$3,$4,$5,'event','continuous',
			 ARRAY['task.completed','task.failed'], $6, 10, true)
			RETURNING id`,
		r.workspace, issueID, r.reviewer, testUserID,
		"Continuation review of this card: the run terminated. Classify it and dispatch the assignee or re-route.", assignee).Scan(&id)
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup WHERE id=$1", id)
	return id
}

func (r reviewPairWorkspace) seedHandArmedMirror(t *testing.T, issueID, wake string) string {
	t.Helper()
	var id string
	dbfx.QueryRow(t, `INSERT INTO issue_wakeup
			(id, workspace_id, issue_id, agent_id, created_by, instruction, kind, mode,
			 event_types, filter_actor_type, filter_actor_id, max_fires, enabled)
			VALUES (gen_random_uuid(), $1,$2,$3,$4,$5,'event','continuous',
			 ARRAY['comment.created'], 'agent', $6, 200, true)
			RETURNING id`,
		r.workspace, issueID, wake, testUserID,
		"The reviewer commented on this card. Act only when they name a finding.", r.reviewer).Scan(&id)
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup WHERE id=$1", id)
	return id
}

// A card whose pair was armed by hand keeps that pair: the armer adopts the rows it
// already has instead of inserting a second forward and a second mirror beside them, and
// the stale mirror follows the card to the new assignee. A watcher somebody else armed
// on the same card, for an agent this card never had, is not this card's half and stays
// exactly as they wrote it. Repeated re-assignment must not grow the pair.
func TestReassignmentAdoptsTheHandArmedPairAndLeavesUnrelatedWakeupsAlone(t *testing.T) {
	r := newReviewPairWorkspace(t, reviewerSetting)
	issueID := r.createCard(t, "card whose watchers predate the tag", r.coder)
	dbfx.Exec(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", issueID)

	handForward := r.seedHandArmedForward(t, issueID, r.coder)
	handMirror := r.seedHandArmedMirror(t, issueID, r.coder)
	foreignMirror := r.seedHandArmedMirror(t, issueID, r.foreign)

	for _, target := range []string{r.other, r.coder, r.other} {
		if rec := r.reassign(t, issueID, target); rec.Code != http.StatusOK {
			t.Fatalf("re-assign to %s answered %d: %s", target, rec.Code, rec.Body.String())
		}
		if rows := r.wakeups(t, issueID); len(rows) != 3 {
			t.Fatalf("after moving the card to %s it carries %d watchers, want the adopted pair plus the untouched one: %+v",
				target, len(rows), rows)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM issue_wakeup
			WHERE issue_id=$1 AND id=$2 AND review_watch='forward' AND filter_agent_id=$3`, issueID, handForward, target); n != 1 {
			t.Fatalf("the hand-armed forward half was not reused and re-pointed to %s", target)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM issue_wakeup
			WHERE issue_id=$1 AND id=$2 AND review_watch='mirror' AND agent_id=$3`, issueID, handMirror, target); n != 1 {
			t.Fatalf("the stale hand-armed mirror was not re-pointed to %s", target)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM issue_wakeup
			WHERE issue_id=$1 AND review_watch IN ('forward','mirror')`, issueID); n != 2 {
			t.Fatalf("moving the card to %s produced %d canonical watchers, want exactly the adopted pair", target, n)
		}
		// No expiry may ever be set on these rules, and an adopted half is no exception.
		if n := dbfx.Count(t, `SELECT count(*) FROM issue_wakeup
			WHERE issue_id=$1 AND review_watch IS NOT NULL AND expires_at IS NOT NULL`, issueID); n != 0 {
			t.Fatalf("%d adopted watchers carry an expiry", n)
		}
		if n := dbfx.Count(t, `SELECT count(*) FROM issue_wakeup
			WHERE id=$1 AND review_watch IS NULL AND agent_id=$2 AND filter_actor_id=$3`, foreignMirror, r.foreign, r.reviewer); n != 1 {
			t.Fatal("the armer touched a wakeup on the card that is not this card's pair")
		}
	}
}
