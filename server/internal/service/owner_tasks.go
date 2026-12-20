package service

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// TaskDeletePageSize bounds one task page: the ids held in this process, the
// array parameter sent back to Postgres, and the row count of a single DELETE.
// One owner's task set is not bounded by anything (a busy agent can own
// millions of historical rows), so it is never materialized at once
// (MUL-5999). A variable only so paging tests can cross a page boundary
// without seeding thousands of rows; nothing outside tests assigns it.
var TaskDeletePageSize int32 = 1000

// taskDeleteVerifyPasses caps how many times a single owner may be swept.
//
// Pass 1 removes what is there; pass 2 confirms the owner came back empty. This
// is a cheap self-check, NOT the concurrency guarantee: a task inserted after
// the final empty scan and before COMMIT would not be caught by any number of
// passes. What closes that window is the fence every task write takes
// (lock_task_owner_rows, migration 284) against the owner lock the caller
// holds. The passes exist so that anything that bypassed the fence is either
// cleaned up or turns into a failed, rolled-back delete rather than rows left
// behind.
const taskDeleteVerifyPasses = 3

// TaskOwner is one path through which a task belongs to a parent row: its
// agent, its issue or its runtime. Each one's cascade to agent_task_queue is a
// legacy foreign key that MUL-11569 drops, so deleting an owner deletes its
// tasks through DeleteOwnerTasks (inside the delete's own transaction) or
// PurgeOwnerTasks (a committed page at a time ahead of it).
//
// The page queries take one owner key and a keyset cursor, and lock the rows
// FOR UPDATE: a single-key equality is the only form the planner keeps
// index-driven whatever the distribution, the keyset bounds the scan and not
// just the result, and under READ COMMITTED the lock re-checks ownership, so a
// task a concurrent commit moved elsewhere is skipped (see
// ListTaskIDsByAgentPage).
type TaskOwner struct {
	Label     string
	FirstPage func(ctx context.Context, q *db.Queries, owner pgtype.UUID, limit int32) ([]pgtype.UUID, error)
	Page      func(ctx context.Context, q *db.Queries, owner, cursor pgtype.UUID, limit int32) ([]pgtype.UUID, error)
}

// The three task owners: an agent's, an issue's and a runtime's tasks.
var (
	AgentTasks = TaskOwner{
		Label: "agent",
		FirstPage: func(ctx context.Context, q *db.Queries, owner pgtype.UUID, limit int32) ([]pgtype.UUID, error) {
			return q.ListTaskIDsByAgentFirstPage(ctx, db.ListTaskIDsByAgentFirstPageParams{AgentID: owner, Limit: limit})
		},
		Page: func(ctx context.Context, q *db.Queries, owner, cursor pgtype.UUID, limit int32) ([]pgtype.UUID, error) {
			return q.ListTaskIDsByAgentPage(ctx, db.ListTaskIDsByAgentPageParams{AgentID: owner, ID: cursor, Limit: limit})
		},
	}
	IssueTasks = TaskOwner{
		Label: "issue",
		FirstPage: func(ctx context.Context, q *db.Queries, owner pgtype.UUID, limit int32) ([]pgtype.UUID, error) {
			return q.ListTaskIDsByIssueFirstPage(ctx, db.ListTaskIDsByIssueFirstPageParams{IssueID: owner, Limit: limit})
		},
		Page: func(ctx context.Context, q *db.Queries, owner, cursor pgtype.UUID, limit int32) ([]pgtype.UUID, error) {
			return q.ListTaskIDsByIssuePage(ctx, db.ListTaskIDsByIssuePageParams{IssueID: owner, ID: cursor, Limit: limit})
		},
	}
	RuntimeTasks = TaskOwner{
		Label: "runtime",
		FirstPage: func(ctx context.Context, q *db.Queries, owner pgtype.UUID, limit int32) ([]pgtype.UUID, error) {
			return q.ListTaskIDsByRuntimeFirstPage(ctx, db.ListTaskIDsByRuntimeFirstPageParams{RuntimeID: owner, Limit: limit})
		},
		Page: func(ctx context.Context, q *db.Queries, owner, cursor pgtype.UUID, limit int32) ([]pgtype.UUID, error) {
			return q.ListTaskIDsByRuntimePage(ctx, db.ListTaskIDsByRuntimePageParams{RuntimeID: owner, ID: cursor, Limit: limit})
		},
	}
)

// DeleteOwnerTasks deletes every task one owner holds, with everything that
// hangs off them (DetachTaskBatchReferences, DeleteTaskBatch), inside the
// caller's transaction, a keyset page at a time. It is the explicit
// replacement for the cascade from the owner to agent_task_queue and on to
// task_message, task_usage and task_token.
//
// It is only complete under a fence: the caller must hold a lock that keeps
// new tasks off the owner until it commits. Every task write calls
// lock_task_owner_rows, which takes FOR KEY SHARE on the task's agent, issue
// and runtime, so FOR UPDATE on the owner row (as LockIssueForDelete takes) is
// one; teardown's lock on the workspace row is another.
func DeleteOwnerTasks(ctx context.Context, qtx *db.Queries, owner TaskOwner, ownerID pgtype.UUID) error {
	return sweepTasksForOwner(ctx, owner.Label, ownerID,
		func(ctx context.Context, id pgtype.UUID, limit int32) ([]pgtype.UUID, error) {
			return owner.FirstPage(ctx, qtx, id, limit)
		},
		func(ctx context.Context, id, cursor pgtype.UUID, limit int32) ([]pgtype.UUID, error) {
			return owner.Page(ctx, qtx, id, cursor, limit)
		},
		qtx.DetachTaskBatchReferences, qtx.DeleteTaskBatch)
}

// sweepTasksForOwner deletes one owner's tasks, then re-verifies that owner.
//
// Each pass walks the owner's tasks by keyset and deletes each page. A pass that
// deletes nothing means the owner is clean. A later pass that still finds tasks
// means something reached agent_task_queue without going through the fence, which
// is logged and retried; exhausting the passes fails the whole delete rather
// than committing with tasks left behind.
func sweepTasksForOwner(
	ctx context.Context,
	label string,
	ownerID pgtype.UUID,
	taskFirstPage func(context.Context, pgtype.UUID, int32) ([]pgtype.UUID, error),
	taskPage func(context.Context, pgtype.UUID, pgtype.UUID, int32) ([]pgtype.UUID, error),
	detach func(context.Context, []pgtype.UUID) error,
	deletePage func(context.Context, []pgtype.UUID) error,
) error {
	for pass := 1; pass <= taskDeleteVerifyPasses; pass++ {
		deleted := 0
		taskIDs, err := taskFirstPage(ctx, ownerID, TaskDeletePageSize)
		if err != nil {
			return fmt.Errorf("list tasks by %s: %w", label, err)
		}
		for len(taskIDs) > 0 {
			if err := detach(ctx, taskIDs); err != nil {
				return fmt.Errorf("detach task page references: %w", err)
			}
			if err := deletePage(ctx, taskIDs); err != nil {
				return fmt.Errorf("delete task page: %w", err)
			}
			deleted += len(taskIDs)
			if taskIDs, err = taskPage(ctx, ownerID, taskIDs[len(taskIDs)-1], TaskDeletePageSize); err != nil {
				return fmt.Errorf("list tasks by %s: %w", label, err)
			}
		}
		if deleted == 0 {
			return nil
		}
		if pass > 1 {
			slog.Warn("task delete swept tasks that appeared after the owner was fenced",
				"owner_kind", label, "owner_id", util.UUIDToString(ownerID), "pass", pass, "deleted", deleted)
		}
	}
	return fmt.Errorf("tasks kept appearing for %s %s after %d sweep passes; refusing to commit a partial delete",
		label, util.UUIDToString(ownerID), taskDeleteVerifyPasses)
}

// PurgeOwnerTasks deletes one owner's tasks with DeleteOwnerTasks' statements,
// one keyset page per transaction that inBatch opens and commits. Nothing here
// fences writers and pages already committed stay deleted, so it only ever
// runs ahead of a delete whose own transaction fences the owner and sweeps it
// again (DeleteOwnerTasks): it takes the bulk of the work out of that
// transaction, not the responsibility for completeness.
func PurgeOwnerTasks(ctx context.Context, owner TaskOwner, ownerID pgtype.UUID, inBatch func(context.Context, func(*db.Queries) error) error) error {
	var cursor pgtype.UUID
	for {
		var page []pgtype.UUID
		if err := inBatch(ctx, func(qtx *db.Queries) error {
			var err error
			if cursor.Valid {
				page, err = owner.Page(ctx, qtx, ownerID, cursor, TaskDeletePageSize)
			} else {
				page, err = owner.FirstPage(ctx, qtx, ownerID, TaskDeletePageSize)
			}
			if err != nil {
				return fmt.Errorf("list tasks by %s: %w", owner.Label, err)
			}
			if len(page) == 0 {
				return nil
			}
			if err := qtx.DetachTaskBatchReferences(ctx, page); err != nil {
				return fmt.Errorf("detach task page references: %w", err)
			}
			if err := qtx.DeleteTaskBatch(ctx, page); err != nil {
				return fmt.Errorf("delete task page: %w", err)
			}
			return nil
		}); err != nil {
			return err
		}
		if len(page) == 0 {
			return nil
		}
		cursor = page[len(page)-1]
	}
}
