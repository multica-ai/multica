package agent

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPiSupplementRequiresConsumption(t *testing.T) {
	for _, order := range []string{"reply-first", "message-first", "unconsumed", "rejected", "cancelled"} {
		t.Run(order, func(t *testing.T) {
			r, w := io.Pipe()
			defer r.Close()
			defer w.Close()
			s := newPiSupplementSession(w)
			if s.ready() {
				t.Fatal("ready before agent_start")
			}
			s.observe([]byte(`{"type":"agent_start"}`))
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			result := make(chan error, 1)
			go func() { result <- s.send(ctx, "change course") }()
			line, err := bufio.NewReader(r).ReadBytes('\n')
			if err != nil {
				t.Fatal(err)
			}
			var cmd map[string]string
			if err := json.Unmarshal(line, &cmd); err != nil || cmd["type"] != "steer" || cmd["message"] != "change course" {
				t.Fatalf("command=%s err=%v", line, err)
			}
			reply := []byte(`{"type":"response","id":"steer-1","command":"steer","success":true,"data":{"disposition":"queued"}}`)
			consumed := []byte(`{"type":"message_start","message":{"role":"user","content":[{"type":"text","text":"change course"}]}}`)
			switch order {
			case "reply-first":
				s.observe(reply)
				select {
				case err := <-result:
					t.Fatalf("queue acknowledged as delivery: %v", err)
				default:
				}
				s.observe(consumed)
			case "message-first":
				s.observe(consumed)
				s.observe(reply)
			case "unconsumed":
				s.observe(reply)
				s.stop()
			case "rejected":
				s.observe([]byte(`{"type":"response","id":"steer-1","command":"steer","success":false,"error":"rejected"}`))
			case "cancelled":
				cancel()
			}
			select {
			case err := <-result:
				if errors.Is(err, ErrSupplementTurnMissed) {
					t.Fatalf("%s is not a confirmed miss", order)
				}
				wantSuccess := order == "reply-first" || order == "message-first"
				if (err == nil) != wantSuccess {
					t.Fatalf("result=%v wantSuccess=%v", err, wantSuccess)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("steering blocked")
			}
			s.stop()
			if s.ready() {
				t.Fatal("ready after stop")
			}
			if err := s.send(ctx, "late"); !errors.Is(err, ErrSupplementTurnMissed) {
				t.Fatalf("send after stop = %v, want confirmed miss", err)
			}
		})
	}
}

func TestPiSupplementConsumptionWinsLateReply(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	s := newPiSupplementSession(w)
	s.observe([]byte(`{"type":"agent_start"}`))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- s.send(ctx, "change course") }()
	if _, err := bufio.NewReader(r).ReadBytes('\n'); err != nil {
		t.Fatal(err)
	}
	s.observe([]byte(`{"type":"message_start","message":{"role":"user","content":[{"type":"text","text":"change course"}]}}`))
	s.stop()
	if err := <-result; err != nil {
		t.Fatalf("consumed steering reported as failed: %v", err)
	}
}

func TestPiHandledPromptDoesNotCloseActiveRun(t *testing.T) {
	s := newPiSupplementSession(nil)
	s.observe([]byte(`{"type":"agent_start"}`))
	s.observe([]byte(`{"type":"response","id":"initial-prompt","command":"prompt","success":true,"data":{"disposition":"handled"}}`))
	if s.isSettled() || !s.ready() {
		t.Fatal("handled prompt closed an independent active run")
	}
	s.observe([]byte(`{"type":"agent_settled"}`))
	if !s.isSettled() || s.ready() {
		t.Fatal("settlement not observed")
	}
}

func TestPiSupplementTransformedMessageStartAfterQueued(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	s := newPiSupplementSession(w)
	s.observe([]byte(`{"type":"agent_start"}`))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- s.send(ctx, "change course") }()
	line, err := bufio.NewReader(r).ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	var cmd map[string]string
	if err := json.Unmarshal(line, &cmd); err != nil || cmd["type"] != "steer" || cmd["message"] != "change course" {
		t.Fatalf("command=%s err=%v", line, err)
	}
	// Pi queues the input-handler result and announces it before replying.
	transformedText := "change course\nAdditional context from transform"
	s.observe([]byte(`{"type":"queue_update","steering":["change course\nAdditional context from transform"],"followUp":[]}`))
	// queued alone must not complete delivery
	s.observe([]byte(`{"type":"response","id":"steer-1","command":"steer","success":true,"data":{"disposition":"queued"}}`))
	select {
	case err := <-result:
		t.Fatalf("queue acknowledged as delivery: %v", err)
	default:
	}
	s.observe([]byte(`{"type":"queue_update","steering":[],"followUp":[]}`))
	transformed, _ := json.Marshal(map[string]any{"type": "message_start", "message": map[string]any{"role": "user", "content": []map[string]string{{"type": "text", "text": transformedText}}}})
	s.observe(transformed)
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("transformed message_start after queued should deliver: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("steering blocked after transformed message_start")
	}
	s.stop()
}

func TestPiSupplementStillQueuedAtSettlement(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	s := newPiSupplementSession(w)
	s.observe([]byte(`{"type":"agent_start"}`))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- s.send(ctx, "change course") }()
	if _, err := bufio.NewReader(r).ReadBytes('\n'); err != nil {
		t.Fatal(err)
	}
	s.observe(piTestQueue(t, "transformed guidance"))
	s.observe([]byte(piTestQueuedReply))
	select {
	case err := <-result:
		t.Fatalf("queue alone must not deliver: %v", err)
	default:
	}
	// Run settles / ends with no user message_start — still not consumed.
	s.observe([]byte(`{"type":"agent_settled"}`))
	s.stop()
	select {
	case err := <-result:
		if !errors.Is(err, ErrSupplementTurnMissed) {
			t.Fatalf("settled with queued steer: %v, want confirmed miss", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("steering blocked")
	}
}

func TestPiSupplementSettlementNeedsUnambiguousMiss(t *testing.T) {
	for _, tc := range []string{"aborted", "no reply", "no snapshot", "dequeued", "consumed"} {
		t.Run(tc, func(t *testing.T) {
			r, w := io.Pipe()
			s := newPiSupplementSession(w)
			s.observe([]byte(`{"type":"agent_start"}`))
			result := startPiTestSteer(t, s, w, r, "change course")
			if tc != "no snapshot" {
				s.observe(piTestQueue(t, "change course"))
			}
			if tc != "no reply" {
				s.observe([]byte(piTestQueuedReply))
			}
			if tc == "dequeued" {
				s.observe(piTestQueue(t))
			}
			if tc == "consumed" {
				s.observe(piTestUserMessage(t, "change course"))
			}
			s.observe(fmt.Appendf(nil, `{"type":"agent_settled","aborted":%t}`, tc == "aborted"))
			s.stop()
			err := <-result
			if errors.Is(err, ErrSupplementTurnMissed) || (err == nil) != (tc == "consumed") {
				t.Fatalf("unexpected result: %v", err)
			}
		})
	}
}

func TestPiSupplementHandledDispositionDelivers(t *testing.T) {
	r, w := io.Pipe()
	defer r.Close()
	defer w.Close()
	s := newPiSupplementSession(w)
	s.observe([]byte(`{"type":"agent_start"}`))
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- s.send(ctx, "change course") }()
	if _, err := bufio.NewReader(r).ReadBytes('\n'); err != nil {
		t.Fatal(err)
	}
	s.observe([]byte(`{"type":"response","id":"steer-1","command":"steer","success":true,"data":{"disposition":"handled"}}`))
	select {
	case err := <-result:
		if err != nil {
			t.Fatalf("handled disposition should deliver: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("steering blocked")
	}
	s.stop()
}

// startPiTestSteer starts one steer on an active session and returns once the
// command reached stdin, so tests can feed Pi events in any order.
func startPiTestSteer(t *testing.T, s *piSupplementSession, w io.Closer, r *io.PipeReader, text string) <-chan error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	t.Cleanup(cancel)
	t.Cleanup(func() { r.Close(); w.Close() })
	result := make(chan error, 1)
	go func() { result <- s.send(ctx, text) }()
	if _, err := bufio.NewReader(r).ReadBytes('\n'); err != nil {
		t.Fatal(err)
	}
	return result
}

func piTestUserMessage(t *testing.T, text string) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"type": "message_start", "message": map[string]any{"role": "user", "content": []map[string]string{{"type": "text", "text": text}}}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func piTestQueue(t *testing.T, steering ...string) []byte {
	t.Helper()
	if steering == nil {
		steering = []string{}
	}
	raw, err := json.Marshal(map[string]any{"type": "queue_update", "steering": steering, "followUp": []string{}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

const piTestQueuedReply = `{"type":"response","id":"steer-1","command":"steer","success":true,"data":{"disposition":"queued"}}`

func requirePiSteerPending(t *testing.T, result <-chan error) {
	t.Helper()
	select {
	case err := <-result:
		t.Fatalf("steer resolved without its own consumption: %v", err)
	default:
	}
}

func requirePiSteerResult(t *testing.T, result <-chan error, wantSuccess bool) {
	t.Helper()
	select {
	case err := <-result:
		if (err == nil) != wantSuccess {
			t.Fatalf("result=%v wantSuccess=%v", err, wantSuccess)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("steering blocked")
	}
}

// Review finding: the initial prompt (or any other user message) after the
// queued reply is not a receipt for this steer.
func TestPiSupplementUnrelatedUserMessageIsNotReceipt(t *testing.T) {
	r, w := io.Pipe()
	s := newPiSupplementSession(w)
	s.observe([]byte(`{"type":"agent_start"}`))
	result := startPiTestSteer(t, s, w, r, "change course")
	s.observe(piTestQueue(t, "change course"))
	s.observe([]byte(piTestQueuedReply))
	s.observe(piTestUserMessage(t, "original prompt, not the pending steer"))
	requirePiSteerPending(t, result)
	s.stop()
	requirePiSteerResult(t, result, false)
}

// Review finding: a transformed consumption that arrives before the queued
// reply must still be correlated once the reply arrives.
func TestPiSupplementTransformedConsumptionBeforeReply(t *testing.T) {
	r, w := io.Pipe()
	s := newPiSupplementSession(w)
	s.observe([]byte(`{"type":"agent_start"}`))
	result := startPiTestSteer(t, s, w, r, "change course")
	s.observe(piTestQueue(t, "rewritten guidance"))
	s.observe(piTestQueue(t))
	s.observe(piTestUserMessage(t, "rewritten guidance"))
	requirePiSteerPending(t, result)
	s.observe([]byte(piTestQueuedReply))
	requirePiSteerResult(t, result, true)
}

// Without the reply, a transformed entry cannot be attributed: the steer may
// still be inside its input handler while an extension's entry is consumed.
// Fail closed rather than report unproven delivery.
func TestPiSupplementTransformedConsumptionWithoutReplyFailsClosed(t *testing.T) {
	r, w := io.Pipe()
	s := newPiSupplementSession(w)
	s.observe([]byte(`{"type":"agent_start"}`))
	result := startPiTestSteer(t, s, w, r, "change course")
	s.observe(piTestQueue(t, "rewritten guidance"))
	s.observe(piTestUserMessage(t, "rewritten guidance"))
	s.stop()
	requirePiSteerResult(t, result, false)
}

// An extension can inject its own steering while the input handler for this
// steer runs. Pi queues this steer last, right before replying; consuming the
// injected entry does not deliver this steer.
func TestPiSupplementExtensionInjectedSteerIsNotReceipt(t *testing.T) {
	for _, consumeOwn := range []bool{false, true} {
		t.Run(map[bool]string{false: "own-unconsumed", true: "own-consumed"}[consumeOwn], func(t *testing.T) {
			r, w := io.Pipe()
			s := newPiSupplementSession(w)
			s.observe([]byte(`{"type":"agent_start"}`))
			result := startPiTestSteer(t, s, w, r, "change course")
			s.observe(piTestQueue(t, "UNRELATED_EXTENSION_INPUT"))
			s.observe(piTestQueue(t, "UNRELATED_EXTENSION_INPUT", "change course\nTransformed."))
			s.observe([]byte(piTestQueuedReply))
			s.observe(piTestQueue(t, "change course\nTransformed."))
			s.observe(piTestUserMessage(t, "UNRELATED_EXTENSION_INPUT"))
			requirePiSteerPending(t, result)
			if consumeOwn {
				s.observe(piTestQueue(t))
				s.observe(piTestUserMessage(t, "change course\nTransformed."))
			} else {
				s.observe([]byte(`{"type":"agent_settled","aborted":true}`))
				s.stop()
			}
			requirePiSteerResult(t, result, consumeOwn)
		})
	}
}

// Steering queued before this steer was written belongs to someone else, even
// when it is consumed while this steer is pending.
func TestPiSupplementPreexistingQueueEntryIsNotAttributed(t *testing.T) {
	r, w := io.Pipe()
	s := newPiSupplementSession(w)
	s.observe([]byte(`{"type":"agent_start"}`))
	s.observe(piTestQueue(t, "earlier extension steer"))
	result := startPiTestSteer(t, s, w, r, "change course")
	s.observe(piTestQueue(t, "earlier extension steer", "change course"))
	s.observe(piTestUserMessage(t, "earlier extension steer"))
	s.observe([]byte(piTestQueuedReply))
	requirePiSteerPending(t, result)
	s.observe(piTestUserMessage(t, "change course"))
	requirePiSteerResult(t, result, true)
}

func TestPiQueueAdditions(t *testing.T) {
	for _, tc := range []struct {
		prev, next, want []string
	}{
		{nil, []string{"a"}, []string{"a"}},
		{[]string{"a"}, []string{"a", "b"}, []string{"b"}},
		{[]string{"a", "b"}, []string{"b"}, nil},
		{[]string{"a"}, []string{"a", "a"}, []string{"a"}},
		{[]string{"a", "b"}, nil, nil},
	} {
		if got := piQueueAdditions(tc.prev, tc.next); !slices.Equal(got, tc.want) {
			t.Fatalf("piQueueAdditions(%q, %q)=%q want %q", tc.prev, tc.next, got, tc.want)
		}
	}
}

func TestPiUserMessageText(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{
		{`"plain"`, "plain"},
		{`[{"type":"text","text":"a"},{"type":"image","data":"x"},{"type":"text","text":"b"}]`, "ab"},
		{`{"unexpected":true}`, ""},
	} {
		if got := piUserMessageText(json.RawMessage(tc.raw)); got != tc.want {
			t.Fatalf("piUserMessageText(%s)=%q want %q", tc.raw, got, tc.want)
		}
	}
}

// An unchanged copy of this steer is conclusive even before the reply.
func TestPiSupplementExactConsumptionBeforeReplyResolves(t *testing.T) {
	r, w := io.Pipe()
	s := newPiSupplementSession(w)
	s.observe([]byte(`{"type":"agent_start"}`))
	result := startPiTestSteer(t, s, w, r, "change course")
	s.observe(piTestQueue(t, "change course"))
	s.observe(piTestQueue(t))
	s.observe(piTestUserMessage(t, "change course"))
	requirePiSteerResult(t, result, true)
}

// Before the reply, the latest queued entry can still be an extension's.
// Its consumption must not be attributed to this steer.
func TestPiSupplementInjectedConsumptionBeforeOwnQueueIsNotReceipt(t *testing.T) {
	r, w := io.Pipe()
	s := newPiSupplementSession(w)
	s.observe([]byte(`{"type":"agent_start"}`))
	result := startPiTestSteer(t, s, w, r, "change course")
	s.observe(piTestQueue(t, "UNRELATED_EXTENSION_INPUT"))
	s.observe(piTestQueue(t))
	s.observe(piTestUserMessage(t, "UNRELATED_EXTENSION_INPUT"))
	s.observe(piTestQueue(t, "change course\nTransformed."))
	s.observe([]byte(piTestQueuedReply))
	requirePiSteerPending(t, result)
	s.stop()
	requirePiSteerResult(t, result, false)
}

func TestPiSupplementStopOrderHelperProcess(t *testing.T) {
	if os.Getenv("PI_RPC_STOP_ORDER_HELPER") != "1" {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	_ = scanner.Scan()
	fmt.Println(`{"type":"agent_start"}`)
	if os.Getenv("PI_RPC_STOP_ORDER_MODE") == "eof-before-exit" {
		// Wait for the in-flight steer command so the caller is blocked waiting
		// for an ack, then close stdout while keeping the process alive.
		_ = scanner.Scan()
		_ = os.Stdout.Close()
		time.Sleep(2 * time.Second)
	}
	os.Exit(0)
}

// TestPiExecuteRPCStopsSupplementsBeforeResult proves that steering is already
// stopped when a caller receives the terminal Result, even when the Pi process
// exits mid-turn without emitting agent_end or agent_settled.
func TestPiExecuteRPCStopsSupplementsBeforeResult(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	backend, err := New("pi", Config{
		ExecutablePath: executable,
		LaunchPrefix:   []string{"-test.run=^TestPiSupplementStopOrderHelperProcess$", "--"},
		Env:            map[string]string{"PI_RPC_STOP_ORDER_HELPER": "1"},
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}

	// Run a few iterations so the buffered-Result vs deferred-stop race is
	// exercised reliably across schedulers.
	for i := range 10 {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		session, err := backend.Execute(ctx, "initial", ExecOptions{
			Cwd:                  t.TempDir(),
			EnableTaskSupplement: true,
			// Include an MCP server so deferred temp-extension cleanup runs
			// between Result publication and the deferred supplements.stop().
			McpConfig: json.RawMessage(`{"mcpServers":{"stub":{"command":"echo"}}}`),
		})
		if err != nil {
			cancel()
			t.Fatalf("iteration %d: Execute: %v", i, err)
		}

		// Receive Result directly (before waiting for deferred channel closes)
		// to observe the state immediately upon Result publication.
		var result Result
		select {
		case result = <-session.Result:
		case <-ctx.Done():
			cancel()
			t.Fatalf("iteration %d: timed out waiting for result", i)
		}

		ready := session.SupplementReady()
		if result.Status != "failed" || !strings.Contains(result.Error, "before agent_settled") {
			cancel()
			t.Fatalf("iteration %d: result=%+v, want failed before agent_settled", i, result)
		}
		if ready {
			cancel()
			t.Fatalf("iteration %d: SupplementReady() is still true immediately after receiving terminal Result", i)
		}
		if err := session.Supplement(ctx, "late steer"); err == nil {
			cancel()
			t.Fatalf("iteration %d: Supplement() accepted after terminal Result", i)
		}
		for range session.Messages {
		}
		cancel()
	}
}

// TestPiExecuteRPCStopsSupplementsAtStdoutEOF proves that steering stops as
// soon as stdout reaches EOF rather than waiting for process exit, cleanup, or
// Result publication — unblocking an in-flight Supplement call immediately and
// flipping SupplementReady() to false while the process is still shutting down.
func TestPiExecuteRPCStopsSupplementsAtStdoutEOF(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	backend, err := New("pi", Config{
		ExecutablePath: executable,
		LaunchPrefix:   []string{"-test.run=^TestPiSupplementStopOrderHelperProcess$", "--"},
		Env: map[string]string{
			"PI_RPC_STOP_ORDER_HELPER": "1",
			"PI_RPC_STOP_ORDER_MODE":   "eof-before-exit",
		},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	session, err := backend.Execute(ctx, "initial", ExecOptions{
		Cwd:                  t.TempDir(),
		EnableTaskSupplement: true,
	})
	if err != nil {
		t.Fatalf("Execute: %v", err)
	}

	for !session.SupplementReady() {
		select {
		case result := <-session.Result:
			t.Fatalf("ended before ready: %+v", result)
		case <-ctx.Done():
			t.Fatal("timed out waiting for SupplementReady")
		case <-time.After(time.Millisecond):
		}
	}

	// Send a steer; the helper closes stdout upon receiving it and then sleeps
	// for 2s before exiting. The call must unblock well before process exit.
	steerDone := make(chan error, 1)
	go func() {
		steerDone <- session.Supplement(ctx, "late steer")
	}()

	select {
	case err := <-steerDone:
		if err == nil || !strings.Contains(err.Error(), "ended before steering was consumed") {
			t.Fatalf("Supplement() err = %v, want run-ended error", err)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("in-flight Supplement() did not unblock at stdout EOF while process was still exiting")
	}

	if session.SupplementReady() {
		t.Fatal("SupplementReady() is still true after stdout EOF")
	}
	select {
	case result := <-session.Result:
		t.Fatalf("expected process to still be shutting down after stdout EOF, already got Result=%+v", result)
	default:
	}

	// Now let the helper finish exiting and verify terminal cleanup.
	select {
	case result := <-session.Result:
		if result.Status != "failed" || !strings.Contains(result.Error, "before agent_settled") {
			t.Fatalf("result=%+v, want failed before agent_settled", result)
		}
	case <-ctx.Done():
		t.Fatal("timed out waiting for final result")
	}
	for range session.Messages {
	}
}
