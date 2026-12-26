package telegram

// Outbound media: the last hop for files an agent produced. The agent side is
// platform-agnostic — `multica attachment upload <path>` puts the file in
// object storage and CompleteTask binds it to the assistant message. This file
// sends those attachments into the Telegram chat once the reply text has
// settled, each as its own sendPhoto / sendDocument / … message (Telegram has
// no way to embed a file in a text message). Mirrors wecom/outbound_media.go.
//
// Duplicates: delivery starts only from the call that ended the turn — settled
// it as delivered, or closed it as an empty completion — and the delivery row
// lets exactly one call do that across replicas, replays and retries; a
// duplicate chat:done finds the turn already ended and sends nothing. A crash
// mid-way loses the remaining files; nothing resends, because Telegram offers
// no idempotency key and a duplicate cannot be taken back.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// Bot API upload ceilings: 10 MB for a photo, 50 MB for anything else. A photo
// past its ceiling still travels, as a document.
const (
	maxOutboundPhotoBytes = 10 << 20
	maxOutboundFileBytes  = 50 << 20
	// attachmentBudget bounds one reply's whole delivery — every object read
	// and every upload, and the notice's wait for a rate limit to lift.
	// Nothing waits on it.
	attachmentBudget = 5 * time.Minute
	// maxConcurrentAttachmentDeliveries bounds the deliveries in flight, and
	// with them the goroutines and the resident bytes (one object at a time
	// each). Admission is decided before anything is spawned: a reply that
	// finds every slot busy is shed with the notice, never queued.
	maxConcurrentAttachmentDeliveries = 4
	// The attachment lookup is a side-effect-free read, so a failure is
	// retried a few times before the member is told; the whole retry stays
	// well under a second of the worker's time.
	attachmentLookupAttempts   = 3
	attachmentLookupRetryDelay = 250 * time.Millisecond
	// attachmentRetryLimit is the longest 429 backoff an upload waits out
	// before sending again; past it the delivery would hold its slot too
	// long, and the file is left in Multica with the notice.
	attachmentRetryLimit = 30 * time.Second
)

// The two notices say only what is known at the point they are sent.
const (
	// attachmentNoticeText: a file is known to exist and may not have
	// arrived. It has to hold in every ending that leads here — a refused
	// upload, a shed delivery, and a send whose response was lost after
	// Telegram accepted it — so it claims nothing about what did or did not
	// land.
	attachmentNoticeText = "⚠️ I couldn't confirm that every file from this reply reached Telegram. Anything missing is still attached to the reply in Multica."
	// attachmentLookupFailedText: the lookup itself failed, so whether the
	// reply had files at all is unknown. Saying nothing would leave a member
	// waiting for a file the text refers to; claiming a file existed would
	// be a guess.
	attachmentLookupFailedText = "⚠️ I couldn't check whether this reply had files attached, so if it did, they were not sent. They stay attached to the reply in Multica."
)

// EnableFileDelivery turns on the attachment hop. Call at boot, before
// Register. Without it — no object storage — replies are text only, and the
// agent is told as much per turn.
func (o *Outbound) EnableFileDelivery(objects objectStore) {
	o.objects = objects
}

var attachmentSlots = make(chan struct{}, maxConcurrentAttachmentDeliveries)

// deliverAttachments sends the files bound to a reply once its text is in the
// chat. The lookup runs here, on the terminal worker: a reply with nothing
// bound — the common case — costs one indexed read and no goroutine, and a
// delivery is spawned only for files known to exist, under a slot claimed
// first. Called after the turn is ended, so the lease is no longer held.
func (o *Outbound) deliverAttachments(ctx context.Context, reply *terminalReply) {
	if o.objects == nil || reply.target == nil {
		return
	}
	messageID, err := util.ParseUUID(chatDoneMessageID(reply.event.Payload))
	if err != nil || !messageID.Valid {
		return // a turn with no assistant message has nothing bound to it
	}
	workspaceID, err := util.ParseUUID(reply.event.WorkspaceID)
	if err != nil || !workspaceID.Valid {
		return
	}
	target := *reply.target
	api := newBotAPI(o.apiBase, target.botToken, o.client)
	rows, err := o.lookupAttachments(ctx, messageID, workspaceID)
	if err != nil {
		// Whether the reply had files is now unknown. The text is already on
		// the member's screen and may refer to one, so this is said, in words
		// that do not presume a file existed.
		o.logger.WarnContext(ctx, "telegram outbound: attachment lookup failed", "error", err, "chat_message_id", uuidText(messageID))
		o.tellUser(ctx, api, target, attachmentLookupFailedText)
		return
	}
	if len(rows) == 0 {
		return
	}
	select {
	case attachmentSlots <- struct{}{}:
	default:
		// Every slot is uploading. The files are known to exist, so this is
		// said, not just logged; they stay in Multica.
		o.logger.WarnContext(ctx, "telegram outbound: attachment delivery shed, every slot busy",
			"attachments", len(rows), "chat_message_id", uuidText(messageID))
		o.tellUser(ctx, api, target, attachmentNoticeText)
		return
	}
	o.spawn(func() {
		release := sync.OnceFunc(func() { <-attachmentSlots })
		defer release()
		ctx, cancel := context.WithTimeout(context.Background(), attachmentBudget)
		defer cancel()
		failed, backoff := o.sendAttachments(ctx, api, rows, target)
		// The slot bounds the uploads and the bytes they hold. The notice
		// holds neither, so it gives the slot back before it waits.
		release()
		if failed > 0 {
			o.tellUserAfter(ctx, api, target, attachmentNoticeText, backoff)
		}
	})
}

// lookupAttachments reads the files bound to the reply, retrying a failed
// read a few times. Each attempt is detached from the call budget the text
// delivery ran under, which may have just about run out, and bounded on its
// own; the spacing goes through o.wait so a test does not sleep.
func (o *Outbound) lookupAttachments(ctx context.Context, messageID, workspaceID pgtype.UUID) ([]db.Attachment, error) {
	var err error
	for attempt := 0; attempt < attachmentLookupAttempts; attempt++ {
		if attempt > 0 && o.wait(ctx, attachmentLookupRetryDelay) != nil {
			break
		}
		readCtx, cancel := o.recordContext(ctx)
		var rows []db.Attachment
		rows, err = o.q.ListAttachmentsByChatMessage(readCtx, db.ListAttachmentsByChatMessageParams{
			ChatMessageID: messageID, WorkspaceID: workspaceID,
		})
		cancel()
		if err == nil {
			return rows, nil
		}
	}
	return nil, err
}

// sendAttachments delivers every file bound to one reply and reports how many
// were not confirmed delivered. Files are independent: one that fails does
// not stop the rest. A 429 is not ignored, though: Telegram limits a bot per
// chat, so the next file would be refused the same way. A short backoff the
// upload's own retry did not clear is waited out before the next file; one
// past attachmentRetryLimit stops the delivery, the files after it counted as
// not delivered. Either way the backoff still owed is returned for the notice
// to wait out.
func (o *Outbound) sendAttachments(ctx context.Context, api *botAPI, rows []db.Attachment, target replyTarget) (failed int, backoff time.Duration) {
	for i, row := range rows {
		if backoff > 0 {
			if o.wait(ctx, backoff) != nil {
				o.logger.WarnContext(ctx, "telegram outbound: delivery budget ran out, remaining attachments not sent",
					"attachments", len(rows)-i)
				return failed + len(rows) - i, backoff
			}
			backoff = 0
		}
		err := o.sendAttachment(ctx, api, row, target)
		if err == nil {
			continue
		}
		failed++
		o.logger.WarnContext(ctx, "telegram outbound: attachment not confirmed delivered",
			"error", err, "attachment_id", uuidText(row.ID), "content_type", row.ContentType, "size_bytes", row.SizeBytes)
		retry, ok := retryAfter(err)
		if !ok {
			continue
		}
		if retry > attachmentRetryLimit {
			if rest := len(rows) - i - 1; rest > 0 {
				o.logger.WarnContext(ctx, "telegram outbound: chat is rate limited, remaining attachments not sent",
					"attachments", rest, "retry_after", retry)
				failed += rest
			}
			return failed, retry
		}
		backoff = retry
	}
	return failed, backoff
}

// tellUser puts a notice into the conversation, best effort and on its own
// short budget: every caller is already on a path where something went wrong.
func (o *Outbound) tellUser(ctx context.Context, api *botAPI, target replyTarget, text string) {
	sendCtx, cancel := o.recordContext(ctx)
	defer cancel()
	if err := o.sendNotice(sendCtx, api, target, text); err != nil {
		o.logger.WarnContext(ctx, "telegram outbound: could not tell the user about the file", "error", err)
	}
}

// tellUserAfter is tellUser at the end of a delivery, where the chat may be
// rate limited: it first waits out the backoff the uploads ran into, then one
// 429 on the notice itself. A 429 means nothing was posted, so the notice
// cannot land twice. A notice sent without waiting keeps tellUser's own
// budget, so a delivery whose uploads used up the budget still says so; one
// sent after a wait stays inside the delivery's budget, which the wait was
// already counted against.
func (o *Outbound) tellUserAfter(ctx context.Context, api *botAPI, target replyTarget, text string, backoff time.Duration) {
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		budget := o.recordContext
		if backoff > 0 {
			if o.wait(ctx, backoff) != nil {
				o.logger.WarnContext(ctx, "telegram outbound: could not tell the user about the file, the chat's rate limit outlasted the delivery budget",
					"retry_after", backoff)
				return
			}
			budget = func(ctx context.Context) (context.Context, context.CancelFunc) {
				return context.WithTimeout(ctx, deliveryRecordTimeout)
			}
		}
		sendCtx, cancel := budget(ctx)
		err = o.sendNotice(sendCtx, api, target, text)
		cancel()
		retry, ok := retryAfter(err)
		if !ok {
			break
		}
		backoff = retry
	}
	if err != nil {
		o.logger.WarnContext(ctx, "telegram outbound: could not tell the user about the file", "error", err)
	}
}

func (o *Outbound) sendNotice(ctx context.Context, api *botAPI, target replyTarget, text string) error {
	_, err := api.SendMessage(ctx, sendMessageParams{
		ChatID: target.chatID, Text: text, MessageThreadID: target.threadID,
	})
	return err
}

// sendAttachment carries one file from object storage into the chat. A photo
// Telegram refuses to process (a 400 — bad dimensions, an SVG, a PNG it will
// not convert) is sent again as a document: a 400 means nothing was posted,
// and a file card beats a dropped image. A 429 is waited out once (see
// sendMedia). Any other error is final, and not a verdict: a lost response
// may mean the message already landed, which is why nothing else here
// retries and why the notice is worded the way it is.
func (o *Outbound) sendAttachment(ctx context.Context, api *botAPI, row db.Attachment, target replyTarget) error {
	if row.SizeBytes > maxOutboundFileBytes {
		return fmt.Errorf("attachment is %d bytes, over the %d MiB upload limit", row.SizeBytes, maxOutboundFileBytes>>20)
	}
	data, err := o.readObject(ctx, row.Url)
	if err != nil {
		return err
	}
	params := sendMediaParams{
		ChatID: target.chatID, MessageThreadID: target.threadID,
		Field: outboundMediaField(row.ContentType, len(data)), Filename: outboundMediaName(row.Filename, row.ContentType),
		ContentType: row.ContentType, Data: data,
	}
	err = o.sendMedia(ctx, api, params)
	if err != nil && params.Field != "document" && isBadRequest(err) {
		params.Field = "document"
		err = o.sendMedia(ctx, api, params)
	}
	return err
}

// sendMedia uploads once more after a 429 within attachmentRetryLimit.
// Telegram refused the first upload outright, so the second cannot post the
// file twice.
func (o *Outbound) sendMedia(ctx context.Context, api *botAPI, params sendMediaParams) error {
	_, err := api.SendMedia(ctx, params)
	if retry, ok := retryAfter(err); ok && retry <= attachmentRetryLimit {
		if o.wait(ctx, retry) != nil {
			return err
		}
		_, err = api.SendMedia(ctx, params)
	}
	return err
}

func (o *Outbound) readObject(ctx context.Context, rawURL string) ([]byte, error) {
	key := o.objects.KeyFromURL(rawURL)
	if key == "" {
		return nil, errors.New("attachment is not an object this deployment stores")
	}
	rc, err := o.objects.GetReader(ctx, key)
	if err != nil {
		return nil, fmt.Errorf("read attachment: %w", err)
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, maxOutboundFileBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read attachment: %w", err)
	}
	if len(data) > maxOutboundFileBytes {
		return nil, fmt.Errorf("attachment is over the %d MiB upload limit", maxOutboundFileBytes>>20)
	}
	return data, nil
}

// outboundMediaField picks the Bot API method by content type: photos render
// inline, mp4 video and common audio get native players, everything else is a
// file card. A GIF goes as an animation, because Telegram turns any photo into
// a still image. Telegram's converters only handle the common formats, so the
// fallback in sendAttachment covers the rest.
func outboundMediaField(contentType string, size int) string {
	ct := strings.ToLower(strings.TrimSpace(contentType))
	if semi := strings.IndexByte(ct, ';'); semi >= 0 {
		ct = strings.TrimSpace(ct[:semi])
	}
	switch {
	case (ct == "image/jpeg" || ct == "image/png" || ct == "image/webp") && size <= maxOutboundPhotoBytes:
		return "photo"
	case ct == "image/gif":
		return "animation"
	case ct == "video/mp4":
		return "video"
	case ct == "audio/mpeg" || ct == "audio/mp4" || ct == "audio/ogg":
		return "audio"
	default:
		return "document"
	}
}

// outboundMediaName is what the recipient sees on the file card: one path
// segment, with an extension when the stored name has none.
func outboundMediaName(filename, contentType string) string {
	name := cleanFilename(filename)
	if name == "" {
		name = "attachment"
	}
	if path.Ext(name) == "" {
		name += mediaExtension(strings.ToLower(strings.TrimSpace(contentType)))
	}
	return name
}

func isBadRequest(err error) bool {
	var ae *apiError
	return errors.As(err, &ae) && ae.Code == http.StatusBadRequest
}

// chatDoneMessageID pulls the assistant message id out of a chat:done payload
// (typed, or its map form after a serialization round trip).
func chatDoneMessageID(payload any) string {
	switch p := payload.(type) {
	case protocol.ChatDonePayload:
		return p.MessageID
	case map[string]any:
		if s, ok := p["message_id"].(string); ok {
			return s
		}
	}
	return ""
}
