package sharecrm

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

func TestDispatchContinuesAfterMessageThatPanics(t *testing.T) {
	handled := make(chan string, 2)
	c := &sharecrmChannel{appID: "app", logger: slog.Default(), handler: func(_ context.Context, m channel.InboundMessage) error {
		if m.MessageID == "bad" {
			panic("bad message")
		}
		handled <- m.MessageID
		return nil
	}}
	c.dispatch = newDispatcher(c.runInbound, c.logger)
	c.dispatch.enqueue("conv", channel.InboundMessage{MessageID: "bad", Source: channel.Source{ChatID: "conv"}})
	c.dispatch.enqueue("conv", channel.InboundMessage{MessageID: "good", Source: channel.Source{ChatID: "conv"}})

	select {
	case got := <-handled:
		if got != "good" {
			t.Fatalf("handled %q, want good", got)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the message after the panic was not handled")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	c.dispatch.startClose()
	if !c.dispatch.waitClosed(ctx) {
		t.Fatal("the dispatcher did not drain")
	}
}

// A panicking inbound message must not tear down the SSE loop, and the cursor
// still advances so the gateway does not redeliver the same event.
func TestSSEMessageThatPanicsStillAdvancesCursor(t *testing.T) {
	ch := &sharecrmChannel{
		appID:    "app",
		logger:   slog.Default(),
		sseState: &sseSessionState{},
	}
	conn := &sseConnector{
		appID:     "app",
		logger:    slog.Default(),
		state:     ch.sseState,
		onMessage: ch.onMessage,
	}
	payload := `{"type":"message","data":{"message_id":"m1","chat_id":"c1","chat_type":"direct","from":{"id":"1","name":"u"},"text":"hi","message":{"type":"text","content":"hi"}}}`
	if err := conn.handleEvent(context.Background(), "message", "ev-1", payload, nil); err != nil {
		t.Fatalf("handleEvent: %v", err)
	}
	lastID, _, _ := ch.sseState.snapshot()
	if lastID != "ev-1" {
		t.Fatalf("cursor = %q, want ev-1", lastID)
	}
}
