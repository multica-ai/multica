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

	"github.com/gorilla/websocket"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/multica-ai/multica/server/internal/daemonws"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Expire the request only after the service has committed the claim. The next
// request uses the same live WebSocket and database, without the injected stall.
type expireClaimBuildDB struct {
	db.DBTX
	expired bool
}

func (d *expireClaimBuildDB) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	if !d.expired && strings.Contains(query, "-- name: GetWorkspace :one") {
		d.expired = true
		<-ctx.Done()
		return errRow{err: ctx.Err()}
	}
	return d.DBTX.QueryRow(ctx, query, args...)
}

// instantRecoveryDB is a database that answers claim recovery at once.
// Recovery after an expired build runs in a window of at most a second
// (batchClaimRecoveryTimeout), and real queries on a loaded shared Postgres
// can outlast it. Once a requeue starts with a live context, it and every
// later query on that same context (the queued event's scope lookup, the
// agent status refresh) are detached from the window, so a test asserts that
// recovery starts inside its budget, not how busy the database is. A recovery
// that starts outside the budget still passes its expired context through and
// fails.
type instantRecoveryDB struct {
	db.DBTX
	mu       sync.Mutex
	recovery map[context.Context]bool
}

func (d *instantRecoveryDB) detach(ctx context.Context, query string) context.Context {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.recovery[ctx] {
		if ctx.Err() != nil || !strings.Contains(query, "-- name: RequeueAgentTaskAfterClaimFailure :one") {
			return ctx
		}
		if d.recovery == nil {
			d.recovery = map[context.Context]bool{}
		}
		d.recovery[ctx] = true
	}
	return context.WithoutCancel(ctx)
}

func (d *instantRecoveryDB) Exec(ctx context.Context, query string, args ...any) (pgconn.CommandTag, error) {
	return d.DBTX.Exec(d.detach(ctx, query), query, args...)
}

func (d *instantRecoveryDB) Query(ctx context.Context, query string, args ...any) (pgx.Rows, error) {
	return d.DBTX.Query(d.detach(ctx, query), query, args...)
}

func (d *instantRecoveryDB) QueryRow(ctx context.Context, query string, args ...any) pgx.Row {
	return d.DBTX.QueryRow(d.detach(ctx, query), query, args...)
}

func TestClaimTasksByRuntime_DeadlineRecoveryOverWebSocket(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := context.Background()
	runtimeID := createClaimReclaimRuntime(t, ctx, "Claim deadline runtime")
	agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "Claim deadline agent")
	taskID := seedQueuedIssueTask(t, ctx, agentID, runtimeID, issueID)

	h := *testHandler
	h.Queries = db.New(&expireClaimBuildDB{DBTX: testPool})
	hub := daemonws.NewHub()
	h.TaskService = service.NewTaskService(db.New(&instantRecoveryDB{DBTX: testPool}), testPool, testHandler.TaskService.Hub, testHandler.TaskService.Bus, hub)
	completed := make(chan struct{}, 1)
	hub.SetRPCHandler(func(ctx context.Context, identity daemonws.ClientIdentity, method string, body json.RawMessage) (int, json.RawMessage, error) {
		status, response, err := h.DaemonRPCHandler(ctx, identity, method, body)
		// Registered after the claim's own cleanup, so it runs once recovery
		// has finished.
		daemonws.AfterRPCResponse(ctx, func() {
			select {
			case completed <- struct{}{}:
			default:
			}
		})
		return status, response, err
	})
	identity := daemonws.ClientIdentity{
		UserID:      testUserID, // user-credential connection: no daemon id
		WorkspaceID: testWorkspaceID, WorkspaceIDs: []string{testWorkspaceID},
		RuntimeIDs: []string{runtimeID}, Capabilities: protocol.DaemonCapabilityClaimPollHintsV1,
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hub.HandleWebSocket(w, r, identity)
	}))
	defer server.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	woke := false
	claim := func(requestID string, timeout time.Duration) batchClaimResponse {
		t.Helper()
		body, err := json.Marshal(map[string]any{
			"daemon_id": batchClaimTestDaemonID, "runtime_ids": []string{runtimeID}, "max_tasks": 2,
		})
		if err != nil {
			t.Fatal(err)
		}
		payload, err := json.Marshal(protocol.RPCRequestPayload{
			RequestID: requestID, Method: "tasks.claim", TimeoutMs: timeout.Milliseconds(), Body: body,
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := conn.WriteJSON(protocol.Message{Type: protocol.EventDaemonRPCRequest, Payload: payload}); err != nil {
			t.Fatal(err)
		}
		// Match the installed daemon's budget plus two-second grace.
		if err := conn.SetReadDeadline(time.Now().Add(timeout + 2*time.Second)); err != nil {
			t.Fatal(err)
		}
		for {
			var msg protocol.Message
			if err := conn.ReadJSON(&msg); err != nil {
				t.Fatal(err)
			}
			if msg.Type == protocol.EventDaemonTaskAvailable {
				woke = true
				continue
			}
			if msg.Type != protocol.EventDaemonRPCResponse {
				continue
			}
			var rpc protocol.RPCResponsePayload
			if err := json.Unmarshal(msg.Payload, &rpc); err != nil {
				t.Fatal(err)
			}
			if rpc.RequestID != requestID || rpc.Status != http.StatusOK {
				t.Fatalf("unexpected RPC response: %+v", rpc)
			}
			var response batchClaimResponse
			if err := json.Unmarshal(rpc.Body, &response); err != nil {
				t.Fatal(err)
			}
			return response
		}
	}

	// The expiring claim sends a shorter budget, which the server honors as a
	// shorter caller deadline, so its build deadline passes sooner.
	failed := claim("expired-build", batchClaimTestTimeout)
	if len(failed.Tasks) != 0 || failed.ClaimPollHintSupported {
		t.Fatalf("failed build returned tasks or enabled the long poll: %+v", failed)
	}
	// Cleanup finishes after the response. Wait for it instead of racing its
	// database write against the read deadline; go test -timeout bounds a hang.
	<-completed
	task, err := h.Queries.GetAgentTask(ctx, parseUUID(taskID))
	if err != nil || task.Status != "queued" || task.DispatchedAt.Valid {
		t.Fatalf("undelivered claim was not released: task=%+v err=%v", task, err)
	}
	// Its wakeup still has to arrive on this same healthy connection before
	// another claim is needed.
	if err := conn.SetReadDeadline(time.Now().Add(protocol.DaemonBatchClaimRequestTimeout + 2*time.Second)); err != nil {
		t.Fatal(err)
	}
	for !woke {
		var msg protocol.Message
		if err := conn.ReadJSON(&msg); err != nil {
			t.Fatal(err)
		}
		woke = msg.Type == protocol.EventDaemonTaskAvailable
	}
	retried := claim("retry", protocol.DaemonBatchClaimRequestTimeout)
	if len(retried.Tasks) != 1 || retried.Tasks[0].ID != taskID || retried.Tasks[0].AuthToken == "" {
		t.Fatalf("immediate retry did not deliver the task: %+v", retried)
	}
	if duplicate := claim("no-duplicate", protocol.DaemonBatchClaimRequestTimeout); len(duplicate.Tasks) != 0 {
		t.Fatalf("successful delivery was requeued: %+v", duplicate)
	}
}

func TestRequeueUndeliveredBatchClaims_PreservesOtherGenerationsAndStates(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	for _, state := range []string{"undelivered", "delivered", "started", "cancelled", "newer claim"} {
		t.Run(state, func(t *testing.T) {
			ctx := context.Background()
			runtimeID := createClaimReclaimRuntime(t, ctx, "Recovery fence runtime")
			agentID, issueID := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "Recovery fence agent")
			taskID := dbfx.Task(t, agentID, testutil.Cols{
				"runtime_id": runtimeID, "issue_id": issueID,
				"status": "dispatched", "dispatched_at": testutil.Raw("now()"),
			})
			task, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(taskID))
			if err != nil {
				t.Fatal(err)
			}
			var delivered []AgentTaskResponse
			want := "dispatched"
			switch state {
			case "undelivered":
				want = "queued"
			case "delivered":
				delivered = []AgentTaskResponse{{ID: taskID}}
			case "started":
				_, err = testPool.Exec(ctx, `UPDATE agent_task_queue SET started_at = now() WHERE id = $1`, taskID)
			case "cancelled":
				want = "cancelled"
				_, err = testPool.Exec(ctx, `UPDATE agent_task_queue SET status = 'cancelled' WHERE id = $1`, taskID)
			case "newer claim":
				_, err = testPool.Exec(ctx, `UPDATE agent_task_queue SET dispatched_at = dispatched_at + interval '1 second' WHERE id = $1`, taskID)
			}
			if err != nil {
				t.Fatal(err)
			}
			expired, cancel := context.WithDeadline(ctx, time.Now().Add(-time.Second))
			defer cancel()
			claimed := []db.AgentTaskQueue{task}
			if state == "delivered" {
				// Exercise a partial batch, so the delivered task must be
				// excluded even while another task is recovered.
				otherAgent, otherIssue := createClaimReclaimAgentAndIssue(t, ctx, runtimeID, "Omitted batch agent")
				otherID := dbfx.Task(t, otherAgent, testutil.Cols{
					"runtime_id": runtimeID, "issue_id": otherIssue,
					"status": "dispatched", "dispatched_at": testutil.Raw("now()"),
				})
				other, err := testHandler.Queries.GetAgentTask(ctx, parseUUID(otherID))
				if err != nil {
					t.Fatal(err)
				}
				claimed = append(claimed, other)
			}
			testHandler.requeueUndeliveredBatchClaims(expired, claimed, delivered, time.Now().Add(batchClaimRecoveryTimeout))
			got, err := testHandler.Queries.GetAgentTask(ctx, task.ID)
			if err != nil || got.Status != want {
				t.Fatalf("recovery status=%s err=%v, want %s", got.Status, err, want)
			}
		})
	}
}
