package handler

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/service"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Doc comments are discussions on a doc (MUL-8370, MUL-11696). A root comment
// optionally carries an anchor — the quoted text and a little context on each
// side, which clients re-locate by text after every save — or leaves the
// anchor empty for a document-level discussion. Replies hang off the root, one
// level deep. Agents take part by replying (MUL-9933): an agent can answer in
// an existing discussion but cannot start one, and resolving, reopening and
// deleting stay with people.

const (
	docCommentMaxContent = 20000
	docCommentMaxQuote   = 4000
	docCommentMaxContext = 64
)

type DocCommentResponse struct {
	ID             string  `json:"id"`
	DocID          string  `json:"doc_id"`
	ParentID       *string `json:"parent_id"`
	AuthorType     string  `json:"author_type"`
	AuthorID       string  `json:"author_id"`
	Content        string  `json:"content"`
	AnchorQuote    string  `json:"anchor_quote"`
	AnchorPrefix   string  `json:"anchor_prefix"`
	AnchorSuffix   string  `json:"anchor_suffix"`
	ResolvedAt     *string `json:"resolved_at"`
	ResolvedByType *string `json:"resolved_by_type"`
	ResolvedByID   *string `json:"resolved_by_id"`
	CreatedAt      string  `json:"created_at"`
	UpdatedAt      string  `json:"updated_at"`
}

func docCommentToResponse(c db.DocComment) DocCommentResponse {
	return DocCommentResponse{
		ID:             uuidToString(c.ID),
		DocID:          uuidToString(c.DocID),
		ParentID:       uuidToPtr(c.ParentID),
		AuthorType:     c.AuthorType,
		AuthorID:       uuidToString(c.AuthorID),
		Content:        c.Content,
		AnchorQuote:    c.AnchorQuote,
		AnchorPrefix:   c.AnchorPrefix,
		AnchorSuffix:   c.AnchorSuffix,
		ResolvedAt:     timestampToPtr(c.ResolvedAt),
		ResolvedByType: textToPtr(c.ResolvedByType),
		ResolvedByID:   uuidToPtr(c.ResolvedByID),
		CreatedAt:      timestampToString(c.CreatedAt),
		UpdatedAt:      timestampToString(c.UpdatedAt),
	}
}

func (h *Handler) ListDocComments(w http.ResponseWriter, r *http.Request) {
	_, wsUUID, _, ok := h.docWorkspace(w, r)
	if !ok {
		return
	}
	doc, ok := h.loadDoc(w, r, wsUUID)
	if !ok {
		return
	}
	rows, err := h.Queries.ListDocComments(r.Context(), db.ListDocCommentsParams{DocID: doc.ID, WorkspaceID: wsUUID})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to list comments")
		return
	}
	resp := make([]DocCommentResponse, len(rows))
	for i, c := range rows {
		resp[i] = docCommentToResponse(c)
	}
	writeJSON(w, http.StatusOK, map[string]any{"comments": resp})
}

type CreateDocCommentRequest struct {
	Content      string  `json:"content"`
	ParentID     *string `json:"parent_id"`
	AnchorQuote  string  `json:"anchor_quote"`
	AnchorPrefix string  `json:"anchor_prefix"`
	AnchorSuffix string  `json:"anchor_suffix"`
}

func (h *Handler) CreateDocComment(w http.ResponseWriter, r *http.Request) {
	userID, wsUUID, workspaceID, ok := h.docWorkspace(w, r)
	if !ok {
		return
	}
	// The body is read and checked before the transaction opens, but a
	// rejected body is reported only after the access check below, so a
	// caller who cannot see the doc gets 404 before any 400 or 403.
	var req CreateDocCommentRequest
	var reqStatus int
	var reqError string
	r.Body = http.MaxBytesReader(w, r.Body, 256<<10)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		reqStatus, reqError = http.StatusBadRequest, "invalid request body"
	}
	content := strings.TrimSpace(strings.ReplaceAll(req.Content, "\x00", ""))
	if reqError == "" && (content == "" || utf8.RuneCountInString(content) > docCommentMaxContent) {
		reqStatus, reqError = http.StatusBadRequest, "content must be 1 to 20000 characters"
	}
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	if reqError == "" && actorType != "member" && req.ParentID == nil {
		reqStatus, reqError = http.StatusForbidden, "agents can only reply in an existing discussion"
	}
	// Everything read through the pool (the viewer, the run's task) is read
	// before the transaction opens, so the request never holds the doc row
	// lock while waiting for a second connection.
	viewer := h.docViewerID(r)
	sourceTaskID, _ := h.docTaskContext(r, actorType)
	// The access check and the insert share one transaction holding the doc
	// row, so a doc made private (or deleted) concurrently is either seen here
	// or waits for this write.
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create comment")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	doc, ok := h.lockDocForWrite(w, r, qtx, wsUUID, viewer, "failed to create comment")
	if !ok {
		return
	}
	if reqError != "" {
		writeError(w, reqStatus, reqError)
		return
	}
	params := db.CreateDocCommentParams{
		ID: dbid.NewV7(), WorkspaceID: wsUUID, DocID: doc.ID, Content: content,
	}
	var root db.DocComment
	var replyTo *db.DocComment
	if req.ParentID != nil {
		parentUUID, ok := parseUUIDOrBadRequest(w, *req.ParentID, "parent_id")
		if !ok {
			return
		}
		parent, err := qtx.GetDocComment(ctx, db.GetDocCommentParams{ID: parentUUID, DocID: doc.ID, WorkspaceID: wsUUID})
		if err != nil {
			if isNotFound(err) {
				writeError(w, http.StatusBadRequest, "parent comment not found")
			} else {
				writeError(w, http.StatusInternalServerError, "failed to create comment")
			}
			return
		}
		// One level of replies: answering a reply joins its discussion. The
		// comment answered still decides which agent a plain reply is for.
		answered := parent
		replyTo = &answered
		if parent.ParentID.Valid {
			parent, err = qtx.GetDocComment(ctx, db.GetDocCommentParams{ID: parent.ParentID, DocID: doc.ID, WorkspaceID: wsUUID})
			if err != nil {
				writeError(w, http.StatusBadRequest, "parent comment not found")
				return
			}
		}
		root = parent
		params.ParentID = parent.ID
	} else {
		quote := strings.ReplaceAll(req.AnchorQuote, "\x00", "")
		if utf8.RuneCountInString(quote) > docCommentMaxQuote {
			writeError(w, http.StatusBadRequest, "anchor_quote must be at most 4000 characters")
			return
		}
		// An empty or whitespace-only quote starts a document-level discussion
		// with no text anchor; drop any stray surrounding context with it.
		if strings.TrimSpace(quote) != "" {
			params.AnchorQuote = quote
			params.AnchorPrefix = lastRunes(strings.ReplaceAll(req.AnchorPrefix, "\x00", ""), docCommentMaxContext)
			params.AnchorSuffix = firstRunes(strings.ReplaceAll(req.AnchorSuffix, "\x00", ""), docCommentMaxContext)
		}
	}

	params.AuthorType = actorType
	params.AuthorID = parseUUID(actorID)
	params.SourceTaskID = sourceTaskID
	comment, err := qtx.CreateDocComment(ctx, params)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create comment")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to create comment")
		return
	}
	if !params.ParentID.Valid {
		root = comment
	}
	h.publishDocEvent(protocol.EventDocCommentChanged, workspaceID, actorType, actorID, doc.Visibility, doc.OwnerID, map[string]any{
		"doc_id": uuidToString(doc.ID), "comment_id": uuidToString(comment.ID),
	})
	service.NotifyDocComment(r.Context(), h.Queries, h.Bus, doc, root, comment, actorType, actorID)
	h.triggerDocCommentAgents(r, doc, root, replyTo, comment, actorType, actorID)
	writeJSON(w, http.StatusCreated, docCommentToResponse(comment))
}

func (h *Handler) loadDocComment(w http.ResponseWriter, r *http.Request, q *db.Queries, doc db.Doc) (db.DocComment, bool) {
	commentUUID, ok := parseUUIDOrBadRequest(w, chi.URLParam(r, "docCommentId"), "comment id")
	if !ok {
		return db.DocComment{}, false
	}
	comment, err := q.GetDocComment(r.Context(), db.GetDocCommentParams{ID: commentUUID, DocID: doc.ID, WorkspaceID: doc.WorkspaceID})
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "comment not found")
		} else {
			writeError(w, http.StatusInternalServerError, "failed to load comment")
		}
		return db.DocComment{}, false
	}
	return comment, true
}

func (h *Handler) setDocCommentResolution(w http.ResponseWriter, r *http.Request, resolve bool) {
	userID, wsUUID, workspaceID, ok := h.docWorkspace(w, r)
	if !ok {
		return
	}
	// Read pool data before the transaction; see CreateDocComment.
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	viewer := h.docViewerID(r)
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update comment")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	doc, ok := h.lockDocForWrite(w, r, qtx, wsUUID, viewer, "failed to update comment")
	if !ok {
		return
	}
	comment, ok := h.loadDocComment(w, r, qtx, doc)
	if !ok {
		return
	}
	if comment.ParentID.Valid {
		writeError(w, http.StatusBadRequest, "only a discussion's first comment can be resolved")
		return
	}
	params := db.SetDocCommentResolutionParams{ID: comment.ID, DocID: doc.ID, WorkspaceID: wsUUID}
	if resolve {
		params.ResolvedAt = pgtype.Timestamptz{Time: time.Now(), Valid: true}
		params.ResolvedByType = pgtype.Text{String: actorType, Valid: true}
		params.ResolvedByID = parseUUID(actorID)
	}
	updated, err := qtx.SetDocCommentResolution(ctx, params)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update comment")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to update comment")
		return
	}
	h.publishDocEvent(protocol.EventDocCommentChanged, workspaceID, actorType, actorID, doc.Visibility, doc.OwnerID, map[string]any{
		"doc_id": uuidToString(doc.ID), "comment_id": uuidToString(updated.ID),
	})
	writeJSON(w, http.StatusOK, docCommentToResponse(updated))
}

func (h *Handler) ResolveDocComment(w http.ResponseWriter, r *http.Request) {
	h.setDocCommentResolution(w, r, true)
}

func (h *Handler) ReopenDocComment(w http.ResponseWriter, r *http.Request) {
	h.setDocCommentResolution(w, r, false)
}

// DeleteDocComment removes the caller's own comment; removing a discussion's
// first comment removes the discussion.
func (h *Handler) DeleteDocComment(w http.ResponseWriter, r *http.Request) {
	userID, wsUUID, workspaceID, ok := h.docWorkspace(w, r)
	if !ok {
		return
	}
	// Read pool data before the transaction; see CreateDocComment.
	actorType, actorID := h.resolveActor(r, userID, workspaceID)
	viewer := h.docViewerID(r)
	ctx := r.Context()
	tx, err := h.TxStarter.Begin(ctx)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete comment")
		return
	}
	defer tx.Rollback(ctx)
	qtx := h.Queries.WithTx(tx)
	doc, ok := h.lockDocForWrite(w, r, qtx, wsUUID, viewer, "failed to delete comment")
	if !ok {
		return
	}
	comment, ok := h.loadDocComment(w, r, qtx, doc)
	if !ok {
		return
	}
	if comment.AuthorType != actorType || uuidToString(comment.AuthorID) != actorID {
		writeError(w, http.StatusForbidden, "only the author can delete a comment")
		return
	}
	if err := qtx.DeleteDocCommentThread(ctx, db.DeleteDocCommentThreadParams{
		WorkspaceID: wsUUID, DocID: doc.ID, ID: comment.ID,
	}); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete comment")
		return
	}
	if err := tx.Commit(ctx); err != nil {
		writeError(w, http.StatusInternalServerError, "failed to delete comment")
		return
	}
	// Runs answering a deleted discussion have nothing left to answer. A run
	// triggered by a deleted reply still has the discussion to read.
	if !comment.ParentID.Valid {
		if err := h.TaskService.CancelTasksForDocThread(r.Context(), doc.ID, comment.ID); err != nil {
			slog.Warn("delete doc discussion: cancel runs failed", "doc_id", uuidToString(doc.ID), "thread_id", uuidToString(comment.ID), "error", err)
		}
	}
	h.publishDocEvent(protocol.EventDocCommentChanged, workspaceID, actorType, actorID, doc.Visibility, doc.OwnerID, map[string]any{
		"doc_id": uuidToString(doc.ID), "comment_id": uuidToString(comment.ID),
	})
	w.WriteHeader(http.StatusNoContent)
}

func firstRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

func lastRunes(s string, n int) string {
	runes := []rune(s)
	if len(runes) <= n {
		return s
	}
	return string(runes[len(runes)-n:])
}
