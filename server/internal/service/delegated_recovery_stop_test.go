package service

import (
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

const (
	quotaFailure    = string(taskfailure.ReasonAgentProviderQuotaLimit)
	authFailure     = string(taskfailure.ReasonAgentProviderAuthOrAccess)
	capacityFailure = string(taskfailure.ReasonAgentProviderCapacityOrRateLimit)
	processFailure  = string(taskfailure.ReasonAgentProcessFailure)
)

// insertFailure adds a terminal worker failure delegated by f.sourceTask.
func (f *delegatedFailureFixture) insertFailure(t *testing.T, reason string) pgtype.UUID {
	t.Helper()
	id := f.insertWorkerTask(t, "failed", "comment", 1, 2)
	if _, err := f.pool.Exec(t.Context(), `UPDATE agent_task_queue SET failure_reason = $2, completed_at = now() WHERE id = $1`, id, reason); err != nil {
		t.Fatalf("stamp failure: %v", err)
	}
	return id
}

// failWorker fails one delegated run and runs the production recovery hook.
func (f *delegatedFailureFixture) failWorker(t *testing.T, svc *TaskService, reason string) pgtype.UUID {
	t.Helper()
	id := f.insertFailure(t, reason)
	if err := f.recover(t, svc, id); err != nil {
		t.Fatalf("recovery hook: %v", err)
	}
	return id
}

// recover runs the production recovery hook for an inserted failure.
func (f *delegatedFailureFixture) recover(t *testing.T, svc *TaskService, failedID pgtype.UUID) error {
	t.Helper()
	failed, err := db.New(f.pool).GetAgentTask(t.Context(), failedID)
	if err != nil {
		t.Fatalf("load failed task: %v", err)
	}
	handled, err := svc.recoverDelegatedTaskFailure(t.Context(), failed)
	if !handled {
		t.Fatalf("recovery hook did not handle the failure: %v", err)
	}
	return err
}

// requireWoken asserts the failure woke the coordinator once, then finishes
// that recovery run and makes it the source of the next delegation.
func (f *delegatedFailureFixture) requireWoken(t *testing.T, failedID pgtype.UUID) {
	t.Helper()
	if n := f.recoveryTasks(t, failedID); n != 1 {
		t.Fatalf("recovery tasks = %d, want the coordinator woken once", n)
	}
	if notices := f.stopNotices(t, failedID); len(notices) != 0 {
		t.Fatalf("unexpected stop notices %q", notices)
	}
	if err := f.pool.QueryRow(t.Context(), `
		UPDATE agent_task_queue
		SET status = 'completed', completed_at = now(), delivered_comment_ids = ARRAY[trigger_comment_id]
		WHERE trigger_evidence_kind = 'delegated_failure' AND trigger_evidence_ref_id = $1
		RETURNING id::text`, failedID).Scan(&f.sourceTask); err != nil {
		t.Fatalf("complete recovery run: %v", err)
	}
}

// stopNotices returns the visible notices on the coordinator's issue. Recovery
// signals themselves (progress_update) are hidden by every client.
func (f *delegatedFailureFixture) stopNotices(t *testing.T, failedID pgtype.UUID) []string {
	t.Helper()
	return f.texts(t, `SELECT content FROM comment
		WHERE issue_id = $1 AND source_task_id = $2 AND author_type = 'system' AND type = 'system'`, f.issueID, failedID)
}

func (f *delegatedFailureFixture) alerts(t *testing.T, failedID pgtype.UUID) []string {
	t.Helper()
	return f.texts(t, `SELECT body FROM inbox_item
		WHERE issue_id = $1 AND recipient_id = $2 AND type = 'task_failed' AND severity = 'action_required'
		  AND details->>'failed_task_id' = $3`, f.issueID, f.userID, util.UUIDToString(failedID))
}

func (f *delegatedFailureFixture) texts(t *testing.T, sql string, args ...any) []string {
	t.Helper()
	rows, err := f.pool.Query(t.Context(), sql, args...)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// requireStopped asserts the coordinator was not woken, the signal is settled
// (so the inbox treats the failure as unrecovered) and one notice says why.
func (f *delegatedFailureFixture) requireStopped(t *testing.T, svc *TaskService, failedID pgtype.UUID, want string) string {
	t.Helper()
	if n := f.recoveryTasks(t, failedID); n != 0 {
		t.Fatalf("recovery tasks = %d, want none after the stop", n)
	}
	if active, err := svc.Queries.TaskHasActiveDelegatedRecovery(t.Context(), failedID); err != nil || active {
		t.Fatalf("failure still counts as being recovered: %v, %v", active, err)
	}
	notices := f.stopNotices(t, failedID)
	if len(notices) != 1 || !strings.Contains(notices[0], want) {
		t.Fatalf("stop notices = %q, want one containing %q", notices, want)
	}
	// Clients show a recovery signal again once anything replies to it.
	if exposed := f.texts(t, `SELECT DISTINCT signal.content FROM comment signal
		JOIN comment reply ON reply.parent_id = signal.id
		WHERE signal.issue_id = $1 AND signal.author_type = 'system' AND signal.type = 'progress_update'`, f.issueID); len(exposed) != 0 {
		t.Fatalf("hidden recovery signals exposed by replies: %q", exposed)
	}
	return notices[0]
}

func TestDelegatedRecoveryStopsOnSecondFailureAfterProviderRefusal(t *testing.T) {
	for _, reason := range []string{quotaFailure, authFailure} {
		t.Run(reason, func(t *testing.T) {
			f, svc := seedDelegatedFailureFixture(t)
			original := f.sourceTask
			// The first refusal still reaches the coordinator, which may pick
			// another member.
			f.requireWoken(t, f.failWorker(t, svc, reason))

			failedID := f.failWorker(t, svc, reason)
			notice := f.requireStopped(t, svc, failedID, "quota or access")

			// The failed run lives on a child issue: the notice names it, and the
			// accountable human is alerted on the coordinator's issue.
			var prefix string
			if err := f.pool.QueryRow(t.Context(), `SELECT issue_prefix FROM workspace WHERE id = $1`, f.workspaceID).Scan(&prefix); err != nil {
				t.Fatal(err)
			}
			if ident := IssueIdentifier(prefix, 2); !strings.Contains(notice, "run on "+ident) {
				t.Fatalf("notice %q does not name child issue %s", notice, ident)
			}
			if alerts := f.alerts(t, failedID); len(alerts) != 1 || alerts[0] != notice {
				t.Fatalf("alerts = %q, want one copy of the notice", alerts)
			}

			// A new request on the same issue starts over.
			f.sourceTask = original
			f.requireWoken(t, f.failWorker(t, svc, reason))
		})
	}
}

func TestDelegatedRecoveryStopsOnThirdFailure(t *testing.T) {
	for _, reason := range []string{capacityFailure, processFailure} {
		t.Run(reason, func(t *testing.T) {
			f, svc := seedDelegatedFailureFixture(t)
			f.requireWoken(t, f.failWorker(t, svc, reason))
			f.requireWoken(t, f.failWorker(t, svc, reason))
			f.requireStopped(t, svc, f.failWorker(t, svc, reason), "failed 3 times")
		})
	}
}

// Later rounds are triggered by the previous hidden signal. The notice must land
// in the discussion that started the work, or at the top level when the
// coordinator was assigned directly, including behind signals an older server
// nested under each other.
func TestDelegatedRecoveryStopNoticeStaysInOriginalDiscussion(t *testing.T) {
	for _, tc := range []struct {
		name             string
		assigned, nested bool
	}{
		{name: "comment"},
		{name: "direct_assignment", assigned: true},
		{name: "nested_legacy_signals", nested: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, svc := seedDelegatedFailureFixture(t)
			want := f.sourceTrigger
			if tc.assigned {
				want = ""
				if _, err := f.pool.Exec(t.Context(), `UPDATE agent_task_queue SET trigger_comment_id = NULL WHERE id = $1`, f.sourceTask); err != nil {
					t.Fatal(err)
				}
			}
			firstID := f.failWorker(t, svc, processFailure)
			f.requireWoken(t, firstID)
			secondID := f.failWorker(t, svc, processFailure)
			f.requireWoken(t, secondID)
			if tc.nested {
				if _, err := f.pool.Exec(t.Context(), `
					UPDATE comment SET parent_id = (SELECT id FROM comment WHERE source_task_id = $2 AND type = 'progress_update')
					WHERE source_task_id = $1 AND type = 'progress_update'`, secondID, firstID); err != nil {
					t.Fatal(err)
				}
			}
			lastID := f.failWorker(t, svc, processFailure)
			if notices := f.stopNotices(t, lastID); len(notices) != 1 {
				t.Fatalf("stop notices = %q, want one", notices)
			}
			parents := f.texts(t, `SELECT COALESCE(parent_id::text, '') FROM comment
				WHERE issue_id = $1 AND source_task_id = $2 AND author_type = 'system' ORDER BY type`, f.issueID, lastID)
			if len(parents) != 2 || parents[0] != want || parents[1] != want {
				t.Fatalf("signal and notice parents = %q, want both %q", parents, want)
			}
		})
	}
}

// The coordinator gets its one wakeup for a refusal even when an unrelated
// failure came first.
func TestDelegatedRecoveryWakesOnFirstRefusalAfterOtherFailure(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	f.requireWoken(t, f.failWorker(t, svc, processFailure))
	f.requireWoken(t, f.failWorker(t, svc, quotaFailure))
	f.requireStopped(t, svc, f.failWorker(t, svc, processFailure), "quota or access")
}

func TestDelegatedRecoveryCountsEachWorkerAcrossTheChain(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	first, firstIssue := f.worker, f.workerIssue
	var second string
	if err := f.pool.QueryRow(t.Context(), `
		INSERT INTO agent (workspace_id, name, runtime_mode, runtime_config, runtime_id, visibility,
			max_concurrent_tasks, owner_id, instructions, custom_env, custom_args)
		VALUES ($1, 'second-worker', 'cloud', '{}'::jsonb, $2, 'workspace', 1, $3, '', '{}'::jsonb, '[]'::jsonb)
		RETURNING id`, f.workspaceID, f.runtimeID, f.userID).Scan(&second); err != nil {
		t.Fatal(err)
	}

	f.requireWoken(t, f.failWorker(t, svc, quotaFailure))
	// Another worker, and the same worker on another issue, each count afresh.
	f.worker = second
	f.requireWoken(t, f.failWorker(t, svc, quotaFailure))
	f.worker, f.workerIssue = first, f.issueID
	f.requireWoken(t, f.failWorker(t, svc, quotaFailure))
	// Alternating between workers does not reset the first one.
	f.workerIssue = firstIssue
	f.requireStopped(t, svc, f.failWorker(t, svc, quotaFailure), "quota or access")
}

// On the coordinator's own issue the task:failed event that follows the hook
// alerts subscribers, so the stop must not add a second alert.
func TestDelegatedRecoveryStopOnSameIssueLeavesAlertToFailureEvent(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	f.workerIssue = f.issueID
	f.requireWoken(t, f.failWorker(t, svc, quotaFailure))
	failedID := f.failWorker(t, svc, quotaFailure)
	f.requireStopped(t, svc, failedID, "quota or access")
	if alerts := f.alerts(t, failedID); len(alerts) != 0 {
		t.Fatalf("alerts = %q, want none besides the failure event", alerts)
	}
}

// A signal left pending by an older server (or a crash) already muted its
// failure event, so stopping it later must post the notice and send the alert,
// once, however many callers replay it.
func TestDelegatedRecoveryStopsPendingSignalWithNoticeAndAlert(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := t.Context()
	f.workerIssue = f.issueID
	f.requireWoken(t, f.failWorker(t, svc, quotaFailure))
	failedID := f.insertFailure(t, quotaFailure)
	target, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, failedID)
	if err != nil || target == nil || !created {
		t.Fatalf("seed pending signal: created=%v err=%v", created, err)
	}
	if !f.pending(t, svc, target.comment.ID) {
		t.Fatal("the sweeper does not select the pending signal")
	}

	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if err := svc.DispatchDelegatedFailureRecoveryComment(ctx, target.comment, pgtype.UUID{}); err != nil {
				t.Errorf("dispatch: %v", err)
			}
		})
	}
	wg.Wait()
	if f.pending(t, svc, target.comment.ID) {
		t.Fatal("the stopped signal is still selected by the sweeper")
	}

	notice := f.requireStopped(t, svc, failedID, "quota or access")
	if alerts := f.alerts(t, failedID); len(alerts) != 1 || alerts[0] != notice {
		t.Fatalf("alerts = %q, want one copy of the notice", alerts)
	}
}

// An older daemon reports Claude's hourly limit as a catchall. The server
// relabels it, so the second refusal already ends the loop.
func TestFailTaskHourlySubscriptionLimitStopsRecoveryLoop(t *testing.T) {
	const raw = "claude exited with error: exit status 1\nYou've hit your 5-hour limit · resets 2pm (UTC)"
	for _, reported := range []string{"", string(taskfailure.ReasonAgentUnknown), processFailure} {
		t.Run("reported_"+reported, func(t *testing.T) {
			f, svc := seedDelegatedFailureFixture(t)
			fail := func() pgtype.UUID {
				id := f.insertWorkerTask(t, "running", "comment", 1, 2)
				failed, err := svc.FailTask(t.Context(), id, raw, "", "", "", reported, false, "", "")
				if err != nil {
					t.Fatal(err)
				}
				if failed.FailureReason.String != quotaFailure {
					t.Fatalf("failure reason = %q, want %q", failed.FailureReason.String, quotaFailure)
				}
				return id
			}
			f.requireWoken(t, fail())
			f.requireStopped(t, svc, fail(), "quota or access")
		})
	}
}
