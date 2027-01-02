package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/auth"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

type dispatchFixture struct {
	h                     *Handler
	issue, agent, runtime string
}

func newDispatchFixture(t *testing.T) dispatchFixture {
	t.Helper()
	h := New(testHandler.Queries, testPool, testHandler.Hub, events.New(), service.NewEmailService(), nil, nil, analytics.NoopClient{}, Config{})
	runtime := dbfx.Runtime(t, "Dispatch runtime")
	agent := dbfx.Agent(t, "Dispatch agent", runtime)
	issue := dbfx.Issue(t, "Dispatch issue", testutil.Cols{"assignee_type": "agent", "assignee_id": agent})
	dbfx.Cleanup(t, testutil.DeleteTasksWhere("issue_id=$1"), issue)
	return dispatchFixture{h, issue, agent, runtime}
}

func (f dispatchFixture) request(body any) *http.Request {
	req := withURLParam(newRequest("POST", "/api/issues/"+f.issue+"/dispatch", body), "id", f.issue)
	return req.WithContext(middleware.WithPrincipal(req.Context(), middleware.Principal{CredentialType: middleware.CredentialPAT, UserID: testUserID}))
}

func (f dispatchFixture) dispatch(body any) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	f.h.DispatchIssue(w, f.request(body))
	return w
}

func (f dispatchFixture) checkCounts(t *testing.T, tasks, comments int) {
	t.Helper()
	n := dbfx.Count(t, "SELECT count(*) FROM agent_task_queue WHERE issue_id=$1", f.issue)
	m := dbfx.Count(t, "SELECT count(*) FROM comment WHERE issue_id=$1", f.issue)
	if n != tasks || m != comments {
		t.Fatalf("tasks=%d comments=%d, want %d and %d", n, m, tasks, comments)
	}
}

func (f dispatchFixture) receipt(t *testing.T, w *httptest.ResponseRecorder) db.AgentTaskQueue {
	t.Helper()
	var got DispatchOutcome
	if w.Code != http.StatusAccepted || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.TaskID == nil || got.Status != DispatchQueued {
		t.Fatalf("expected receipt, got %d %s", w.Code, w.Body)
	}
	task, err := f.h.Queries.GetAgentTask(t.Context(), parseUUID(*got.TaskID))
	if err != nil || task.Status != string(got.Status) || task.AgentID != parseUUID(f.agent) || task.IssueID != parseUUID(f.issue) || task.RuntimeID != parseUUID(f.runtime) || task.RerunOfTaskID.Valid {
		t.Fatalf("receipt does not match committed run: %s err=%v", w.Body, err)
	}
	return task
}

type dispatchWake func(string, string)

func (wake dispatchWake) NotifyTaskAvailable(runtime, task string) { wake(runtime, task) }

func TestIssueDispatchReceipt(t *testing.T) {
	f := newDispatchFixture(t)
	var notified []string
	queued := 0
	f.h.Bus.Subscribe(protocol.EventTaskQueued, func(events.Event) {
		queued++
		if taskCountFor(t, f.issue, f.agent) != 1 || len(notified) != 0 {
			t.Error("queued event must follow commit and precede wake")
		}
	})
	f.h.TaskService.Wakeup = dispatchWake(func(runtime, id string) {
		// An independent connection must see the run before the first wake.
		if runtime != f.runtime || taskCountFor(t, f.issue, f.agent) != 1 {
			t.Error("notified before commit or for the wrong runtime")
		}
		notified = append(notified, id)
	})
	body := map[string]string{"agent_id": f.agent}
	task := f.receipt(t, f.dispatch(body))
	if task.TriggerCommentID.Valid || task.OriginatorUserID != parseUUID(testUserID) || task.AccountableUserID != task.OriginatorUserID || task.WorkflowStep.String != "todo" {
		t.Fatal("unexpected assignment context")
	}
	if w := f.dispatch(body); w.Code != 409 || !strings.Contains(w.Body.String(), "already_active") {
		t.Fatalf("duplicate: %d %s", w.Code, w.Body)
	}
	f.checkCounts(t, 1, 0)
	if queued != 1 || len(notified) != 1 || notified[0] != uuidToString(task.ID) {
		t.Fatalf("wakes %v", notified)
	}
}

func TestIssueDispatchCrossIssueTaskToken(t *testing.T) {
	f := newDispatchFixture(t)
	comments := 0
	f.h.Bus.Subscribe(protocol.EventCommentCreated, func(events.Event) {
		comments++
		f.checkCounts(t, 1, 1)
	})
	other := dbfx.Agent(t, "Orchestrator", f.runtime)
	mentioned := dbfx.Agent(t, "Mentioned agent", f.runtime, testutil.Cols{"permission_mode": "public_to"})
	dbfx.Insert(t, "agent_invocation_target", testutil.Cols{"agent_id": mentioned, "target_type": "workspace", "target_id": testWorkspaceID})
	originator := createPlainMember(t, uuid.NewString()+"@example.test")
	source := dbfx.Issue(t, "Orchestrate")
	parent := dbfx.Task(t, other, testutil.Cols{"issue_id": source, "runtime_id": f.runtime, "status": "running", "started_at": testutil.Raw("now()"), "originator_user_id": originator, "accountable_user_id": originator})
	token := "mat_fixture_" + parent
	if _, err := f.h.Queries.CreateTaskToken(t.Context(), db.CreateTaskTokenParams{
		TokenHash: auth.HashToken(token), TaskID: parseUUID(parent), AgentID: parseUUID(other), UserID: parseUUID(testUserID), WorkspaceID: parseUUID(testWorkspaceID),
		ExpiresAt: pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true},
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.h.Queries.DeleteTaskTokensByTask(context.Background(), parseUUID(parent)) })
	router := chi.NewRouter()
	router.Use(middleware.Auth(f.h.Queries, nil, nil), middleware.RequireWorkspaceMember(f.h.Queries))
	router.Post("/api/issues/{id}/dispatch", f.h.DispatchIssue)
	instruction := "Read the report [@mentioned](mention://agent/" + mentioned + ") [@all](mention://all/all)"
	post := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		req := newRequest("POST", "/api/issues/"+f.issue+"/dispatch", map[string]string{"agent_id": f.agent, "comment": instruction})
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("X-Agent-ID", f.agent)
		req.Header.Set("X-Task-ID", uuid.NewString())
		router.ServeHTTP(w, req)
		return w
	}
	// The credential's runtime owner owns the private target. The human who
	// started this task does not and gains no rights from that fact.
	if w := post(); w.Code != 403 || !strings.Contains(w.Body.String(), "invocation_not_allowed") {
		t.Fatalf("private target: %d %s", w.Code, w.Body)
	}
	f.checkCounts(t, 0, 0)
	dbfx.Exec(t, "UPDATE agent SET permission_mode='public_to' WHERE id=$1", f.agent)
	dbfx.Insert(t, "agent_invocation_target", testutil.Cols{"agent_id": f.agent, "target_type": "member", "target_id": originator})
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='queued' WHERE id=$1", parent)
	if w := post(); w.Code != 403 || !strings.Contains(w.Body.String(), "invocation_not_allowed") {
		t.Fatalf("non-running caller: %d %s", w.Code, w.Body)
	}
	dbfx.Exec(t, "UPDATE agent_task_queue SET status='running', originator_user_id=NULL WHERE id=$1", parent)
	if w := post(); w.Code != 403 {
		t.Fatalf("missing originator: %d %s", w.Code, w.Body)
	}
	f.checkCounts(t, 0, 0)
	dbfx.Exec(t, "UPDATE agent_task_queue SET originator_user_id=$2 WHERE id=$1", parent, originator)
	task := f.receipt(t, post())
	if task.OriginatorUserID != parseUUID(originator) || task.AccountableUserID != task.OriginatorUserID || task.DelegatedFromTaskID != parseUUID(parent) || !task.TriggerCommentID.Valid {
		t.Fatal("delegation lost its exact authorizing run or human")
	}
	note, err := f.h.Queries.GetComment(t.Context(), task.TriggerCommentID)
	if comments != 1 || err != nil || note.SourceTaskID != parseUUID(parent) || note.AuthorID != parseUUID(other) || note.AuthorType != "agent" || note.Content != "/note "+instruction {
		t.Fatalf("wrong note lineage or body: %v", err)
	}
	f.checkCounts(t, 1, 1)
	claim := claimCommentDeliveryFixture(t, commentDeliveryFixture{runtimeID: f.runtime}, protocol.DaemonCapabilityCoalescedCommentsV1)
	delivered := deliveredCommentIDsForTask(t, uuidToString(task.ID))
	if claim.ID != uuidToString(task.ID) || claim.TriggerCommentContent != note.Content || len(claim.CoalescedComments) != 0 || claim.HandoffNote != "" || len(delivered) != 1 || delivered[0] != uuidToString(note.ID) {
		t.Fatalf("expected exactly one delivered note on receipt task, got delivered IDs %v", delivered)
	}
	// A completion scan must not re-route the note to the mentioned agent.
	prior := dbfx.Task(t, mentioned, testutil.Cols{"issue_id": f.issue, "runtime_id": f.runtime, "status": "completed", "created_at": testutil.Raw("now() - interval '1 hour'")})
	finished, err := f.h.Queries.GetAgentTask(t.Context(), parseUUID(prior))
	if err != nil {
		t.Fatal(err)
	}
	f.h.reconcileCommentsOnCompletion(t.Context(), &finished)
	f.checkCounts(t, 2, 1)
	// Complete the source after authentication, before the target admits
	// work. A stale credential must fail before even reporting target state.
	w := f.raceWriter(t, "SELECT id FROM issue WHERE id=$1 FOR NO KEY UPDATE", post, func() {
		dbfx.Exec(t, "UPDATE agent_task_queue SET status='completed' WHERE id=$1", parent)
	})
	if w.Code != 403 || !strings.Contains(w.Body.String(), "invocation_not_allowed") {
		t.Fatalf("source completed during dispatch: %d %s", w.Code, w.Body)
	}
	f.checkCounts(t, 2, 1)
	if w := post(); w.Code != 401 {
		t.Fatalf("finished caller: %d %s", w.Code, w.Body)
	}
}

func TestIssueDispatchConcurrent(t *testing.T) {
	f := newDispatchFixture(t)
	results := make(chan *httptest.ResponseRecorder, 4)
	for range cap(results) {
		go func() { results <- f.dispatch(map[string]string{"agent_id": f.agent, "comment": "one pass"}) }()
	}
	wins := 0
	for range cap(results) {
		w := <-results
		switch w.Code {
		case 202:
			f.receipt(t, w)
			wins++
		case 409:
			if strings.Contains(w.Body.String(), "task_id") {
				t.Error("loser received an ID")
			}
		default:
			t.Fatalf("unexpected response: %d %s", w.Code, w.Body)
		}
	}
	if wins != 1 {
		t.Fatalf("got %d receipts", wins)
	}
	f.checkCounts(t, 1, 1)
}

func TestIssueDispatchRollback(t *testing.T) {
	f := newDispatchFixture(t)
	f.h.Bus.SubscribeAll(func(e events.Event) { t.Errorf("published %s on rollback", e.Type) })
	f.h.TaskService.TxStarter = rollbackOnCommitTxStarter{pool: testPool}
	f.h.TaskService.Wakeup = dispatchWake(func(string, string) { t.Error("notified on rollback") })
	w := f.dispatch(map[string]string{"agent_id": f.agent, "comment": "roll back"})
	if w.Code != 500 || strings.Contains(w.Body.String(), "task_id") || strings.Contains(w.Body.String(), "forced commit") {
		t.Fatalf("rollback: %d %s", w.Code, w.Body)
	}
	f.checkCounts(t, 0, 0)
}

func (f dispatchFixture) raceWriter(t *testing.T, query string, post func() *httptest.ResponseRecorder, blocked func()) *httptest.ResponseRecorder {
	t.Helper()
	tx, err := testPool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	if _, err := tx.Exec(t.Context(), query, f.issue); err != nil {
		t.Fatal(err)
	}
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() { done <- post() }()
	if !waitForWaiterBlockedBy(t, int(tx.Conn().PgConn().PID()), time.Minute) {
		t.Fatal("dispatch did not wait for issue writer")
	}
	if blocked != nil {
		blocked()
	}
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	return <-done
}

func TestIssueDispatchStatusRace(t *testing.T) {
	for _, change := range []string{"status='done'", "assignee_id=NULL,assignee_type=NULL", "status='in_progress'"} {
		t.Run(change, func(t *testing.T) {
			f := newDispatchFixture(t)
			w := f.raceWriter(t, "UPDATE issue SET "+change+" WHERE id=$1", func() *httptest.ResponseRecorder {
				return f.dispatch(map[string]string{"agent_id": f.agent, "comment": "do not reopen"})
			}, nil)
			if w.Code != 409 {
				t.Fatalf("stale dispatch: %d %s", w.Code, w.Body)
			}
			f.checkCounts(t, 0, 0)
		})
	}
}

func TestIssueDispatchRefusals(t *testing.T) {
	for _, status := range []string{"queued", "deferred", "running", "dispatched", "waiting_local_directory"} {
		t.Run(status, func(t *testing.T) {
			f := newDispatchFixture(t)
			id := dbfx.Task(t, f.agent, testutil.Cols{"issue_id": f.issue, "runtime_id": f.runtime, "status": status})
			w := f.dispatch(map[string]string{"agent_id": f.agent, "comment": "new request"})
			task, err := f.h.Queries.GetAgentTask(t.Context(), parseUUID(id))
			if w.Code != 409 || err != nil || task.Status != status || task.TriggerCommentID.Valid || len(task.CoalescedCommentIds) != 0 {
				t.Fatalf("busy: %d %s err=%v", w.Code, w.Body, err)
			}
			f.checkCounts(t, 1, 0)
		})
	}
	for _, tc := range []struct {
		name, sql string
		code      int
	}{
		{"backlog", "UPDATE issue SET status='backlog' WHERE id=$1", 409},
		{"done", "UPDATE issue SET status='done' WHERE id=$1", 409},
		{"blocked", "UPDATE issue SET status='blocked' WHERE id=$1", 409},
		{"cancelled", "UPDATE issue SET status='cancelled' WHERE id=$1", 409},
		{"triage", "UPDATE issue SET triage_state='pending' WHERE id=$1", 403},
		{"unassigned", "UPDATE issue SET assignee_type=NULL,assignee_id=NULL WHERE id=$1", 409},
		{"archived", "UPDATE agent SET archived_at=now() WHERE id=(SELECT assignee_id FROM issue WHERE id=$1)", 409},
		{"unbound", "UPDATE agent SET runtime_id=NULL WHERE id=(SELECT assignee_id FROM issue WHERE id=$1)", 409},
		{"offline", "UPDATE agent_runtime SET status='offline' WHERE id=(SELECT runtime_id FROM agent WHERE id=(SELECT assignee_id FROM issue WHERE id=$1))", 409},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDispatchFixture(t)
			dbfx.Exec(t, tc.sql, f.issue)
			w := f.dispatch(map[string]string{"agent_id": f.agent, "comment": "do not persist"})
			if w.Code != tc.code || strings.Contains(w.Body.String(), "task_id") {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			f.checkCounts(t, 0, 0)
		})
	}
	for _, stage := range []bool{true, false} {
		t.Run(fmt.Sprintf("dependency stage=%t", stage), func(t *testing.T) {
			f := newDispatchFixture(t)
			parent := dbfx.Issue(t, "Parent")
			first := dbfx.Issue(t, "Earlier work", testutil.Cols{"parent_issue_id": parent, "stage": 1})
			if stage {
				dbfx.Exec(t, "UPDATE issue SET parent_issue_id=$1,stage=2 WHERE id=$2", parent, f.issue)
			} else {
				dbfx.Exec(t, "INSERT INTO issue_blocker(workspace_id,issue_id,blocker_issue_id,created_by_type,created_by_id) VALUES($1,$2,$3,'member',$4)", testWorkspaceID, f.issue, first, testUserID)
				dbfx.Cleanup(t, "DELETE FROM issue_blocker WHERE issue_id=$1", f.issue)
			}
			if w := f.dispatch(map[string]string{"agent_id": f.agent, "comment": "wait"}); w.Code != 409 {
				t.Fatalf("blocked: %d %s", w.Code, w.Body)
			}
			f.checkCounts(t, 0, 0)
		})
	}
}

func TestIssueDispatchAccessAndInput(t *testing.T) {
	f := newDispatchFixture(t)
	body := map[string]string{"agent_id": f.agent, "comment": "protected"}
	for _, bad := range []map[string]string{
		{}, {"agent_id": "invalid"}, {"agent_id": f.agent, "comment": "  "},
		{"agent_id": f.agent, "force": "true"}, {"agent_id": f.agent, "actor_id": testUserID},
		{"agent_id": f.agent, "comment": strings.Repeat("x", 65537)},
	} {
		if w := f.dispatch(bad); w.Code < 400 || w.Code >= 500 {
			t.Fatalf("bad input: %d", w.Code)
		}
	}
	for _, source := range []string{"task_token", "mcp", "other"} {
		r := f.request(body)
		r.Header.Set("X-Actor-Source", source)
		r.Header.Set("X-Agent-ID", f.agent)
		r.Header.Set("X-Task-ID", uuid.NewString())
		testutil.Call(t, f.h.DispatchIssue, r).Want(403)
	}
	if w := f.dispatch(map[string]string{"agent_id": uuid.NewString()}); w.Code != 409 {
		t.Fatalf("wrong assignee: %d", w.Code)
	}
	squad := dbfx.Squad(t, "Dispatch squad", f.agent)
	dbfx.Exec(t, "UPDATE issue SET assignee_type='squad',assignee_id=$2 WHERE id=$1", f.issue, squad)
	if w := f.dispatch(body); w.Code != 409 {
		t.Fatalf("squad bypass: %d", w.Code)
	}
	private := newPrivateProjectFixture(t)
	dbfx.Exec(t, "UPDATE issue SET assignee_type='agent',assignee_id=$2,project_id=$3 WHERE id=$1", f.issue, f.agent, private.projectID)
	r := f.request(body)
	r.Header.Set("X-User-ID", private.outsider)
	r = r.WithContext(middleware.WithPrincipal(r.Context(), middleware.Principal{CredentialType: middleware.CredentialPAT, UserID: private.outsider}))
	testutil.Call(t, f.h.DispatchIssue, r).Want(404)
	dbfx.Exec(t, "UPDATE agent SET owner_id=$2,permission_mode='public_to' WHERE id=$1", f.agent, private.outsider)
	dbfx.Insert(t, "agent_invocation_target", testutil.Cols{"agent_id": f.agent, "target_type": "workspace", "target_id": testWorkspaceID})
	if w := f.dispatch(body); w.Code != 403 || !strings.Contains(w.Body.String(), "project_access_blocked") {
		t.Fatalf("agent owner outside project: %d %s", w.Code, w.Body)
	}
	f.checkCounts(t, 0, 0)
}

func TestIssueDispatchWorkspaceAndParking(t *testing.T) {
	f := newDispatchFixture(t)
	workspace := dbfx.Workspace(t, "Separate", uuid.NewString())
	r := f.request(map[string]string{"agent_id": f.agent})
	r.Header.Set("X-Workspace-ID", workspace)
	testutil.Call(t, f.h.DispatchIssue, r).Want(404)
	foreign := dbfx.Agent(t, "Foreign", "", testutil.Cols{"workspace_id": workspace})
	dbfx.Exec(t, "UPDATE issue SET assignee_id=$2 WHERE id=$1", f.issue, foreign)
	if w := f.dispatch(map[string]string{"agent_id": foreign}); w.Code != 403 || !strings.Contains(w.Body.String(), "invocation_not_allowed") {
		t.Fatalf("foreign agent: %d %s", w.Code, w.Body)
	}
	for _, category := range []string{"unstarted", "closed"} {
		entry := createTestCustomStatus(t, "dispatch_"+category, category)
		if category == "unstarted" {
			dbfx.Exec(t, "UPDATE issue_status SET parks_agent=true WHERE id=$1", entry.ID)
		}
		dbfx.Exec(t, "UPDATE issue SET assignee_id=$2,status=$3 WHERE id=$1", f.issue, f.agent, entry.Key)
		if w := f.dispatch(map[string]string{"agent_id": f.agent, "comment": "no start"}); w.Code != 409 {
			t.Fatalf("status %s: %d %s", category, w.Code, w.Body)
		}
	}
	f.checkCounts(t, 0, 0)
}

func TestIssueDispatchInsertConflict(t *testing.T) {
	f := newDispatchFixture(t)
	// Inject the pending-slot failure only on this fixture, after the
	// uncommitted note is visible to the task insert.
	name := "dispatch_conflict_" + strings.ReplaceAll(f.issue, "-", "")
	dbfx.Exec(t, fmt.Sprintf(`CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $$
	BEGIN
		IF EXISTS (SELECT 1 FROM comment WHERE id=NEW.trigger_comment_id AND issue_id=NEW.issue_id) THEN
			RAISE unique_violation USING CONSTRAINT='idx_one_pending_task_per_issue_agent_thread';
		END IF;
		RETURN NEW;
	END; $$`, name))
	dbfx.Cleanup(t, "DROP FUNCTION IF EXISTS "+name+"()")
	if err := testutil.ExecDDL(t.Context(), testPool, fmt.Sprintf(`CREATE TRIGGER %s BEFORE INSERT ON agent_task_queue
		FOR EACH ROW WHEN (NEW.issue_id='%s'::uuid) EXECUTE FUNCTION %s()`, name, f.issue, name)); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := testutil.ExecDDL(context.Background(), testPool, "DROP TRIGGER IF EXISTS "+name+" ON agent_task_queue"); err != nil {
			t.Error(err)
		}
	})
	f.h.Bus.SubscribeAll(func(e events.Event) { t.Errorf("published %s on conflict", e.Type) })
	f.h.TaskService.Wakeup = dispatchWake(func(string, string) { t.Error("notified on conflict") })
	w := f.dispatch(map[string]string{"agent_id": f.agent, "comment": "must roll back"})
	if w.Code != 409 || !strings.Contains(w.Body.String(), "already_active") || strings.Contains(w.Body.String(), "idx_") {
		t.Fatalf("conflict: %d %s", w.Code, w.Body)
	}
	f.checkCounts(t, 0, 0)
}
