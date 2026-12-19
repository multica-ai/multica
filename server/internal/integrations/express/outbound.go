package express

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// sendActive holds the same installation lock as install and revoke from the
// final credential read through the provider call. Successful revocation
// therefore fences every later provider request, including subsequent chunks.
func (s *Service) sendActive(ctx context.Context, inst db.ChannelInstallation, chatID, text string) (string, error) {
	call, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	tx, err := s.tx.Begin(call)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(call)) }()
	q := s.q.WithTx(tx)
	if err := lockInstallationAgent(call, q, inst.AgentID); err != nil {
		return "", err
	}
	current, err := q.GetChannelInstallation(call, db.GetChannelInstallationParams{ID: inst.ID, ChannelType: string(TypeExpress)})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && (current.Status != "active" || !current.InstalledAt.Time.Equal(inst.InstalledAt.Time))) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	creds, err := s.decodeCredentials(current)
	if err != nil {
		return "", err
	}
	return (botAPI{creds, s.client}).send(call, chatID, text)
}

func (s *Service) reconcileReplies(ctx context.Context) {
	if len(s.outbound) == cap(s.outbound) {
		return
	}
	queryCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	pending, err := s.q.ListPendingWebhookChannelReplies(queryCtx, string(TypeExpress))
	if err != nil {
		if ctx.Err() == nil {
			s.log.WarnContext(ctx, "eXpress reply reconciliation failed", "error", err)
		}
		return
	}
	for _, reply := range pending {
		eventType := protocol.EventChatDone
		switch reply.Status {
		case "failed":
			eventType = protocol.EventTaskFailed
		case "cancelled":
			eventType = protocol.EventTaskCancelled
		}
		event := events.Event{
			Type: eventType, TaskID: util.UUIDToString(reply.TaskID), ChatSessionID: util.UUIDToString(reply.ChatSessionID),
			Payload: map[string]string{"content": reply.Content, "message_id": util.UUIDToString(reply.MessageID)},
		}
		select {
		case <-ctx.Done():
			return
		case s.outbound <- event:
		default:
			return
		}
	}
}

func (s *Service) deliverEvent(ctx context.Context, event events.Event) error {
	var payload struct {
		TaskID       string `json:"task_id"`
		Content      string `json:"content"`
		MessageID    string `json:"message_id"`
		RetryPending bool   `json:"retry_pending"`
	}
	raw, err := json.Marshal(event.Payload)
	if err != nil {
		return err
	}
	if json.Unmarshal(raw, &payload) != nil || payload.RetryPending {
		return nil
	}
	taskIDText := event.TaskID
	if taskIDText == "" {
		taskIDText = payload.TaskID
	}
	taskID, err := util.ParseUUID(taskIDText)
	if err != nil || !taskID.Valid {
		return nil
	}
	delivery, err := s.q.GetChannelTaskDelivery(ctx, taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if delivery.ChannelType != string(TypeExpress) || !validUUID(delivery.ChannelChatID) {
		return nil
	}
	task, err := s.q.GetAgentTask(ctx, taskID)
	if err != nil {
		return err
	}
	if util.UUIDToString(task.ChatSessionID) != event.ChatSessionID {
		return nil
	}
	fromChannel, err := engine.TaskInputIsChannelIngested(ctx, s.q, task)
	if err != nil {
		return err
	}

	inst, err := s.activeInstallation(ctx, delivery.InstallationID)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if inst.AgentID != task.AgentID || delivery.CreatedAt.Time.Before(inst.InstalledAt.Time) {
		return nil
	}
	if !fromChannel {
		return s.sendTerminal(ctx, taskID, inst, delivery, nil, "web_origin")
	}
	if task.InitiatorUserID.Valid {
		_, err = s.q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{UserID: task.InitiatorUserID, WorkspaceID: inst.WorkspaceID})
		if errors.Is(err, pgx.ErrNoRows) {
			return s.sendTerminal(ctx, taskID, inst, delivery, nil, "workspace_membership_removed")
		}
		if err != nil {
			return err
		}
	}

	body := payload.Content
	switch event.Type {
	case protocol.EventTaskFailed:
		body = "The Multica run failed. Open Multica to review the error and try again."
	case protocol.EventTaskCancelled:
		return s.sendTerminal(ctx, taskID, inst, delivery, nil, "cancelled")
	case protocol.EventChatDone:
		if messageID, err := util.ParseUUID(payload.MessageID); err == nil && messageID.Valid {
			attachments, err := s.q.ListAttachmentsByChatMessage(ctx, db.ListAttachmentsByChatMessageParams{ChatMessageID: messageID, WorkspaceID: inst.WorkspaceID})
			if err != nil {
				return err
			}
			if len(attachments) > 0 {
				if body != "" {
					body += "\n\n"
				}
				body += "Open the reply in Multica to view its attachments."
			}
		}
	default:
		return nil
	}
	return s.sendTerminal(ctx, taskID, inst, delivery, splitText(body), "delivered")
}

func splitText(text string) []string {
	var chunks []string
	chars := []rune(text)
	for len(chars) > 0 {
		n := min(maxTextRunes, len(chars))
		chunks = append(chunks, string(chars[:n]))
		chars = chars[n:]
	}
	return chunks
}

const maxThrottleAttempts = 3
const maxThrottleWait = 20 * time.Second

func (s *Service) sendTerminal(ctx context.Context, taskID pgtype.UUID, inst db.ChannelInstallation, delivery db.ChannelTaskDelivery, chunks []string, settledReason string) error {
	turn, err := s.q.GetChannelReplyTurn(ctx, taskID)
	if err != nil {
		return err
	}
	owner := dbid.NewV7()
	lease, err := s.q.AcquireChannelReplyDelivery(ctx, db.AcquireChannelReplyDeliveryParams{
		TurnID: turn.TurnID, TaskID: taskID, AttemptDepth: turn.AttemptDepth, BindingID: delivery.BindingID,
		InstallationID: inst.ID, ChannelType: string(TypeExpress), ChatID: delivery.ChannelChatID,
		Phase: "terminal", OwnerToken: owner, LeaseSeconds: 60,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	keepThrottleBackoff := false
	defer func() {
		if keepThrottleBackoff {
			return
		}
		recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, _ = s.q.ReleaseChannelReplyDelivery(recordCtx, db.ReleaseChannelReplyDeliveryParams{TurnID: turn.TurnID, OwnerToken: owner})
	}()
	settle := func(reason string) error {
		recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, err := s.q.SettleChannelReplyDelivery(recordCtx, db.SettleChannelReplyDeliveryParams{TurnID: turn.TurnID, OwnerToken: owner, SettledReason: reason})
		return err
	}
	if lease.SendState == "in_flight" || lease.SendState == "unknown" {
		return settle("send_result_unknown")
	}
	for i := int(lease.ChunksSent); i < len(chunks); i++ {
		var messageID string
		var sendErr error
		for attempt := 1; ; attempt++ {
			rows, err := s.q.RenewChannelReplyDelivery(ctx, db.RenewChannelReplyDeliveryParams{TurnID: turn.TurnID, OwnerToken: owner, LeaseSeconds: 60})
			if err != nil || rows != 1 {
				return err
			}
			rows, err = s.q.MarkChannelReplyDeliverySending(ctx, db.MarkChannelReplyDeliverySendingParams{TurnID: turn.TurnID, OwnerToken: owner})
			if err != nil || rows != 1 {
				return err
			}
			messageID, sendErr = s.sendActive(ctx, inst, delivery.ChannelChatID, chunks[i])
			var rateLimit botxRateLimitError
			if !errors.As(sendErr, &rateLimit) {
				break
			}
			// HTTP 429 is a definite refusal. Clear in-flight before waiting
			// so a restart can resume this chunk without treating it as sent.
			recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			rows, err = s.q.ResetChannelReplyDeliverySend(recordCtx, db.ResetChannelReplyDeliverySendParams{TurnID: turn.TurnID, OwnerToken: owner})
			cancel()
			if err != nil || rows != 1 {
				return errors.Join(sendErr, err)
			}
			if attempt == maxThrottleAttempts || rateLimit.retryAfter > maxThrottleWait {
				// Keep the owner lease until the provider's requested delay
				// elapses. Neither a second bus event nor a restart can bypass
				// the cooldown, and the reset state remains safe to resume.
				backoff := max(30*time.Second, rateLimit.retryAfter)
				parkCtx, parkCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
				rows, err := s.q.RenewChannelReplyDelivery(parkCtx, db.RenewChannelReplyDeliveryParams{
					TurnID: turn.TurnID, OwnerToken: owner, LeaseSeconds: backoff.Seconds(),
				})
				parkCancel()
				keepThrottleBackoff = err == nil && rows == 1
				return errors.Join(sendErr, err)
			}
			timer := time.NewTimer(rateLimit.retryAfter)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		recordCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		if errors.Is(sendErr, ErrNotFound) {
			_, recordErr := s.q.ResetChannelReplyDeliverySend(recordCtx, db.ResetChannelReplyDeliverySendParams{TurnID: turn.TurnID, OwnerToken: owner})
			cancel()
			return errors.Join(recordErr, settle("installation_revoked"))
		}
		if rejectedNotification(sendErr) {
			_, recordErr := s.q.ResetChannelReplyDeliverySend(recordCtx, db.ResetChannelReplyDeliverySendParams{TurnID: turn.TurnID, OwnerToken: owner})
			cancel()
			return errors.Join(sendErr, recordErr, settle("provider_rejected"))
		}
		if sendErr != nil {
			// Timeouts, broken/malformed responses and gateway errors can
			// follow a committed send. Leave the turn fenced against retries.
			_, recordErr := s.q.MarkChannelReplyDeliverySendUnknown(recordCtx, turn.TurnID)
			cancel()
			return errors.Join(sendErr, recordErr, settle("send_result_unknown"))
		}
		rows, err := s.q.RecordChannelReplyDeliveryChunk(recordCtx, db.RecordChannelReplyDeliveryChunkParams{
			TurnID: turn.TurnID, OwnerToken: owner, MessageID: messageID, ChunksSent: int32(i + 1),
		})
		if err == nil && rows == 1 {
			err = s.q.RecordChannelOutboundMessage(recordCtx, db.RecordChannelOutboundMessageParams{
				OutboundInstallationID: inst.ID, OutboundChannelType: string(TypeExpress), OutboundMessageID: messageID,
				OutboundBindingID: delivery.BindingID, OutboundRouteRevision: delivery.RouteRevision, OutboundTaskID: taskID, OutboundKind: "task_reply",
			})
		}
		cancel()
		if err != nil {
			return err
		}
		if rows != 1 {
			return fmt.Errorf("eXpress terminal delivery lease lost")
		}
	}
	return settle(settledReason)
}

func rejectedNotification(err error) bool {
	if errors.Is(err, errNotificationRejected) {
		return true
	}
	var code botxHTTPError
	if !errors.As(err, &code) {
		return false
	}
	switch int(code) {
	case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType:
		return true
	default:
		return false
	}
}
