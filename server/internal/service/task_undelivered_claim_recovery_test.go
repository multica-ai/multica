package service

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// dispatchAllBatchFixtureTasks claims every queued fixture task so all three
// sit dispatched with a fresh dispatched_at and a live prepare lease, i.e.
// exactly what a lost claim response leaves behind.
func dispatchAllBatchFixtureTasks(t *testing.T, ctx context.Context, svc *TaskService, ids []pgtype.UUID) []db.AgentTaskQueue {
	t.Helper()
	var all []db.AgentTaskQueue
	for range 3 {
		got, _, err := svc.ClaimTasksForRuntimes(ctx, ids, 5)
		if err != nil {
			t.Fatalf("claim: %v", err)
		}
		all = append(all, got...)
	}
	if len(all) != 3 {
		t.Fatalf("dispatched %d fixture tasks, want 3", len(all))
	}
	for _, task := range all {
		if !task.FirstDispatchedAt.Valid {
			t.Fatalf("task %s dispatched without first_dispatched_at", util.UUIDToString(task.ID))
		}
	}
	return all
}

func taskIDStrings(tasks []db.AgentTaskQueue) []string {
	out := make([]string, 0, len(tasks))
	for _, task := range tasks {
		out = append(out, util.UUIDToString(task.ID))
	}
	slices.Sort(out)
	return out
}

// GH #12028: after a lost claim response the daemon reports what it holds, and
// every other dispatched task on its runtimes comes back on that same claim,
// without waiting out the 90s recovery window or the prepare lease.
func TestClaimTasksForRuntimesWithRecovery_RedeliversUnheldTasksImmediately(t *testing.T) {
	ctx := context.Background()
	pool := newTaskClaimRacePool(t)
	svc := NewTaskService(db.New(pool), pool, nil, events.New())

	rt1, rt2 := batchClaimFixture(t, ctx, pool)
	ids := []pgtype.UUID{util.MustParseUUID(rt1), util.MustParseUUID(rt2)}
	dispatched := dispatchAllBatchFixtureTasks(t, ctx, svc, ids)

	// Without the report the tasks are inside the recovery window: nothing.
	if got, _, err := svc.ClaimTasksForRuntimes(ctx, ids, 5); err != nil || len(got) != 0 {
		t.Fatalf("plain claim inside the recovery window = %d tasks, err %v; want 0", len(got), err)
	}

	held := dispatched[0]
	got, _, err := svc.ClaimTasksForRuntimesWithRecovery(ctx, ids, 5, TaskClaimCapabilities{}, &UndeliveredClaimRecovery{
		RuntimeIDs:  ids,
		HeldTaskIDs: []pgtype.UUID{held.ID},
	})
	if err != nil {
		t.Fatalf("recovery claim: %v", err)
	}
	if want := taskIDStrings(dispatched[1:]); !slices.Equal(taskIDStrings(got), want) {
		t.Fatalf("recovered %v, want the unheld tasks %v", taskIDStrings(got), want)
	}
	byID := map[string]db.AgentTaskQueue{}
	for _, task := range dispatched {
		byID[util.UUIDToString(task.ID)] = task
	}
	for _, task := range got {
		before := byID[util.UUIDToString(task.ID)]
		if task.Status != "dispatched" {
			t.Fatalf("recovered task status = %q, want dispatched", task.Status)
		}
		// dispatched_at is the claim-generation fence: it must move so a stale
		// finalize of the lost response cannot touch the redelivered claim.
		if !task.DispatchedAt.Time.After(before.DispatchedAt.Time) {
			t.Fatalf("recovered task dispatched_at %v not refreshed (was %v)", task.DispatchedAt.Time, before.DispatchedAt.Time)
		}
		// first_dispatched_at must not, or the delivery window never closes.
		if !task.FirstDispatchedAt.Time.Equal(before.FirstDispatchedAt.Time) {
			t.Fatalf("recovered task first_dispatched_at moved from %v to %v", before.FirstDispatchedAt.Time, task.FirstDispatchedAt.Time)
		}
	}

	// An empty held list means the daemon holds nothing: the held task comes
	// back too. maxTasks still bounds the batch.
	got, _, err = svc.ClaimTasksForRuntimesWithRecovery(ctx, ids, 1, TaskClaimCapabilities{}, &UndeliveredClaimRecovery{
		RuntimeIDs:  ids,
		HeldTaskIDs: []pgtype.UUID{},
	})
	if err != nil {
		t.Fatalf("empty-held recovery claim: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("empty-held recovery with maxTasks=1 returned %d tasks, want 1", len(got))
	}
}

// Recovery only touches the runtimes the caller vouches for (the handler passes
// those pinned to the requesting daemon). Another runtime's dispatched work is
// left to its own owner.
func TestClaimTasksForRuntimesWithRecovery_LimitedToRecoveryRuntimes(t *testing.T) {
	ctx := context.Background()
	pool := newTaskClaimRacePool(t)
	svc := NewTaskService(db.New(pool), pool, nil, events.New())

	rt1, rt2 := batchClaimFixture(t, ctx, pool)
	ids := []pgtype.UUID{util.MustParseUUID(rt1), util.MustParseUUID(rt2)}
	dispatchAllBatchFixtureTasks(t, ctx, svc, ids)

	got, _, err := svc.ClaimTasksForRuntimesWithRecovery(ctx, ids, 5, TaskClaimCapabilities{}, &UndeliveredClaimRecovery{
		RuntimeIDs:  []pgtype.UUID{util.MustParseUUID(rt1)},
		HeldTaskIDs: []pgtype.UUID{},
	})
	if err != nil {
		t.Fatalf("recovery claim: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("recovered %d tasks, want rt1's 2", len(got))
	}
	for _, task := range got {
		if util.UUIDToString(task.RuntimeID) != rt1 {
			t.Fatalf("recovered a task on %s, outside the recovery runtimes", util.UUIDToString(task.RuntimeID))
		}
	}
}

// Redelivery refreshes dispatched_at, so before GH #12028 a task whose
// responses kept getting lost never aged into the dispatch timeout. Past the
// delivery window neither recovery path redelivers it, and the sweeper fails
// it with a visible reason once its latest delivery has also had the regular
// dispatch timeout without a live prepare lease.
func TestUndeliveredDispatchedTasks_FailAfterDeliveryWindow(t *testing.T) {
	ctx := context.Background()
	pool := newTaskClaimRacePool(t)
	svc := NewTaskService(db.New(pool), pool, nil, events.New())

	rt1, rt2 := batchClaimFixture(t, ctx, pool)
	ids := []pgtype.UUID{util.MustParseUUID(rt1), util.MustParseUUID(rt2)}
	dispatched := dispatchAllBatchFixtureTasks(t, ctx, svc, ids)
	expired, recent, leased := dispatched[0], dispatched[1], dispatched[2]

	const dispatchTimeout = 5 * time.Minute
	age := func(task db.AgentTaskQueue, lastDelivery, lease time.Duration) {
		t.Helper()
		if _, err := pool.Exec(ctx, `UPDATE agent_task_queue
			SET dispatched_at = now() - make_interval(secs => $2),
			    prepare_lease_expires_at = now() + make_interval(secs => $3),
			    first_dispatched_at = now() - make_interval(secs => $4)
			WHERE id = $1`,
			task.ID, lastDelivery.Seconds(), lease.Seconds(), (DispatchDeliveryWindow + time.Minute).Seconds()); err != nil {
			t.Fatalf("age task: %v", err)
		}
	}
	// All three were first dispatched before the delivery window.
	age(expired, dispatchTimeout+time.Minute, -time.Minute) // last delivery long ago, lease lapsed
	age(recent, 70*time.Second, -time.Second)               // delivered 70s ago, lease just lapsed
	age(leased, dispatchTimeout+time.Minute, time.Minute)   // a daemon is still preparing it

	got, _, err := svc.ClaimTasksForRuntimesWithRecovery(ctx, ids, 5, TaskClaimCapabilities{}, &UndeliveredClaimRecovery{
		RuntimeIDs:  ids,
		HeldTaskIDs: []pgtype.UUID{},
	})
	if err != nil {
		t.Fatalf("recovery claim: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("redelivered %v past the delivery window, want none", taskIDStrings(got))
	}

	failed, err := svc.FailUndeliveredDispatchedTasks(ctx, db.FailUndeliveredDispatchedTasksParams{
		DeliveryWindowSecs:        DispatchDeliveryWindow.Seconds(),
		DispatchTimeoutSecs:       dispatchTimeout.Seconds(),
		RuntimeReconnectGraceSecs: 600,
	})
	if err != nil {
		t.Fatalf("fail undelivered: %v", err)
	}
	// The sweep is not workspace-scoped: judge only this fixture's rows.
	mine := map[pgtype.UUID]db.AgentTaskQueue{}
	for _, task := range failed {
		if task.ID == expired.ID || task.ID == recent.ID || task.ID == leased.ID {
			mine[task.ID] = task
		}
	}
	row, ok := mine[expired.ID]
	if len(mine) != 1 || !ok {
		t.Fatalf("failed fixture rows %v, want only the expired task %s", taskIDStrings(failed), util.UUIDToString(expired.ID))
	}
	if row.Status != "failed" || row.FailureReason.String != "timeout" ||
		row.Error.String != "task could not be delivered to its runtime" {
		t.Fatalf("failed row = status %q reason %q error %q", row.Status, row.FailureReason.String, row.Error.String)
	}
}

// A task past the delivery window still gets the runtime reconnect grace: it
// fails while its runtime is online (it had every chance to be delivered) or
// has been offline past the grace, and waits while an offline runtime may
// still reconnect and start it. Online is read from status alone; last_seen_at
// only ages offline rows (MUL-10946).
func TestUndeliveredDispatchedTasks_RuntimeLiveness(t *testing.T) {
	const (
		dispatchTimeout = 5 * time.Minute
		reconnectGrace  = 10 * time.Minute
	)
	cases := []struct {
		name     string
		status   string
		lastSeen time.Duration
		wantFail bool
	}{
		{"online, last seen just now", "online", 0, true},
		{"online, last seen inside grace", "online", 2 * time.Minute, true},
		{"online, last seen past grace", "online", reconnectGrace + time.Minute, true},
		{"offline inside grace", "offline", 2 * time.Minute, false},
		{"offline past grace", "offline", reconnectGrace + time.Minute, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			pool := newTaskClaimRacePool(t)
			svc := NewTaskService(db.New(pool), pool, nil, events.New())

			rt1, rt2 := batchClaimFixture(t, ctx, pool)
			ids := []pgtype.UUID{util.MustParseUUID(rt1), util.MustParseUUID(rt2)}
			task := dispatchAllBatchFixtureTasks(t, ctx, svc, ids)[0]

			if _, err := pool.Exec(ctx, `UPDATE agent_task_queue
				SET dispatched_at = now() - make_interval(secs => $2),
				    prepare_lease_expires_at = NULL,
				    first_dispatched_at = now() - make_interval(secs => $3)
				WHERE id = $1`,
				task.ID, (dispatchTimeout + time.Minute).Seconds(), (DispatchDeliveryWindow + time.Minute).Seconds()); err != nil {
				t.Fatalf("age task: %v", err)
			}
			if _, err := pool.Exec(ctx, `UPDATE agent_runtime
				SET status = $2, last_seen_at = now() - make_interval(secs => $3)
				WHERE id = $1`,
				task.RuntimeID, tc.status, tc.lastSeen.Seconds()); err != nil {
				t.Fatalf("set runtime liveness: %v", err)
			}

			failed, err := svc.FailUndeliveredDispatchedTasks(ctx, db.FailUndeliveredDispatchedTasksParams{
				DeliveryWindowSecs:        DispatchDeliveryWindow.Seconds(),
				DispatchTimeoutSecs:       dispatchTimeout.Seconds(),
				RuntimeReconnectGraceSecs: reconnectGrace.Seconds(),
			})
			if err != nil {
				t.Fatalf("fail undelivered: %v", err)
			}
			// The sweep is not workspace-scoped: judge only this fixture's row.
			gotFail := false
			for _, f := range failed {
				if f.ID == task.ID {
					gotFail = true
				}
			}
			if gotFail != tc.wantFail {
				t.Fatalf("task failed = %v, want %v", gotFail, tc.wantFail)
			}
		})
	}
}

// A claim generation returned to the queue starts a fresh delivery window, and
// a dispatch written without first_dispatched_at (an older server's claim during
// a rolling deploy) keeps the pre-column behavior instead of inheriting a
// previous generation's time.
func TestFirstDispatchedAt_ResetOnRequeueAndOldClaim(t *testing.T) {
	ctx := context.Background()
	pool := newTaskClaimRacePool(t)
	svc := NewTaskService(db.New(pool), pool, nil, events.New())

	rt1, rt2 := batchClaimFixture(t, ctx, pool)
	ids := []pgtype.UUID{util.MustParseUUID(rt1), util.MustParseUUID(rt2)}
	dispatched := dispatchAllBatchFixtureTasks(t, ctx, svc, ids)
	task := dispatched[0]

	if _, err := pool.Exec(ctx, `UPDATE agent_task_queue SET first_dispatched_at = now() - make_interval(secs => $2) WHERE id = $1`,
		task.ID, (DispatchDeliveryWindow + time.Minute).Seconds()); err != nil {
		t.Fatalf("age first dispatch: %v", err)
	}
	task, err := svc.Queries.GetAgentTask(ctx, task.ID)
	if err != nil {
		t.Fatalf("reload: %v", err)
	}
	requeued, err := svc.RequeueTaskAfterClaimFailure(ctx, task)
	if err != nil {
		t.Fatalf("requeue: %v", err)
	}
	if requeued.FirstDispatchedAt.Valid {
		t.Fatalf("requeued task kept first_dispatched_at %v", requeued.FirstDispatchedAt.Time)
	}

	// The claim statement an older server runs: it never writes the column.
	if _, err := pool.Exec(ctx, `UPDATE agent_task_queue
		SET status = 'dispatched', dispatched_at = now() - interval '2 minutes',
		    prepare_lease_expires_at = now() - interval '1 minute'
		WHERE id = $1`, task.ID); err != nil {
		t.Fatalf("old-server claim: %v", err)
	}
	got, _, err := svc.ClaimTasksForRuntimesWithRecovery(ctx, ids, 5, TaskClaimCapabilities{}, &UndeliveredClaimRecovery{
		RuntimeIDs:  ids,
		HeldTaskIDs: []pgtype.UUID{dispatched[1].ID, dispatched[2].ID},
	})
	if err != nil {
		t.Fatalf("recovery claim: %v", err)
	}
	if want := taskIDStrings([]db.AgentTaskQueue{task}); !slices.Equal(taskIDStrings(got), want) {
		t.Fatalf("recovered %v, want the old-server dispatch %v to stay redeliverable", taskIDStrings(got), want)
	}
}

// A recovery claim reports what the daemon holds; the time-based reclaim in the
// same claim must not hand one of those back just because its prepare lease
// lapsed, or the daemon would get a second generation of a task it is running.
func TestClaimTasksForRuntimesWithRecovery_StaleReclaimSkipsHeldTasks(t *testing.T) {
	ctx := context.Background()
	pool := newTaskClaimRacePool(t)
	svc := NewTaskService(db.New(pool), pool, nil, events.New())

	rt1, rt2 := batchClaimFixture(t, ctx, pool)
	ids := []pgtype.UUID{util.MustParseUUID(rt1), util.MustParseUUID(rt2)}
	dispatched := dispatchAllBatchFixtureTasks(t, ctx, svc, ids)
	if _, err := pool.Exec(ctx, `UPDATE agent_task_queue SET dispatched_at = now() - interval '2 minutes',
		prepare_lease_expires_at = now() - interval '1 second' WHERE id = ANY($1)`,
		[]pgtype.UUID{dispatched[0].ID, dispatched[1].ID, dispatched[2].ID}); err != nil {
		t.Fatalf("age tasks: %v", err)
	}

	got, _, err := svc.ClaimTasksForRuntimesWithRecovery(ctx, ids, 5, TaskClaimCapabilities{}, &UndeliveredClaimRecovery{
		RuntimeIDs:  ids,
		HeldTaskIDs: []pgtype.UUID{dispatched[0].ID, dispatched[1].ID, dispatched[2].ID},
	})
	if err != nil {
		t.Fatalf("recovery claim: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("recovery claim returned held tasks %v", taskIDStrings(got))
	}
	// Without the report the same rows are ordinary stale-reclaim candidates.
	got, _, err = svc.ClaimTasksForRuntimes(ctx, ids, 5)
	if err != nil {
		t.Fatalf("plain claim: %v", err)
	}
	if len(got) != 3 {
		t.Fatalf("plain claim reclaimed %d tasks, want 3", len(got))
	}
}

// A handler still finalizing a claim generation that has since been redelivered
// must not mint a token for it: its response is stale.
func TestFinalizeTaskClaim_RejectsSupersededGeneration(t *testing.T) {
	ctx := context.Background()
	pool := newTaskClaimRacePool(t)
	svc := NewTaskService(db.New(pool), pool, nil, events.New())

	rt1, rt2 := batchClaimFixture(t, ctx, pool)
	ids := []pgtype.UUID{util.MustParseUUID(rt1), util.MustParseUUID(rt2)}
	dispatched := dispatchAllBatchFixtureTasks(t, ctx, svc, ids)
	stale := dispatched[0]

	redelivered, _, err := svc.ClaimTasksForRuntimesWithRecovery(ctx, ids, 5, TaskClaimCapabilities{}, &UndeliveredClaimRecovery{
		RuntimeIDs:  ids,
		HeldTaskIDs: []pgtype.UUID{dispatched[1].ID, dispatched[2].ID},
	})
	if err != nil || len(redelivered) != 1 || redelivered[0].ID != stale.ID {
		t.Fatalf("redelivery = %v, err %v; want %s", taskIDStrings(redelivered), err, util.UUIDToString(stale.ID))
	}

	var workspaceID, ownerID pgtype.UUID
	if err := pool.QueryRow(ctx, `SELECT workspace_id, owner_id FROM agent WHERE id = $1`, stale.AgentID).Scan(&workspaceID, &ownerID); err != nil {
		t.Fatalf("load agent: %v", err)
	}
	token := func(hash string) db.CreateTaskTokenParams {
		return db.CreateTaskTokenParams{
			ID:          dbid.NewV7(),
			TokenHash:   hash,
			TaskID:      stale.ID,
			AgentID:     stale.AgentID,
			WorkspaceID: workspaceID,
			UserID:      ownerID,
			ExpiresAt:   pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true},
		}
	}
	t.Cleanup(func() { pool.Exec(context.Background(), `DELETE FROM task_token WHERE task_id = $1`, stale.ID) })

	if _, err := svc.FinalizeTaskClaim(ctx, stale, token(fmt.Sprintf("stale-%d", time.Now().UnixNano())), CommentDeliveryReceipt{}, false, nil, nil); !errors.Is(err, ErrClaimGenerationSuperseded) {
		t.Fatalf("finalize of the superseded generation: err = %v, want ErrClaimGenerationSuperseded", err)
	}
	var tokens int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM task_token WHERE task_id = $1`, stale.ID).Scan(&tokens); err != nil {
		t.Fatalf("count tokens: %v", err)
	}
	if tokens != 0 {
		t.Fatalf("superseded finalize left %d task tokens, want 0", tokens)
	}
	if _, err := svc.FinalizeTaskClaim(ctx, redelivered[0], token(fmt.Sprintf("current-%d", time.Now().UnixNano())), CommentDeliveryReceipt{}, false, nil, nil); err != nil {
		t.Fatalf("finalize of the current generation: %v", err)
	}
}

// The time-based stale reclaim honors the delivery window too, so a task the
// daemon never reported on cannot bounce forever either.
func TestReclaimStaleDispatched_StopsAfterDeliveryWindow(t *testing.T) {
	ctx := context.Background()
	pool := newTaskClaimRacePool(t)
	svc := NewTaskService(db.New(pool), pool, nil, events.New())

	rt1, rt2 := batchClaimFixture(t, ctx, pool)
	ids := []pgtype.UUID{util.MustParseUUID(rt1), util.MustParseUUID(rt2)}
	dispatched := dispatchAllBatchFixtureTasks(t, ctx, svc, ids)

	if _, err := pool.Exec(ctx, `UPDATE agent_task_queue SET dispatched_at = now() - interval '2 minutes',
		prepare_lease_expires_at = now() - interval '1 minute' WHERE id = ANY($1)`,
		[]pgtype.UUID{dispatched[0].ID, dispatched[1].ID}); err != nil {
		t.Fatalf("age tasks: %v", err)
	}
	if _, err := pool.Exec(ctx, `UPDATE agent_task_queue SET first_dispatched_at = now() - make_interval(secs => $2) WHERE id = $1`,
		dispatched[1].ID, (DispatchDeliveryWindow + time.Minute).Seconds()); err != nil {
		t.Fatalf("age first dispatch: %v", err)
	}

	got, _, err := svc.ClaimTasksForRuntimes(ctx, ids, 5)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	if want := taskIDStrings(dispatched[:1]); !slices.Equal(taskIDStrings(got), want) {
		t.Fatalf("stale reclaim returned %v, want only the in-window task %v", taskIDStrings(got), want)
	}
}
