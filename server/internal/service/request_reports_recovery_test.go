package service

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// The coordinator can sit on another issue than the run that failed. Its signal
// and the run that carries it are then both there.
func TestFailedRunsRecoveredFromAnotherIssue(t *testing.T) {
	pool := sharedTestPool(t)
	fx := testutil.New(pool, "", "")
	suffix := fmt.Sprint(time.Now().UnixNano())
	fx.UserID = fx.User(t, "Recovery owner", "recovery-"+suffix+"@example.test")
	fx.WorkspaceID = fx.Workspace(t, "Recovery", "recovery-"+suffix)
	fx.Member(t, fx.WorkspaceID, fx.UserID, "owner")
	runtime := fx.Runtime(t, "Recovery runtime")
	worker := fx.Agent(t, "Worker "+suffix, runtime)
	coordinator := fx.Agent(t, "Coordinator "+suffix, runtime)
	issue := fx.Issue(t, "Delegated work")
	coordinatorIssue := fx.Issue(t, "Coordination")

	run := func(agent, issue, status string, over testutil.Cols) string {
		cols := testutil.Cols{"runtime_id": runtime, "issue_id": issue, "status": status}
		if status == "failed" || status == "completed" {
			cols["completed_at"] = testutil.Raw("now()")
		}
		for name, value := range over {
			cols[name] = value
		}
		return fx.Task(t, agent, cols)
	}
	signal := func(issue, failed string, over testutil.Cols) string {
		cols := testutil.Cols{
			"author_type": "system", "author_id": dbid.NewV7(), "type": "progress_update", "source_task_id": failed,
		}
		for name, value := range over {
			cols[name] = value
		}
		return fx.Comment(t, issue, "The delegated run failed", cols)
	}
	// carried adds a run that failed on the issue, its signal on signalIssue and
	// a run on carrierIssue that was triggered by the signal.
	carried := func(signalIssue, carrierIssue, status string, over testutil.Cols) string {
		failed := run(worker, issue, "failed", nil)
		run(coordinator, carrierIssue, status, testutil.Cols{"trigger_comment_id": signal(signalIssue, failed, over)})
		return failed
	}

	want := []string{
		carried(coordinatorIssue, coordinatorIssue, "running", nil),
		carried(issue, issue, "running", nil),
	}
	// A run that was already due takes the signal along.
	coalesced := run(worker, issue, "failed", nil)
	run(coordinator, coordinatorIssue, "deferred", testutil.Cols{
		"coalesced_comment_ids": []string{signal(coordinatorIssue, coalesced, nil)},
	})
	want = append(want, coalesced)

	carried(coordinatorIssue, coordinatorIssue, "completed", nil)
	carried(coordinatorIssue, issue, "running", nil)
	carried(coordinatorIssue, coordinatorIssue, "running", testutil.Cols{"recovery_settled_at": testutil.Raw("now()")})
	carried(coordinatorIssue, coordinatorIssue, "running", testutil.Cols{"deleted_at": testutil.Raw("now()")})
	signal(coordinatorIssue, run(worker, issue, "failed", nil), nil)
	// This one failed on the coordinator's issue, so it is not the issue's.
	elsewhere := run(worker, coordinatorIssue, "failed", nil)
	run(coordinator, coordinatorIssue, "running", testutil.Cols{
		"trigger_comment_id": signal(coordinatorIssue, elsewhere, nil),
	})

	var got []string
	issueID := util.MustParseUUID(issue)
	if err := WithIssueNotifyLock(t.Context(), pool, db.New(pool), issueID, func(q *db.Queries) error {
		failed, err := q.ListFailedRunsBeingRecovered(t.Context(), issueID)
		for _, id := range failed {
			got = append(got, util.UUIDToString(id))
		}
		return err
	}); err != nil {
		t.Fatal(err)
	}
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("being recovered = %v, want %v", got, want)
	}
}

type recoveredRunsQuery struct {
	db.DBTX
	sql string
}

func (d *recoveredRunsQuery) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	d.sql = sql
	return d.DBTX.Query(ctx, sql, args...)
}

// Unsettled signals of closed issues stay around, so settling one issue must not
// start from all of them. As a join, the planner is free to do that whenever it
// expects few signals. As a subplan, signals are looked up once per failed run,
// whatever the statistics say.
func TestFailedRunsBeingRecoveredLooksUpItsOwnSignals(t *testing.T) {
	pool := sharedTestPool(t)
	query := &recoveredRunsQuery{DBTX: pool}
	if _, err := db.New(query).ListFailedRunsBeingRecovered(t.Context(), dbid.NewV7()); err != nil {
		t.Fatal(err)
	}
	conn, err := pool.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	// Settling forces the generic plan. The simple protocol leaves $1 unbound,
	// as GENERIC_PLAN expects.
	results, err := conn.Conn().PgConn().Exec(t.Context(), "EXPLAIN (GENERIC_PLAN, COSTS OFF) "+query.sql).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	var plan strings.Builder
	for _, row := range results[0].Rows {
		plan.Write(row[0])
		plan.WriteByte('\n')
	}
	if !regexp.MustCompile(`(?s)Filter: [^\n]*SubPlan 1.*SubPlan 1\n.*source_task_id = failed\.id`).MatchString(plan.String()) {
		t.Fatalf("signals are not looked up per failed run:\n%s", plan.String())
	}
}
