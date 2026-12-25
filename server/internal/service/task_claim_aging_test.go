package service

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// Queue aging (#8551, #11621): one priority level is worth one hour of waiting,
// so newer higher-priority runs delay an older run but cannot starve it.

func (f *claimDecisionFixture) queueRun(t *testing.T, agentID string, priority int, waited time.Duration, over ...testutil.Cols) string {
	t.Helper()
	cols := testutil.Cols{
		"runtime_id": util.UUIDToString(f.runtimeID),
		"priority":   priority,
		"created_at": testutil.Raw(fmt.Sprintf("now() - interval '%d seconds'", int(waited.Seconds()))),
	}
	for _, o := range over {
		for k, v := range o {
			cols[k] = v
		}
	}
	if _, chat := cols["chat_session_id"]; !chat && cols["issue_id"] == nil {
		cols["issue_id"] = f.fx.Issue(t, "queue aging issue")
	}
	return f.fx.Task(t, agentID, cols)
}

// claimNext takes one run through the single-runtime or the batch poll.
func (f *claimDecisionFixture) claimNext(t *testing.T, batch bool) string {
	t.Helper()
	ctx := context.Background()
	if batch {
		claimed, _, err := f.svc.ClaimTasksForRuntimes(ctx, []pgtype.UUID{f.runtimeID}, 1)
		if err != nil {
			t.Fatalf("ClaimTasksForRuntimes: %v", err)
		}
		if len(claimed) != 1 {
			t.Fatalf("ClaimTasksForRuntimes claimed %d runs, want 1", len(claimed))
		}
		return util.UUIDToString(claimed[0].ID)
	}
	claimed, err := f.svc.ClaimTaskForRuntime(ctx, f.runtimeID)
	if err != nil {
		t.Fatalf("ClaimTaskForRuntime: %v", err)
	}
	if claimed == nil {
		t.Fatal("ClaimTaskForRuntime returned nil, want a run")
	}
	return util.UUIDToString(claimed.ID)
}

func TestClaimAgesWaitingRuns(t *testing.T) {
	for _, tc := range []struct {
		name                     string
		oldPriority, newPriority int
		waited                   time.Duration
		wantOld                  bool
	}{
		{"medium passes urgent after two hours", 2, 4, 121 * time.Minute, true},
		{"medium still waits before two hours", 2, 4, 119 * time.Minute, false},
		{"no priority passes urgent after four hours", 0, 4, 241 * time.Minute, true},
		{"urgent work of the same age goes first", 0, 4, 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newClaimDecisionFixture(t, 5)
			agent := util.UUIDToString(f.agentID)
			older := f.queueRun(t, agent, tc.oldPriority, tc.waited)
			newer := f.queueRun(t, agent, tc.newPriority, 0)
			want := newer
			if tc.wantOld {
				want = older
			}
			if got := f.claimNext(t, false); got != want {
				t.Fatalf("claimed %s, want %s (older %s, newer %s)", got, want, older, newer)
			}
		})
	}
}

// A deferred run was held back on purpose, so it starts aging when it is
// released, whether that is early, on time or long after it was due.
func TestClaimAgesDeferredRunFromRelease(t *testing.T) {
	for _, tc := range []struct {
		name, fireAt string
		early        bool
	}{
		{name: "released when due", fireAt: "now() - interval '1 second'"},
		{name: "blocked long past due", fireAt: "now() - interval '5 hours'"},
		{name: "released early", fireAt: "now() + interval '1 hour'", early: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newClaimDecisionFixture(t, 5)
			agent := util.UUIDToString(f.agentID)
			deferred := f.queueRun(t, agent, 2, 6*time.Hour, testutil.Cols{
				"status": "deferred", "fire_at": testutil.Raw(tc.fireAt),
			})
			if tc.early {
				if err := f.svc.PromoteDeferredChannelIssueTask(context.Background(), util.MustParseUUID(deferred)); err != nil {
					t.Fatalf("PromoteDeferredChannelIssueTask: %v", err)
				}
			}
			high := f.queueRun(t, agent, 3, 0)
			if got := f.claimNext(t, tc.name == "released when due"); got != high {
				t.Fatalf("claimed %s, want the high-priority run %s before the just-released %s", got, high, deferred)
			}
			if got := f.claimNext(t, false); got != deferred {
				t.Fatalf("claimed %s, want the released run %s", got, deferred)
			}
		})
	}
}

// "Send now" shows the chosen message at the head of its chat's queue. An older
// message of that chat never runs before it; other old work may.
func TestClaimKeepsSendNowFirstInItsChat(t *testing.T) {
	f := newClaimDecisionFixture(t, 5)
	agent := util.UUIDToString(f.agentID)
	chat := testutil.Cols{"chat_session_id": f.fx.ChatSession(t, agent)}
	oldMessage := f.queueRun(t, agent, 2, 5*time.Hour, chat)
	sendNow := f.queueRun(t, agent, 4, 0, chat)
	oldIssueRun := f.queueRun(t, agent, 2, 3*time.Hour)

	if got := f.claimNext(t, false); got != oldIssueRun {
		t.Fatalf("claimed %s first, want the old issue run %s", got, oldIssueRun)
	}
	if got := f.claimNext(t, false); got != sendNow {
		t.Fatalf("claimed %s, want the Send now message %s before older %s", got, sendNow, oldMessage)
	}
	f.fx.Exec(t, "UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1", sendNow)
	if got := f.claimNext(t, false); got != oldMessage {
		t.Fatalf("claimed %s, want the older message %s next", got, oldMessage)
	}
}

// Two agents share a runtime with one free slot per poll. The busy agent's
// oldest run cannot start (its issue already has a run), so it must not win the
// slot for the newer urgent work that keeps arriving behind it.
func TestClaimPollRanksAgentsByClaimableRun(t *testing.T) {
	for _, batch := range []bool{false, true} {
		t.Run(fmt.Sprintf("batch=%v", batch), func(t *testing.T) {
			f := newClaimDecisionFixture(t, 50)
			busy := util.UUIDToString(f.agentID)
			waiting := f.fx.Agent(t, "waiting agent", util.UUIDToString(f.runtimeID), testutil.Cols{"max_concurrent_tasks": 50})

			f.fx.Task(t, busy, testutil.Cols{
				"runtime_id": util.UUIDToString(f.runtimeID), "issue_id": f.issueID,
				"status": "running", "started_at": testutil.Raw("now()"), "dispatched_at": testutil.Raw("now()"),
			})
			blocked := f.queueRun(t, busy, 2, 10*time.Hour, testutil.Cols{"issue_id": f.issueID})
			old := f.queueRun(t, waiting, 2, 3*time.Hour)
			f.queueRun(t, busy, 4, 0)

			if got := f.claimNext(t, batch); got != old {
				t.Fatalf("claimed %s, want the oldest run that can start %s (blocked %s)", got, old, blocked)
			}
		})
	}
}

type claimCandidateQuery struct {
	db.DBTX
	sql string
}

func (d *claimCandidateQuery) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	d.sql = sql
	return d.DBTX.Query(ctx, sql, args...)
}

// Every poll that is not cached as empty lists candidates. Joined to the queue
// only through the agent, the query may read every queued run on the server and
// drop the other runtimes' rows afterwards. The filter must be on the queue
// itself; whether it shows up as an index condition is up to the statistics.
func TestClaimCandidatesReadOnlyTheirRuntimesQueue(t *testing.T) {
	pool := newTaskClaimRacePool(t)
	query := &claimCandidateQuery{DBTX: pool}
	if _, err := db.New(query).ListClaimCandidateAgents(t.Context(), []pgtype.UUID{dbid.NewV7()}); err != nil {
		t.Fatal(err)
	}
	conn, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	// The simple protocol leaves $1 unbound, as GENERIC_PLAN expects.
	results, err := conn.Conn().PgConn().Exec(t.Context(), "EXPLAIN (GENERIC_PLAN, VERBOSE, COSTS OFF) "+query.sql).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	var plan strings.Builder
	for _, row := range results[0].Rows {
		plan.Write(row[0])
		plan.WriteByte('\n')
	}
	if !regexp.MustCompile(`atq(_\d+)?\.runtime_id = ANY`).MatchString(plan.String()) {
		t.Fatalf("the queue is read without a runtime filter:\n%s", plan.String())
	}
}
