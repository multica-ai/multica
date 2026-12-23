package service

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/redact"
)

// owedFinalReply returns the comment the platform still has to post for a
// completed issue run, made from its final output, or "" when the run owes none:
// the agent commented during the run, or had nothing to say. CompleteTask posts
// it after the run is already marked completed; until then the run's request is
// not finished (see LoadRequestRuns).
//
// certain is false when a check failed. The output is still worth showing then,
// although the run may not owe it.
func owedFinalReply(ctx context.Context, q *db.Queries, task db.AgentTaskQueue) (content string, certain bool) {
	if !task.IssueID.Valid {
		return "", true
	}
	certain = true
	checkFailed := func(check string, err error) {
		slog.Warn("final reply: check failed",
			"check", check,
			"task_id", util.UUIDToString(task.ID),
			"issue_id", util.UUIDToString(task.IssueID),
			"agent_id", util.UUIDToString(task.AgentID),
			"error", err,
		)
	}

	commented, err := q.HasAgentCommentedSince(ctx, db.HasAgentCommentedSinceParams{
		IssueID:  task.IssueID,
		AuthorID: task.AgentID,
		Since:    task.StartedAt,
	})
	if err != nil {
		checkFailed("agent commented", err)
		certain = false
	} else if commented {
		return "", true
	}
	noAction, err := HasSquadLeaderNoActionEvaluationForTask(ctx, q, task)
	if err != nil {
		checkFailed("squad leader no_action", err)
		certain = false
	} else if noAction {
		return "", true
	}
	// A scheduled check or repeating raw-event wakeup that found nothing worth a
	// reply ends with a check-in instead of a comment (see
	// IssueWakeupService.CheckIn), unless a follow-up comment was appended to
	// the running turn. When that is unknown, the reply is posted.
	if HasWakeupCheckin(task) {
		steered, err := q.TaskHasSupplement(ctx, task.ID)
		if err != nil {
			checkFailed("supplements", err)
		} else if !steered {
			return "", certain
		}
	}

	var payload protocol.TaskCompletedPayload
	if err := json.Unmarshal(task.Result, &payload); err != nil || payload.Output == "" {
		return "", certain
	}
	// An agent that emitted its whole answer as one escaped blob gets its
	// literal `\n` decoded; formatted output is stored verbatim. See
	// util.DecodeEscapedAgentOutput for the exact contract.
	body := util.DecodeEscapedAgentOutput(payload.Output)
	if task.TriggerCommentID.Valid && isTrivialDoneOutput(body) {
		slog.Warn("suppressing trivial comment-trigger fallback output",
			"task_id", util.UUIDToString(task.ID),
			"issue_id", util.UUIDToString(task.IssueID),
			"agent_id", util.UUIDToString(task.AgentID),
		)
		return "", certain
	}
	// Redact first, then bound: a runaway raw-stream Output (GH #5455) must
	// never reach the issue thread, even as a clipped excerpt.
	return truncateFallbackCommentBody(redact.Prose(body), maxSynthesizedFallbackCommentRunes), certain
}
