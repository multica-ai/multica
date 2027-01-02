package handler

import (
	"context"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/multica-ai/multica/server/internal/analytics"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// The CommentDeliveryObligationCoverage text before MUL-12315, kept to show
// that the rewrite judges every task shape the same way.
const legacyCommentDeliveryCoverage = `SELECT
    EXISTS (
        SELECT 1 FROM agent_task_queue t
        JOIN comment c ON c.id = $1 AND c.workspace_id = $2
        JOIN comment_delivery_obligation o ON o.comment_id = c.id AND o.workspace_id = c.workspace_id AND o.agent_id = $3
        WHERE t.issue_id = c.issue_id AND t.agent_id = $3
          AND (
              (t.status IN ('completed', 'failed', 'cancelled')
               AND c.id = ANY(t.delivered_comment_ids)
               AND (t.context ->> 'comment_change_cancelled_task_id') IS DISTINCT FROM t.id::text
               AND (
                   (jsonb_typeof(t.context -> 'delivered_comment_revisions' -> c.id::text) = 'number'
                    AND t.context -> 'delivered_comment_revisions' -> c.id::text >= to_jsonb(o.comment_revision))
                   OR (t.context -> 'delivered_comment_revisions' -> c.id::text IS NULL
                       AND t.dispatched_at >= o.input_updated_at)
               ))
              OR (t.status = 'cancelled' AND t.cancelled_by_type IN ('member', 'agent')
                  AND t.cancelled_by_id IS NOT NULL
                  AND jsonb_typeof(t.context -> 'cancelled_comment_revisions' -> c.id::text) = 'number'
                  AND t.context -> 'cancelled_comment_revisions' -> c.id::text >= to_jsonb(o.comment_revision)
                  AND (t.trigger_comment_id = c.id OR c.id = ANY(t.coalesced_comment_ids)))
          )
    ) OR EXISTS (
        SELECT 1 FROM agent_task_queue t
        JOIN comment_delivery_obligation o
          ON o.comment_id = $1 AND o.workspace_id = $2 AND o.agent_id = $3
        WHERE t.issue_id = o.issue_id AND t.agent_id = o.agent_id
          AND t.created_at >= o.input_updated_at
          AND (t.trigger_comment_id = o.comment_id OR o.comment_id = ANY(t.coalesced_comment_ids))
          AND (t.status = 'failed' OR (
              t.status = 'cancelled' AND (t.cancelled_by_type IS NULL OR t.cancelled_by_type = 'system')
              AND (t.context ->> 'comment_change_cancelled_task_id') IS DISTINCT FROM t.id::text
          ))
        LIMIT 1 OFFSET 1
    ) OR EXISTS (
        SELECT 1 FROM task_supplement s
        JOIN agent_task_queue t ON t.id = s.task_id
        JOIN comment c ON c.id = s.comment_id AND c.workspace_id = s.workspace_id
        WHERE s.workspace_id = $2 AND s.comment_id = $1 AND t.agent_id = $3
          AND (c.author_type <> 'agent' OR s.status = 'delivered')
    ) AS settled,
    EXISTS (
        SELECT 1 FROM agent_task_queue t
        JOIN comment c ON c.id = $1 AND c.workspace_id = $2
        WHERE t.issue_id = c.issue_id AND t.agent_id = $3
          AND t.status IN ('queued', 'deferred', 'dispatched', 'running', 'waiting_local_directory')
          AND (t.trigger_comment_id = c.id OR c.id = ANY(t.coalesced_comment_ids))
    ) AS planned`

type commentCoverageQuery struct {
	db.DBTX
	sql string
}

func (d *commentCoverageQuery) QueryRow(_ context.Context, sql string, _ ...any) pgx.Row {
	d.sql = sql
	return errRow{err: pgx.ErrNoRows}
}

func commentCoverageSQL(t *testing.T) string {
	t.Helper()
	var query commentCoverageQuery
	_, _ = db.New(&query).CommentDeliveryObligationCoverage(t.Context(), db.CommentDeliveryObligationCoverageParams{})
	if query.sql == "" {
		t.Fatal("coverage query was not issued")
	}
	return query.sql
}

// Each case is one accepted input at revision 2 and one or two identical tasks.
// The matrix crosses every column the coverage reads; a fixed sample of it runs
// here, inside a transaction that is rolled back.
func TestCommentDeliveryCoverageMatchesLegacyQuery(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	ctx := t.Context()
	tx, err := testPool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	for _, statement := range []string{
		`SET LOCAL enable_seqscan = off`,
		`CREATE FUNCTION pg_temp.legacy_coverage(uuid, uuid, uuid) RETURNS TABLE (settled boolean, planned boolean)
		 LANGUAGE sql STABLE AS $fn$` + legacyCommentDeliveryCoverage + `$fn$`,
		`CREATE FUNCTION pg_temp.coverage(bigint, timestamptz, uuid, uuid, uuid, uuid) RETURNS TABLE (settled boolean, planned boolean)
		 LANGUAGE sql STABLE AS $fn$` + commentCoverageSQL(t) + `$fn$`,
		`CREATE TEMP TABLE coverage_case ON COMMIT DROP AS
		 SELECT gen_random_uuid() AS workspace_id, gen_random_uuid() AS issue_id, gen_random_uuid() AS agent_id, gen_random_uuid() AS comment_id,
		        now() - interval '1 hour' AS input_at, m.*
		 FROM (
		   SELECT * FROM
		     unnest(ARRAY['completed','failed','cancelled','queued','deferred','dispatched','running','waiting_local_directory']) status,
		     unnest(ARRAY['own','other agent','other issue']) owner,
		     unnest(ARRAY['trigger','coalesced','none']) link,
		     unnest(ARRAY[true,false]) delivered,
		     unnest(ARRAY[NULL,'1','2','3','"2"','null']) delivered_revision,
		     unnest(ARRAY[NULL,'system','member','agent','member without id']) cancelled_by,
		     unnest(ARRAY[NULL,'1','2','"2"']) cancelled_revision,
		     unnest(ARRAY[NULL,'own','other']) change_marker,
		     unnest(ARRAY[-1,1]) created_offset,
		     unnest(ARRAY[NULL,-1,1]) dispatched_offset,
		     unnest(ARRAY[1,2]) copies
		 ) m
		 WHERE (copies = 1 OR status IN ('completed','failed','cancelled'))
		   AND (cancelled_by IS NULL OR status = 'cancelled')
		   AND hashtext(m::text) % 97 = 0`,
		`INSERT INTO comment (id, workspace_id, issue_id, author_type, author_id, content, type, revision)
		 SELECT comment_id, workspace_id, issue_id, 'member', gen_random_uuid(), 'x', 'comment', 2 FROM coverage_case`,
		`INSERT INTO comment_delivery_obligation (workspace_id, issue_id, comment_id, agent_id, comment_revision, comment_content, input_updated_at, actor_type)
		 SELECT workspace_id, issue_id, comment_id, agent_id, 2, 'x', input_at, 'member' FROM coverage_case`,
		`INSERT INTO agent_task_queue (id, agent_id, issue_id, runtime_id, status, trigger_comment_id, coalesced_comment_ids, delivered_comment_ids,
		   cancelled_by_type, cancelled_by_id, created_at, dispatched_at, context)
		 SELECT t.id,
		   CASE WHEN owner = 'other agent' THEN gen_random_uuid() ELSE agent_id END,
		   CASE WHEN owner = 'other issue' THEN gen_random_uuid() ELSE issue_id END,
		   gen_random_uuid(), status,
		   CASE WHEN link = 'trigger' THEN comment_id END,
		   CASE WHEN link = 'coalesced' THEN ARRAY[comment_id] ELSE '{}' END,
		   CASE WHEN delivered THEN ARRAY[comment_id] ELSE '{}' END,
		   split_part(cancelled_by, ' ', 1),
		   CASE WHEN cancelled_by IN ('member', 'agent') THEN gen_random_uuid() END,
		   input_at + make_interval(mins => created_offset), input_at + make_interval(mins => dispatched_offset),
		   jsonb_strip_nulls(jsonb_build_object('comment_change_cancelled_task_id',
		     CASE change_marker WHEN 'own' THEN t.id WHEN 'other' THEN gen_random_uuid() END))
		   || CASE WHEN delivered_revision IS NULL THEN '{}' ELSE jsonb_build_object('delivered_comment_revisions', jsonb_build_object(comment_id::text, delivered_revision::jsonb)) END
		   || CASE WHEN cancelled_revision IS NULL THEN '{}' ELSE jsonb_build_object('cancelled_comment_revisions', jsonb_build_object(comment_id::text, cancelled_revision::jsonb)) END
		 FROM coverage_case CROSS JOIN LATERAL (SELECT gen_random_uuid() AS id FROM generate_series(1, copies)) t`,
	} {
		if _, err := tx.Exec(ctx, statement); err != nil {
			t.Fatalf("%v\nSQL: %s", err, statement)
		}
	}
	var cases, settled, planned, different int
	var example *string
	if err := tx.QueryRow(ctx, `SELECT count(*), count(*) FILTER (WHERE o.settled), count(*) FILTER (WHERE o.planned),
		count(*) FILTER (WHERE (o.settled, o.planned) IS DISTINCT FROM (n.settled, n.planned)),
		min(c::text || ' legacy=' || o::text || ' new=' || n::text) FILTER (WHERE (o.settled, o.planned) IS DISTINCT FROM (n.settled, n.planned))
		FROM coverage_case c
		CROSS JOIN LATERAL pg_temp.legacy_coverage(c.comment_id, c.workspace_id, c.agent_id) o
		CROSS JOIN LATERAL pg_temp.coverage(2, c.input_at, c.workspace_id, c.comment_id, c.agent_id, c.issue_id) n`,
	).Scan(&cases, &settled, &planned, &different, &example); err != nil {
		t.Fatal(err)
	}
	t.Logf("cases=%d settled=%d planned=%d", cases, settled, planned)
	if settled == 0 || planned == 0 || settled+planned >= cases {
		t.Fatalf("matrix does not reach every outcome: cases=%d settled=%d planned=%d", cases, settled, planned)
	}
	if different > 0 {
		t.Fatalf("%d of %d cases changed, e.g. %s", different, cases, *example)
	}
}

// Planning this statement costs more than running it, and it is planned again
// whenever a table it reads is analyzed. It must therefore leave the small,
// busy obligation table alone and look tasks up by issue only, never through
// the agent's whole history.
func TestCommentDeliveryCoveragePlanReadsIssueTasksOnce(t *testing.T) {
	if testPool == nil {
		t.Skip("database not available")
	}
	tx, err := testPool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(context.Background())
	// The shared test tables are too small for the planner to prefer an index.
	if _, err := tx.Exec(t.Context(), `SET LOCAL enable_seqscan = off`); err != nil {
		t.Fatal(err)
	}
	// The simple protocol leaves the parameters unbound, as GENERIC_PLAN expects.
	results, err := tx.Conn().PgConn().Exec(t.Context(), "EXPLAIN (GENERIC_PLAN, COSTS OFF) "+commentCoverageSQL(t)).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	for _, row := range results[0].Rows {
		text.Write(row[0])
		text.WriteByte('\n')
	}
	plan := text.String()
	// One scan for the issue's runs, one for the task behind a supplement.
	if strings.Contains(plan, "comment_delivery_obligation") || strings.Contains(plan, "BitmapAnd") ||
		strings.Count(plan, " on agent_task_queue ") != 2 || !strings.Contains(plan, "Index Cond: (issue_id = $") {
		t.Fatalf("coverage does more than one issue lookup:\n%s", plan)
	}
}

// Coverage judges the claimed revision, so an edit admitted between the claim
// and the coverage read is not seen by it. Settling the old revision must then
// leave the new one pending, and the new one must still start a run.
func TestCommentDeliveryObligationEditAfterClaimStaysPending(t *testing.T) {
	for _, caller := range []string{"drain", "producer"} {
		t.Run(caller, func(t *testing.T) {
			runtime, agent, issue, comment := reviewObligationFixture(t)
			first := commentDeliverySourceForTest(t, parseUUID(comment))
			dbfx.Task(t, agent, testutil.Cols{"runtime_id": runtime, "issue_id": issue, "status": "completed", "trigger_comment_id": comment,
				"dispatched_at": testutil.Raw("now()"), "completed_at": testutil.Raw("now()"), "delivered_comment_ids": []string{comment},
				"context": map[string]any{"delivered_comment_revisions": map[string]int64{comment: first.Comment.Revision}}})
			barrier := &commentWriteBarrierDB{Pool: testPool, statement: "CommentDeliveryObligationCoverage", entered: make(chan struct{}), release: make(chan struct{})}
			h := New(db.New(barrier), testPool, testHandler.Hub, events.New(), service.NewEmailService(), nil, nil, analytics.NoopClient{}, Config{})
			ctx := context.WithValue(t.Context(), commentWriteRoleKey{}, "writer")
			target, err := testHandler.Queries.GetAgent(t.Context(), parseUUID(agent))
			if err != nil {
				t.Fatal(err)
			}
			issueRow, err := testHandler.Queries.GetIssue(t.Context(), parseUUID(issue))
			if err != nil {
				t.Fatal(err)
			}
			done := make(chan struct{})
			var drainErr error
			var status DispatchStatus
			go func() {
				defer close(done)
				if caller == "drain" {
					drainErr = h.DrainCommentDeliveryObligations(ctx, 50)
				} else {
					status, _, _ = h.resolveCommentTriggerEnqueue(ctx, issueRow, commentAgentTrigger{Agent: target, Source: commentTriggerSourceIssueAssignee}, first)
				}
			}()
			unblock := sync.OnceFunc(func() { close(barrier.release) })
			t.Cleanup(func() { unblock(); <-done })
			select {
			case <-barrier.entered:
			case <-done:
				t.Fatalf("%s finished before reading coverage: status=%s err=%v", caller, status, drainErr)
			}
			dbfx.Exec(t, `UPDATE comment SET revision=revision+1, content='Edited instruction', updated_at=now() WHERE id=$1`, comment)
			edited, err := testHandler.Queries.UpsertCommentDeliveryObligation(t.Context(), commentDeliveryAdmissionForTest(t, db.UpsertCommentDeliveryObligationParams{
				WorkspaceID: parseUUID(testWorkspaceID), CommentID: parseUUID(comment), AgentID: parseUUID(agent),
			}))
			if err != nil || edited.CommentRevision <= first.Comment.Revision {
				t.Fatalf("admit edit: revision=%d err=%v", edited.CommentRevision, err)
			}
			unblock()
			<-done
			if drainErr != nil {
				t.Fatal(drainErr)
			}
			if caller == "producer" && status != DispatchCoalesced {
				t.Errorf("old revision was already delivered: status=%s, want coalesced", status)
			}
			current, err := testHandler.Queries.GetCommentDeliveryObligation(t.Context(), db.GetCommentDeliveryObligationParams{
				WorkspaceID: parseUUID(testWorkspaceID), CommentID: parseUUID(comment), AgentID: parseUUID(agent),
			})
			if err != nil || current.CommentRevision != edited.CommentRevision {
				t.Fatalf("settling the old revision removed the edit: %+v err=%v", current, err)
			}
			if n := dbfx.Count(t, `SELECT count(*) FROM agent_task_queue WHERE issue_id=$1`, issue); n != 1 {
				t.Fatalf("the overtaken attempt started a run: %d tasks, want 1", n)
			}
			if err := testHandler.DrainCommentDeliveryObligations(t.Context(), 50); err != nil {
				t.Fatal(err)
			}
			if !commentCoveredByAnyActiveTask(t, issue, agent, comment) {
				t.Fatal("the edit never started a run")
			}
		})
	}
}
