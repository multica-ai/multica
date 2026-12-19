package handler

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The relationships whose foreign keys migration 906 dropped. Deleting a trigger
// must leave none of these pointing at a deleted row, with no cascade to help.
var (
	runTriggerRef       = testutil.Reference{Table: "autopilot_run", Column: "trigger_id", Parent: "autopilot_trigger"}
	deliveryTriggerRef  = testutil.Reference{Table: "webhook_delivery", Column: "trigger_id", Parent: "autopilot_trigger"}
	deliveryReplayedRef = testutil.Reference{Table: "webhook_delivery", Column: "replayed_from_delivery_id", Parent: "webhook_delivery"}
)

func requireNoForeignKeys(t *testing.T, refs ...testutil.Reference) {
	t.Helper()
	for _, ref := range refs {
		if fk := dbfx.ForeignKey(t, ref); fk != "" {
			t.Fatalf("%s is still enforced by foreign key %s; this test must run without it, "+
				"or its cascade does the cleanup the test is meant to prove", ref, fk)
		}
	}
}

// createRunForTrigger and createDeliveryForTrigger write through the production
// queries, whose trigger lock is what keeps a write from outliving the trigger.
func createRunForTrigger(ctx context.Context, q *db.Queries, autopilotID, triggerID string) (db.AutopilotRun, error) {
	return q.CreateAutopilotRun(ctx, db.CreateAutopilotRunParams{
		AutopilotID: parseUUID(autopilotID),
		TriggerID:   parseUUID(triggerID),
		Source:      "webhook",
		Status:      "completed",
	})
}

// Deliveries are written as already dispatched so no concurrently running
// webhook worker claims them.
func createDeliveryForTrigger(ctx context.Context, q *db.Queries, autopilotID, triggerID string, replayOf pgtype.UUID) (db.WebhookDelivery, error) {
	return q.CreateWebhookDelivery(ctx, db.CreateWebhookDeliveryParams{
		WorkspaceID:            parseUUID(testWorkspaceID),
		AutopilotID:            parseUUID(autopilotID),
		TriggerID:              parseUUID(triggerID),
		Provider:               "generic",
		Event:                  "webhook.received",
		SignatureStatus:        sigStatusNotRequired,
		Status:                 deliveryStatusDispatched,
		SelectedHeaders:        []byte("{}"),
		ReplayedFromDeliveryID: replayOf,
	})
}

func deleteTriggerViaHandler(autopilotID, triggerID string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := newRequest("DELETE", "/api/autopilots/"+autopilotID+"/triggers/"+triggerID, nil)
	req = withURLParams(req, "id", autopilotID, "triggerId", triggerID)
	testHandler.DeleteAutopilotTrigger(w, req)
	return w
}

func TestDeleteAutopilotTrigger_CleansUpWithoutForeignKeys(t *testing.T) {
	requireNoForeignKeys(t, runTriggerRef, deliveryTriggerRef, deliveryReplayedRef)
	ctx := context.Background()
	q := testHandler.Queries
	agentID := createWebhookTestAgent(t, "TriggerDelete Agent")
	autopilotID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	otherAutopilotID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
	victim := createWebhookTriggerViaHandler(t, autopilotID).ID
	sibling := createWebhookTriggerViaHandler(t, autopilotID).ID
	other := createWebhookTriggerViaHandler(t, otherAutopilotID).ID

	mustRun := func(apID, triggerID string) string {
		t.Helper()
		run, err := createRunForTrigger(ctx, q, apID, triggerID)
		if err != nil {
			t.Fatalf("create run: %v", err)
		}
		return uuidToString(run.ID)
	}
	mustDelivery := func(apID, triggerID string, replayOf pgtype.UUID) db.WebhookDelivery {
		t.Helper()
		d, err := createDeliveryForTrigger(ctx, q, apID, triggerID, replayOf)
		if err != nil {
			t.Fatalf("create delivery: %v", err)
		}
		return d
	}
	victimRun := mustRun(autopilotID, victim)
	siblingRun := mustRun(autopilotID, sibling)
	otherRun := mustRun(otherAutopilotID, other)
	victimDelivery := mustDelivery(autopilotID, victim, pgtype.UUID{})
	victimReplay := mustDelivery(autopilotID, victim, victimDelivery.ID)
	siblingDelivery := mustDelivery(autopilotID, sibling, pgtype.UUID{})
	siblingReplay := mustDelivery(autopilotID, sibling, siblingDelivery.ID)
	otherDelivery := mustDelivery(otherAutopilotID, other, pgtype.UUID{})

	if w := deleteTriggerViaHandler(autopilotID, victim); w.Code != http.StatusNoContent {
		t.Fatalf("DeleteAutopilotTrigger: %d %s", w.Code, w.Body.String())
	}

	deletedDeliveries := []string{uuidToString(victimDelivery.ID), uuidToString(victimReplay.ID)}
	for ref, ids := range map[testutil.Reference][]string{
		runTriggerRef:       {victim},
		deliveryTriggerRef:  {victim},
		deliveryReplayedRef: deletedDeliveries,
	} {
		if n := dbfx.References(t, ref, ids...); n != 0 {
			t.Errorf("%d rows of %s still point at a deleted row", n, ref)
		}
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM autopilot_run WHERE id = $1 AND trigger_id IS NULL`, victimRun); n != 1 {
		t.Errorf("the deleted trigger's run should stay as history with no trigger, found %d such rows", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM webhook_delivery WHERE id = ANY($1::uuid[])`, deletedDeliveries); n != 0 {
		t.Errorf("%d of the deleted trigger's deliveries are left", n)
	}

	for runID, triggerID := range map[string]string{siblingRun: sibling, otherRun: other} {
		if n := dbfx.Count(t, `SELECT count(*) FROM autopilot_run WHERE id = $1 AND trigger_id = $2`, runID, triggerID); n != 1 {
			t.Errorf("run %s lost its trigger %s", runID, triggerID)
		}
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM webhook_delivery WHERE id = ANY($1::uuid[])`, []string{
		uuidToString(siblingDelivery.ID), uuidToString(otherDelivery.ID),
	}); n != 2 {
		t.Errorf("other triggers' deliveries: %d left, want 2", n)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM webhook_delivery WHERE id = $1 AND replayed_from_delivery_id = $2`,
		siblingReplay.ID, siblingDelivery.ID); n != 1 {
		t.Error("another trigger's replay lost its link to the original")
	}
}

// triggerChildWriters are the two writes that used to rely on a foreign key to
// the trigger.
var triggerChildWriters = []struct {
	name  string
	ref   testutil.Reference
	write func(ctx context.Context, q *db.Queries, autopilotID, triggerID string) error
}{
	{"run", runTriggerRef, func(ctx context.Context, q *db.Queries, autopilotID, triggerID string) error {
		_, err := createRunForTrigger(ctx, q, autopilotID, triggerID)
		return err
	}},
	{"delivery", deliveryTriggerRef, func(ctx context.Context, q *db.Queries, autopilotID, triggerID string) error {
		_, err := createDeliveryForTrigger(ctx, q, autopilotID, triggerID, pgtype.UUID{})
		return err
	}},
}

// A write that arrives while a trigger delete is in flight waits for it, then
// writes nothing, instead of leaving a row that names the deleted trigger.
func TestAutopilotTriggerWrite_WaitsForTriggerDeleteAndWritesNothing(t *testing.T) {
	requireNoForeignKeys(t, runTriggerRef, deliveryTriggerRef)
	for _, writer := range triggerChildWriters {
		t.Run(writer.name, func(t *testing.T) {
			ctx := context.Background()
			agentID := createWebhookTestAgent(t, "TriggerDeleteRace Agent")
			autopilotID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
			triggerID := createWebhookTriggerViaHandler(t, autopilotID).ID

			// The handler's delete transaction, in the handler's order.
			tx, err := testPool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			qtx := testHandler.Queries.WithTx(tx)
			if err := qtx.DeleteAutopilotTrigger(ctx, parseUUID(triggerID)); err != nil {
				t.Fatal(err)
			}

			var wg sync.WaitGroup
			var writeErr error
			writerPID := make(chan int32, 1)
			wg.Add(1)
			go func() {
				defer wg.Done()
				conn, err := testPool.Acquire(ctx)
				if err != nil {
					writeErr = err
					close(writerPID)
					return
				}
				defer conn.Release()
				var pid int32
				if err := conn.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
					writeErr = err
					close(writerPID)
					return
				}
				writerPID <- pid
				writeErr = writer.write(ctx, db.New(conn), autopilotID, triggerID)
			}()
			pid, ok := <-writerPID
			if !ok {
				wg.Wait()
				t.Fatalf("writer could not start: %v", writeErr)
			}
			waitForBlockedWriter(t, ctx, pid)

			params := db.DetachAutopilotRunsFromTriggerParams{AutopilotID: parseUUID(autopilotID), TriggerID: parseUUID(triggerID)}
			if err := qtx.DetachAutopilotRunsFromTrigger(ctx, params); err != nil {
				t.Fatal(err)
			}
			if err := qtx.DeleteWebhookDeliveriesForTrigger(ctx, db.DeleteWebhookDeliveriesForTriggerParams(params)); err != nil {
				t.Fatal(err)
			}
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			wg.Wait()

			if !errors.Is(writeErr, pgx.ErrNoRows) {
				var pgErr *pgconn.PgError
				if errors.As(writeErr, &pgErr) && pgErr.Code == "23503" {
					t.Fatalf("a foreign key refused the write (%v); the trigger lock must hold on its own", writeErr)
				}
				t.Fatalf("write after the trigger was deleted: err = %v, want pgx.ErrNoRows", writeErr)
			}
			if n := dbfx.References(t, writer.ref, triggerID); n != 0 {
				t.Errorf("%d rows of %s name the deleted trigger", n, writer.ref)
			}
		})
	}
}

// A write that locked the trigger first holds the delete until it commits; the
// delete's cleanup then sees and handles the new row.
func TestDeleteAutopilotTrigger_WaitsForWriteAndCleansItUp(t *testing.T) {
	requireNoForeignKeys(t, runTriggerRef, deliveryTriggerRef)
	for _, writer := range triggerChildWriters {
		t.Run(writer.name, func(t *testing.T) {
			ctx := context.Background()
			agentID := createWebhookTestAgent(t, "TriggerWriteRace Agent")
			autopilotID := createWebhookTestAutopilot(t, agentID, "active", "run_only")
			triggerID := createWebhookTriggerViaHandler(t, autopilotID).ID

			tx, err := testPool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback(ctx)
			var writerPID int32
			if err := tx.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&writerPID); err != nil {
				t.Fatal(err)
			}
			if err := writer.write(ctx, testHandler.Queries.WithTx(tx), autopilotID, triggerID); err != nil {
				t.Fatalf("write: %v", err)
			}

			var wg sync.WaitGroup
			var w *httptest.ResponseRecorder
			wg.Add(1)
			go func() {
				defer wg.Done()
				w = deleteTriggerViaHandler(autopilotID, triggerID)
			}()
			waitForBackendBlockedBy(t, ctx, writerPID)
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			wg.Wait()

			if w.Code != http.StatusNoContent {
				t.Fatalf("DeleteAutopilotTrigger: %d %s", w.Code, w.Body.String())
			}
			if n := dbfx.References(t, writer.ref, triggerID); n != 0 {
				t.Errorf("%d rows of %s name the deleted trigger", n, writer.ref)
			}
		})
	}
}

// waitForBackendBlockedBy waits until some backend is waiting on a lock that
// blocker holds. Unlike waitForBlockedWriter it does not need the waiter's pid,
// so the waiter can be a handler running on the shared pool.
func waitForBackendBlockedBy(t *testing.T, ctx context.Context, blocker int32) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var blocked bool
		if err := testPool.QueryRow(ctx, `
SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE $1::int = ANY (pg_blocking_pids(pid)))
`, blocker).Scan(&blocked); err != nil {
			t.Fatalf("poll pg_blocking_pids: %v", err)
		}
		if blocked {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("nothing ever waited on backend %d; the race was not set up", blocker)
}

// CreateWebhookDelivery takes two locks in one statement: the workspace fence
// and the trigger lock. Teardown holds the workspace and then deletes the
// workspace's triggers, so a delivery that locked the trigger first and then
// queued on the workspace would deadlock with it. The fence has to come first:
// the delivery then waits holding nothing, and writes nothing once teardown
// commits.
func TestCreateWebhookDelivery_TakesWorkspaceFenceBeforeTriggerLock(t *testing.T) {
	requireNoForeignKeys(t, deliveryTriggerRef)
	ctx := context.Background()
	ws, _ := newFencedWorkspace(t, "trigger-fence-order")
	agentID := createWebhookTestAgent(t, "TriggerFenceOrder Agent")
	autopilotID := dbfx.Insert(t, "autopilot", testutil.Cols{
		"workspace_id": uuidToString(ws), "title": "fence order", "assignee_id": agentID,
		"execution_mode": "run_only", "created_by_type": "member", "created_by_id": testUserID,
	})
	triggerID := dbfx.Insert(t, "autopilot_trigger", testutil.Cols{"autopilot_id": autopilotID, "kind": "api"})

	teardown, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer teardown.Rollback(ctx)
	qtx := db.New(teardown)
	if _, err := qtx.LockWorkspaceForDelete(ctx, ws); err != nil {
		t.Fatalf("lock workspace: %v", err)
	}

	conn, err := testPool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	var pid int32
	if err := conn.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	result := make(chan error, 1)
	go func() {
		_, err := db.New(conn).CreateWebhookDelivery(ctx, db.CreateWebhookDeliveryParams{
			WorkspaceID:     ws,
			AutopilotID:     parseUUID(autopilotID),
			TriggerID:       parseUUID(triggerID),
			Provider:        "generic",
			Event:           "webhook.received",
			SignatureStatus: sigStatusNotRequired,
			Status:          deliveryStatusDispatched,
			SelectedHeaders: []byte("{}"),
		})
		result <- err
	}()
	waitForBlockedWriter(t, ctx, pid)

	// Teardown's own statement, not a cascade, so this still holds once the
	// workspace foreign keys are gone.
	if err := qtx.DeleteWorkspaceAutopilotChildren(ctx, ws); err != nil {
		t.Fatalf("teardown deleting the triggers while a delivery waits: %v", err)
	}
	if _, err := teardown.Exec(ctx, `DELETE FROM workspace WHERE id = $1`, ws); err != nil {
		t.Fatalf("delete workspace: %v", err)
	}
	if err := teardown.Commit(ctx); err != nil {
		t.Fatalf("commit teardown: %v", err)
	}
	select {
	case err := <-result:
		if !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("delivery queued behind teardown: err = %v, want pgx.ErrNoRows", err)
		}
	case <-time.After(time.Minute):
		t.Fatal("the delivery never returned after the teardown committed")
	}
}
