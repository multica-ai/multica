package service

import (
	"context"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// cancelAfterWriteDB cancels the caller's context once the named write's row
// has been read, standing in for a sweep round whose deadline expires right
// after the recovery write commits.
type cancelAfterWriteDB struct {
	db.DBTX
	query  string
	cancel context.CancelFunc
}

func (d cancelAfterWriteDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	row := d.DBTX.QueryRow(ctx, sql, args...)
	if strings.HasPrefix(sql, "-- name: "+d.query+" ") {
		return cancelAfterScanRow{Row: row, cancel: d.cancel}
	}
	return row
}

type cancelAfterScanRow struct {
	pgx.Row
	cancel context.CancelFunc
}

func (r cancelAfterScanRow) Scan(dest ...any) error {
	err := r.Row.Scan(dest...)
	r.cancel()
	return err
}

func TestDelegatedFailureRecoveryPublishesAfterRoundDeadline(t *testing.T) {
	cases := []struct {
		name, query, event string
		pendingCoordinator bool
	}{
		{name: "enqueued", query: "CreateAgentTask", event: protocol.EventTaskQueued},
		{name: "merged", query: "MergeDelegatedFailureCommentIntoPendingTask", event: protocol.EventTaskCoalesced, pendingCoordinator: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, seedSvc := seedDelegatedFailureFixture(t)
			if tc.pendingCoordinator {
				if _, err := f.pool.Exec(context.Background(), `
					INSERT INTO agent_task_queue (
						agent_id, runtime_id, issue_id, status, priority,
						originator_user_id, accountable_user_id, originator_source,
						trigger_evidence_kind, trigger_evidence_ref_id, trigger_comment_id
					)
					VALUES ($1, $2, $3, 'queued', 0, $4, $4, 'direct_human', 'issue_assignment', $3, $5)`,
					f.coordinator, f.runtimeID, f.issueID, f.userID, f.sourceTrigger); err != nil {
					t.Fatalf("seed pending coordinator task: %v", err)
				}
			}
			failedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)
			target, created, err := seedSvc.ensureDelegatedFailureRecoveryComment(context.Background(), failedID)
			if err != nil || target == nil || !created {
				t.Fatalf("seed recovery: created=%v err=%v", created, err)
			}

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			bus := events.New()
			var published []events.Event
			bus.Subscribe(tc.event, func(e events.Event) { published = append(published, e) })
			svc := NewTaskService(db.New(cancelAfterWriteDB{DBTX: f.pool, query: tc.query, cancel: cancel}), f.pool, nil, bus)

			outcome, err := svc.dispatchDelegatedFailureRecovery(ctx, target, pgtype.UUID{})
			if err != nil || outcome != delegatedFailureRecoveryReplayed {
				t.Fatalf("dispatch = %v, %v; want replayed", outcome, err)
			}
			if ctx.Err() == nil {
				t.Fatalf("%s did not run; the round deadline was never simulated", tc.query)
			}
			if len(published) != 1 || published[0].WorkspaceID != util.UUIDToString(target.issue.WorkspaceID) {
				t.Fatalf("%s events after the round deadline = %+v, want one in workspace %s", tc.event, published, f.workspaceID)
			}
		})
	}
}
