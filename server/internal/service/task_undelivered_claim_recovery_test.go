package service

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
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
	got, _, err := svc.ClaimTasksForRuntimesWithRecovery(ctx, ids, 5, &UndeliveredClaimRecovery{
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
	got, _, err = svc.ClaimTasksForRuntimesWithRecovery(ctx, ids, 1, &UndeliveredClaimRecovery{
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

	got, _, err := svc.ClaimTasksForRuntimesWithRecovery(ctx, ids, 5, &UndeliveredClaimRecovery{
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
// delivery window, neither recovery path redelivers it and the sweeper fails it
// with a visible reason; a live prepare lease (a daemon still preparing it) and
// a pre-migration row with no first_dispatched_at are left alone.
func TestUndeliveredDispatchedTasks_FailAfterDeliveryWindow(t *testing.T) {
	ctx := context.Background()
	pool := newTaskClaimRacePool(t)
	svc := NewTaskService(db.New(pool), pool, nil, events.New())

	rt1, rt2 := batchClaimFixture(t, ctx, pool)
	ids := []pgtype.UUID{util.MustParseUUID(rt1), util.MustParseUUID(rt2)}
	dispatched := dispatchAllBatchFixtureTasks(t, ctx, svc, ids)
	expired, leased, legacy := dispatched[0], dispatched[1], dispatched[2]

	window := DispatchDeliveryWindow + time.Minute
	age := func(task db.AgentTaskQueue, sql string) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, task.ID, window.Seconds()); err != nil {
			t.Fatalf("age task: %v", err)
		}
	}
	// Last redelivered 2 minutes ago (past the 90s recovery window, lease
	// expired) but first dispatched before the delivery window.
	age(expired, `UPDATE agent_task_queue SET dispatched_at = now() - interval '2 minutes',
		prepare_lease_expires_at = now() - interval '1 minute',
		first_dispatched_at = now() - make_interval(secs => $2) WHERE id = $1`)
	age(leased, `UPDATE agent_task_queue SET dispatched_at = now() - interval '2 minutes',
		prepare_lease_expires_at = now() + interval '1 minute',
		first_dispatched_at = now() - make_interval(secs => $2) WHERE id = $1`)
	if _, err := pool.Exec(ctx, `UPDATE agent_task_queue SET dispatched_at = now() - interval '2 minutes',
		prepare_lease_expires_at = now() - interval '1 minute',
		first_dispatched_at = NULL WHERE id = $1`, legacy.ID); err != nil {
		t.Fatalf("age legacy task: %v", err)
	}

	got, _, err := svc.ClaimTasksForRuntimesWithRecovery(ctx, ids, 5, &UndeliveredClaimRecovery{
		RuntimeIDs:  ids,
		HeldTaskIDs: []pgtype.UUID{},
	})
	if err != nil {
		t.Fatalf("recovery claim: %v", err)
	}
	// Only the pre-migration row is still redeliverable (immediate recovery,
	// then nothing left for the stale reclaim).
	if want := taskIDStrings([]db.AgentTaskQueue{legacy}); !slices.Equal(taskIDStrings(got), want) {
		t.Fatalf("recovered %v, want only the pre-migration row %v", taskIDStrings(got), want)
	}

	failed, err := svc.FailUndeliveredDispatchedTasks(ctx, db.FailUndeliveredDispatchedTasksParams{
		DeliveryWindowSecs:        DispatchDeliveryWindow.Seconds(),
		RuntimeStaleSecs:          RuntimeClaimFreshnessSeconds,
		RuntimeReconnectGraceSecs: 600,
	})
	if err != nil {
		t.Fatalf("fail undelivered: %v", err)
	}
	if len(failed) != 1 || failed[0].ID != expired.ID {
		t.Fatalf("failed %v, want only the expired task %s", taskIDStrings(failed), util.UUIDToString(expired.ID))
	}
	if failed[0].Status != "failed" || failed[0].FailureReason.String != "timeout" ||
		failed[0].Error.String != "task could not be delivered to its runtime" {
		t.Fatalf("failed row = status %q reason %q error %q", failed[0].Status, failed[0].FailureReason.String, failed[0].Error.String)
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
