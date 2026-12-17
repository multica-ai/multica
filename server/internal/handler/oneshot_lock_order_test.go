package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/service"
)

type oneShotCarrierGate struct {
	pool     *pgxpool.Pool
	acquired chan int
	release  <-chan struct{}
}

func (g oneShotCarrierGate) Begin(ctx context.Context) (pgx.Tx, error) {
	tx, err := g.pool.Begin(ctx)
	if err != nil {
		return nil, err
	}
	var pid int
	if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		_ = tx.Rollback(ctx)
		return nil, err
	}
	return &oneShotCarrierGateTx{Tx: tx, gate: g, pid: pid}, nil
}

type oneShotCarrierGateTx struct {
	pgx.Tx
	gate oneShotCarrierGate
	pid  int
}

func (tx *oneShotCarrierGateTx) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	if strings.HasPrefix(query, "-- name: CreateOneShotAgent ") {
		// The handler has acquired its runtime lock, but has not created the
		// carrier yet. Keep the real transaction open at this boundary.
		tx.gate.acquired <- tx.pid
		select {
		case <-tx.gate.release:
		case <-ctx.Done():
		}
	}
	return tx.Tx.QueryRow(ctx, query, args...)
}

// A submission locks the runtime before its new carrier. An existing task
// writer locks its agent first and then the same runtime FOR KEY SHARE.
// The submission must let that owner fence proceed while its own lock is held.
func TestOneShotSubmissionAllowsAgentFirstRuntimeFence(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Fatal("database required")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	runtimeID := oneShotRuntime(t)
	agentID := dbfx.Agent(t, "One-shot owner fence", runtimeID)
	release := make(chan struct{})
	var releaseOnce sync.Once
	gate := oneShotCarrierGate{testPool, make(chan int, 1), release}
	h := *testHandler
	h.TxStarter = gate
	request := newRequest(http.MethodPost, "/api/tasks/oneshot", service.OneShotRunInput{RuntimeID: runtimeID, UserPrompt: "Review the patch."}).WithContext(ctx)
	submitted := make(chan *httptest.ResponseRecorder, 1)
	submitChannel := submitted
	var ownerDone chan error
	var ownerTx pgx.Tx
	defer func() {
		releaseOnce.Do(func() { close(release) })
		cancel()
		if submitted != nil {
			<-submitted
		}
		if ownerDone != nil {
			<-ownerDone
		}
		if ownerTx != nil {
			_ = ownerTx.Rollback(context.Background())
		}
	}()
	go func() {
		response := httptest.NewRecorder()
		h.CreateOneShotTask(response, request)
		submitChannel <- response
	}()
	var submitPID int
	select {
	case submitPID = <-gate.acquired:
	case response := <-submitted:
		submitted = nil
		t.Fatalf("submission finished before carrier gate: %d %s", response.Code, response.Body.String())
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var err error
	ownerTx, err = testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ownerPID int
	if err := ownerTx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&ownerPID); err != nil {
		t.Fatal(err)
	}
	if _, err := ownerTx.Exec(ctx, `SELECT id FROM agent WHERE id=$1 FOR UPDATE`, agentID); err != nil {
		t.Fatal(err)
	}
	ownerDone = make(chan error, 1)
	ownerChannel := ownerDone
	go func() {
		_, err := ownerTx.Exec(ctx, `SELECT id FROM agent_runtime WHERE id=$1 FOR KEY SHARE`, runtimeID)
		ownerChannel <- err
	}()
	blocked := false
	finished := false
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for !finished {
		select {
		case err := <-ownerDone:
			ownerDone = nil
			if err != nil {
				t.Fatal(err)
			}
			finished = true
		case <-ticker.C:
			if err := testPool.QueryRow(ctx, `SELECT $1::int=ANY(pg_blocking_pids($2::int))`, submitPID, ownerPID).Scan(&blocked); err != nil {
				t.Fatal(err)
			}
			finished = blocked
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	// On a regressed lock mode, release the blocker before checking the
	// result, so both workers finish before fixture cleanup on failure.
	releaseOnce.Do(func() { close(release) })
	if ownerDone != nil {
		ownerErr := <-ownerDone
		ownerDone = nil
		if ownerErr != nil {
			t.Fatal(ownerErr)
		}
	}
	if err := ownerTx.Rollback(ctx); err != nil {
		t.Fatal(err)
	}
	ownerTx = nil
	response := <-submitted
	submitted = nil
	var accepted struct {
		TaskID string `json:"task_id"`
	}
	if response.Code == http.StatusAccepted {
		if err := json.Unmarshal(response.Body.Bytes(), &accepted); err != nil {
			t.Fatal(err)
		}
		task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(accepted.TaskID))
		if err != nil {
			t.Fatal(err)
		}
		dbfx.Cleanup(t, `DELETE FROM agent WHERE id=$1`, task.AgentID)
		dbfx.Cleanup(t, `DELETE FROM agent_task_queue WHERE id=$1`, task.ID)
	}
	if blocked {
		t.Error("one-shot runtime lock blocked the agent-first runtime owner fence")
	}
	if response.Code != http.StatusAccepted {
		t.Fatalf("submission=%d %s", response.Code, response.Body.String())
	}
}
