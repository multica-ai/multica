package service

import (
	"context"
	"fmt"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// TestClaimTasksForRuntimes_ForceRecheckBypassesStaleEmptyVerdict is the #7452
// regression: a runtime with a queued task but a stale cached "empty" verdict
// (as if the enqueue's EmptyClaim.Bump was lost to a transient Redis failure)
// is stranded on a normal claim, yet a claim that names it in the force set
// bypasses the short-circuit and claims the task immediately. A second runtime
// that is NOT forced still short-circuits, proving the bypass is targeted.
func TestClaimTasksForRuntimes_ForceRecheckBypassesStaleEmptyVerdict(t *testing.T) {
	ctx := context.Background()
	pool := newTaskClaimRacePool(t)
	rdb := newRedisTestClient(t)

	svc := NewTaskService(db.New(pool), pool, nil, events.New())
	svc.EmptyClaim = NewEmptyClaimCache(rdb)

	rt1, rt2 := batchClaimFixture(t, ctx, pool)
	rt1Key, rt2Key := rt1, rt2
	ids := []pgtype.UUID{util.MustParseUUID(rt1), util.MustParseUUID(rt2)}

	// Simulate the missed-invalidation state on BOTH runtimes: a verdict tagged
	// with the current version, so IsEmpty trusts it even though rows are queued.
	svc.EmptyClaim.MarkEmpty(ctx, rt1Key, svc.EmptyClaim.CurrentVersion(ctx, rt1Key))
	svc.EmptyClaim.MarkEmpty(ctx, rt2Key, svc.EmptyClaim.CurrentVersion(ctx, rt2Key))
	if !svc.EmptyClaim.IsEmpty(ctx, rt1Key) || !svc.EmptyClaim.IsEmpty(ctx, rt2Key) {
		t.Fatal("precondition: both runtimes must read as cached-empty")
	}

	// No force set: both runtimes short-circuit on the stale verdict → nothing
	// is claimed even though tasks are queued.
	got, _, err := svc.ClaimTasksForRuntimes(ctx, ids, 5)
	if err != nil {
		t.Fatalf("unforced claim: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("unforced claim returned %d tasks, want 0 (stale empty verdict must short-circuit)", len(got))
	}

	// Force only rt1: it bypasses the short-circuit and claims its queued task,
	// while rt2 (not forced) stays short-circuited.
	got, _, err = svc.ClaimTasksForRuntimes(ctx, ids, 5, util.MustParseUUID(rt1))
	if err != nil {
		t.Fatalf("forced claim: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("forced claim returned %d tasks, want exactly 1 (only rt1 bypassed)", len(got))
	}
	if util.UUIDToString(got[0].RuntimeID) != rt1 {
		t.Fatalf("forced claim routed to %s, want rt1", util.UUIDToString(got[0].RuntimeID))
	}
}

// TestClaimTasksForRuntimes_ForceRecheckReArmsCacheOnZeroCandidates pins the
// other half of #7452: forcing a re-check on a genuinely-idle runtime must not
// leave the cache disabled — a zero-candidate result re-arms the empty verdict
// (MarkEmpty), so subsequent idle polls skip Postgres again.
func TestClaimTasksForRuntimes_ForceRecheckReArmsCacheOnZeroCandidates(t *testing.T) {
	ctx := context.Background()
	pool := newTaskClaimRacePool(t)
	rdb := newRedisTestClient(t)

	svc := NewTaskService(db.New(pool), pool, nil, events.New())
	svc.EmptyClaim = NewEmptyClaimCache(rdb)

	_, rt2 := batchClaimFixture(t, ctx, pool)
	rt2ID := util.MustParseUUID(rt2)

	// Drain rt2's single queued task so it becomes genuinely idle in the DB.
	if got, _, err := svc.ClaimTasksForRuntimes(ctx, []pgtype.UUID{rt2ID}, 5); err != nil {
		t.Fatalf("drain claim: %v", err)
	} else if len(got) != 1 {
		t.Fatalf("drain claim returned %d tasks, want 1", len(got))
	}

	// Invalidate any cached verdict so IsEmpty is false going into the forced call.
	svc.EmptyClaim.Bump(ctx, rt2)
	if svc.EmptyClaim.IsEmpty(ctx, rt2) {
		t.Fatal("precondition: rt2 must not read as cached-empty after Bump")
	}

	// Force a re-check on the now-idle runtime: nothing to claim, but the empty
	// verdict must be re-armed for the next idle poll.
	got, acknowledged, err := svc.ClaimTasksForRuntimes(ctx, []pgtype.UUID{rt2ID}, 5, rt2ID)
	if err != nil {
		t.Fatalf("forced idle claim: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("forced idle claim returned %d tasks, want 0", len(got))
	}
	if !svc.EmptyClaim.IsEmpty(ctx, rt2) {
		t.Fatal("forced re-check on a zero-candidate runtime must re-arm the empty verdict")
	}
	// A zero-candidate scan is the ONLY thing that acknowledges a forced runtime
	// (#7452): the runtime is confirmed idle and its cache entry was just re-armed
	// from a real SELECT, so the daemon may drop the hint.
	if len(acknowledged) != 1 || acknowledged[0] != rt2 {
		t.Fatalf("acknowledged set = %v, want [rt2] after a zero-candidate forced scan", acknowledged)
	}
}

// TestClaimTasksForRuntimes_ForcedPositiveIsNotAcknowledged pins refinement 1 of
// #7452: a forced runtime whose SELECT returns candidates is NOT acknowledged,
// so the daemon keeps it forced and re-forces it next cycle. The batch claims at
// most one task per agent per call, so a forced claim on a runtime with TWO
// queued tasks for the same agent takes only the first and leaves the second
// queued behind a stale "empty" verdict. Acknowledging here would have made
// correctness depend on a Redis repair write landing — and that write can fail in
// the very outage that lost the enqueue-side Bump. Staying forced until a scan
// comes back empty needs no such write: the next forced claim takes the second
// task immediately, without waiting for the ~3 minute TTL.
func TestClaimTasksForRuntimes_ForcedPositiveIsNotAcknowledged(t *testing.T) {
	ctx := context.Background()
	pool := newTaskClaimRacePool(t)
	rdb := newRedisTestClient(t)

	svc := NewTaskService(db.New(pool), pool, nil, events.New())
	svc.EmptyClaim = NewEmptyClaimCache(rdb)

	// batchClaimFixture gives rt1 an agent with TWO queued tasks on two issues.
	rt1, _ := batchClaimFixture(t, ctx, pool)
	rt1ID := util.MustParseUUID(rt1)

	// Simulate the lost-Bump state: a verdict tagged with the current version, so
	// IsEmpty trusts it even though two tasks are queued on rt1.
	svc.EmptyClaim.MarkEmpty(ctx, rt1, svc.EmptyClaim.CurrentVersion(ctx, rt1))
	if !svc.EmptyClaim.IsEmpty(ctx, rt1) {
		t.Fatal("precondition: rt1 must read as cached-empty")
	}

	// Forced claim: bypasses the short-circuit and claims exactly one of the two
	// same-agent tasks. Because the scan found candidates, rt1 is NOT acknowledged.
	forced, acknowledged, err := svc.ClaimTasksForRuntimes(ctx, []pgtype.UUID{rt1ID}, 5, rt1ID)
	if err != nil {
		t.Fatalf("forced claim: %v", err)
	}
	if len(forced) != 1 || util.UUIDToString(forced[0].RuntimeID) != rt1 {
		t.Fatalf("forced claim = %d tasks on %v, want exactly 1 on rt1", len(forced), forced)
	}
	if len(acknowledged) != 0 {
		t.Fatalf("acknowledged set = %v, want empty: a forced scan that found candidates must stay forced", acknowledged)
	}

	// A NORMAL poll still short-circuits on the stale verdict, which is exactly
	// why the runtime must stay forced rather than be acknowledged here.
	if stranded, _, err := svc.ClaimTasksForRuntimes(ctx, []pgtype.UUID{rt1ID}, 5); err != nil {
		t.Fatalf("normal follow-up claim: %v", err)
	} else if len(stranded) != 0 {
		t.Fatalf("normal follow-up claim = %d tasks, want 0 (the stale verdict still short-circuits)", len(stranded))
	}

	// The daemon kept rt1 forced, so the next FORCED claim takes the second
	// same-agent task instead of stranding it until the TTL.
	second, secondAck, err := svc.ClaimTasksForRuntimes(ctx, []pgtype.UUID{rt1ID}, 5, rt1ID)
	if err != nil {
		t.Fatalf("second forced claim: %v", err)
	}
	if len(second) != 1 || util.UUIDToString(second[0].RuntimeID) != rt1 {
		t.Fatalf("second forced claim = %d tasks on %v, want the second task on rt1", len(second), second)
	}
	if forced[0].ID == second[0].ID {
		t.Fatal("second forced claim returned the same task, want the distinct second same-agent task")
	}
	if len(secondAck) != 0 {
		t.Fatalf("acknowledged set = %v, want empty: this scan also found candidates", secondAck)
	}

	// Once the queue really is drained, a forced scan comes back empty and only
	// THEN is rt1 acknowledged, so the daemon finally drops the hint.
	drained, drainedAck, err := svc.ClaimTasksForRuntimes(ctx, []pgtype.UUID{rt1ID}, 5, rt1ID)
	if err != nil {
		t.Fatalf("drained forced claim: %v", err)
	}
	if len(drained) != 0 {
		t.Fatalf("drained forced claim = %d tasks, want 0", len(drained))
	}
	if len(drainedAck) != 1 || drainedAck[0] != rt1 {
		t.Fatalf("acknowledged set = %v, want [rt1] once the forced scan is empty", drainedAck)
	}
}

// TestClaimTasksForRuntimes_TransientIneligibilityKeepsForce: a forced scan that
// sees a candidate it cannot claim for a reason nothing will announce (an
// offline runtime, a row locked by another transaction and skipped by SKIP
// LOCKED) must not acknowledge the runtime. Once the condition clears, an
// ordinary claim still short-circuits on the stale verdict and only a forced
// claim takes the task.
func TestClaimTasksForRuntimes_TransientIneligibilityKeepsForce(t *testing.T) {
	for _, condition := range []string{"offline_runtime", "locked_candidate"} {
		t.Run(condition, func(t *testing.T) {
			ctx := context.Background()
			pool := newTaskClaimRacePool(t)
			rdb := newRedisTestClient(t)
			svc := NewTaskService(db.New(pool), pool, nil, events.New())
			svc.EmptyClaim = NewEmptyClaimCache(rdb)
			_, rid := batchClaimFixture(t, ctx, pool)
			runtimeID := util.MustParseUUID(rid)
			ids := []pgtype.UUID{runtimeID}
			svc.EmptyClaim.MarkEmpty(ctx, rid, svc.EmptyClaim.CurrentVersion(ctx, rid))
			if !svc.EmptyClaim.IsEmpty(ctx, rid) {
				t.Fatal("precondition: runtime must read as cached-empty")
			}

			var restore func()
			switch condition {
			case "offline_runtime":
				// The candidate list does not filter on runtime status, but
				// ClaimAgentTask does, so the forced scan sees a task it cannot
				// claim.
				if _, err := pool.Exec(ctx, `UPDATE agent_runtime SET status = 'offline' WHERE id = $1`, rid); err != nil {
					t.Fatal(err)
				}
				restore = func() {
					if _, err := pool.Exec(ctx, `UPDATE agent_runtime SET status = 'online' WHERE id = $1`, rid); err != nil {
						t.Fatal(err)
					}
				}
			case "locked_candidate":
				tx, err := pool.Begin(ctx)
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(func() { _ = tx.Rollback(ctx) })
				var taskID string
				if err := tx.QueryRow(ctx, `SELECT id FROM agent_task_queue WHERE runtime_id = $1 AND status = 'queued' FOR UPDATE`, rid).Scan(&taskID); err != nil {
					t.Fatal(err)
				}
				restore = func() {
					if err := tx.Rollback(ctx); err != nil {
						t.Fatal(err)
					}
				}
			}

			got, ack, err := svc.ClaimTasksForRuntimes(ctx, ids, 5, runtimeID)
			if err != nil || len(got) != 0 {
				t.Fatalf("forced claim while %s: tasks=%d err=%v, want 0 tasks", condition, len(got), err)
			}
			if len(ack) != 0 {
				t.Fatalf("acknowledged set while %s = %v, want empty: the runtime must stay forced", condition, ack)
			}
			restore()
			if ordinary, _, err := svc.ClaimTasksForRuntimes(ctx, ids, 5); err != nil || len(ordinary) != 0 {
				t.Fatalf("ordinary claim after recovery: tasks=%d err=%v, want 0 (stale verdict)", len(ordinary), err)
			}
			if forced, _, err := svc.ClaimTasksForRuntimes(ctx, ids, 5, runtimeID); err != nil || len(forced) != 1 {
				t.Fatalf("forced claim after recovery: tasks=%d err=%v, want 1", len(forced), err)
			}
		})
	}
}

// TestClaimTasksForRuntimes_EmptyCacheRoundTrips pins the batched empty-claim
// cache traffic (MUL-11040): a batch claim probes every runtime's verdict and
// version on one pipeline and re-arms every idle runtime on one more, instead
// of paying one or more round trips per runtime. The idle poll that follows is
// answered by the single probe.
func TestClaimTasksForRuntimes_EmptyCacheRoundTrips(t *testing.T) {
	ctx := context.Background()
	pool := newTaskClaimRacePool(t)
	rdb, recorder := newRecordedRedisTestClient(t)

	svc := NewTaskService(db.New(pool), pool, nil, events.New())
	svc.EmptyClaim = NewEmptyClaimCache(rdb)

	rt1, rt2 := batchClaimFixture(t, ctx, pool)
	ids := []pgtype.UUID{util.MustParseUUID(rt1), util.MustParseUUID(rt2)}

	// Drain every queued task so both runtimes are idle in the DB.
	for i := 0; ; i++ {
		got, _, err := svc.ClaimTasksForRuntimes(ctx, ids, 5)
		if err != nil {
			t.Fatalf("drain claim: %v", err)
		}
		if len(got) == 0 {
			break
		}
		if i == 5 {
			t.Fatal("drain did not finish")
		}
	}
	// Invalidate both verdicts so the next claim has to scan the DB.
	svc.EmptyClaim.Bump(ctx, rt1)
	svc.EmptyClaim.Bump(ctx, rt2)
	recorder.reset()

	got, _, err := svc.ClaimTasksForRuntimes(ctx, ids, 5)
	if err != nil {
		t.Fatalf("idle scan claim: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("idle scan claim returned %d tasks, want 0", len(got))
	}
	singles, pipelines := recorder.snapshot()
	if len(singles) != 0 {
		t.Fatalf("batch claim issued standalone empty-claim commands %v, want none", singles)
	}
	wantPipelines := [][]string{
		{"get", "get", "get", "get"},
		{"set", "expire", "set", "expire"},
	}
	if fmt.Sprint(pipelines) != fmt.Sprint(wantPipelines) {
		t.Fatalf("batch claim empty-claim round trips = %v, want %v", pipelines, wantPipelines)
	}

	recorder.reset()
	got, _, err = svc.ClaimTasksForRuntimes(ctx, ids, 5)
	if err != nil {
		t.Fatalf("cached idle claim: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("cached idle claim returned %d tasks, want 0", len(got))
	}
	singles, pipelines = recorder.snapshot()
	if len(singles) != 0 || fmt.Sprint(pipelines) != fmt.Sprint([][]string{{"get", "get", "get", "get"}}) {
		t.Fatalf("cached idle claim round trips: singles=%v pipelines=%v, want one probe pipeline", singles, pipelines)
	}
}
