package handler

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

// Changing the workspace's quiet hours and editing one of its autopilots both
// update that autopilot's triggers, from separate transactions. The edit used to
// lock them in whatever order it read them, so it could hold a trigger the
// refresh still needed while waiting for one the refresh held.
//
// The interleaving is forced: the triggers are stored as last, first, middle by
// id, and a third transaction holds the middle one. The refresh takes the first
// and parks on the middle; then the edit starts and has to park behind it
// instead of taking the last.
func TestAutopilotEditDoesNotDeadlockWithNextRunRefresh(t *testing.T) {
	if testHandler == nil || testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	agentID := createHandlerTestAgent(t, "NextRunLockOrderAgent", []byte("[]"))
	autopilotID := dbfx.Insert(t, "autopilot", testutil.Cols{
		"workspace_id": testWorkspaceID, "title": "Lock order", "assignee_type": "agent", "assignee_id": agentID,
		"execution_mode": "run_only", "created_by_type": "member", "created_by_id": testUserID,
	})
	ids := []pgtype.UUID{dbid.NewV7(), dbid.NewV7(), dbid.NewV7()}
	slices.SortFunc(ids, func(a, b pgtype.UUID) int { return bytes.Compare(a.Bytes[:], b.Bytes[:]) })
	first, middle, last := ids[0], ids[1], ids[2]
	stale := time.Date(2001, 2, 3, 4, 5, 6, 0, time.UTC)
	for _, id := range []pgtype.UUID{last, first, middle} {
		dbfx.Insert(t, "autopilot_trigger", testutil.Cols{
			"id": id, "autopilot_id": autopilotID, "kind": "schedule",
			"cron_expression": "0 2 * * *", "timezone": "UTC", "next_run_at": stale,
		})
	}

	holder, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin holder: %v", err)
	}
	defer holder.Rollback(context.Background())
	var holderPID int
	if err := holder.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&holderPID); err != nil {
		t.Fatalf("read holder pid: %v", err)
	}
	if _, err := holder.Exec(ctx, `SELECT id FROM autopilot_trigger WHERE id = $1 FOR UPDATE`, middle); err != nil {
		t.Fatalf("hold the middle trigger: %v", err)
	}

	refreshed := make(chan error, 1)
	go func() {
		refreshed <- refreshAutopilotsNextRun(context.Background(), testHandler.Queries, []pgtype.UUID{parseUUID(autopilotID)}, service.CheckinQuietHours{})
	}()
	refreshPID := waitForWaiterPIDBlockedBy(t, holderPID, time.Minute)
	if refreshPID == 0 {
		t.Fatal("the refresh never waited for the held trigger")
	}
	edited := make(chan error, 1)
	go func() {
		edited <- testHandler.Queries.SetAutopilotTriggerPublishersByAutopilot(context.Background(), db.SetAutopilotTriggerPublishersByAutopilotParams{
			AutopilotID:     parseUUID(autopilotID),
			PublishedByType: pgtype.Text{String: "member", Valid: true},
			PublishedByID:   parseUUID(testUserID),
		})
	}()
	if waitForWaiterPIDBlockedBy(t, refreshPID, time.Minute) == 0 {
		t.Fatal("the edit never waited for the refresh")
	}
	if err := holder.Rollback(ctx); err != nil {
		t.Fatalf("release the held trigger: %v", err)
	}

	if err := <-refreshed; err != nil {
		t.Errorf("refresh next runs: %v", err)
	}
	if err := <-edited; err != nil {
		t.Errorf("edit the autopilot's triggers: %v", err)
	}
	if n := dbfx.Count(t, `SELECT count(*) FROM autopilot_trigger WHERE autopilot_id = $1 AND next_run_at > now() AND published_by_id = $2`, autopilotID, testUserID); n != len(ids) {
		t.Errorf("%d of %d triggers carry both changes", n, len(ids))
	}
}

// statementLog is a DBTX that keeps the statements it runs.
type statementLog struct {
	db.DBTX
	statements []loggedStatement
}

type loggedStatement struct {
	sql  string
	args []any
}

func (l *statementLog) Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error) {
	l.statements = append(l.statements, loggedStatement{sql, args})
	return l.DBTX.Exec(ctx, sql, args...)
}

func (l *statementLog) Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error) {
	l.statements = append(l.statements, loggedStatement{sql, args})
	return l.DBTX.Query(ctx, sql, args...)
}

// autopilot_trigger holds every workspace's triggers and has no workspace_id, so
// a refresh has to find its own by key. PostgreSQL plans the first executions of
// a statement for their arguments and may then switch to a generic plan; neither
// may scan the table. The write is also bounded by triggers, not autopilots, and
// passes ascending ids so that several batches in one transaction keep the lock
// order.
func TestNextRunRefreshReadsOnlyItsOwnTriggers(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	schema := fmt.Sprintf("next_run_plan_%d", time.Now().UnixNano())
	if _, err := testPool.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := testPool.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Logf("drop schema %s: %v", schema, err)
		}
	})
	config := testPool.Config().ConnConfig.Copy()
	config.RuntimeParams["search_path"] = schema
	conn, err := pgx.ConnectConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })

	// 300 autopilots with one trigger, one with 250, and other workspaces'
	// 15,000 triggers.
	for _, statement := range []string{
		`CREATE TABLE autopilot_trigger (LIKE public.autopilot_trigger INCLUDING ALL)`,
		`INSERT INTO autopilot_trigger (autopilot_id, kind, cron_expression, timezone)
		 SELECT md5('own-' || n)::uuid, 'schedule', '0 2 * * *', 'UTC' FROM generate_series(1, 300) n`,
		`INSERT INTO autopilot_trigger (autopilot_id, kind, cron_expression, timezone)
		 SELECT md5('many')::uuid, 'schedule', '0 2 * * *', 'UTC' FROM generate_series(1, 250)`,
		`INSERT INTO autopilot_trigger (autopilot_id, kind, cron_expression, timezone)
		 SELECT md5('other-' || n)::uuid, 'schedule', '0 2 * * *', 'UTC' FROM generate_series(1, 15000) n`,
		`ANALYZE autopilot_trigger`,
	} {
		if _, err := conn.Exec(ctx, statement); err != nil {
			t.Fatalf("fixture: %v\n%s", err, statement)
		}
	}
	var own []pgtype.UUID
	if err := conn.QueryRow(ctx, `SELECT array_agg(md5('own-' || n)::uuid) FROM generate_series(1, 300) n`).Scan(&own); err != nil {
		t.Fatal(err)
	}
	var many pgtype.UUID
	if err := conn.QueryRow(ctx, `SELECT md5('many')::uuid`).Scan(&many); err != nil {
		t.Fatal(err)
	}

	const scan = "Seq Scan on autopilot_trigger"
	custom := func(s loggedStatement) string {
		t.Helper()
		rows, err := conn.Query(ctx, "EXPLAIN (COSTS OFF) "+s.sql, s.args...)
		if err != nil {
			t.Fatalf("explain custom plan: %v", err)
		}
		lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			t.Fatalf("explain custom plan: %v", err)
		}
		return strings.Join(lines, "\n")
	}
	generic := func(s loggedStatement) string {
		t.Helper()
		// Send placeholders verbatim; pgx.Query would try to bind them.
		results, err := conn.PgConn().Exec(ctx, "EXPLAIN (GENERIC_PLAN, COSTS OFF) "+s.sql).ReadAll()
		if err != nil {
			t.Fatalf("explain generic plan: %v", err)
		}
		var lines []string
		for _, row := range results[0].Rows {
			lines = append(lines, string(row[0]))
		}
		return strings.Join(lines, "\n")
	}

	for name, autopilots := range map[string][]pgtype.UUID{"many autopilots": own, "many triggers on one autopilot": {many}} {
		log := &statementLog{DBTX: conn}
		q := db.New(log)
		if err := refreshAutopilotsNextRun(ctx, q, autopilots, service.CheckinQuietHours{}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if err := q.SetAutopilotTriggerPublishersByAutopilot(ctx, db.SetAutopilotTriggerPublishersByAutopilotParams{AutopilotID: autopilots[0]}); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var written []pgtype.UUID
		for _, s := range log.statements {
			if plan := custom(s); strings.Contains(plan, scan) {
				t.Errorf("%s: the plan for these arguments scans every workspace's triggers:\n%s\n%s", name, s.sql, plan)
			}
			if plan := generic(s); strings.Contains(plan, scan) {
				t.Errorf("%s: the generic plan scans every workspace's triggers:\n%s\n%s", name, s.sql, plan)
			}
			if !strings.Contains(s.sql, "-- name: RefreshTriggersNextRun ") {
				continue
			}
			batch := s.args[0].([]pgtype.UUID)
			if len(batch) > quietHoursRefreshBatch {
				t.Errorf("%s: one write covers %d triggers, want at most %d", name, len(batch), quietHoursRefreshBatch)
			}
			written = append(written, batch...)

			// Without its own id filter the UPDATE scans here, so the checks
			// above are able to fail.
			joinOnly := strings.Replace(s.sql, "t.id = ANY($1::uuid[])\n  AND ", "", 1)
			if joinOnly == s.sql {
				t.Fatalf("the write no longer has the id filter this fixture tests:\n%s", s.sql)
			}
			if len(batch) == quietHoursRefreshBatch {
				if plan := custom(loggedStatement{joinOnly, s.args}); !strings.Contains(plan, scan) {
					t.Errorf("%s: the fixture no longer leads the join-only write to a scan:\n%s", name, plan)
				}
			}
		}
		if len(autopilots) == 1 {
			if len(written) != 250 {
				t.Errorf("%s: wrote %d triggers, want 250", name, len(written))
			}
			if !slices.IsSortedFunc(written, func(a, b pgtype.UUID) int { return bytes.Compare(a.Bytes[:], b.Bytes[:]) }) {
				t.Errorf("%s: batches do not pass ascending ids", name)
			}
		} else if len(written) != len(autopilots) {
			t.Errorf("%s: wrote %d triggers, want %d", name, len(written), len(autopilots))
		}
	}
}
