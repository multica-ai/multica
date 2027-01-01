package wecom

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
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

// panicOnceDeliveries panics the first time the rotation asks whether the
// installation may still be written to.
type panicOnceDeliveries struct {
	deliveryLookup
	once     sync.Once
	panicked chan struct{}
}

func (d *panicOnceDeliveries) GetChannelInstallation(ctx context.Context, arg db.GetChannelInstallationParams) (db.ChannelInstallation, error) {
	first := false
	d.once.Do(func() { first = true })
	if first {
		defer close(d.panicked)
		panic("rotation")
	}
	return d.deliveryLookup.GetChannelInstallation(ctx, arg)
}

// The rotation runs on a timer's goroutine. The round it was rotating stays on
// file, and its answer is still delivered.
func TestBubbleRotationThatPanicsKeepsTheRound(t *testing.T) {
	t.Parallel()
	rig := newBubbleRig(t)
	rig.ran(t, "REQ-PANIC", "task-1")
	rig.stepped(t, "task-1")
	deliveries := &panicOnceDeliveries{deliveryLookup: rig.typing.deliveries, panicked: make(chan struct{})}
	rig.typing.deliveries = deliveries
	rig.typing.guardAfter = time.Millisecond
	rig.typing.armGuard(bubbleSessionID(t), rig.seqOf(t, "task-1"))

	select {
	case <-deliveries.panicked:
	case <-time.After(3 * time.Second):
		t.Fatal("the rotation never ran")
	}
	rig.answer(t, "the answer", "task-1")
	frames := rig.conn.streamFrames(t)
	if last := frames[len(frames)-1]; last["finish"] != true || last["content"] != "the answer" {
		t.Fatalf("last frame = %v, want the answer", last)
	}
}
