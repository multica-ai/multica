package qq

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	"github.com/multica-ai/multica/server/internal/util/secretbox"
)

const (
	// groupAndC2CIntent subscribes to C2C_MESSAGE_CREATE and
	// GROUP_AT_MESSAGE_CREATE — the two message events this adapter handles.
	groupAndC2CIntent = 1 << 25
	// gatewayReadSlack keeps the read deadline comfortably beyond two
	// heartbeat intervals so one slow frame does not tear the link down.
	gatewayReadSlack = 30 * time.Second
)

// ChannelDeps configures the per-installation WebSocket factory.
type ChannelDeps struct {
	Box      *secretbox.Box
	Logger   *slog.Logger
	HTTP     *http.Client
	APIBase  string
	TokenURL string
}

// RegisterQQ registers the per-installation WebSocket transport. The shared
// engine.Supervisor builds one watcher per active QQ installation and owns the
// lease/reconnect lifecycle; Connect blocks on the gateway receive loop.
func RegisterQQ(reg *channel.Registry, deps ChannelDeps) {
	reg.Register(TypeQQ, func(cfg channel.Config) (channel.Channel, error) {
		creds, err := decodeCredentials(cfg.Raw, deps.Box)
		if err != nil {
			return nil, err
		}
		logger := deps.Logger
		if logger == nil {
			logger = slog.Default()
		}
		return &websocketChannel{
			creds:   creds,
			client:  NewClient(ClientConfig{AppID: creds.AppID, AppSecret: creds.AppSecret, APIBase: deps.APIBase, TokenURL: deps.TokenURL, HTTP: deps.HTTP}),
			handler: cfg.Handler,
			logger:  logger,
		}, nil
	})
}

type websocketChannel struct {
	creds   credentials
	client  *Client
	handler channel.InboundHandler
	logger  *slog.Logger
}

func (c *websocketChannel) Type() channel.Type { return TypeQQ }

func (c *websocketChannel) Capabilities() channel.Capability {
	return channel.CapText
}

func (c *websocketChannel) Disconnect(context.Context) error { return nil }

// Connect runs one gateway connection until the link ends or ctx is cancelled.
// The supervisor reconnects with backoff on a non-nil error.
func (c *websocketChannel) Connect(ctx context.Context) error {
	if c.handler == nil {
		return errors.New("qq: inbound handler is required")
	}
	gateway, err := c.client.Gateway(ctx)
	if err != nil {
		return err
	}
	dialer := websocket.DefaultDialer
	conn, _, err := dialer.DialContext(ctx, gateway, nil)
	if err != nil {
		return err
	}
	defer conn.Close()

	// Unblock ReadMessage when the supervisor cancels the run context.
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()

	conn.SetReadDeadline(time.Now().Add(90 * time.Second))
	var hello gatewayPayload
	if err := conn.ReadJSON(&hello); err != nil {
		return err
	}
	if hello.Op != 10 {
		return errors.New("qq: gateway did not send Hello")
	}
	var helloData struct {
		HeartbeatInterval int64 `json:"heartbeat_interval"`
	}
	if err := json.Unmarshal(hello.D, &helloData); err != nil || helloData.HeartbeatInterval <= 0 {
		return ErrProtocol
	}
	interval := time.Duration(helloData.HeartbeatInterval) * time.Millisecond
	conn.SetReadDeadline(time.Now().Add(interval + gatewayReadSlack))

	token, err := c.client.AccessToken(ctx)
	if err != nil {
		return err
	}
	var writeMu sync.Mutex
	write := func(v any) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
		return conn.WriteJSON(v)
	}
	identify := map[string]any{
		"op": 2,
		"d": map[string]any{
			"token":   "QQBot " + token,
			"intents": groupAndC2CIntent,
			"shard":   []int{0, 1},
			"properties": map[string]string{
				"$os":      "linux",
				"$browser": "multica",
				"$device":  "multica",
			},
		},
	}
	if err := write(identify); err != nil {
		return err
	}

	var seq atomic.Int64
	seq.Store(-1)
	heartbeatDone := make(chan struct{})
	defer close(heartbeatDone)
	go func() {
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-heartbeatDone:
				return
			case <-ticker.C:
				var d any
				if value := seq.Load(); value >= 0 {
					d = value
				}
				if err := write(map[string]any{"op": 1, "d": d}); err != nil {
					_ = conn.Close()
					return
				}
			}
		}
	}()

	for {
		var payload gatewayPayload
		if err := conn.ReadJSON(&payload); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		conn.SetReadDeadline(time.Now().Add(interval + gatewayReadSlack))
		if payload.S >= 0 {
			seq.Store(payload.S)
		}
		switch payload.Op {
		case 0:
			if payload.T != eventC2CMessage && payload.T != eventGroupAt {
				continue
			}
			var event messageEvent
			if err := json.Unmarshal(payload.D, &event); err != nil {
				c.logger.WarnContext(ctx, "qq gateway: invalid message event", "event_id", payload.ID, "error", err)
				continue
			}
			msg, ok := normalizeMessage(c.creds.AppID, payload.T, event)
			if !ok {
				continue
			}
			msg.EventID = payload.ID
			if err := c.handler(ctx, msg); err != nil {
				if ctx.Err() != nil {
					return nil
				}
				return err
			}
		case 7:
			return errors.New("qq: gateway asked for reconnect")
		case 9:
			return errors.New("qq: gateway invalid session")
		case 10, 11:
			// Hello is handled before Identify; hops are ignored here.
		default:
			// Other opcodes are not needed by this adapter.
		}
	}
}

// Send satisfies the Channel contract. Agent replies normally flow through the
// Outbound bus, which knows the chat shape from channel_task_delivery; this
// fallback treats the destination as a direct chat.
func (c *websocketChannel) Send(ctx context.Context, out channel.OutboundMessage) (channel.SendResult, error) {
	messageID, err := c.client.SendText(ctx, channel.ChatTypeP2P, out.ChatID, out.ReplyTo, 1, out.Text)
	if err != nil {
		return channel.SendResult{}, err
	}
	return channel.SendResult{MessageID: messageID}, nil
}
