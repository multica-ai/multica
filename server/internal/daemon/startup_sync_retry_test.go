package daemon

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func shrinkStartupRetry(t *testing.T) {
	t.Helper()
	old := startupSyncRetryDelays
	startupSyncRetryDelays = []time.Duration{time.Millisecond, time.Millisecond, time.Millisecond}
	t.Cleanup(func() { startupSyncRetryDelays = old })
}

func TestPreflightAuth_RetriesEmptyBody403ThenSucceeds(t *testing.T) {
	shrinkStartupRetry(t)
	var syncCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/daemon/workspaces" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if syncCalls.Add(1) <= 2 {
			w.WriteHeader(http.StatusForbidden) // gateway-style, empty body
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(srv.Close)

	var buf bytes.Buffer
	d := &Daemon{client: NewClient(srv.URL), logger: captureLogger(&buf)}
	d.client.SetToken("mul_x")
	// An empty workspace set is a valid sync result; only the retry matters here.
	if err := d.preflightAuth(context.Background()); err != nil {
		t.Fatalf("preflightAuth returned error after retries succeeded: %v", err)
	}
	if got := syncCalls.Load(); got != 3 {
		t.Fatalf("sync calls = %d, want 3", got)
	}
}

func TestPreflightAuth_HangingSyncSharesRequestBudget(t *testing.T) {
	shrinkStartupRetry(t)
	oldTimeout := workspaceSyncListTimeout
	workspaceSyncListTimeout = 100 * time.Millisecond
	t.Cleanup(func() { workspaceSyncListTimeout = oldTimeout })

	var syncCalls atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/daemon/workspaces" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		syncCalls.Add(1)
		select {
		case <-r.Context().Done():
		case <-release:
		}
	}))
	t.Cleanup(func() {
		close(release)
		srv.Close()
	})

	var buf bytes.Buffer
	d := &Daemon{client: NewClient(srv.URL), logger: captureLogger(&buf)}
	d.client.SetToken("mul_x")

	start := time.Now()
	if err := d.preflightAuth(context.Background()); err == nil {
		t.Fatal("expected a hanging workspace sync to fail startup")
	}
	if got := syncCalls.Load(); got != 1 {
		t.Fatalf("sync calls = %d, want 1; retries must share the request budget", got)
	}
	if elapsed := time.Since(start); elapsed > 5*time.Second {
		t.Fatalf("preflightAuth took %s, want it bounded by the request budget", elapsed)
	}
}

func TestPreflightAuth_DoesNotRetryUnauthorized(t *testing.T) {
	shrinkStartupRetry(t)
	var syncCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/daemon/workspaces" {
			syncCalls.Add(1)
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"error":"invalid token"}`))
	}))
	t.Cleanup(srv.Close)

	var buf bytes.Buffer
	d := &Daemon{client: NewClient(srv.URL), logger: captureLogger(&buf)}
	d.client.SetToken("mul_x")
	if err := d.preflightAuth(context.Background()); err == nil {
		t.Fatal("expected 401 to fail startup")
	}
	if got := syncCalls.Load(); got != 1 {
		t.Fatalf("sync calls = %d, want 1 (401 is fail-fast)", got)
	}
}

func TestIsTransientSyncError(t *testing.T) {
	re := func(code int, body string) error { return &requestError{StatusCode: code, Body: body} }
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"empty 403", re(403, ""), true},
		{"json 403", re(403, `{"error":"forbidden"}`), false},
		{"401", re(401, ""), false},
		{"502", re(502, ""), true},
		{"429", re(429, ""), true},
		{"404", re(404, ""), false},
		{"transport", context.DeadlineExceeded, true},
		{"canceled", context.Canceled, false},
		{"nil", nil, false},
	}
	for _, c := range cases {
		if got := isTransientSyncError(c.err); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}
