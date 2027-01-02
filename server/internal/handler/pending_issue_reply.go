package handler

import (
	"context"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
	"github.com/multica-ai/multica/server/internal/service"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Only TaskCompleteRequest is serialized into the run result. Reply bodies
// go to the private outbox and its scanner callbacks live for one request.
type completionWithReplies struct {
	TaskCompleteRequest
	Single  *protocol.PendingIssueReply  `json:"pending_issue_reply,omitempty"`
	Replies []protocol.PendingIssueReply `json:"pending_issue_replies,omitempty"`
	saved   map[string]func(context.Context, db.Comment)
}

func (h *Handler) prepareIssueReplies(w http.ResponseWriter, r *http.Request, req *completionWithReplies, workspaceID pgtype.UUID, task db.AgentTaskQueue) bool {
	if req.Single != nil {
		if len(req.Replies) > 0 {
			writeError(w, http.StatusBadRequest, "ambiguous pending issue replies")
			return false
		}
		req.Replies = []protocol.PendingIssueReply{*req.Single}
	}
	if len(req.Replies) > protocol.MaxPendingIssueReplies {
		writeError(w, http.StatusBadRequest, "too many pending issue replies")
		return false
	}
	seen := make(map[string]bool, len(req.Replies))
	for i := range req.Replies {
		reply := &req.Replies[i]
		issueID, ok := parseUUIDOrBadRequest(w, reply.IssueID, "pending_issue_reply.issue_id")
		if !ok {
			return false
		}
		reply.IssueID = uuidToString(issueID)
		if reply.ParentID != "" {
			parent, ok := parseUUIDOrBadRequest(w, reply.ParentID, "pending_issue_reply.parent_id")
			if !ok {
				return false
			}
			reply.ParentID = uuidToString(parent)
		}
		reply.Content = util.SanitizeTextForPostgres(reply.Content)
		if !reply.HasTaskKey() || seen[reply.IdempotencyKey] || strings.TrimSpace(reply.Content) == "" {
			writeError(w, http.StatusBadRequest, "invalid pending issue reply")
			return false
		}
		seen[reply.IdempotencyKey] = true
		if writeIfFieldTooLong(w, fieldlimit.CheckCommentContent(reply.Content, "")) {
			return false
		}
		if _, ok := service.TaskReplyTarget(task, *reply); !ok || task.Status != "running" {
			continue
		}
		write, saved := h.scanCommentWrite(r.Context(), workspaceID, CommentWrite{
			Content: reply.Content, AgentWritten: true, MaxRunes: fieldlimit.CommentContentMaxChars,
		}, false)
		reply.Content = write.Content
		if saved != nil {
			if req.saved == nil {
				req.saved = make(map[string]func(context.Context, db.Comment))
			}
			req.saved[reply.IdempotencyKey] = saved
		}
	}
	return true
}

func (h *Handler) confirmIssueReplies(ctx context.Context, workspaceID pgtype.UUID, task db.AgentTaskQueue, req completionWithReplies, transitioned bool) (protocol.TaskReplyReceipt, error) {
	var receipt protocol.TaskReplyReceipt
	if len(req.Replies) == 0 || !isTerminalTaskStatus(task.Status) {
		return receipt, nil
	}
	if !transitioned {
		req.saved = nil
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), taskReplyDispatchTimeout)
	defer cancel()
	for _, reply := range req.Replies {
		parent, covered := service.TaskReplyTarget(task, reply)
		if covered && task.Status == "completed" && !task.TranscriptPurgedAt.Valid {
			settled, err := h.finishPendingIssueReply(ctx, workspaceID, task, parent, reply, req.saved[reply.IdempotencyKey])
			if err != nil {
				return receipt, err
			}
			if !settled {
				continue
			}
		}
		receipt.SettledIssueReplyKeys = append(receipt.SettledIssueReplyKeys, reply.IdempotencyKey)
	}
	return receipt, nil
}
