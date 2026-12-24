package daemon

import (
	"context"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// statusHeartbeatBackend emits only MessageStatus frames and never finishes on
// its own — the shape Claude produces while it waits on an unresponsive model
// service (each system event becomes a "running" status).
type statusHeartbeatBackend struct{}

func (b *statusHeartbeatBackend) Execute(ctx context.Context, _ string, _ agent.ExecOptions) (*agent.Session, error) {
	msgCh := make(chan agent.Message)
	resCh := make(chan agent.Result)
	go func() {
		ticker := time.NewTicker(10 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				close(msgCh)
				return
			case <-ticker.C:
				select {
				case msgCh <- agent.Message{Type: agent.MessageStatus, Status: "running"}:
				case <-ctx.Done():
					close(msgCh)
					return
				}
			}
		}
	}()
	return &agent.Session{Messages: msgCh, Result: resCh}, nil
}

// Status heartbeats are transport liveness, not model or tool progress. A
// backend that keeps sending them without producing output must still trip
// the idle watchdog.
func TestIdleWatchdogIgnoresStatusHeartbeats(t *testing.T) {
	d := newTestDaemon(t)
	d.cfg.AgentIdleWatchdog = 50 * time.Millisecond
	d.cfg.AgentToolWatchdog = 50 * time.Millisecond

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	result, _, err := d.executeAndDrain(ctx, &statusHeartbeatBackend{}, "test", agent.ExecOptions{}, slog.Default(), "status-heartbeats", "", new(atomic.Int32))
	if err != nil {
		t.Fatalf("executeAndDrain: %v", err)
	}
	if result.Status != "idle_watchdog" {
		t.Fatalf("result status = %q, want idle_watchdog while only status frames arrived", result.Status)
	}
}
