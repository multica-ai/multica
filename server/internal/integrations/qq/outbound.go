package qq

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
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/integrations/channel/engine"
	"github.com/multica-ai/multica/server/internal/util"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/dbid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

const (
	outboundEventQueueDepth   = 256
	outboundSessionQueueDepth = 32
	outboundSessionLimit      = 64
)

type outboundReply struct {
	event    events.Event
	payload  completion
	taskID   pgtype.UUID
	delivery db.ChannelTaskDelivery
}

type outboundSession struct {
	queue []outboundReply
}

// Outbound delivers an agent's final answer back to QQ. QQ's v2 API has no
// message-edit contract for these surfaces, so the reply is posted once the run
// finishes. The shared delivery lease fences replicas and retries; an ambiguous
// send is never replayed.
type Outbound struct {
	q        *db.Queries
	box      *secretbox.Box
	logger   *slog.Logger
	apiBase  string
	tokenURL string
	queues   [4]chan events.Event
	mu       sync.Mutex
	sessions map[string]*outboundSession
	streamMu sync.Mutex
	streams  map[string]*qqStream
	streamWG sync.WaitGroup
	done     chan struct{}
	once     sync.Once
	wg       sync.WaitGroup
}

func NewOutbound(q *db.Queries, box *secretbox.Box, apiBase, tokenURL string, logger *slog.Logger) *Outbound {
	if logger == nil {
		logger = slog.Default()
	}
	o := &Outbound{
		q: q, box: box, logger: logger, apiBase: apiBase, tokenURL: tokenURL,
		done: make(chan struct{}), sessions: make(map[string]*outboundSession),
		streams: make(map[string]*qqStream),
	}
	for i := range o.queues {
		o.queues[i] = make(chan events.Event, outboundEventQueueDepth)
	}
	return o
}

func (o *Outbound) Register(bus *events.Bus) {
	for _, typ := range []string{protocol.EventChatDone, protocol.EventTaskFailed, protocol.EventTaskCancelled} {
		bus.Subscribe(typ, o.enqueue)
	}
	bus.Subscribe(protocol.EventTaskMessage, o.handleTaskMessage)
}

func (o *Outbound) Start(ctx context.Context) {
	o.once.Do(func() {
		for _, queue := range o.queues {
			o.wg.Add(1)
			go func() {
				defer o.wg.Done()
				for {
					select {
					case <-ctx.Done():
						return
					case event := <-queue:
						call, cancel := context.WithTimeout(ctx, 5*time.Second)
						reply, err := o.prepareEvent(call, event)
						cancel()
						if err != nil {
							o.logger.WarnContext(ctx, "qq: reply routing failed", "task_id", event.TaskID, "error", err)
						} else if reply != nil {
							o.enqueueReply(ctx, *reply)
						}
					}
				}
			}()
		}
		go func() { <-ctx.Done(); close(o.done) }()
	})
}

func (o *Outbound) WaitWithTimeout(timeout time.Duration) bool {
	done := make(chan struct{})
	go func() { o.wg.Wait(); o.streamWG.Wait(); close(done) }()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}

func (o *Outbound) enqueue(e events.Event) {
	if e.ChatSessionID == "" {
		return
	}
	hash := fnv.New32a()
	_, _ = hash.Write([]byte(e.ChatSessionID))
	select {
	case o.queues[hash.Sum32()%uint32(len(o.queues))] <- e:
	case <-o.done:
	default:
		o.logger.Error("qq: outbound event queue capacity exceeded", "task_id", e.TaskID, "chat_session_id", e.ChatSessionID)
	}
}

// Only routed QQ replies enter these bounded per-session queues, so one slow
// provider call cannot occupy a routing worker or another conversation.
func (o *Outbound) enqueueReply(ctx context.Context, reply outboundReply) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if ctx.Err() != nil {
		return
	}
	key := reply.event.ChatSessionID
	session := o.sessions[key]
	if session == nil {
		if len(o.sessions) >= outboundSessionLimit {
			o.logger.Error("qq: outbound session capacity exceeded", "task_id", reply.event.TaskID, "chat_session_id", key)
			return
		}
		session = &outboundSession{}
		o.sessions[key] = session
		o.wg.Add(1)
		go o.sendSession(ctx, key, session)
	}
	if len(session.queue) >= outboundSessionQueueDepth {
		o.logger.Error("qq: outbound session queue capacity exceeded", "task_id", reply.event.TaskID, "chat_session_id", key)
		return
	}
	session.queue = append(session.queue, reply)
}

func (o *Outbound) sendSession(ctx context.Context, key string, session *outboundSession) {
	defer o.wg.Done()
	for {
		o.mu.Lock()
		if ctx.Err() != nil || len(session.queue) == 0 {
			delete(o.sessions, key)
			o.mu.Unlock()
			return
		}
		reply := session.queue[0]
		session.queue[0] = outboundReply{}
		session.queue = session.queue[1:]
		o.mu.Unlock()
		call, cancel := context.WithTimeout(ctx, 2*time.Minute)
		if err := o.deliverReply(call, reply); err != nil {
			o.logger.WarnContext(ctx, "qq: reply delivery failed", "task_id", reply.event.TaskID, "error", err)
		}
		cancel()
	}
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
	if delivery.ChannelType != string(TypeQQ) {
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
	inst, err := o.q.GetChannelInstallation(ctx, db.GetChannelInstallationParams{ID: delivery.InstallationID, ChannelType: string(TypeQQ)})
	if err != nil {
		return err
	}
	if inst.Status != "active" {
		return nil
	}
	creds, err := decodeCredentials(inst.Config, o.box)
	if err != nil {
		return err
	}
	if delivery.ChannelChatID == "" {
		return ErrAccess
	}
	turn, err := o.q.GetChannelReplyTurn(ctx, taskID)
	if err != nil {
		return err
	}
	if !turn.TurnID.Valid {
		return ErrProtocol
	}
	owner := dbid.NewV7()
	lease, err := o.q.AcquireChannelReplyDelivery(ctx, db.AcquireChannelReplyDeliveryParams{
		TurnID: turn.TurnID, TaskID: taskID, AttemptDepth: int32(turn.AttemptDepth),
		BindingID: delivery.BindingID, InstallationID: inst.ID, ChannelType: string(TypeQQ),
		ChatID: delivery.ChannelChatID, Phase: "terminal", OwnerToken: owner, LeaseSeconds: 60,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() {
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
		payload.Content = "The agent run failed. Open Multica to review the error and try again."
	}
	if event.Type == protocol.EventTaskCancelled {
		o.discardStream(taskID)
		return settle("cancelled")
	}
	chatType := channel.ChatType(delivery.ChatType)
	if chatType != channel.ChatTypeGroup {
		chatType = channel.ChatTypeP2P
	}
	// A C2C answer that already streamed finishes that same message instead of
	// posting a second copy beside it.
	if chatType == channel.ChatTypeP2P {
		if streamID, ok := o.finishStream(ctx, taskID, payload.Content); ok {
			record, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			rows, recordErr := o.q.RecordChannelReplyDeliveryChunk(record, db.RecordChannelReplyDeliveryChunkParams{
				TurnID: turn.TurnID, OwnerToken: owner, MessageID: streamID, ChunksSent: 1,
			})
			if recordErr == nil && rows == 1 {
				recordErr = o.q.RecordChannelOutboundMessage(record, db.RecordChannelOutboundMessageParams{
					OutboundInstallationID: inst.ID, OutboundChannelType: string(TypeQQ),
					OutboundMessageID: streamID, OutboundBindingID: delivery.BindingID,
					OutboundRouteRevision: delivery.RouteRevision, OutboundTaskID: taskID,
					OutboundKind: "task_reply",
				})
			}
			cancel()
			if recordErr != nil {
				return recordErr
			}
			return settle("delivered")
		}
	}
	chunks := splitText(payload.Content, 4000)
	if len(chunks) == 0 {
		return settle("empty_reply")
	}
	// C2C allows 4 passive replies per triggering message; groups allow 5.
	passiveLimit := 4
	if chatType == channel.ChatTypeGroup {
		passiveLimit = 5
	}
	client := NewClient(ClientConfig{AppID: creds.AppID, AppSecret: creds.AppSecret, APIBase: o.apiBase, TokenURL: o.tokenURL})
	for i := int(lease.ChunksSent); i < len(chunks); i++ {
		msgID := ""
		if i < passiveLimit && delivery.ChannelMessageID.Valid {
			msgID = delivery.ChannelMessageID.String
		}
		rows, err := o.q.RenewChannelReplyDelivery(ctx, db.RenewChannelReplyDeliveryParams{TurnID: turn.TurnID, OwnerToken: owner, LeaseSeconds: 60})
		if err != nil || rows != 1 {
			return err
		}
		rows, err = o.q.MarkChannelReplyDeliverySending(ctx, db.MarkChannelReplyDeliverySendingParams{TurnID: turn.TurnID, OwnerToken: owner})
		if err != nil || rows != 1 {
			return err
		}
		messageID, sendErr := client.SendMarkdown(ctx, chatType, delivery.ChannelChatID, msgID, i+1, chunks[i])
		record, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		if sendErr != nil {
			// Do not infer non-delivery from a timeout, malformed response, or
			// HTTP error. Keeping unknown also covers a process dying mid-send.
			_, _ = o.q.MarkChannelReplyDeliverySendUnknown(record, turn.TurnID)
			cancel()
			_ = settle("send_result_unknown")
			return sendErr
		}
		rows, err = o.q.RecordChannelReplyDeliveryChunk(record, db.RecordChannelReplyDeliveryChunkParams{TurnID: turn.TurnID, OwnerToken: owner, MessageID: messageID, ChunksSent: int32(i + 1)})
		if err == nil && rows == 1 {
			err = o.q.RecordChannelOutboundMessage(record, db.RecordChannelOutboundMessageParams{
				OutboundInstallationID: inst.ID, OutboundChannelType: string(TypeQQ),
				OutboundMessageID: messageID, OutboundBindingID: delivery.BindingID,
				OutboundRouteRevision: delivery.RouteRevision, OutboundTaskID: taskID,
				OutboundKind: "task_reply",
			})
		}
		cancel()
		if err != nil {
			return err
		}
		if rows != 1 {
			return engine.ErrClaimLost
		}
	}
	return settle("delivered")
}

func splitText(text string, limit int) []string {
	var chunks []string
	runes := []rune(text)
	for len(runes) > 0 {
		n := min(limit, len(runes))
		chunks = append(chunks, string(runes[:n]))
		runes = runes[n:]
	}
	return chunks
}
