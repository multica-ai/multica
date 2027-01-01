package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

func TestIssueWakeupAPIAndTrustedOrigin(t *testing.T) {
	issue := dbfx.Issue(t, "wake api")
	agent := dbfx.Agent(t, "wake api", testRuntimeID)
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", issue)
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup_receipt WHERE wakeup_id IN(SELECT id FROM issue_wakeup WHERE issue_id=$1)", issue)
	body := map[string]any{"agent_id": agent, "kind": "at", "after_seconds": 600, "instruction": "check deployment"}
	req := withURLParam(newRequest("POST", "/api/issues/"+issue+"/wakeups", body), "id", issue)
	// An untrusted task header must not get stamped as delegation provenance.
	forged := dbfx.Task(t, agent, testutil.Cols{"runtime_id": testRuntimeID, "issue_id": issue})
	req.Header.Set("X-Task-ID", forged)
	rec := httptest.NewRecorder()
	testHandler.CreateIssueWakeup(rec, req)
	if rec.Code != 201 {
		t.Fatalf("create %d: %s", rec.Code, rec.Body.String())
	}
	var result db.IssueWakeup
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.SourceTaskID.Valid || uuidToString(result.CreatedBy) != testUserID {
		t.Fatal("untrusted source identity")
	}
	update := withURLParams(newRequest("PUT", "/", body), "id", issue, "wakeupID", uuidToString(result.ID))
	updated := httptest.NewRecorder()
	testHandler.CreateIssueWakeup(updated, update)
	if updated.Code != http.StatusOK {
		t.Fatalf("update %d: %s", updated.Code, updated.Body.String())
	}
	if err := json.Unmarshal(updated.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	req = withURLParam(newRequest("GET", "/", nil), "id", issue)
	rec = httptest.NewRecorder()
	testHandler.ListIssueWakeups(rec, req)
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	outsider := dbfx.User(t, "wake outsider", "wake-outside@multica.test")
	dbfx.Member(t, testWorkspaceID, outsider, "member")
	// A task-scoped caller must use the initiating human's rights, never the
	// runtime owner's rights, even when registering a wakeup for itself.
	dbfx.Exec(t, "UPDATE agent_task_queue SET originator_user_id=$2,accountable_user_id=$2,status='running',started_at=now() WHERE id=$1", forged, outsider)
	req = withURLParam(newRequest("POST", "/", map[string]any{"kind": "at", "after_seconds": 600, "instruction": "check"}), "id", issue)
	req.Header.Set("X-Agent-ID", agent)
	req.Header.Set("X-Task-ID", forged)
	req.Header.Set("X-Actor-Source", "task_token")
	rec = httptest.NewRecorder()
	testHandler.CreateIssueWakeup(rec, req)
	if rec.Code != 403 {
		t.Fatalf("borrowed runtime owner permission: %d %s", rec.Code, rec.Body.String())
	}
	svc := service.IssueWakeupService{Tasks: testHandler.TaskService}
	if _, err := svc.Disable(context.Background(), parseUUID(issue), result.ID, parseUUID(outsider), pgtype.UUID{}); err != service.ErrWakeupForbidden {
		t.Fatalf("other member disabled: %v", err)
	}
	if _, err := svc.Disable(context.Background(), parseUUID(issue), result.ID, parseUUID(testUserID), pgtype.UUID{}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		trusted  bool
		revision int64
		want     int
	}{
		{false, 0, 400}, {true, result.Revision, 403}, {false, result.Revision, 200}, {false, result.Revision, 409},
	} {
		req := withURLParams(newRequest("POST", "/", map[string]any{"revision": tc.revision}), "id", issue, "wakeupID", uuidToString(result.ID))
		req.Header.Set("X-Task-ID", forged)
		if tc.trusted {
			req.Header.Set("X-Agent-ID", agent)
			req.Header.Set("X-Actor-Source", "task_token")
		}
		rec := httptest.NewRecorder()
		testHandler.EnableIssueWakeup(rec, req)
		if rec.Code != tc.want {
			t.Fatalf("enable %d: %s", rec.Code, rec.Body.String())
		}
		if tc.want == 200 {
			var enabled db.IssueWakeup
			if err := json.Unmarshal(rec.Body.Bytes(), &enabled); err != nil {
				t.Fatal(err)
			}
			if !enabled.Enabled || enabled.SourceTaskID.Valid {
				t.Fatal("enable trusted a forged source")
			}
		}
	}
}

// Undo goes through its own endpoint and answers the same refusals as enable.
func TestRestoreIssueWakeup(t *testing.T) {
	issue := dbfx.Issue(t, "wake restore")
	agent := dbfx.Agent(t, "wake restore agent", testRuntimeID)
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", issue)
	svc := service.IssueWakeupService{Tasks: testHandler.TaskService}
	ctx := context.Background()
	w, err := svc.Create(ctx, parseUUID(issue), parseUUID(testUserID), pgtype.UUID{}, service.WakeupInput{AgentID: agent, Kind: "every", IntervalSeconds: 3600, Instruction: "check"})
	if err != nil {
		t.Fatal(err)
	}
	restore := func(id string, body any) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		testHandler.RestoreIssueWakeup(rec, withURLParams(newRequest("POST", "/", body), "id", issue, "wakeupID", id))
		return rec
	}
	id := uuidToString(w.ID)
	if _, err := svc.Disable(ctx, parseUUID(issue), w.ID, parseUUID(testUserID), pgtype.UUID{}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		id   string
		body any
		want int
	}{
		{"not a wakeup id", "nope", map[string]any{"revision": w.Revision}, 400},
		{"unknown wakeup", uuidToString(parseUUID(issue)), map[string]any{"revision": w.Revision}, 404},
		{"no revision", id, map[string]any{}, 400},
		{"stale revision", id, map[string]any{"revision": w.Revision + 1}, 409},
		{"undo", id, map[string]any{"revision": w.Revision}, 200},
	} {
		if rec := restore(tc.id, tc.body); rec.Code != tc.want {
			t.Fatalf("%s: %d, want %d: %s", tc.name, rec.Code, tc.want, rec.Body.String())
		} else if tc.want == 200 {
			var got db.IssueWakeup
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatal(err)
			}
			if !got.Enabled || got.Revision != w.Revision || !got.NextFireAt.Time.Equal(w.NextFireAt.Time) {
				t.Fatalf("restored = %+v", got)
			}
		}
	}
}

// A refusal caused by the agent carries its own code, so the form can point
// at the agent; other refusals keep the plain 403.
func TestCreateIssueWakeupAgentNotInvocableCode(t *testing.T) {
	issue := dbfx.Issue(t, "wake private agent")
	owner := dbfx.User(t, "wake agent owner", "wake-agent-owner@multica.test")
	dbfx.Member(t, testWorkspaceID, owner, "member")
	private := dbfx.Agent(t, "someone else's private agent", testRuntimeID, testutil.Cols{"owner_id": owner})
	runnable := dbfx.Agent(t, "wake runnable agent", testRuntimeID)
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", issue)
	for _, tc := range []struct {
		name string
		body map[string]any
		code string
	}{
		{"private agent", map[string]any{"agent_id": private, "kind": "at", "after_seconds": 600, "instruction": "check"}, "wakeup_agent_not_invocable"},
		{"unknown agent", map[string]any{"agent_id": "00000000-0000-0000-0000-000000000001", "kind": "at", "after_seconds": 600, "instruction": "check"}, "wakeup_agent_not_invocable"},
		{"departed reply actor", map[string]any{"agent_id": runnable, "kind": "event", "event_types": []string{"comment.created"}, "filter_actor_type": "member", "filter_actor_id": "00000000-0000-0000-0000-000000000002", "instruction": "check"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			testHandler.CreateIssueWakeup(rec, withURLParam(newRequest("POST", "/", tc.body), "id", issue))
			if rec.Code != http.StatusForbidden {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
			var body struct {
				Code string `json:"code"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatal(err)
			}
			if body.Code != tc.code {
				t.Fatalf("code = %q, want %q", body.Code, tc.code)
			}
		})
	}
}

func TestWorkspaceWakeupSummariesScopeAndBounds(t *testing.T) {
	issue := dbfx.Issue(t, "wakeup summary")
	agent := dbfx.Agent(t, "summary target", testRuntimeID)
	svc := service.IssueWakeupService{Tasks: testHandler.TaskService}
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", issue)
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup_receipt WHERE wakeup_id IN(SELECT id FROM issue_wakeup WHERE issue_id=$1)", issue)
	var first db.IssueWakeup
	for i := 0; i < 5; i++ {
		in := service.WakeupInput{AgentID: agent, Kind: "event", EventTypes: []string{"comment.created"}, Instruction: "PRIVATE PROMPT"}
		if i == 0 {
			in.Kind = "at"
			in.EventTypes = nil
			in.AfterSeconds = 3600
		}
		w, err := svc.Create(context.Background(), parseUUID(issue), parseUUID(testUserID), pgtype.UUID{}, in)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			first = w
		}
	}
	read := func(req *http.Request, want int) []db.ListWorkspaceWakeupSummaryRowsRow {
		t.Helper()
		rec := httptest.NewRecorder()
		testHandler.ListWorkspaceWakeupSummaries(rec, req)
		if rec.Code != want {
			t.Fatalf("summary %d: %s", rec.Code, rec.Body.String())
		}
		if want != 200 {
			return nil
		}
		if strings.Contains(rec.Body.String(), "PRIVATE PROMPT") || strings.Contains(rec.Body.String(), "instruction") {
			t.Fatal("prompt leaked to summary")
		}
		var rows []db.ListWorkspaceWakeupSummaryRowsRow
		if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		return rows
	}
	rows := read(newRequest("GET", "/api/issue-wakeup-summaries", nil), 200)
	if len(rows) != 3 || rows[0].ID != first.ID || rows[0].ActiveCount != 5 || rows[0].EventCount != 4 {
		t.Fatalf("wrong bounded summary: %+v", rows)
	}
	if rows[0].CreatedByAgent || !rows[0].CreatedAt.Valid {
		t.Fatalf("expected member-created summary row with created_at and created_by_agent=false, got %+v", rows[0])
	}
	outsider := dbfx.User(t, "summary outsider", "summary-outsider@multica.test")
	req := newRequest("GET", "/", nil)
	req.Header.Set("X-User-ID", outsider)
	read(req, 404)
	dbfx.Member(t, testWorkspaceID, outsider, "member")
	if got := read(req, 200); len(got) != 3 || got[0].ActiveCount != 5 {
		t.Fatal("shared issue rules disappeared from summary")
	}
	// Rule visibility follows the shared issue; all read surfaces consistently
	// redact private source-agent and source-run references.
	sourceRun := dbfx.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": testRuntimeID, "status": "completed"})
	dbfx.Exec(t, "UPDATE issue_wakeup SET filter_agent_id=$2,filter_task_id=$3 WHERE id=$1", first.ID, agent, sourceRun)
	for _, row := range read(req, 200) {
		if row.FilterAgentName.Valid || row.FilterTaskID.Valid {
			t.Fatal("private source exposed in summary")
		}
	}
	detail := httptest.NewRecorder()
	testHandler.ListIssueWakeups(detail, withURLParam(req, "id", issue))
	var details []db.ListIssueWakeupsRow
	if detail.Code != 200 || json.Unmarshal(detail.Body.Bytes(), &details) != nil || len(details) != 5 {
		t.Fatalf("detail response: %d %s", detail.Code, detail.Body.String())
	}
	for _, row := range details {
		if row.FilterAgentName.Valid || row.FilterAgentID.Valid || row.FilterTaskID.Valid {
			t.Fatal("private source exposed in detail")
		}
		if row.Instruction != "PRIVATE PROMPT" {
			t.Fatal("shared issue instruction missing")
		}
	}
	other := dbfx.Workspace(t, "other summary", "other-summary")
	dbfx.Member(t, other, testUserID, "owner")
	req = newRequest("GET", "/", nil)
	req.Header.Set("X-Workspace-ID", other)
	if got := read(req, 200); len(got) != 0 {
		t.Fatal("cross-workspace summary exposed")
	}
	if _, err := svc.Disable(context.Background(), parseUUID(issue), first.ID, parseUUID(testUserID), pgtype.UUID{}); err != nil {
		t.Fatal(err)
	}
	rows = read(newRequest("GET", "/", nil), 200)
	if len(rows) != 3 || rows[0].ActiveCount != 4 || rows[0].EventCount != 4 {
		t.Fatalf("disabled entry retained: %+v", rows)
	}
	dbfx.Exec(t, "UPDATE issue SET status='done' WHERE id=$1", issue)
	if got := read(newRequest("GET", "/", nil), 200); len(got) != 0 {
		t.Fatal("closed issue summary retained")
	}
}

func TestWorkspaceWaitingSummaries(t *testing.T) {
	ctx := context.Background()
	agent := dbfx.Agent(t, "waiting summary agent", testRuntimeID)
	dbfx.Exec(t, "UPDATE agent_runtime SET status='online' WHERE id=$1", testRuntimeID)

	type waitingRow struct {
		IssueID         string          `json:"issue_id"`
		ID              string          `json:"id"`
		WaitingSource   string          `json:"waiting_source"`
		Kind            string          `json:"kind"`
		Mode            string          `json:"mode"`
		Condition       json.RawMessage `json:"condition"`
		CreatedByAgent  bool            `json:"created_by_agent"`
		FilterAgent     *string         `json:"filter_agent_name"`
		FilterTaskID    *string         `json:"filter_task_id"`
		WaitingUntil    *string         `json:"waiting_until"`
		IssueTitle      string          `json:"issue_title"`
		IssueIdentifier string          `json:"issue_identifier"`
		IssueStatus     string          `json:"issue_status"`
	}
	readWaiting := func(req *http.Request) map[string]waitingRow {
		t.Helper()
		rec := httptest.NewRecorder()
		testHandler.ListWorkspaceWaitingSummaries(rec, req)
		if rec.Code != 200 {
			t.Fatalf("waiting summary %d: %s", rec.Code, rec.Body.String())
		}
		var rows []waitingRow
		if err := json.Unmarshal(rec.Body.Bytes(), &rows); err != nil {
			t.Fatal(err)
		}
		byIssue := make(map[string]waitingRow, len(rows))
		for _, r := range rows {
			if _, dup := byIssue[r.IssueID]; dup {
				t.Fatalf("duplicate waiting row for issue %s", r.IssueID)
			}
			byIssue[r.IssueID] = r
		}
		return byIssue
	}

	// 1. Continuation wakeup ranked 4th behind 3 recurring rules still appears,
	//    and stays visible past 24h while enabled without expires_at.
	fourthIssue := dbfx.Issue(t, "fourth wakeup waiting", testutil.Cols{"status": "in_progress"})
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", fourthIssue)
	for n := 0; n < 3; n++ {
		dbfx.Insert(t, "issue_wakeup", testutil.Cols{
			"id": uuidToString(dbid.NewV7()), "workspace_id": testWorkspaceID, "issue_id": fourthIssue,
			"agent_id": agent, "created_by": testUserID, "instruction": "recurring",
			"kind": "every", "mode": "continuous", "interval_seconds": 3600,
			"next_fire_at": time.Now().Add(time.Duration(n+1) * time.Second), "enabled": true,
		})
	}
	fourthTask := dbfx.Task(t, agent, testutil.Cols{"issue_id": fourthIssue, "runtime_id": testRuntimeID, "status": "completed"})
	fourthCondID := uuidToString(dbid.NewV7())
	dbfx.Insert(t, "issue_wakeup", testutil.Cols{
		"id": fourthCondID, "workspace_id": testWorkspaceID, "issue_id": fourthIssue,
		"agent_id": agent, "created_by": testUserID, "source_task_id": fourthTask,
		"instruction": "wait checks", "kind": "event", "mode": "once",
		"condition": `{"type":"pull_request","event":"checks_finished"}`,
		"created_at": time.Now().Add(-25 * time.Hour),
		"next_fire_at": time.Now().Add(20 * time.Second), "enabled": true,
		"filter_agent_id": agent, "filter_task_id": fourthTask,
	})

	// 2. Parent with child_done waiting on open child's continuation wakeup.
	parentIssue := dbfx.Issue(t, "parent waiting on child", testutil.Cols{"status": "in_progress"})
	childIssue := dbfx.Issue(t, "child waiting on CI", testutil.Cols{"status": "in_progress", "parent_issue_id": parentIssue})
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id IN ($1,$2)", parentIssue, childIssue)
	if _, err := testHandler.Queries.CreateSystemWakeup(ctx, db.CreateSystemWakeupParams{
		ID: dbid.NewV7(), WorkspaceID: parseUUID(testWorkspaceID), IssueID: parseUUID(parentIssue),
		EventTypes: []string{"issue.status_changed"}, Condition: []byte(`{"type":"children_done","each_stage":true}`),
		Enabled: true, SystemRule: pgtype.Text{String: "child_done", Valid: true},
	}); err != nil {
		t.Fatal(err)
	}
	childTask := dbfx.Task(t, agent, testutil.Cols{"issue_id": childIssue, "runtime_id": testRuntimeID, "status": "completed"})
	dbfx.Insert(t, "issue_wakeup", testutil.Cols{
		"id": uuidToString(dbid.NewV7()), "workspace_id": testWorkspaceID, "issue_id": childIssue,
		"agent_id": agent, "created_by": testUserID, "source_task_id": childTask,
		"instruction": "wait child CI", "kind": "event", "mode": "once",
		"condition": `{"type":"pull_request","event":"checks_finished"}`,
		"created_at": time.Now().Add(-25 * time.Hour), "enabled": true,
	})

	// 3. Blocked issue with blockers_done waiting on open blocker's active task.
	blockedIssue := dbfx.Issue(t, "blocked issue waiting", testutil.Cols{"status": "in_progress"})
	blockerIssue := dbfx.Issue(t, "blocker running", testutil.Cols{"status": "in_progress"})
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id IN ($1,$2)", blockedIssue, blockerIssue)
	dbfx.Cleanup(t, "DELETE FROM issue_blocker WHERE issue_id=$1", blockedIssue)
	// Inserting into issue_blocker automatically creates the blockers_done system wakeup via DB trigger.
	dbfx.Exec(t, "INSERT INTO issue_blocker (workspace_id, issue_id, blocker_issue_id, created_by_type, created_by_id) VALUES ($1, $2, $3, 'member', $4)",
		testWorkspaceID, blockedIssue, blockerIssue, testUserID)
	dbfx.Exec(t, `UPDATE issue_wakeup SET condition = '{"type":"blockers_done","blockers":[{"identifier":"SECRET-1"}]}'::jsonb WHERE issue_id = $1 AND system_rule = 'blockers_done'`, blockedIssue)
	blockerTask := dbfx.Task(t, agent, testutil.Cols{"issue_id": blockerIssue, "runtime_id": testRuntimeID, "status": "running"})

	got := readWaiting(newRequest("GET", "/api/issue-waiting-summaries", nil))
	if row, ok := got[fourthIssue]; !ok || row.WaitingSource != "self" || row.ID != fourthCondID {
		t.Fatalf("expected 4th continuation wakeup for %s, got %+v", fourthIssue, got[fourthIssue])
	} else if row.IssueTitle != "fourth wakeup waiting" || row.IssueIdentifier == "" || row.IssueStatus != "in_progress" {
		t.Fatalf("expected hydrated issue metadata on self waiting row, got %+v", row)
	}
	if row, ok := got[parentIssue]; !ok || row.WaitingSource != "child_done" {
		t.Fatalf("expected child_done waiting row for %s, got %+v", parentIssue, got[parentIssue])
	} else if row.IssueTitle != "parent waiting on child" || row.IssueIdentifier == "" || row.IssueStatus != "in_progress" {
		t.Fatalf("expected hydrated issue metadata on child_done waiting row, got %+v", row)
	}
	if row, ok := got[blockedIssue]; !ok || row.WaitingSource != "blockers_done" {
		t.Fatalf("expected blockers_done waiting row for %s, got %+v", blockedIssue, got[blockedIssue])
	} else if strings.Contains(string(row.Condition), "SECRET-1") {
		t.Fatalf("blockers_done waiting row leaked raw blocker metadata: %s", string(row.Condition))
	} else if row.IssueTitle != "blocked issue waiting" || row.IssueIdentifier == "" || row.IssueStatus != "in_progress" {
		t.Fatalf("expected hydrated issue metadata on blockers_done waiting row, got %+v", row)
	}

	// Private filter_agent_name / filter_task_id are redacted for members without access to the private agent.
	member := dbfx.User(t, "waiting member", "waiting-member@multica.test")
	dbfx.Member(t, testWorkspaceID, member, "member")
	req := newRequest("GET", "/api/issue-waiting-summaries", nil)
	req.Header.Set("X-User-ID", member)
	memberGot := readWaiting(req)
	if row, ok := memberGot[fourthIssue]; !ok || row.FilterAgent != nil || row.FilterTaskID != nil {
		t.Fatalf("expected private filter fields redacted, got %+v", row)
	}

	// Completing the blocker task removes the blocked issue's waiting signal.
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1", blockerTask)
	gotAfter := readWaiting(newRequest("GET", "/api/issue-waiting-summaries", nil))
	if _, ok := gotAfter[blockedIssue]; ok {
		t.Fatalf("expected blocked issue waiting signal to clear once blocker task completes, got %+v", gotAfter[blockedIssue])
	}

	// 4. Overlapping one-shot wakeups aggregate waiting_until across ALL active
	//    continuations (max timestamp for bounded rules, null when any unbounded
	//    wait overlaps).
	overlapIssue := dbfx.Issue(t, "overlapping one-shots", testutil.Cols{"status": "in_progress"})
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", overlapIssue)
	soon := time.Now().Add(5 * time.Minute).UTC()
	later := time.Now().Add(time.Hour).UTC()
	soonID := uuidToString(dbid.NewV7())
	dbfx.Insert(t, "issue_wakeup", testutil.Cols{
		"id": soonID, "workspace_id": testWorkspaceID, "issue_id": overlapIssue,
		"agent_id": agent, "created_by": testUserID, "instruction": "soon",
		"kind": "at", "mode": "once", "next_fire_at": soon, "enabled": true,
	})
	dbfx.Insert(t, "issue_wakeup", testutil.Cols{
		"id": uuidToString(dbid.NewV7()), "workspace_id": testWorkspaceID, "issue_id": overlapIssue,
		"agent_id": agent, "created_by": testUserID, "instruction": "later",
		"kind": "at", "mode": "once", "next_fire_at": later, "enabled": true,
	})
	gotOverlap := readWaiting(newRequest("GET", "/api/issue-waiting-summaries", nil))
	rowOverlap, ok := gotOverlap[overlapIssue]
	if !ok || rowOverlap.ID != soonID || rowOverlap.WaitingUntil == nil {
		t.Fatalf("expected earliest wakeup %s with non-nil waiting_until, got %+v", soonID, rowOverlap)
	}
	parsedUntil, err := time.Parse(time.RFC3339Nano, *rowOverlap.WaitingUntil)
	if err != nil || parsedUntil.Before(time.Now().Add(30*time.Minute)) {
		t.Fatalf("waiting_until = %q (err=%v), want ~1h covering the second overlapping wakeup", *rowOverlap.WaitingUntil, err)
	}

	// Adding an overlapping unbounded agent condition wakeup switches waiting_until to null.
	overlapTask := dbfx.Task(t, agent, testutil.Cols{"issue_id": overlapIssue, "runtime_id": testRuntimeID, "status": "completed"})
	dbfx.Insert(t, "issue_wakeup", testutil.Cols{
		"id": uuidToString(dbid.NewV7()), "workspace_id": testWorkspaceID, "issue_id": overlapIssue,
		"agent_id": agent, "created_by": testUserID, "source_task_id": overlapTask,
		"instruction": "wait checks", "kind": "event", "mode": "once",
		"condition": `{"type":"pull_request","event":"checks_finished"}`, "enabled": true,
	})
	gotUnbounded := readWaiting(newRequest("GET", "/api/issue-waiting-summaries", nil))
	if row := gotUnbounded[overlapIssue]; row.WaitingUntil != nil {
		t.Fatalf("overlapping unbounded condition wakeup should yield waiting_until=nil, got %q", *row.WaitingUntil)
	}
}

// One issue can wait in all three ways at once. The row describes the issue's
// own wakeup first, then its sub-issues, then its blockers, and waiting_until is
// set only while nothing open-ended is waiting too (MUL-11906).
func TestWorkspaceWaitingSummaryPrecedence(t *testing.T) {
	agent := dbfx.Agent(t, "waiting precedence agent", testRuntimeID)
	dbfx.Exec(t, "UPDATE agent_runtime SET status='online' WHERE id=$1", testRuntimeID)
	issue := dbfx.Issue(t, "waits three ways", testutil.Cols{"status": "in_progress"})
	child := dbfx.Issue(t, "open sub-issue", testutil.Cols{"status": "in_progress", "parent_issue_id": issue})
	blocker := dbfx.Issue(t, "open blocker", testutil.Cols{"status": "in_progress"})
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id IN ($1,$2,$3)", issue, child, blocker)
	dbfx.Cleanup(t, "DELETE FROM issue_blocker WHERE issue_id=$1", issue)

	deadline := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	self := uuidToString(dbid.NewV7())
	dbfx.Insert(t, "issue_wakeup", testutil.Cols{
		"id": self, "workspace_id": testWorkspaceID, "issue_id": issue, "agent_id": agent, "created_by": testUserID,
		"instruction": "check later", "kind": "at", "mode": "once", "next_fire_at": deadline, "enabled": true,
	})
	if _, err := testHandler.Queries.CreateSystemWakeup(t.Context(), db.CreateSystemWakeupParams{
		ID: dbid.NewV7(), WorkspaceID: parseUUID(testWorkspaceID), IssueID: parseUUID(issue),
		EventTypes: []string{"issue.status_changed"}, Condition: []byte(`{"type":"children_done","each_stage":true}`),
		Enabled: true, SystemRule: pgtype.Text{String: service.SystemRuleChildDone, Valid: true},
	}); err != nil {
		t.Fatal(err)
	}
	// The blocker trigger creates the blockers_done rule.
	dbfx.Exec(t, "INSERT INTO issue_blocker (workspace_id, issue_id, blocker_issue_id, created_by_type, created_by_id) VALUES ($1, $2, $3, 'member', $4)",
		testWorkspaceID, issue, blocker, testUserID)
	childTask := dbfx.Task(t, agent, testutil.Cols{"issue_id": child, "runtime_id": testRuntimeID, "status": "running"})
	blockerTask := dbfx.Task(t, agent, testutil.Cols{"issue_id": blocker, "runtime_id": testRuntimeID, "status": "queued"})

	check := func(step, source, condition string, until *time.Time) {
		t.Helper()
		var rows []struct {
			IssueID       string          `json:"issue_id"`
			WaitingSource string          `json:"waiting_source"`
			Condition     json.RawMessage `json:"condition"`
			WaitingUntil  *time.Time      `json:"waiting_until"`
		}
		testutil.Call(t, testHandler.ListWorkspaceWaitingSummaries, newRequest("GET", "/api/issue-waiting-summaries", nil)).Want(http.StatusOK).JSON(&rows)
		found := 0
		for _, row := range rows {
			if row.IssueID != issue {
				continue
			}
			found++
			if row.WaitingSource != source || string(row.Condition) != condition {
				t.Errorf("%s: got %s %s, want %s %s", step, row.WaitingSource, row.Condition, source, condition)
			}
			if (row.WaitingUntil == nil) != (until == nil) || (until != nil && !row.WaitingUntil.Equal(*until)) {
				t.Errorf("%s: waiting_until = %v, want %v", step, row.WaitingUntil, until)
			}
		}
		if want := min(len(source), 1); found != want {
			t.Errorf("%s: %d rows for the issue, want %d", step, found, want)
		}
	}
	complete := func(task string) {
		t.Helper()
		dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed', completed_at=now() WHERE id=$1", task)
	}

	check("all three", "self", "null", nil)
	dbfx.Exec(t, "UPDATE issue_wakeup SET enabled=false WHERE id=$1", self)
	check("sub-issue and blocker", "child_done", `{"type":"children_done","each_stage":true}`, nil)
	complete(childTask)
	check("blocker only", "blockers_done", `{"type":"blockers_done"}`, nil)

	// A queued run counts only while its runtime is online.
	offline := dbfx.Runtime(t, "waiting precedence offline", testutil.Cols{"status": "offline"})
	dbfx.Exec(t, "UPDATE agent_task_queue SET runtime_id=$2 WHERE id=$1", blockerTask, offline)
	check("blocker queued on an offline runtime", "", "", nil)
	complete(blockerTask)
	dbfx.Exec(t, "UPDATE issue_wakeup SET enabled=true WHERE id=$1", self)
	check("own wakeup only", "self", "null", &deadline)
}

func TestWakeupDeferredRunSnapshotPreservesOrigin(t *testing.T) {
	issue := dbfx.Issue(t, "deferred wakeup snapshot")
	agent := dbfx.Agent(t, "deferred wakeup", testRuntimeID)
	for _, contextJSON := range []string{`{}`, `{"wakeup_id":"01900000-0000-7000-8000-000000000001"}`} {
		dbfx.Task(t, agent, testutil.Cols{"issue_id": issue, "status": "deferred", "runtime_id": testRuntimeID, "context": contextJSON})
	}
	rec := httptest.NewRecorder()
	testHandler.ListWorkspaceAgentTaskSnapshot(rec, newRequest("GET", "/", nil))
	if rec.Code != 200 {
		t.Fatal(rec.Body.String())
	}
	var tasks []AgentTaskResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &tasks); err != nil {
		t.Fatal(err)
	}
	var found int
	for _, task := range tasks {
		if task.IssueID == issue {
			found++
			if task.WakeupID != "01900000-0000-7000-8000-000000000001" || task.Status != "deferred" {
				t.Fatalf("bad wakeup origin: %+v", task)
			}
		}
	}
	if found != 1 {
		t.Fatalf("wrong deferred snapshot count: %d", found)
	}
}

func TestIssueWakeupMutationTrustedActor(t *testing.T) {
	issue := dbfx.Issue(t, "wake mutation actor")
	agent := dbfx.Agent(t, "wake mutation actor", testRuntimeID)
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", issue)
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup_receipt WHERE wakeup_id IN(SELECT id FROM issue_wakeup WHERE issue_id=$1)", issue)
	comment := dbfx.Comment(t, issue, "agent original", testutil.Cols{"author_type": "agent", "author_id": agent})
	memberComment := dbfx.Comment(t, issue, "member original")
	svc := service.IssueWakeupService{Tasks: testHandler.TaskService}
	w, err := svc.Create(context.Background(), parseUUID(issue), parseUUID(testUserID), pgtype.UUID{}, service.WakeupInput{AgentID: agent, Kind: "event", Mode: "continuous", EventTypes: []string{"comment.updated", "issue.metadata_changed", "reaction.added", "reaction.removed"}, Instruction: "inspect"})
	if err != nil {
		t.Fatal(err)
	}
	run := dbfx.Task(t, agent, testutil.Cols{"runtime_id": testRuntimeID, "issue_id": issue, "status": "running", "started_at": testutil.Raw("now()"), "originator_user_id": testUserID, "accountable_user_id": testUserID})
	call := func(handler http.HandlerFunc, req *http.Request, trusted bool) {
		t.Helper()
		req.Header.Set("X-Task-ID", run)
		if trusted {
			req.Header.Set("X-Agent-ID", agent)
			req.Header.Set("X-Actor-Source", "task_token")
		}
		rec := httptest.NewRecorder()
		handler(rec, req)
		if rec.Code < 200 || rec.Code >= 300 {
			t.Fatalf("mutation %d: %s", rec.Code, rec.Body.String())
		}
	}
	// A member editing their own comment with a forged task header: the actor is
	// the member, and the header cannot suppress the event as the wakeup's own run.
	dbfx.Exec(t, "UPDATE agent_task_queue SET context=jsonb_build_object('wakeup_id',$2::text) WHERE id=$1", run, uuidToString(w.ID))
	call(testHandler.UpdateComment, withURLParam(newRequest("PATCH", "/", map[string]any{"content": "member edit"}), "commentId", memberComment), false)
	var actorType, actorID string
	var source *string
	dbfx.QueryRow(t, "SELECT payload->>'actor_type',payload->>'actor_id',payload->>'source_task_id' FROM issue_wakeup_receipt WHERE wakeup_id=$1", w.ID).Scan(&actorType, &actorID, &source)
	if actorType != "member" || actorID != testUserID || source != nil {
		t.Fatalf("wrong editor identity %s %s %v", actorType, actorID, source)
	}
	count := func() int { return dbfx.Count(t, "SELECT count(*) FROM issue_wakeup_receipt WHERE wakeup_id=$1", w.ID) }
	call(testHandler.UpdateComment, withURLParam(newRequest("PATCH", "/", map[string]any{"content": "own wakeup edit"}), "commentId", comment), true)
	req := withURLParams(newRequest("PUT", "/", map[string]any{"value": "secret"}), "id", issue, "key", "test")
	call(testHandler.SetIssueMetadataKey, req, true)
	call(testHandler.AddIssueReaction, withURLParam(newRequest("POST", "/", map[string]any{"emoji": "👍"}), "id", issue), true)
	call(testHandler.RemoveIssueReaction, withURLParam(newRequest("DELETE", "/", map[string]any{"emoji": "👍"}), "id", issue), true)
	if count() != 1 {
		t.Fatalf("own run caused wakeup: %d", count())
	}
	dbfx.Exec(t, "UPDATE agent_task_queue SET context='{}' WHERE id=$1", run)
	req = withURLParams(newRequest("PUT", "/", map[string]any{"value": "changed"}), "id", issue, "key", "test")
	call(testHandler.SetIssueMetadataKey, req, true)
	if count() != 2 {
		t.Fatalf("external run not captured: %d", count())
	}
	dbfx.QueryRow(t, "SELECT payload->>'actor_type',payload->>'actor_id',payload->>'source_task_id' FROM issue_wakeup_receipt WHERE wakeup_id=$1 AND event_type='issue.metadata_changed'", w.ID).Scan(&actorType, &actorID, &source)
	if actorType != "agent" || actorID != agent || source == nil || *source != run {
		t.Fatalf("wrong source identity %s %s %v", actorType, actorID, source)
	}
}

func TestIssueWakeupCapacityReturnsActionableError(t *testing.T) {
	issue := dbfx.Issue(t, "wakeup capacity response")
	agent := dbfx.Agent(t, "wakeup capacity target", testRuntimeID)
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", issue)
	dbfx.Exec(t, `INSERT INTO issue_wakeup(id,workspace_id,issue_id,agent_id,created_by,instruction,kind,mode,event_types)
 SELECT gen_random_uuid(),$1,$2,$3,$4,'check','event','continuous',ARRAY['comment.created'] FROM generate_series(1,32)`, testWorkspaceID, issue, agent, testUserID)
	req := withURLParam(newRequest("POST", "/", map[string]any{"agent_id": agent, "kind": "at", "after_seconds": 600, "instruction": "check"}), "id", issue)
	rec := httptest.NewRecorder()
	testHandler.CreateIssueWakeup(rec, req)
	if rec.Code != 400 || !strings.Contains(rec.Body.String(), "wakeup_capacity_exceeded") || !strings.Contains(rec.Body.String(), "32") {
		t.Fatalf("capacity error %d: %s", rec.Code, rec.Body.String())
	}
}

func TestIssueWakeupActorFilterAPIAndProjection(t *testing.T) {
	issue := dbfx.Issue(t, "actor filter API")
	target := dbfx.Agent(t, "actor filter target", testRuntimeID)
	source := dbfx.Agent(t, "hidden actor name", testRuntimeID)
	person := dbfx.User(t, "Monitored Person", "actor-projection@multica.test")
	dbfx.Member(t, testWorkspaceID, person, "member")
	reader := dbfx.User(t, "actor reader", "actor-reader@multica.test")
	dbfx.Member(t, testWorkspaceID, reader, "member")
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", issue)
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup_receipt WHERE wakeup_id IN(SELECT id FROM issue_wakeup WHERE issue_id=$1)", issue)
	for _, actor := range []struct{ kind, id string }{{"member", person}, {"agent", source}} {
		req := withURLParam(newRequest("POST", "/", map[string]any{"agent_id": target, "kind": "event", "event_types": []string{"comment.created"}, "filter_actor_type": actor.kind, "filter_actor_id": actor.id, "instruction": "wait for this actor"}), "id", issue)
		rec := httptest.NewRecorder()
		testHandler.CreateIssueWakeup(rec, req)
		if rec.Code != 201 {
			t.Fatalf("actor create %d: %s", rec.Code, rec.Body.String())
		}
		var rule db.IssueWakeup
		if err := json.Unmarshal(rec.Body.Bytes(), &rule); err != nil {
			t.Fatal(err)
		}
		if rule.FilterActorType.String != actor.kind || uuidToString(rule.FilterActorID) != actor.id {
			t.Fatal("actor filter not persisted")
		}
	}
	for _, endpoint := range []func(http.ResponseWriter, *http.Request){testHandler.ListIssueWakeups, testHandler.ListWorkspaceWakeupSummaries, testHandler.ListWorkspaceWakeups} {
		req := withURLParam(newRequest("GET", "/?scope=all", nil), "id", issue)
		req.Header.Set("X-User-ID", reader)
		rec := httptest.NewRecorder()
		endpoint(rec, req)
		if rec.Code != 200 {
			t.Fatal(rec.Body.String())
		}
		body := rec.Body.String()
		if !strings.Contains(body, "Monitored Person") || !strings.Contains(body, person) || !strings.Contains(body, `"filter_actor_type":"agent"`) {
			t.Fatalf("missing actor projection: %s", body)
		}
		if strings.Contains(body, "hidden actor name") || strings.Contains(body, source) {
			t.Fatalf("private actor exposed: %s", body)
		}
	}
}

func TestIssueWakeupInstructionAPI(t *testing.T) {
	issue := dbfx.Issue(t, "edit prompt api")
	agent := dbfx.Agent(t, "edit prompt", testRuntimeID)
	svc := service.IssueWakeupService{Tasks: testHandler.TaskService}
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", issue)
	rule, err := svc.Create(context.Background(), parseUUID(issue), parseUUID(testUserID), pgtype.UUID{}, service.WakeupInput{AgentID: agent, Kind: "at", AfterSeconds: 600, Instruction: "old"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id   string
		body map[string]any
		want int
	}{
		{uuidToString(rule.ID), map[string]any{"instruction": "new", "expected_instruction": "old", "revision": rule.Revision}, 204},
		{uuidToString(rule.ID), map[string]any{"instruction": "overwritten", "expected_instruction": "old", "revision": rule.Revision}, 409},
		{uuidToString(rule.ID), map[string]any{"instruction": " ", "expected_instruction": "new", "revision": rule.Revision}, 400},
		{uuidToString(rule.ID), map[string]any{"instruction": "new", "expected_instruction": "new", "revision": rule.Revision, "enabled": true}, 400},
		{"not-a-uuid", map[string]any{"instruction": "new", "expected_instruction": "new", "revision": rule.Revision}, 400},
	} {
		req := withURLParams(newRequest("PATCH", "/", tc.body), "id", issue, "wakeupID", tc.id)
		testutil.Call(t, testHandler.EditIssueWakeupInstruction, req).Want(tc.want)
	}
}

// An agent run that turns off a wakeup on another issue is named on the rule
// (#12137); a task header the request cannot vouch for is not.
func TestDisableIssueWakeupRecordsAgentRun(t *testing.T) {
	issue := dbfx.Issue(t, "wake disable target")
	other := dbfx.Issue(t, "wake disable batch")
	agent := dbfx.Agent(t, "wake disable actor", testRuntimeID)
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup WHERE issue_id=$1", issue)
	dbfx.Cleanup(t, "DELETE FROM issue_wakeup_receipt WHERE wakeup_id IN(SELECT id FROM issue_wakeup WHERE issue_id=$1)", issue)
	svc := service.IssueWakeupService{Tasks: testHandler.TaskService}
	run := dbfx.Task(t, agent, testutil.Cols{"runtime_id": testRuntimeID, "issue_id": other, "status": "running", "started_at": testutil.Raw("now()"), "originator_user_id": testUserID, "accountable_user_id": testUserID})
	for _, trusted := range []bool{false, true} {
		w, err := svc.Create(context.Background(), parseUUID(issue), parseUUID(testUserID), pgtype.UUID{}, service.WakeupInput{AgentID: agent, Kind: "at", AfterSeconds: 600, Instruction: "check"})
		if err != nil {
			t.Fatal(err)
		}
		req := withURLParams(newRequest("POST", "/", map[string]any{}), "id", issue, "wakeupID", uuidToString(w.ID))
		req.Header.Set("X-Task-ID", run)
		if trusted {
			req.Header.Set("X-Agent-ID", agent)
			req.Header.Set("X-Actor-Source", "task_token")
		}
		rec := httptest.NewRecorder()
		testHandler.DisableIssueWakeup(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("disable %d: %s", rec.Code, rec.Body.String())
		}
		var out struct {
			DisabledReason   *string `json:"disabled_reason"`
			DisabledBy       *string `json:"disabled_by"`
			DisabledByTaskID *string `json:"disabled_by_task_id"`
		}
		if err = json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatal(err)
		}
		if out.DisabledReason == nil || *out.DisabledReason != "manual" || out.DisabledBy == nil || *out.DisabledBy != testUserID {
			t.Fatalf("disabled record = %s", rec.Body.String())
		}
		if gotRun := out.DisabledByTaskID != nil && *out.DisabledByTaskID == run; gotRun != trusted {
			t.Fatalf("trusted=%t recorded run %v", trusted, out.DisabledByTaskID)
		}
	}
}
