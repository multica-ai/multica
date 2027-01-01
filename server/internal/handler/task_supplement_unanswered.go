package handler

import (
	"context"
	"log/slog"
	"sort"

	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

// withUnansweredSteers adds member guidance that a completed run never
// answered to the comments the completion reconciler replays.
//
// A member reply that steers a running turn is bound to that turn, and the
// reconciler skips it because the turn is expected to answer it. When the
// guidance arrives while the agent is only writing its final answer, the
// provider accepts it, the receipt says delivered, and the turn ends without
// acting on it or replying. Nothing then answers the member.
//
// Only a completed run qualifies: a failed or cancelled run is visible to the
// member, who can retry it, and a retry must not race a replay. Guidance
// counts as answered once the run posted any comment at or after its delivery,
// including the completion fallback comment, which is written before
// reconciliation runs. A follow-up run is triggered by the guidance itself, so
// its own completion never replays it again.
func (h *Handler) withUnansweredSteers(ctx context.Context, task *db.AgentTaskQueue, comments []db.Comment) []db.Comment {
	if task == nil || task.Status != "completed" || !task.IssueID.Valid {
		return comments
	}
	late, err := h.Queries.ListUnansweredSteeredMemberComments(ctx, db.ListUnansweredSteeredMemberCommentsParams{
		TaskID:  task.ID,
		IssueID: task.IssueID,
	})
	if err != nil {
		slog.Warn("reconcile comments on completion: list unanswered steered comments failed",
			"task_id", uuidToString(task.ID), "error", err)
		return comments
	}
	if len(late) == 0 {
		return comments
	}
	seen := make(map[string]struct{}, len(comments))
	for _, c := range comments {
		seen[uuidToString(c.ID)] = struct{}{}
	}
	merged := append([]db.Comment{}, comments...)
	for _, c := range late {
		if _, ok := seen[uuidToString(c.ID)]; ok {
			continue
		}
		merged = append(merged, c)
		slog.Info("reconcile comments on completion: replaying guidance the run never answered",
			"task_id", uuidToString(task.ID), "comment_id", uuidToString(c.ID))
	}
	// The reconciler replays oldest first so later comments coalesce onto the
	// follow-up the first one creates.
	sort.SliceStable(merged, func(i, j int) bool {
		a, b := merged[i].CreatedAt.Time, merged[j].CreatedAt.Time
		if !a.Equal(b) {
			return a.Before(b)
		}
		return uuidToString(merged[i].ID) < uuidToString(merged[j].ID)
	})
	return merged
}
