package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

// errWSRPCUnavailable is returned by wsRPCClient.Call when there is no live WS
// connection to carry the request. Callers treat it as the signal to fall back
// to HTTP.
var errWSRPCUnavailable = errors.New("ws rpc: no active connection")

// errWSRPCUncertain is returned when a request's frame WAS sent but the
// connection dropped before a definitive response. The outcome is unknown (the
// server may have committed), so the caller must NOT fall back to another
// transport for the same work — that risks a double claim (MUL-4257).
var errWSRPCUncertain = errors.New("ws rpc: sent but outcome unknown (connection lost)")

// wsRPCResponseGrace is how much longer the daemon waits for an RPC response
// beyond the server-side execution budget it requested, so a claim that
// committed just before the server deadline still reports back before the
// daemon gives up (MUL-4257).
const wsRPCResponseGrace = 2 * time.Second

var wsClaimUncertainFallbackDelay = batchClaimRequestTimeout + wsRPCResponseGrace

// errWSRPCWriteBufferFull is returned when the connection's write buffer is
// saturated; the caller falls back to HTTP rather than blocking the socket.
var errWSRPCWriteBufferFull = errors.New("ws rpc: write buffer full")

// wsRPCClient is the daemon-side half of the generic WS request/response
// transport (MUL-4257). It correlates responses to requests by request_id over
// the shared, multiplexed WS control connection so multiple RPCs can be in
// flight concurrently. Sending is delegated to an injected sendFrame func
// (which pushes onto the active connection's write channel); when no connection
// is attached, Call fails fast with errWSRPCUnavailable and the caller uses
// HTTP.
// wsOutbound is a frame queued for the WS writer. It is cancelable so an RPC
// caller that gives up (timeout/detach) before the frame has hit the socket can
// prevent it from being delivered later — otherwise a backpressured writer
// could deliver a stale tasks.claim after the daemon already HTTP-fell-back,
// double-claiming (MUL-4257, Sol-Boy review). sent/cancel race under mu so the
// decision is atomic: whoever wins determines whether the frame is delivered.
type wsOutbound struct {
	data     []byte
	mu       sync.Mutex
	sent     bool
	canceled bool
}

// beginWrite is called by the writer immediately before WriteMessage. It
// returns false when the frame was already cancelled (skip it); otherwise it
// marks the frame sent so a concurrent cancel() can no longer un-send it.
func (o *wsOutbound) beginWrite() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.canceled {
		return false
	}
	o.sent = true
	return true
}

// cancel is called by an RPC caller giving up. Returns true if the frame was
// still pending (now cancelled — the writer will skip it, so it is guaranteed
// NOT delivered); false if the writer already began sending it.
func (o *wsOutbound) cancel() bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.sent {
		return false
	}
	o.canceled = true
	return true
}

type wsRPCClient struct {
	mu        sync.Mutex
	pending   map[string]chan protocol.RPCResponsePayload
	sendFrame func([]byte) (*wsOutbound, error)
	// rpcV1Supported belongs to the currently attached connection. attach
	// clears it before exposing a replacement sender so a claim that races a
	// reconnect can never carry negotiation state across connections.
	rpcV1Supported bool
	// taskTerminalHints records that the attached connection's server pushes
	// daemon:task_terminal hints. Reset by attach, exactly like rpcV1Supported.
	taskTerminalHints bool
	// localPRHints records that the attached connection's server pushes
	// daemon:local_prs_changed to it. Reset by attach.
	localPRHints bool
	// taskCheckSupported records that the attached connection's server answers
	// tasks.check; taskCheckOK that the latest one on it succeeded. Both are
	// reset by attach.
	taskCheckSupported bool
	taskCheckOK        bool
	generation         uint64
	// grace is added to a call's server-side timeout budget to get how long the
	// daemon waits for the response, so a claim that committed just before the
	// server deadline still reports back before the daemon gives up (MUL-4257).
	grace time.Duration
}

func newWSRPCClient(grace time.Duration) *wsRPCClient {
	return &wsRPCClient{
		pending: make(map[string]chan protocol.RPCResponsePayload),
		grace:   grace,
	}
}

// attach binds a live connection's frame writer and clears the previous
// connection's negotiated capability. Passing nil detaches (on disconnect),
// after which Call fails fast until the next attach and rpc-v1 heartbeat ack.
// Any pending requests are failed so their callers fall back to HTTP
// immediately.
func (c *wsRPCClient) attach(sendFrame func([]byte) (*wsOutbound, error)) uint64 {
	c.mu.Lock()
	c.generation++
	c.rpcV1Supported = false
	c.taskTerminalHints = false
	c.localPRHints = false
	c.taskCheckSupported = false
	c.taskCheckOK = false
	c.sendFrame = sendFrame
	for id, ch := range c.pending {
		close(ch)
		delete(c.pending, id)
	}
	generation := c.generation
	c.mu.Unlock()
	return generation
}

// markRPCV1Supported records explicit server support for the currently
// attached connection. Heartbeat acks received without a live sender cannot
// enable a future connection.
func (c *wsRPCClient) markRPCV1Supported(generation uint64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.sendFrame != nil && c.generation == generation {
		c.rpcV1Supported = true
	}
	c.mu.Unlock()
}

// markTaskTerminalHintsSupported records, for the connection identified by
// generation, that its server advertised protocol.DaemonCapabilityTaskTerminalHintV1.
func (c *wsRPCClient) markTaskTerminalHintsSupported(generation uint64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.sendFrame != nil && c.generation == generation {
		c.taskTerminalHints = true
	}
	c.mu.Unlock()
}

// supportsTaskTerminalHints reports whether a live connection is attached and
// its server pushes daemon:task_terminal. Cancellation watchers use it to pick
// their safety-poll interval; it authorizes nothing else.
func (c *wsRPCClient) supportsTaskTerminalHints() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sendFrame != nil && c.taskTerminalHints
}

// markLocalPRHintsSupported records, for the connection identified by
// generation, that its server advertised protocol.DaemonCapabilityLocalPRHintV1.
func (c *wsRPCClient) markLocalPRHintsSupported(generation uint64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.sendFrame != nil && c.generation == generation {
		c.localPRHints = true
	}
	c.mu.Unlock()
}

// supportsLocalPRHints reports whether a live connection is attached and its
// server pushes daemon:local_prs_changed to it.
func (c *wsRPCClient) supportsLocalPRHints() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sendFrame != nil && c.localPRHints
}

// markTaskCheckSupported records, for the connection identified by generation,
// that its server advertised protocol.DaemonCapabilityTaskCheckV1.
func (c *wsRPCClient) markTaskCheckSupported(generation uint64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.sendFrame != nil && c.generation == generation {
		c.taskCheckSupported = true
	}
	c.mu.Unlock()
}

// taskCheckConnection returns the attached connection's generation, and whether
// its server answers tasks.check.
func (c *wsRPCClient) taskCheckConnection() (generation uint64, supported bool) {
	if c == nil {
		return 0, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation, c.sendFrame != nil && c.taskCheckSupported
}

// recordTaskCheck stores the outcome of the latest tasks.check on the
// connection identified by generation.
func (c *wsRPCClient) recordTaskCheck(generation uint64, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.generation == generation {
		c.taskCheckOK = ok
	}
}

// tasksChecked reports whether the latest tasks.check on the attached
// connection succeeded, so per-task safety polls can leave the work to it.
func (c *wsRPCClient) tasksChecked() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sendFrame != nil && c.taskCheckOK
}

// connected reports whether a WebSocket connection is currently attached, so
// server hints such as daemon:task_supplement_available can reach this daemon.
func (c *wsRPCClient) connected() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sendFrame != nil
}

func (c *wsRPCClient) currentGeneration() uint64 {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.generation
}

// supportsRPCV1 reports whether the live connection explicitly negotiated
// rpc-v1. Call repeats this check while capturing the sender under the same
// mutex, so this method is only a fast-path hint and cannot authorize a send by
// itself.
func (c *wsRPCClient) supportsRPCV1() bool {
	if c == nil {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sendFrame != nil && c.rpcV1Supported
}

// Call issues an RPC on any attached connection. Transport-level tests and
// callers that have their own negotiation contract use this directly.
func (c *wsRPCClient) Call(ctx context.Context, method string, serverTimeout time.Duration, reqBody, respBody any) (int, error) {
	return c.call(ctx, method, serverTimeout, reqBody, respBody, false)
}

// CallIfRPCV1Supported issues an RPC only when the currently attached
// connection explicitly negotiated rpc-v1. The capability check and sender
// capture happen under the same mutex, so a reconnect cannot redirect a call
// authorized by the previous connection onto its replacement.
func (c *wsRPCClient) CallIfRPCV1Supported(ctx context.Context, method string, serverTimeout time.Duration, reqBody, respBody any) (int, error) {
	return c.call(ctx, method, serverTimeout, reqBody, respBody, true)
}

// call blocks until the response, the per-request timeout, or ctx
// cancellation. reqBody is marshaled into the request envelope; on a 2xx
// response respBody (if non-nil) is unmarshaled from the response body. It
// returns the response status (0 when the call never reached the server) so the
// caller can distinguish transport failure (→ HTTP fallback) from a
// server-side error.
func (c *wsRPCClient) call(ctx context.Context, method string, serverTimeout time.Duration, reqBody, respBody any, requireRPCV1 bool) (int, error) {
	if c == nil {
		return 0, errWSRPCUnavailable
	}
	var rawReq json.RawMessage
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return 0, fmt.Errorf("ws rpc: marshal request: %w", err)
		}
		rawReq = b
	}
	id := uuid.NewString()
	frame, err := json.Marshal(protocol.Message{
		Type: protocol.EventDaemonRPCRequest,
		Payload: marshalRaw(protocol.RPCRequestPayload{
			RequestID: id,
			Method:    method,
			Body:      rawReq,
			TimeoutMs: serverTimeout.Milliseconds(),
		}),
	})
	if err != nil {
		return 0, fmt.Errorf("ws rpc: marshal frame: %w", err)
	}

	ch := make(chan protocol.RPCResponsePayload, 1)
	c.mu.Lock()
	if c.sendFrame == nil || (requireRPCV1 && !c.rpcV1Supported) {
		c.mu.Unlock()
		return 0, errWSRPCUnavailable
	}
	send := c.sendFrame
	c.pending[id] = ch
	c.mu.Unlock()

	defer func() {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
	}()

	item, err := send(frame)
	if err != nil {
		return 0, fmt.Errorf("ws rpc: send: %w", err)
	}

	// giveUp resolves an abandoned request. If the frame is still queued we
	// cancel it so the writer never delivers it — a definitively-not-sent
	// outcome that is safe to HTTP-fall-back. If the writer already began
	// sending it, it may reach the server, so the outcome is uncertain and the
	// caller must NOT fall back (that would double-claim, MUL-4257).
	giveUp := func() error {
		if item.cancel() {
			return errWSRPCUnavailable
		}
		return errWSRPCUncertain
	}

	// Wait the server-side budget PLUS a grace margin: a claim that committed
	// just before the server deadline must still report back before the daemon
	// gives up and falls back to HTTP, or we would double-claim (MUL-4257).
	timeout := serverTimeout + c.grace
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()

	select {
	case resp, ok := <-ch:
		if !ok {
			// The connection detached. Whether the server saw this request
			// depends on whether the frame had already left the writer, so let
			// giveUp() decide (not-sent → safe fallback; sent → uncertain).
			return 0, giveUp()
		}
		if resp.Status >= 200 && resp.Status < 300 {
			if respBody != nil && len(resp.Body) > 0 {
				if err := json.Unmarshal(resp.Body, respBody); err != nil {
					return resp.Status, fmt.Errorf("ws rpc: decode response: %w", err)
				}
			}
			return resp.Status, nil
		}
		msg := resp.Error
		if msg == "" {
			msg = fmt.Sprintf("ws rpc status %d", resp.Status)
		}
		return resp.Status, errors.New(msg)
	case <-timer.C:
		// The budget elapsed. If the frame is still queued behind a
		// backpressured writer, cancel it so it is never delivered after we
		// fall back (giveUp → not-sent). If it already left the writer, the
		// outcome is uncertain and we must not fall back.
		if err := giveUp(); errors.Is(err, errWSRPCUncertain) {
			return 0, err
		}
		return 0, fmt.Errorf("ws rpc: timeout after %s: %w", timeout, errWSRPCUnavailable)
	case <-ctx.Done():
		item.cancel()
		return 0, ctx.Err()
	}
}

// deliver routes an inbound rpc_response frame to the waiting Call. The send
// happens under the mutex so it is serialized with attach(nil)'s close+delete:
// a channel present in pending is guaranteed not yet closed, so this never
// sends on a closed channel. Unknown request ids (already timed out / detached)
// are dropped.
func (c *wsRPCClient) deliver(resp protocol.RPCResponsePayload) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	ch, ok := c.pending[resp.RequestID]
	if !ok {
		return
	}
	select {
	case ch <- resp:
	default:
	}
}

// ClaimTasksWSFirst is the WS-first claim policy (MUL-4257): it issues the
// tasks.claim RPC over the WS control connection when one is attached, and
// falls back to the HTTP claim endpoint on transport failures that are known not
// to have reached the server (no connection, write-buffer full, unsent timeout)
// or server error. A sent-frame disconnect/timeout is uncertain, so it is
// retried over HTTP only after a short safety window. The request/response bodies
// are identical to the HTTP endpoint so both transports are interchangeable.
// Wired into the claim poller as part of the poller cutover.
// forceRecheckIDs (#7452) names runtimes woken by a targeted `task_available`
// since the last claim; it is forwarded unchanged over whichever transport
// wins so the server bypasses their cached "empty" verdict. The legacy
// per-runtime fallback ignores it (an un-upgraded server has no such route).
//
// The exported wrapper returns the server's acknowledgement of the forced
// runtimes (#7452) as a POINTER (claimTasksResult.ForceRecheckedRuntimeIDs) so
// the caller can tell an explicit empty acknowledgement from a missing one:
//   - a normal WS/HTTP claim passes the server's force_rechecked_runtime_ids
//     through verbatim: present (possibly empty) from an upgraded server,
//     absent from an older one that does not know the field;
//   - the send-nothing cooldown branch acknowledges nothing (present, empty),
//     so the caller keeps the whole drained set forced and re-forces next cycle;
//   - the uncertain-after-send branch acknowledges the full forced set, so the
//     caller re-notes nothing: a frame DID go out and replaying the hint could
//     double-claim, so recovery falls to the next wakeup or the TTL;
//   - the legacy/unsupported fallbacks report ABSENT, so the caller drops the
//     hint the way it did before #7452 instead of re-forcing a server that can
//     never acknowledge it.
func (d *Daemon) ClaimTasksWSFirst(ctx context.Context, daemonID string, runtimeIDs []string, maxTasks int, forceRecheckIDs ...string) ([]*Task, *[]string, error) {
	result, err := d.claimTasksWSFirst(ctx, daemonID, runtimeIDs, maxTasks, forceRecheckIDs...)
	return result.Tasks, result.ForceRecheckedRuntimeIDs, err
}

func (d *Daemon) claimTasksWSFirst(ctx context.Context, daemonID string, runtimeIDs []string, maxTasks int, forceRecheckIDs ...string) (claimTasksResult, error) {
	// Un-upgraded server without the batch route: a prior poll already learned
	// this (via a 404), so go straight to the legacy per-runtime claim and skip
	// the WS + batch attempts each cycle.
	if d.batchClaimUnsupported.Load() {
		tasks, err := d.client.claimTasksLegacy(ctx, runtimeIDs, maxTasks)
		// The legacy route cannot honour the hint, so report ABSENT (nil): the
		// caller drops it instead of re-forcing a server that will never ack.
		return claimTasksResult{Tasks: tasks}, err
	}
	bypassWSOnce := false
	if retryAfterNanos := d.wsClaimHTTPFallbackAfter.Load(); retryAfterNanos > 0 {
		retryAfter := time.Unix(0, retryAfterNanos)
		now := time.Now()
		if now.Before(retryAfter) {
			d.logger.Debug("ws claim outcome uncertain; delaying http fallback until safety window elapses",
				"retry_after", retryAfter.Sub(now).Round(time.Millisecond))
			// Nothing was sent and nothing scanned this cycle: acknowledge nothing
			// (present but empty) so the caller keeps the whole drained force set and
			// re-forces next cycle. Unlike the uncertain-after-send branch below, no
			// frame went out, so replaying the hint cannot double-claim.
			return claimTasksResult{ForceRecheckedRuntimeIDs: ackNone()}, nil
		}
		if d.wsClaimHTTPFallbackAfter.CompareAndSwap(retryAfterNanos, 0) {
			bypassWSOnce = true
			d.logger.Debug("previous ws claim outcome uncertain; using http fallback for this claim cycle")
		}
	}
	// buildBody attaches held_task_ids while undelivered-claim recovery is
	// pending (GH #12028). It is rebuilt per attempt so an HTTP fallback after a
	// WS attempt that may have committed carries the recovery request too.
	sentRecovery := false
	buildBody := func() map[string]any {
		body := claimTasksBody(daemonID, runtimeIDs, maxTasks, forceRecheckIDs...)
		held, ok := d.claimRecoveryHeldTaskIDs()
		sentRecovery = ok
		if ok {
			body["held_task_ids"] = held
		}
		return body
	}
	if !bypassWSOnce && d.wsRPC.supportsRPCV1() {
		var resp claimTasksResult
		// batchClaimRequestTimeout is the server-side execution budget; the
		// daemon waits that plus the client's grace margin for the response.
		_, err := d.wsRPC.CallIfRPCV1Supported(ctx, "tasks.claim", batchClaimRequestTimeout, buildBody(), &resp)
		if err == nil {
			if sentRecovery {
				d.finishClaimRecovery()
			}
			resp.ClaimedOverWS = true
			// A targeted wakeup is an explicit request to re-check that runtime.
			// If the batch RPC answers successfully but still returns no task,
			// use the independent per-runtime claim as a bounded recovery path.
			// This covers stale/incorrect batch empty results without turning
			// ordinary idle polls into one request per runtime.
			if len(resp.Tasks) == 0 && len(forceRecheckIDs) > 0 && ctx.Err() == nil {
				legacyTasks, legacyErr := d.client.claimTasksLegacy(ctx, forceRecheckIDs, maxTasks)
				if legacyErr == nil && len(legacyTasks) > 0 {
					d.logger.Warn("batch claim returned empty after targeted wakeup; recovered via per-runtime claims",
						"runtime_count", len(forceRecheckIDs), "task_count", len(legacyTasks))
					return claimTasksResult{Tasks: legacyTasks}, nil
				}
			}
			return resp, nil
		}
		if !errors.Is(err, errWSRPCUnavailable) && ctx.Err() == nil {
			// The frame left the writer, so the claim may have committed tasks
			// this process will never see: a lost or late response, or one it
			// could not decode. Have the next claim ask for them back.
			d.markClaimRecoveryPending()
		}
		if errors.Is(err, errWSRPCUncertain) {
			// The WS claim may have committed server-side; claiming the same
			// free slots again over HTTP immediately would double-claim. Skip
			// this cycle, then force one HTTP batch claim after the server-side
			// execution budget plus response grace has elapsed. If the WS claim
			// committed, the task is already dispatched and stale reclaim owns
			// recovery; if it did not, HTTP regains liveness for the queued task.
			// The drained forceRecheck set (#7452) is intentionally not re-noted
			// here: a frame DID go out and may have committed server-side, so
			// replaying the hint immediately could double-claim. Echo the full
			// forced set as "confirmed" so the caller re-notes nothing; recovery
			// falls to the next targeted wakeup or the empty-claim TTL.
			delay := wsClaimUncertainFallbackDelay
			if delay < 0 {
				delay = 0
			}
			d.wsClaimHTTPFallbackAfter.Store(time.Now().Add(delay).UnixNano())
			d.logger.Debug("ws claim outcome uncertain after timeout or disconnect; delaying http fallback", "retry_after", delay)
			return claimTasksResult{ForceRecheckedRuntimeIDs: ackAll(forceRecheckIDs)}, nil
		}
		d.logger.Debug("ws claim failed; falling back to http", "error", err)
	}
	result, err := d.client.claimTasksWithBody(ctx, buildBody())
	if err == nil {
		if sentRecovery {
			d.finishClaimRecovery()
		}
		if bypassWSOnce {
			d.logger.Debug("http claim after uncertain ws outcome completed", "runtime_count", len(runtimeIDs), "task_count", len(result.Tasks))
		}
		return result, nil
	}
	// Keep the lost-claim recovery contract for every failed batch request.
	// A response error can arrive after the server committed the claim, so the
	// next claim must carry held_task_ids even when the compatibility fallback
	// below manages to claim another task.
	if ctx.Err() == nil && !isBatchClaimUnsupported(err) {
		d.markClaimRecoveryPending()
	}
	// A transient 5xx from the machine-wide endpoint must not strand every
	// runtime behind one failing batch. The per-runtime endpoint is the safe
	// compatibility path for this case because each claim is independently
	// authorized and committed. Keep the batch error as the fallback result when
	// the legacy pass also fails so the next poll retains normal retry behavior.
	if ctx.Err() == nil && !sentRecovery && isBatchClaimTransient(err) {
		d.logger.Warn("batch claim returned server error; falling back to per-runtime claims", "error", err)
		legacyTasks, legacyErr := d.client.claimTasksLegacy(ctx, runtimeIDs, maxTasks)
		if legacyErr == nil && len(legacyTasks) > 0 {
			return claimTasksResult{Tasks: legacyTasks}, nil
		}
		// An empty or failed legacy pass did not recover the poll. Keep the
		// original batch error so callers retain the normal retry/backoff path.
		// In particular, do not let a legacy 404 make the batch route look
		// unsupported and permanently switch transports.
		if legacyErr != nil {
			d.logger.Debug("per-runtime claim fallback failed", "error", legacyErr)
		}
	}
	// Server has no batch route (404): freeze the old API contract by falling
	// back to the legacy per-runtime claim loop, and remember it so we don't
	// re-probe every cycle.
	if isBatchClaimUnsupported(err) {
		d.batchClaimUnsupported.Store(true)
		d.logger.Info("batch claim route unsupported by server; using legacy per-runtime claim")
		tasks, legacyErr := d.client.claimTasksLegacy(ctx, runtimeIDs, maxTasks)
		// An old server without the batch route can never acknowledge the hint,
		// so report ABSENT (nil) and let the caller drop it (pre-#7452 behaviour)
		// rather than re-force it forever.
		return claimTasksResult{Tasks: tasks}, legacyErr
	}
	return claimTasksResult{}, err
}

// ackNone is a present-but-empty acknowledgement (#7452): the transport knows
// the server scanned nothing this cycle, so the caller keeps every drained
// runtime forced. Distinct from a nil acknowledgement, which means the server
// never spoke about the hint at all.
func ackNone() *[]string {
	acked := []string{}
	return &acked
}

// ackAll acknowledges the whole drained set (#7452), so the caller re-notes
// nothing.
func ackAll(ids []string) *[]string {
	acked := append([]string{}, ids...)
	return &acked
}
