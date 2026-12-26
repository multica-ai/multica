package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
)

// A recovery run acts for the failed run's human, so it needs that human's
// invoke permission as it stands now, not as it stood at the handoff. The signal
// survives a refusal and is delivered once access is back.
func TestDelegatedRecoveryRequiresCurrentInvokePermission(t *testing.T) {
	for _, pendingRun := range []bool{false, true} {
		t.Run(fmt.Sprintf("pending_coordinator_run=%v", pendingRun), func(t *testing.T) {
			f, svc := seedDelegatedFailureFixture(t)
			fx := testutil.New(f.pool, f.workspaceID, f.userID)
			newOwner := fx.User(t, "New Owner", fmt.Sprintf("recovery-owner-%d@multica.test", time.Now().UnixNano()))
			fx.Member(t, f.workspaceID, newOwner, "member")
			var pendingID pgtype.UUID
			if pendingRun {
				fx.QueryRow(t, `INSERT INTO agent_task_queue
					(agent_id, runtime_id, issue_id, status, priority, originator_user_id, accountable_user_id, originator_source)
					VALUES ($1, $2, $3, 'queued', 0, $4, $4, 'direct_human') RETURNING id`,
					f.coordinator, f.runtimeID, f.issueID, newOwner).Scan(&pendingID)
			}

			// The coordinator now belongs to someone else and is private.
			fx.Exec(t, `UPDATE agent SET owner_id = $2, permission_mode = 'private' WHERE id = $1`, f.coordinator, newOwner)
			failedID := f.failWorker(t, svc, processFailure)

			covered := func() int {
				return fx.Count(t, `SELECT count(*) FROM agent_task_queue t JOIN comment c
					ON c.id = t.trigger_comment_id OR c.id = ANY(t.coalesced_comment_ids)
					WHERE t.agent_id = $1 AND c.source_task_id = $2`, f.coordinator, failedID)
			}
			if n := covered(); n != 0 {
				t.Fatalf("%d coordinator runs took the recovery without invoke permission", n)
			}
			sweepDelegatedFailureRecoveries(t, svc)
			if n := covered(); n != 0 {
				t.Fatalf("the sweep gave the recovery to %d runs without invoke permission", n)
			}

			fx.Exec(t, `UPDATE agent SET owner_id = $2 WHERE id = $1`, f.coordinator, f.userID)
			sweepDelegatedFailureRecoveries(t, svc)
			if n := covered(); n != 1 {
				t.Fatalf("runs carrying the recovery after access returned = %d, want 1", n)
			}
		})
	}
}
