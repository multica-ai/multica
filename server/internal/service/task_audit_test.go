package service

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

type agentInvokedRow struct {
	actorType string
	actorID   pgtype.UUID
	targetID  string
	details   map[string]any
}

// agentInvokedRows reads the agent.invoked rows written for one agent; the
// agent id is unique to the calling test's fixture.
func agentInvokedRows(t *testing.T, pool *pgxpool.Pool, agentID string) []agentInvokedRow {
	t.Helper()
	rows, err := pool.Query(context.Background(), `
		SELECT actor_type, actor_id, target_id, details
		FROM security_audit_event
		WHERE action = 'agent.invoked' AND target_type = 'agent' AND target_id = $1
		ORDER BY id`, agentID)
	if err != nil {
		t.Fatalf("read agent.invoked rows: %v", err)
	}
	defer rows.Close()
	var out []agentInvokedRow
	for rows.Next() {
		var r agentInvokedRow
		var raw []byte
		if err := rows.Scan(&r.actorType, &r.actorID, &r.targetID, &raw); err != nil {
			t.Fatalf("scan agent.invoked row: %v", err)
		}
		if err := json.Unmarshal(raw, &r.details); err != nil {
			t.Fatalf("decode details: %v", err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate agent.invoked rows: %v", err)
	}
	return out
}

func assertOneAgentInvoked(t *testing.T, pool *pgxpool.Pool, agentID string, task db.AgentTaskQueue, actorID, origin string, initiatorIsOwner bool) {
	t.Helper()
	rows := agentInvokedRows(t, pool, agentID)
	if len(rows) != 1 {
		t.Fatalf("agent.invoked rows for agent = %d, want 1", len(rows))
	}
	r := rows[0]
	if r.targetID != agentID {
		t.Errorf("target_id = %s, want agent %s", r.targetID, agentID)
	}
	if r.actorType != "member" || util.UUIDToString(r.actorID) != actorID {
		t.Errorf("actor = %s/%s, want member/%s", r.actorType, util.UUIDToString(r.actorID), actorID)
	}
	if got := r.details["task_id"]; got != util.UUIDToString(task.ID) {
		t.Errorf("details.task_id = %v, want %s", got, util.UUIDToString(task.ID))
	}
	if got := r.details["origin"]; got != origin {
		t.Errorf("details.origin = %v, want %s", got, origin)
	}
	if got := r.details["initiator_is_owner"]; got != initiatorIsOwner {
		t.Errorf("details.initiator_is_owner = %v, want %v", got, initiatorIsOwner)
	}
}

func issueForEnqueue(workspaceID, creatorID, agentID, issueID string) db.Issue {
	return db.Issue{
		ID:           util.MustParseUUID(issueID),
		AssigneeID:   util.MustParseUUID(agentID),
		Priority:     "medium",
		CreatorType:  "member",
		CreatorID:    util.MustParseUUID(creatorID),
		WorkspaceID:  util.MustParseUUID(workspaceID),
		AssigneeType: pgtype.Text{String: "agent", Valid: true},
	}
}

func TestIssueAssignEnqueueRecordsAgentInvoked(t *testing.T) {
	pool := newResolveOriginatorPool(t)
	ctx := context.Background()
	q := db.New(pool)

	t.Run("agent owner assigns", func(t *testing.T) {
		workspaceID, ownerID, agentID, issueID := seedAttributionFixture(t, pool)
		svc := &TaskService{Queries: q, TxStarter: pool, Bus: events.New()}
		task, err := svc.EnqueueTaskForIssueByActor(ctx, issueForEnqueue(workspaceID, ownerID, agentID, issueID), util.MustParseUUID(ownerID))
		if err != nil {
			t.Fatalf("EnqueueTaskForIssueByActor: %v", err)
		}
		assertOneAgentInvoked(t, pool, agentID, task, ownerID, auditOriginIssueAssign, true)
	})

	t.Run("another member assigns", func(t *testing.T) {
		workspaceID, ownerID, agentID, issueID := seedAttributionFixture(t, pool)
		actorID := seedExtraMember(t, pool, workspaceID, "audit-assigner")
		svc := &TaskService{Queries: q, TxStarter: pool, Bus: events.New()}
		task, err := svc.EnqueueTaskForIssueByActor(ctx, issueForEnqueue(workspaceID, ownerID, agentID, issueID), util.MustParseUUID(actorID))
		if err != nil {
			t.Fatalf("EnqueueTaskForIssueByActor: %v", err)
		}
		assertOneAgentInvoked(t, pool, agentID, task, actorID, auditOriginIssueAssign, false)
	})
}

// A failed agent.invoked write is logged and counted but never blocks the run
// (only reads of secret values are fail-closed): the write is isolated in a
// savepoint, so the enqueue transaction still commits its task.
func TestIssueEnqueueSurvivesAgentInvokedFailure(t *testing.T) {
	pool := newResolveOriginatorPool(t)
	ctx := context.Background()
	q := db.New(pool)
	workspaceID, ownerID, agentID, issueID := seedAttributionFixture(t, pool)

	suffix := time.Now().UnixNano()
	fn := fmt.Sprintf("audit_fail_fn_%d", suffix)
	trig := fmt.Sprintf("audit_fail_trg_%d", suffix)
	if _, err := pool.Exec(ctx, fmt.Sprintf(`
		CREATE FUNCTION %s() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			RAISE EXCEPTION 'injected audit failure';
		END;
		$$;`, quoteIdent(fn))); err != nil {
		t.Fatalf("create failing trigger function: %v", err)
	}
	t.Cleanup(func() { pool.Exec(context.Background(), fmt.Sprintf("DROP FUNCTION IF EXISTS %s()", quoteIdent(fn))) })
	if err := testutil.ExecDDL(ctx, pool, fmt.Sprintf(`
		CREATE TRIGGER %s BEFORE INSERT ON security_audit_event
		FOR EACH ROW WHEN (NEW.action = 'agent.invoked' AND NEW.target_id = %s)
		EXECUTE FUNCTION %s();`, quoteIdent(trig), quoteLiteral(agentID), quoteIdent(fn))); err != nil {
		t.Fatalf("create failing trigger: %v", err)
	}
	t.Cleanup(func() {
		if err := testutil.ExecDDL(context.Background(), pool, fmt.Sprintf("DROP TRIGGER IF EXISTS %s ON security_audit_event", quoteIdent(trig))); err != nil {
			t.Errorf("drop failing trigger: %v", err)
		}
	})

	svc := &TaskService{Queries: q, TxStarter: pool, Bus: events.New()}
	if _, err := svc.EnqueueTaskForIssueByActor(ctx, issueForEnqueue(workspaceID, ownerID, agentID, issueID), util.MustParseUUID(ownerID)); err != nil {
		t.Fatalf("enqueue failed because the audit write failed: %v", err)
	}
	var tasks, rows int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE agent_id = $1`, agentID).Scan(&tasks); err != nil {
		t.Fatalf("count tasks: %v", err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM security_audit_event WHERE action = 'agent.invoked' AND target_id = $1`, agentID).Scan(&rows); err != nil {
		t.Fatalf("count audit rows: %v", err)
	}
	if tasks != 1 || rows != 0 {
		t.Fatalf("tasks = %d, audit rows = %d; want the task without its (failed) audit row", tasks, rows)
	}
}

func TestChatEnqueueRecordsAgentInvoked(t *testing.T) {
	pool := newResolveOriginatorPool(t)
	ctx := context.Background()
	q := db.New(pool)

	t.Run("direct chat send", func(t *testing.T) {
		workspaceID, userID, agentID, _ := seedAttributionFixture(t, pool)
		var sessionID string
		if err := pool.QueryRow(ctx, `
			INSERT INTO chat_session (workspace_id, agent_id, creator_id)
			VALUES ($1, $2, $3) RETURNING id`, workspaceID, agentID, userID).Scan(&sessionID); err != nil {
			t.Fatalf("seed chat session: %v", err)
		}
		t.Cleanup(func() { pool.Exec(context.Background(), `DELETE FROM chat_session WHERE id = $1`, sessionID) })
		session, err := q.GetChatSession(ctx, util.MustParseUUID(sessionID))
		if err != nil {
			t.Fatalf("load chat session: %v", err)
		}
		agent, err := q.GetAgent(ctx, util.MustParseUUID(agentID))
		if err != nil {
			t.Fatalf("load agent: %v", err)
		}
		svc := &TaskService{Queries: q, TxStarter: pool, Bus: events.New()}
		user := util.MustParseUUID(userID)
		res, err := svc.SendDirectChatMessage(ctx, session, agent, user, "hello", nil, "member", user)
		if err != nil {
			t.Fatalf("SendDirectChatMessage: %v", err)
		}
		assertOneAgentInvoked(t, pool, agentID, res.Task, userID, auditOriginChat, true)
	})

	t.Run("channel chat enqueue", func(t *testing.T) {
		workspaceID, userID, agentID, _ := seedAttributionFixture(t, pool)
		sessionID := seedChannelChatSession(t, ctx, pool, workspaceID, agentID, userID)
		svc := &TaskService{Queries: q, TxStarter: pool, Bus: events.New()}
		task, err := svc.EnqueueChatTask(ctx, db.ChatSession{
			ID:      util.MustParseUUID(sessionID),
			AgentID: util.MustParseUUID(agentID),
		}, util.MustParseUUID(userID), false)
		if err != nil {
			t.Fatalf("EnqueueChatTask: %v", err)
		}
		assertOneAgentInvoked(t, pool, agentID, task, userID, auditOriginChat, true)
	})
}
