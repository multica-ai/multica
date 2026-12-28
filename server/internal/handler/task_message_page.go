package handler

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/dbreader"
	"github.com/multica-ai/multica/server/internal/middleware"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	defaultTaskMessagesPageLimit = 50
	maxTaskMessagesPageLimit     = 100
	// taskMessagePageItemBudget bounds the variable text/JSON fields of one
	// paginated message row. A single oversized tool result or prose body must
	// not make a page unbounded; the full value remains on the legacy endpoint.
	taskMessagePageItemBudget = 64 << 10
)

// TaskMessageCursor is the (seq, id) keyset boundary for a transcript page.
type TaskMessageCursor struct {
	Seq int    `json:"seq"`
	ID  string `json:"id"`
}

// TaskMessagesPageResponse is one chronological transcript page. next_cursor
// loads older rows through before_seq/before_id; prev_cursor loads newer rows
// through after_seq/after_id. Both cursors are only present when that
// direction has more rows.
type TaskMessagesPageResponse struct {
	Messages      []protocol.TaskMessagePayload `json:"messages"`
	Limit         int                           `json:"limit"`
	HasMoreBefore bool                          `json:"has_more_before"`
	HasMoreAfter  bool                          `json:"has_more_after"`
	NextCursor    *TaskMessageCursor            `json:"next_cursor,omitempty"`
	PrevCursor    *TaskMessageCursor            `json:"prev_cursor,omitempty"`
}

type taskMessagePageCursor struct {
	seq int32
	id  pgtype.UUID
}

type taskMessagePageParams struct {
	limit  int
	before *taskMessagePageCursor
	after  *taskMessagePageCursor
}

type taskMessagePageData struct {
	rows          []db.TaskMessage
	hasMoreBefore bool
	hasMoreAfter  bool
}

func parseTaskMessagePageParams(r *http.Request) (taskMessagePageParams, error) {
	params := taskMessagePageParams{limit: defaultTaskMessagesPageLimit}
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return taskMessagePageParams{}, errors.New("limit must be a positive integer")
		}
		params.limit = min(n, maxTaskMessagesPageLimit)
	}
	parseCursor := func(seqKey, idKey string) (*taskMessagePageCursor, error) {
		rawSeq := strings.TrimSpace(r.URL.Query().Get(seqKey))
		rawID := strings.TrimSpace(r.URL.Query().Get(idKey))
		if rawSeq == "" && rawID == "" {
			return nil, nil
		}
		if rawSeq == "" || rawID == "" {
			return nil, errors.New("invalid cursor")
		}
		seq, err := strconv.ParseInt(rawSeq, 10, 32)
		if err != nil {
			return nil, errors.New("invalid cursor")
		}
		id, err := util.ParseUUID(rawID)
		if err != nil {
			return nil, errors.New("invalid cursor")
		}
		return &taskMessagePageCursor{seq: int32(seq), id: id}, nil
	}
	var err error
	if params.before, err = parseCursor("before_seq", "before_id"); err != nil {
		return taskMessagePageParams{}, err
	}
	if params.after, err = parseCursor("after_seq", "after_id"); err != nil {
		return taskMessagePageParams{}, err
	}
	if params.before != nil && params.after != nil {
		return taskMessagePageParams{}, errors.New("cannot combine before and after cursors")
	}
	return params, nil
}

func readTaskMessagePage(ctx context.Context, q *db.Queries, taskID pgtype.UUID, params taskMessagePageParams) (taskMessagePageData, error) {
	var data taskMessagePageData
	if params.after != nil {
		rows, err := q.ListTaskMessagesPageAfter(ctx, db.ListTaskMessagesPageAfterParams{
			TaskID:    taskID,
			AfterSeq:  params.after.seq,
			AfterID:   params.after.id,
			PageLimit: int32(params.limit),
		})
		if err != nil {
			return data, err
		}
		data.rows = rows
	} else {
		var beforeSeq pgtype.Int4
		var beforeID pgtype.UUID
		if params.before != nil {
			beforeSeq = pgtype.Int4{Int32: params.before.seq, Valid: true}
			beforeID = params.before.id
		}
		rows, err := q.ListTaskMessagesPage(ctx, db.ListTaskMessagesPageParams{
			TaskID:    taskID,
			BeforeSeq: beforeSeq,
			BeforeID:  beforeID,
			PageLimit: int32(params.limit),
		})
		if err != nil {
			return data, err
		}
		// SQL fetches newest-first for the open-ended/before page; emit
		// chronological order inside every page.
		for i, j := 0, len(rows)-1; i < j; i, j = i+1, j-1 {
			rows[i], rows[j] = rows[j], rows[i]
		}
		data.rows = rows
	}
	if len(data.rows) == 0 {
		return data, nil
	}
	oldest := data.rows[0]
	newest := data.rows[len(data.rows)-1]
	bounds, err := q.TaskMessagePageHasMore(ctx, db.TaskMessagePageHasMoreParams{
		TargetTaskID: taskID,
		OldestSeq:    oldest.Seq,
		OldestID:     oldest.ID,
		NewestSeq:    newest.Seq,
		NewestID:     newest.ID,
	})
	if err != nil {
		return taskMessagePageData{}, err
	}
	data.hasMoreBefore = bounds.HasMoreBefore
	data.hasMoreAfter = bounds.HasMoreAfter
	return data, nil
}

func taskMessagePageResponse(messages []protocol.TaskMessagePayload, limit int, data taskMessagePageData) TaskMessagesPageResponse {
	resp := TaskMessagesPageResponse{
		Messages:      messages,
		Limit:         limit,
		HasMoreBefore: data.hasMoreBefore,
		HasMoreAfter:  data.hasMoreAfter,
	}
	if len(data.rows) == 0 {
		return resp
	}
	oldest := data.rows[0]
	newest := data.rows[len(data.rows)-1]
	if data.hasMoreBefore {
		resp.NextCursor = &TaskMessageCursor{Seq: int(oldest.Seq), ID: uuidToString(oldest.ID)}
	}
	if data.hasMoreAfter {
		resp.PrevCursor = &TaskMessageCursor{Seq: int(newest.Seq), ID: uuidToString(newest.ID)}
	}
	return resp
}

// clipUTF8Bytes returns s clipped to at most maxBytes on a UTF-8 boundary,
// appending an ellipsis when it had to cut. It reports the remaining budget.
func clipUTF8Bytes(s string, maxBytes int) (string, int, bool) {
	if len(s) <= maxBytes {
		return s, maxBytes - len(s), false
	}
	const ellipsis = "…"
	if maxBytes <= len(ellipsis) {
		return "", 0, true
	}
	limit := maxBytes - len(ellipsis)
	cut := limit
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	if cut == 0 {
		return ellipsis, 0, true
	}
	return s[:cut] + ellipsis, 0, true
}

// clipTaskMessagePayload enforces the per-item byte budget on the paginated
// transcript endpoint. Content and output are clipped in place; oversized
// tool input JSON is omitted rather than invalid JSON. PayloadTruncated tells
// the reader that the full message is available from the legacy endpoint.
func clipTaskMessagePayload(p protocol.TaskMessagePayload) protocol.TaskMessagePayload {
	remaining := taskMessagePageItemBudget
	truncated := false
	if p.Content != "" {
		var cut bool
		p.Content, remaining, cut = clipUTF8Bytes(p.Content, remaining)
		truncated = truncated || cut
	}
	if p.Output != "" {
		var cut bool
		p.Output, remaining, cut = clipUTF8Bytes(p.Output, remaining)
		truncated = truncated || cut
	}
	if p.Input != nil {
		raw, err := json.Marshal(p.Input)
		if err != nil || len(raw) > remaining {
			p.Input = nil
			truncated = true
		} else {
			remaining -= len(raw)
		}
	}
	if truncated {
		p.PayloadTruncated = true
	}
	return p
}

// ListTaskMessagesByUserPage returns one cursor-paginated transcript page for
// regular user auth. The legacy full-array endpoint stays unchanged.
func (h *Handler) ListTaskMessagesByUserPage(w http.ResponseWriter, r *http.Request) {
	task, ok := h.loadTaskForUser(w, r)
	if !ok {
		return
	}
	params, err := parseTaskMessagePageParams(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	data, err := dbreader.Read(r.Context(), h.ReadSelector, dbreader.BusinessTaskMessages, dbreader.EventualConsistency,
		func(ctx context.Context, q *db.Queries) (taskMessagePageData, error) {
			return readTaskMessagePage(ctx, q, task.ID, params)
		})
	if err != nil {
		if writeQueryCancellation(w, r, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to list task messages")
		return
	}
	// Someone is reading this run: its daemon reports it at the live interval
	// from its next batch on.
	h.watchTaskTranscript(r.Context(), task)
	audience, err := h.loadToolDetailsAudience(r.Context(), task.AgentID)
	if err != nil && !isNotFound(err) {
		writeError(w, http.StatusInternalServerError, "failed to list task messages")
		return
	}
	reader := ""
	if audience.restricted {
		reader = h.toolDetailsReader(r, middleware.WorkspaceIDFromContext(r.Context()))
	}
	taskID := uuidToString(task.ID)
	issueID := uuidToString(task.IssueID)
	resp := make([]protocol.TaskMessagePayload, len(data.rows))
	for i, m := range data.rows {
		payload := audience.payloadFor(reader, taskMessageToPayload(m, taskID, issueID))
		payload.ID = uuidToString(m.ID)
		resp[i] = clipTaskMessagePayload(payload)
	}
	writeJSON(w, http.StatusOK, taskMessagePageResponse(resp, params.limit, data))
}

// GetTaskMessageByUser returns one complete message row for the transcript
// dialog's "show full message" action. Page responses clip oversized content;
// this route reads the stored row without clipping, with the same access and
// tool-details rules as the transcript list.
func (h *Handler) GetTaskMessageByUser(w http.ResponseWriter, r *http.Request) {
	task, ok := h.loadTaskForUser(w, r)
	if !ok {
		return
	}
	messageID, err := util.ParseUUID(chi.URLParam(r, "messageId"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid message id")
		return
	}
	row, err := h.Queries.GetTaskMessageForTask(r.Context(), db.GetTaskMessageForTaskParams{
		TaskID: task.ID,
		ID:     messageID,
	})
	if err != nil {
		if isNotFound(err) {
			writeError(w, http.StatusNotFound, "message not found")
			return
		}
		if writeQueryCancellation(w, r, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to load task message")
		return
	}
	h.watchTaskTranscript(r.Context(), task)
	audience, err := h.loadToolDetailsAudience(r.Context(), task.AgentID)
	if err != nil && !isNotFound(err) {
		writeError(w, http.StatusInternalServerError, "failed to load task message")
		return
	}
	reader := ""
	if audience.restricted {
		reader = h.toolDetailsReader(r, middleware.WorkspaceIDFromContext(r.Context()))
	}
	payload := audience.payloadFor(reader, taskMessageToPayload(row, uuidToString(task.ID), uuidToString(task.IssueID)))
	payload.ID = uuidToString(row.ID)
	writeJSON(w, http.StatusOK, payload)
}

// ListTaskMessagesPage returns one cursor-paginated transcript page for daemon
// auth. Daemons that need the complete transcript keep using the legacy array
// endpoint or page through this one with after_seq/after_id.
func (h *Handler) ListTaskMessagesPage(w http.ResponseWriter, r *http.Request) {
	taskID := chi.URLParam(r, "taskId")
	task, ok := h.requireDaemonTaskAccess(w, r, taskID)
	if !ok {
		return
	}
	params, err := parseTaskMessagePageParams(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	data, err := readTaskMessagePage(r.Context(), h.Queries, task.ID, params)
	if err != nil {
		if writeQueryCancellation(w, r, err) {
			return
		}
		writeError(w, http.StatusInternalServerError, "failed to list task messages")
		return
	}
	issueID := uuidToString(task.IssueID)
	resp := make([]protocol.TaskMessagePayload, len(data.rows))
	for i, m := range data.rows {
		payload := taskMessageToPayload(m, taskID, issueID)
		payload.ID = uuidToString(m.ID)
		resp[i] = clipTaskMessagePayload(payload)
	}
	writeJSON(w, http.StatusOK, taskMessagePageResponse(resp, params.limit, data))
}
