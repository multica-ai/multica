package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// awaitBackendBlockedByUs waits until some backend is waiting on a lock this
// test's open transaction holds, so the interleaving under test has actually
// happened before the fixture commits. A fixed sleep can let both requests
// serialize by chance and prove nothing about the lock. The check runs on its
// OWN pool connection: the locking transaction's connection is mid-transaction
// and must not serve side queries while the handler under test waits on it.
// Giving up rolls the transaction back first, so the fixture cleanup that
// follows a t.Fatal cannot queue forever behind the abandoned lock.
func awaitBackendBlockedByUs(t *testing.T, tx pgx.Tx) {
	t.Helper()
	// The deadline rides the test's own context: a failing test tree gets
	// its cleanup back promptly instead of after a fixed wall-clock wait.
	queryCtx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	for {
		var blocked int
		err := testPool.QueryRow(queryCtx,
			`SELECT count(*) FROM pg_stat_activity a
			 WHERE a.pid <> pg_backend_pid()
			   AND $1::int4 = ANY(pg_blocking_pids(a.pid))`, txConnPID(tx)).Scan(&blocked)
		if err != nil {
			// A failing probe must not read as "not blocked yet": roll the
			// fixture back and report the raw error.
			_ = tx.Rollback(context.Background())
			t.Fatalf("check for a backend blocked on the test transaction: %v", err)
		}
		if blocked > 0 {
			return
		}
		select {
		case <-queryCtx.Done():
			_ = tx.Rollback(context.Background())
			t.Fatal("no backend ever waited on the test transaction's lock")
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// txConnPID reads the backend pid of an open pgx transaction without issuing
// a query on it.
func txConnPID(tx pgx.Tx) int32 {
	type pider interface{ Conn() *pgx.Conn }
	if t, ok := tx.(pider); ok && t.Conn() != nil {
		return int32(t.Conn().PgConn().PID())
	}
	return 0
}

// TestSquadMemberEnv_ConcurrentRotationIsNotReverted pins the read-merge-write
// ordering of a masked update. A PUT that carries **** for a key must preserve
// the value stored when it takes the row lock, not the one stored when the
// request arrived: otherwise a rotation that lands in between is silently
// rolled back, and the audit still records the key as preserved.
func TestSquadMemberEnv_ConcurrentRotationIsNotReverted(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newSquadEnvFixture(t, "squad env rotation", testUserID, nil)
	dbfx.Exec(t, `UPDATE squad_member SET custom_env = '{"API_KEY":"old-value"}' WHERE id = $1`, fx.WorkerRowID)

	ctx := context.Background()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin rotation tx: %v", err)
	}
	// Hold the member row and rotate the value without committing, so the
	// request below has to wait for this lock before it may read the map.
	if _, err := tx.Exec(ctx, `SELECT id FROM squad_member WHERE id = $1 FOR UPDATE`, fx.WorkerRowID); err != nil {
		t.Fatalf("lock member row: %v", err)
	}
	if _, err := tx.Exec(ctx, `UPDATE squad_member SET custom_env = '{"API_KEY":"rotated-value"}' WHERE id = $1`, fx.WorkerRowID); err != nil {
		t.Fatalf("rotate value: %v", err)
	}

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		testHandler.UpdateSquadMemberEnv(w, squadEnvReq("", http.MethodPut, fx, fx.WorkerID, map[string]any{
			"custom_env": map[string]string{"API_KEY": "****", "OTHER": "x"},
		}))
		done <- w
	}()

	// The request must actually reach the row lock before the rotation lands.
	awaitBackendBlockedByUs(t, tx)
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit rotation: %v", err)
	}

	select {
	case w := <-done:
		if w.Code != http.StatusOK {
			t.Fatalf("UpdateSquadMemberEnv: expected 200, got %d: %s", w.Code, w.Body.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("UpdateSquadMemberEnv did not finish after the row lock was released")
	}

	if got := storedSquadMemberEnv(t, fx.WorkerRowID); got["API_KEY"] != "rotated-value" {
		t.Fatalf("stored API_KEY = %q, want the rotated value; a stale read restored the old one", got["API_KEY"])
	}
}

// A member-env save and a runtime switch onto Qoder both mutate the same
// agent's execution settings from different handlers. Whichever arrives
// first, the two incompatible states — member variables stored, agent bound
// to a runtime that refuses them — must never both commit. The save takes the
// agent row lock before it decides from the CURRENT runtime; the switch takes
// the same lock before it re-counts the member variables. Direction one: the
// switch wins, the save is refused.
func TestSquadMemberEnv_QoderSwitchRaceRefusesTheSave(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newSquadEnvFixture(t, "qoder race save", testUserID, nil)
	qoderRuntime := dbfx.Runtime(t, "qoder race save runtime", testutil.Cols{"provider": "qoder_cloud"})

	ctx := t.Context()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin switch tx: %v", err)
	}
	if _, err := tx.Exec(ctx, `SELECT id FROM agent WHERE id = $1 FOR UPDATE`, fx.WorkerID); err != nil {
		t.Fatalf("lock agent row: %v", err)
	}

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		testHandler.UpdateSquadMemberEnv(w, squadEnvReq("", http.MethodPut, fx, fx.WorkerID, map[string]any{
			"custom_env": map[string]string{"API_KEY": "secret-value"},
		}))
		done <- w
	}()
	awaitBackendBlockedByUs(t, tx)
	if _, err := tx.Exec(ctx, `UPDATE agent SET runtime_id = $1 WHERE id = $2`, qoderRuntime, fx.WorkerID); err != nil {
		t.Fatalf("switch runtime: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit switch: %v", err)
	}

	select {
	case w := <-done:
		if w.Code != http.StatusBadRequest {
			t.Fatalf("UpdateSquadMemberEnv: expected 400 under a Qoder runtime, got %d: %s", w.Code, w.Body.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("UpdateSquadMemberEnv did not finish after the row lock was released")
	}
	if got := storedSquadMemberEnv(t, fx.WorkerRowID); len(got) != 0 {
		t.Fatalf("member variables were stored on a Qoder-bound agent: %v", got)
	}
}

// Direction two: the save wins, the switch is refused.
func TestQoderSwitch_MemberEnvSaveRaceRefusesTheSwitch(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	fx := newSquadEnvFixture(t, "qoder race switch", testUserID, nil)
	localRuntime := handlerTestRuntimeID(t)
	qoderRuntime := dbfx.Runtime(t, "qoder race switch runtime", testutil.Cols{"provider": "qoder_cloud"})
	agentID := fx.WorkerID

	ctx := t.Context()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin save tx: %v", err)
	}
	if _, err := tx.Exec(ctx, `SELECT id FROM agent WHERE id = $1 FOR UPDATE`, agentID); err != nil {
		t.Fatalf("lock agent row: %v", err)
	}

	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		w := httptest.NewRecorder()
		testHandler.UpdateAgent(w, withURLParam(newRequest(http.MethodPut, "/api/agents/"+agentID, map[string]any{
			"runtime_id":     qoderRuntime,
			"runtime_config": map[string]any{"qoder_agent_id": "agent_1"},
		}), "id", agentID))
		done <- w
	}()
	awaitBackendBlockedByUs(t, tx)
	if _, err := tx.Exec(ctx, `UPDATE squad_member SET custom_env = '{"API_KEY":"stored"}'::jsonb WHERE id = $1`, fx.WorkerRowID); err != nil {
		t.Fatalf("store member env: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit save: %v", err)
	}

	select {
	case w := <-done:
		if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "squad member variables") {
			t.Fatalf("UpdateAgent: expected 400 naming the squad member variables, got %d: %s", w.Code, w.Body.String())
		}
	case <-time.After(15 * time.Second):
		t.Fatal("UpdateAgent did not finish after the row lock was released")
	}
	var runtimeID string
	dbfx.QueryRow(t, `SELECT runtime_id::text FROM agent WHERE id = $1`, agentID).Scan(&runtimeID)
	if runtimeID != localRuntime {
		t.Fatalf("agent runtime = %s, want the original %s: the switch committed beside stored member variables", runtimeID, localRuntime)
	}
}
