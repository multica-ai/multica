package daemon

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestPreflightIssue11037RecoversFromEmptyForbidden(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	defer noSleepRetry(t)()
	var workspaceRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/tokens/current/renew":
			_, _ = w.Write([]byte(`{"renewed":false}`))
		case "/api/me":
			_, _ = w.Write([]byte(`{"id":"owner"}`))
		case "/api/daemon/workspaces":
			switch workspaceRequests.Add(1) {
			case 1, 2:
				w.WriteHeader(http.StatusForbidden)
				return
			case 3:
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			_, _ = w.Write([]byte(`[]`))
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)

	d := &Daemon{client: NewClient(server.URL), logger: captureLogger(&bytes.Buffer{})}
	d.client.SetToken("mul_test")
	ownership, err := d.preflightAuth(context.Background())
	if err != nil {
		t.Fatalf("startup must recover after the transient response: %v", err)
	}
	defer ownership.Close()
	if got := workspaceRequests.Load(); got != 4 {
		t.Fatalf("workspace requests = %d, want 4", got)
	}
}

func TestPreflightIssue11037PreservesRefusal(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	defer noSleepRetry(t)()
	for _, tc := range []struct {
		name     string
		status   int
		body     string
		attempts int32
	}{
		{"persistent empty forbidden", http.StatusForbidden, "", 4},
		{"explicit forbidden", http.StatusForbidden, `{"error":"forbidden"}`, 1},
		{"unauthorized", http.StatusUnauthorized, "", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var workspaceRequests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/tokens/current/renew":
					_, _ = w.Write([]byte(`{"renewed":false}`))
				case "/api/me":
					_, _ = w.Write([]byte(`{"id":"owner"}`))
				case "/api/daemon/workspaces":
					workspaceRequests.Add(1)
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
				default:
					t.Errorf("unexpected request: %s", r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			t.Cleanup(server.Close)

			d := &Daemon{client: NewClient(server.URL), logger: captureLogger(&bytes.Buffer{})}
			d.client.SetToken("mul_test")
			_, err := d.preflightAuth(context.Background())
			var response *requestError
			if !errors.As(err, &response) || response.StatusCode != tc.status || response.Body != tc.body {
				t.Fatalf("expected refusal %d %q, got %v", tc.status, tc.body, err)
			}
			if got := workspaceRequests.Load(); got != tc.attempts {
				t.Fatalf("workspace requests = %d, want %d", got, tc.attempts)
			}
			ownership, err := d.acquireRuntimeOwnership(t.Context())
			if err != nil {
				t.Fatalf("failed startup must release runtime ownership: %v", err)
			}
			ownership.Close()
		})
	}
}

func TestStartupWorkspaceRetryKeepsErrorWhenBudgetExpires(t *testing.T) {
	for _, tc := range []struct {
		name  string
		hang  bool                                             // second request outlives the budget
		sleep func(ctx context.Context, _ time.Duration) error // backoff outlives the budget
	}{
		{"request outlives budget", true, func(context.Context, time.Duration) error { return nil }},
		{"backoff outlives budget", false, func(ctx context.Context, _ time.Duration) error { <-ctx.Done(); return ctx.Err() }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var workspaceRequests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if workspaceRequests.Add(1) > 1 && tc.hang {
					<-r.Context().Done()
					return
				}
				w.WriteHeader(http.StatusServiceUnavailable)
			}))
			t.Cleanup(server.Close)
			previousSleep := retrySleep
			retrySleep = tc.sleep
			t.Cleanup(func() { retrySleep = previousSleep })

			ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
			defer cancel()
			d := &Daemon{client: NewClient(server.URL), logger: captureLogger(&bytes.Buffer{})}
			d.client.SetToken("mul_test")
			_, err := d.listStartupWorkspaces(ctx)
			var response *requestError
			if !errors.As(err, &response) || response.StatusCode != http.StatusServiceUnavailable {
				t.Fatalf("expired budget must report the earlier 503, got %v", err)
			}
		})
	}
}

func TestPreflightWorkspaceRetryStopsOnShutdown(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var workspaceRequests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tokens/current/renew" {
			_, _ = w.Write([]byte(`{"renewed":false}`))
			return
		}
		if r.URL.Path == "/api/me" {
			_, _ = w.Write([]byte(`{"id":"owner"}`))
			return
		}
		workspaceRequests.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)

	waiting := make(chan struct{})
	previousSleep := retrySleep
	retrySleep = func(ctx context.Context, _ time.Duration) error {
		close(waiting)
		cancel()
		<-ctx.Done()
		return ctx.Err()
	}
	t.Cleanup(func() { retrySleep = previousSleep })
	d := &Daemon{client: NewClient(server.URL), logger: captureLogger(&bytes.Buffer{})}
	d.client.SetToken("mul_test")
	if _, err := d.preflightAuth(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("startup after shutdown = %v, want context cancellation", err)
	}
	select {
	case <-waiting:
	default:
		t.Fatal("startup did not enter retry backoff")
	}
	if got := workspaceRequests.Load(); got != 1 {
		t.Fatalf("workspace requests after shutdown = %d, want 1", got)
	}
}
