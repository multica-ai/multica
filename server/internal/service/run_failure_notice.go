package service

import (
	"fmt"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/pkg/redact"
)

// RunFailureNotice is the text that stands for a terminal run failure wherever
// a later run reads it back. It names the run and its failure class, never the
// error text. An error can quote back the request a provider rejected; written
// into a thread the next run reads, it would make the provider reject that run
// too, and every run after it. The full error stays on the run record
// (agent_task_queue.error).
func RunFailureNotice(taskID pgtype.UUID, failureReason string) string {
	reason := "agent_error"
	if failureReason != "" {
		reason = truncateForSummary(redact.Text(failureReason), triggerSummaryMaxLen)
	}
	return fmt.Sprintf(
		"Run `%s` failed (`%s`). Its error is on the run record, not in this message. Work done before the failure may already have taken effect; check the current state before repeating write operations.",
		util.UUIDToString(taskID), reason,
	)
}

// ChatTextForModel is a stored chat message's text as a model may read it. A
// failed turn's content is the run's error, kept for people in the chat UI;
// models get RunFailureNotice instead.
func ChatTextForModel(content string, taskID pgtype.UUID, failureReason pgtype.Text) string {
	if failureReason.Valid && failureReason.String != "" {
		return RunFailureNotice(taskID, failureReason.String)
	}
	return content
}
