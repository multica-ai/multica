package handler

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// The first observer can reassign an issue before CreateIssue returns. The
// update must find and cancel the original owner's unclaimed assignment.
func TestReassignOnIssueCreated(t *testing.T) {
	for _, kind := range []string{"agent", "squad"} {
		for _, when := range []string{protocol.EventIssueCreated, protocol.EventTaskQueued} {
			t.Run(kind+"/"+when, func(t *testing.T) {
				runtimeID := dbfx.Runtime(t, "Reassign on create")
				first := dbfx.Agent(t, "Original owner", runtimeID)
				next := dbfx.Agent(t, "New owner", runtimeID)
				target := first
				if kind == "squad" {
					target = dbfx.Squad(t, "Original squad", first)
				}

				h := *testHandler
				bus := events.New()
				wake := &terminalWakeupRecorder{}
				tasks := service.NewTaskService(h.Queries, testPool, nil, bus, wake)
				h.IssueService = service.NewIssueService(h.Queries, testPool, bus, nil, tasks)
				var issueID string
				bus.Subscribe(protocol.EventIssueCreated, func(e events.Event) {
					issueID = e.Payload.(map[string]any)["issue"].(IssueResponse).ID
					t.Cleanup(func() { dbfx.Exec(t, testutil.DeleteIssueByID, issueID) })
				})
				bus.Subscribe(when, func(events.Event) {
					updateIssueForTest(t, issueID, map[string]any{"assignee_type": "agent", "assignee_id": next}).Want(http.StatusOK)
				})
				// Only the creating request uses this bus. The update publishes separately.
				if when == protocol.EventIssueCreated {
					bus.Subscribe(protocol.EventTaskQueued, func(events.Event) {
						t.Error("creator announced the old assignment after it was cancelled")
					})
				}
				var response IssueResponse
				testutil.Call(t, h.CreateIssue, newRequest("POST", "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
					"title":         "Reassign on create " + uuid.NewString(),
					"assignee_type": kind,
					"assignee_id":   target,
				})).Want(http.StatusCreated).JSON(&response)
				if response.RunOutcome != nil && response.RunOutcome.Status == DispatchQueued {
					t.Errorf("reported the cancelled initial assignment as queued: %+v", response.RunOutcome)
				}
				if len(wake.calls) != 0 {
					t.Errorf("woke daemon for the cancelled assignment: %v", wake.calls)
				}
				if issueID == "" {
					t.Fatal("missing issue:created")
				}
				if old, err := tasks.ClaimTask(t.Context(), parseUUID(first)); err != nil || old != nil {
					t.Fatalf("original assignee claimed work after reassignment: task=%v, err=%v", old != nil, err)
				}
				claimed, err := tasks.ClaimTask(t.Context(), parseUUID(next))
				if err != nil || claimed == nil || claimed.IssueID != parseUUID(issueID) {
					t.Fatalf("new assignee did not claim the created issue: task=%v, err=%v", claimed != nil, err)
				}
			})
		}
	}
}

// The task owner fence can make CreateAgentTask return no row. Inject that
// result only on this request's transaction, leaving the shared tables alone.
type noInitialTaskStarter struct{ txStarter }

func (s noInitialTaskStarter) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := s.txStarter.Begin(ctx)
	if err != nil {
		return nil, err
	}
	return noInitialTaskTx{tx}, nil
}

type noInitialTaskTx struct{ pgx.Tx }

func (tx noInitialTaskTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if strings.HasPrefix(sql, "-- name: CreateAgentTask ") {
		return tx.Tx.QueryRow(ctx, "SELECT 1 WHERE false")
	}
	return tx.Tx.QueryRow(ctx, sql, args...)
}

func TestCreateIssueRollsBackWhenInitialTaskInsertReturnsNoRow(t *testing.T) {
	runtimeID := dbfx.Runtime(t, "Missing initial run")
	agent := dbfx.Agent(t, "Initial assignee", runtimeID)
	title := "Retry initial assignment " + uuid.NewString()
	body := map[string]any{"title": title, "assignee_type": "agent", "assignee_id": agent}
	h := *testHandler
	bus := events.New()
	bus.SubscribeAll(func(e events.Event) { t.Errorf("published %s on rollback", e.Type) })
	starter := noInitialTaskStarter{testPool}
	h.IssueService = service.NewIssueService(h.Queries, starter, bus, nil, service.NewTaskService(h.Queries, starter, nil, bus))
	testutil.Call(t, h.CreateIssue, newRequest("POST", "/api/issues?workspace_id="+testWorkspaceID, body)).Want(http.StatusInternalServerError)
	if n := dbfx.Count(t, "SELECT count(*) FROM issue WHERE workspace_id = $1 AND title = $2", testWorkspaceID, title); n != 0 {
		t.Fatalf("committed %d issues after a failed enqueue", n)
	}

	// A retry must not hit the active-duplicate guard on a stranded issue.
	created := createIssueForTest(t, body)
	if runs := assignmentRuns(t, created.ID, agent); len(runs) != 1 || runs[0][1] != "queued" {
		t.Fatalf("retry runs = %v, want one queued run", runs)
	}
}

// Only a signed-in member's own request can use their existing machine grant.
func TestCreateIssueInitialRunUsesTheAssignersSession(t *testing.T) {
	m := newProtectedMachine(t)
	m.verify(t, m.owner, m.secret)
	for _, signedIn := range []bool{false, true} {
		r := newRequestAs(m.owner, http.MethodPost, "/api/issues?workspace_id="+testWorkspaceID, map[string]any{
			"title": "Verify initial assignment " + uuid.NewString(), "assignee_type": "agent", "assignee_id": m.agentID,
		})
		if signedIn {
			r = inSession(r, m.owner)
		}
		var issue IssueResponse
		testutil.Call(t, testHandler.CreateIssue, r).Want(http.StatusCreated).JSON(&issue)
		t.Cleanup(func() { dbfx.Exec(t, testutil.DeleteIssueByID, issue.ID) })
		var taskID string
		dbfx.QueryRow(t, "SELECT id FROM agent_task_queue WHERE issue_id = $1 AND agent_id = $2", issue.ID, m.agentID).Scan(&taskID)
		wantHeld(t, taskID, !signedIn)
		want := ""
		if signedIn {
			want = taskID
		}
		if got := m.claim(t); got != want {
			t.Fatalf("signed in = %v, claimed %q, want %q", signedIn, got, want)
		}
	}
}
