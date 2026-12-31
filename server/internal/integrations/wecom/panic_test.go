package wecom

import (
	"context"
	"log/slog"
	"testing"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

// The callback worker ends the connection on any error, so a frame that panics
// has to come back as handled.
func TestDispatchFrameSkipsMessageThatPanics(t *testing.T) {
	calls := 0
	c := testChannel(func(context.Context, channel.InboundMessage) error {
		calls++
		panic("bad message")
	})
	conn := &recordingConn{}
	if err := c.dispatchFrame(context.Background(), msgCallbackFrame(t, "text", "hello"), conn.autoAck(newWSSender(conn, nil)), slog.Default()); err != nil {
		t.Fatalf("err = %v, want nil so the connection stays up", err)
	}
	if calls != 1 {
		t.Fatalf("handler calls = %d, want 1", calls)
	}
}
