package dingtalk

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

func TestDispatchContinuesAfterMessageThatPanics(t *testing.T) {
	handled := make(chan string, 2)
	c := &dingtalkChannel{appID: "app", logger: slog.Default(), handler: func(_ context.Context, m channel.InboundMessage) error {
		if m.MessageID == "bad" {
			panic("bad message")
		}
		handled <- m.MessageID
		return nil
	}}
	c.dispatch = newDispatcher(c.runInbound, c.logger)
	c.dispatch.enqueue("conv", dispatchMsg("conv", "bad"))
	c.dispatch.enqueue("conv", dispatchMsg("conv", "good"))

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
	if !c.dispatch.drainAndClose(ctx) {
		t.Fatal("the dispatcher did not drain")
	}
}
