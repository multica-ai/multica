package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// MUL-11279: the server sets each run's transcript report interval, and a
// longer interval puts more on each report, so a failed one is retried.

type reportedBatch struct {
	FlushIntervalMs int64             `json:"flush_interval_ms"`
	Messages        []TaskMessageData `json:"messages"`
}

// batchServer records every transcript report and answers the nth (0-based)
// with respond(n).
type batchServer struct {
	mu      sync.Mutex
	batches []reportedBatch
	arrived chan struct{}
}

func newBatchServer(t *testing.T, respond func(n int, w http.ResponseWriter)) (*Daemon, *batchServer) {
	t.Helper()
	s := &batchServer{arrived: make(chan struct{}, 64)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/messages") {
			w.WriteHeader(http.StatusOK)
			return
		}
		var b reportedBatch
		if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
			t.Errorf("decode batch: %v", err)
		}
		s.mu.Lock()
		n := len(s.batches)
		s.batches = append(s.batches, b)
		s.mu.Unlock()
		respond(n, w)
		select {
		case s.arrived <- struct{}{}:
		default:
		}
	}))
	t.Cleanup(srv.Close)
	return &Daemon{client: NewClient(srv.URL), logger: slog.Default()}, s
}

func (s *batchServer) snapshot() []reportedBatch {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]reportedBatch(nil), s.batches...)
}

func answerInterval(ms int64) func(int, http.ResponseWriter) {
	return func(_ int, w http.ResponseWriter) {
		fmt.Fprintf(w, `{"status":"ok","flush_interval_ms":%d}`, ms)
	}
}

// scriptedBackend sends its messages with a pause between each, then holds
// the run open until release closes (nil: end at once).
type scriptedBackend struct {
	messages []agent.Message
	pause    time.Duration
	sent     chan struct{}
	release  chan struct{}
}

func (b scriptedBackend) Execute(ctx context.Context, _ string, _ agent.ExecOptions) (*agent.Session, error) {
	msgCh := make(chan agent.Message)
	resCh := make(chan agent.Result, 1)
	go func() {
		defer close(resCh)
		defer close(msgCh)
		for _, m := range b.messages {
			msgCh <- m
			time.Sleep(b.pause)
		}
		if b.sent != nil {
			close(b.sent)
		}
		if b.release != nil {
			select {
			case <-b.release:
			case <-ctx.Done():
			}
		}
		resCh <- agent.Result{Status: "completed", Output: "done"}
	}()
	return &agent.Session{Messages: msgCh, Result: resCh}, nil
}

func textMessages(n int, content string) []agent.Message {
	msgs := make([]agent.Message, n)
	for i := range msgs {
		msgs[i] = agent.Message{Type: agent.MessageText, Content: content}
	}
	return msgs
}

func runDrain(t *testing.T, d *Daemon, backend agent.Backend) {
	t.Helper()
	if _, _, err := d.executeAndDrain(context.Background(), backend, "p", agent.ExecOptions{}, slog.Default(), "task-"+t.Name(), "", new(atomic.Int32)); err != nil {
		t.Fatalf("executeAndDrain: %v", err)
	}
}

func deliveredText(batches []reportedBatch) string {
	var b strings.Builder
	for _, batch := range batches {
		for _, m := range batch.Messages {
			b.WriteString(m.Content)
		}
	}
	return b.String()
}

func TestExecuteAndDrain_AdoptsServerFlushInterval(t *testing.T) {
	t.Parallel()
	d, srv := newBatchServer(t, answerInterval(1000))
	// About 1.2s of steady output: some eight reports at the 150ms default.
	start := time.Now()
	runDrain(t, d, scriptedBackend{messages: textMessages(48, "x"), pause: 25 * time.Millisecond})
	elapsed := time.Since(start)

	batches := srv.snapshot()
	if got := deliveredText(batches); got != strings.Repeat("x", 48) {
		t.Fatalf("delivered %q, want all 48 chunks", got)
	}
	// The first visible output, one report per server second, and the tail.
	if limit := 2 + int(elapsed/time.Second); len(batches) > limit {
		t.Fatalf("reported %d batches in %s at a 1s server interval, want at most %d", len(batches), elapsed, limit)
	}
	if batches[0].FlushIntervalMs != 150 {
		t.Fatalf("first batch says it was collected over %dms, want the 150ms default", batches[0].FlushIntervalMs)
	}
	for _, b := range batches[1:] {
		if b.FlushIntervalMs != 1000 {
			t.Fatalf("later batch says %dms, want the server's 1000ms", b.FlushIntervalMs)
		}
	}
}

func TestClampTaskMessageFlushInterval(t *testing.T) {
	current := 2 * time.Second
	for _, tc := range []struct{ next, want time.Duration }{
		{0, current}, // an older server sets none
		{-time.Second, current},
		{50 * time.Millisecond, minTaskMessageFlushInterval},
		{150 * time.Millisecond, 150 * time.Millisecond},
		{3 * time.Second, 3 * time.Second},
		{time.Hour, maxTaskMessageFlushInterval},
	} {
		if got := clampTaskMessageFlushInterval(tc.next, current); got != tc.want {
			t.Errorf("clamp(%s) = %s, want %s", tc.next, got, tc.want)
		}
	}
}

func TestReportTaskMessagesReadsServerInterval(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		body string
		want time.Duration
	}{
		{`{"status":"ok","flush_interval_ms":2000}`, 2 * time.Second},
		{`{"status":"ok"}`, 0},
		{``, 0},
		{`not json`, 0},
		{`{"flush_interval_ms":9223372036854775807}`, maxTaskMessageFlushInterval},
		{`{"flush_interval_ms":-9223372036855}`, 0},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, tc.body)
		}))
		got, err := NewClient(srv.URL).ReportTaskMessages(context.Background(), "task", []TaskMessageData{{Seq: 1, Type: "text"}}, 0)
		srv.Close()
		if err != nil || got != tc.want {
			t.Errorf("body %q: interval %s, err %v; want %s, nil", tc.body, got, err, tc.want)
		}
	}
}

// A report that fails with a retryable error goes out again with the next
// flush, under the same keys, so the server stores each message once even
// when the failed attempt had in fact committed.
func TestExecuteAndDrain_RetriesFailedReportWithSameKeys(t *testing.T) {
	t.Parallel()
	d, srv := newBatchServer(t, func(n int, w http.ResponseWriter) {
		if n == 0 {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		fmt.Fprint(w, `{"status":"ok"}`)
	})
	runDrain(t, d, scriptedBackend{
		messages: []agent.Message{{Type: agent.MessageText, Content: "a"}, {Type: agent.MessageToolUse, Tool: "bash"}},
		pause:    400 * time.Millisecond,
	})

	batches := srv.snapshot()
	if len(batches) < 2 {
		t.Fatalf("reported %d batches, want the failed one and its retry", len(batches))
	}
	failed := batches[0].Messages
	if len(failed) != 1 || failed[0].Content != "a" {
		t.Fatalf("first batch = %+v, want the first visible text", failed)
	}
	key := failed[0].IdempotencyKey
	if k, err := uuid.Parse(key); err != nil || k.Version() != 7 {
		t.Fatalf("message key %q, want a UUIDv7", key)
	}
	retry := batches[1].Messages
	if len(retry) == 0 || retry[0].Seq != failed[0].Seq || retry[0].IdempotencyKey != key {
		t.Fatalf("retry = %+v, want it to lead with seq %d under key %s", retry, failed[0].Seq, key)
	}
	seen := map[string]bool{}
	for _, b := range batches[1:] {
		for _, m := range b.Messages {
			if seen[m.IdempotencyKey] {
				t.Fatalf("key %s sent again after it was stored", m.IdempotencyKey)
			}
			seen[m.IdempotencyKey] = true
		}
	}
	if len(seen) != 2 {
		t.Fatalf("stored %d messages, want the text and the tool use", len(seen))
	}
}

func TestExecuteAndDrain_DoesNotRetryRejectedReport(t *testing.T) {
	t.Parallel()
	d, srv := newBatchServer(t, func(n int, w http.ResponseWriter) {
		if n == 0 {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		fmt.Fprint(w, `{"status":"ok"}`)
	})
	runDrain(t, d, scriptedBackend{
		messages: []agent.Message{{Type: agent.MessageText, Content: "a"}, {Type: agent.MessageText, Content: "b"}},
		pause:    400 * time.Millisecond,
	})
	if got := deliveredText(srv.snapshot()[1:]); got != "b" {
		t.Fatalf("after a rejected report the daemon sent %q, want only the later text", got)
	}
}

func TestExecuteAndDrain_BoundsReportRetries(t *testing.T) {
	t.Parallel()
	d, srv := newBatchServer(t, func(_ int, w http.ResponseWriter) {
		http.Error(w, "unavailable", http.StatusServiceUnavailable)
	})
	// One message, then several ticks with nothing new.
	runDrain(t, d, scriptedBackend{messages: textMessages(1, "a"), pause: 900 * time.Millisecond})
	if got := len(srv.snapshot()); got != taskMessageReportAttempts {
		t.Fatalf("sent the failing batch %d times, want %d", got, taskMessageReportAttempts)
	}
}

// largeFrameBackend sends one short text, waits until it was reported, then
// sends 40KB of text in 1KB chunks and holds the run open until release.
type largeFrameBackend struct {
	reported, sent, release chan struct{}
}

func (b largeFrameBackend) Execute(ctx context.Context, _ string, _ agent.ExecOptions) (*agent.Session, error) {
	msgCh := make(chan agent.Message)
	resCh := make(chan agent.Result, 1)
	go func() {
		defer close(resCh)
		defer close(msgCh)
		msgCh <- agent.Message{Type: agent.MessageThinking, Content: "first"}
		<-b.reported
		for range 40 {
			msgCh <- agent.Message{Type: agent.MessageText, Content: strings.Repeat("y", 1024)}
		}
		close(b.sent)
		select {
		case <-b.release:
		case <-ctx.Done():
		}
		resCh <- agent.Result{Status: "completed", Output: "done"}
	}()
	return &agent.Session{Messages: msgCh, Result: resCh}, nil
}

// A long interval must not hold a large frame back: 32KB of text is sealed
// and reported without waiting for the next tick.
func TestExecuteAndDrain_FlushesLargeFrameBeforeTick(t *testing.T) {
	t.Parallel()
	d, srv := newBatchServer(t, answerInterval(10_000))
	backend := largeFrameBackend{reported: make(chan struct{}), sent: make(chan struct{}), release: make(chan struct{})}
	done := make(chan struct{})
	go func() {
		defer close(done)
		runDrain(t, d, backend)
	}()

	waitBatches := func(n int, what string) {
		t.Helper()
		deadline := time.After(2 * time.Second)
		for len(srv.snapshot()) < n {
			select {
			case <-srv.arrived:
			case <-deadline:
				t.Fatal(what)
			}
		}
	}
	waitBatches(1, "first visible output was not reported")
	close(backend.reported)
	<-backend.sent
	waitBatches(2, "no report while 40KB waited on a 10s interval")
	close(backend.release)
	<-done

	batches := srv.snapshot()
	large := batches[1].Messages
	// Text that arrived while the flush was on its way rides along as the
	// start of the next frame.
	if len(large) == 0 || len(large[0].Content) != taskMessageFrameMaxBytes {
		t.Fatalf("early report has %d messages, want it to lead with a frame sealed at %d bytes", len(large), taskMessageFrameMaxBytes)
	}
	if got := deliveredText(batches); got != "first"+strings.Repeat("y", 40*1024) {
		t.Fatalf("delivered %d bytes, want all of them in order", len(got))
	}
}
