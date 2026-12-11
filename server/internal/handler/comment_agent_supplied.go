package handler

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/fieldlimit"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
)

const agentSuppliedCommentSource = "agent_supplied"

// CreateAgentSuppliedComment is a separate member-session capability. It must
// not share ordinary comment creation's issue touch, realtime/plugin event,
// thread reopen, routing, or task-supplement code.
func (h *Handler) CreateAgentSuppliedComment(w http.ResponseWriter, r *http.Request) {
	issue, ok := h.loadIssueForUser(w, r, chi.URLParam(r, "id"))
	if !ok {
		return
	}
	userID, ok := requireUserID(w, r)
	if !ok {
		return
	}
	workspaceID := uuidToString(issue.WorkspaceID)
	actorType, _ := h.resolveActor(r, userID, workspaceID)
	if actorType != "member" {
		writeError(w, http.StatusForbidden, "agent-supplied comments require a member session")
		return
	}

	var req struct {
		Content                string `json:"content"`
		ParentID               string `json:"parent_id"`
		ExpectedParentRevision int64  `json:"expected_parent_revision"`
		ExpectedIssueRevision  int64  `json:"expected_issue_revision"`
	}
	if !decodeCommentRequest(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Content) == "" || sanitizeNullBytes(req.Content) != req.Content {
		writeError(w, http.StatusBadRequest, "nonempty UTF-8 content without NUL bytes is required")
		return
	}
	if writeIfFieldTooLong(w, fieldlimit.CheckCommentContent(req.Content, "")) ||
		h.refuseGuestMention(w, r, workspaceID, userID, actorType, req.Content) {
		return
	}
	if (req.ParentID != "" && req.ExpectedParentRevision <= 0) ||
		(req.ParentID == "" && req.ExpectedParentRevision != 0) || req.ExpectedIssueRevision < 0 {
		writeError(w, http.StatusBadRequest, "a reply requires parent_id and a positive expected_parent_revision; expected_issue_revision is optional")
		return
	}

	var parentID pgtype.UUID
	if req.ParentID != "" {
		parentID, ok = parseUUIDOrBadRequest(w, req.ParentID, "parent_id")
		if !ok {
			return
		}
		req.ParentID = uuidToString(parentID)
	}
	key, ok := parseUUIDOrBadRequest(w, r.Header.Get(commentIdempotencyKeyHeader), commentIdempotencyKeyHeader)
	if !ok {
		return
	}
	authorID := parseUUID(userID)
	payload, _ := json.Marshal(req)
	fingerprint := sha256.Sum256(payload)
	idem := &commentIdempotency{
		key: db.GetCommentIdempotencyReceiptParams{
			WorkspaceID: issue.WorkspaceID, ActorType: agentSuppliedCommentSource,
			ActorID: authorID, IdempotencyKey: uuidToString(key),
		},
		issueID: issue.ID, fingerprint: fingerprint[:], issueRevision: issue.Revision,
	}

	ctx := r.Context()
	commentID := dbid.NewV7()
	created, err := wakeupWrite(h, r, func(q *db.Queries) (db.Comment, error) {
		// Claim first so an identical retry cannot race a new comment. The
		// enclosing transaction rolls the claim back on any failed precondition.
		if err := idem.claim(ctx, q, commentID); err != nil {
			return db.Comment{}, err
		}
		if _, err := q.LockIssueForWrite(ctx, db.LockIssueForWriteParams{ID: issue.ID, WorkspaceID: issue.WorkspaceID}); err != nil {
			return db.Comment{}, err
		}
		current, err := q.GetIssueInWorkspace(ctx, db.GetIssueInWorkspaceParams{ID: issue.ID, WorkspaceID: issue.WorkspaceID})
		if err != nil {
			return db.Comment{}, err
		}
		if current.ProjectID != issue.ProjectID {
			return db.Comment{}, pgx.ErrNoRows
		}
		if req.ExpectedIssueRevision != 0 && current.Revision != req.ExpectedIssueRevision {
			return db.Comment{}, errAgentSuppliedTargetChanged
		}
		if parentID.Valid {
			rows, err := q.LockAgentSuppliedReplyThread(ctx, db.LockAgentSuppliedReplyThreadParams{
				ParentID: parentID, IssueID: issue.ID, WorkspaceID: issue.WorkspaceID,
			})
			if err != nil {
				return db.Comment{}, err
			}
			var currentParent bool
			for _, row := range rows {
				if row.ResolvedAt.Valid || (!row.ParentID.Valid && row.DeletedAt.Valid) {
					return db.Comment{}, errAgentSuppliedTargetChanged
				}
				if row.ID == parentID && !row.DeletedAt.Valid && row.Revision == req.ExpectedParentRevision {
					currentParent = true
				}
			}
			if !currentParent {
				return db.Comment{}, errAgentSuppliedTargetChanged
			}
		}
		return q.CreateAgentSuppliedComment(ctx, db.CreateAgentSuppliedCommentParams{
			ID: commentID, IssueID: issue.ID, WorkspaceID: issue.WorkspaceID,
			AuthorID: authorID, ParentID: parentID, Content: req.Content,
		})
	})
	switch {
	case errors.Is(err, errCommentIdempotencyClaimed):
		if !h.replayIdempotentComment(w, r, idem) {
			writeError(w, http.StatusConflict, "could not read the existing agent-supplied comment receipt")
		}
	case errors.Is(err, errAgentSuppliedTargetChanged):
		writeError(w, http.StatusConflict, "issue revision or open parent thread changed")
	case errors.Is(err, pgx.ErrNoRows):
		writeError(w, http.StatusNotFound, "issue not found")
	case err != nil:
		slog.Warn("create agent-supplied comment failed", "issue_id", uuidToString(issue.ID), "error", err)
		writeError(w, http.StatusInternalServerError, "failed to create agent-supplied comment")
	default:
		writeJSON(w, http.StatusCreated, commentToResponse(created, nil, nil))
	}
}

var errAgentSuppliedTargetChanged = errors.New("agent-supplied comment target changed")
