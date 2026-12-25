package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/redact"
)

// TaskOutputStore uses the existing attachment store. Readback is required:
// an upload acknowledgement alone does not establish a usable deliverable.
type TaskOutputStore interface {
	Upload(context.Context, string, []byte, string, string) (string, error)
	GetReader(context.Context, string) (io.ReadCloser, error)
	KeyFromURL(string) string
}

const taskOutputInlineRunes = 1800

const legacyOversizedTaskOutputNotice = oversizedFallbackCommentNotice

func taskOutputFilename(taskID pgtype.UUID) string {
	return "task-result-" + util.UUIDToString(taskID) + ".md"
}

// FinalReplyAttachmentID is the attachment id for a run's delivered result.
// It is derived from the run, so a retry cannot create a second copy.
func FinalReplyAttachmentID(taskID pgtype.UUID) pgtype.UUID {
	return pgtype.UUID{Bytes: uuid.NewSHA1(taskID.Bytes, []byte("final reply attachment")), Valid: true}
}

// taskOutputBody extracts the assistant's answer from a completed run's stored
// result. Gateway envelopes are unwrapped so transport metadata never becomes
// the answer, and an unsuccessful envelope is an error rather than a success.
func taskOutputBody(result []byte) (string, error) {
	var payload protocol.TaskCompletedPayload
	// A legacy or manually created completed row may have no stored result.
	// It has nothing to deliver; it must not make issue settlement fail.
	if len(bytes.TrimSpace(result)) == 0 || json.Unmarshal(result, &payload) != nil {
		return "", nil
	}
	body := payload.Output
	// Older daemons forwarded the Gateway envelope verbatim. Repair that at
	// the server boundary as well, without waiting for every runtime to update.
	if parsed, ok := protocol.ParseOpenclawResult([]byte(strings.TrimSpace(body))); ok {
		if parsed.Failure != "" || parsed.Meta.Aborted {
			return "", fmt.Errorf("unsuccessful OpenClaw terminal output")
		}
		var err error
		body, err = parsed.Text()
		if err != nil {
			return "", err
		}
	}
	return redact.Prose(util.SanitizeTextForPostgres(util.DecodeEscapedAgentOutput(body))), nil
}

type preparedTaskOutput struct {
	content    string
	attachment *db.CreateAttachmentParams
	large      bool
}

// prepareTaskOutput turns a redacted answer into what the issue will show:
// short answers inline, long answers as a concise comment plus a stored,
// readback-verified Markdown file of the complete result.
func (s *TaskService) prepareTaskOutput(ctx context.Context, task db.AgentTaskQueue, workspaceID pgtype.UUID, body string) (preparedTaskOutput, error) {
	if utf8.RuneCountInString(body) <= taskOutputInlineRunes {
		return preparedTaskOutput{content: body}, nil
	}
	if s.OutputStorage == nil {
		return preparedTaskOutput{}, fmt.Errorf("task output attachment storage is unavailable")
	}
	data := []byte(body)
	digest := sha256.Sum256(data)
	filename := taskOutputFilename(task.ID)
	// Content-addressed keys make retries safe after a transaction rollback
	// or lost acknowledgement. They never overwrite another result.
	key := fmt.Sprintf("task-results/%s/%s/%x.md", util.UUIDToString(workspaceID), util.UUIDToString(task.ID), digest)
	link, err := s.OutputStorage.Upload(ctx, key, data, "text/markdown; charset=utf-8", filename)
	if err != nil {
		return preparedTaskOutput{}, fmt.Errorf("persist task output: %w", err)
	}
	reader, err := s.OutputStorage.GetReader(ctx, s.OutputStorage.KeyFromURL(link))
	if err != nil {
		return preparedTaskOutput{}, fmt.Errorf("verify task output: %w", err)
	}
	hash := sha256.New()
	n, readErr := io.Copy(hash, io.LimitReader(reader, int64(len(data))+1))
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil || n != int64(len(data)) || !bytes.Equal(hash.Sum(nil), digest[:]) {
		return preparedTaskOutput{}, fmt.Errorf("task output readback did not match the uploaded result")
	}
	attachmentID := FinalReplyAttachmentID(task.ID)
	attachment := &db.CreateAttachmentParams{
		ID:           attachmentID,
		WorkspaceID:  workspaceID,
		IssueID:      task.IssueID,
		UploaderType: "agent",
		UploaderID:   task.AgentID,
		Filename:     filename,
		Url:          link,
		ContentType:  "text/markdown; charset=utf-8",
		SizeBytes:    int64(len(data)),
		TaskID:       task.ID,
	}
	return preparedTaskOutput{
		content:    taskOutputSummary(body, util.AttachmentDownloadPath(util.UUIDToString(attachmentID))),
		attachment: attachment,
		large:      true,
	}, nil
}

// settleRecoveredFinalReply closes a pending final-reply reservation when
// recovery delivers a result the completion left waiting. A task that was
// already settled has no reservation and is left unchanged.
func settleRecoveredFinalReply(ctx context.Context, q *db.Queries, task db.AgentTaskQueue, commentID pgtype.UUID) error {
	requestID, err := q.MarkOwedReplyPosted(ctx, db.MarkOwedReplyPostedParams{
		IssueID: task.IssueID, CommentID: commentID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = q.SupersedePendingReports(ctx, db.SupersedePendingReportsParams{
		IssueID: task.IssueID, RequestTaskID: requestID, RunIds: []pgtype.UUID{task.ID},
	})
	return err
}

type TaskOutputRecovery struct {
	TaskID         string `json:"task_id"`
	CommentID      string `json:"comment_id,omitempty"`
	Created        bool   `json:"created"`
	WouldCreate    bool   `json:"would_create"`
	Characters     int    `json:"characters"`
	Attachment     bool   `json:"attachment"`
	DryRun         bool   `json:"dry_run"`
	UpdatedInPlace bool   `json:"updated_in_place,omitempty"`
}

// RecoverIssueTaskOutput replays delivery, never execution or mention routing.
// The existing task row serializes recovery requests. A retained result is the
// recovery source, so no execution-log transcript is reconstructed or exposed.
func (s *TaskService) RecoverIssueTaskOutput(ctx context.Context, issueID, taskID pgtype.UUID, dryRun bool) (TaskOutputRecovery, error) {
	out := TaskOutputRecovery{TaskID: util.UUIDToString(taskID), DryRun: dryRun}
	var task db.AgentTaskQueue
	var delivered *db.Comment
	var deliveredUpdated bool
	var deliveredIssueRevision int64
	err := s.runInTx(ctx, func(q *db.Queries) error {
		if !dryRun {
			// This is the queue's existing per-task write lock, also used to
			// serialize supplement binding against terminal writes.
			if _, err := q.LockTaskForSupplementBind(ctx, taskID); err != nil {
				return err
			}
		}
		var err error
		task, err = q.GetAgentTask(ctx, taskID)
		if err != nil || task.IssueID != issueID {
			return pgx.ErrNoRows
		}
		if task.Status != "completed" {
			return fmt.Errorf("only completed task outputs can be recovered")
		}
		body, err := taskOutputBody(task.Result)
		if err != nil {
			return err
		}
		out.Characters = utf8.RuneCountInString(body)
		out.Attachment = out.Characters > taskOutputInlineRunes
		if strings.TrimSpace(body) == "" {
			return nil
		}
		issue, err := q.GetIssue(ctx, issueID)
		if err != nil {
			return err
		}
		existing, lookupErr := q.LatestLiveAgentCommentForTask(ctx, db.LatestLiveAgentCommentForTaskParams{
			IssueID: issueID, WorkspaceID: issue.WorkspaceID, TaskID: taskID,
		})
		if lookupErr != nil && lookupErr != pgx.ErrNoRows {
			return lookupErr
		}
		hasExisting := lookupErr == nil
		if hasExisting && existing.Content != legacyOversizedTaskOutputNotice {
			if !out.Attachment || existing.Content == body {
				out.CommentID = util.UUIDToString(existing.ID)
				return nil
			}
			attachments, err := q.ListAttachmentsByCommentIDs(ctx, db.ListAttachmentsByCommentIDsParams{
				Column1: []pgtype.UUID{existing.ID}, WorkspaceID: issue.WorkspaceID,
			})
			if err != nil {
				return err
			}
			for _, a := range attachments {
				if a.TaskID == taskID && a.Filename == taskOutputFilename(taskID) {
					out.CommentID = util.UUIDToString(existing.ID)
					return nil
				}
			}
		}
		out.WouldCreate = true
		if dryRun {
			return nil
		}
		prepared, err := s.prepareTaskOutput(ctx, task, issue.WorkspaceID, body)
		if err != nil {
			return err
		}
		if hasExisting && existing.Content == legacyOversizedTaskOutputNotice && existing.AuthorType == "agent" && existing.AuthorID == task.AgentID {
			// Repair the oversized-output notice in place so the thread shows
			// one authoritative result, authored by its original producer.
			rewritten, err := q.RewriteComment(ctx, db.RewriteCommentParams{
				ID:               existing.ID,
				Content:          prepared.content,
				ExpectedRevision: existing.Revision,
			})
			if err != nil {
				return err
			}
			comment := rewritten.Comment()
			deliveredIssueRevision = rewritten.IssueRevision
			if prepared.attachment != nil {
				attachment := *prepared.attachment
				attachment.CommentID = existing.ID
				row, err := q.CreateAttachment(ctx, attachment)
				if err != nil {
					return err
				}
				comment.Revision = row.CommentRevision
				deliveredIssueRevision = row.IssueRevision
			} else {
				comment.Revision = rewritten.Revision
			}
			if err := settleRecoveredFinalReply(ctx, q, task, existing.ID); err != nil {
				return err
			}
			delivered = &comment
			deliveredUpdated = true
			out.Created = true
			out.UpdatedInPlace = true
			out.CommentID = util.UUIDToString(existing.ID)
			return nil
		}
		created, err := q.CreateComment(ctx, db.CreateCommentParams{
			ID: FinalReplyID(task.ID), IssueID: task.IssueID, WorkspaceID: issue.WorkspaceID,
			AuthorType: "agent", AuthorID: task.AgentID, Content: prepared.content, Type: "comment",
			ParentID: task.TriggerCommentID, SourceTaskID: task.ID,
		})
		if err != nil {
			return err
		}
		deliveredIssueRevision = created.IssueRevision
		if prepared.attachment != nil {
			attachment := *prepared.attachment
			attachment.CommentID = created.ID
			row, err := q.CreateAttachment(ctx, attachment)
			if err != nil {
				return err
			}
			created.Revision = row.CommentRevision
			created.IssueRevision = row.IssueRevision
			deliveredIssueRevision = row.IssueRevision
		}
		if err := settleRecoveredFinalReply(ctx, q, task, created.ID); err != nil {
			return err
		}
		comment := created.Comment()
		delivered = &comment
		out.Created = true
		out.CommentID = util.UUIDToString(created.ID)
		return nil
	})
	if err != nil {
		return out, err
	}
	if delivered != nil {
		s.publishRecoveredTaskOutput(ctx, task, *delivered, deliveredIssueRevision, deliveredUpdated)
	}
	return out, nil
}

// publishRecoveredTaskOutput announces a recovered result after the
// transaction commits, using the comment's recorded producer identity.
func (s *TaskService) publishRecoveredTaskOutput(ctx context.Context, task db.AgentTaskQueue, comment db.Comment, issueRevision int64, updated bool) {
	issue, err := s.Queries.GetIssue(ctx, task.IssueID)
	if err != nil {
		return
	}
	commentFields := commentEventFields(comment)
	commentFields["revision"] = comment.Revision
	payload := map[string]any{
		"comment":        commentFields,
		"issue_title":    issue.Title,
		"issue_status":   issue.Status,
		"issue_revision": issueRevision,
	}
	AddCommentIssueTouch(payload, issue.UpdatedAt, issue.LastActivityAt)
	eventType := protocol.EventCommentCreated
	if updated {
		eventType = protocol.EventCommentUpdated
	}
	s.Bus.Publish(events.Event{
		Type:        eventType,
		WorkspaceID: util.UUIDToString(issue.WorkspaceID),
		ActorType:   "agent",
		ActorID:     util.UUIDToString(comment.AuthorID),
		Payload:     payload,
	})
	if comment.ParentID.Valid {
		if root, err := s.Queries.GetThreadRoot(ctx, db.GetThreadRootParams{
			CommentID: comment.ParentID, WorkspaceID: issue.WorkspaceID,
		}); err == nil {
			s.AutoUnresolveThreadOnReply(ctx, &root, util.UUIDToString(issue.WorkspaceID), "agent", util.UUIDToString(comment.AuthorID), comment.SourceTaskID)
		}
	}
}

func taskOutputSummary(body, downloadPath string) string {
	// Keep the issue readable; never copy a transport JSON or execution stream
	// into its summary. The attachment retains the complete redacted result.
	summary := "Task completed. The full result is attached."
	trimmed := strings.TrimSpace(body)
	if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") && !strings.Contains(trimmed, "tool call\n") {
		first, _, _ := strings.Cut(trimmed, "\n\n")
		if utf8.RuneCountInString(first) <= 1200 {
			summary = first
		}
	}
	return summary + "\n\n[Download full result](" + downloadPath + ")"
}

// Keep the signature of the delivery helper used by the final-reply path: a
// large final reply is stored and linked; a failure leaves the reservation in
// place so the issue notify sweep retries it without rerunning the agent.
func (s *TaskService) postFinalReplyDelivery(ctx context.Context, task db.AgentTaskQueue, content string) bool {
	created := s.saveAgentComment(ctx, db.CreateCommentParams{
		ID:           FinalReplyID(task.ID),
		IssueID:      task.IssueID,
		AuthorID:     task.AgentID,
		Content:      content,
		Type:         "comment",
		ParentID:     task.TriggerCommentID,
		SourceTaskID: task.ID,
	}, func(ctx context.Context, issue db.Issue, params db.CreateCommentParams) (created db.CreateCommentRow, err error) {
		prepared, err := s.prepareTaskOutput(ctx, task, issue.WorkspaceID, content)
		if err != nil {
			return created, err
		}
		params.Content = prepared.content
		if err := s.runInTx(ctx, func(q *db.Queries) error {
			// Serialize against an explicit recovery of this same run.
			if _, err := q.LockTaskForSupplementBind(ctx, task.ID); err != nil {
				return err
			}
			if created, err = q.CreateComment(ctx, params); err != nil {
				return err
			}
			if prepared.attachment != nil {
				attachment := *prepared.attachment
				attachment.CommentID = created.ID
				row, err := q.CreateAttachment(ctx, attachment)
				if err != nil {
					return err
				}
				created.Revision = row.CommentRevision
				created.IssueRevision = row.IssueRevision
			}
			request, err := q.MarkOwedReplyPosted(ctx, db.MarkOwedReplyPostedParams{
				IssueID: params.IssueID, CommentID: params.ID,
			})
			if err != nil {
				return err
			}
			// The drafts before it go now, or they would come back if somebody
			// deletes the reply before it is handled.
			_, err = q.SupersedePendingReports(ctx, db.SupersedePendingReportsParams{
				IssueID: params.IssueID, RequestTaskID: request, RunIds: []pgtype.UUID{task.ID},
			})
			return err
		}); err != nil {
			return created, err
		}
		s.StartFinalReplyMentions(ctx, issue, created.Comment())
		return created, nil
	})
	if !created {
		slog.Warn("final reply was not posted; the issue notify sweep tries again if it is still owed",
			"task_id", util.UUIDToString(task.ID),
			"issue_id", util.UUIDToString(task.IssueID),
		)
	}
	return created
}
