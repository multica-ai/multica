package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/multica-ai/multica/server/internal/attribution"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/issuestatus"
	dbfx "github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestPendingDelegatedFailureSweepDoesNotStarveOtherWorkspaces(t *testing.T) {
	ctx := context.Background()
	var paused []pgtype.UUID
	for _, status := range []string{issuestatus.Cancelled, issuestatus.Backlog} {
		f, svc := seedDelegatedFailureFixture(t)
		fx := dbfx.New(f.pool, f.workspaceID, f.userID)
		if err := issuestatus.Ensure(ctx, svc.Queries, util.MustParseUUID(f.workspaceID)); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 50; i++ {
			failedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)
			target, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, failedID)
			if err != nil || target == nil || !created {
				t.Fatalf("seed interrupted recovery: created=%v err=%v", created, err)
			}
			paused = append(paused, target.comment.ID)
		}
		fx.Exec(t, `UPDATE issue SET status = $2 WHERE id = $1`, f.issueID, status)
	}
	// The 101st signal is newer and belongs to a different, executable workspace.
	f, svc := seedDelegatedFailureFixture(t)
	failedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)
	target, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, failedID)
	if err != nil || target == nil || !created {
		t.Fatalf("seed executable recovery: created=%v err=%v", created, err)
	}
	sweepDelegatedFailureRecoveries(t, svc)
	if covered, err := svc.Queries.HasTaskCoveringDelegatedFailureComment(ctx, db.HasTaskCoveringDelegatedFailureCommentParams{
		IssueID: target.issue.ID, AgentID: target.agent.ID, CommentID: target.comment.ID,
	}); err != nil || !covered {
		t.Fatalf("recovery behind 100 paused signals has a task = %v, %v; want true", covered, err)
	}
	sweepDelegatedFailureRecoveries(t, svc)
	if n := f.recoveryTasks(t, failedID); n != 1 {
		t.Fatalf("recovery tasks after repeat sweep = %d, want 1 without a duplicate dispatch", n)
	}
	for _, id := range paused {
		if f.settled(t, id) {
			t.Fatal("pausing an issue must not settle its undelivered recovery")
		}
	}
}

func TestDelegatedFailureRecoveryStatusEligibility(t *testing.T) {
	for _, seeded := range []bool{true, false} {
		name := "seeded_catalog"
		if !seeded {
			name = "missing_builtin_catalog"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			f, svc := seedDelegatedFailureFixture(t)
			fx := dbfx.New(f.pool, f.workspaceID, f.userID)
			if seeded {
				if err := issuestatus.Ensure(ctx, svc.Queries, util.MustParseUUID(f.workspaceID)); err != nil {
					t.Fatal(err)
				}
			}
			failedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)
			target, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, failedID)
			if err != nil || target == nil || !created {
				t.Fatalf("seed recovery: created=%v err=%v", created, err)
			}
			cases := []struct {
				status, category              string
				allowed, archived, unresolved bool
			}{
				{status: "backlog"},
				{status: "todo", allowed: true},
				{status: "in_progress", allowed: true},
				{status: "in_review", allowed: true},
				{status: "blocked", allowed: true},
				{status: "done"},
				{status: "cancelled"},
				{status: "missing_recovery_status", unresolved: true},
				{status: "custom_unstarted", category: "unstarted", allowed: true},
				{status: "custom_started", category: "started", allowed: true},
				{status: "custom_done", category: "done"},
				{status: "custom_closed", category: "closed"},
				{status: "archived_done", category: "done", archived: true},
				{status: "archived_open", category: "started", allowed: true, archived: true},
			}
			for _, tc := range cases {
				t.Run(tc.status, func(t *testing.T) {
					if tc.category != "" {
						cols := dbfx.Cols{"workspace_id": f.workspaceID, "key": tc.status, "name": tc.status,
							"category": tc.category, "color": "#22c55e", "position": 1}
						if tc.archived {
							cols["archived_at"] = dbfx.Raw("now()")
						}
						fx.Insert(t, "issue_status", cols)
					}
					fx.Exec(t, `UPDATE issue SET status = $2 WHERE id = $1`, f.issueID, tc.status)
					pending, err := svc.Queries.ListPendingDelegatedFailureRecoveries(ctx, 100)
					if err != nil {
						t.Fatal(err)
					}
					included := false
					for _, comment := range pending {
						included = included || comment.ID == target.comment.ID
					}
					if included != tc.allowed {
						t.Errorf("SQL selected recovery = %v, want %v", included, tc.allowed)
					}
					loaded, err := loadDelegatedFailureRecoveryTarget(ctx, svc.Queries, target.failed)
					if err != nil || loaded == nil {
						t.Fatalf("lifecycle must not prevent loading the signal target: %v", err)
					}
					allowed, err := canDispatchDelegatedFailureRecovery(ctx, svc.Queries, loaded.issue)
					if (err != nil) != tc.unresolved {
						t.Errorf("Go eligibility error = %v, want unresolved=%v", err, tc.unresolved)
					}
					if allowed != tc.allowed {
						t.Errorf("Go allowed recovery = %v, want %v", allowed, tc.allowed)
					}
				})
			}
		})
	}
}

func TestDelegatedFailureRecoveryRechecksStatusAndResumes(t *testing.T) {
	for _, status := range []string{"backlog", "cancelled", "done", "recovery_closed"} {
		t.Run(status, func(t *testing.T) {
			ctx := context.Background()
			f, svc := seedDelegatedFailureFixture(t)
			fx := dbfx.New(f.pool, f.workspaceID, f.userID)
			if status == "recovery_closed" {
				fx.Insert(t, "issue_status", dbfx.Cols{"workspace_id": f.workspaceID, "key": status,
					"name": "Closed", "category": "closed", "color": "#22c55e", "position": 1})
			}
			failedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)
			target, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, failedID)
			if err != nil || target == nil || !created {
				t.Fatalf("seed recovery: created=%v err=%v", created, err)
			}
			if !f.pending(t, svc, target.comment.ID) {
				t.Fatal("initial candidates do not include this recovery")
			}
			// Change the issue after selection, before the same dispatch entry
			// point used by the sweeper and completion reconciliation runs.
			fx.Exec(t, `UPDATE issue SET status = $2 WHERE id = $1`, f.issueID, status)
			if err := svc.DispatchDelegatedFailureRecoveryComment(ctx, target.comment, pgtype.UUID{}); err != nil {
				t.Fatal(err)
			}
			if count := f.recoveryTasks(t, failedID); count != 0 || f.settled(t, target.comment.ID) {
				t.Fatalf("paused recovery: tasks=%d; want no task or permanent receipt", count)
			}
			fx.Exec(t, `UPDATE issue SET status = 'todo' WHERE id = $1`, f.issueID)
			for _, phase := range []string{"reopened recovery", "repeat sweep"} {
				sweepDelegatedFailureRecoveries(t, svc)
				if count := f.recoveryTasks(t, failedID); count != 1 {
					t.Fatalf("%s: recovery tasks = %d, want one replay and no duplicate", phase, count)
				}
			}
		})
	}
}

type recoveryCatalogErrorDB struct {
	db.DBTX
	err error
}

func (d recoveryCatalogErrorDB) QueryRow(ctx context.Context, sql string, args ...any) pgx.Row {
	if strings.Contains(sql, "FROM issue_status") {
		return recoveryCatalogErrorRow{d.err}
	}
	return d.DBTX.QueryRow(ctx, sql, args...)
}

type recoveryCatalogErrorRow struct{ err error }

func (r recoveryCatalogErrorRow) Scan(...any) error { return r.err }

func TestDelegatedFailureRecoveryPreservesSignalWhenStatusUnavailable(t *testing.T) {
	for _, readError := range []bool{false, true} {
		name := "missing_catalog_entry"
		if readError {
			name = "catalog_read_error"
		}
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			f, svc := seedDelegatedFailureFixture(t)
			fx := dbfx.New(f.pool, f.workspaceID, f.userID)
			const status = "recovery_custom_status"
			createStatus := func() {
				fx.Insert(t, "issue_status", dbfx.Cols{"workspace_id": f.workspaceID, "key": status,
					"name": "Active", "category": "started", "color": "#22c55e", "position": 1})
			}
			fx.Exec(t, `UPDATE issue SET status = $2 WHERE id = $1`, f.issueID, status)
			failedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)
			queries := svc.Queries
			failed, err := queries.GetAgentTask(ctx, failedID)
			if err != nil {
				t.Fatal(err)
			}
			wantErr := error(pgx.ErrNoRows)
			if readError {
				createStatus()
				wantErr = errors.New("catalog temporarily unavailable")
				svc.Queries = db.New(recoveryCatalogErrorDB{DBTX: f.pool, err: wantErr})
			}
			// This post-terminal hook runs only once. A failure to read lifecycle
			// must pause dispatch without losing the durable obligation to retry.
			if handled, err := svc.recoverDelegatedTaskFailure(ctx, failed); !handled || !errors.Is(err, wantErr) {
				t.Errorf("initial recovery: handled=%v err=%v; want handled and %v", handled, err, wantErr)
			}
			comment, err := queries.GetDelegatedFailureRecoveryComment(ctx, db.GetDelegatedFailureRecoveryCommentParams{
				IssueID: util.MustParseUUID(f.issueID), WorkspaceID: util.MustParseUUID(f.workspaceID), SourceTaskID: failedID,
			})
			if err != nil {
				t.Fatalf("recovery signal must survive status resolution failure: %v", err)
			}
			var count int
			if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue
				WHERE trigger_evidence_kind = 'delegated_failure' AND trigger_evidence_ref_id = $1`, failedID).Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count != 0 || f.settled(t, comment.ID) {
				t.Fatalf("unresolved recovery: tasks=%d; want no dispatch or permanent receipt", count)
			}
			if !readError {
				pending, err := queries.ListPendingDelegatedFailureRecoveries(ctx, 100)
				if err != nil {
					t.Fatal(err)
				}
				for _, candidate := range pending {
					if candidate.ID == comment.ID {
						t.Fatal("unresolved signal occupies the batch")
					}
				}
				if _, err := svc.RecoverPendingDelegatedFailures(ctx, 100); err != nil {
					t.Fatalf("sweep with unresolved signal: %v", err)
				}
				createStatus()
			}
			// Packages share DATABASE_URL in CI. Keep another workspace's
			// signal pending to exercise the global sweep without assuming
			// this fixture is its only candidate.
			other, otherSvc := seedDelegatedFailureFixture(t)
			otherFailedID := other.insertWorkerTask(t, "failed", "comment", 1, 2)
			if target, created, err := otherSvc.ensureDelegatedFailureRecoveryComment(ctx, otherFailedID); err != nil || target == nil || !created {
				t.Fatalf("seed unrelated recovery signal: created=%v err=%v", created, err)
			}
			svc.Queries = queries
			for _, phase := range []string{"catalog repaired", "repeat sweep"} {
				result, err := svc.RecoverPendingDelegatedFailures(ctx, 100)
				if err != nil {
					t.Fatalf("%s: %+v, %v", phase, result, err)
				}
				// Sweep totals include other workspaces. Each signal must have
				// exactly one recovery task, including after the second sweep.
				for _, sourceID := range []pgtype.UUID{failedID, otherFailedID} {
					fx.QueryRow(t, `SELECT count(*) FROM agent_task_queue
						WHERE trigger_evidence_kind = 'delegated_failure' AND trigger_evidence_ref_id = $1`, sourceID).Scan(&count)
					if count != 1 {
						t.Fatalf("%s: source %s has %d recovery tasks; want one replay without repeating the failure hook",
							phase, util.UUIDToString(sourceID), count)
					}
				}
			}
		})
	}
}

type delegatedFailureFixture struct {
	pool          *pgxpool.Pool
	workspaceID   string
	userID        string
	issueID       string
	workerIssue   string
	runtimeID     string
	coordinator   string
	worker        string
	sourceTrigger string
	sourceTask    string
}

func seedDelegatedFailureFixture(t *testing.T) (*delegatedFailureFixture, *TaskService) {
	t.Helper()
	return seedDelegatedFailureFixtureIn(t, newResolveOriginatorPool(t))
}

func seedDelegatedFailureFixtureIn(t *testing.T, pool *pgxpool.Pool) (*delegatedFailureFixture, *TaskService) {
	t.Helper()
	ctx := context.Background()
	workspaceID, userID, coordinatorID, issueID := seedAttributionFixture(t, pool)
	if _, err := pool.Exec(ctx, `UPDATE issue SET status = 'in_progress' WHERE id = $1`, issueID); err != nil {
		t.Fatalf("activate source issue: %v", err)
	}

	var runtimeID string
	if err := pool.QueryRow(ctx, `SELECT runtime_id::text FROM agent WHERE id = $1`, coordinatorID).Scan(&runtimeID); err != nil {
		t.Fatalf("load runtime: %v", err)
	}
	var workerID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO agent (
			workspace_id, name, runtime_mode, runtime_config, runtime_id, visibility,
			max_concurrent_tasks, owner_id, instructions, custom_env, custom_args
		)
		VALUES ($1, 'delegated-worker', 'cloud', '{}'::jsonb, $2, 'workspace', 1, $3, '', '{}'::jsonb, '[]'::jsonb)
		RETURNING id`, workspaceID, runtimeID, userID).Scan(&workerID); err != nil {
		t.Fatalf("seed worker: %v", err)
	}
	var workerIssueID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO issue (
			workspace_id, title, creator_type, creator_id, assignee_type, assignee_id,
			priority, parent_issue_id, number
		)
		VALUES ($1, 'delegated worker issue', 'member', $2, 'agent', $3, 'medium', $4, 2)
		RETURNING id`, workspaceID, userID, workerID, issueID).Scan(&workerIssueID); err != nil {
		t.Fatalf("seed worker issue: %v", err)
	}

	var sourceTriggerID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO comment (workspace_id, issue_id, author_type, author_id, content)
		VALUES ($1, $2, 'member', $3, 'coordinate delegated work')
		RETURNING id`, workspaceID, issueID, userID).Scan(&sourceTriggerID); err != nil {
		t.Fatalf("seed source trigger comment: %v", err)
	}

	var sourceTaskID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority,
			trigger_comment_id, originator_user_id, accountable_user_id, originator_source
		)
		VALUES ($1, $2, $3, 'completed', 0, $4, $5, $5, 'direct_human')
		RETURNING id`, coordinatorID, runtimeID, issueID, sourceTriggerID, userID).Scan(&sourceTaskID); err != nil {
		t.Fatalf("seed source task: %v", err)
	}

	return &delegatedFailureFixture{
		pool:          pool,
		workspaceID:   workspaceID,
		userID:        userID,
		issueID:       issueID,
		workerIssue:   workerIssueID,
		runtimeID:     runtimeID,
		coordinator:   coordinatorID,
		worker:        workerID,
		sourceTrigger: sourceTriggerID,
		sourceTask:    sourceTaskID,
	}, NewTaskService(db.New(pool), pool, nil, events.New())
}

func (f *delegatedFailureFixture) insertWorkerTask(t *testing.T, status, evidenceKind string, attempt, maxAttempts int32) pgtype.UUID {
	t.Helper()
	return f.insertWorkerTaskOnIssue(t, f.workerIssue, status, evidenceKind, attempt, maxAttempts)
}

// insertWorkerTaskOnIssue places the failing run on issueID. The default
// helper uses a different issue than the source run, which is the cross-issue
// delegation chain; a leader failure that must be refused as a hierarchy
// inversion has to sit on the SAME issue as its source (test cases that need
// that pass f.issueID).
func (f *delegatedFailureFixture) insertWorkerTaskOnIssue(t *testing.T, issueID, status, evidenceKind string, attempt, maxAttempts int32) pgtype.UUID {
	t.Helper()
	var taskID pgtype.UUID
	if err := f.pool.QueryRow(context.Background(), `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority, attempt, max_attempts,
			originator_user_id, accountable_user_id, originator_source,
			delegated_from_task_id, trigger_evidence_kind
		)
		VALUES ($1, $2, $3, $4, 0, $5, $6, $7, $7, 'delegation', $8, NULLIF($9, ''))
		RETURNING id`, f.worker, f.runtimeID, issueID, status, attempt, maxAttempts, f.userID, f.sourceTask, evidenceKind).Scan(&taskID); err != nil {
		t.Fatalf("seed worker task: %v", err)
	}
	return taskID
}

// The recovery sweep is not workspace-scoped, and packages share DATABASE_URL
// in CI, so its totals can include another test's signal. Tests run it through
// sweepDelegatedFailureRecoveries and assert on their own rows with the
// helpers below.
func sweepDelegatedFailureRecoveries(t *testing.T, svc *TaskService) {
	t.Helper()
	if result, err := svc.RecoverPendingDelegatedFailures(context.Background(), 100); err != nil {
		t.Fatalf("recovery sweep = %+v, %v", result, err)
	}
}

func (f *delegatedFailureFixture) recoveryTasks(t *testing.T, failedID pgtype.UUID) int {
	t.Helper()
	var n int
	if err := f.pool.QueryRow(context.Background(), `
		SELECT count(*) FROM agent_task_queue
		WHERE trigger_evidence_kind = 'delegated_failure' AND trigger_evidence_ref_id = $1`, failedID).Scan(&n); err != nil {
		t.Fatalf("count recovery tasks: %v", err)
	}
	return n
}

func (f *delegatedFailureFixture) pending(t *testing.T, svc *TaskService, commentID pgtype.UUID) bool {
	t.Helper()
	pending, err := svc.Queries.ListPendingDelegatedFailureRecoveries(context.Background(), 1000)
	if err != nil {
		t.Fatalf("list pending recoveries: %v", err)
	}
	for _, comment := range pending {
		if comment.ID == commentID {
			return true
		}
	}
	return false
}

func TestFailTaskFinalDelegatedFailureWakesCoordinatorOnce(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	failedID := f.insertWorkerTask(t, "running", "comment", 1, 2)
	secret := "sk-" + strings.Repeat("a", 24)

	failed, err := svc.FailTask(ctx, failedID, "upstream capacity exhausted "+secret, "", "", "", "agent_error.process_failure", false, "", "")
	if err != nil {
		t.Fatalf("FailTask: %v", err)
	}

	var recoveryCount int
	var recoveryAgent, recoveryIssue, evidenceRef, delegatedFrom string
	if err := f.pool.QueryRow(ctx, `
		SELECT count(*), COALESCE(max(agent_id::text), ''), COALESCE(max(issue_id::text), ''),
		       COALESCE(max(trigger_evidence_ref_id::text), ''), COALESCE(max(delegated_from_task_id::text), '')
		FROM agent_task_queue
		WHERE trigger_evidence_kind = 'delegated_failure' AND trigger_evidence_ref_id = $1`, failedID).
		Scan(&recoveryCount, &recoveryAgent, &recoveryIssue, &evidenceRef, &delegatedFrom); err != nil {
		t.Fatalf("read recovery task: %v", err)
	}
	if recoveryCount != 1 {
		t.Fatalf("recovery task count = %d, want 1", recoveryCount)
	}
	if recoveryAgent != f.coordinator || recoveryIssue != f.issueID {
		t.Fatalf("recovery target = agent %s issue %s, want %s/%s", recoveryAgent, recoveryIssue, f.coordinator, f.issueID)
	}
	if evidenceRef != util.UUIDToString(failedID) || delegatedFrom != util.UUIDToString(failedID) {
		t.Fatalf("recovery lineage = evidence %s delegated_from %s, want failed task %s", evidenceRef, delegatedFrom, util.UUIDToString(failedID))
	}
	var retryCount int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE parent_task_id = $1`, failedID).Scan(&retryCount); err != nil {
		t.Fatalf("count process-failure retries: %v", err)
	}
	if retryCount != 0 {
		t.Fatalf("process-failure retry count = %d, want 0", retryCount)
	}

	var commentCount int
	var content, parentID string
	if err := f.pool.QueryRow(ctx, `
		SELECT count(*), COALESCE(max(content), ''), COALESCE(max(parent_id::text), '') FROM comment
		WHERE issue_id = $1 AND author_type = 'system' AND type = 'progress_update' AND source_task_id = $2`, f.issueID, failedID).
		Scan(&commentCount, &content, &parentID); err != nil {
		t.Fatalf("read recovery comment: %v", err)
	}
	if commentCount != 1 {
		t.Fatalf("recovery comment count = %d, want 1", commentCount)
	}
	if parentID != f.sourceTrigger {
		t.Fatalf("recovery comment parent_id = %q, want source trigger %s", parentID, f.sourceTrigger)
	}
	if strings.Contains(content, secret) || strings.Contains(content, util.UUIDToString(failedID)) || strings.Contains(content, "Untrusted error summary") {
		t.Fatalf("recovery comment leaked internal diagnostic or secret into comment.content: %q", content)
	}
	sourceTask, err := svc.Queries.GetAgentTask(ctx, util.MustParseUUID(f.sourceTask))
	if err != nil {
		t.Fatalf("load source task: %v", err)
	}
	promptContent := DelegatedFailureRecoveryPromptContent(*failed, sourceTask)
	if strings.Contains(promptContent, secret) || !strings.Contains(promptContent, "[REDACTED API KEY]") {
		t.Fatalf("dynamic recovery prompt did not redact error: %q", promptContent)
	}
	var failedIssueComments int
	if err := f.pool.QueryRow(ctx, `
		SELECT count(*) FROM comment
		WHERE issue_id = $1 AND type = 'system' AND source_task_id = $2`, f.workerIssue, failedID).Scan(&failedIssueComments); err != nil {
		t.Fatalf("count failed-issue comments: %v", err)
	}
	if failedIssueComments != 1 {
		t.Fatalf("failed-issue comments = %d, want legacy failure comment preserved", failedIssueComments)
	}

	// Replaying the sweeper/direct-failure side effect for the same terminal row
	// must not create another comment or another coordinator run.
	if handled, err := svc.recoverDelegatedTaskFailure(ctx, *failed); err != nil || !handled {
		t.Fatalf("repeat recovery = handled %v err %v, want handled without error", handled, err)
	}
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE issue_id = $1 AND type = 'progress_update' AND source_task_id = $2`, f.issueID, failedID).Scan(&commentCount); err != nil {
		t.Fatalf("recount recovery comments: %v", err)
	}
	if commentCount != 1 {
		t.Fatalf("replayed recovery comment count = %d, want 1", commentCount)
	}
	if _, err := f.pool.Exec(ctx, `
		UPDATE agent_task_queue
		SET status = 'failed', completed_at = now(), failure_reason = 'agent_error.process_failure',
		    delivered_comment_ids = ARRAY[(
		        SELECT id FROM comment
		        WHERE type = 'progress_update' AND source_task_id = $1
		        LIMIT 1
		    )]::uuid[]
		WHERE trigger_evidence_kind = 'delegated_failure' AND trigger_evidence_ref_id = $1`, failedID); err != nil {
		t.Fatalf("fail recovery task: %v", err)
	}
	if handled, err := svc.recoverDelegatedTaskFailure(ctx, *failed); err != nil || !handled {
		t.Fatalf("recovery after terminal recovery task = handled %v err %v", handled, err)
	}
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE trigger_evidence_kind = 'delegated_failure' AND trigger_evidence_ref_id = $1`, failedID).Scan(&recoveryCount); err != nil {
		t.Fatalf("recount recovery tasks: %v", err)
	}
	if recoveryCount != 1 {
		t.Fatalf("delivered terminal recovery was recreated: task count = %d, want 1", recoveryCount)
	}
}

func TestPendingDelegatedFailureSweepRepairsCommittedCommentWithoutTask(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	failedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)
	if _, err := f.pool.Exec(ctx, `
		UPDATE agent_task_queue
		SET failure_reason = 'agent_error.process_failure', error = 'worker exited', completed_at = now()
		WHERE id = $1`, failedID); err != nil {
		t.Fatalf("stamp failed task: %v", err)
	}
	// The durable outbox starts at the explicit platform comment. Do not
	// retroactively wake arbitrary historical delegated failures that predate
	// this recovery mechanism.
	sweepDelegatedFailureRecoveries(t, svc)
	if n := f.recoveryTasks(t, failedID); n != 0 {
		t.Fatalf("pre-comment recovery sweep created %d recovery tasks, want 0", n)
	}

	// This is the durable intermediate state left when comment creation commits
	// but the first coordinator dispatch fails or the server exits immediately.
	target, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, failedID)
	if err != nil || target == nil || !created {
		t.Fatalf("ensure recovery comment = target %v created %v err %v", target != nil, created, err)
	}
	if n := f.recoveryTasks(t, failedID); n != 0 {
		t.Fatalf("recovery tasks before sweep = %d, want 0", n)
	}

	for _, phase := range []string{"first sweep", "second sweep"} {
		sweepDelegatedFailureRecoveries(t, svc)
		var comments int
		if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE type = 'progress_update' AND source_task_id = $1`, failedID).Scan(&comments); err != nil {
			t.Fatalf("count recovery comments: %v", err)
		}
		if tasks := f.recoveryTasks(t, failedID); comments != 1 || tasks != 1 {
			t.Fatalf("%s: comments/tasks = %d/%d, want 1/1", phase, comments, tasks)
		}
	}
}

func TestPendingDelegatedFailureSweepSkipsCustomTerminalSourceIssue(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	failedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)
	if _, err := f.pool.Exec(ctx, `
		UPDATE agent_task_queue
		SET failure_reason = 'agent_error.process_failure', error = 'worker exited', completed_at = now()
		WHERE id = $1`, failedID); err != nil {
		t.Fatalf("stamp failed task: %v", err)
	}
	if target, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, failedID); err != nil || target == nil || !created {
		t.Fatalf("ensure recovery comment = target %v created %v err %v", target != nil, created, err)
	}

	const customDone = "recovery_verified"
	if _, err := f.pool.Exec(ctx, `
		INSERT INTO issue_status (
			workspace_id, key, name, description, category, color, is_system, position
		) VALUES ($1, $2, 'Recovery verified', '', 'done', '#22c55e', false, 1)`,
		f.workspaceID, customDone); err != nil {
		t.Fatalf("insert custom done status: %v", err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE issue SET status = $2 WHERE id = $1`, f.issueID, customDone); err != nil {
		t.Fatalf("move source issue to custom done status: %v", err)
	}

	sweepDelegatedFailureRecoveries(t, svc)
	if recoveryTasks := f.recoveryTasks(t, failedID); recoveryTasks != 0 {
		t.Fatalf("recovery tasks = %d, want none for a custom terminal source issue", recoveryTasks)
	}
}

// The SQL prefilter is what keeps the recovery outbox scan from growing with
// history. A signal whose source issue can never resume has to be dropped
// THERE: the Go gate downstream discards it without stamping
// recovery_settled_at, so anything that reaches Go stays in the scan forever
// and spends part of maxPerTick on every tick.
//
// MUL-7240 disabled most of it silently. The predicate read
// issue_status.category but compared it against the old seven-value key
// vocabulary, and once a workspace's catalog is seeded — every production
// workspace, per migration 469 — COALESCE returns that category: 'cancelled'
// arrives as 'closed' and 'backlog' as 'unstarted', leaving only 'done' still
// excluded. An unseeded workspace falls back to the raw key, so both are
// covered here: the two vocabularies are each only reachable in one of them.
// (MUL-7364)
func TestPendingDelegatedFailureSweepPrefiltersUnresumableSourceIssues(t *testing.T) {
	ctx := context.Background()
	for _, catalog := range []struct {
		name   string
		seeded bool
	}{
		{"seeded catalog", true},
		{"unseeded catalog", false},
	} {
		t.Run(catalog.name, func(t *testing.T) {
			for _, tc := range []struct {
				name string
				// status the source issue ends up on. customCategory, when set,
				// makes it a custom key created with that lifecycle first.
				status         string
				customCategory string
				wantScanned    bool
			}{
				{name: "built-in cancelled", status: "cancelled"},
				{name: "built-in backlog", status: "backlog"},
				{name: "built-in done", status: "done"},
				{name: "custom closed-category status", status: "shelved", customCategory: "closed"},
				{name: "converted cancelled category", status: "legacy_shelved", customCategory: "closed"},
				{name: "converted custom backlog stays live", status: "legacy_later", customCategory: "unstarted", wantScanned: true},
				{name: "source issue still live", status: "in_progress", wantScanned: true},
			} {
				t.Run(tc.name, func(t *testing.T) {
					f, svc := seedDelegatedFailureFixture(t)
					workspaceUUID, err := util.ParseUUID(f.workspaceID)
					if err != nil {
						t.Fatalf("parse workspace id: %v", err)
					}
					if catalog.seeded {
						if err := svc.Queries.SeedIssueStatusEntries(ctx, workspaceUUID); err != nil {
							t.Fatalf("seed status catalog: %v", err)
						}
					}
					if tc.customCategory != "" {
						if _, err := f.pool.Exec(ctx, `
							INSERT INTO issue_status (
								workspace_id, key, name, description, category, color, is_system, position
							) VALUES ($1, $2, 'Shelved', '', $3, '#6b7280', false, 1)`,
							f.workspaceID, tc.status, tc.customCategory); err != nil {
							t.Fatalf("insert custom status: %v", err)
						}
					}

					failedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)
					if _, err := f.pool.Exec(ctx, `
						UPDATE agent_task_queue
						SET failure_reason = 'agent_error.process_failure', error = 'worker exited', completed_at = now()
						WHERE id = $1`, failedID); err != nil {
						t.Fatalf("stamp failed task: %v", err)
					}
					// The signal has to exist before the source issue moves:
					// creating it runs the same Go gate being bypassed here.
					target, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, failedID)
					if err != nil || target == nil || !created {
						t.Fatalf("ensure recovery comment = target %v created %v err %v", target != nil, created, err)
					}
					if _, err := f.pool.Exec(ctx, `UPDATE issue SET status = $2 WHERE id = $1`, f.issueID, tc.status); err != nil {
						t.Fatalf("move source issue to %q: %v", tc.status, err)
					}

					// Asserted against this fixture's own signal rather than the
					// sweep's totals: the scan is not workspace-scoped.
					pending, err := svc.Queries.ListPendingDelegatedFailureRecoveries(ctx, 1000)
					if err != nil {
						t.Fatalf("list pending recoveries: %v", err)
					}
					scanned := false
					for _, comment := range pending {
						if comment.ID == target.comment.ID {
							scanned = true
							break
						}
					}
					if scanned != tc.wantScanned {
						t.Fatalf("recovery signal scanned = %v, want %v — a source issue on %q %s",
							scanned, tc.wantScanned, tc.status,
							map[bool]string{true: "must stay in the outbox scan", false: "can never resume, so the row is rescanned and re-discarded forever"}[tc.wantScanned])
					}
				})
			}
		})
	}
}

func TestPendingDelegatedFailureSweepRequeuesTerminalUndeliveredTask(t *testing.T) {
	for _, terminalStatus := range []string{"failed", "cancelled"} {
		t.Run(terminalStatus, func(t *testing.T) {
			f, svc := seedDelegatedFailureFixture(t)
			ctx := context.Background()
			failedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)
			if _, err := f.pool.Exec(ctx, `
				UPDATE agent_task_queue
				SET failure_reason = 'agent_error.process_failure', error = 'worker exited', completed_at = now()
				WHERE id = $1`, failedID); err != nil {
				t.Fatalf("stamp failed task: %v", err)
			}
			failed, err := svc.Queries.GetAgentTask(ctx, failedID)
			if err != nil {
				t.Fatalf("load failed task: %v", err)
			}
			if handled, err := svc.recoverDelegatedTaskFailure(ctx, failed); err != nil || !handled {
				t.Fatalf("initial recovery = handled %v err %v", handled, err)
			}

			var firstRecoveryID pgtype.UUID
			if err := f.pool.QueryRow(ctx, `
				SELECT id FROM agent_task_queue
				WHERE trigger_evidence_kind = 'delegated_failure' AND trigger_evidence_ref_id = $1`, failedID).Scan(&firstRecoveryID); err != nil {
				t.Fatalf("load first recovery task: %v", err)
			}
			if terminalStatus == "cancelled" {
				if _, err := svc.CancelTask(ctx, firstRecoveryID); err != nil {
					t.Fatalf("server-cancel recovery before delivery: %v", err)
				}
			} else if _, err := f.pool.Exec(ctx, `
				UPDATE agent_task_queue
				SET status = $2, completed_at = now(), delivered_comment_ids = '{}'
				WHERE id = $1`, firstRecoveryID, terminalStatus); err != nil {
				t.Fatalf("terminalize recovery before delivery: %v", err)
			}

			for _, phase := range []string{"first sweep", "second sweep"} {
				sweepDelegatedFailureRecoveries(t, svc)
				var active, total int
				if err := f.pool.QueryRow(ctx, `
					SELECT count(*) FILTER (WHERE status IN ('queued', 'dispatched', 'running', 'waiting_local_directory')),
					       count(*)
					FROM agent_task_queue
					WHERE trigger_evidence_kind = 'delegated_failure' AND trigger_evidence_ref_id = $1`, failedID).Scan(&active, &total); err != nil {
					t.Fatalf("count recovery tasks: %v", err)
				}
				if active != 1 || total != 2 {
					t.Fatalf("%s: active/total recovery tasks = %d/%d, want 1/2", phase, active, total)
				}
			}
		})
	}
}

func TestUserCancelledDelegatedFailureRecoveryStaysCancelled(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	failedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)
	if _, err := f.pool.Exec(ctx, `
		UPDATE agent_task_queue
		SET failure_reason = 'agent_error.process_failure', error = 'worker exited', completed_at = now()
		WHERE id = $1`, failedID); err != nil {
		t.Fatalf("stamp failed task: %v", err)
	}
	failed, err := svc.Queries.GetAgentTask(ctx, failedID)
	if err != nil {
		t.Fatalf("load failed task: %v", err)
	}
	if handled, err := svc.recoverDelegatedTaskFailure(ctx, failed); err != nil || !handled {
		t.Fatalf("initial recovery = handled %v err %v", handled, err)
	}

	var recoveryTaskID, recoveryCommentID pgtype.UUID
	if err := f.pool.QueryRow(ctx, `
		SELECT task.id, recovery.id
		FROM agent_task_queue task
		JOIN comment recovery ON recovery.id = task.trigger_comment_id
		WHERE task.trigger_evidence_kind = 'delegated_failure'
		  AND task.trigger_evidence_ref_id = $1`, failedID).Scan(&recoveryTaskID, &recoveryCommentID); err != nil {
		t.Fatalf("load recovery task/comment: %v", err)
	}
	cancelled, err := svc.CancelTaskByUser(ctx, recoveryTaskID, TaskCancellationActor{
		Type: "member",
		ID:   util.MustParseUUID(f.userID),
		Name: "Recovery owner",
	})
	if err != nil {
		t.Fatalf("CancelTaskByUser: %v", err)
	}
	if cancelled.Status != "cancelled" {
		t.Fatalf("cancelled status = %q, want cancelled", cancelled.Status)
	}

	var acknowledged bool
	if err := f.pool.QueryRow(ctx, `
		SELECT $2::uuid = ANY(delivered_comment_ids)
		FROM agent_task_queue WHERE id = $1`, recoveryTaskID, recoveryCommentID).Scan(&acknowledged); err != nil {
		t.Fatalf("read user-cancel acknowledgement: %v", err)
	}
	if !acknowledged {
		t.Fatal("user cancellation did not terminally acknowledge the recovery signal")
	}
	// Keep another workspace's signal pending so the global sweep has a
	// candidate besides this fixture, as it can in CI.
	other, otherSvc := seedDelegatedFailureFixture(t)
	otherFailedID := other.insertWorkerTask(t, "failed", "comment", 1, 2)
	if target, created, err := otherSvc.ensureDelegatedFailureRecoveryComment(ctx, otherFailedID); err != nil || target == nil || !created {
		t.Fatalf("seed unrelated recovery signal: created=%v err=%v", created, err)
	}
	sweepDelegatedFailureRecoveries(t, svc)
	if n := f.recoveryTasks(t, failedID); n != 1 {
		t.Fatalf("recovery tasks after user cancel = %d, want 1", n)
	}
	if f.pending(t, svc, recoveryCommentID) {
		t.Fatal("sweep reopened the user-cancelled recovery signal")
	}
	if n := other.recoveryTasks(t, otherFailedID); n != 1 {
		t.Fatalf("unrelated recovery tasks = %d, want the sweep to replay it once", n)
	}
}

func TestManualRerunKeepsDelegatedFailureRecoveryReplayable(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	failedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)
	if _, err := f.pool.Exec(ctx, `
		UPDATE agent_task_queue
		SET failure_reason = 'agent_error.process_failure', error = 'worker exited', completed_at = now()
		WHERE id = $1`, failedID); err != nil {
		t.Fatalf("stamp failed task: %v", err)
	}
	failed, err := svc.Queries.GetAgentTask(ctx, failedID)
	if err != nil {
		t.Fatalf("load failed task: %v", err)
	}
	if handled, err := svc.recoverDelegatedTaskFailure(ctx, failed); err != nil || !handled {
		t.Fatalf("initial recovery = handled %v err %v", handled, err)
	}

	var firstRecoveryTaskID, recoveryCommentID pgtype.UUID
	if err := f.pool.QueryRow(ctx, `
		SELECT task.id, recovery.id
		FROM agent_task_queue task
		JOIN comment recovery ON recovery.id = task.trigger_comment_id
		WHERE task.trigger_evidence_kind = 'delegated_failure'
		  AND task.trigger_evidence_ref_id = $1`, failedID).Scan(&firstRecoveryTaskID, &recoveryCommentID); err != nil {
		t.Fatalf("load initial recovery task/comment: %v", err)
	}

	rerun, err := svc.RerunIssue(
		ctx,
		util.MustParseUUID(f.issueID),
		util.MustParseUUID(f.sourceTask),
		pgtype.UUID{},
		util.MustParseUUID(f.userID), false,
		nil,
	)
	if err != nil {
		t.Fatalf("RerunIssue: %v", err)
	}
	var firstStatus string
	var acknowledged bool
	if err := f.pool.QueryRow(ctx, `
		SELECT status, $2::uuid = ANY(delivered_comment_ids)
		FROM agent_task_queue WHERE id = $1`, firstRecoveryTaskID, recoveryCommentID).Scan(&firstStatus, &acknowledged); err != nil {
		t.Fatalf("read rerun-cancelled recovery task: %v", err)
	}
	if firstStatus != "cancelled" || acknowledged {
		t.Fatalf("rerun-cancelled recovery = status %q acknowledged %v, want cancelled and replayable", firstStatus, acknowledged)
	}

	if !f.pending(t, svc, recoveryCommentID) {
		t.Fatal("rerun-cancelled recovery is not pending replay")
	}
	sweepDelegatedFailureRecoveries(t, svc)
	if f.pending(t, svc, recoveryCommentID) {
		t.Fatal("recovery sweep after rerun did not replay the signal")
	}
	var rerunTrigger string
	if err := f.pool.QueryRow(ctx, `SELECT COALESCE(trigger_comment_id::text, '') FROM agent_task_queue WHERE id = $1`, rerun.ID).Scan(&rerunTrigger); err != nil {
		t.Fatalf("read rerun trigger: %v", err)
	}
	if rerunTrigger != util.UUIDToString(recoveryCommentID) {
		t.Fatalf("rerun trigger = %q, want recovery comment %s", rerunTrigger, util.UUIDToString(recoveryCommentID))
	}
	if n := f.recoveryTasks(t, failedID); n != 1 {
		t.Fatalf("dedicated recovery task count after rerun = %d, want original cancelled task only", n)
	}
	sweepDelegatedFailureRecoveries(t, svc)
	if n := f.recoveryTasks(t, failedID); n != 1 {
		t.Fatalf("dedicated recovery task count after second sweep = %d, want original cancelled task only", n)
	}
	if f.pending(t, svc, recoveryCommentID) {
		t.Fatal("second recovery sweep left the rerun recovery pending")
	}
}

func TestDelegatedFailureRecoveryStopsAfterBoundedUndeliveredAttempts(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	failedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)
	if _, err := f.pool.Exec(ctx, `
		UPDATE agent_task_queue
		SET failure_reason = 'agent_error.process_failure', error = 'worker exited', completed_at = now()
		WHERE id = $1`, failedID); err != nil {
		t.Fatalf("stamp failed task: %v", err)
	}
	failed, err := svc.Queries.GetAgentTask(ctx, failedID)
	if err != nil {
		t.Fatalf("load failed task: %v", err)
	}
	if handled, err := svc.recoverDelegatedTaskFailure(ctx, failed); err != nil || !handled {
		t.Fatalf("initial recovery = handled %v err %v", handled, err)
	}

	for attempt := 1; attempt <= delegatedFailureRecoveryMaxTaskAttempts; attempt++ {
		var currentTaskID pgtype.UUID
		if err := f.pool.QueryRow(ctx, `
			SELECT id FROM agent_task_queue
			WHERE trigger_evidence_kind = 'delegated_failure'
			  AND trigger_evidence_ref_id = $1
			  AND status = 'queued'
			ORDER BY created_at DESC, id DESC
			LIMIT 1`, failedID).Scan(&currentTaskID); err != nil {
			t.Fatalf("load recovery attempt %d: %v", attempt, err)
		}
		if _, err := f.pool.Exec(ctx, `
			UPDATE agent_task_queue
			SET status = 'failed', completed_at = now(), failure_reason = 'queued_expired',
			    error = 'task expired in queue', delivered_comment_ids = '{}'
			WHERE id = $1`, currentTaskID); err != nil {
			t.Fatalf("fail recovery attempt %d: %v", attempt, err)
		}

		sweepDelegatedFailureRecoveries(t, svc)
		// A replay leaves one new active attempt; exhaustion leaves none.
		var active, total int
		if err := f.pool.QueryRow(ctx, `
			SELECT count(*) FILTER (WHERE status IN ('queued', 'dispatched', 'running', 'waiting_local_directory')),
			       count(*)
			FROM agent_task_queue
			WHERE trigger_evidence_kind = 'delegated_failure' AND trigger_evidence_ref_id = $1`, failedID).Scan(&active, &total); err != nil {
			t.Fatalf("count attempt %d tasks: %v", attempt, err)
		}
		wantActive := 1
		wantTotal := attempt + 1
		if attempt == delegatedFailureRecoveryMaxTaskAttempts {
			wantActive = 0
			wantTotal = delegatedFailureRecoveryMaxTaskAttempts
		}
		if active != wantActive || total != wantTotal {
			t.Fatalf("attempt %d active/total = %d/%d, want %d/%d", attempt, active, total, wantActive, wantTotal)
		}
	}

	var exhaustionComments int
	var exhaustionContent, exhaustionParentID string
	if err := f.pool.QueryRow(ctx, `
		SELECT count(*), COALESCE(max(content), ''), COALESCE(max(parent_id::text), '')
		FROM comment
		WHERE issue_id = $1 AND author_type = 'system' AND type = 'system' AND source_task_id = $2`, f.issueID, failedID).
		Scan(&exhaustionComments, &exhaustionContent, &exhaustionParentID); err != nil {
		t.Fatalf("read exhaustion comment: %v", err)
	}
	if exhaustionComments != 1 || !strings.Contains(exhaustionContent, "stopped after 3") {
		t.Fatalf("exhaustion comment = count %d content %q, want one visible bounded-stop explanation", exhaustionComments, exhaustionContent)
	}
	if exhaustionParentID != f.sourceTrigger {
		t.Fatalf("exhaustion comment parent_id = %q, want source trigger %s", exhaustionParentID, f.sourceTrigger)
	}
	var inboxItems int
	var inboxSeverity, inboxBody string
	if err := f.pool.QueryRow(ctx, `
		SELECT count(*), COALESCE(max(severity), ''), COALESCE(max(body), '')
		FROM inbox_item
		WHERE workspace_id = $1
		  AND recipient_type = 'member'
		  AND recipient_id = $2
		  AND issue_id = $3
		  AND type = 'task_failed'`, f.workspaceID, f.userID, f.issueID).
		Scan(&inboxItems, &inboxSeverity, &inboxBody); err != nil {
		t.Fatalf("read exhaustion inbox item: %v", err)
	}
	if inboxItems != 1 || inboxSeverity != "action_required" || inboxBody != exhaustionContent {
		t.Fatalf("exhaustion inbox = count %d severity %q body %q, want one action-required copy of explanation", inboxItems, inboxSeverity, inboxBody)
	}
	sweepDelegatedFailureRecoveries(t, svc)
	if err := f.pool.QueryRow(ctx, `
		SELECT count(*) FROM inbox_item
		WHERE workspace_id = $1 AND recipient_id = $2 AND issue_id = $3
		  AND type = 'task_failed'`, f.workspaceID, f.userID, f.issueID).Scan(&inboxItems); err != nil {
		t.Fatalf("recount exhaustion inbox items: %v", err)
	}
	if inboxItems != 1 {
		t.Fatalf("post-exhaustion inbox count = %d, want 1", inboxItems)
	}
	var finalTasks int
	if err := f.pool.QueryRow(ctx, `
		SELECT count(*) FROM agent_task_queue
		WHERE trigger_evidence_kind = 'delegated_failure' AND trigger_evidence_ref_id = $1`, failedID).Scan(&finalTasks); err != nil {
		t.Fatalf("count final recovery tasks: %v", err)
	}
	if finalTasks != delegatedFailureRecoveryMaxTaskAttempts {
		t.Fatalf("final recovery task count = %d, want %d", finalTasks, delegatedFailureRecoveryMaxTaskAttempts)
	}
}

func TestHandleFailedTasksFinalDelegatedFailureWakesCoordinator(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	failedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)
	if _, err := f.pool.Exec(ctx, `
		UPDATE agent_task_queue
		SET failure_reason = 'agent_error.process_failure', error = 'worker process exited', completed_at = now()
		WHERE id = $1`, failedID); err != nil {
		t.Fatalf("stamp failed task: %v", err)
	}
	failed, err := svc.Queries.GetAgentTask(ctx, failedID)
	if err != nil {
		t.Fatalf("load failed task: %v", err)
	}

	if retried := svc.HandleFailedTasks(ctx, []db.AgentTaskQueue{failed}); retried != 0 {
		t.Fatalf("HandleFailedTasks retried = %d, want 0", retried)
	}

	var recoveryTasks, recoveryComments int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE trigger_evidence_kind = 'delegated_failure' AND trigger_evidence_ref_id = $1`, failedID).Scan(&recoveryTasks); err != nil {
		t.Fatalf("count recovery tasks: %v", err)
	}
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE issue_id = $1 AND type = 'progress_update' AND source_task_id = $2`, f.issueID, failedID).Scan(&recoveryComments); err != nil {
		t.Fatalf("count recovery comments: %v", err)
	}
	if recoveryTasks != 1 || recoveryComments != 1 {
		t.Fatalf("sweeper recovery tasks/comments = %d/%d, want 1/1", recoveryTasks, recoveryComments)
	}
}

// insertOrphanedWorkerTask seeds a non-delegated task on the worker's issue
// that orphan recovery has just failed with runtime_recovery.
func (f *delegatedFailureFixture) insertOrphanedWorkerTask(t *testing.T, attempt, maxAttempts int32) db.AgentTaskQueue {
	t.Helper()
	taskID := dbfx.New(f.pool, f.workspaceID, f.userID).Task(t, f.worker, dbfx.Cols{
		"runtime_id":          f.runtimeID,
		"issue_id":            f.workerIssue,
		"status":              "failed",
		"attempt":             attempt,
		"max_attempts":        maxAttempts,
		"originator_user_id":  f.userID,
		"accountable_user_id": f.userID,
		"originator_source":   "direct_human",
		"failure_reason":      "runtime_recovery",
		"error":               "daemon restarted while task was in flight",
		"completed_at":        dbfx.Raw("now()"),
	})
	task, err := db.New(f.pool).GetAgentTask(context.Background(), util.MustParseUUID(taskID))
	if err != nil {
		t.Fatalf("load orphaned task: %v", err)
	}
	return task
}

func TestHandleFailedTasksUnconfirmedCleanupDoesNotDelegate(t *testing.T) {
	for _, reason := range []string{"cleanup_unconfirmed", "cleanup_blocked"} {
		t.Run(reason, func(t *testing.T) {
			f, svc := seedDelegatedFailureFixture(t)
			failedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)
			if _, err := f.pool.Exec(t.Context(), `UPDATE agent_task_queue SET failure_reason=$2, error='worker stop unconfirmed', completed_at=now() WHERE id=$1`, failedID, reason); err != nil {
				t.Fatal(err)
			}
			failed, err := svc.Queries.GetAgentTask(t.Context(), failedID)
			if err != nil {
				t.Fatal(err)
			}
			svc.HandleFailedTasks(t.Context(), []db.AgentTaskQueue{failed})
			var recoveryTasks, recoveryComments int
			if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM agent_task_queue WHERE trigger_evidence_kind='delegated_failure' AND trigger_evidence_ref_id=$1`, failedID).Scan(&recoveryTasks); err != nil {
				t.Fatal(err)
			}
			if err := f.pool.QueryRow(t.Context(), `SELECT count(*) FROM comment WHERE issue_id=$1 AND type='progress_update' AND source_task_id=$2`, f.issueID, failedID).Scan(&recoveryComments); err != nil {
				t.Fatal(err)
			}
			if recoveryTasks != 0 || recoveryComments != 0 {
				t.Fatalf("cleanup failure dispatched coordinator work: tasks=%d comments=%d", recoveryTasks, recoveryComments)
			}
		})
	}
}

func TestHandleFailedTasksTerminalFailureCommentsOnTaskIssue(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	failed := f.insertOrphanedWorkerTask(t, 2, 2)

	if retried := svc.HandleFailedTasks(ctx, []db.AgentTaskQueue{failed}); retried != 0 {
		t.Fatalf("HandleFailedTasks retried = %d, want 0", retried)
	}

	var comments int
	var content string
	if err := f.pool.QueryRow(ctx, `
		SELECT count(*), COALESCE(max(content), '')
		FROM comment
		WHERE issue_id = $1 AND type = 'system' AND source_task_id = $2`, f.workerIssue, failed.ID).
		Scan(&comments, &content); err != nil {
		t.Fatalf("read failure comment: %v", err)
	}
	if comments != 1 || content != "daemon restarted while task was in flight" {
		t.Fatalf("terminal failure comments = %d content %q, want one system comment with the task error", comments, content)
	}
}

func TestHandleFailedTasksRetryPendingDoesNotCommentOnTaskIssue(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	failed := f.insertOrphanedWorkerTask(t, 1, 2)

	if retried := svc.HandleFailedTasks(ctx, []db.AgentTaskQueue{failed}); retried != 1 {
		t.Fatalf("HandleFailedTasks retried = %d, want 1", retried)
	}

	var comments int
	if err := f.pool.QueryRow(ctx, `
		SELECT count(*) FROM comment WHERE issue_id = $1 AND type = 'system' AND source_task_id = $2`,
		f.workerIssue, failed.ID).Scan(&comments); err != nil {
		t.Fatalf("count failure comments: %v", err)
	}
	if comments != 0 {
		t.Fatalf("retry-pending failure comments = %d, want 0", comments)
	}
}

func TestFailTaskRetryPendingDoesNotWakeCoordinator(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	failedID := f.insertWorkerTask(t, "running", "comment", 1, 2)

	if _, err := svc.FailTask(ctx, failedID, "task timed out", "", "", "", "timeout", false, "", ""); err != nil {
		t.Fatalf("FailTask: %v", err)
	}

	var retries, recoveries, comments int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE parent_task_id = $1`, failedID).Scan(&retries); err != nil {
		t.Fatalf("count retries: %v", err)
	}
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE trigger_evidence_kind = 'delegated_failure' AND trigger_evidence_ref_id = $1`, failedID).Scan(&recoveries); err != nil {
		t.Fatalf("count recoveries: %v", err)
	}
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE type = 'progress_update' AND source_task_id = $1`, failedID).Scan(&comments); err != nil {
		t.Fatalf("count recovery comments: %v", err)
	}
	if retries != 1 || recoveries != 0 || comments != 0 {
		t.Fatalf("retry/recovery/comments = %d/%d/%d, want 1/0/0", retries, recoveries, comments)
	}
}

func TestFinalDelegatedFailureMergesIntoPendingCoordinatorTask(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	failedID := f.insertWorkerTask(t, "running", "comment", 1, 2)

	var pendingID pgtype.UUID
	if err := f.pool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority,
			originator_user_id, accountable_user_id, originator_source,
			trigger_evidence_kind, trigger_evidence_ref_id, trigger_comment_id
		)
		VALUES ($1, $2, $3, 'queued', 0, $4, $4, 'direct_human', 'issue_assignment', $3, $5)
		RETURNING id`, f.coordinator, f.runtimeID, f.issueID, f.userID, f.sourceTrigger).Scan(&pendingID); err != nil {
		t.Fatalf("seed pending coordinator task: %v", err)
	}

	if _, err := svc.FailTask(ctx, failedID, "worker exited", "", "", "", "agent_error.process_failure", false, "", ""); err != nil {
		t.Fatalf("FailTask: %v", err)
	}

	var triggerID pgtype.UUID
	var evidenceKind string
	if err := f.pool.QueryRow(ctx, `SELECT trigger_comment_id, trigger_evidence_kind FROM agent_task_queue WHERE id = $1`, pendingID).
		Scan(&triggerID, &evidenceKind); err != nil {
		t.Fatalf("read pending coordinator task: %v", err)
	}
	if !triggerID.Valid {
		t.Fatal("pending coordinator task did not receive the recovery comment")
	}
	if evidenceKind != string(attribution.EvidenceIssueAssignment) {
		t.Fatalf("pending task attribution changed to %q, want issue_assignment", evidenceKind)
	}
	var newRecoveryTasks int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM agent_task_queue WHERE trigger_evidence_kind = 'delegated_failure' AND trigger_evidence_ref_id = $1`, failedID).Scan(&newRecoveryTasks); err != nil {
		t.Fatalf("count standalone recovery tasks: %v", err)
	}
	if newRecoveryTasks != 0 {
		t.Fatalf("standalone recovery tasks = %d, want 0 after merge", newRecoveryTasks)
	}

	// A second delegated failure while the same coordinator task is still
	// queued must coalesce into that task instead of creating a parallel run.
	secondFailedID := f.insertWorkerTask(t, "running", "comment", 1, 2)
	if _, err := svc.FailTask(ctx, secondFailedID, "second worker exited", "", "", "", "agent_error.process_failure", false, "", ""); err != nil {
		t.Fatalf("FailTask(second): %v", err)
	}
	var secondCommentID pgtype.UUID
	if err := f.pool.QueryRow(ctx, `SELECT id FROM comment WHERE type = 'progress_update' AND source_task_id = $1`, secondFailedID).Scan(&secondCommentID); err != nil {
		t.Fatalf("load second recovery comment: %v", err)
	}
	var newestTrigger, coversFirst bool
	if err := f.pool.QueryRow(ctx, `
		SELECT trigger_comment_id = $2::uuid, $3::uuid = ANY(coalesced_comment_ids)
		FROM agent_task_queue WHERE id = $1`, pendingID, secondCommentID, triggerID).Scan(&newestTrigger, &coversFirst); err != nil {
		t.Fatalf("read second merged signal: %v", err)
	}
	if !newestTrigger || !coversFirst {
		t.Fatalf("parallel recovery plan = newest trigger %v / prior coalesced %v, want true/true", newestTrigger, coversFirst)
	}
}

func TestDelegatedFailurePlannedBehindDispatchedCoordinatorGetsFollowUp(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	failedID := f.insertWorkerTask(t, "running", "comment", 1, 2)

	var activeID pgtype.UUID
	if err := f.pool.QueryRow(ctx, `
		INSERT INTO agent_task_queue (
			agent_id, runtime_id, issue_id, status, priority, dispatched_at,
			originator_user_id, accountable_user_id, originator_source, trigger_comment_id
		)
		VALUES ($1, $2, $3, 'dispatched', 0, now(), $4, $4, 'direct_human', $5)
		RETURNING id`, f.coordinator, f.runtimeID, f.issueID, f.userID, f.sourceTrigger).Scan(&activeID); err != nil {
		t.Fatalf("seed active coordinator task: %v", err)
	}

	if _, err := svc.FailTask(ctx, failedID, "worker exited", "", "", "", "agent_error.process_failure", false, "", ""); err != nil {
		t.Fatalf("FailTask: %v", err)
	}
	comment, err := svc.Queries.GetDelegatedFailureRecoveryComment(ctx, db.GetDelegatedFailureRecoveryCommentParams{
		IssueID:      util.MustParseUUID(f.issueID),
		WorkspaceID:  util.MustParseUUID(f.workspaceID),
		SourceTaskID: failedID,
	})
	if err != nil {
		t.Fatalf("load recovery comment: %v", err)
	}
	var planned bool
	if err := f.pool.QueryRow(ctx, `SELECT $2::uuid = ANY(coalesced_comment_ids) FROM agent_task_queue WHERE id = $1`, activeID, comment.ID).Scan(&planned); err != nil {
		t.Fatalf("read active recovery plan: %v", err)
	}
	if !planned {
		t.Fatal("active coordinator task did not record planned recovery input")
	}
	reconcilable, err := svc.Queries.ListReconcilableCommentsForIssueSince(ctx, db.ListReconcilableCommentsForIssueSinceParams{
		IssueID:           util.MustParseUUID(f.issueID),
		Since:             pgtype.Timestamptz{Time: time.Now().Add(time.Hour), Valid: true},
		PlannedCommentIds: []pgtype.UUID{comment.ID},
	})
	if err != nil {
		t.Fatalf("list reconcilable recovery comments: %v", err)
	}
	if len(reconcilable) != 1 || reconcilable[0].ID != comment.ID {
		t.Fatalf("reconcilable recovery comments = %+v, want only %s", reconcilable, util.UUIDToString(comment.ID))
	}

	if _, err := f.pool.Exec(ctx, `UPDATE agent_task_queue SET status = 'completed', completed_at = now() WHERE id = $1`, activeID); err != nil {
		t.Fatalf("complete coordinator task: %v", err)
	}
	if err := svc.DispatchDelegatedFailureRecoveryComment(ctx, comment, activeID); err != nil {
		t.Fatalf("replay recovery after completion: %v", err)
	}
	var followUps int
	if err := f.pool.QueryRow(ctx, `
		SELECT count(*) FROM agent_task_queue
		WHERE agent_id = $1 AND issue_id = $2 AND trigger_evidence_kind = 'delegated_failure'
		  AND trigger_evidence_ref_id = $3`, f.coordinator, f.issueID, failedID).Scan(&followUps); err != nil {
		t.Fatalf("count recovery follow-ups: %v", err)
	}
	if followUps != 1 {
		t.Fatalf("recovery follow-ups = %d, want 1", followUps)
	}
}

func TestDelegatedFailureRecoveryTaskDoesNotRecursivelyWake(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	recoveryID := f.insertWorkerTask(t, "running", string(attribution.EvidenceDelegatedFailure), 1, 2)

	if _, err := svc.FailTask(ctx, recoveryID, "recovery failed", "", "", "", "agent_error.process_failure", false, "", ""); err != nil {
		t.Fatalf("FailTask: %v", err)
	}

	var comments int
	if err := f.pool.QueryRow(ctx, `SELECT count(*) FROM comment WHERE type = 'progress_update' AND source_task_id = $1`, recoveryID).Scan(&comments); err != nil {
		t.Fatalf("count recursive recovery comments: %v", err)
	}
	if comments != 0 {
		t.Fatalf("recursive recovery comments = %d, want 0", comments)
	}
}

// A worker failure must not wake a coordinator whose issue is in Triage: that
// coordinator is the issue's own assignee, the derived executor Triage does not
// have (MUL-7189 §2.3).
//
// Both the pending-recovery query and canDispatchDelegatedFailureRecovery
// exclude a Triage source, which is why the sweep does not even scan the
// comment. This test is what keeps that true.
//
// The obligation is not discharged either: the comment stays in the outbox and
// dispatches once the issue is accepted.
func TestPendingDelegatedFailureSweepSkipsTriageSourceIssue(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	failedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)
	if _, err := f.pool.Exec(ctx, `
		UPDATE agent_task_queue
		SET failure_reason = 'agent_error.process_failure', error = 'worker exited', completed_at = now()
		WHERE id = $1`, failedID); err != nil {
		t.Fatalf("stamp failed task: %v", err)
	}
	target, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, failedID)
	if err != nil || target == nil || !created {
		t.Fatalf("ensure recovery comment = target %v created %v err %v", target != nil, created, err)
	}

	if _, err := f.pool.Exec(ctx, `UPDATE issue SET triage_state = 'pending' WHERE id = $1`, f.issueID); err != nil {
		t.Fatalf("move source issue into triage: %v", err)
	}
	if f.pending(t, svc, target.comment.ID) {
		t.Fatal("triage-source recovery selected by the outbox scan")
	}
	sweepDelegatedFailureRecoveries(t, svc)
	if n := f.recoveryTasks(t, failedID); n != 0 {
		t.Fatalf("recovery tasks = %d, want none while the source issue is in Triage", n)
	}

	// Accept clears the marker and the same pending comment wakes the
	// coordinator — which is what makes the zero above the column's doing and
	// not an inert fixture. The status never moved: only triage_state did.
	if _, err := f.pool.Exec(ctx, `UPDATE issue SET triage_state = NULL WHERE id = $1`, f.issueID); err != nil {
		t.Fatalf("accept source issue: %v", err)
	}
	sweepDelegatedFailureRecoveries(t, svc)
	if n := f.recoveryTasks(t, failedID); n != 1 {
		t.Fatalf("recovery tasks after accept = %d, want 1", n)
	}
}

// A squad member's recovery run, after work it handed on failed, still counts
// toward the squad's usage: it continues the member's squad-attributed run.
func TestDelegatedFailureRecoveryKeepsSquadUsage(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	var squadID string
	if err := f.pool.QueryRow(ctx, `
		INSERT INTO squad (workspace_id, name, description, leader_id, creator_id)
		VALUES ($1, 'usage squad', '', $2, $3)
		RETURNING id`, f.workspaceID, f.worker, f.userID).Scan(&squadID); err != nil {
		t.Fatalf("seed squad: %v", err)
	}
	t.Cleanup(func() {
		f.pool.Exec(context.Background(), `DELETE FROM squad_member WHERE squad_id = $1`, squadID)
		f.pool.Exec(context.Background(), `DELETE FROM squad WHERE id = $1`, squadID)
	})
	if _, err := f.pool.Exec(ctx, `INSERT INTO squad_member (squad_id, member_type, member_id) VALUES ($1, 'agent', $2)`, squadID, f.coordinator); err != nil {
		t.Fatalf("seed squad member: %v", err)
	}
	// The member's own run was attributed to the squad, as a run the leader
	// handed to it is.
	if _, err := f.pool.Exec(ctx, `UPDATE agent_task_queue SET usage_squad_id = $2 WHERE id = $1`, f.sourceTask, squadID); err != nil {
		t.Fatalf("attribute source task: %v", err)
	}
	failedID := f.insertWorkerTask(t, "running", "comment", 1, 1)
	if _, err := svc.FailTask(ctx, failedID, "worker failed", "", "", "", "agent_error.process_failure", false, "", ""); err != nil {
		t.Fatalf("FailTask: %v", err)
	}
	var usageSquad string
	if err := f.pool.QueryRow(ctx, `
		SELECT COALESCE(COALESCE(usage_squad_id, squad_id)::text, '') FROM agent_task_queue
		WHERE trigger_evidence_kind = 'delegated_failure' AND trigger_evidence_ref_id = $1`, failedID).Scan(&usageSquad); err != nil {
		t.Fatalf("read recovery task: %v", err)
	}
	if usageSquad != squadID {
		t.Fatalf("recovery run squad usage = %q, want %s", usageSquad, squadID)
	}
}

// A leader run's delegated_from_task_id is the wakeup edge back to the member
// that woke it, not a delegation edge to the coordinator above it. When both
// runs act on the SAME issue, recovering that failure hands coordination to a
// member and ping-pongs leader/worker failures, so a failed leader run must
// produce neither a recovery task nor a pending outbox signal.
//
// The same-issue part is the whole point: a leader failure on a delegated
// sub-issue has its source on the parent issue and still recovers — see
// TestLeaderFailureOnDelegatedSubIssueStillRecovers.
func TestLeaderTaskFailureDoesNotWakeDelegatedFailureRecovery(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	failedID := f.insertWorkerTaskOnIssue(t, f.issueID, "running", "comment", 1, 2)
	if _, err := f.pool.Exec(ctx, `UPDATE agent_task_queue SET is_leader_task = true WHERE id = $1`, failedID); err != nil {
		t.Fatalf("mark leader task: %v", err)
	}

	if _, err := svc.FailTask(ctx, failedID, "leader run failed", "", "", "", "agent_error.process_failure", false, "", ""); err != nil {
		t.Fatalf("FailTask: %v", err)
	}
	if n := f.recoveryTasks(t, failedID); n != 0 {
		t.Fatalf("recovery tasks for a failed leader run = %d, want 0", n)
	}
	var comments int
	if err := f.pool.QueryRow(ctx, `
		SELECT count(*) FROM comment
		WHERE author_type = 'system' AND type = 'progress_update' AND source_task_id = $1`, failedID).Scan(&comments); err != nil {
		t.Fatalf("count recovery comments: %v", err)
	}
	if comments != 0 {
		t.Fatalf("recovery comments for a failed leader run = %d, want 0", comments)
	}
	pending, err := svc.Queries.ListPendingDelegatedFailureRecoveries(ctx, 1000)
	if err != nil {
		t.Fatalf("list pending recoveries: %v", err)
	}
	for _, comment := range pending {
		if comment.SourceTaskID == failedID {
			t.Fatalf("failed leader run left a pending recovery signal %s", util.UUIDToString(comment.ID))
		}
	}
}

// This covers the plain edge: a member run fails, its delegated_from_task_id
// points at an ordinary coordinator run (IsLeaderTask = false on both sides),
// and the failure must still hand the obligation back to that coordinator. The
// leader-source variant of the same edge — where the run being recovered is a
// leader but the failed run is a member — is covered by
// TestMemberFailureRecoversToLeaderSource; this test pins only the shape where
// no leader identity is involved at all.
func TestWorkerFailureStillWakesCoordinatorRecovery(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	failedID := f.insertWorkerTask(t, "running", "comment", 1, 2)

	if _, err := svc.FailTask(ctx, failedID, "worker run failed", "", "", "", "agent_error.process_failure", false, "", ""); err != nil {
		t.Fatalf("FailTask: %v", err)
	}
	if n := f.recoveryTasks(t, failedID); n != 1 {
		t.Fatalf("recovery tasks for a failed member run = %d, want 1", n)
	}
	var commentID pgtype.UUID
	if err := f.pool.QueryRow(ctx, `
		SELECT id FROM comment
		WHERE author_type = 'system' AND type = 'progress_update' AND source_task_id = $1`, failedID).Scan(&commentID); err != nil {
		t.Fatalf("load recovery comment: %v", err)
	}
	// The answered signal is already owned by the recovery task, so it is not
	// pending; what matters is that the legitimate edge still produced it and
	// did not retire it.
	if f.settled(t, commentID) {
		t.Fatal("member failure recovery signal was retired")
	}
}

// The legitimate reverse edge with a leader on the source side: the failed run
// is an ordinary member run (IsLeaderTask = false) whose delegated_from_task_id
// points at a run that executed in the squad-leader role. That is what a leader
// dispatching work to a member looks like, and the failure must go back to the
// coordinator — the gate keys on the failed task's role, not the source's.
// Killing this edge (for example by gating on source.IsLeaderTask too) would
// silently drop every member failure that its leader dispatched.
func TestMemberFailureRecoversToLeaderSource(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	if _, err := f.pool.Exec(ctx, `UPDATE agent_task_queue SET is_leader_task = true WHERE id = $1`, f.sourceTask); err != nil {
		t.Fatalf("mark source task as a leader run: %v", err)
	}
	failedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)

	target, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, failedID)
	if err != nil || target == nil || !created {
		t.Fatalf("member failure with a leader source: target=%v created=%v err=%v, want a new signal",
			target != nil, created, err)
	}
	if util.UUIDToString(target.agent.ID) != f.coordinator {
		t.Fatalf("recovery target = %s, want the source run's agent %s", util.UUIDToString(target.agent.ID), f.coordinator)
	}
	if f.settled(t, target.comment.ID) {
		t.Fatal("the member-to-leader edge must not be retired")
	}

	sweepDelegatedFailureRecoveries(t, svc)
	if n := f.recoveryTasks(t, failedID); n != 1 {
		t.Fatalf("recovery tasks for a member failure with a leader source = %d, want 1", n)
	}
}

// Recovery signals created before the hierarchy gate already exist in the
// outbox. The gate can never dispatch them, so dispatch must retire them
// instead of replaying an obligation that is permanently undeliverable. Seeded
// on the source issue, which is the shape the gate refuses.
func TestLegacyLeaderRecoverySignalIsRetired(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	failedID := f.insertWorkerTaskOnIssue(t, f.issueID, "failed", "comment", 1, 2)
	if _, err := f.pool.Exec(ctx, `
		UPDATE agent_task_queue
		SET is_leader_task = true, failure_reason = 'agent_error.process_failure',
		    error = 'leader exited', completed_at = now()
		WHERE id = $1`, failedID); err != nil {
		t.Fatalf("mark failed leader task: %v", err)
	}
	var commentID pgtype.UUID
	if err := f.pool.QueryRow(ctx, `
		INSERT INTO comment (workspace_id, issue_id, author_type, author_id, content, type, source_task_id)
		VALUES ($1, $2, 'system', '00000000-0000-0000-0000-000000000000',
		        'legacy leader recovery signal', 'progress_update', $3)
		RETURNING id`, f.workspaceID, f.issueID, failedID).Scan(&commentID); err != nil {
		t.Fatalf("seed legacy leader recovery comment: %v", err)
	}
	if f.settled(t, commentID) {
		t.Fatal("seeded legacy signal is already settled")
	}
	if !f.pending(t, svc, commentID) {
		t.Fatal("seeded legacy signal is not pending before dispatch")
	}
	// The sweep is the entry point that used to report this as an idle tick:
	// the signal was neither replayed nor exhausted, so it vanished from the
	// counters while the outbox silently drained.
	result, err := svc.RecoverPendingDelegatedFailures(ctx, 100)
	if err != nil {
		t.Fatalf("sweep legacy leader recovery: %v", err)
	}
	if result.Retired < 1 {
		t.Fatalf("sweep retired = %d, want at least the seeded leader signal", result.Retired)
	}
	if !f.settled(t, commentID) {
		t.Fatal("legacy leader recovery signal was not retired")
	}
	if f.pending(t, svc, commentID) {
		t.Fatal("retired legacy leader recovery signal is still pending")
	}
	if n := f.recoveryTasks(t, failedID); n != 0 {
		t.Fatalf("recovery tasks from legacy leader signal = %d, want 0", n)
	}

	// A concurrent replica settles the same signal first. The loser's update
	// affects no row: that is not an error, and it must not be counted as a
	// retirement this caller performed.
	comment, err := svc.Queries.GetComment(ctx, commentID)
	if err != nil {
		t.Fatalf("reload retired recovery comment: %v", err)
	}
	if outcome, err := svc.dispatchDelegatedFailureRecoveryComment(ctx, comment, pgtype.UUID{}); err != nil || outcome != delegatedFailureRecoveryCovered {
		t.Fatalf("repeat dispatch of a settled leader signal = %v, %v; want covered", outcome, err)
	}
}

// The other side of the same-issue test: a squad leader failing on a
// quick_create/agent_create SUB-issue it was enqueued for. Its
// delegated_from_task_id points at the run that created the sub-issue, which
// lives on the PARENT issue, so recovering it walks back up the delegation
// chain and cannot alternate with the level it came from. That handoff is what
// the creating run expects, so it must still produce a signal and a recovery
// task even though the failed run held leader authority.
func TestLeaderFailureOnDelegatedSubIssueStillRecovers(t *testing.T) {
	f, svc := seedDelegatedFailureFixture(t)
	ctx := context.Background()
	if _, err := f.pool.Exec(ctx, `UPDATE agent_task_queue SET is_leader_task = true WHERE id = $1`, f.sourceTask); err != nil {
		t.Fatalf("mark creating run as a leader run: %v", err)
	}
	// f.workerIssue is the sub-issue; its source run sits on f.issueID.
	failedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)
	if _, err := f.pool.Exec(ctx, `UPDATE agent_task_queue SET is_leader_task = true WHERE id = $1`, failedID); err != nil {
		t.Fatalf("mark sub-issue leader run: %v", err)
	}

	target, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, failedID)
	if err != nil || target == nil || !created {
		t.Fatalf("leader failure on a delegated sub-issue: target=%v created=%v err=%v, want a new signal",
			target != nil, created, err)
	}
	if util.UUIDToString(target.agent.ID) != f.coordinator {
		t.Fatalf("recovery target = %s, want the creating run's agent %s", util.UUIDToString(target.agent.ID), f.coordinator)
	}
	if f.settled(t, target.comment.ID) {
		t.Fatal("the cross-issue delegation edge must not be retired")
	}

	sweepDelegatedFailureRecoveries(t, svc)
	if n := f.recoveryTasks(t, failedID); n != 1 {
		t.Fatalf("recovery tasks for a sub-issue leader failure = %d, want 1", n)
	}
}

// Toggling a parked status to auto-start (parks_agent: true -> false) must not
// retroactively wake unsettled delegated-failure recovery comments that existed
// before the toggle, across repeated sweep cycles. New failures recorded after
// the toggle in the now-active status still dispatch normally.
func TestUnparkingStatusDoesNotRetroactivelyTriggerDelegatedFailureRecovery(t *testing.T) {
	ctx := context.Background()
	f, svc := seedDelegatedFailureFixture(t)
	fx := dbfx.New(f.pool, f.workspaceID, f.userID)
	if err := issuestatus.Ensure(ctx, svc.Queries, util.MustParseUUID(f.workspaceID)); err != nil {
		t.Fatal(err)
	}

	// Seed an unsettled delegated-failure recovery comment, then park the issue
	// in backlog (parks_agent = true).
	preToggleFailedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)
	preTarget, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, preToggleFailedID)
	if err != nil || preTarget == nil || !created {
		t.Fatalf("seed pre-toggle recovery: created=%v err=%v", created, err)
	}
	fx.Exec(t, `UPDATE issue SET status = 'backlog' WHERE id = $1`, f.issueID)

	if f.pending(t, svc, preTarget.comment.ID) {
		t.Fatal("parked backlog recovery must not be selected before toggle")
	}
	sweepDelegatedFailureRecoveries(t, svc)
	if n := f.recoveryTasks(t, preToggleFailedID); n != 0 {
		t.Fatalf("recovery tasks while parked = %d, want 0", n)
	}

	// Admin flips backlog from parked -> auto-start without touching the issue.
	fx.Exec(t, `UPDATE issue_status SET parks_agent = FALSE WHERE workspace_id = $1 AND key = 'backlog'`, f.workspaceID)

	// Across multiple sweep cycles and direct dispatch, the pre-toggle signal
	// stays excluded.
	for cycle := 1; cycle <= 2; cycle++ {
		if f.pending(t, svc, preTarget.comment.ID) {
			t.Fatalf("cycle %d: pre-toggle recovery selected by sweep after unparking backlog", cycle)
		}
		sweepDelegatedFailureRecoveries(t, svc)
		if n := f.recoveryTasks(t, preToggleFailedID); n != 0 {
			t.Fatalf("cycle %d: pre-toggle recovery enqueued %d tasks after unparking backlog, want 0", cycle, n)
		}
	}
	loadedIssue, err := svc.Queries.GetIssue(ctx, util.MustParseUUID(f.issueID))
	if err != nil {
		t.Fatalf("reload issue: %v", err)
	}
	allowed, err := canDispatchDelegatedFailureRecoveryAt(ctx, svc.Queries, loadedIssue, preTarget.comment.CreatedAt.Time)
	if err != nil || allowed {
		t.Fatalf("canDispatchDelegatedFailureRecoveryAt(pre-toggle) = (%v, %v), want (false, nil)", allowed, err)
	}

	// A fresh delegated failure recorded AFTER backlog became auto-start MUST
	// dispatch on sweep while the pre-toggle failure remains untouched.
	postToggleFailedID := f.insertWorkerTask(t, "failed", "comment", 1, 2)
	postTarget, created, err := svc.ensureDelegatedFailureRecoveryComment(ctx, postToggleFailedID)
	if err != nil || postTarget == nil || !created {
		t.Fatalf("seed post-toggle recovery: created=%v err=%v", created, err)
	}
	if !f.pending(t, svc, postTarget.comment.ID) {
		t.Fatal("post-toggle recovery in auto-start backlog must be selected by sweep")
	}
	sweepDelegatedFailureRecoveries(t, svc)
	if n := f.recoveryTasks(t, postToggleFailedID); n != 1 {
		t.Fatalf("post-toggle recovery tasks = %d, want 1", n)
	}
	if n := f.recoveryTasks(t, preToggleFailedID); n != 0 {
		t.Fatalf("pre-toggle recovery tasks after post-toggle sweep = %d, want 0", n)
	}
}
