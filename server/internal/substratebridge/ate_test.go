package substratebridge

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// TestAteClientHonorsContextDeadline pins W6: the transport's default
// timeout is a floor for unbounded callers, never a cap on an explicit
// caller deadline. A caller deadline shorter than the transport default
// must win.
func TestAteClientHonorsContextDeadline(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)

	// Caller deadline of 50ms is far below the 30s transport default.
	ate := NewAteClient(AteClientConfig{BaseURL: srv.URL})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := ate.ResumeActor(ctx, &ResumeActorRequest{
		ObjectRef: ObjectRef{Atespace: "test-atespace", Name: "mu-actor"},
	})
	elapsed := time.Since(start)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("caller deadline must win over the transport default: %v", err)
	}
	if elapsed > 200*time.Millisecond {
		t.Fatalf("deadline did not bound the call (took %s)", elapsed)
	}

	// A caller with no deadline falls back to the transport default.
	ac := ate.(*ateClient)
	if ac.timeout <= 0 {
		t.Fatal("transport default timeout must remain set for unbounded callers")
	}

	// A caller-provided HTTP client with a short Timeout is not allowed to
	// leak it: the constructor zeroes the client Timeout so only the
	// caller's deadline hierarchy governs.
	short := &http.Client{Timeout: 10 * time.Millisecond}
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(120 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(slow.Close)
	ate2 := NewAteClient(AteClientConfig{BaseURL: slow.URL, HTTPClient: short})
	if short.Timeout != 10*time.Millisecond {
		t.Fatalf("caller's own client must stay untouched, got %s", short.Timeout)
	}
	if ac2 := ate2.(*ateClient); ac2.http.Timeout != 0 {
		t.Fatalf("provided client Timeout must be zeroed, got %s", ac2.http.Timeout)
	}
}

// TestNewAteClientZeroesProvidedClientTimeout pins W6: when a caller hands
// over its own HTTP client, the transport zeroes the client Timeout so the
// caller deadline hierarchy is the only time budget in play.
func TestNewAteClientZeroesProvidedClientTimeout(t *testing.T) {
	client := &http.Client{Timeout: 10 * time.Millisecond}
	ac := NewAteClient(AteClientConfig{BaseURL: "http://fake.invalid", HTTPClient: client}).(*ateClient)
	if ac.http.Timeout != 0 {
		t.Fatalf("provided client Timeout must be zeroed, got %s", ac.http.Timeout)
	}
	if ac.timeout <= 0 {
		t.Fatal("the default-only transport timeout must stay configured")
	}
}

// TestDaemonClientTimeout pins W10: the daemon API client bounds stalled
// requests with its own timeout so a wedged daemon cannot hold a run slot.
func TestDaemonClientTimeout(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(400 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	}))
	t.Cleanup(srv.Close)

	dc := newDaemonClient(srv.URL, "tok")
	if dc.http.Timeout != 30*time.Second {
		t.Fatalf("daemon client timeout must be 30s, got %s", dc.http.Timeout)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	start := time.Now()
	var sink map[string]any
	err := dc.post(ctx, "/api/daemon/heartbeat", map[string]any{}, &sink)
	elapsed := time.Since(start)
	if err == nil {
		t.Fatal("expected the bounded call to fail, not hang")
	}
	if elapsed > 250*time.Millisecond {
		t.Fatalf("bounded daemon call did not return promptly (took %s)", elapsed)
	}
}
