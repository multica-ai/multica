package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/testutil"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const notInvocableNotice = "does not have permission to invoke it"

// addMember adds another workspace member to the fixture.
func (f *delegatedFailureFixture) addMember(t *testing.T) string {
	t.Helper()
	fx := testutil.New(f.pool, f.workspaceID, f.userID)
	id := fx.User(t, "Other Member", fmt.Sprintf("recovery-member-%d@multica.test", time.Now().UnixNano()))
	fx.Member(t, f.workspaceID, id, "member")
	return id
}

// carriers counts coordinator runs that carry the failure's recovery signal.
func (f *delegatedFailureFixture) carriers(t *testing.T, failedID pgtype.UUID) int {
	t.Helper()
	return testutil.New(f.pool, f.workspaceID, f.userID).Count(t, `SELECT count(*) FROM agent_task_queue t JOIN comment c
		ON c.id = t.trigger_comment_id OR c.id = ANY(t.coalesced_comment_ids)
		WHERE t.agent_id = $1 AND c.source_task_id = $2`, f.coordinator, failedID)
}

// A recovery run acts for the failed run's human, so it needs that human's
// invoke permission as it stands now, not as it stood at the handoff. Without it
// recovery ends there: the signal is settled, so it neither mutes the failure
// nor holds up the sweep, and access coming back does not start old work.
func TestDelegatedRecoveryStopsWithoutInvokePermission(t *testing.T) {
	for _, pendingRun := range []bool{false, true} {
		t.Run(fmt.Sprintf("pending_coordinator_run=%v", pendingRun), func(t *testing.T) {
			f, svc := seedDelegatedFailureFixture(t)
			fx := testutil.New(f.pool, f.workspaceID, f.userID)
			newOwner := f.addMember(t)
			if pendingRun {
				fx.Exec(t, `INSERT INTO agent_task_queue
					(agent_id, runtime_id, issue_id, status, priority, originator_user_id, accountable_user_id, originator_source)
					VALUES ($1, $2, $3, 'queued', 0, $4, $4, 'direct_human')`,
					f.coordinator, f.runtimeID, f.issueID, newOwner)
			}

			// The coordinator now belongs to someone else and is private.
			fx.Exec(t, `UPDATE agent SET owner_id = $2, permission_mode = 'private' WHERE id = $1`, f.coordinator, newOwner)
			failedID := f.failWorker(t, svc, processFailure)

			notice := f.requireStopped(t, svc, failedID, notInvocableNotice)
			if alerts := f.alerts(t, failedID); len(alerts) != 1 || alerts[0] != notice {
				t.Fatalf("alerts = %q, want one copy of the notice", alerts)
			}

			fx.Exec(t, `UPDATE agent SET owner_id = $2 WHERE id = $1`, f.coordinator, f.userID)
			sweepDelegatedFailureRecoveries(t, svc)
			if n := f.carriers(t, failedID); n != 0 {
				t.Fatalf("%d coordinator runs took the recovery after it stopped", n)
			}
		})
	}
}

// A chain nobody authorized has no permission to withdraw, so it stops only when
// the coordinator is closed to automation and to whoever answers for the work.
func TestDelegatedRecoveryWithoutAuthorizer(t *testing.T) {
	for _, tc := range []struct {
		name        string
		accountable bool // someone answers for the work
		left        bool // and has left the workspace since
		ownsAgent   bool // and owns the coordinator
		public      bool // the coordinator is open to the workspace
		wantStop    bool
	}{
		{name: "accountable_may_invoke_private_coordinator", accountable: true, ownsAgent: true},
		{name: "accountable_may_not_invoke_private_coordinator", accountable: true, wantStop: true},
		{name: "accountable_left_workspace_coordinator", accountable: true, left: true, public: true},
		{name: "nobody_on_record"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, svc := seedDelegatedFailureFixture(t)
			fx := testutil.New(f.pool, f.workspaceID, f.userID)
			accountable, owner := f.addMember(t), f.userID
			if tc.ownsAgent {
				owner = accountable
			}
			mode := "private"
			if tc.public {
				mode = "public_to"
				fx.Insert(t, "agent_invocation_target", testutil.Cols{"agent_id": f.coordinator, "target_type": "workspace", "target_id": f.workspaceID})
			}
			fx.Exec(t, `UPDATE agent SET owner_id = $2, permission_mode = $3 WHERE id = $1`, f.coordinator, owner, mode)
			if tc.left {
				fx.Exec(t, `DELETE FROM member WHERE workspace_id = $1 AND user_id = $2`, f.workspaceID, accountable)
			}

			failedID := f.insertFailure(t, processFailure)
			var answers any
			if tc.accountable {
				answers = accountable
			}
			fx.Exec(t, `UPDATE agent_task_queue SET originator_user_id = NULL, accountable_user_id = $3 WHERE id IN ($1, $2)`,
				failedID, f.sourceTask, answers)
			if err := f.recover(t, svc, failedID); err != nil {
				t.Fatal(err)
			}

			if tc.wantStop {
				f.requireStopped(t, svc, failedID, notInvocableNotice)
				return
			}
			f.requireWoken(t, failedID)
		})
	}
}

type memberErrorDB struct {
	db.DBTX
	err error
}

func (d memberErrorDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if strings.Contains(sql, "-- name: GetMemberByUserAndWorkspace ") {
		return recoveryCatalogErrorRow{d.err}
	}
	return d.DBTX.QueryRow(ctx, sql, args...)
}

// Failing to read a permission says nothing about it: the signal waits for the
// next sweep instead of ending recovery for good.
func TestDelegatedRecoveryKeepsSignalWhenInvokeCheckFails(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	failedID := f.insertFailure(t, processFailure)
	queries, wantErr := svc.Queries, errors.New("member lookup unavailable")
	svc.Queries = db.New(memberErrorDB{DBTX: f.pool, err: wantErr})
	if err := f.recover(t, svc, failedID); !errors.Is(err, wantErr) {
		t.Fatalf("recovery hook error = %v, want %v", err, wantErr)
	}
	if active, err := queries.TaskHasActiveDelegatedRecovery(t.Context(), failedID); err != nil || !active {
		t.Fatalf("signal pending = %v, %v; want it kept for a retry", active, err)
	}
	if notices := f.stopNotices(t, failedID); len(notices) != 0 {
		t.Fatalf("stop notices = %q, want none", notices)
	}

	svc.Queries = queries
	sweepDelegatedFailureRecoveries(t, svc)
	f.requireWoken(t, failedID)
}
