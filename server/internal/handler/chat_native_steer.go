package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/agentsapiruntime"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Retry tasks share their parent's immutable input. The first selected task
// stores its delivery receipt before any upstream POST.
// A process crash can leave the delivery unknown, never eligible for FIFO.
type chatSteerReceipt struct {
	Kind         string `json:"kind"`
	Status       string `json:"status"`
	MessageID    string `json:"message_id"`
	TargetTaskID string `json:"target_task_id,omitempty"`
	SessionID    string `json:"session_id,omitempty"`
	ThreadID     string `json:"thread_id,omitempty"`
	TurnID       string `json:"turn_id,omitempty"`
	EventID      string `json:"event_id,omitempty"`
	Revision     int64  `json:"revision,omitempty"`
	WaitUntil    int64  `json:"wait_until,omitempty"`
}

// A process may stop while waiting, before it attempts the upstream write.
// The durable reservation keeps FIFO from claiming that message after restart.
func (s chatSteerReceipt) displayStatus() string {
	if s.Status == "waiting" && !time.Now().Before(time.UnixMilli(s.WaitUntil)) {
		return "rejected"
	}
	return s.Status
}

// Both submission and transcript reads use the original message's first reservation.
// Keep the receipt on that task so reconciliation updates a single row.
const chatSteerReceipts = `SELECT DISTINCT ON (m.id) t.id,t.result
	FROM chat_message m JOIN agent_task_queue t ON t.chat_session_id=m.chat_session_id
		AND COALESCE(t.chat_input_task_id,t.id)=m.task_id
	WHERE m.chat_session_id=$1 AND m.id=ANY($2::uuid[]) AND t.result->>'kind'='chat_steer'
		AND t.result->>'message_id'=m.id::text
	ORDER BY m.id,t.completed_at,t.id`

type nativeChatSteer interface {
	Target(context.Context, string) (string, string, error)
	Send(context.Context, string, string, string, string, string, string, ...agentsapiruntime.SteerAttachment) (string, error)
	Recover(context.Context, string, string, string, string) (string, error)
	Status(context.Context, string, string, string) (string, error)
}

func (h *Handler) chatSteerClient(ctx context.Context, q dbExecutor, ws pgtype.UUID, revision int64) (*agentsapiruntime.SteerClient, int64, error) {
	var sealed string
	var current int64
	err := q.QueryRow(ctx, `SELECT c.config_encrypted,c.revision FROM cloud_agent_connection c
		JOIN member m ON m.workspace_id=c.workspace_id AND m.user_id=c.owner_id
		WHERE c.workspace_id=$1 AND c.provider='agents_api' AND c.enabled
		AND m.role IN ('owner','admin') AND ($2::bigint=0 OR c.revision=$2)`, ws, revision).Scan(&sealed, &current)
	if err != nil {
		return nil, 0, err
	}
	raw, err := h.openVCSSecret(sealed)
	if err != nil {
		return nil, 0, err
	}
	var cfg managedCloudSettings
	if err = json.Unmarshal([]byte(raw), &cfg); err != nil {
		return nil, 0, err
	}
	client, err := agentsapiruntime.NewSteerClient(ctx, cfg.BaseURL, cfg.Token)
	return client, current, err
}

// Omitted for other providers. An empty turn keeps a native follow-up in FIFO
// until the managed primary thread exposes a target.
func (h *Handler) pendingChatSteerTurn(ctx context.Context, session db.ChatSession, taskID pgtype.UUID, status string) (*string, error) {
	var sessionID pgtype.Text
	err := h.DB.QueryRow(ctx, `SELECT t.session_id FROM agent_task_queue t
		JOIN agent_runtime r ON r.id=t.runtime_id AND r.workspace_id=$3 AND r.provider='agents_api'
		WHERE t.id=$1 AND t.chat_session_id=$2`, taskID, session.ID, session.WorkspaceID).Scan(&sessionID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var turn string
	if status == "running" && sessionID.Valid {
		lookup, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		client, _, err := h.chatSteerClient(lookup, h.DB, session.WorkspaceID, 0)
		if err == nil {
			_, turn, _ = client.Target(lookup, sessionID.String)
		}
	}
	return &turn, nil
}

func (h *Handler) steerQueuedChat(w http.ResponseWriter, r *http.Request, tx pgx.Tx, session db.ChatSession, agent db.Agent, taskID pgtype.UUID, userID string) {
	ctx := r.Context()
	ws := uuidToString(session.WorkspaceID)
	actorType, actorID := h.resolveActor(r, userID, ws)
	qtx := h.Queries.WithTx(tx)
	if agent.ArchivedAt.Valid || session.Status != "active" || !canInvokeAgentWithQueries(ctx, qtx, agent, actorType, actorID, invokeOriginatorWithQueries(r, qtx, actorType, actorID), ws) {
		h.writeDispatchBlocked(w, http.StatusForbidden, ReasonInvocationNotAllowed)
		return
	}
	var in struct {
		Expected string `json:"expected_active_task_id"`
		TurnID   string `json:"expected_turn_id"`
	}
	decodeErr := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2048)).Decode(&in)
	expected, idErr := util.ParseUUID(in.Expected)
	if decodeErr != nil || idErr != nil || expected == taskID {
		writeError(w, 409, "refresh the chat and select its current reply")
		return
	}
	var status, content, messageKind string
	var channelIngested bool
	var revision int64
	var messageID, quotedMessageID pgtype.UUID
	err := tx.QueryRow(ctx, `SELECT t.status,m.id,m.content,m.message_kind,m.channel_ingested,m.quoted_message_id,
		COALESCE((SELECT revision FROM cloud_agent_connection WHERE workspace_id=$5 AND provider='agents_api' AND enabled),0)
		FROM agent_task_queue t JOIN chat_message m ON m.task_id=COALESCE(t.chat_input_task_id,t.id)
		AND m.chat_session_id=t.chat_session_id AND m.role='user'
		WHERE t.id=$1 AND t.chat_session_id=$2 AND t.agent_id=$3 AND t.runtime_id=$4
		ORDER BY m.created_at,m.id LIMIT 1
		FOR UPDATE OF t,m`, taskID, session.ID, agent.ID, agent.RuntimeID, session.WorkspaceID).Scan(&status, &messageID, &content, &messageKind, &channelIngested, &quotedMessageID, &revision)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			writeError(w, 409, "message is no longer available for steering")
		} else {
			writeError(w, 500, "could not load queued chat message")
		}
		return
	}
	// Platform inputs, channel deliveries and explicit skill selections need their own turn.
	if messageKind != protocol.ChatMessageKindMessage || channelIngested || strings.Contains(content, "](slash://skill/") {
		writeError(w, http.StatusConflict, "this input must run as a queued turn")
		return
	}
	var receipt chatSteerReceipt
	err = tx.QueryRow(ctx, chatSteerReceipts, session.ID, []pgtype.UUID{messageID}).Scan(nil, &receipt)
	if err == nil {
		if status == "queued" {
			_, err = tx.Exec(ctx, `UPDATE agent_task_queue SET status='cancelled',completed_at=now() WHERE id=$1`, taskID)
			if err != nil || tx.Commit(ctx) != nil {
				writeError(w, 500, "could not retire queued chat message")
				return
			}
		}
		writeJSON(w, 200, PrioritizeQueuedChatTaskResponse{TaskID: uuidToString(taskID), SteerStatus: receipt.displayStatus()})
		return
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		writeError(w, 500, "could not load chat steer receipt")
		return
	}
	if status != "queued" {
		writeError(w, 409, "message is no longer queued")
		return
	}
	message := []db.ChatMessage{{ID: messageID, Content: content, QuotedMessageID: quotedMessageID}}
	if err := prependChatQuotes(ctx, qtx, session.ID, session.WorkspaceID, message); err != nil {
		writeError(w, 500, "could not load quoted chat message")
		return
	}
	// Reserve the user's selected input before any network I/O. Closing the
	// browser must not turn an explicit steer into an ordinary queued turn.
	deadline := time.Now().Add(30 * time.Second)
	receipt = chatSteerReceipt{Kind: "chat_steer", MessageID: uuidToString(messageID),
		TargetTaskID: uuidToString(expected), Status: "waiting", WaitUntil: deadline.UnixMilli(), Revision: revision}
	attachments, err := h.chatSteerAttachments(ctx, tx, session, messageID)
	if err != nil {
		writeError(w, 500, "could not load chat steer attachments")
		return
	}
	before, err := json.Marshal(receipt)
	if err == nil {
		_, err = tx.Exec(ctx, `UPDATE agent_task_queue SET status='cancelled',completed_at=now(),result=$2 WHERE id=$1`, taskID, before)
	}
	if err != nil || tx.Commit(ctx) != nil {
		writeError(w, 500, "could not reserve chat steer")
		return
	}
	// The request still owns this single delivery attempt after a browser
	// disconnect. The deadline bounds it independently of the HTTP client.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	wait, stop := context.WithDeadline(ctx, deadline)
	var client nativeChatSteer
	if revision > 0 {
		client, _, err = h.chatSteerClient(wait, h.DB, session.WorkspaceID, revision)
	}
	ready := revision > 0 && err == nil && h.waitChatSteerTarget(wait, session, agent, expected, in.TurnID, client, &receipt)
	stop()
	receipt.WaitUntil = 0
	receipt.Status = "rejected"
	if ready {
		receipt.Status = "unknown"
	}
	reserved, err := json.Marshal(receipt)
	if err != nil {
		writeError(w, 500, "could not encode chat steer receipt")
		return
	}
	// Recheck the local owner after the remote read. The remote POST itself
	// uses expected_turn_id to close the remaining race with turn completion.
	err = h.DB.QueryRow(ctx, `UPDATE agent_task_queue SET result=CASE WHEN $4::boolean AND NOT EXISTS (
			SELECT 1 FROM agent_task_queue head WHERE head.id=$5 AND head.status='running'
			AND head.session_id=$6 AND head.chat_session_id=$7 AND head.runtime_id=$8)
		THEN jsonb_set($3::jsonb,'{status}','"rejected"') ELSE $3::jsonb END
		WHERE id=$1 AND result=$2::jsonb RETURNING result`,
		taskID, before, reserved, ready, expected, receipt.SessionID, session.ID, agent.RuntimeID).Scan(&reserved)
	if err != nil || json.Unmarshal(reserved, &receipt) != nil {
		writeError(w, 503, "read the original chat message to check steer delivery")
		return
	}
	if receipt.Status == "rejected" {
		writeJSON(w, 200, PrioritizeQueuedChatTaskResponse{TaskID: uuidToString(taskID), SteerStatus: receipt.Status})
		return
	}
	before = reserved
	receipt.EventID, err = client.Send(ctx, receipt.SessionID, receipt.ThreadID, receipt.TurnID, receipt.MessageID, receipt.TargetTaskID, message[0].Content, attachments...)
	switch {
	case err == nil:
		// The POST echoes the persisted input. The harness acknowledges it
		// separately with session.input_status on the original turn.
		receipt.Status = "submitted"
	case agentsapiruntime.IsSteerRejected(err):
		receipt.Status = "rejected"
	}
	if err = h.saveChatSteer(ctx, taskID, before, &receipt); err != nil {
		writeError(w, 503, "read the original chat message to check steer delivery")
		return
	}
	writeJSON(w, 200, PrioritizeQueuedChatTaskResponse{TaskID: uuidToString(taskID), SteerStatus: receipt.displayStatus()})
}

// Wait only for the original local task to start. A successor in the same
// remote Session is never an eligible target.
func (h *Handler) waitChatSteerTarget(ctx context.Context, session db.ChatSession, agent db.Agent, expected pgtype.UUID, turn string, client nativeChatSteer, receipt *chatSteerReceipt) bool {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		var status, sessionID string
		err := h.DB.QueryRow(ctx, `SELECT t.status,COALESCE(t.session_id,'') FROM agent_task_queue t
			JOIN cloud_agent_connection c ON c.workspace_id=$4 AND c.provider='agents_api' AND c.enabled AND c.revision=$5
			JOIN member m ON m.workspace_id=c.workspace_id AND m.user_id=c.owner_id AND m.role IN ('owner','admin')
			WHERE t.id=$1 AND t.chat_session_id=$2 AND t.runtime_id=$3 AND t.agent_id=$6
			AND t.status IN ('queued','dispatched','running')`,
			expected, session.ID, agent.RuntimeID, session.WorkspaceID, receipt.Revision, agent.ID).Scan(&status, &sessionID)
		if err != nil {
			return false
		}
		if status == "running" && sessionID != "" {
			threadID, turnID, err := client.Target(ctx, sessionID)
			if err == nil && turnID != "" {
				if turn != "" && turn != turnID {
					return false
				}
				receipt.SessionID, receipt.ThreadID, receipt.TurnID = sessionID, threadID, turnID
				return ctx.Err() == nil
			}
		}
		if turn != "" {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
}

func (h *Handler) chatSteerAttachments(ctx context.Context, tx pgx.Tx, session db.ChatSession, messageID pgtype.UUID) ([]agentsapiruntime.SteerAttachment, error) {
	rows, err := tx.Query(ctx, `SELECT id::text,filename,content_type,size_bytes,url FROM attachment
		WHERE workspace_id=$1 AND chat_session_id=$2 AND chat_message_id=$3 ORDER BY created_at,id`,
		session.WorkspaceID, session.ID, messageID)
	if err != nil {
		return nil, err
	}
	prefix := workspaceUploadNamespace + uuidToString(session.WorkspaceID) + "/"
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (agentsapiruntime.SteerAttachment, error) {
		var a agentsapiruntime.SteerAttachment
		var rawURL string
		if err := row.Scan(&a.ID, &a.Filename, &a.ContentType, &a.SizeBytes, &rawURL); err != nil {
			return a, err
		}
		// Validate ownership even for CLI-only originals that Send never opens.
		if h.Storage == nil {
			return a, nil
		}
		key := h.ownedStorageKey(rawURL)
		if !strings.HasPrefix(key, prefix) || !fs.ValidPath(key) || strings.Contains(key, `\`) {
			return a, nil
		}
		a.Open = func(ctx context.Context) (io.ReadCloser, error) {
			return h.Storage.GetReader(ctx, key)
		}
		return a, nil
	})
}

// A reader can discover an applied receipt before the sender records its
// acceptance. Compare and swap so a late response never regresses the status.
func (h *Handler) saveChatSteer(ctx context.Context, id pgtype.UUID, before []byte, receipt *chatSteerReceipt) error {
	after, err := json.Marshal(receipt)
	if err != nil {
		return err
	}
	tag, err := h.DB.Exec(ctx, `UPDATE agent_task_queue SET result=$3 WHERE id=$1 AND result=$2::jsonb`, id, before, after)
	if err != nil || tag.RowsAffected() > 0 {
		return err
	}
	var current []byte
	if err = h.DB.QueryRow(ctx, `SELECT result FROM agent_task_queue WHERE id=$1`, id).Scan(&current); err != nil {
		return err
	}
	return json.Unmarshal(current, receipt)
}

// Read-only upstream reconciliation also covers the window between an HTTP
// submission and writing its receipt. Never resubmit on a transcript read.
func (h *Handler) chatSteerStatuses(ctx context.Context, session db.ChatSession, messages []ChatMessageResponse) error {
	index := make(map[string]int)
	var ids []pgtype.UUID
	for i, m := range messages {
		if m.Role == "user" && m.TaskID != nil {
			ids = append(ids, parseUUID(m.ID))
			index[m.ID] = i
		}
	}
	if len(ids) == 0 {
		return nil
	}
	rows, err := h.DB.Query(ctx, chatSteerReceipts, session.ID, ids)
	if err != nil {
		return err
	}
	type record struct {
		ID  pgtype.UUID
		Raw []byte
	}
	records, err := pgx.CollectRows(rows, pgx.RowToStructByPos[record])
	if err != nil {
		return err
	}
	lookup, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	for _, rec := range records {
		var s chatSteerReceipt
		if err = json.Unmarshal(rec.Raw, &s); err != nil {
			return err
		}
		i, found := index[s.MessageID]
		if !found {
			continue
		}
		if (s.Status == "submitted" || s.Status == "accepted" || s.Status == "unknown") && s.TurnID != "" && lookup.Err() == nil {
			previousEventID, previousStatus := s.EventID, s.Status
			client, _, e := h.chatSteerClient(lookup, h.DB, session.WorkspaceID, s.Revision)
			if e == nil && s.EventID == "" {
				s.EventID, e = client.Recover(lookup, s.SessionID, s.ThreadID, s.TurnID, s.MessageID)
				if e == nil && s.EventID != "" {
					s.Status = "submitted"
				}
			}
			if e == nil && s.EventID != "" {
				state, e := client.Status(lookup, s.SessionID, s.EventID, s.TurnID)
				if e == nil && state != "" {
					s.Status = state
				}
			}
			if s.EventID != previousEventID || s.Status != previousStatus {
				if err = h.saveChatSteer(ctx, rec.ID, rec.Raw, &s); err != nil {
					return err
				}
			}
		}
		messages[i].SteerStatus = s.displayStatus()
	}
	return nil
}
