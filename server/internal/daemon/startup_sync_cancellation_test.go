package daemon

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

type startupRetryCancelWriter struct{ cancel context.CancelFunc }

func (w startupRetryCancelWriter) Write(p []byte) (int, error) {
	if bytes.Contains(p, []byte("workspace sync failed at startup; retrying")) {
		w.cancel()
	}
	return len(p), nil
}

func TestPreflightAuth_ShutdownDuringBackoffPreservesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	previousDelays := startupSyncRetryDelays
	startupSyncRetryDelays = []time.Duration{time.Hour}
	t.Cleanup(func() { startupSyncRetryDelays = previousDelays })

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tokens/current/renew" {
			_, _ = w.Write([]byte(`{"renewed":false}`))
			return
		}
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)
	d := &Daemon{
		client: NewClient(server.URL),
		logger: slog.New(slog.NewTextHandler(startupRetryCancelWriter{cancel}, nil)),
	}
	d.client.SetToken("mul_test")

	// Cancel synchronously when the retry is announced. No wall-clock sleep
	// decides whether cancellation wins over the backoff timer.
	err := d.preflightAuth(ctx)
	if ctx.Err() == nil {
		t.Fatal("startup did not enter retry backoff")
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("workspace requests after shutdown = %d, want 1", got)
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("startup after shutdown = %v, want context cancellation", err)
	}
}
