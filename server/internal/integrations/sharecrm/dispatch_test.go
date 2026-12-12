package sharecrm

import (
	"context"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/integrations/channel"
)

func TestDispatcher_GracefulDrainAndClose(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var handled int

	d := newDispatcher(func(ctx context.Context, msg channel.InboundMessage) {
		if handled == 0 {
			close(started)
			<-release
		}
		handled++
	}, nil)

	d.enqueue("c1", channel.InboundMessage{MessageID: "m1"})
	d.enqueue("c1", channel.InboundMessage{MessageID: "m2"})
	<-started

	d.startClose()
	// New messages after startClose are dropped.
	d.enqueue("c1", channel.InboundMessage{MessageID: "m3"})

	close(release)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if !d.waitClosed(ctx) {
		t.Fatal("waitClosed timed out")
	}
	if handled != 2 {
		t.Fatalf("handled = %d, want 2", handled)
	}
}
