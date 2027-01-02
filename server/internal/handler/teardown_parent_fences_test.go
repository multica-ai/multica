package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The write fences that let the foreign keys from autopilot_run,
// autopilot_trigger, squad_member and issue_to_label to their parents be
// dropped (MUL-11571). Each writer takes FOR KEY SHARE on the parent row, the
// lock the key takes, and each deleter locks the parent before it deletes the
// children. Run against today's schema, a writer that relied on the key alone
// would wait just the same but then fail with 23503; these tests require the
// fence's own result instead.

// startFencedWriter runs write on a connection of its own and returns that
// connection's backend pid, so the caller can wait for the write to park on a
// lock, and a channel that delivers the write's error once it finishes.
func startFencedWriter(t *testing.T, ctx context.Context, write func(q *db.Queries) error) (int32, <-chan error) {
	t.Helper()
	conn, err := testPool.Acquire(ctx)
	if err != nil {
		t.Fatalf("acquire writer: %v", err)
	}
	var pid int32
	if err := conn.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		conn.Release()
		t.Fatalf("writer pid: %v", err)
	}
	done := make(chan error, 1)
	go func(conn *pgxpool.Conn) {
		defer conn.Release()
		done <- write(db.New(conn))
	}(conn)
	return pid, done
}

func setupRow(t *testing.T, sql string, args ...any) string {
	t.Helper()
	var id string
	if err := testPool.QueryRow(context.Background(), sql, args...).Scan(&id); err != nil {
		t.Fatalf("setup: %v\n%s", err, sql)
	}
	return id
}

func countRows(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := testPool.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("count: %v\n%s", err, sql)
	}
	return n
}

// TestTeardownParentLock_FencesChildWrites interleaves a run, a trigger and a
// squad member with the teardown step that deletes their parent. The writer
// parks on the parent lock; once teardown commits it must find the parent gone
// and write no row.
func TestTeardownParentLock_FencesChildWrites(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	cases := []struct {
		name     string
		lock     func(ctx context.Context, q *db.Queries, ws string) error
		delete   func(ctx context.Context, q *db.Queries, ws string) error
		write    func(ctx context.Context, q *db.Queries, parent, agent string) error
		children string
		parent   func(t *testing.T, f workspaceDeletePathFixture) string
	}{
		{
			name: "autopilot run",
			lock: func(ctx context.Context, q *db.Queries, ws string) error {
				return q.LockWorkspaceAutopilotsForDelete(ctx, parseUUID(ws))
			},
			delete: func(ctx context.Context, q *db.Queries, ws string) error {
				return q.DeleteWorkspaceAutopilots(ctx, parseUUID(ws))
			},
			write: func(ctx context.Context, q *db.Queries, parent, _ string) error {
				_, err := q.CreateAutopilotRun(ctx, db.CreateAutopilotRunParams{
					AutopilotID: parseUUID(parent), Source: "manual", Status: "running",
				})
				return err
			},
			children: `SELECT count(*) FROM autopilot_run WHERE autopilot_id = $1`,
			parent:   insertFenceAutopilot,
		},
		{
			name: "autopilot trigger",
			lock: func(ctx context.Context, q *db.Queries, ws string) error {
				return q.LockWorkspaceAutopilotsForDelete(ctx, parseUUID(ws))
			},
			delete: func(ctx context.Context, q *db.Queries, ws string) error {
				return q.DeleteWorkspaceAutopilots(ctx, parseUUID(ws))
			},
			write: func(ctx context.Context, q *db.Queries, parent, _ string) error {
				_, err := q.CreateAutopilotTrigger(ctx, db.CreateAutopilotTriggerParams{
					AutopilotID: parseUUID(parent), Kind: "api", Enabled: true,
				})
				return err
			},
			children: `SELECT count(*) FROM autopilot_trigger WHERE autopilot_id = $1`,
			parent:   insertFenceAutopilot,
		},
		{
			name: "squad member",
			lock: func(ctx context.Context, q *db.Queries, ws string) error {
				return q.LockWorkspaceSquadsForDelete(ctx, parseUUID(ws))
			},
			delete: func(ctx context.Context, q *db.Queries, ws string) error {
				return q.DeleteWorkspaceSquadsAndSkills(ctx, parseUUID(ws))
			},
			write: func(ctx context.Context, q *db.Queries, parent, agent string) error {
				_, err := q.AddSquadMember(ctx, db.AddSquadMemberParams{
					SquadID: parseUUID(parent), MemberType: "agent", MemberID: parseUUID(agent), Role: "member",
				})
				return err
			},
			children: `SELECT count(*) FROM squad_member WHERE squad_id = $1`,
			parent: func(t *testing.T, f workspaceDeletePathFixture) string {
				return setupRow(t, `
INSERT INTO squad (workspace_id, name, leader_id, creator_id)
VALUES ($1, 'fenced squad', $2, $3) RETURNING id`, f.victimID, f.victimAgent, testUserID)
			},
		},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f := newWorkspaceDeletePathFixture(t, "parentfence"+string(rune('a'+i)))
			parent := tc.parent(t, f)

			holder, err := testPool.Begin(ctx)
			if err != nil {
				t.Fatalf("begin teardown: %v", err)
			}
			defer holder.Rollback(ctx)
			hq := db.New(holder)
			if err := tc.lock(ctx, hq, f.victimID); err != nil {
				t.Fatalf("lock parents: %v", err)
			}

			pid, done := startFencedWriter(t, ctx, func(q *db.Queries) error {
				return tc.write(ctx, q, parent, f.victimAgent)
			})
			waitForBlockedWriter(t, ctx, pid)

			if err := tc.delete(ctx, hq, f.victimID); err != nil {
				t.Fatalf("delete parents: %v", err)
			}
			if err := holder.Commit(ctx); err != nil {
				t.Fatalf("commit teardown: %v", err)
			}
			if err := <-done; !errors.Is(err, pgx.ErrNoRows) {
				t.Fatalf("write after the parent was deleted = %v, want pgx.ErrNoRows from the fence", err)
			}
			if n := countRows(t, tc.children, parent); n != 0 {
				t.Fatalf("%d rows still name the deleted parent", n)
			}
		})
	}
}

func insertFenceAutopilot(t *testing.T, f workspaceDeletePathFixture) string {
	return setupRow(t, `
INSERT INTO autopilot (workspace_id, title, assignee_type, assignee_id, execution_mode, created_by_type, created_by_id)
VALUES ($1, 'fenced autopilot', 'agent', $2, 'run_only', 'member', $3) RETURNING id`, f.victimID, f.victimAgent, testUserID)
}

func insertFenceLabel(t *testing.T, ws, resourceType string) string {
	return setupRow(t, `
INSERT INTO issue_label (workspace_id, resource_type, name, description, color)
VALUES ($1, $2, 'fenced ' || $2, '', '#000000') RETURNING id`, ws, resourceType)
}

// TestDeleteLabel_WaitsForAttachInFlight starts an attach and leaves it open,
// holding its lock on the label, then deletes the label. DeleteLabel must wait
// for the attach and then remove the assignment it committed. agent_to_label
// never had a foreign key, so the agent case is the one the old order (clean
// up the assignments, then delete the label) lost a row in.
func TestDeleteLabel_WaitsForAttachInFlight(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	cases := []struct {
		name         string
		resourceType string
		attach       func(ctx context.Context, q *db.Queries, f workspaceDeletePathFixture, label string) error
		assignments  string
	}{
		{
			name:         "agent",
			resourceType: "agent",
			attach: func(ctx context.Context, q *db.Queries, f workspaceDeletePathFixture, label string) error {
				return q.AttachLabelToAgent(ctx, db.AttachLabelToAgentParams{
					AgentID: parseUUID(f.victimAgent), LabelID: parseUUID(label), WorkspaceID: parseUUID(f.victimID),
				})
			},
			assignments: `SELECT count(*) FROM agent_to_label WHERE label_id = $1`,
		},
		{
			name:         "issue",
			resourceType: "issue",
			attach: func(ctx context.Context, q *db.Queries, f workspaceDeletePathFixture, label string) error {
				row, err := q.AttachLabelToIssue(ctx, db.AttachLabelToIssueParams{
					IssueID: parseUUID(f.victimIssue), LabelID: parseUUID(label), WorkspaceID: parseUUID(f.victimID),
				})
				if err == nil && !row.Changed {
					err = errors.New("attach wrote no row")
				}
				return err
			},
			assignments: `SELECT count(*) FROM issue_to_label WHERE label_id = $1`,
		},
	}
	for i, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			f := newWorkspaceDeletePathFixture(t, "labelfence"+string(rune('a'+i)))
			label := insertFenceLabel(t, f.victimID, tc.resourceType)

			attach, err := testPool.Begin(ctx)
			if err != nil {
				t.Fatalf("begin attach: %v", err)
			}
			defer attach.Rollback(ctx)
			var attachPID uint32
			if err := attach.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&attachPID); err != nil {
				t.Fatalf("attach pid: %v", err)
			}
			if err := tc.attach(ctx, db.New(attach), f, label); err != nil {
				t.Fatalf("attach: %v", err)
			}

			deleted := make(chan *httptest.ResponseRecorder, 1)
			go func() {
				w := httptest.NewRecorder()
				req := newRequest("DELETE", "/api/labels/"+label, nil)
				req.Header.Set("X-Workspace-ID", f.victimID)
				testHandler.DeleteLabel(w, withURLParam(req, "id", label))
				deleted <- w
			}()
			waitForLockWaiters(t, attachPID, 1)

			if err := attach.Commit(ctx); err != nil {
				t.Fatalf("commit attach: %v", err)
			}
			if w := <-deleted; w.Code != http.StatusNoContent {
				t.Fatalf("DeleteLabel = %d, want 204: %s", w.Code, w.Body.String())
			}
			if n := countRows(t, tc.assignments, label); n != 0 {
				t.Fatalf("%d assignments outlived their label", n)
			}
		})
	}
}

// TestAttachLabelToIssue_WaitsOnIssueBeforeLockingLabel pins the attach's lock
// order against workspace teardown, which holds every issue of the workspace
// FOR UPDATE and later deletes its labels. The attach must park on the issue
// without holding its label, or teardown's label delete would deadlock with it.
// Once the label is gone, even a matching revision must remain unconsumed.
func TestAttachLabelToIssue_WaitsOnIssueBeforeLockingLabel(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	t.Run("unguarded", func(t *testing.T) { checkAttachLabelLockOrder(t, false) })
	t.Run("matching revision", func(t *testing.T) { checkAttachLabelLockOrder(t, true) })
}

func checkAttachLabelLockOrder(t *testing.T, guarded bool) {
	ctx := t.Context()
	f := newWorkspaceDeletePathFixture(t, "labelorder")
	label := insertFenceLabel(t, f.victimID, "issue")
	var before int64
	dbfx.QueryRow(t, `SELECT revision FROM issue WHERE id = $1`, f.victimIssue).Scan(&before)

	holder, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin teardown: %v", err)
	}
	defer holder.Rollback(ctx)
	hq := db.New(holder)
	if err := hq.LockWorkspaceTaskOwnerIssues(ctx, parseUUID(f.victimID)); err != nil {
		t.Fatalf("lock issues: %v", err)
	}

	var result db.AttachLabelToIssueRow
	pid, done := startFencedWriter(t, ctx, func(q *db.Queries) error {
		row, err := q.AttachLabelToIssue(ctx, db.AttachLabelToIssueParams{
			IssueID: parseUUID(f.victimIssue), LabelID: parseUUID(label), WorkspaceID: parseUUID(f.victimID),
			ExpectedRevision: pgtype.Int8{Int64: before, Valid: guarded},
		})
		result = row
		return err
	})
	waitForBlockedWriter(t, ctx, pid)

	// A writer holding the label would make this wait; fail fast instead of
	// leaning on the deadlock detector.
	if _, err := holder.Exec(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
		t.Fatalf("set lock timeout: %v", err)
	}
	if _, err := holder.Exec(ctx, testutil.DeleteLabelByID, label); err != nil {
		t.Fatalf("delete the label while the attach waits on its issue: %v", err)
	}
	if err := holder.Commit(ctx); err != nil {
		t.Fatalf("commit teardown: %v", err)
	}
	if err := <-done; err != nil {
		t.Fatalf("attach after its label was deleted = %v, want no row and no error", err)
	}
	if result.Changed {
		t.Error("attach reported a new assignment for a deleted label")
	}
	if guarded && result.IssueRevision != before {
		t.Errorf("attach returned revision %d, want %d", result.IssueRevision, before)
	}
	var after int64
	dbfx.QueryRow(t, `SELECT revision FROM issue WHERE id = $1`, f.victimIssue).Scan(&after)
	if after != before {
		t.Errorf("deleting the label advanced the issue revision from %d to %d", before, after)
	}
	if n := countRows(t, `SELECT count(*) FROM issue_to_label WHERE label_id = $1`, label); n != 0 {
		t.Fatalf("%d assignments name the deleted label", n)
	}
}

// TestCreateAutopilotRun_WaitsOnTriggerBeforeLockingAutopilot pins the run's
// lock order against workspace teardown, which deletes the triggers
// (DeleteWorkspaceAutopilotChildren) before it locks the autopilots. A run that
// names a trigger must park on the trigger without holding its autopilot, or
// teardown's autopilot lock would deadlock with it.
func TestCreateAutopilotRun_WaitsOnTriggerBeforeLockingAutopilot(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	f := newWorkspaceDeletePathFixture(t, "runorder")
	autopilot := insertFenceAutopilot(t, f)
	trigger := setupRow(t, `INSERT INTO autopilot_trigger (autopilot_id, kind) VALUES ($1, 'api') RETURNING id`, autopilot)

	holder, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin teardown: %v", err)
	}
	defer holder.Rollback(ctx)
	hq := db.New(holder)
	if err := hq.DeleteWorkspaceAutopilotChildren(ctx, parseUUID(f.victimID)); err != nil {
		t.Fatalf("delete triggers: %v", err)
	}

	pid, done := startFencedWriter(t, ctx, func(q *db.Queries) error {
		_, err := q.CreateAutopilotRun(ctx, db.CreateAutopilotRunParams{
			AutopilotID: parseUUID(autopilot), TriggerID: parseUUID(trigger), Source: "api", Status: "running",
		})
		return err
	})
	waitForBlockedWriter(t, ctx, pid)

	// A writer holding the autopilot would make this wait; fail fast instead
	// of leaning on the deadlock detector.
	if _, err := holder.Exec(ctx, `SET LOCAL lock_timeout = '5s'`); err != nil {
		t.Fatalf("set lock timeout: %v", err)
	}
	if err := hq.LockWorkspaceAutopilotsForDelete(ctx, parseUUID(f.victimID)); err != nil {
		t.Fatalf("lock the autopilots while the run waits on its trigger: %v", err)
	}
	if err := hq.DeleteWorkspaceAutopilots(ctx, parseUUID(f.victimID)); err != nil {
		t.Fatalf("delete autopilots: %v", err)
	}
	if err := holder.Commit(ctx); err != nil {
		t.Fatalf("commit teardown: %v", err)
	}
	if err := <-done; !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("run after its trigger was deleted = %v, want pgx.ErrNoRows from the fence", err)
	}
	if n := countRows(t, `SELECT count(*) FROM autopilot_run WHERE autopilot_id = $1`, autopilot); n != 0 {
		t.Fatalf("%d runs name the deleted autopilot", n)
	}
}
