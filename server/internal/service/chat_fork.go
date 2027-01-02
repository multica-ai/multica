package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

const NativeChatForkTaskContext = `{"native_chat_fork":true}`

func isNativeChatForkTask(task db.AgentTaskQueue) bool {
	if !task.ChatSessionID.Valid || len(task.Context) == 0 {
		return false
	}
	var marker struct {
		NativeChatFork bool `json:"native_chat_fork"`
	}
	return json.Unmarshal(task.Context, &marker) == nil && marker.NativeChatFork
}

// settleNativeChatFork runs in the same transaction as the terminal task write.
func settleNativeChatFork(ctx context.Context, q *db.Queries, task db.AgentTaskQueue) error {
	child, err := q.GetChatSession(ctx, task.ChatSessionID)
	if err != nil {
		return fmt.Errorf("load pending chat fork: %w", err)
	}
	if child.ForkInitializationTaskID != task.ID || !child.ForkedFromChatID.Valid {
		return errors.New("terminal task does not own the pending chat fork")
	}
	if task.Status == "completed" {
		if !task.SessionID.Valid || uuid.Validate(task.SessionID.String) != nil {
			return errors.New("native chat fork did not return a valid child session")
		}
		if _, err := q.CompletePendingChatFork(ctx, db.CompletePendingChatForkParams{
			DestinationChatID: child.ID, TaskID: task.ID,
			SessionID: task.SessionID,
		}); err != nil {
			return fmt.Errorf("complete pending chat fork: %w", err)
		}
		if err := q.CopyChatForkMessages(ctx, db.CopyChatForkMessagesParams{
			DestinationChatID: child.ID, SourceChatID: child.ForkedFromChatID, SnapshotAt: task.CreatedAt,
		}); err != nil {
			return fmt.Errorf("copy visible chat fork history: %w", err)
		}
	} else {
		// A pending child has no visible messages, but its run and logs may
		// contain private data. Clear them before dropping the chat link.
		if err := purgeChatSessionTaskContent(ctx, q, child); err != nil {
			return err
		}
		if err := q.DetachTasksFromChatSession(ctx, child.ID); err != nil {
			return fmt.Errorf("detach pending chat fork task: %w", err)
		}
		deleted, err := q.DeletePendingChatFork(ctx, db.DeletePendingChatForkParams{
			DestinationChatID: child.ID, TaskID: task.ID,
		})
		if err != nil {
			return fmt.Errorf("discard pending chat fork: %w", err)
		}
		if deleted != 1 {
			return errors.New("pending chat fork changed during cleanup")
		}
	}
	_, err = q.ReleaseChatForkSnapshot(ctx, db.ReleaseChatForkSnapshotParams{
		SourceChatID: child.ForkedFromChatID, TaskID: task.ID,
	})
	return err
}
