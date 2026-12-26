package service

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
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

// Every poll that is not cached as empty lists candidates (MUL-12282). When the
// queue was matched against the runtime list as a semi-join, the planner could
// read every queued run on the server through idx_agent_task_queue_queued_created_at
// and drop the other runtimes' rows afterwards. Whether it does depends on the
// statistics, so instead of pinning a plan this copies the tables the query
// reads, with their indexes, into a scratch schema with a backlog on other
// runtimes, and counts the queue rows each plan reads for an idle-heavy poll.
func TestClaimCandidatesReadOnlyTheirRuntimesQueue(t *testing.T) {
	pool := newTaskClaimRacePool(t)
	ctx := t.Context()
	var view string
	if err := pool.QueryRow(ctx, "SELECT pg_get_viewdef('public.claimable_agent_task'::regclass)").Scan(&view); err != nil {
		t.Fatal(err)
	}
	schema := fmt.Sprintf("claim_candidates_plan_%d", time.Now().UnixNano())
	if _, err := pool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Logf("drop schema %s: %v", schema, err)
		}
	})
	config := pool.Config().ConnConfig.Copy()
	config.RuntimeParams["search_path"] = schema + ",public"
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })

	// Runtime 0 has two agents with one queued run each, runtimes 1 and 2 are
	// idle, and runtimes 3-22 hold 2,000 queued runs and 10,000 finished ones.
	runtimeID := func(n int) string { return fmt.Sprintf("00000000-0000-0000-0001-%012x", n) }
	for _, statement := range []string{
		`CREATE TABLE agent_runtime (LIKE public.agent_runtime INCLUDING ALL)`,
		`CREATE TABLE agent (LIKE public.agent INCLUDING ALL)`,
		`CREATE TABLE agent_task_queue (LIKE public.agent_task_queue INCLUDING ALL)`,
		`CREATE TABLE issue_wakeup (LIKE public.issue_wakeup INCLUDING ALL)`,
		`CREATE TABLE agent_project_admission (LIKE public.agent_project_admission INCLUDING ALL)`,
		`CREATE VIEW claimable_agent_task AS ` + view,
		`INSERT INTO agent_runtime (id, workspace_id, name, runtime_mode, provider, status, visibility)
		 SELECT ('00000000-0000-0000-0001-' || lpad(to_hex(g), 12, '0'))::uuid, gen_random_uuid(), 'runtime', 'local', 'claude', 'online', 'private'
		 FROM generate_series(0, 22) g`,
		`INSERT INTO agent (id, workspace_id, name, runtime_mode, runtime_id)
		 SELECT ('00000000-0000-0000-0002-' || lpad(to_hex(g * 4 + k), 12, '0'))::uuid, gen_random_uuid(), 'agent', 'local',
		        ('00000000-0000-0000-0001-' || lpad(to_hex(g), 12, '0'))::uuid
		 FROM generate_series(0, 22) g, generate_series(0, 2) k`,
		`INSERT INTO agent_task_queue (agent_id, runtime_id, status, priority, created_at, completed_at)
		 SELECT ('00000000-0000-0000-0002-' || lpad(to_hex((g % 20 + 3) * 4 + g % 3), 12, '0'))::uuid,
		        ('00000000-0000-0000-0001-' || lpad(to_hex(g % 20 + 3), 12, '0'))::uuid,
		        CASE WHEN g <= 2000 THEN 'queued' ELSE 'completed' END, 2,
		        now() - g * interval '1 second', CASE WHEN g > 2000 THEN now() END
		 FROM generate_series(1, 12000) g`,
		`INSERT INTO agent_task_queue (agent_id, runtime_id, status, priority, created_at)
		 SELECT ('00000000-0000-0000-0002-' || lpad(to_hex(k), 12, '0'))::uuid, '` + runtimeID(0) + `', 'queued', 2, now() - k * interval '1 minute'
		 FROM generate_series(0, 1) k`,
		`ANALYZE agent_runtime, agent, agent_task_queue, issue_wakeup`,
	} {
		if _, err := conn.Exec(ctx, statement); err != nil {
			t.Fatalf("%s: %v", statement, err)
		}
	}

	query := &claimCandidateQuery{DBTX: conn}
	candidates, err := db.New(query).ListClaimCandidateAgents(ctx, []pgtype.UUID{util.MustParseUUID(runtimeID(0))})
	if err != nil {
		t.Fatal(err)
	}
	if len(candidates) != 2 {
		t.Fatalf("listed %d candidates, want runtime 0's two agents", len(candidates))
	}

	queueIndexes := map[string]bool{}
	rows, err := conn.Query(ctx, `SELECT indexname FROM pg_indexes WHERE schemaname = $1 AND tablename = 'agent_task_queue'`, schema)
	if err != nil {
		t.Fatal(err)
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		queueIndexes[name] = true
	}
	if _, err := conn.Exec(ctx, "PREPARE claim_candidates(uuid[]) AS "+query.sql); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []string{"force_generic_plan", "force_custom_plan"} {
		for _, runtimes := range [][]string{{runtimeID(0)}, {runtimeID(0), runtimeID(1), runtimeID(2)}} {
			if _, err := conn.Exec(ctx, "SET plan_cache_mode = "+mode); err != nil {
				t.Fatal(err)
			}
			var out string
			explain := fmt.Sprintf("EXPLAIN (ANALYZE, FORMAT JSON) EXECUTE claim_candidates('{%s}'::uuid[])", strings.Join(runtimes, ","))
			if err := conn.QueryRow(ctx, explain, pgx.QueryExecModeSimpleProtocol).Scan(&out); err != nil {
				t.Fatal(err)
			}
			var plans []struct{ Plan claimPlanNode }
			if err := json.Unmarshal([]byte(out), &plans); err != nil {
				t.Fatal(err)
			}
			// The polled runtimes hold two queued runs; a read of the other
			// runtimes' backlog shows up as thousands.
			if read := plans[0].Plan.queueRowsRead(queueIndexes); read > 20 {
				t.Errorf("%s with %d runtimes read %.0f queue rows, want only the polled runtimes':\n%s", mode, len(runtimes), read, out)
			}
		}
	}
}

type claimPlanNode struct {
	NodeType string          `json:"Node Type"`
	Relation string          `json:"Relation Name"`
	Index    string          `json:"Index Name"`
	Rows     float64         `json:"Actual Rows"`
	Loops    float64         `json:"Actual Loops"`
	Plans    []claimPlanNode `json:"Plans"`
}

// queueRowsRead sums the rows every agent_task_queue scan returned, counting a
// bitmap scan at its index.
func (n claimPlanNode) queueRowsRead(queueIndexes map[string]bool) float64 {
	var read float64
	if n.Relation == "agent_task_queue" && !strings.HasPrefix(n.NodeType, "Bitmap") || queueIndexes[n.Index] && n.NodeType == "Bitmap Index Scan" {
		read += n.Rows * n.Loops
	}
	for _, child := range n.Plans {
		read += child.queueRowsRead(queueIndexes)
	}
	return read
}
