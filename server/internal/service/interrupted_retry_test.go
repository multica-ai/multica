package service

import (
	"context"
	"testing"

	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestInterruptedRetryLiveOwner(t *testing.T) {
	for _, entry := range []string{"fail", "sweep"} {
		for _, status := range []string{"running", "waiting_local_directory", "completed"} {
			t.Run(entry+"/"+status, func(t *testing.T) {
				f, _, issue, agent := wakeFixture(t)
				ctx := context.Background()
				row, err := f.q.GetAgent(ctx, parseTestUUID(t, agent))
				if err != nil {
					t.Fatal(err)
				}
				parentStatus := "running"
				if entry == "sweep" {
					parentStatus = "failed"
				}
				id := f.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": row.RuntimeID, "status": parentStatus, "attempt": 1, "max_attempts": 2, "failure_reason": "timeout"})
				f.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": row.RuntimeID, "status": status})
				if entry == "fail" {
					_, err = f.svc.TaskSvc.FailTask(ctx, parseTestUUID(t, id), "workspace routing discovery timed out", "", "", "", "timeout", false, "", "")
				} else {
					parent, e := f.q.GetAgentTask(ctx, parseTestUUID(t, id))
					if e != nil {
						t.Fatal(e)
					}
					_, err = f.svc.TaskSvc.MaybeRetryFailedTask(ctx, parent)
				}
				if err != nil {
					t.Fatal(err)
				}
				want := 0
				if status == "completed" {
					want = 1
				}
				if n := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE parent_task_id=$1", id); n != want {
					t.Fatalf("retry children with %s owner: got %d, want %d", status, n, want)
				}
			})
		}
	}
}

func TestInterruptedRetryOtherThreadDoesNotBlock(t *testing.T) {
	f, _, issue, agent := wakeFixture(t)
	ctx := context.Background()
	row, err := f.q.GetAgent(ctx, parseTestUUID(t, agent))
	if err != nil {
		t.Fatal(err)
	}
	thread := f.Comment(t, util.UUIDToString(issue), "Another discussion")
	id := f.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": row.RuntimeID, "status": "failed", "attempt": 1, "max_attempts": 2, "failure_reason": "timeout"})
	owner := f.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": row.RuntimeID, "status": "running", "trigger_comment_id": thread})
	if n := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE id=$1 AND comment_thread_id=$2", owner, thread); n != 1 {
		t.Fatal("owner fixture must belong to the other discussion")
	}
	parent, err := f.q.GetAgentTask(ctx, parseTestUUID(t, id))
	if err != nil {
		t.Fatal(err)
	}
	if retry, err := f.svc.TaskSvc.MaybeRetryFailedTask(ctx, parent); err != nil || retry == nil {
		t.Fatalf("another discussion blocked recovery: %v", err)
	}
}

func TestInterruptedRetryLegacyTextDoesNotAuthorizeRecovery(t *testing.T) {
	for _, raw := range []string{"workspace routing discovery timed out", "workspace routing discovery timed out; retry suppressed: process cleanup/reap not confirmed"} {
		t.Run(raw, func(t *testing.T) {
			f, _, issue, agent := wakeFixture(t)
			ctx := context.Background()
			row, err := f.q.GetAgent(ctx, parseTestUUID(t, agent))
			if err != nil {
				t.Fatal(err)
			}
			id := f.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": row.RuntimeID, "status": "running", "attempt": 1, "max_attempts": 2})
			if _, err := f.svc.TaskSvc.FailTask(ctx, parseTestUUID(t, id), raw, "", "", "", "agent_error.unknown", false, "", ""); err != nil {
				t.Fatal(err)
			}
			if n := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE parent_task_id=$1", id); n != 0 {
				t.Fatalf("legacy text authorized %d retries", n)
			}
		})
	}
}

func TestInterruptedRetryParentReplayAndEvidence(t *testing.T) {
	for _, entry := range []string{"fail", "sweep"} {
		t.Run(entry, func(t *testing.T) {
			f, _, issue, agent := wakeFixture(t)
			ctx := context.Background()
			row, err := f.q.GetAgent(ctx, parseTestUUID(t, agent))
			if err != nil {
				t.Fatal(err)
			}
			status := "running"
			if entry == "sweep" {
				status = "failed"
			}
			work := t.TempDir()
			const raw = "workspace routing discovery timed out"
			id := f.Task(t, agent, testutil.Cols{"issue_id": issue, "runtime_id": row.RuntimeID, "status": status, "attempt": 1, "max_attempts": 2, "failure_reason": "timeout", "error": raw, "session_id": "retained-session", "work_dir": work})
			var parent db.AgentTaskQueue
			if entry == "fail" {
				p, e := f.svc.TaskSvc.FailTask(ctx, parseTestUUID(t, id), raw, "retained-session", work, "", "timeout", false, "", "")
				if e != nil {
					t.Fatal(e)
				}
				parent = *p
			} else {
				parent, err = f.q.GetAgentTask(ctx, parseTestUUID(t, id))
				if err != nil {
					t.Fatal(err)
				}
				if _, err = f.svc.TaskSvc.MaybeRetryFailedTask(ctx, parent); err != nil {
					t.Fatal(err)
				}
			}
			var childID string
			if err := f.Pool.QueryRow(ctx, "SELECT id FROM agent_task_queue WHERE retry_of_task_id=$1", id).Scan(&childID); err != nil {
				t.Fatal(err)
			}
			child, err := f.q.GetAgentTask(ctx, parseTestUUID(t, childID))
			if err != nil {
				t.Fatal(err)
			}
			if child.Attempt != 2 || child.MaxAttempts != 2 || child.WorkDir.String != work || child.SessionID.String != "retained-session" {
				t.Fatalf("retry lost workdir/session/budget: %+v", child)
			}
			f.Exec(t, "UPDATE agent_task_queue SET status='failed', failure_reason='timeout', error=$2 WHERE id=$1", child.ID, raw)
			child.Status = "failed"
			if retry, err := f.svc.TaskSvc.MaybeRetryFailedTask(ctx, child); err != nil || retry != nil {
				t.Fatalf("exhausted child retried: %+v, %v", retry, err)
			}
			if retry, err := f.svc.TaskSvc.MaybeRetryFailedTask(ctx, parent); err != nil || retry != nil {
				t.Fatalf("replayed parent restarted recovery: %+v, %v", retry, err)
			}
			if n := f.Count(t, "SELECT count(*) FROM agent_task_queue WHERE parent_task_id=$1", id); n != 1 {
				t.Fatalf("got %d retry siblings", n)
			}
			retained, err := f.q.GetAgentTask(ctx, parent.ID)
			if err != nil || retained.Error.String != raw || retained.WorkDir.String != work {
				t.Fatalf("original failure evidence lost: %+v, %v", retained, err)
			}
		})
	}
}
