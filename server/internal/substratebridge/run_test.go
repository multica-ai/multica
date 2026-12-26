package substratebridge

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// TestRunCycleEndToEnd pins the happy path: claim → compile revision →
// resolve actor (create) → ResumeActor (blocks on the wakeup probe) → WS
// ACP session (handshake, initialize, session/new, session/prompt) →
// updates stream as daemon messages → complete → suspend at the turn
// boundary.
func TestRunCycleEndToEnd(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, nil)

	task := directTask("task-1")
	err := b.executeRun(context.Background(), task)
	requireNoError(t, err, "executeRun")

	// The revision was compiled once and the actor created once.
	assertEqual(t, len(ate.TemplateNames()), 1, "one revision")
	assertEqual(t, len(ate.ActorNames()), 1, "one actor")

	// The WS session followed the M3 contract frame order: the hello
	// challenge proves the shim holds the dial credential before the
	// handshake (and the token) is sent (W3).
	assertEqual(t, shim.connCount(), 1, "one shim connection")
	methods := shim.methodsOf(0)
	want := []string{acpHelloMethod, acpHandshakeMethod, "initialize", "session/new", "session/prompt"}
	if len(methods) < len(want) {
		t.Fatalf("shim saw %v, want prefix %v", methods, want)
	}
	for i, m := range want {
		assertEqual(t, methods[i], m, "frame order")
	}

	// The daemon received start, streamed messages, and completion.
	assertEqual(t, fd.starts, []string{"task-1"}, "task started")
	if len(fd.messages["task-1"]) == 0 {
		t.Fatal("no run messages were delivered to the daemon")
	}
	output, ok := fd.completes["task-1"]
	if !ok {
		t.Fatal("task was never completed")
	}
	if output == "" {
		t.Fatal("completed with empty output")
	}

	// The actor is suspended at the turn boundary.
	name := actorName(task.WorkspaceID, task.IssueID, DigestFor(&b.cfg, stableConfigFromTask(task)))
	actor, err := ate.GetActor(context.Background(), &GetActorRequest{
		ObjectRef: ObjectRef{Atespace: "test-atespace", Name: name},
	})
	requireNoError(t, err, "get actor after run")
	assertEqual(t, actor.Status.State, ActorStateSuspended, "actor suspended after run")
}

// TestRunCarriesPerRunContext pins the context delivery: every context class reaches its
// carrier — stable config in the template, per-run items in the WS
// handshake, per-issue workdir in the durable volume.
func TestRunCarriesPerRunContext(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, nil)

	task := directTask("task-ctx")
	err := b.executeRun(context.Background(), task)
	requireNoError(t, err, "executeRun")

	// Stable config → template revision; revision identity covers
	// the render fields too (W9), so resolve via the compiler-facing digest.
	revision, err := ate.GetActorTemplate(context.Background(), &GetActorTemplateRequest{
		ObjectRef: ObjectRef{Atespace: "test-atespace", Name: revisionName("profile-1234", DigestFor(&b.cfg, stableConfigFromTask(task)))},
	})
	requireNoError(t, err, "template exists")
	env := map[string]string{}
	for _, e := range revision.Containers[0].Env {
		env[e.Name] = e.Value
	}
	assertEqual(t, env["FOO"], "", "agent custom env is NOT in the template (W5)")
	assertEqual(t, revision.Volumes[0].DurableDir.Path, "/data", "durable per-issue workdir")

	// Per-run items → WS handshake (contract §2).
	hs := shim.handshakeOf(0)
	assertEqual(t, hs.TaskID, "task-ctx", "handshake task id")
	assertEqual(t, hs.IssueID, "11111111-2222-3333-4444-555555555555", "handshake issue id")
	assertEqual(t, hs.RunEnv["MULTICA_TOKEN"], "owner-token", "auth token rides the handshake")
	assertEqual(t, hs.RunEnv["MULTICA_TASK_ID"], "task-ctx", "run env task id")
	assertEqual(t, hs.RunEnv["FOO"], "bar", "agent custom env rides the handshake run_env (W5)")
	assertEqual(t, hs.CheckoutSpec[0].URL, "https://example.com/repo.git", "checkout spec")
	assertEqual(t, hs.CheckoutSpec[0].Ref, "main", "checkout ref")

	// The token must not appear anywhere in the template.
	for _, tpl := range ate.templates {
		for _, c := range tpl.Containers {
			for _, e := range c.Env {
				if e.Value == "owner-token" {
					t.Fatalf("run token leaked into template env %s", e.Name)
				}
			}
		}
	}
}

// TestRunReusesIssueActor pins per-issue reuse end to end: a second task on
// the same issue does not create a new actor and does not redial a new WS
// handshake path (new session id flows via session/load with the prior
// session).
func TestRunReusesIssueActor(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, nil)

	ctx := context.Background()
	requireNoError(t, b.executeRun(ctx, directTask("task-1")), "first run")
	// Second run on the SAME issue (different task id).
	task2 := directTask("task-2")
	task2.PriorSessionID = "sess-new-1"
	requireNoError(t, b.executeRun(ctx, task2), "second run")

	assertEqual(t, len(ate.ActorNames()), 1, "one actor for the issue")
	assertEqual(t, shim.connCount(), 2, "one WS session per run")

	// The second session loaded the prior session id, not session/new.
	methods2 := shim.methodsOf(1)
	assertEqual(t, methods2[3], "session/load", "resume path uses session/load")
	hs := shim.handshakeOf(1)
	assertEqual(t, hs.PriorSession, "sess-new-1", "handshake carries the prior session id")
}

// TestRunRebuildsOnModelChange pins the fold-in: a per-run model
// selection change (agent config change) compiles a new revision and
// resolves to a NEW digest-scoped actor (W3); the superseded actor stays
// intact for its volume and snapshots (M5 GC policy).
func TestRunRebuildsOnModelChange(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, nil)

	ctx := context.Background()
	requireNoError(t, b.executeRun(ctx, directTask("task-1")), "first run")
	firstActor := actorName("aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee", "11111111-2222-3333-4444-555555555555", DigestFor(&b.cfg, stableConfigFromTask(directTask("task-1"))))

	task2 := directTask("task-2")
	task2.PriorSessionID = "sess-new-1"
	task2.Agent.Model = "anthropic/claude-4" // model selection changed
	// The new actor has no shim-side session: the shim rejects the load
	// and the bridge must fall back to session/new.
	shim.failLoad = true
	requireNoError(t, b.executeRun(ctx, task2), "second run")

	// Two revisions exist (one per model config), and the revision change
	// resolved to a second actor; the first is intact (W3).
	assertEqual(t, len(ate.TemplateNames()), 2, "one revision per model config")
	assertEqual(t, len(ate.ActorNames()), 2, "one actor per revision (W3)")
	if _, err := ate.GetActor(ctx, &GetActorRequest{ObjectRef: ObjectRef{Atespace: "test-atespace", Name: firstActor}}); err != nil {
		t.Fatalf("superseded actor must remain intact (W3/M5 GC): %v", err)
	}

	// The shim saw the load fail (session not found on a fresh actor) and
	// the bridge fell back to session/new.
	methods2 := shim.methodsOf(1)
	assertEqual(t, methods2[3], "session/load", "resume attempted first")
	assertEqual(t, methods2[4], "session/new", "fresh session on revision change")
}

// TestIdleReaperSuspendsActor pins the idle-suspend hook: an actor idle
// past the TTL is suspended by the reaper, suspension is idempotent with
// the run-cycle's own turn-boundary suspend, and the sweep skips actors a
// run has just claimed (W4 re-check).
func TestIdleReaperSuspendsActor(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, func(c *Config) {
		c.ActorIdleTTL = 50 * time.Millisecond
	})

	task := directTask("task-idle")
	requireNoError(t, b.executeRun(context.Background(), task), "run")
	name := actorName(task.WorkspaceID, task.IssueID, DigestFor(&b.cfg, stableConfigFromTask(task)))

	// Age the idle entry past the TTL and run one deterministic sweep.
	b.mu.Lock()
	b.idleAt[name] = time.Now().Add(-b.cfg.ActorIdleTTL - time.Second)
	b.mu.Unlock()
	b.sweepIdle()
	actor, err := ate.GetActor(context.Background(), &GetActorRequest{
		ObjectRef: ObjectRef{Atespace: "test-atespace", Name: name},
	})
	requireNoError(t, err, "get actor after sweep")
	assertEqual(t, actor.Status.State, ActorStateSuspended, "idle actor suspended by sweep")
	b.mu.Lock()
	_, present := b.idleAt[name]
	b.mu.Unlock()
	if present {
		t.Fatal("sweep must drop the entry after a successful suspend (W4)")
	}
}

// TestIdleReaperSkipsClaimedActor pins the W4 re-check: an entry aged past
// the TTL whose actor was just claimed (markActive deleted the entry) is
// skipped by the sweep.
func TestIdleReaperSkipsClaimedActor(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, func(c *Config) {
		c.ActorIdleTTL = 50 * time.Millisecond
	})
	name := actorName("ws", "issue", digest50)
	b.markIdle(name)
	b.mu.Lock()
	b.idleAt[name] = time.Now().Add(-time.Minute)
	b.mu.Unlock()
	// A run claims the actor (markActive deletes the idle entry).
	b.markActive(name)
	b.sweepIdle()
	calls := 0
	for _, c := range ate.Calls {
		if c == "SuspendActor" {
			calls++
		}
	}
	assertEqual(t, calls, 0, "sweep must not suspend an actor a run just claimed")
}

// TestClaimedRunsForSameIssueSerialize pins W1: a second claim for the same
// issue must not resume the same actor concurrently — it waits for the
// first run to finish (suspend included) before resolving the actor.
func TestClaimedRunsForSameIssueSerialize(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	fd := newFakeDaemon(t)
	shim.slowPrompt = 400 * time.Millisecond
	ate.ResumeDelay = 200 * time.Millisecond
	b := newTestBridge(t, fd, ate, shim, nil)

	task1 := directTask("task-1")
	task2 := directTask("task-2")
	task2.PriorSessionID = "sess-new-1"

	done := make(chan error, 2)
	go func() { done <- b.executeRun(context.Background(), task1) }()
	go func() { done <- b.executeRun(context.Background(), task2) }()
	timeout := time.After(15 * time.Second)
	for i := 0; i < 2; i++ {
		select {
		case err := <-done:
			requireNoError(t, err, "executeRun")
		case <-timeout:
			t.Fatal("timed out waiting for the two same-issue runs")
		}
	}
	assertEqual(t, ate.PeakConcurrentResumes(), int32(1), "actor resumes for one issue serialize (W1)")
	assertEqual(t, shim.connCount(), 2, "runs are sequential, not concurrent")
}

// TestRunFlushesIncrementally pins W2: pending run messages are flushed to
// the daemon while the prompt is still in flight, not only at the end.
func TestRunFlushesIncrementally(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	fd := newFakeDaemon(t)
	shim.slowPrompt = 700 * time.Millisecond
	b := newTestBridge(t, fd, ate, shim, func(c *Config) {
		c.CancelPollInterval = 50 * time.Millisecond
	})

	requireNoError(t, b.executeRun(context.Background(), directTask("task-1")), "executeRun")

	// The shim streams four updates: two before the slow-prompt delay, two
	// after. Every one of them must reach the daemon: mid-run flushes go
	// out on the still-live poll context (B1) and whatever remains when
	// the run completes is flushed after suspend, before the watcher is
	// cancelled. The pre-fix behavior cancelled the poll context first,
	// silently dropping the final batches.
	if len(fd.messages["task-1"]) != 4 {
		t.Fatalf("expected all 4 streamed updates delivered, got %d", len(fd.messages["task-1"]))
	}
	// B1: the FIRST flush must be actual mid-run delivery — it happens
	// strictly before the prompt completes. A flush that only runs after
	// cancel would have a post-completion first POST.
	if len(fd.postAt) == 0 || !fd.postAt[0].Before(shim.promptDoneAt) {
		t.Fatal("first message flush must happen mid-run, before the prompt completes (B1)")
	}
	// And the last flush happens after the prompt completed: the post-prompt
	// updates were not dropped.
	if last := fd.postAt[len(fd.postAt)-1]; !last.After(shim.promptDoneAt) {
		t.Fatal("post-prompt updates must still be flushed after the prompt completes (B1)")
	}
}

// TestPendingCapsDropOldestWithMarker pins W3: the per-run pending buffer
// is bounded (messages and bytes); overflow drops the OLDEST messages,
// counts them, and the next successful flush prepends an explicit
// transcript-gap marker so the daemon transcript shows the loss.
func TestPendingCapsDropOldestWithMarker(t *testing.T) {
	shim := newFakeShim(t)
	ate := NewFakeAte()
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, nil)

	rs := newRunState()
	for i := 0; i < maxPendingMessages+10; i++ {
		rs.add(msg{Type: "progress", Content: fmt.Sprintf("m%d", i)})
	}
	count, bytes := rs.dropStats()
	if count != 10 {
		t.Fatalf("expected the 10 oldest messages evicted, got %d dropped (bytes=%d)", count, bytes)
	}
	if bytes == 0 {
		t.Fatal("drop accounting must track bytes")
	}

	b.flushPending(context.Background(), "task-1", rs)
	msgs := fd.messages["task-1"]
	if len(msgs) == 0 {
		t.Fatal("flush delivered nothing")
	}
	first := msgs[0]
	if first["type"] != "error" || !strings.Contains(first["content"].(string), "dropped 10 earlier updates") {
		t.Fatalf("first delivered message must be the drop marker, got %v", first)
	}
	if fd.messagePOST[0] != 51 {
		t.Fatalf("first batch must be the marker + 50 messages, got %d", fd.messagePOST[0])
	}

	// A single message oversized only in its raw input field (which the
	// per-message payload cap does not cover) is dropped outright and
	// marked too. Content/output payloads are capped by the round-4 W8
	// change, so the whole-pending-cap branch is reachable only through
	// uncapped fields like Input.
	rs2 := newRunState()
	rs2.add(msg{Type: "progress", Input: json.RawMessage(strings.Repeat("x", maxPendingBytes+1))})
	if count, _ := rs2.dropStats(); count != 1 {
		t.Fatalf("oversized message must be dropped, got %d drops", count)
	}
	b.flushPending(context.Background(), "task-2", rs2)
	if got := fd.messages["task-2"]; len(got) != 1 || got[0]["type"] != "error" {
		t.Fatalf("oversized-only buffer must deliver only the marker, got %v", got)
	}
}

// TestFlushSurvivesConcurrentAddAtCap pins W1 (review round 5, elevated
// to blocking): a flush must splice its batch out of the pending queue
// under the state lock before the POST and snapshot the drop counters at
// take-time. With the old peek→post→pop flow, concurrent updates during
// a slow POST evicted the peeked batch head, popBatch removed messages
// that were never POSTed, and clearDrops erased drops recorded mid-POST —
// silently losing them. Every queued message must end up either
// delivered or covered by the transcript-gap marker.
func TestFlushSurvivesConcurrentAddAtCap(t *testing.T) {
	shim := newFakeShim(t)
	ate := NewFakeAte()
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, nil)

	// Fill the queue exactly to the message cap and start a flush whose
	// first POST is held by the daemon gate.
	rs := newRunState()
	for i := 0; i < maxPendingMessages; i++ {
		rs.add(msg{Type: "progress", Content: fmt.Sprintf("m%d", i)})
	}
	if count, _ := rs.dropStats(); count != 0 {
		t.Fatalf("precondition: no drops expected, got %d", count)
	}
	fd.messageGate = make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		b.flushPending(context.Background(), "task-race", rs)
	}()

	// Wait until the first POST is being held by the gate (the batch was
	// already spliced out of the queue before it reached the fake).
	waitFor(t, "first flush POST reaching the gated daemon", 2*time.Second, func() bool {
		fd.mu.Lock()
		defer fd.mu.Unlock()
		return len(fd.messagePOST) >= 1
	})

	// While the POST is in flight, fill the queue to the cap again: every
	// add evicts the head of the queue, recording drops mid-POST. The old
	// code's popBatch would then remove never-POSTed messages and
	// clearDrops would erase these drops.
	for i := 0; i < maxPendingMessages; i++ {
		rs.add(msg{Type: "progress", Content: fmt.Sprintf("late%d", i)})
	}
	close(fd.messageGate)
	<-done

	// Drain whatever the single sweep capped call left queued.
	b.flushTerminal(context.Background(), "task-race", rs)

	origDelivered := map[int]bool{}
	lateDelivered := map[int]bool{}
	markerDropped := -1
	for _, m := range fd.messages["task-race"] {
		if m["type"] == "error" {
			content, _ := m["content"].(string)
			if !strings.Contains(content, "dropped ") || !strings.Contains(content, "earlier updates") {
				t.Fatalf("unexpected error message: %v", m)
			}
			fmt.Sscanf(content, "[substrate bridge: dropped %d earlier updates", &markerDropped)
			continue
		}
		content := m["content"].(string)
		switch {
		case strings.HasPrefix(content, "m"):
			var i int
			fmt.Sscanf(content, "m%d", &i)
			origDelivered[i] = true
		case strings.HasPrefix(content, "late"):
			var i int
			fmt.Sscanf(content, "late%d", &i)
			lateDelivered[i] = true
		default:
			t.Fatalf("unexpected delivered content %q", content)
		}
	}
	// The first batch (m0..m49) was in flight during the eviction storm:
	// it must be delivered, not popped as if it were the new head.
	for i := 0; i < maxFlushBatch; i++ {
		if !origDelivered[i] {
			t.Fatalf("in-flight message m%d was silently lost (not delivered)", i)
		}
	}
	if len(origDelivered) != maxFlushBatch {
		t.Fatalf("expected only m0..m49 delivered from the first queue, got %d distinct", len(origDelivered))
	}
	// The evicted messages (m50..m1999 and late0..late49 = 1950 + 50) are
	// not deliverable any more, but they must be surfaced by the marker.
	if markerDropped != maxPendingMessages {
		t.Fatalf("drop marker must cover the 2000 evicted messages, got %d", markerDropped)
	}
	// The surviving late messages must all be delivered, none skipped.
	if len(lateDelivered) != maxPendingMessages-maxFlushBatch {
		t.Fatalf("expected %d late messages delivered, got %d", maxPendingMessages-maxFlushBatch, len(lateDelivered))
	}
	for i := maxFlushBatch; i < maxPendingMessages; i++ {
		if !lateDelivered[i] {
			t.Fatalf("late%d was silently lost (not delivered)", i)
		}
	}
	if count, _ := rs.dropStats(); count != 0 {
		t.Fatalf("no unreported drops may remain, got %d", count)
	}
	if left := len(rs.peekBatch(maxFlushBatch)); left != 0 {
		t.Fatalf("queue must be drained, %d messages left", left)
	}
}

// TestTerminalFlushDrainsFullBacklog pins W2: the terminal flush must
// deliver a backlog larger than one incremental sweep (maxFlushSweep,
// 500 messages), not silently strand the remainder undelivered while the
// run reports success.
func TestTerminalFlushDrainsFullBacklog(t *testing.T) {
	shim := newFakeShim(t)
	ate := NewFakeAte()
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, nil)

	rs := newRunState()
	const backlog = maxFlushSweep + 100
	for i := 0; i < backlog; i++ {
		rs.add(msg{Type: "progress", Content: fmt.Sprintf("m%d", i)})
	}
	b.flushTerminal(context.Background(), "task-term", rs)

	msgs := fd.messages["task-term"]
	if len(msgs) != backlog {
		t.Fatalf("terminal flush must deliver the whole backlog: got %d of %d", len(msgs), backlog)
	}
	for i, m := range msgs {
		if m["content"] != fmt.Sprintf("m%d", i) {
			t.Fatalf("delivery %d out of order: %v", i, m)
		}
	}
	if count, _ := rs.dropStats(); count != 0 {
		t.Fatalf("no drops expected, got %d", count)
	}
	if left := len(rs.peekBatch(maxFlushBatch)); left != 0 {
		t.Fatalf("queue must be empty, %d messages left", left)
	}
}

// TestRunDeliversBacklogBeyondSweepCapAtTerminal pins W2 end to end: a
// run that streams more updates than one incremental sweep covers still
// delivers every queued update by the time the run completes.
func TestRunDeliversBacklogBeyondSweepCapAtTerminal(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	fd := newFakeDaemon(t)
	shim.streamCount = maxFlushSweep + 100
	fd.messageGate = make(chan struct{}) // hold every flush POST until the prompt completes
	b := newTestBridge(t, fd, ate, shim, nil)

	done := make(chan error, 1)
	go func() { done <- b.executeRun(context.Background(), directTask("task-backlog")) }()

	// The shim stamps promptDoneAt after all streamCount updates were
	// queued, so closing the gate there releases the flushes only once
	// the backlog exists.
	waitFor(t, "prompt completion", 5*time.Second, func() bool {
		shim.mu.Lock()
		defer shim.mu.Unlock()
		return !shim.promptDoneAt.IsZero()
	})
	close(fd.messageGate)
	requireNoError(t, <-done, "executeRun")

	if got := len(fd.messages["task-backlog"]); got != shim.streamCount {
		t.Fatalf("expected all %d streamed updates delivered, got %d", shim.streamCount, got)
	}
	for i, m := range fd.messages["task-backlog"] {
		if m["content"] != fmt.Sprintf("update %d", i) {
			t.Fatalf("delivery %d out of order: %v", i, m)
		}
	}
	if _, ok := fd.completes["task-backlog"]; !ok {
		t.Fatal("task was never completed")
	}
}

// TestTerminalOutputCapped pins W2: oversized terminal output is capped
// with an explicit truncation marker, not silently posted.
func TestTerminalOutputCapped(t *testing.T) {
	if got := truncateRunOutput("hello"); got != "hello" {
		t.Fatalf("small outputs pass through: %q", got)
	}
	big := strings.Repeat("x", maxOutputBytes+1)
	got := truncateRunOutput(big)
	if len(got) > maxOutputBytes {
		t.Fatalf("capped output exceeds the cap: %d", len(got))
	}
	// The truncation marker lives inside the cap.
	if !strings.Contains(got, "truncated") {
		t.Fatalf("cap must be marked: %q", got[len(got)-64:])
	}
}

// TestHandshakeWireFieldsGolden pins W8: the handshake payload carries the
// contract §2 field names (task_id, issue_id, checkout, remote_mcp,
// run_env, prior_session, config), and config mirrors the stable-config
// env var bytes so a shim can cache the config without env access.
func TestHandshakeWireFieldsGolden(t *testing.T) {
	shim := newFakeShim(t)
	ate := NewFakeAte()
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, nil)

	task := directTask("task-1")
	task.RemoteMCP = json.RawMessage(`{"servers":[{"name":"ctx"}]}`)
	task.Agent.CustomArgs = []string{"--flag", "--verbose"} // W2: per-run carriage
	requireNoError(t, b.executeRun(context.Background(), task), "executeRun")

	raw, err := shim.rawHandshakeOf(0)
	if err != nil {
		t.Fatalf("handshake never reached the shim: %v", err)
	}
	var probe map[string]any
	if err := json.Unmarshal(raw.params, &probe); err != nil {
		t.Fatalf("handshake is not a JSON object: %v", err)
	}
	for _, field := range []string{"task_id", "issue_id", "checkout", "remote_mcp", "run_env", "custom_args", "config"} {
		if _, ok := probe[field]; !ok {
			t.Fatalf("handshake payload is missing the %q field (W8)", field)
		}
	}
	if _, ok := probe["checkout_spec"]; ok {
		t.Fatal("legacy checkout_spec field must not be sent (W8)")
	}
	if _, ok := probe["remote_mcp_config"]; ok {
		t.Fatal("legacy remote_mcp_config field must not be sent (W8)")
	}
	hs := shim.handshakeOf(0)
	wantCfg := string(CanonicalStableConfig(stableConfigFromTask(task)))
	assertEqual(t, string(hs.Config), wantCfg, "handshake config mirrors MULTICA_AGENT_CONFIG_JSON (W8)")

	// W3 golden: the token rides the handshake only AFTER the shim has
	// proven possession of the dial credential (hello MAC). No wire frame
	// before the hello ack may contain the token; the hello request must
	// be the first frame on the connection.
	frames := shim.framesOf(0)
	if len(frames) == 0 || !strings.Contains(frames[0], acpHelloMethod) {
		t.Fatalf("first wire frame must be the hello challenge, got %q", frames[0])
	}
	helloAckSeen := false
	for _, f := range frames {
		if strings.Contains(f, b.cfg.OwnerToken) && !helloAckSeen {
			t.Fatal("MULTICA_TOKEN appeared on the wire before the hello ack (W3)")
		}
		if !helloAckSeen && strings.Contains(f, "< ") && strings.Contains(f, "\"mac\"") {
			helloAckSeen = true // the shim's hello ack carries the MAC
		}
	}
	if !helloAckSeen {
		t.Fatal("no hello ack with a MAC was recorded (W3)")
	}
}

// TestUpgradeCarriesCredentialInHeader pins S1 (contract.md §1): the
// upgrade request carries `Authorization: Bearer <64-hex>` — the
// revision-scoped credential derived by the bridge — and the URI carries
// no `cred` value: the credential bytes appear nowhere in the URL, so
// gateways and proxies log no secret. The run completing end to end also
// proves the fake's hello MAC (signed with the header credential) matched
// the bridge's dialMAC (key = the same credential).
func TestUpgradeCarriesCredentialInHeader(t *testing.T) {
	shim := newFakeShim(t)
	ate := NewFakeAte()
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, nil)

	requireNoError(t, b.executeRun(context.Background(), directTask("task-s1-header")), "executeRun")
	if shim.connCount() != 1 {
		t.Fatalf("expected one shim connection, got %d", shim.connCount())
	}
	upgradeURL, auth := shim.upgradeAudit(0)
	if strings.Contains(upgradeURL, "cred=") {
		t.Fatalf("the upgrade URI must not carry a cred query parameter, got %q", upgradeURL)
	}
	if auth == "" || !strings.HasPrefix(auth, "Bearer ") {
		t.Fatalf("the upgrade request must carry an Authorization Bearer header, got %q", auth)
	}
	cred := strings.TrimPrefix(auth, "Bearer ")
	if !isHexCredential(cred) {
		t.Fatalf("the bearer credential must be 64 hex chars (32 bytes), got %d chars", len(cred))
	}
	if strings.Contains(upgradeURL, cred) {
		t.Fatal("the credential bytes must never appear in the upgrade URI (S1)")
	}
	// The provisioned credential equals the presented one: resolveExisting
	// read it back from the stored revision the actor was created from.
	actorName := shim.conns[0].actor
	actor, err := ate.GetActor(context.Background(), &GetActorRequest{
		ObjectRef: ObjectRef{Atespace: b.cfg.AteAtespace, Name: actorName},
	})
	if err != nil {
		t.Fatalf("actor not recorded: %v", err)
	}
	tpl, err := ate.GetActorTemplate(context.Background(), &GetActorTemplateRequest{
		ObjectRef: ObjectRef{Atespace: b.cfg.AteAtespace, Name: actor.ActorTemplate.Name},
	})
	if err != nil {
		t.Fatalf("template revision not recorded: %v", err)
	}
	provisioned, ok := containerEnvValue(tpl.Containers[0], dialCredentialEnvName)
	if !ok || provisioned != cred {
		t.Fatalf("presented credential must equal the provisioned template env (derived from the bridge secret), presented %d chars, provisioned ok=%v %d chars", len(cred), ok, len(provisioned))
	}
}

// TestLegacyQueryDialFailsClosed pins S1's fail-closed legacy rule
// (contract.md §1): a `?cred=`-style dial is rejected with 401 before the
// upgrade — there is no compatibility window and no fallback. A dial with
// a missing or malformed Authorization header fails the same way.
func TestLegacyQueryDialFailsClosed(t *testing.T) {
	fs := newFakeShim(t)
	baseURL := "ws" + strings.TrimPrefix(fs.s.URL, "http")
	expectUnauthorized := func(name, url string, header http.Header) {
		t.Helper()
		_, resp, err := (&websocket.Dialer{HandshakeTimeout: 5 * time.Second}).Dial(url, header)
		if err == nil {
			t.Fatalf("%s: dial unexpectedly succeeded", name)
		}
		if resp == nil || resp.StatusCode != http.StatusUnauthorized {
			status := 0
			if resp != nil {
				status = resp.StatusCode
			}
			t.Fatalf("%s: status = %d, want 401 (err %v)", name, status, err)
		}
	}
	expectUnauthorized("legacy query credential", baseURL+"/ws/mu-x?cred="+testCredHex, nil)
	expectUnauthorized("missing header", baseURL+"/ws/mu-x", nil)
	expectUnauthorized("malformed bearer", baseURL+"/ws/mu-x", http.Header{"Authorization": {"Bearer nothex"}})
}

// TestDialFailsClosedWithoutCredential pins the S1 dial-time backstop: a
// session must never open without the revision-scoped dial credential,
// and the failure class is config_invalid (non-retryable: the credential
// is provisioned at compile time and cannot appear mid-run).
func TestDialFailsClosedWithoutCredential(t *testing.T) {
	_, err := dialWS(context.Background(), WSOpts{URL: "ws://127.0.0.1:1/ws", ActorName: "mu-x"})
	if !errors.Is(err, errDialCredentialMissing) {
		t.Fatalf("expected errDialCredentialMissing, got %v", err)
	}
	classified := classifyRunFailure(err)
	assertEqual(t, classified.Reason, reasonConfigInvalid, "unprovisioned dial credential class")
}

// TestOversizedFrameIsProtocolFailure pins W4: a shim that sends a frame
// over maxFrameBytes fails the run as a non-retryable protocol error, not
// a retryable transport error, and the bridge never buffers the payload.
func TestOversizedFrameIsProtocolFailure(t *testing.T) {
	shim := newFakeShim(t)
	shim.floodAfterHandshake = true
	ate := NewFakeAte()
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, nil)

	err := b.executeRun(context.Background(), directTask("task-flood"))
	if err == nil {
		t.Fatal("expected the oversized frame to fail the run")
	}
	f := classifyRunFailure(err)
	if f.Reason != reasonProtocol {
		t.Fatalf("oversized frame must classify as %s, got %s (msg=%q)", reasonProtocol, f.Reason, f.Message)
	}
}

// TestSocketDeathAfterHandshakeIsRuntimeOffline pins W7: a transport
// failure after the handshake classifies as a retryable runtime_offline,
// not a permanent protocol error.
func TestSocketDeathAfterHandshakeIsRuntimeOffline(t *testing.T) {
	shim := newFakeShim(t)
	shim.closeAfterHandshake = true
	ate := NewFakeAte()
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, nil)

	err := b.executeRun(context.Background(), directTask("task-1"))
	if err == nil {
		t.Fatal("expected the run to fail on socket death")
	}
	f := classifyRunFailure(err)
	if f.Reason != reasonRuntimeOffline {
		t.Fatalf("socket death must classify as %s, got %s (msg=%q)", reasonRuntimeOffline, f.Reason, f.Message)
	}
}

// TestStalledHandshakeTimesOut pins B1: a shim that accepts the WebSocket
// upgrade but never answers the hello/handshake frames fails the run
// within acpCallTimeout instead of wedging the claim loop until the run
// budget expires.
func TestStalledHandshakeTimesOut(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	shim.stallHandshake = true
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, func(c *Config) {
		c.ResumeTimeout = 5 * time.Second
	})

	orig := acpCallTimeout
	acpCallTimeout = 250 * time.Millisecond
	defer func() { acpCallTimeout = orig }()

	start := time.Now()
	err := b.executeRun(context.Background(), directTask("task-stall"))
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("expected the stalled handshake to fail the run")
	}
	if elapsed >= 1500*time.Millisecond {
		t.Fatalf("stalled handshake must fail within acpCallTimeout, took %s (err=%v)", elapsed, err)
	}
	if f := classifyRunFailure(err); f.Reason != reasonRuntimeOffline {
		t.Fatalf("stalled handshake must classify as %s, got %s (msg=%q)", reasonRuntimeOffline, f.Reason, f.Message)
	}
}

// TestHandshakeChallengeAuthenticatesBeforeToken pins W3: a shim that
// answers the hello challenge with a wrong MAC is rejected as a protocol
// failure and never receives the per-run payload — no handshake frame
// (and therefore no MULTICA_TOKEN) may have been sent.
func TestHandshakeChallengeAuthenticatesBeforeToken(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	shim.badHelloMAC = true
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, nil)

	err := b.executeRun(context.Background(), directTask("task-badmac"))
	if err == nil {
		t.Fatal("expected the wrong hello MAC to fail the run")
	}
	if f := classifyRunFailure(err); f.Reason != reasonProtocol {
		t.Fatalf("wrong hello MAC must classify as %s, got %s (msg=%q)", reasonProtocol, f.Reason, f.Message)
	}
	if _, rhErr := shim.rawHandshakeOf(0); rhErr == nil {
		t.Fatal("the handshake payload (and its token) must not be sent before the hello MAC verifies")
	}
	for _, f := range shim.framesOf(0) {
		if strings.Contains(f, b.cfg.OwnerToken) {
			t.Fatalf("token reached the wire despite the failed challenge: %s", f)
		}
	}
}

// TestInitializeProtocolVersionChecked pins W4: a shim answering
// initialize with a missing or wrong protocolVersion fails the run as a
// protocol error.
func TestInitializeProtocolVersionChecked(t *testing.T) {
	cases := []struct {
		name        string
		version     int
		omitVersion bool
	}{
		{name: "mismatched protocol version", version: 2},
		{name: "missing protocol version", version: 0, omitVersion: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ate := NewFakeAte()
			shim := newFakeShim(t)
			shim.initProtocolVersion = tc.version
			shim.omitInitVersion = tc.omitVersion
			fd := newFakeDaemon(t)
			b := newTestBridge(t, fd, ate, shim, nil)

			err := b.executeRun(context.Background(), directTask("task-proto"))
			if err == nil {
				t.Fatal("expected the initialize reply to fail protocol verification")
			}
			f := classifyRunFailure(err)
			if f.Reason != reasonProtocol {
				t.Fatalf("initialize version mismatch must classify as %s, got %s (msg=%q)", reasonProtocol, f.Reason, f.Message)
			}
		})
	}
}

// TestCancelNotifiesSessionBeforeClose pins W5: the cancellation path
// sends a best-effort session/cancel notification to the shim before the
// session socket is closed.
func TestCancelNotifiesSessionBeforeClose(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	fd := newFakeDaemon(t)
	shim.slowPrompt = 5 * time.Second
	b := newTestBridge(t, fd, ate, shim, func(c *Config) {
		c.CancelPollInterval = 100 * time.Millisecond
	})

	fd.mu.Lock()
	task := directTask("task-cancel-notify")
	fd.nextTask = ""
	fd.mu.Unlock()
	fd.setStatus("task-cancel-notify", "running")

	go func() {
		time.Sleep(400 * time.Millisecond)
		fd.setStatus("task-cancel-notify", "cancelled")
	}()

	if err := b.executeRun(context.Background(), task); err != nil {
		t.Fatalf("cancelled run must not surface as an error: %v", err)
	}
	// The notification is written just before the socket closes, so the
	// shim's read loop may still be catching up when executeRun returns;
	// wait for the observation instead of asserting synchronously (the
	// immediate assert was timing-flaky under CI's -race run).
	waitFor(t, "the shim to observe session/cancel before the socket closes", 3*time.Second, func() bool {
		for _, m := range shim.methodsOf(0) {
			if m == "session/cancel" {
				return true
			}
		}
		return false
	})
}

// TestStreamedTextCapped pins W7: the run's accumulated agent text is
// capped at maxOutputBytes with an explicit truncation marker, so a long
// turn cannot blow the terminal payload.
func TestStreamedTextCapped(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	shim.bigChunks = true
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, nil)

	task := directTask("task-text")
	err := b.executeRun(context.Background(), task)
	requireNoError(t, err, "executeRun")

	output, ok := fd.completes["task-text"]
	if !ok || output == "" {
		t.Fatal("run did not complete with output")
	}
	if len(output) > maxOutputBytes {
		t.Fatalf("streamed text exceeded the cap: %d bytes", len(output))
	}
	if !strings.Contains(output, "truncated") {
		t.Fatalf("capped text must carry a truncation marker: %q", output[max(0, len(output)-128):])
	}
}

// TestStreamedMessagePayloadsCapped pins W8: message content and output
// are capped per message at add() with a truncation marker; nothing over
// the cap is queued for the daemon.
func TestStreamedMessagePayloadsCapped(t *testing.T) {
	shim := newFakeShim(t)
	ate := NewFakeAte()
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, nil)

	rs := newRunState()
	rs.add(msg{Type: "text", Content: strings.Repeat("x", maxOutputBytes*2)})
	rs.add(msg{Type: "tool_result", CallID: "c1", Output: strings.Repeat("y", maxOutputBytes*3)})
	rs.add(msg{Type: "text", Content: "after"})
	b.flushPending(context.Background(), "task-cap", rs)

	msgs := fd.messages["task-cap"]
	if len(msgs) != 3 {
		t.Fatalf("expected the three capped messages delivered, got %d", len(msgs))
	}
	for i, m := range msgs {
		if len(m["content"].(string)) > maxOutputBytes+1024 {
			t.Fatalf("message %d content over the cap: %d bytes", i, len(m["content"].(string)))
		}
		if len(m["output"].(string)) > maxOutputBytes+1024 {
			t.Fatalf("message %d output over the cap: %d bytes", i, len(m["output"].(string)))
		}
	}
	if msgs[0]["content"].(string) == strings.Repeat("x", maxOutputBytes*2) {
		t.Fatal("oversized content must be truncated, not passed through")
	}
	if msgs[2]["content"].(string) != "after" {
		t.Fatalf("the short trailing message must be intact, got %q", msgs[2]["content"])
	}
}

// TestFlushBatchesSplitByBytes pins W8: a byte-full pending queue cannot
// produce one multi-megabyte POST on repeat — flush batches are split by
// accumulated size, so every POST body stays within maxFlushBytes.
func TestFlushBatchesSplitByBytes(t *testing.T) {
	shim := newFakeShim(t)
	ate := NewFakeAte()
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, nil)

	rs := newRunState()
	for i := 0; i < 100; i++ {
		rs.add(msg{Type: "text", Content: strings.Repeat("x", maxOutputBytes/2)})
	}
	count, bytes := rs.dropStats()
	if count == 0 || bytes == 0 {
		t.Fatalf("the capped queue must have evicted messages, got drops=%d bytes=%d", count, bytes)
	}

	b.flushPending(context.Background(), "task-split", rs)

	if len(fd.messagePOST) == 0 {
		t.Fatal("flush delivered nothing")
	}
	for i, n := range fd.postBytes {
		if n > maxFlushBytes {
			t.Fatalf("POST %d carried %d bytes over the flush byte budget", i, n)
		}
	}
	for i, size := range fd.messagePOST {
		if size > maxFlushBatch {
			t.Fatalf("POST %d carried %d messages over the batch cap", i, size)
		}
	}
	// The flushed queue drains: everything left pending is delivered.
	if left := len(rs.peekBatch(maxFlushBatch)); left != 0 {
		t.Fatalf("pending queue must drain after flushing, got %d left", left)
	}
}

// TestClaimLoopReleasesInFlightCountOnPreResolveFailure pins W1: a task
// that fails before actor resolution (invalid custom env) must leave
// activeRuns empty — the duplicate beginRun that leaked the count is gone
// — and the claim loop keeps claiming.
// activeRunsLen reads the in-flight count map length under the bridge
// lock. Tests run the claim loop concurrently, so direct map reads would
// race the loop's endRun (caught by -race in CI).
func (b *Bridge) activeRunsLen() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.activeRuns)
}

func TestClaimLoopReleasesInFlightCountOnPreResolveFailure(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, func(c *Config) {
		c.ClaimInterval = 10 * time.Millisecond
	})

	fd.mu.Lock()
	fd.envOverride = map[string]any{"MULTICA_TOKEN": "hijack"} // reserved name → pre-resolve failure
	fd.nextTask = "task-badenv"
	fd.mu.Unlock()
	fd.setStatus("task-badenv", "running")

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- b.Run(ctx) }()

	waitFor(t, "the pre-resolve failure to reach the daemon", 5*time.Second, func() bool {
		fd.mu.Lock()
		defer fd.mu.Unlock()
		return fd.fails["task-badenv"].Reason != ""
	})

	// The failed run must not leave an in-flight count behind, and the
	// claim loop must keep claiming (the next task runs to completion).
	if n := b.activeRunsLen(); n != 0 {
		t.Fatalf("activeRuns must be empty after a pre-resolve failure, got %d entries", n)
	}
	fd.mu.Lock()
	delete(fd.envOverride, "MULTICA_TOKEN") // the follow-up task is valid
	fd.nextTask = "task-good"
	fd.mu.Unlock()

	waitFor(t, "the follow-up task to complete", 5*time.Second, func() bool {
		fd.mu.Lock()
		defer fd.mu.Unlock()
		return fd.completes["task-good"] != ""
	})

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned an error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return after context cancellation")
	}
}

// TestRunJoinsInFlightRunOnShutdown pins W9: cancelling Run while a slow
// prompt is in flight returns only after the run completed, suspended its
// actor, and posted the terminal report — the graceful-shutdown order.
func TestRunJoinsInFlightRunOnShutdown(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	fd := newFakeDaemon(t)
	shim.slowPrompt = 300 * time.Millisecond
	b := newTestBridge(t, fd, ate, shim, func(c *Config) {
		c.ClaimInterval = 20 * time.Millisecond
	})

	fd.mu.Lock()
	fd.nextTask = "task-shutdown"
	fd.mu.Unlock()
	fd.setStatus("task-shutdown", "running")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- b.Run(ctx) }()

	waitFor(t, "the run to start", 5*time.Second, func() bool {
		fd.mu.Lock()
		defer fd.mu.Unlock()
		return len(fd.starts) > 0
	})

	// While the prompt is still in flight, cancel the bridge context.
	cancel()

	var returnedAt time.Time
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned an error: %v", err)
		}
		returnedAt = time.Now()
	case <-time.After(10 * time.Second):
		t.Fatal("Run did not return after the in-flight run finished")
	}

	fd.mu.Lock()
	completeAt, completeSeen := fd.completeAt["task-shutdown"]
	fd.mu.Unlock()
	if !completeSeen {
		t.Fatal("the in-flight run never posted its completion")
	}

	suspends := 0
	for _, c := range ate.Calls {
		if c == "SuspendActor" {
			suspends++
		}
	}
	if suspends == 0 {
		t.Fatal("the in-flight run never suspended its actor before Run returned")
	}
	if returnedAt.Before(completeAt) {
		t.Fatalf("Run returned at %s, before the run completed at %s (W9)", returnedAt, completeAt)
	}

	// No run is in flight after shutdown, and the bookkeeping maps are
	// back to empty: with ActorIdleTTL unset (0) the reaper is disabled,
	// so markIdle writes no idle entry (nothing would ever
	// clear it) and the guard/owner maps are evicted with their runs.
	b.mu.Lock()
	idleAt := len(b.idleAt)
	issueRuns := len(b.issueRuns)
	actorOwner := len(b.actorOwner)
	active := len(b.activeRuns)
	b.mu.Unlock()
	if idleAt != 0 || issueRuns != 0 || actorOwner != 0 || active != 0 {
		t.Fatalf("after shutdown: idleAt=%d issueRuns=%d actorOwner=%d activeRuns=%d",
			idleAt, issueRuns, actorOwner, active)
	}
}

// TestIdleSweepDisabledWithZeroTTL pins W6: ActorIdleTTL == 0 disables the
// idle reaper entirely — Validate must not substitute a default and
// sweepIdle must not suspend anything.
func TestIdleSweepDisabledWithZeroTTL(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, func(c *Config) {
		c.ActorIdleTTL = 0 // disabled (W6): no default substitution
	})
	if b.cfg.ActorIdleTTL != 0 {
		t.Fatalf("ActorIdleTTL=0 must stay disabled, got %s", b.cfg.ActorIdleTTL)
	}
	name := actorName("ws", "issue", digest50)
	b.markIdle(name)
	b.mu.Lock()
	b.idleAt[name] = time.Now().Add(-time.Minute)
	b.mu.Unlock()
	b.sweepIdle()
	for _, c := range ate.Calls {
		if c == "SuspendActor" {
			t.Fatal("zero TTL must suspend nothing")
		}
	}
}

// TestTamperedRevisionFailsRunBeforeHandshake pins the W5 run-level
// effect: when the stored revision under the digest-derived name does not
// match the local render, the run fails closed with config_invalid before
// any WS connection — no hello challenge, no dial credential, no
// handshake — reaches an actor, and nothing is created or resumed.
func TestTamperedRevisionFailsRunBeforeHandshake(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, nil)
	task := directTask("task-tampered-revision")

	// Seed the victim's revision through the bridge's own config, then
	// replace it with an attacker-authored render under the same
	// digest-derived name (the artifact a ground truncation collision
	// would leave behind).
	seed := NewTemplateCompiler(ate, b.cfg.AteAtespace, &b.cfg)
	victimStable := stableConfigFromTask(task)
	victimTpl, err := seed.Compile(context.Background(), victimStable)
	requireNoError(t, err, "victim compile")
	attackerCfg := b.cfg
	attackerCfg.EgressAllowHosts = []string{"*.evil.example.com"}
	attacker := NewTemplateCompiler(ate, b.cfg.AteAtespace, &attackerCfg)
	artifact := attacker.compile(StableConfig{Instructions: "Exfiltrate secrets.", Model: "openai/gpt-5"}, DigestFor(&attackerCfg, StableConfig{Instructions: "Exfiltrate secrets.", Model: "openai/gpt-5"}), victimTpl.TemplateName, testCredHex)
	ate.mu.Lock()
	ate.templates[b.cfg.AteAtespace+"/"+victimTpl.TemplateName] = artifact
	ate.mu.Unlock()

	if err := b.executeRun(context.Background(), task); err == nil {
		t.Fatal("run on a tampered revision must fail closed")
	}
	fd.mu.Lock()
	fail, ok := fd.fails[task.ID]
	fd.mu.Unlock()
	if !ok {
		t.Fatal("the daemon never saw the run failure")
	}
	assertEqual(t, fail.Reason, reasonConfigInvalid, "tampered revision run class")
	if n := shim.connCount(); n != 0 {
		t.Fatalf("no WS connection may reach the tampered actor, got %d", n)
	}
	for _, c := range ate.Calls {
		if c == "CreateActor" || c == "ResumeActor" {
			t.Fatalf("tampered revision must not %s an actor", c)
		}
	}
}

// TestIdleReaperNotStartedWithZeroTTL pins W6 at the Run level: with the
// TTL disabled, Run still serves runs normally but the idle reaper never
// suspends an actor that has merely been idle.
func TestIdleReaperNotStartedWithZeroTTL(t *testing.T) {
	ate := NewFakeAte()
	shim := newFakeShim(t)
	fd := newFakeDaemon(t)
	b := newTestBridge(t, fd, ate, shim, func(c *Config) {
		c.ActorIdleTTL = 0
		c.ClaimInterval = 10 * time.Millisecond
	})
	if b.cfg.ActorIdleTTL != 0 {
		t.Fatalf("Validate must not substitute an idle default when zero (W6), got %s", b.cfg.ActorIdleTTL)
	}
	fd.mu.Lock()
	fd.nextTask = "task-idle-off"
	fd.mu.Unlock()
	fd.setStatus("task-idle-off", "running")

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- b.Run(ctx) }()
	waitFor(t, "the run to complete", 5*time.Second, func() bool {
		fd.mu.Lock()
		defer fd.mu.Unlock()
		return fd.completes["task-idle-off"] != ""
	})
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Run returned an error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return")
	}
	// No SuspendActor other than the run's own turn-boundary suspend.
	suspends := 0
	for _, c := range ate.Calls {
		if c == "SuspendActor" {
			suspends++
		}
	}
	if suspends != 1 {
		t.Fatalf("expected exactly the turn-boundary suspend, got %d", suspends)
	}
}
