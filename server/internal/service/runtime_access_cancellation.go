package service

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/transcript"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// PrepareRuntimeAccessCancellation makes chat settlement durable in the same
// transaction as access revocation. The caller already holds the affected
// session and task locks. No events or nested transactions may run here.
//
// Every chat gets the existing finalize marker, so a crash after commit cannot
// strand its input. Started, empty turns wait for cancel-ack (or the sweeper's
// grace period); all others can use FinalizeDeferredCancelledChat immediately
// after commit. That single idempotent finalizer owns transcript messages,
// attachment detachment and persisted draft restores for disconnected clients.
func PrepareRuntimeAccessCancellation(ctx context.Context, qtx *db.Queries, tasks []db.AgentTaskQueue) ([]pgtype.UUID, error) {
	return prepareRuntimeAccessCancellation(ctx, qtx, tasks, true)
}

// PrepareRuntimeAccessCancellationDeferredAutopilot runs
// PrepareRuntimeAccessCancellation without locking autopilot_run /
// autopilot_quota_period so composite callers (such as member removal across
// multiple shared runtimes) can settle all autopilot runs once before commit.
func PrepareRuntimeAccessCancellationDeferredAutopilot(ctx context.Context, qtx *db.Queries, tasks []db.AgentTaskQueue) ([]pgtype.UUID, error) {
	return prepareRuntimeAccessCancellation(ctx, qtx, tasks, false)
}

func prepareRuntimeAccessCancellation(ctx context.Context, qtx *db.Queries, tasks []db.AgentTaskQueue, settleAutopilot bool) ([]pgtype.UUID, error) {
	taskIDs := make([]pgtype.UUID, 0, len(tasks))
	for _, task := range tasks {
		taskIDs = append(taskIDs, task.ID)
	}
	// Access revocation must not leave guidance able to create another run,
	// including when its delivery acknowledgement arrives after cancellation.
	if err := qtx.WithdrawChatTaskSupplementsByTasks(ctx, taskIDs); err != nil {
		return nil, err
	}
	if err := SettleTerminalTaskStateDeferredAutopilot(ctx, qtx, tasks...); err != nil {
		return nil, err
	}
	var ready []pgtype.UUID
	for _, task := range tasks {
		if !task.ChatSessionID.Valid {
			continue
		}
		if err := qtx.AdvanceCancelledChatSessionPointer(ctx, task.ID); err != nil {
			return nil, fmt.Errorf("advance cancelled chat pointer: %w", err)
		}
		if err := qtx.AdvanceCancelledChatSessionAgentState(ctx, task.ID); err != nil {
			return nil, fmt.Errorf("advance cancelled chat agent state: %w", err)
		}
		if _, err := qtx.MarkChatFinalizeDeferred(ctx, task.ID); err != nil {
			return nil, fmt.Errorf("mark revoked chat for settlement: %w", err)
		}
		if task.StartedAt.Valid {
			hasMessages, err := transcript.HasMessages(ctx, qtx, task.ID)
			if err != nil {
				return nil, fmt.Errorf("read revoked chat output: %w", err)
			}
			if !hasMessages {
				channelIngested, err := qtx.TaskHasChannelIngestedMessages(ctx, chatInputOwnerID(task))
				if err != nil {
					return nil, fmt.Errorf("read revoked chat provenance: %w", err)
				}
				if !channelIngested {
					continue
				}
			}
		}
		ready = append(ready, task.ID)
	}
	if settleAutopilot && len(tasks) > 0 {
		if err := SettleAutopilotRunsForTerminalTasks(ctx, qtx, tasks...); err != nil {
			return nil, err
		}
	}
	return ready, nil
}
