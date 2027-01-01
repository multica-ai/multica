package substratebridge

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"
)

// run.go drives one claimed task through the substrate actor: compile →
// resolve/reuse → resume → WS session → prompt → complete/suspend. The
// exact frame sequence is the M3 contract (contract.md); this file is the
// orchestration only.

// SessionResult is what a completed prompt turn produced.
type SessionResult struct {
	SessionID   string
	StopReason  string
	Output      string
	ResumeError error // non-nil when a prior-session resume was rejected and a fresh session was used
}

// msg is one daemon-bound run message (subset of
// protocol.TaskMessagePayload).
type msg struct {
	CallID  string          `json:"call_id,omitempty"`
	Type    string          `json:"type"` // text | tool_use | tool_result | error
	Tool    string          `json:"tool,omitempty"`
	Content string          `json:"content,omitempty"`
	Input   json.RawMessage `json:"input,omitempty"`
	Output  string          `json:"output,omitempty"`
}

const (
	// maxFlushBatch bounds one reportMessages POST (W2): the daemon gets
	// progress in bounded chunks instead of one unbounded body at the end
	// of a run.
	maxFlushBatch = 50
	// maxFlushSweep bounds the drain loop in one terminal flush so a
	// pathological backlog cannot pin the bridge in a POST storm; anything
	// left over is dropped with a warning (it was already beyond the
	// incremental delivery the watcher provides).
	maxFlushSweep = 500
	// maxPendingMessages caps the per-run pending message queue (W3): the
	// daemon only receives what a flush POST delivers, so a stalled
	// daemon must not grow the bridge's memory without bound.
	maxPendingMessages = 2000
	// maxPendingBytes is the same bound in bytes: one long run against an
	// unavailable daemon cannot OOM the bridge (W3). Oldest messages are
	// dropped first and replaced by an explicit transcript-gap marker on
	// the next successful flush.
	maxPendingBytes = 4 << 20
	// maxOutputBytes caps the terminal complete payload (W2): the run's
	// streamed updates carried the detail; the terminal output carries
	// the final text with a truncation marker beyond the cap.
	maxOutputBytes = 512 << 10
	// maxFlushBytes bounds one reportMessages POST by accumulated message
	// bytes (W8): a byte-full queue must split into multiple bounded
	// POSTs, never one multi-megabyte body. A single message at the
	// per-message cap is delivered alone.
	maxFlushBytes = 1 << 20
	// maxTerminalSweeps bounds the terminal drain loop (W2): the pending
	// caps (maxPendingMessages / maxPendingBytes) bound the backlog at
	// roughly four sweeps of maxFlushSweep (500) messages, so twice that
	// covers any queue the caps allow with margin.
	maxTerminalSweeps = 2 * (maxPendingMessages/maxFlushSweep + 1)
)

// dropSnapshot captures the drop counters as of a takeBatch call, so a
// successful POST subtracts exactly what its marker reported (W1).
type dropSnapshot struct {
	count int
	bytes int
}

// runState is the per-run context: message collection, text accumulation
// and the cancellation signal. One per claimed task; never shared.
type runState struct {
	mu           sync.Mutex
	msgs         []msg
	pendingBytes int
	droppedCount int
	droppedBytes int
	// inflight holds the batch a flush cycle is POSTing. It left the
	// queue but keeps counting against the pending caps until the POST
	// resolves, so concurrent adds can neither evict it (W1) nor let a
	// failed POST overshoot the caps when it is put back.
	inflight []msg
	text     strings.Builder
	textLen  int           // accumulated streamed-text bytes (capped at maxOutputBytes; > cap once truncated)
	watch    chan struct{} // closed when the daemon cancels the task
	closed   bool
	onWatch  func()

	// flushMu serializes flush cycles (W3): two concurrent flushers must
	// not take the same batch and POST it twice.
	flushMu sync.Mutex
}

func newRunState() *runState {
	return &runState{watch: make(chan struct{})}
}

// cancel signals the prompt loop to stop. The run loop observes it via
// ctxErr and finishes the turn with a cancelled disposition.
func (rs *runState) cancel() {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if !rs.closed {
		rs.closed = true
		close(rs.watch)
	}
}

// cancelled reports whether the daemon cancelled this task.
func (rs *runState) cancelled() bool {
	select {
	case <-rs.watch:
		return true
	default:
		return false
	}
}

// watchCtx returns a context that is cancelled when the daemon cancels the
// task or the parent context ends — whichever first.
func (rs *runState) watchCtx(ctx context.Context) (context.Context, context.CancelFunc) {
	watchCtx, cancel := context.WithCancel(ctx)
	go func() {
		select {
		case <-rs.watch:
			cancel()
		case <-watchCtx.Done():
		}
	}()
	return watchCtx, cancel
}

// add appends one update-derived message, evicting the oldest pending
// messages when the bounded queue (W3) is full. Dropped messages are
// counted so the next flush can prepend an explicit transcript-gap
// marker instead of silently losing them.
func (rs *runState) add(m msg) {
	// W8 (round 4): cap per-message payloads so no single oversized
	// message distorts the flush byte budget; the terminal payload is
	// bounded separately (truncateRunOutput / the text cap below).
	m = capMessagePayload(m)
	size := msgSize(m)
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if size > maxPendingBytes {
		// A single message larger than the whole pending cap cannot be
		// delivered without breaking the bound; drop it with a marker.
		rs.droppedCount++
		rs.droppedBytes += size
		return
	}
	// A batch being POSTed (inflight) keeps counting against the caps so
	// a failed POST can be restored to the queue without overshooting
	// (W1); eviction therefore only consumes genuinely queued messages.
	// If the queue is empty but inflight keeps the caps full, the new
	// message appends anyway, transiently exceeding the caps by at most
	// one message until the POST resolves.
	for len(rs.msgs) > 0 && (len(rs.msgs)+len(rs.inflight)+1 > maxPendingMessages || rs.pendingBytes+size > maxPendingBytes) {
		rs.droppedCount++
		rs.droppedBytes += msgSize(rs.msgs[0])
		rs.pendingBytes -= msgSize(rs.msgs[0])
		rs.msgs = rs.msgs[1:]
	}
	rs.msgs = append(rs.msgs, m)
	rs.pendingBytes += size
	// W7 (round 4): cap the accumulated streamed text at maxOutputBytes.
	// The terminal complete payload is truncated separately, but the
	// accumulation itself must stay bounded so a runaway turn cannot grow
	// the bridge's memory without limit. The truncation marker is written
	// once; everything after is dropped.
	if m.Type == "text" && m.Content != "" {
		rs.appendText(m.Content)
	}
}

// appendText appends one streamed text chunk under the maxOutputBytes
// cap, writing a single truncation marker when the cap is crossed.
func (rs *runState) appendText(content string) {
	const markerFmt = "\n[truncated: %d bytes over the %d-byte streamed-text cap]"
	if rs.textLen > maxOutputBytes {
		return // already over the cap; the marker is in place
	}
	if rs.textLen+len(content) <= maxOutputBytes {
		rs.text.WriteString(content)
		rs.text.WriteString("\n")
		rs.textLen += len(content) + 1
		return
	}
	room := maxOutputBytes - rs.textLen
	if room > 0 {
		rs.text.WriteString(content[:room])
	}
	over := rs.textLen + len(content) - maxOutputBytes
	rs.text.WriteString(fmt.Sprintf(markerFmt, over, maxOutputBytes))
	rs.text.WriteString("\n")
	rs.textLen = maxOutputBytes + 1 // pinned over the cap: no further appends
}

// capMessagePayload truncates one message's content and output to
// maxOutputBytes each, with an explicit marker.
func capMessagePayload(m msg) msg {
	const markerFmt = "…[truncated %d bytes over the %d-byte message payload cap]"
	m.Content = truncatePayload(m.Content, markerFmt)
	m.Output = truncatePayload(m.Output, markerFmt)
	return m
}

// truncatePayload caps one payload field, reserving room for the marker.
func truncatePayload(s, markerFmt string) string {
	if len(s) <= maxOutputBytes {
		return s
	}
	marker := fmt.Sprintf(markerFmt, len(s)-maxOutputBytes, maxOutputBytes)
	if len(marker) >= maxOutputBytes {
		return s[:maxOutputBytes]
	}
	return s[:maxOutputBytes-len(marker)] + marker
}

func msgSize(m msg) int {
	return len(m.CallID) + len(m.Type) + len(m.Tool) + len(m.Content) + len(m.Input) + len(m.Output)
}

// dropStats returns the pending drop counters without clearing them.
func (rs *runState) dropStats() (count, bytes int) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return rs.droppedCount, rs.droppedBytes
}

// output is the run's accumulated agent text.
func (rs *runState) output() string {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return strings.TrimSuffix(rs.text.String(), "\n")
}

// peekBatch returns up to n queued messages (FIFO) without removing
// them; a read-only probe used for the sweep-cap report and tests.
func (rs *runState) peekBatch(n int) []msg {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	if len(rs.msgs) > n {
		return rs.msgs[:n]
	}
	return rs.msgs
}

// takeBatch splices up to n pending messages (FIFO, whose accumulated
// size stays within maxBytes; a first message that alone exceeds the
// budget — possible only before the per-message cap was added — is
// returned alone) out of the queue under the state lock, and returns
// them with a snapshot of the drop counters taken at the same instant
// (W1). The batch leaves the queue but keeps counting against the
// pending caps (inflight) until the caller resolves the POST, so:
//
//   - concurrent adds during a slow POST can only evict genuinely queued
//     messages, never the batch in flight (W1: the old peek→post→pop
//     window removed undelivered messages), and
//   - a failed POST can put the batch back at the head of the queue
//     without overshooting the caps.
//
// The drop snapshot is subtracted only after the batch's POST succeeds,
// so drops recorded while the POST was in flight stay pending for the
// next marker (W1: clearDrops could not tell what it had not seen).
func (rs *runState) takeBatch(n, maxBytes int) (batch []msg, drops dropSnapshot) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	drops = dropSnapshot{count: rs.droppedCount, bytes: rs.droppedBytes}
	out := make([]msg, 0, min(n, len(rs.msgs)))
	bytes := 0
	for _, m := range rs.msgs {
		if len(out) == n || (len(out) > 0 && bytes+msgSize(m) > maxBytes) {
			break
		}
		out = append(out, m)
		bytes += msgSize(m)
	}
	if len(out) == 0 {
		return nil, drops
	}
	rs.inflight = out
	rs.msgs = rs.msgs[len(out):]
	return out, drops
}

// prependBatch puts a failed batch back at the head of the queue so the
// next flush retries it (B1/W1). The batch stayed counted against the
// pending caps while the POST was in flight, so restoring it cannot
// overshoot.
func (rs *runState) prependBatch(batch []msg) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	rs.msgs = append(batch, rs.msgs...)
	rs.inflight = nil
}

// releaseBatch retires a successfully POSTed batch: its bytes leave the
// pending accounting, and the take-time drop snapshot is subtracted so
// drops recorded while the POST was in flight stay pending for the next
// marker (W1).
func (rs *runState) releaseBatch(drops dropSnapshot) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	for _, m := range rs.inflight {
		rs.pendingBytes -= msgSize(m)
	}
	rs.inflight = nil
	rs.droppedCount -= drops.count
	if rs.droppedCount < 0 {
		rs.droppedCount = 0
	}
	rs.droppedBytes -= drops.bytes
	if rs.droppedBytes < 0 {
		rs.droppedBytes = 0
	}
}

// pendingCount returns the number of queued (not in-flight) messages.
func (rs *runState) pendingCount() int {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	return len(rs.msgs)
}

// recordUndelivered moves the whole pending queue into the drop counters
// (W2 terminal remainder): the messages cannot be delivered as they are,
// but the gap must stay accounted for so the transcript marker reports
// it. Returns the total drop counters after the move.
func (rs *runState) recordUndelivered() (count, bytes int) {
	rs.mu.Lock()
	defer rs.mu.Unlock()
	for _, m := range rs.msgs {
		rs.droppedCount++
		rs.droppedBytes += msgSize(m)
		rs.pendingBytes -= msgSize(m)
	}
	rs.msgs = nil
	return rs.droppedCount, rs.droppedBytes
}

// executeRun runs one claimed task to completion (or failure). It never
// reports success without actor suspension being attempted first, and it
// reports exactly one terminal outcome (complete or fail) to the daemon.
func (b *Bridge) executeRun(ctx context.Context, task *claimedTask) error {
	runCtx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()

	// W8: track the run as in-flight from claim to turn-boundary suspend.
	// claimLoop's beginRun owns the count (W1: executeRun must not add a
	// second one — that double-counted capacity and, on a pre-resolve
	// failure, left a stale entry behind because the duplicate had no
	// matching endRun on the early-return path). Once the digest-scoped
	// actor is resolved the count is bound to it. endRun is safe without a
	// matching begin (direct calls in tests).
	candidate := candidateName(task)
	var resolvedName string
	defer func() {
		b.endRun(candidate)
		if resolvedName != "" {
			b.endRun(resolvedName)
		}
	}()

	// Validate the agent's custom environment and custom args for the
	// per-run carriage before anything is compiled or created (W5, W2):
	// reserved names fail closed and values must fit the carriage cap.
	// Both ride the WS handshake — never an immutable revision.
	if task.Agent != nil && len(task.Agent.CustomEnv) > 0 {
		if err := validateRunEnv(task.Agent.CustomEnv); err != nil {
			return b.failRun(ctx, task, err)
		}
	}
	if task.Agent != nil && len(task.Agent.CustomArgs) > 0 {
		if err := validateCustomArgs(task.Agent.CustomArgs); err != nil {
			return b.failRun(ctx, task, err)
		}
	}

	// Compile the stable configuration into a revision. A
	// compile failure is terminal for the run: the config cannot be carried.
	compiled, err := b.compiler.Compile(runCtx, stableConfigFromTask(task))
	if err != nil {
		return b.failRun(ctx, task, err)
	}
	b.log.InfoContext(ctx, "template revision resolved", "digest", compiled.Digest, "template", compiled.TemplateName)

	// W1: serialize runs on the same issue. The guard is taken before
	// ResolveOrReuse so actor resolution and the resume/session phase are
	// mutually exclusive per issue. The daemon.start for this task happens
	// after the guard is held, so the daemon sees a started run that waits
	// its turn rather than a silent double-resume.
	releaseIssue := b.issueGuard(task.IssueID)
	defer releaseIssue()

	// Resolve the per-issue actor against the revision.
	resolved, err := b.actors.ResolveOrReuse(runCtx, task.WorkspaceID, task.IssueID, compiled)
	if err != nil {
		return b.failRun(ctx, task, err)
	}
	resolvedName = resolved.Name
	b.bindRun(candidate, resolved.Name) // W8: count moves to the actor
	b.markActive(resolved.Name)
	defer b.markIdle(resolved.Name)
	b.log.InfoContext(ctx, "actor resolved", "actor", resolved.Name, "created", resolved.Created, "rebuilt", resolved.Rebuilt)

	if err := b.daemon.start(ctx, task.ID); err != nil {
		return b.failRun(ctx, task, fmt.Errorf("start task: %w", err))
	}

	// Wakeup probe: ResumeActor returns only after the probe answers.
	if _, err := b.actors.Resume(runCtx, resolved.Name, b.cfg.ResumeTimeout); err != nil {
		return b.failRun(ctx, task, fmt.Errorf("resume actor: %w", err))
	}

	// The run loop and the cancellation watcher share the run state: the
	// watcher polls the task status and closes rs.watch; the ACP prompt
	// call runs under a watch-aware context, so daemon cancellation
	// surfaces within the poll interval + propagation budget (5s).
	rs := newRunState()
	watchDone := make(chan struct{})
	go func() {
		defer close(watchDone)
		ticker := time.NewTicker(b.cfg.CancelPollInterval)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C:
				pollCtx, cancel := context.WithTimeout(context.Background(), b.cfg.CancelPollInterval)
				status, err := b.daemon.status(pollCtx, task.ID)
				if err != nil {
					cancel()
					continue // transient; next tick retries
				}
				if status == "cancelled" {
					cancel()
					// W3: signal the shim BEFORE flushing. The
					// 5s propagation budget is measured from observing the
					// cancelled status, so a stalled-but-accepted flush POST
					// (held up to the ~30s daemon-client timeout) must not
					// hold the signal: with the flush first, a stalled
					// batch delayed session/cancel for the full client
					// timeout.
					//
					// The reorder is loss-free: rs.cancel() only cancels
					// the prompt/session-watch contexts, and this flush
					// already runs on a decoupled background context (B1),
					// while executeRun's terminal flush drains whatever is
					// left after the run loop returns. The daemon accepts
					// reportMessages for an already-cancelled task, so
					// post-signal deliveries are not rejected. The
					// acknowledgement still follows the flush.
					rs.cancel()
					// Flush whatever the run produced before acknowledging:
					// the daemon keeps the partial transcript on a cancelled
					// run.
					b.flushPending(context.Background(), task.ID, rs)
					_ = b.daemon.cancelAck(ctx, task.ID)
					return
				}
				// W2: stream pending updates incrementally so the daemon
				// sees progress while the run executes, in bounded batches.
				// B1: the flush runs on the still-live poll context and
				// cancel() happens only afterwards — cancelling first made
				// every mid-run POST fail with "context canceled" and
				// silently drop the batch it had drained.
				b.flushPending(pollCtx, task.ID, rs)
				cancel()
			}
		}
	}()
	defer func() {
		// Stop the watcher before reaping: cancel the run context first
		// so the watcher exits promptly (watchDone is guaranteed).
		cancelRun()
		<-watchDone
	}()

	result, runErr := b.runSession(runCtx, task, resolved.Name, compiled.DialCredential, rs)
	suspended := false
	// Best-effort suspend: the actor's workdir survives only via
	// snapshots, so leave it suspended either way.
	if serr := b.actors.Suspend(ctx, resolved.Name, DurabilityAsync); serr != nil {
		b.log.WarnContext(ctx, "suspend after run", "actor", resolved.Name, "error", serr)
	} else {
		suspended = true
	}

	// W2: deliver whatever the run produced even on the failure and
	// cancellation paths — partial transcripts are the point of
	// streaming.
	b.flushTerminal(ctx, task.ID, rs)

	switch {
	case rs.cancelled():
		// The daemon cancelled the task: acknowledge and report nothing
		// else (the daemon already moved the task to cancelled).
		return nil
	case runErr != nil:
		return b.failRun(ctx, task, runErr)
	default:
		if err := b.daemon.complete(ctx, task.ID, truncateRunOutput(result.Output)); err != nil {
			return b.failRun(ctx, task, fmt.Errorf("report completion: %w", err))
		}
		b.log.InfoContext(ctx, "run complete", "task", task.ID, "session", result.SessionID,
			"stop_reason", result.StopReason, "suspended", suspended,
			"resume_gap", result.ResumeError != nil)
		return nil
	}
}

// failRun classifies and reports a failure; the return value is always the
// original error so the run loop can log it once.
func (b *Bridge) failRun(ctx context.Context, task *claimedTask, runErr error) error {
	classified := classifyRunFailure(runErr)
	if ferr := b.daemon.fail(ctx, task.ID, classified.Reason, classified.Message); ferr != nil {
		b.log.ErrorContext(ctx, "failed to report failure", "task", task.ID, "reason", classified.Reason, "error", ferr)
	}
	return runErr
}

// runSession opens the ACP session and delivers the prompt. dialCred is
// the revision-scoped dial credential from the compiled template
// (contract.md §1, S1); it rides the upgrade request Authorization header.
func (b *Bridge) runSession(ctx context.Context, task *claimedTask, actorName string, dialCred string, rs *runState) (*SessionResult, error) {
	handshake := b.buildHandshake(task)
	sess, err := dialWS(ctx, WSOpts{
		URL:            b.wsURL(actorName),
		ActorName:      actorName,
		DialCredential: dialCred,
		Handshake:      handshake,
		OnUpdate: func(method string, payload json.RawMessage) {
			b.handleACPUpdate(task, method, payload, rs)
		},
	})
	if err != nil {
		return nil, err
	}
	defer sess.Close()

	// initialize: same protocol version the Multica ACP backends send.
	// Bounded by acpCallTimeout so a stalled shim cannot hold the run slot
	// for the whole run budget (W10).
	initCtx, cancelInit := context.WithTimeout(ctx, acpCallTimeout)
	var initRes struct {
		ProtocolVersion int `json:"protocolVersion"`
	}
	if err := sess.call(initCtx, "initialize", map[string]any{
		"protocolVersion": acpProtocolVersion,
		"clientInfo":      map[string]any{"name": "multica-substrate-bridge", "version": "0.1.0"},
	}, &initRes); err != nil {
		cancelInit()
		return nil, fmt.Errorf("initialize: %w", err)
	}
	cancelInit()
	// W4 (round 4): the initialize reply must carry the ACP protocol
	// version the bridge speaks; a mismatch or an absent version is a
	// protocol failure, not something to paper over — the run would
	// otherwise proceed against a shim with an unknown frame contract.
	if initRes.ProtocolVersion != acpProtocolVersion {
		return nil, fmt.Errorf("initialize: %w: shim speaks ACP protocol version %d, bridge speaks %d",
			errProtocolMismatch, initRes.ProtocolVersion, acpProtocolVersion)
	}

	// Session continuity: prefer the daemon's prior session (per-issue
	// continuity across tasks); on a rebuilt actor the shim has no prior
	// session and reports it — fall back to a fresh session rather than
	// failing the run (the continuity gap is recorded on the result).
	var sessionID string
	result := &SessionResult{}
	if task.PriorSessionID != "" {
		var loaded struct {
			SessionID string `json:"sessionId"`
		}
		loadCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		err := sess.call(loadCtx, "session/load", map[string]any{
			"sessionId":  task.PriorSessionID,
			"cwd":        "/data",
			"mcpServers": []any{},
		}, &loaded)
		cancel()
		switch {
		case err == nil:
			sessionID = loaded.SessionID
		case isResumeRejected(err):
			result.ResumeError = err // fresh session below; gap recorded
		default:
			return nil, fmt.Errorf("session/load: %w", err)
		}
	}
	if sessionID == "" {
		newCtx, cancelNew := context.WithTimeout(ctx, acpCallTimeout)
		var created struct {
			SessionID string `json:"sessionId"`
		}
		if err := sess.call(newCtx, "session/new", map[string]any{
			"cwd":        "/data",
			"mcpServers": []any{},
		}, &created); err != nil {
			cancelNew()
			return nil, fmt.Errorf("session/new: %w", err)
		}
		cancelNew()
		sessionID = created.SessionID
	}
	result.SessionID = sessionID

	// Deliver the prompt under a deadline (RunTimeout) and a cancel-aware
	// context (the watcher closes rs.watch on daemon cancellation).
	promptCtx, cancelPrompt := rs.watchCtx(ctx)
	if b.cfg.RunTimeout > 0 {
		promptCtx, cancelPrompt = context.WithTimeout(promptCtx, b.cfg.RunTimeout)
	}
	defer cancelPrompt()

	var promptRes PromptResult
	err = sess.call(promptCtx, "session/prompt", map[string]any{
		"sessionId": sessionID,
		"prompt":    []PromptContent{{Type: "text", Text: buildBrief(task)}},
	}, &promptRes)
	if err != nil {
		switch {
		case promptCtx.Err() != nil:
			if rs.cancelled() {
				// W5 (round 4): best-effort session/cancel so the shim can
				// stop the agent process before the socket drops (contract.md
				// §3). Best-effort: the close follows immediately, so a
				// delivery failure must not mask the cancellation.
				_ = sess.notify("session/cancel", map[string]any{
					"sessionId": sessionID,
					"reason":    "cancelled",
				})
				return result, errCancelled
			}
			return nil, fmt.Errorf("%w: %v", errDeadlineExceeded, promptCtx.Err())
		default:
			return nil, fmt.Errorf("session/prompt: %w", err)
		}
	}
	result.StopReason = promptRes.StopReason
	result.Output = rs.output()
	// Flush the run's streamed updates to the daemon before the terminal
	// report (the watcher flushes incrementally; this guarantees the final
	// flush for the direct path).
	b.flushTerminal(ctx, task.ID, rs)
	return result, nil
}

// truncateRunOutput caps the terminal output at maxOutputBytes (W2) with
// an explicit truncation marker.
func truncateRunOutput(s string) string {
	if len(s) <= maxOutputBytes {
		return s
	}
	marker := fmt.Sprintf("\n\n[truncated: %d bytes over the %d-byte output cap]", len(s), maxOutputBytes)
	if maxOutputBytes > len(marker) {
		return s[:maxOutputBytes-len(marker)] + marker
	}
	return s[:maxOutputBytes]
}

// flushTerminal drains the pending queue on the terminal paths (W2).
// A daemon outage mid-run leaves a backlog that one incremental sweep
// (maxFlushSweep, 500) cannot cover, so anything beyond it was silently
// lost while the run reported success: the terminal flush now loops the
// bounded sweep until the queue is empty. If the drain still cannot
// finish (POST failures or the sweep bound), the remainder is recorded
// with the drop accounting and one explicit transcript-gap marker is
// attempted, so the loss is never silent.
func (b *Bridge) flushTerminal(ctx context.Context, taskID string, rs *runState) {
	rs.flushMu.Lock()
	defer rs.flushMu.Unlock()
	for i := 0; i < maxTerminalSweeps; i++ {
		if b.flushCycle(ctx, taskID, rs, maxFlushSweep, true) == 0 {
			break
		}
	}
	if count := rs.pendingCount(); count > 0 {
		undelivered, undeliveredBytes := rs.recordUndelivered()
		b.log.WarnContext(ctx, "terminal flush incomplete; recording transcript gap",
			"task", taskID, "undelivered", undelivered, "bytes", undeliveredBytes)
		b.flushCycle(ctx, taskID, rs, maxFlushSweep, true)
	}
}

// flushPending posts pending messages to the daemon in bounded batches
// (W2). Used by the status watcher for incremental progress and for the
// pre-cancel flush. Up to maxFlushSweep messages are posted per call;
// the remainder waits for the next tick (the runState cap bounds the
// queue, W3; the terminal paths use flushTerminal, which drains the
// whole backlog).
//
// Each batch is spliced out of the queue under the state lock before the
// POST and only released on success (B1/W1): a failed POST puts the
// batch back at the head of the queue, so concurrent updates can neither
// lose the in-flight batch nor leave undelivered messages popped.
//
// Returns the number of messages delivered (0 when nothing was pending
// or the POST failed), so a terminal drain can tell progress from
// failure.
func (b *Bridge) flushPending(ctx context.Context, taskID string, rs *runState) int {
	rs.flushMu.Lock()
	defer rs.flushMu.Unlock()
	return b.flushCycle(ctx, taskID, rs, maxFlushSweep, false)
}

// flushCycle runs one flush sweep: it delivers queued messages in
// batches of at most maxFlushBatch messages / maxFlushBytes bytes until
// the queue is empty or maxSweep messages have been delivered, carrying
// the transcript-gap marker for the drop counters snapshotted at
// take-time (W1). Terminal sweeps skip the sweep-cap warning — the
// terminal drain continues past the cap (W2). Returns the delivered
// message count (the marker counts as progress for the drain loop).
func (b *Bridge) flushCycle(ctx context.Context, taskID string, rs *runState, maxSweep int, terminal bool) int {
	delivered := 0
	for {
		batch, drops := rs.takeBatch(maxFlushBatch, maxFlushBytes)
		if len(batch) == 0 {
			// The queue drained entirely (or never held anything) but drops
			// were recorded (W3): the transcript gap must still be
			// reported — drops are never silent, even when nothing else is
			// left to deliver.
			if drops.count > 0 {
				marker := map[string]any{
					"type":    "error",
					"content": dropMarkerText(drops.count, drops.bytes),
				}
				if err := b.daemon.reportMessages(ctx, taskID, []map[string]any{marker}); err != nil {
					b.log.WarnContext(ctx, "report messages", "task", taskID, "error", err)
					return delivered // marker stays pending; the next flush retries
				}
				rs.releaseBatch(drops)
				delivered++
			}
			return delivered
		}
		payload := make([]map[string]any, 0, len(batch)+1)
		if drops.count > 0 {
			payload = append(payload, map[string]any{
				"type":    "error",
				"content": dropMarkerText(drops.count, drops.bytes),
			})
		}
		for _, m := range batch {
			payload = append(payload, map[string]any{
				"call_id": m.CallID,
				"type":    m.Type,
				"tool":    m.Tool,
				"content": m.Content,
				"input":   json.RawMessage(m.Input),
				"output":  m.Output,
			})
		}
		if err := b.daemon.reportMessages(ctx, taskID, payload); err != nil {
			b.log.WarnContext(ctx, "report messages", "task", taskID, "error", err)
			rs.prependBatch(batch) // W1: restore the batch for the next flush
			return delivered
		}
		rs.releaseBatch(drops)
		delivered += len(payload)
		if delivered >= maxSweep {
			if left := rs.pendingCount(); left > 0 && !terminal {
				b.log.WarnContext(ctx, "message flush sweep capped; backlog stays queued", "task", taskID, "remaining", left)
			}
			return delivered
		}
	}
}

// dropMarkerText renders the transcript-gap marker for a drop snapshot.
func dropMarkerText(count, bytes int) string {
	return fmt.Sprintf("[substrate bridge: dropped %d earlier updates (%d bytes) because the pending buffer overflowed while the daemon was unreachable]", count, bytes)
}

// buildHandshake assembles the per-run carriage: run identity,
// per-run env with the bridge's own daemon-boundary token plus the agent's
// validated custom env (W5), checkout spec, the resolved agent config
// (W8), and the manifests. The token is the bridge's owner credential — the
// same class a local daemon injects as MULTICA_TOKEN — and it rides the WS
// handshake only, never a template revision. The agent's custom env is
// merged after the bridge's own vars; validateRunEnv (executeRun) has
// already rejected MULTICA_* names and oversize values.
func (b *Bridge) buildHandshake(task *claimedTask) *HandshakePayload {
	agent := task.Agent
	if agent == nil {
		agent = &agentPayload{}
	}
	runEnv := map[string]string{
		"MULTICA_TOKEN":        b.cfg.OwnerToken,
		"MULTICA_TASK_ID":      task.ID,
		"MULTICA_ISSUE_ID":     task.IssueID,
		"MULTICA_AGENT_ID":     agent.ID,
		"MULTICA_AGENT_NAME":   agent.Name,
		"MULTICA_SERVER_URL":   b.cfg.ServerURL,
		"MULTICA_WORKSPACE_ID": task.WorkspaceID,
	}
	// Agent custom env is per-run carriage (W5): it never enters a
	// template revision, so credential-like values are not persisted in an
	// immutable template and rotations between runs are honored.
	for name, value := range agent.CustomEnv {
		runEnv[name] = value
	}
	// Agent custom args are per-run carriage too (W2): credential-shaped
	// CLI args must not persist in an immutable revision; rotations land
	// in the next run's handshake, exactly like custom env.
	checkout := make([]RepoCheckout, 0, len(task.Repos))
	for _, r := range task.Repos {
		checkout = append(checkout, RepoCheckout{URL: r.URL, Ref: r.Ref})
	}
	if len(checkout) == 0 {
		checkout = nil
	}
	manifest := []SkillManifestEntry{}
	for _, s := range stableConfigFromTask(task).SkillRefs {
		manifest = append(manifest, SkillManifestEntry{Name: s})
	}
	if len(manifest) == 0 {
		manifest = nil
	}
	// W8: the resolved stable config rides the handshake as `config`, so
	// the shim receives exactly the JSON the revision was compiled from
	// (the same bytes as MULTICA_AGENT_CONFIG_JSON in the template env).
	return &HandshakePayload{
		TaskID:          task.ID,
		IssueID:         task.IssueID,
		IssueKey:        task.IssueIdentifier,
		WorkspaceID:     task.WorkspaceID,
		Attempt:         task.Attempt,
		PriorSession:    task.PriorSessionID,
		RunEnv:          runEnv,
		CustomArgs:      agent.CustomArgs,
		CheckoutSpec:    checkout,
		SkillsManifest:  manifest,
		RemoteMCPConfig: task.RemoteMCP,
		Config:          json.RawMessage(CanonicalStableConfig(stableConfigFromTask(task))),
	}
}

// buildBrief composes the run prompt from the claimed payload. The bridge
// is the brief authority for the substrate PoC; agent-level config reaches
// the shim via template env (contract.md §3), so the brief carries only
// run-scoped context.
func buildBrief(task *claimedTask) string {
	var sb strings.Builder
	sb.WriteString("## Task\n\n")
	fmt.Fprintf(&sb, "Issue: %s (%s)\n\n", task.IssueIdentifier, task.IssueID)
	if task.IssueTitle != "" {
		fmt.Fprintf(&sb, "Title: %s\n\n", task.IssueTitle)
	}
	if task.TriggerContent != "" {
		sb.WriteString("## Trigger\n\n")
		sb.WriteString(strings.TrimSpace(task.TriggerContent))
		sb.WriteString("\n\n")
	}
	if task.ThreadName != "" {
		fmt.Fprintf(&sb, "Thread: %s\n\n", task.ThreadName)
	}
	sb.WriteString("You are running inside a Multica substrate actor. Work in /data.\n")
	return sb.String()
}

// stableConfigFromTask extracts the stable configuration classes
// from the claimed payload. The agent's custom env and custom args are
// deliberately absent: they are per-run carriage (W5, W2) and ride the WS
// handshake (run_env and custom_args respectively).
func stableConfigFromTask(task *claimedTask) StableConfig {
	a := task.Agent
	if a == nil {
		return StableConfig{}
	}
	return StableConfig{
		Instructions:  a.Instructions,
		Model:         a.Model,
		ThinkingLevel: a.ThinkingLevel,
		ServiceTier:   a.ServiceTier,
		SkillRefs:     skillRefsFromAgent(a),
	}
}

// skillRefsFromAgent flattens the agent's skill references for the stable
// config. The claim payload carries skills as structured entries; the
// stable digest only needs their identity, so each entry contributes a
// "name" key.
func skillRefsFromAgent(a *agentPayload) []string {
	if a == nil || len(a.SkillRefs) == 0 {
		return nil
	}
	out := make([]string, 0, len(a.SkillRefs))
	for _, s := range a.SkillRefs {
		out = append(out, s.Name)
	}
	return out
}

// handleACPUpdate maps one ACP update to a daemon message. The type
// vocabulary and shapes mirror pkg/agent's normalizer so the bridge and
// the daemon-side parsers agree.
func (b *Bridge) handleACPUpdate(task *claimedTask, method string, payload json.RawMessage, rs *runState) {
	if method != "session/update" && method != "session/notification" {
		return
	}
	updateType, data := normalizeWSUpdateType(method, payload)
	switch updateType {
	case "agent_message_chunk":
		var m struct {
			Content struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		}
		if err := json.Unmarshal(data, &m); err != nil || m.Content.Text == "" {
			return
		}
		rs.add(msg{Type: "text", Content: m.Content.Text})
	case "agent_thought_chunk":
		var m struct {
			Content struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if err := json.Unmarshal(data, &m); err != nil || m.Content.Text == "" {
			return
		}
		rs.add(msg{Type: "text", Content: m.Content.Text})
	case "tool_call":
		var m struct {
			ToolCallID string         `json:"toolCallId"`
			Name       string         `json:"name"`
			RawInput   map[string]any `json:"rawInput"`
		}
		if err := json.Unmarshal(data, &m); err != nil {
			return
		}
		input, _ := json.Marshal(m.RawInput)
		rs.add(msg{Type: "tool_use", CallID: m.ToolCallID, Tool: m.Name, Input: input})
	case "tool_call_update":
		var m struct {
			ToolCallID string          `json:"toolCallId"`
			Output     json.RawMessage `json:"output"`
			Content    []struct {
				Text string `json:"text"`
			} `json:"content"`
		}
		if err := json.Unmarshal(data, &m); err != nil {
			return
		}
		outputText := string(m.Output)
		if outputText == "null" || outputText == "" {
			var texts []string
			for _, c := range m.Content {
				texts = append(texts, c.Text)
			}
			outputText = strings.Join(texts, "\n")
		}
		rs.add(msg{Type: "tool_result", CallID: m.ToolCallID, Output: outputText})
	case "usage_update":
		// Usage accounting is the daemon's surface; M2 logs it and defers
		// wiring to the usage endpoint (documented for M5).
		b.log.DebugContext(context.Background(), "usage update", "task", task.ID)
	case "turn_end":
		// Turn boundary marker; terminal reporting comes from the
		// session/prompt response.
	default:
		// Unknown update types are ignored (forward compatibility).
	}
}

// reportPending was superseded by flushPending (W2) and removed; the
// watcher flushes incrementally and the run paths flush before their
// terminal reports.
