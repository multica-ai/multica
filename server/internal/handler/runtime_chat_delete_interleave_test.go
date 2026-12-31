package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// A user chat can retain a runtime reference independently of its agent.
// Runtime deletion must lock that session before the agent, since deleting
// the chat takes the session lock first and then locks its agent.
func TestRuntimeTeardownDoesNotDeadlockDeletingRuntimeBoundUserChat(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	// Fixture cleanup runs after ctx is cancelled, so it must not inherit it.
	agentID, sessionID, runtimeID, _ := setupDirectChatSession(t, context.Background(), "runtime-bound user chat")
	dbfx.Exec(t, `UPDATE chat_session SET runtime_id = $1 WHERE id = $2`, runtimeID, sessionID)

	sessionLocked := make(chan struct{})
	agentsLocked := make(chan struct{})
	resume := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(resume) }) }
	writerPID := make(chan uint32, 1)
	deletePID := make(chan uint32, 1)
	sqlErrors := make(chan error, 4)
	writerDone := make(chan *httptest.ResponseRecorder, 1)
	deleteDone := make(chan *httptest.ResponseRecorder, 1)
	writerFinished := make(chan struct{})
	deleteFinished := make(chan struct{})
	deleteStarted := false
	defer func() {
		cancel()
		release()
		<-writerFinished
		if deleteStarted {
			<-deleteFinished
		}
	}()

	chatHandler := *testHandler
	chatHandler.TxStarter = runtimeChatDeleteStarter{
		txStarter: testHandler.TxStarter, pid: writerPID,
		sessionLocked: sessionLocked, resume: resume, sqlErrors: sqlErrors,
	}
	chatRequest := withURLParam(withChatTestWorkspaceCtx(t, newRequest("DELETE", "/", nil).WithContext(ctx)), "sessionId", sessionID)
	go func() {
		defer close(writerFinished)
		w := httptest.NewRecorder()
		chatHandler.DeleteChatSession(w, chatRequest)
		writerDone <- w
	}()
	select {
	case <-sessionLocked:
	case w := <-writerDone:
		t.Fatalf("chat delete returned before locking its session: %d %s", w.Code, w.Body.String())
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	holderPID := <-writerPID

	runtimeHandler := *testHandler
	runtimeHandler.TxStarter = runtimeChatDeleteStarter{
		txStarter: testHandler.TxStarter, pid: deletePID, agentsLocked: agentsLocked, sqlErrors: sqlErrors,
	}
	runtimeRequest := newRequest("POST", "/", map[string]any{"expected_active_agent_ids": []string{agentID}})
	runtimeRequest = withURLParam(runtimeRequest.WithContext(ctx), "runtimeId", runtimeID)
	deleteStarted = true
	go func() {
		defer close(deleteFinished)
		w := httptest.NewRecorder()
		runtimeHandler.UnbindAgentsAndDeleteRuntime(w, runtimeRequest)
		deleteDone <- w
	}()
	var teardownPID uint32
	select {
	case teardownPID = <-deletePID:
	case w := <-deleteDone:
		t.Fatalf("runtime delete returned before beginning: %d %s", w.Code, w.Body.String())
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	// On the correct path teardown waits for this session before it can lock
	// the agent. The other path already locked the agent and can form a cycle.
	// Observe the actual blocker instead of assuming a runner's speed.
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
waitForInterleaving:
	for {
		select {
		case <-agentsLocked:
			break waitForInterleaving
		case w := <-deleteDone:
			t.Fatalf("runtime delete returned before the interleaving: %d %s", w.Code, w.Body.String())
		default:
		}
		var blocked bool
		if err := testPool.QueryRow(ctx, `SELECT $1::int = ANY(pg_blocking_pids($2::int))`, holderPID, teardownPID).Scan(&blocked); err != nil {
			t.Fatal(err)
		}
		if blocked {
			break
		}
		select {
		case <-tick.C:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	release()
	chatResponse, runtimeResponse := <-writerDone, <-deleteDone
	if chatResponse.Code != http.StatusNoContent || runtimeResponse.Code != http.StatusOK {
		var databaseErrors []string
		for len(sqlErrors) > 0 {
			databaseErrors = append(databaseErrors, (<-sqlErrors).Error())
		}
		t.Fatalf("chat delete=%d %s; runtime delete=%d %s; database errors=%v", chatResponse.Code, chatResponse.Body.String(), runtimeResponse.Code, runtimeResponse.Body.String(), databaseErrors)
	}
	if _, err := testHandler.Queries.GetAgentRuntime(ctx, parseUUID(runtimeID)); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("runtime remains after deletion: %v", err)
	}
	if _, err := testHandler.Queries.GetChatSession(ctx, parseUUID(sessionID)); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("chat remains after deletion: %v", err)
	}
	agent, err := testHandler.Queries.GetAgent(ctx, parseUUID(agentID))
	if err != nil || agent.RuntimeID.Valid {
		t.Fatalf("agent was not preserved unbound: runtime=%v error=%v", agent.RuntimeID, err)
	}
}

type runtimeChatDeleteStarter struct {
	txStarter
	pid           chan<- uint32
	sessionLocked chan struct{}
	resume        <-chan struct{}
	agentsLocked  chan struct{}
	sqlErrors     chan<- error
}

func (s runtimeChatDeleteStarter) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := s.txStarter.Begin(ctx)
	if err != nil {
		return nil, err
	}
	s.pid <- tx.Conn().PgConn().PID()
	return runtimeChatDeleteTx{Tx: tx, controls: s}, nil
}

type runtimeChatDeleteTx struct {
	pgx.Tx
	controls runtimeChatDeleteStarter
}

func (tx runtimeChatDeleteTx) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	tag, err := tx.Tx.Exec(ctx, sql, args...)
	if isDeadlock(err) {
		tx.controls.sqlErrors <- err
	}
	if err == nil && tx.controls.agentsLocked != nil && strings.HasPrefix(sql, "-- name: LockRuntimeTeardownAgents :exec\n") {
		close(tx.controls.agentsLocked)
	}
	return tag, err
}

func (tx runtimeChatDeleteTx) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	row := tx.Tx.QueryRow(ctx, sql, args...)
	wrapped := runtimeChatDeleteRow{Row: row, ctx: ctx, sqlErrors: tx.controls.sqlErrors}
	if tx.controls.sessionLocked != nil && strings.HasPrefix(sql, "-- name: LockChatSessionForDelete :one\n") {
		wrapped.locked, wrapped.resume = tx.controls.sessionLocked, tx.controls.resume
	}
	return wrapped
}

type runtimeChatDeleteRow struct {
	pgx.Row
	ctx       context.Context
	locked    chan struct{}
	resume    <-chan struct{}
	sqlErrors chan<- error
}

func (row runtimeChatDeleteRow) Scan(dest ...any) error {
	if err := row.Row.Scan(dest...); err != nil {
		if isDeadlock(err) {
			row.sqlErrors <- err
		}
		return err
	}
	if row.locked == nil {
		return nil
	}
	close(row.locked)
	select {
	case <-row.resume:
		return nil
	case <-row.ctx.Done():
		return row.ctx.Err()
	}
}
