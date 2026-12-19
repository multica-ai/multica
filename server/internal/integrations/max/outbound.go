package max

import (
	"context"
	"encoding/json"
	"errors"
	"hash/fnv"
	"log/slog"
	"sync"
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

var errWorkspaceMembershipRemoved = errors.New("MAX reply initiator is no longer a workspace member")

type outboundReply struct {
	event    events.Event
	payload  completion
	taskID   pgtype.UUID
	delivery db.ChannelTaskDelivery
}

// Outbound delivers complete replies as plain text. The durable delivery lease
// fences replicas and retry attempts, including sends with unknown outcomes.
type Outbound struct {
	q       *db.Queries
	install *InstallService
	logger  *slog.Logger
	queues  [4]chan events.Event
	done    chan struct{}
	stopped chan struct{}
	start   sync.Once
}

func NewOutbound(q *db.Queries, install *InstallService, logger *slog.Logger) *Outbound {
	if logger == nil {
		logger = slog.Default()
	}
	out := &Outbound{q: q, install: install, logger: logger, done: make(chan struct{}), stopped: make(chan struct{})}
	for i := range out.queues {
		out.queues[i] = make(chan events.Event, 256)
	}
	return out
}

func (o *Outbound) Register(bus *events.Bus) {
	for _, eventType := range []string{protocol.EventChatDone, protocol.EventTaskFailed, protocol.EventTaskCancelled} {
		bus.Subscribe(eventType, o.enqueue)
	}
}

func (o *Outbound) Start(ctx context.Context) {
	o.start.Do(func() {
		var workers sync.WaitGroup
		for _, queue := range o.queues {
			workers.Go(func() {
				for {
					select {
					case <-ctx.Done():
						return
					case event := <-queue:
						call, cancel := context.WithTimeout(ctx, 5*time.Minute)
						reply, err := o.prepareEvent(call, event)
						if err == nil && reply != nil {
							err = o.deliverReply(call, *reply)
						}
						cancel()
						if err != nil {
							o.logger.WarnContext(ctx, "MAX reply delivery failed", "task_id", event.TaskID, "error", err)
						}
					}
				}
			})
		}
		workers.Go(func() {
			ticker := time.NewTicker(5 * time.Second)
			defer ticker.Stop()
			for {
				if err := o.reconcile(ctx); err != nil && ctx.Err() == nil {
					o.logger.WarnContext(ctx, "MAX reply reconciliation failed", "error", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
				}
			}
		})
		go func() {
			<-ctx.Done()
			close(o.done)
			workers.Wait()
			close(o.stopped)
		}()
	})
}

func (o *Outbound) WaitWithTimeout(timeout time.Duration) bool {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case <-o.stopped:
		return true
	case <-timer.C:
		return false
	}
}

func (o *Outbound) enqueue(event events.Event) {
	if event.ChatSessionID == "" {
		return
	}
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(event.ChatSessionID))
	select {
	case <-o.done:
	case o.queues[hash.Sum32()%uint32(len(o.queues))] <- event:
	default:
		o.logger.Warn("MAX reply queue full", "task_id", event.TaskID)
	}
}

func (o *Outbound) reconcile(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	pending, err := o.q.ListPendingWebhookChannelReplies(ctx, string(TypeMax))
	if err != nil {
		return err
	}
	for _, row := range pending {
		var eventType string
		switch row.Status {
		case "completed":
			eventType = protocol.EventChatDone
		case "cancelled":
			eventType = protocol.EventTaskCancelled
		case "failed":
			eventType = protocol.EventTaskFailed
		default:
			continue
		}
		o.enqueue(events.Event{
			Type: eventType, TaskID: util.UUIDToString(row.TaskID), ChatSessionID: util.UUIDToString(row.ChatSessionID),
			Payload: completion{MessageID: util.UUIDToString(row.MessageID), Content: row.Content},
		})
	}
	return nil
}

type completion struct {
	TaskID       string `json:"task_id"`
	MessageID    string `json:"message_id"`
	Content      string `json:"content"`
	RetryPending bool   `json:"retry_pending"`
}

func (o *Outbound) prepareEvent(ctx context.Context, event events.Event) (*outboundReply, error) {
	var payload completion
	raw, _ := json.Marshal(event.Payload)
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, nil
	}
	if payload.RetryPending {
		return nil, nil
	}
	if event.TaskID != "" {
		payload.TaskID = event.TaskID
	}
	taskID, err := util.ParseUUID(payload.TaskID)
	if err != nil || !taskID.Valid {
		return nil, nil
	}
	delivery, err := o.q.GetChannelTaskDelivery(ctx, taskID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if delivery.ChannelType != string(TypeMax) {
		return nil, nil
	}
	return &outboundReply{event: event, payload: payload, taskID: taskID, delivery: delivery}, nil
}

func (o *Outbound) deliverReply(ctx context.Context, reply outboundReply) error {
	event, payload, taskID, delivery := reply.event, reply.payload, reply.taskID, reply.delivery
	task, err := o.q.GetAgentTask(ctx, taskID)
	if err != nil {
		return err
	}
	fromChannel, err := engine.TaskInputIsChannelIngested(ctx, o.q, task)
	if err != nil || !fromChannel {
		return err
	}
	inst, err := o.q.GetChannelInstallation(ctx, db.GetChannelInstallationParams{ID: delivery.InstallationID, ChannelType: string(TypeMax)})
	if err != nil {
		return err
	}
	if inst.Status != "active" || DecodePublicConfig(inst.Config).WebhookPending {
		return nil
	}
	var route bindingConfig
	kind, recipient, validRecipient := parseRecipient(delivery.ChannelChatID)
	if !validRecipient || json.Unmarshal(delivery.Config, &route) != nil || route.BotID != DecodePublicConfig(inst.Config).BotID {
		return errors.New("stale or invalid MAX delivery route")
	}
	turn, err := o.q.GetChannelReplyTurn(ctx, taskID)
	if err != nil {
		return err
	}
	if !turn.TurnID.Valid {
		return errors.New("MAX reply has no delivery turn")
	}
	owner := dbid.NewV7()
	lease, err := o.q.AcquireChannelReplyDelivery(ctx, db.AcquireChannelReplyDeliveryParams{TurnID: turn.TurnID, TaskID: taskID, AttemptDepth: int32(turn.AttemptDepth), BindingID: delivery.BindingID, InstallationID: inst.ID, ChannelType: string(TypeMax), ChatID: delivery.ChannelChatID, Phase: "terminal", OwnerToken: owner, LeaseSeconds: 60})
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
		record, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, _ = o.q.ReleaseChannelReplyDelivery(record, db.ReleaseChannelReplyDeliveryParams{TurnID: turn.TurnID, OwnerToken: owner})
	}()
	settle := func(reason string) error {
		record, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer cancel()
		_, err := o.q.SettleChannelReplyDelivery(record, db.SettleChannelReplyDeliveryParams{TurnID: turn.TurnID, OwnerToken: owner, SettledReason: reason})
		return err
	}
	if lease.SendState == "in_flight" || lease.SendState == "unknown" {
		return settle("send_result_unknown")
	}
	if event.Type == protocol.EventTaskFailed {
		payload.Content = "This run failed. Open Multica to review the error and try again."
	}
	if event.Type == protocol.EventTaskCancelled {
		return settle("cancelled")
	}
	if event.Type == protocol.EventChatDone && payload.MessageID != "" {
		id, err := util.ParseUUID(payload.MessageID)
		if err != nil {
			return err
		}
		attachments, err := o.q.ListAttachmentsByChatMessage(ctx, db.ListAttachmentsByChatMessageParams{ChatMessageID: id, WorkspaceID: inst.WorkspaceID})
		if err != nil {
			return err
		}
		if len(attachments) != 0 {
			if payload.Content != "" {
				payload.Content += "\n\n"
			}
			payload.Content += "Open this reply in Multica to view its attachments."
		}
	}
	chunks := splitText(payload.Content)
	parent := delivery.ChannelMessageID.String
	if !isProviderMessageID(parent) {
		parent = ""
	}
	for i := int(lease.ChunksSent); i < len(chunks); i++ {
		// MAX allows up to two messages per second in one conversation.
		if i > 0 {
			timer := time.NewTimer(550 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		rows, err := o.q.RenewChannelReplyDelivery(ctx, db.RenewChannelReplyDeliveryParams{TurnID: turn.TurnID, OwnerToken: owner, LeaseSeconds: 60})
		if err != nil || rows != 1 {
			return err
		}
		rows, err = o.q.MarkChannelReplyDeliverySending(ctx, db.MarkChannelReplyDeliverySendingParams{TurnID: turn.TurnID, OwnerToken: owner})
		if err != nil || rows != 1 {
			return err
		}
		messageID, sendErr := o.sendChunk(ctx, delivery, task.InitiatorUserID, route.BotID, kind, recipient, chunks[i], parent)
		record, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		if errors.Is(sendErr, ErrNotFound) || errors.Is(sendErr, errWorkspaceMembershipRemoved) {
			_, resetErr := o.q.ResetChannelReplyDeliverySend(record, db.ResetChannelReplyDeliverySendParams{TurnID: turn.TurnID, OwnerToken: owner})
			cancel()
			reason := "installation_revoked"
			if errors.Is(sendErr, errWorkspaceMembershipRemoved) {
				reason = "workspace_membership_removed"
			}
			return errors.Join(resetErr, settle(reason))
		}
		if sendErr != nil {
			var throttled *rateLimitError
			if errors.As(sendErr, &throttled) {
				// MAX explicitly refused the send. Preserve earlier chunks
				// and let reconciliation retry after the receipt cooldown.
				keepThrottleBackoff = true
				parkErr := o.parkRetry(record, turn.TurnID, owner, max(30*time.Second, throttled.wait))
				cancel()
				return errors.Join(sendErr, parkErr)
			}
			// Do not infer non-delivery from a timeout, malformed response, or
			// HTTP error. Keeping unknown also covers a process dying mid-send.
			_, _ = o.q.MarkChannelReplyDeliverySendUnknown(record, turn.TurnID)
			cancel()
			_ = settle("send_result_unknown")
			return sendErr
		}
		rows, err = o.q.RecordChannelReplyDeliveryChunk(record, db.RecordChannelReplyDeliveryChunkParams{TurnID: turn.TurnID, OwnerToken: owner, MessageID: messageID, ChunksSent: int32(i + 1)})
		if err == nil && rows == 1 {
			err = o.q.RecordChannelOutboundMessage(record, db.RecordChannelOutboundMessageParams{OutboundInstallationID: inst.ID, OutboundChannelType: string(TypeMax), OutboundMessageID: messageID, OutboundBindingID: delivery.BindingID, OutboundRouteRevision: delivery.RouteRevision, OutboundTaskID: taskID, OutboundKind: "task_reply"})
		}
		cancel()
		if err != nil {
			return err
		}
		if rows != 1 {
			return errors.New("MAX reply delivery lease lost")
		}
	}
	return settle("delivered")
}

func (o *Outbound) parkRetry(ctx context.Context, turn, owner pgtype.UUID, backoff time.Duration) error {
	tx, err := o.install.tx.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := o.q.WithTx(tx)
	rows, err := q.ResetChannelReplyDeliverySend(ctx, db.ResetChannelReplyDeliverySendParams{TurnID: turn, OwnerToken: owner})
	if err != nil {
		return err
	}
	if rows != 1 {
		return errors.New("MAX reply delivery lease lost")
	}
	rows, err = q.RenewChannelReplyDelivery(ctx, db.RenewChannelReplyDeliveryParams{TurnID: turn, OwnerToken: owner, LeaseSeconds: backoff.Seconds()})
	if err != nil {
		return err
	}
	if rows != 1 {
		return errors.New("MAX reply delivery lease lost")
	}
	return tx.Commit(ctx)
}

func (o *Outbound) sendChunk(ctx context.Context, delivery db.ChannelTaskDelivery, initiator pgtype.UUID, botID, kind, recipient, text, parent string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	tx, current, err := o.install.lockActive(ctx, delivery.InstallationID, botID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	q := o.q.WithTx(tx)
	// A revoked route is cleared transactionally. Acquiring an installation
	// with the same bot after reconnect must not revive an earlier delivery.
	live, err := q.GetChannelTaskDelivery(ctx, delivery.TaskID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && live.BindingID != delivery.BindingID) {
		return "", ErrNotFound
	}
	if err != nil {
		return "", err
	}
	if initiator.Valid {
		_, err := q.GetMemberByUserAndWorkspace(ctx, db.GetMemberByUserAndWorkspaceParams{
			UserID: initiator, WorkspaceID: current.WorkspaceID,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			return "", errWorkspaceMembershipRemoved
		}
		if err != nil {
			return "", err
		}
	}
	creds, err := o.install.credentials(current)
	if err != nil {
		return "", err
	}
	return o.install.api(creds.Token).send(ctx, kind, recipient, text, parent)
}

func splitText(text string) []string {
	const limit = 4000
	var chunks []string
	var units, start int
	for index, r := range text {
		size := 1
		if r > 0xffff {
			size++
		}
		if units+size > limit {
			chunks = append(chunks, text[start:index])
			start, units = index, 0
		}
		units += size
	}
	if start < len(text) {
		chunks = append(chunks, text[start:])
	}
	return chunks
}
