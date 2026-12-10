package daemonws

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/multica-ai/multica/server/pkg/protocol"
)

// maxQueuedHeartbeatsPerClient bounds the heartbeats one connection may have
// waiting behind the one being processed. Each runtime beats about every 15s,
// so the queue only fills when the heartbeat store stalls; past that point a
// queued beat would be acknowledged too late to matter, and dropping it lets
// the daemon's own fallback (its next beat, or the HTTP heartbeat once WS acks
// go quiet) take over instead of piling more work onto the slow store.
const maxQueuedHeartbeatsPerClient = 32

// heartbeatQueue runs a connection's heartbeats off the read pump, one at a
// time and in arrival order, so a slow heartbeat store cannot hold up frame
// reads — and the tasks.claim RPCs behind them — on the same connection.
//
// The worker goroutine only exists while there is work: enqueue starts it,
// and it exits once the queue drains, so idle connections cost nothing.
// Processing one beat at a time per connection keeps a runtime's heartbeats
// in order and keeps per-connection load on the store where it was when the
// read pump ran them inline.
type heartbeatQueue struct {
	pending []protocol.DaemonHeartbeatRequestPayload
	running bool
}

// enqueueHeartbeat queues payload for the connection's heartbeat worker,
// starting the worker if it is idle. It never blocks; when the queue is full
// the beat is dropped and counted.
func (c *client) enqueueHeartbeat(payload protocol.DaemonHeartbeatRequestPayload) {
	c.hbMu.Lock()
	if len(c.hb.pending) >= maxQueuedHeartbeatsPerClient {
		c.hbMu.Unlock()
		M.HeartbeatDroppedTotal.Add(1)
		slog.Debug("daemon websocket heartbeat dropped: queue full",
			"daemon_id", c.identity.DaemonID,
			"runtime_id", payload.RuntimeID)
		return
	}
	c.hb.pending = append(c.hb.pending, payload)
	if c.hb.running {
		c.hbMu.Unlock()
		return
	}
	c.hb.running = true
	c.hbMu.Unlock()
	go c.runHeartbeats()
}

// runHeartbeats drains the heartbeat queue in order. The empty check and the
// running=false transition happen under the same lock enqueueHeartbeat uses,
// so a beat queued concurrently either is seen here or starts a new worker.
func (c *client) runHeartbeats() {
	for {
		c.hbMu.Lock()
		if len(c.hb.pending) == 0 || (c.ctx != nil && c.ctx.Err() != nil) {
			// A closed connection cannot receive acks; drop what is left.
			c.hb.pending = nil
			c.hb.running = false
			c.hbMu.Unlock()
			return
		}
		payload := c.hb.pending[0]
		c.hb.pending[0] = protocol.DaemonHeartbeatRequestPayload{}
		c.hb.pending = c.hb.pending[1:]
		c.hbMu.Unlock()

		c.processHeartbeat(payload)
	}
}

// processHeartbeat invokes the hub's heartbeat handler for one queued beat and
// writes back a daemon:heartbeat_ack.
func (c *client) processHeartbeat(payload protocol.DaemonHeartbeatRequestPayload) {
	// The runtime may have been invalidated (deleted, membership revoked)
	// while this beat waited in the queue; refreshing its liveness now would
	// keep a runtime alive that the server already let go.
	if !c.allowsRuntime(payload.RuntimeID) {
		return
	}
	handler := c.hub.heartbeatHandler()
	if handler == nil {
		return
	}

	// Intentionally do NOT bound this ctx with WithTimeout or tie it to the
	// connection. The handler reaches LocalSkill{List,Import}Store.PopPending,
	// whose Redis Lua claim script has side effects (ZREM + SET-running) that
	// cannot be safely un-run if the client cancels mid-script — the same
	// invariant that keeps the HTTP heartbeat from putting a per-call timeout
	// on PopPending. The natural bound is Redis's own server-side limits.
	ack, err := handler(context.Background(), c.identity, payload.RuntimeID, payload)
	if err != nil {
		slog.Warn("daemon websocket heartbeat handler failed",
			"error", err,
			"daemon_id", c.identity.DaemonID,
			"runtime_id", payload.RuntimeID)
		return
	}
	if ack == nil {
		return
	}
	frame, err := json.Marshal(protocol.Message{
		Type:    protocol.EventDaemonHeartbeatAck,
		Payload: mustMarshalRaw(ack),
	})
	if err != nil {
		slog.Debug("daemon websocket heartbeat ack marshal failed", "error", err)
		return
	}
	if !c.trySend(frame) {
		// Send buffer full or connection closing — drop; HTTP heartbeat resumes.
		slog.Debug("daemon websocket heartbeat ack dropped",
			"daemon_id", c.identity.DaemonID,
			"runtime_id", payload.RuntimeID)
	}
}
