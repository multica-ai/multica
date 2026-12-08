package handler

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/transcript"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
	"github.com/multica-ai/multica/server/pkg/redact"
)

const (
	transcriptDescriptorTTL = 60 * time.Second
	transcriptCheckpointInt = 15 * time.Second
)

// reportTaskMessagesOffloaded handles high-frequency 150ms streaming batches
// without touching PostgreSQL on steady-state ticks:
//  1. Resolves & caches immutable task/scope/runtime/audience metadata once per task.
//  2. Coalesces streaming text/thinking chunks in memory via Transcripts.Append.
//  3. Publishes EventTaskMessage (routed via ScopeTask to active viewers only).
//  4. Periodically checkpoints gzip-compressed NDJSON to Storage for crash safety.
func (h *Handler) reportTaskMessagesOffloaded(w http.ResponseWriter, r *http.Request, taskID string, req TaskMessageBatchRequest) {
	desc, ok := h.resolveTranscriptDescriptor(w, r, taskID)
	if !ok {
		return
	}
	if desc.TranscriptPurged {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		return
	}

	now := time.Now().UTC()
	incoming := make([]transcript.Message, 0, len(req.Messages))
	for _, msg := range req.Messages {
		if len(msg.IdempotencyKey) > 512 {
			writeError(w, http.StatusBadRequest, "message idempotency_key exceeds 512 bytes")
			return
		}
		var id string
		if msg.IdempotencyKey != "" {
			if taskUUID, err := uuid.Parse(taskID); err == nil {
				id = uuid.NewSHA1(taskUUID, []byte(msg.IdempotencyKey)).String()
			}
		}
		if id == "" {
			if u, err := uuid.NewV7(); err == nil {
				id = u.String()
			} else {
				id = uuid.NewString()
			}
		}

		msg.Content = util.SanitizeTextForPostgres(redact.Text(msg.Content))
		msg.Output = util.SanitizeTextForPostgres(redact.Text(msg.Output))
		msg.Type = util.SanitizeTextForPostgres(msg.Type)
		msg.Tool = util.SanitizeTextForPostgres(msg.Tool)
		msg.CallID = util.SanitizeTextForPostgres(msg.CallID)
		if msg.Input != nil {
			msg.Input = redact.InputMap(msg.Input)
			if cleaned, ok := util.SanitizeJSONForPostgres(msg.Input).(map[string]any); ok {
				msg.Input = cleaned
			}
		}

		var rawInput json.RawMessage
		if msg.Input != nil {
			encoded, err := json.Marshal(msg.Input)
			if err != nil {
				writeError(w, http.StatusInternalServerError, "failed to encode task message input")
				return
			}
			rawInput = encoded
		}

		tm := transcript.Message{
			ID:              id,
			TaskID:          taskID,
			Seq:             int32(msg.Seq),
			Type:            msg.Type,
			Input:           rawInput,
			OutputTruncated: msg.OutputTruncated != nil && *msg.OutputTruncated,
			CreatedAt:       now,
		}
		if msg.Tool != "" {
			v := msg.Tool
			tm.Tool = &v
		}
		if msg.CallID != "" {
			v := msg.CallID
			tm.CallID = &v
		}
		if msg.Content != "" {
			v := msg.Content
			tm.Content = &v
		}
		if msg.Output != "" {
			v := msg.Output
			tm.Output = &v
		}
		incoming = append(incoming, tm)
	}

	emitted := h.Transcripts.Append(taskID, incoming)

	if desc.WorkspaceID != "" && (desc.IssueID != "" || desc.ChatSessionID != "") {
		readers := make(map[string]bool, len(desc.ToolDetailsReaders))
		for _, rid := range desc.ToolDetailsReaders {
			readers[rid] = true
		}
		for _, m := range emitted {
			h.Bus.Publish(events.Event{
				Type:                  protocol.EventTaskMessage,
				WorkspaceID:           desc.WorkspaceID,
				ActorType:             "system",
				TaskID:                taskID,
				ChatSessionID:         desc.ChatSessionID,
				ChatSessionOwnerID:    desc.RuntimeOwnerID,
				Payload:               transcriptMessageToPayload(m, taskID, desc.IssueID),
				ToolDetailsRestricted: desc.ToolDetailsPrivate,
				ToolDetailReaders:     readers,
			})
		}
	}

	// Best-effort async periodic checkpoint to object storage for long-running tasks.
	if h.Storage != nil && h.Transcripts.NeedsCheckpoint(taskID, transcriptCheckpointInt) {
		go func(tid string) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if key, count, err := h.Transcripts.FlushToStorage(ctx, tid, h.Storage, false); err == nil && key != "" && h.DB != nil {
				_, _ = h.DB.Exec(ctx,
					`UPDATE agent_task_queue SET transcript_object_key = $2, transcript_message_count = $3 WHERE id = $1`,
					parseUUID(tid), key, count,
				)
			}
		}(taskID)
	}

	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (h *Handler) resolveTranscriptDescriptor(w http.ResponseWriter, r *http.Request, taskID string) (*transcript.Descriptor, bool) {
	if desc, ok := h.Transcripts.GetDescriptor(taskID, transcriptDescriptorTTL); ok {
		return desc, true
	}
	task, scope, ok := h.requireDaemonTaskAccessWithScope(w, r, taskID)
	if !ok {
		return nil, false
	}
	audience, err := h.loadToolDetailsAudience(r.Context(), task.AgentID)
	if err != nil && !isNotFound(err) {
		slog.Warn("load tool details audience failed", "task_id", taskID, "error", err)
	}
	readers := make([]string, 0, len(audience.readers))
	for id := range audience.readers {
		readers = append(readers, id)
	}
	desc := &transcript.Descriptor{
		TaskID:             taskID,
		WorkspaceID:        scope.WorkspaceID,
		IssueID:            uuidToString(task.IssueID),
		ChatSessionID:      uuidToString(task.ChatSessionID),
		AgentID:            uuidToString(task.AgentID),
		RuntimeID:          uuidToString(task.RuntimeID),
		RuntimeOwnerID:     scope.ChatSessionOwnerID,
		TranscriptPurged:   task.TranscriptPurgedAt.Valid,
		ToolDetailsPrivate: audience.restricted,
		ToolDetailsReaders: readers,
	}
	h.Transcripts.SetDescriptor(desc)
	h.Transcripts.SetTaskStatus(taskID, task.Status, 15*time.Second)
	return desc, true
}

// flushTaskTranscript persists any in-memory buffered transcript for taskID to
// object storage and updates the lightweight pointer columns on agent_task_queue.
func (h *Handler) flushTaskTranscript(ctx context.Context, taskID string) {
	if h.Transcripts == nil {
		return
	}
	defer h.Transcripts.InvalidateTask(taskID)
	if h.Storage == nil {
		return
	}
	flushCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	key, count, err := h.Transcripts.FlushToStorage(flushCtx, taskID, h.Storage, true)
	if err != nil {
		slog.Warn("flush task transcript to storage failed", "task_id", taskID, "error", err)
		return
	}
	if key != "" && h.DB != nil {
		_, _ = h.DB.Exec(flushCtx,
			`UPDATE agent_task_queue SET transcript_object_key = $2, transcript_message_count = $3 WHERE id = $1`,
			parseUUID(taskID), key, count,
		)
	}
}

// listTaskMessagesOffloaded checks live in-memory buffer and object storage
// before falling back to legacy PostgreSQL task_message rows.
func (h *Handler) listTaskMessagesOffloaded(ctx context.Context, task db.AgentTaskQueue, taskID string, sinceSeq int32) ([]protocol.TaskMessagePayload, bool, error) {
	issueID := uuidToString(task.IssueID)

	// 1. Live in-memory buffer (active streaming task — 0 PG task_message reads)
	if h.Transcripts != nil {
		if live := h.Transcripts.LiveMessages(taskID, sinceSeq); len(live) > 0 {
			out := make([]protocol.TaskMessagePayload, len(live))
			for i, m := range live {
				out[i] = transcriptMessageToPayload(m, taskID, issueID)
			}
			return out, true, nil
		}
	}

	// 2. Compacted object-storage blob (completed offloaded task)
	if h.Storage != nil && h.DB != nil {
		var objKey *string
		_ = h.DB.QueryRow(ctx, `SELECT transcript_object_key FROM agent_task_queue WHERE id = $1`, task.ID).Scan(&objKey)
		if objKey != nil && *objKey != "" {
			msgs, err := transcript.LoadFromStorage(ctx, h.Storage, *objKey, sinceSeq)
			if err == nil {
				out := make([]protocol.TaskMessagePayload, len(msgs))
				for i, m := range msgs {
					out[i] = transcriptMessageToPayload(m, taskID, issueID)
				}
				return out, true, nil
			}
			slog.Warn("load transcript from object storage failed; falling back to PG", "task_id", taskID, "key", *objKey, "error", err)
		}
	}
	return nil, false, nil
}

func transcriptMessageToPayload(m transcript.Message, taskID, issueID string) protocol.TaskMessagePayload {
	var inputMap map[string]any
	if len(m.Input) > 0 {
		_ = json.Unmarshal(m.Input, &inputMap)
	}
	p := protocol.TaskMessagePayload{
		TaskID:    taskID,
		IssueID:   issueID,
		Seq:       int(m.Seq),
		Type:      m.Type,
		Input:     inputMap,
		CreatedAt: m.CreatedAt.UTC().Format(time.RFC3339Nano),
	}
	if m.OutputTruncated {
		t := true
		p.OutputTruncated = &t
	}
	if m.Tool != nil {
		p.Tool = *m.Tool
	}
	if m.CallID != nil {
		p.CallID = *m.CallID
	}
	if m.Content != nil {
		p.Content = *m.Content
	}
	if m.Output != nil {
		p.Output = *m.Output
	}
	return p
}
