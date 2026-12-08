package sharecrm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSSEConnector_VersionLastEventIDResetAndKeepalive(t *testing.T) {
	var streamCalls atomic.Int32
	var mu sync.Mutex
	var gotVersions []string
	var gotLastEventIDs []string
	var authCalls atomic.Int32

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var received []string

	mux := http.NewServeMux()
	mux.HandleFunc("/im-gateway/auth/token", func(w http.ResponseWriter, r *http.Request) {
		n := authCalls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{
				"accessToken": fmt.Sprintf("tok-%d", n),
				"expiresIn":   7200,
			},
		})
	})
	mux.HandleFunc("/im-gateway/bot/events", func(w http.ResponseWriter, r *http.Request) {
		call := streamCalls.Add(1)
		mu.Lock()
		gotVersions = append(gotVersions, r.URL.Query().Get("version"))
		gotLastEventIDs = append(gotLastEventIDs, r.Header.Get("Last-Event-ID"))
		mu.Unlock()

		// Call 2 simulates expired token -> 401 -> token refresh & immediate retry.
		if call == 2 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)

		switch call {
		case 1:
			// Connected, heartbeat comment, message with id=ev-1, then clean EOF (max_lifetime).
			_, _ = fmt.Fprint(w, "event: connected\nretry: 150\ndata: {\"type\":\"connected\",\"data\":{\"bot_full_id\":\"B.fs.bot\",\"protocol_version\":\"1.5.1\",\"max_lifetime\":1800000,\"retry\":150}}\n\n")
			_, _ = fmt.Fprint(w, ": keepalive\n\n")
			_, _ = fmt.Fprint(w, "id: ev-1\nevent: message\ndata: {\"type\":\"message\",\"version\":\"1.0\",\"data\":{\"message_id\":\"m1\",\"chat_id\":\"c1\",\"chat_type\":\"direct\",\"from\":{\"id\":\"1\",\"name\":\"u\"},\"text\":\"hi\",\"message\":{\"type\":\"text\",\"content\":\"hi\"}}}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
		case 3:
			// After 401 refresh, server sends reset -> client clears Last-Event-ID and reconnects immediately.
			_, _ = fmt.Fprint(w, "event: reset\ndata: {\"type\":\"reset\",\"reason\":\"cursor_expired\"}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
		case 4:
			// Final connection delivers m2 then cancels test ctx.
			_, _ = fmt.Fprint(w, "id: ev-2\nevent: message\ndata: {\"type\":\"message\",\"version\":\"1.0\",\"data\":{\"message_id\":\"m2\",\"chat_id\":\"c1\",\"chat_type\":\"direct\",\"from\":{\"id\":\"1\",\"name\":\"u\"},\"text\":\"after reset\",\"message\":{\"type\":\"text\",\"content\":\"after reset\"}}}\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			time.Sleep(30 * time.Millisecond)
			cancel()
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	client := newFastTestClient(srv.Client())
	state := &sseSessionState{}
	conn := &sseConnector{
		httpClient:  srv.Client(),
		baseURL:     srv.URL,
		appID:       "app-1",
		appSecret:   "sec-1",
		client:      client,
		state:       state,
		idleTimeout: time.Second,
		sleep:       func(ctx context.Context, _ time.Duration) bool { return ctx.Err() == nil },
		jitter:      func(d time.Duration) time.Duration { return d },
		onMessage: func(_ context.Context, data *botMessageData) error {
			mu.Lock()
			received = append(received, data.MessageID)
			mu.Unlock()
			return nil
		},
	}

	if err := conn.run(ctx); err != nil {
		t.Fatalf("conn.run: %v", err)
	}

	mu.Lock()
	versionsSnap := append([]string(nil), gotVersions...)
	lastIDsSnap := append([]string(nil), gotLastEventIDs...)
	receivedSnap := append([]string(nil), received...)
	mu.Unlock()

	if streamCalls.Load() != 4 {
		t.Fatalf("stream calls = %d, want 4", streamCalls.Load())
	}
	for i, v := range versionsSnap {
		if v != GatewayProtocolVersion {
			t.Errorf("call %d version = %q, want %q", i+1, v, GatewayProtocolVersion)
		}
	}
	// Call 1: empty, Call 2 (401): ev-1, Call 3 (reset): ev-1, Call 4 (post-reset): empty.
	wantIDs := []string{"", "ev-1", "ev-1", ""}
	for i, want := range wantIDs {
		if lastIDsSnap[i] != want {
			t.Errorf("call %d Last-Event-ID = %q, want %q", i+1, lastIDsSnap[i], want)
		}
	}
	if len(receivedSnap) != 2 || receivedSnap[0] != "m1" || receivedSnap[1] != "m2" {
		t.Fatalf("received messages = %v, want [m1 m2]", receivedSnap)
	}
	if authCalls.Load() != 2 {
		t.Fatalf("auth calls = %d, want 2 (initial + 401 refresh)", authCalls.Load())
	}
	lastID, botID, retry := state.snapshot()
	if lastID != "ev-2" || botID != "B.fs.bot" || retry != 150*time.Millisecond {
		t.Fatalf("final state = (%q, %q, %v)", lastID, botID, retry)
	}
}

func TestSSEConnector_IdleTimeoutReconnects(t *testing.T) {
	var calls atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	mux := http.NewServeMux()
	mux.HandleFunc("/im-gateway/auth/token", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"code": 0,
			"data": map[string]any{"accessToken": "tok", "expiresIn": 7200},
		})
	})
	mux.HandleFunc("/im-gateway/bot/events", func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = fmt.Fprint(w, "event: connected\ndata: {\"type\":\"connected\",\"data\":{\"bot_full_id\":\"B.fs.bot\"}}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		if n == 1 {
			// Hang until idle watchdog cancels stream.
			<-r.Context().Done()
			return
		}
		cancel()
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	conn := &sseConnector{
		httpClient:  srv.Client(),
		baseURL:     srv.URL,
		appID:       "app-idle",
		appSecret:   "sec",
		client:      newFastTestClient(srv.Client()),
		idleTimeout: 40 * time.Millisecond,
		sleep:       func(ctx context.Context, _ time.Duration) bool { return ctx.Err() == nil },
		jitter:      func(d time.Duration) time.Duration { return d },
	}
	if err := conn.run(ctx); err != nil {
		t.Fatalf("conn.run: %v", err)
	}
	if calls.Load() < 2 {
		t.Fatalf("expected reconnect after idle timeout, got %d calls", calls.Load())
	}
}
