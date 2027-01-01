package service

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

var ErrChatSubmissionConflict = errors.New("submission_id was already accepted with a different payload")

var ErrChatSessionNotFound = errors.New("chat session not found")

// ErrQuotedMessageUnavailable rejects a quote whose original is not a
// readable message of the same chat. Nothing is persisted.
var ErrQuotedMessageUnavailable = errors.New("quoted message is not available in this chat")

// ChatSendMode distinguishes ordinary steering (including its forced queue
// fallback) from a deliberate one-message override. Omitted fields preserve
// existing callers and submission fingerprints.
type ChatSendMode struct {
	Steer         bool `json:"steer,omitempty"`
	PreserveOrder bool `json:"preserve_order,omitempty"`
	// QuotedMessageID is the earlier message of this chat being replied to.
	QuotedMessageID string `json:"quoted_message_id,omitempty"`
	// ResendMessageID is the earlier user message of this chat being sent
	// again. The new message gets its own copies of that message's files.
	ResendMessageID string `json:"resend_message_id,omitempty"`
	// ResendCopies are those copies, stored by the handler before the send.
	ResendCopies ChatResendCopies `json:"-"`
	// ExpectedRuntimeID refuses the send when the chat's agent runs elsewhere
	// by the time the message is written. Copying a resend's files takes long
	// enough for another tab to switch it, and the files would go to a machine
	// the sender did not pick.
	ExpectedRuntimeID string `json:"expected_runtime_id,omitempty"`
}

// ChatRuntimeChangedError refuses a send whose ExpectedRuntimeID is outdated.
type ChatRuntimeChangedError struct {
	// RuntimeID is where the chat's agent runs now.
	RuntimeID pgtype.UUID
}

func (e *ChatRuntimeChangedError) Error() string {
	return "the runtime was switched; please send again"
}

// ChatResendCopies are the stored copies of an earlier message's files.
type ChatResendCopies struct {
	// BatchID is the source_context_id the objects are recorded under until
	// the send transaction owns them.
	BatchID pgtype.UUID
	Files   []ChatAttachmentCopy
}

// ChatAttachmentCopy is a stored copy of one file. Its row is created by the
// send transaction that binds it.
type ChatAttachmentCopy struct {
	Source db.Attachment
	ID     pgtype.UUID
	URL    string
}

// chatLinkTarget finds what a Markdown link, image or file card points at, and
// the src of an image the editor wrote as HTML because it was resized. Builder
// messages are JSON, so the quote before that src may be escaped.
var chatLinkTarget = regexp.MustCompile(`(?:\]\(<?|\bsrc=\\?")[^\s()<>"\\]+`)

// pointToChatCopies makes the links in content open the copies instead of the
// files they were made from. A link holds either the attachment ID or, for
// publicly readable storage, the object URL. The same ID written as text stays.
func pointToChatCopies(content string, copies []ChatAttachmentCopy) string {
	if len(copies) == 0 {
		return content
	}
	pairs := make([]string, 0, len(copies)*4)
	for _, c := range copies {
		pairs = append(pairs, c.Source.Url, c.URL,
			"/api/attachments/"+util.UUIDToString(c.Source.ID)+"/", "/api/attachments/"+util.UUIDToString(c.ID)+"/")
	}
	return chatLinkTarget.ReplaceAllStringFunc(content, strings.NewReplacer(pairs...).Replace)
}

// bindChatResendCopies creates the rows of the copies and takes their objects
// over from cleanup, which must happen in one transaction.
func bindChatResendCopies(ctx context.Context, q *db.Queries, session db.ChatSession, copies ChatResendCopies, uploaderType string, uploaderID pgtype.UUID) ([]pgtype.UUID, error) {
	ids := make([]pgtype.UUID, 0, len(copies.Files))
	for _, c := range copies.Files {
		if _, err := q.CreateAttachment(ctx, db.CreateAttachmentParams{
			ID: c.ID, WorkspaceID: session.WorkspaceID, ChatSessionID: session.ID,
			UploaderType: uploaderType, UploaderID: uploaderID,
			Filename: c.Source.Filename, Url: c.URL, ContentType: c.Source.ContentType,
			SizeBytes: c.Source.SizeBytes, Width: c.Source.Width, Height: c.Source.Height,
		}); err != nil {
			return nil, fmt.Errorf("create resent chat attachment: %w", err)
		}
		ids = append(ids, c.ID)
	}
	owned, err := q.DeletePendingSourceContextObjectIntents(ctx, db.DeletePendingSourceContextObjectIntentsParams{
		WorkspaceID: session.WorkspaceID, SourceContextID: copies.BatchID,
	})
	if err != nil {
		return nil, fmt.Errorf("take over resent chat files: %w", err)
	}
	if len(owned) != len(copies.Files) {
		return nil, fmt.Errorf("resent chat files are being cleaned up: own %d, want %d", len(owned), len(copies.Files))
	}
	return ids, nil
}

// ChatSubmissionResponse is the original acceptance snapshot. Cancellation,
// queue edits and attachment deletion do not change what was accepted.
type ChatSubmissionResponse struct {
	QueueAfterTaskID string `json:"queue_after_task_id,omitempty"`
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
}

type chatSubmission struct {
	key         db.GetChatSubmissionReceiptParams
	fingerprint []byte
}

func newChatSubmission(session db.ChatSession, userID pgtype.UUID, content string, attachmentIDs []pgtype.UUID, actorType string, actorID, submissionID pgtype.UUID, mode ChatSendMode) chatSubmission {
	ids := make([]string, 0, len(attachmentIDs))
	for _, id := range attachmentIDs {
		ids = append(ids, util.UUIDToString(id))
	}
	slices.Sort(ids)
	ids = slices.Compact(ids)
	// A structured encoding preserves content bytes and unambiguous boundaries.
	payload, _ := json.Marshal(struct {
		Content       string   `json:"content"`
		AttachmentIDs []string `json:"attachment_ids"`
		ChatSendMode
	}{content, ids, mode})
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

// LookupDirectChatSubmission must be called only after current authorization.
// It intentionally avoids runtime readiness, overlays and provider lookups.
func (s *TaskService) LookupDirectChatSubmission(ctx context.Context, session db.ChatSession, userID pgtype.UUID, content string, attachmentIDs []pgtype.UUID, actorType string, actorID, submissionID pgtype.UUID, mode ChatSendMode) (*ChatSubmissionResponse, error) {
	return newChatSubmission(session, userID, content, attachmentIDs, actorType, actorID, submissionID, mode).lookup(ctx, s.Queries)
}

// SendDirectChatMessageWithSubmission requires a real transaction even for
// callers which construct TaskService without its usual database wiring.
func (s *TaskService) SendDirectChatMessageWithSubmission(ctx context.Context, session db.ChatSession, agent db.Agent, userID pgtype.UUID, content string, attachmentIDs []pgtype.UUID, actorType string, actorID, submissionID pgtype.UUID, mode ChatSendMode) (*DirectChatSendResult, error) {
	if !submissionID.Valid {
		return nil, errors.New("submission_id is required for keyed chat send")
	}
	if s.TxStarter == nil {
		return nil, errors.New("chat submission requires a transaction starter")
	}
	submission := newChatSubmission(session, userID, content, attachmentIDs, actorType, actorID, submissionID, mode)
	if response, err := submission.lookup(ctx, s.Queries); err != nil {
		return nil, err
	} else if response != nil {
		return &DirectChatSendResult{Replayed: true, Acceptance: response}, nil
	}
	return s.sendDirectChatMessage(ctx, session, agent, userID, content, attachmentIDs, actorType, actorID, &submission, mode)
}

func (submission chatSubmission) store(ctx context.Context, q *db.Queries, sent *DirectChatSendResult, attachmentsRequested bool) error {
	response := ChatSubmissionResponse{
		QueueAfterTaskID: sent.QueueAfterTaskID,
		MessageID:        util.UUIDToString(sent.Message.ID), TaskID: util.UUIDToString(sent.Task.ID),
		SupportsQueue: true, Queued: sent.Queued, Steered: sent.Steered, MessageTaskID: util.UUIDToString(sent.Message.TaskID), MessageCreatedAt: util.TimestampToString(sent.Message.CreatedAt), CreatedAt: util.TimestampToString(sent.Task.CreatedAt),
	}
	if attachmentsRequested {
		response.AttachmentIDs = make([]string, 0, len(sent.BoundAttachmentIDs))
		for _, id := range sent.BoundAttachmentIDs {
			response.AttachmentIDs = append(response.AttachmentIDs, util.UUIDToString(id))
		}
	}
	encoded, err := json.Marshal(response)
	if err != nil {
		return err
	}
	key := submission.key
	if err := q.CreateChatSubmissionReceipt(ctx, db.CreateChatSubmissionReceiptParams{
		ChatSessionID: key.ChatSessionID, WorkspaceID: key.WorkspaceID, InitiatorUserID: key.InitiatorUserID,
		ActorType: key.ActorType, ActorID: key.ActorID, SubmissionID: key.SubmissionID,
		RequestFingerprint: submission.fingerprint, Response: encoded,
	}); err != nil {
		return fmt.Errorf("store chat submission receipt: %w", err)
	}
	sent.Acceptance = &response
	return nil
}
