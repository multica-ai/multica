package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

var ErrChatSubmissionConflict = errors.New("submission_id was already accepted with a different payload")

var ErrChatSessionNotFound = errors.New("chat session not found")

// ChatSessionSnapshot is the minimal ChatSession wire representation returned
// inline by `/new` so clients can seed their session list synchronously before
// switching activeSessionId (avoiding a dangling-selection race).
type ChatSessionSnapshot struct {
	ID          string  `json:"id"`
	WorkspaceID string  `json:"workspace_id"`
	AgentID     string  `json:"agent_id"`
	CreatorID   string  `json:"creator_id"`
	ProjectID   *string `json:"project_id"`
	Title       string  `json:"title"`
	Status      string  `json:"status"`
	HasUnread   bool    `json:"has_unread"`
	UnreadCount int     `json:"unread_count"`
	LastMessage any     `json:"last_message"`
	Pinned      bool    `json:"pinned"`
	CreatedAt   string  `json:"created_at"`
	UpdatedAt   string  `json:"updated_at"`
}

func chatSessionSnapshotFromRow(s db.ChatSession) *ChatSessionSnapshot {
	var projectID *string
	if s.ProjectID.Valid {
		v := util.UUIDToString(s.ProjectID)
		projectID = &v
	}
	return &ChatSessionSnapshot{
		ID:          util.UUIDToString(s.ID),
		WorkspaceID: util.UUIDToString(s.WorkspaceID),
		AgentID:     util.UUIDToString(s.AgentID),
		CreatorID:   util.UUIDToString(s.CreatorID),
		ProjectID:   projectID,
		Title:       s.Title,
		Status:      s.Status,
		HasUnread:   false,
		UnreadCount: 0,
		LastMessage: nil,
		Pinned:      s.PinnedAt.Valid,
		CreatedAt:   util.TimestampToString(s.CreatedAt),
		UpdatedAt:   util.TimestampToString(s.UpdatedAt),
	}
}

// ChatSubmissionResponse is the original acceptance snapshot. Cancellation,
// queue edits and attachment deletion do not change what was accepted.
type ChatSubmissionResponse struct {
	MessageID        string `json:"message_id"`
	TaskID           string `json:"task_id"`
	SupportsQueue    bool   `json:"supports_queue"`
	Queued           bool   `json:"queued"`
	Steered          bool   `json:"steered,omitempty"`
	MessageCreatedAt string `json:"message_created_at,omitempty"`
	MessageTaskID    string `json:"message_task_id,omitempty"`
	// AttachmentIDs are the attachment rows actually bound to this message by
	// the server. The client diffs these against the ids it requested so it
	// can warn the user when an attachment silently failed to bind — no extra
	// round-trip needed. No `omitempty`: a send that requested attachments but
	// bound none must serialize `[]` (not be omitted), otherwise the client
	// can't tell "all binds failed" from "older server without this field" and
	// would silently skip the very warning this exists for. When no
	// attachments were requested the value is nil → `null`, which the client's
	// guard short-circuits on the requested-ids check.
	AttachmentIDs []string `json:"attachment_ids"`
	// CreatedAt anchors the chat StatusPill timer the instant the user
	// hits send. Without it the front-end falls back to its local clock
	// and the timer "snaps backwards" later when WS events deliver the
	// real created_at. Returning it here means the pill renders 0s from
	// the start with a stable anchor.
	CreatedAt string `json:"created_at"`
	// Direct chat slash-command fields (MUL-11460 M2). Additive and omitempty
	// so older clients ignore them safely.
	Command                string               `json:"command,omitempty"`
	CommandOutput          string               `json:"command_output,omitempty"`
	NewSessionID           string               `json:"new_session_id,omitempty"`
	NewSession             *ChatSessionSnapshot `json:"new_session,omitempty"`
	CreatedIssueID         string               `json:"created_issue_id,omitempty"`
	CreatedIssueIdentifier string               `json:"created_issue_identifier,omitempty"`
}

type chatSubmission struct {
	key         db.GetChatSubmissionReceiptParams
	fingerprint []byte
}

func newChatSubmission(session db.ChatSession, userID pgtype.UUID, content string, attachmentIDs []pgtype.UUID, actorType string, actorID, submissionID pgtype.UUID, steer ...bool) chatSubmission {
	return newChatSubmissionWithMode(session, userID, content, attachmentIDs, actorType, actorID, submissionID, len(steer) > 0 && steer[0], false)
}

func newChatSubmissionWithMode(session db.ChatSession, userID pgtype.UUID, content string, attachmentIDs []pgtype.UUID, actorType string, actorID, submissionID pgtype.UUID, steer, supportsControlCommands bool) chatSubmission {
	ids := make([]string, 0, len(attachmentIDs))
	for _, id := range attachmentIDs {
		ids = append(ids, util.UUIDToString(id))
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	// A structured encoding preserves content bytes and unambiguous boundaries.
	payload, _ := json.Marshal(struct {
		Content                 string   `json:"content"`
		AttachmentIDs           []string `json:"attachment_ids"`
		Steer                   bool     `json:"steer,omitempty"`
		SupportsControlCommands bool     `json:"supports_control_commands,omitempty"`
	}{content, ids, steer, supportsControlCommands})
	hash := sha256.Sum256(payload)
	return chatSubmission{
		key: db.GetChatSubmissionReceiptParams{
			ChatSessionID: session.ID, WorkspaceID: session.WorkspaceID,
			InitiatorUserID: userID, ActorType: actorType, ActorID: actorID, SubmissionID: submissionID,
		},
		fingerprint: hash[:],
	}
}

func (submission chatSubmission) lookup(ctx context.Context, q *db.Queries) (*ChatSubmissionResponse, error) {
	receipt, err := q.GetChatSubmissionReceipt(ctx, submission.key)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read chat submission receipt: %w", err)
	}
	if !bytes.Equal(receipt.RequestFingerprint, submission.fingerprint) {
		return nil, ErrChatSubmissionConflict
	}
	var response ChatSubmissionResponse
	if err := json.Unmarshal(receipt.Response, &response); err != nil {
		return nil, fmt.Errorf("decode chat submission receipt: %w", err)
	}
	return &response, nil
}

func (submission chatSubmission) storeResponse(ctx context.Context, q *db.Queries, response ChatSubmissionResponse) error {
	encoded, err := json.Marshal(response)
	if err != nil {
		return err
	}
	key := submission.key
	if err := q.CreateChatSubmissionReceipt(ctx, db.CreateChatSubmissionReceiptParams{
		ChatSessionID:      key.ChatSessionID,
		WorkspaceID:        key.WorkspaceID,
		InitiatorUserID:    key.InitiatorUserID,
		ActorType:          key.ActorType,
		ActorID:            key.ActorID,
		SubmissionID:       key.SubmissionID,
		RequestFingerprint: submission.fingerprint,
		Response:           encoded,
	}); err != nil {
		return fmt.Errorf("store chat submission receipt: %w", err)
	}
	return nil
}

// LookupDirectChatSubmission must be called only after current authorization.
// It intentionally avoids runtime readiness, overlays and provider lookups.
func (s *TaskService) LookupDirectChatSubmission(ctx context.Context, session db.ChatSession, userID pgtype.UUID, content string, attachmentIDs []pgtype.UUID, actorType string, actorID, submissionID pgtype.UUID, steer ...bool) (*ChatSubmissionResponse, error) {
	return newChatSubmission(session, userID, content, attachmentIDs, actorType, actorID, submissionID, steer...).lookup(ctx, s.Queries)
}

// LookupDirectChatSubmissionWithMode is LookupDirectChatSubmission scoped to
// the caller's control-command capability flag.
func (s *TaskService) LookupDirectChatSubmissionWithMode(ctx context.Context, session db.ChatSession, userID pgtype.UUID, content string, attachmentIDs []pgtype.UUID, actorType string, actorID, submissionID pgtype.UUID, steer, supportsControlCommands bool) (*ChatSubmissionResponse, error) {
	return newChatSubmissionWithMode(session, userID, content, attachmentIDs, actorType, actorID, submissionID, steer, supportsControlCommands).lookup(ctx, s.Queries)
}

// SendDirectChatMessageWithSubmission requires a real transaction even for
// callers which construct TaskService without its usual database wiring.
func (s *TaskService) SendDirectChatMessageWithSubmission(ctx context.Context, session db.ChatSession, agent db.Agent, userID pgtype.UUID, content string, attachmentIDs []pgtype.UUID, actorType string, actorID, submissionID pgtype.UUID, steer ...bool) (*DirectChatSendResult, error) {
	return s.SendDirectChatMessageWithOptions(ctx, session, agent, userID, content, attachmentIDs, actorType, actorID, submissionID, len(steer) > 0 && steer[0], DirectChatSendOptions{})
}

// SendDirectChatMessageWithOptions atomically persists one direct-chat turn with
// optional idempotency key (submissionID) and slash-command options (ForceFresh,
// ChatCommand, CommandArgs).
func (s *TaskService) SendDirectChatMessageWithOptions(
	ctx context.Context,
	session db.ChatSession,
	agent db.Agent,
	userID pgtype.UUID,
	content string,
	attachmentIDs []pgtype.UUID,
	actorType string,
	actorID pgtype.UUID,
	submissionID pgtype.UUID,
	steer bool,
	opts DirectChatSendOptions,
) (*DirectChatSendResult, error) {
	var submission *chatSubmission
	if submissionID.Valid {
		if s.TxStarter == nil {
			return nil, errors.New("chat submission requires a transaction starter")
		}
		subContent := content
		subSteer := steer
		if opts.UseSubmissionPayload {
			subContent = opts.SubmissionContent
			subSteer = opts.SubmissionSteer
		}
		sub := newChatSubmissionWithMode(session, userID, subContent, attachmentIDs, actorType, actorID, submissionID, subSteer, opts.SupportsControlCommands)
		if response, err := sub.lookup(ctx, s.Queries); err != nil {
			return nil, err
		} else if response != nil {
			return &DirectChatSendResult{Replayed: true, Acceptance: response}, nil
		}
		submission = &sub
	}
	return s.sendDirectChatMessage(ctx, session, agent, userID, content, attachmentIDs, actorType, actorID, submission, steer, opts)
}

// StoreDirectChatCommandSubmissionInTx writes a direct-chat slash-command
// idempotency receipt inside a caller-owned database transaction so side
// effects and the receipt commit or roll back atomically.
func StoreDirectChatCommandSubmissionInTx(
	ctx context.Context,
	qtx *db.Queries,
	session db.ChatSession,
	userID pgtype.UUID,
	content string,
	attachmentIDs []pgtype.UUID,
	actorType string,
	actorID pgtype.UUID,
	submissionID pgtype.UUID,
	steer bool,
	supportsControlCommands bool,
	response ChatSubmissionResponse,
) error {
	if !submissionID.Valid {
		return nil
	}
	sub := newChatSubmissionWithMode(session, userID, content, attachmentIDs, actorType, actorID, submissionID, steer, supportsControlCommands)
	return sub.storeResponse(ctx, qtx, response)
}

// RunSerializedChatCommandSubmission acquires a transaction-scoped advisory
// lock keyed to (session, submissionID) so concurrent retries of multi-step
// commands (e.g. `/issue`) serialize cleanly before running fn, re-checking
// committed receipts once the lock is held.
func (s *TaskService) RunSerializedChatCommandSubmission(
	ctx context.Context,
	session db.ChatSession,
	userID pgtype.UUID,
	content string,
	attachmentIDs []pgtype.UUID,
	actorType string,
	actorID pgtype.UUID,
	submissionID pgtype.UUID,
	steer bool,
	supportsControlCommands bool,
	fn func() (ChatSubmissionResponse, error),
) (ChatSubmissionResponse, bool, error) {
	if !submissionID.Valid {
		resp, err := fn()
		return resp, false, err
	}
	if s.TxStarter == nil {
		return ChatSubmissionResponse{}, false, errors.New("chat submission requires a transaction starter")
	}
	sub := newChatSubmissionWithMode(session, userID, content, attachmentIDs, actorType, actorID, submissionID, steer, supportsControlCommands)
	guardTx, err := s.TxStarter.Begin(ctx)
	if err != nil {
		return ChatSubmissionResponse{}, false, fmt.Errorf("begin submission lock tx: %w", err)
	}
	defer guardTx.Rollback(ctx)
	guardQtx := s.Queries.WithTx(guardTx)
	lockKey := fmt.Sprintf("direct_chat_cmd:%s:%s:%s:%s:%s",
		util.UUIDToString(session.ID),
		util.UUIDToString(userID),
		actorType,
		util.UUIDToString(actorID),
		util.UUIDToString(submissionID),
	)
	if err := guardQtx.AcquireChatSubmissionLock(ctx, lockKey); err != nil {
		return ChatSubmissionResponse{}, false, fmt.Errorf("acquire submission lock: %w", err)
	}
	// Under READ COMMITTED, reading through s.Queries observes receipts
	// committed by any earlier holder before it released the advisory lock.
	if existing, err := sub.lookup(ctx, s.Queries); err != nil {
		return ChatSubmissionResponse{}, false, err
	} else if existing != nil {
		return *existing, true, nil
	}
	resp, err := fn()
	if err != nil {
		return ChatSubmissionResponse{}, false, err
	}
	return resp, false, nil
}

func (submission chatSubmission) store(ctx context.Context, q *db.Queries, sent *DirectChatSendResult, attachmentsRequested bool, command string) error {
	response := ChatSubmissionResponse{
		MessageID: util.UUIDToString(sent.Message.ID), TaskID: util.UUIDToString(sent.Task.ID),
		SupportsQueue: true, Queued: sent.Queued, Steered: sent.Steered, MessageTaskID: util.UUIDToString(sent.Message.TaskID), MessageCreatedAt: util.TimestampToString(sent.Message.CreatedAt), CreatedAt: util.TimestampToString(sent.Task.CreatedAt),
		Command: command,
	}
	if attachmentsRequested {
		response.AttachmentIDs = make([]string, 0, len(sent.BoundAttachmentIDs))
		for _, id := range sent.BoundAttachmentIDs {
			response.AttachmentIDs = append(response.AttachmentIDs, util.UUIDToString(id))
		}
	}
	if err := submission.storeResponse(ctx, q, response); err != nil {
		return err
	}
	sent.Acceptance = &response
	return nil
}
