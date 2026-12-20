package qq

import (
	"context"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/multica-ai/multica/server/internal/events"
	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// This file streams a C2C answer through QQ's native stream_messages API.
// Group messages have no streaming contract, so those chats stay on the final
// Markdown reply path in outbound.go.
//
// A stream is one logical message: the first chunk returns a stream_msg_id,
// later chunks carry it with an increasing index and the accumulated Markdown
// body, and input_state=10 closes it. The worker coalesces frames and pushes at
// most one snapshot per streamInterval, so a token burst does not spend the
// platform's QPS budget.

const streamInterval = 800 * time.Millisecond

type streamTarget struct {
	client *Client
	chatID string
	msgID  string
}

type qqStream struct {
	mu       sync.Mutex
	target   *streamTarget
	body     string
	sent     string
	index    int
	streamID string
	lastSent time.Time
	// finishing asks the worker for one last input_state=10 snapshot.
	finishing bool
	finished  bool
	failed    bool
	wake      chan struct{}
	done      chan struct{}
	closeOnce sync.Once
}

func (s *qqStream) closeDone() {
	s.closeOnce.Do(func() { close(s.done) })
}

// handleTaskMessage is subscribed to the synchronous event bus. It only
// appends text and wakes the per-task worker; network I/O stays off the bus.
func (o *Outbound) handleTaskMessage(e events.Event) {
	payload, ok := e.Payload.(protocol.TaskMessagePayload)
	if !ok || payload.Type != "text" || payload.Content == "" {
		return
	}
	taskIDText := payload.TaskID
	if taskIDText == "" {
		taskIDText = e.TaskID
	}
	taskID, err := util.ParseUUID(taskIDText)
	if err != nil || !taskID.Valid {
		return
	}
	key := util.UUIDToString(taskID)
	o.streamMu.Lock()
	st := o.streams[key]
	o.streamMu.Unlock()
	if st == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		target, err := o.resolveStreamTarget(ctx, taskID)
		cancel()
		if err != nil || target == nil {
			// Cache the negative result so a group or non-reply task does not
			// repeat a delivery lookup for every text frame.
			skip := &qqStream{failed: true, done: make(chan struct{})}
			skip.closeDone()
			o.streamMu.Lock()
			if existing := o.streams[key]; existing != nil {
				st = existing
			} else {
				o.streams[key] = skip
				st = skip
			}
			o.streamMu.Unlock()
		} else {
			st = &qqStream{target: target, wake: make(chan struct{}, 1), done: make(chan struct{})}
			o.streamMu.Lock()
			if existing := o.streams[key]; existing != nil {
				st = existing
			} else {
				o.streams[key] = st
				o.streamWG.Add(1)
				go o.runStream(st)
			}
			o.streamMu.Unlock()
		}
	}
	st.mu.Lock()
	if !st.failed && !st.finished {
		st.body += payload.Content
	}
	st.mu.Unlock()
	select {
	case st.wake <- struct{}{}:
	default:
	}
}

func (o *Outbound) resolveStreamTarget(ctx context.Context, taskID pgtype.UUID) (*streamTarget, error) {
	delivery, err := o.q.GetChannelTaskDelivery(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if delivery.ChannelType != string(TypeQQ) || delivery.ChatType != string(channel.ChatTypeP2P) ||
		delivery.ChannelChatID == "" || !delivery.ChannelMessageID.Valid {
		return nil, nil
	}
	inst, err := o.q.GetChannelInstallation(ctx, db.GetChannelInstallationParams{
		ID: delivery.InstallationID, ChannelType: string(TypeQQ),
	})
	if err != nil {
		return nil, err
	}
	if inst.Status != "active" {
		return nil, nil
	}
	creds, err := decodeCredentials(inst.Config, o.box)
	if err != nil {
		return nil, err
	}
	return &streamTarget{
		client: NewClient(ClientConfig{AppID: creds.AppID, AppSecret: creds.AppSecret, APIBase: o.apiBase, TokenURL: o.tokenURL}),
		chatID: delivery.ChannelChatID,
		msgID:  delivery.ChannelMessageID.String,
	}, nil
}

func (o *Outbound) runStream(st *qqStream) {
	defer o.streamWG.Done()
	defer st.closeDone()
	for {
		select {
		case <-o.done:
			return
		default:
		}

		st.mu.Lock()
		if st.failed || st.finished {
			st.mu.Unlock()
			return
		}
		if st.body == st.sent && !st.finishing {
			st.mu.Unlock()
			select {
			case <-st.wake:
			case <-o.done:
				return
			case <-time.After(5 * time.Second):
			}
			continue
		}
		if wait := streamInterval - time.Since(st.lastSent); wait > 0 && !st.finishing {
			st.mu.Unlock()
			select {
			case <-st.wake:
			case <-o.done:
				return
			case <-time.After(wait):
			}
			continue
		}
		body, index, streamID, finishing := st.body, st.index, st.streamID, st.finishing
		if body == "" {
			body = "…"
		}
		st.mu.Unlock()

		call, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		inputState := 1
		if finishing {
			inputState = 10
		}
		id, err := st.target.client.StreamText(call, st.target.chatID, st.target.msgID, streamID, index, 1, body, inputState)
		cancel()
		if err != nil {
			o.logger.Warn("qq: stream chunk failed; falling back to final message", "error", err)
			st.mu.Lock()
			st.failed = true
			st.mu.Unlock()
			return
		}
		st.mu.Lock()
		st.streamID = id
		st.sent = body
		st.index = index + 1
		st.lastSent = time.Now()
		if finishing {
			st.finished = true
		}
		st.mu.Unlock()
		if finishing {
			return
		}
	}
}

// finishStream sends the final snapshot and waits for the worker. It returns
// the stream message id when the answer was streamed; false means the caller
// should fall back to a normal final message.
func (o *Outbound) finishStream(ctx context.Context, taskID pgtype.UUID, content string) (string, bool) {
	key := util.UUIDToString(taskID)
	o.streamMu.Lock()
	st := o.streams[key]
	o.streamMu.Unlock()
	if st == nil {
		return "", false
	}
	st.mu.Lock()
	if st.failed {
		st.mu.Unlock()
		o.removeStream(key, st)
		return "", false
	}
	if content != "" {
		st.body = content
	}
	if st.body == "" {
		st.mu.Unlock()
		o.removeStream(key, st)
		return "", false
	}
	st.finishing = true
	st.mu.Unlock()
	select {
	case st.wake <- struct{}{}:
	default:
	}
	select {
	case <-st.done:
	case <-ctx.Done():
	}
	st.mu.Lock()
	streamID, finished := st.streamID, st.finished && !st.failed
	st.mu.Unlock()
	o.removeStream(key, st)
	if !finished || streamID == "" {
		return "", false
	}
	return streamID, true
}

func (o *Outbound) discardStream(taskID pgtype.UUID) {
	key := util.UUIDToString(taskID)
	o.streamMu.Lock()
	st := o.streams[key]
	o.streamMu.Unlock()
	if st == nil {
		return
	}
	st.mu.Lock()
	st.failed = true
	st.mu.Unlock()
	select {
	case st.wake <- struct{}{}:
	default:
	}
	o.removeStream(key, st)
}

func (o *Outbound) removeStream(key string, st *qqStream) {
	o.streamMu.Lock()
	if o.streams[key] == st {
		delete(o.streams, key)
	}
	o.streamMu.Unlock()
}

// WaitStreams bounds shutdown after the terminal queue is drained; a stream
// worker exits promptly once o.done closes.
func (o *Outbound) WaitStreams(timeout time.Duration) bool {
	done := make(chan struct{})
	go func() { o.streamWG.Wait(); close(done) }()
	select {
	case <-done:
		return true
	case <-time.After(timeout):
		return false
	}
}
