package daemon

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// handoffServer answers the workspace list with the given status until
// failures requests were served, then with an empty list.
func handoffServer(t *testing.T, status int, failures int32) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/tokens/current/renew" {
			_, _ = w.Write([]byte(`{"renewed":false}`))
			return
		}
		if requests.Add(1) <= failures {
			w.WriteHeader(status)
			_, _ = w.Write([]byte("Bad Gateway"))
			return
		}
		_, _ = w.Write([]byte(`[]`))
	}))
	t.Cleanup(server.Close)
	return server, &requests
}

func handoffDaemon(url string, successor bool) *Daemon {
	d := &Daemon{client: NewClient(url), logger: captureLogger(&bytes.Buffer{})}
	d.cfg.HandoffSuccessor = successor
	d.client.SetToken("mul_test")
	return d
}

func TestHandoffStartupOutlastsServerOutage(t *testing.T) {
	defer noSleepRetry(t)()
	// Three full startup rounds of four requests each, then recovery.
	server, requests := handoffServer(t, http.StatusBadGateway, 12)
	if err := handoffDaemon(server.URL, true).preflightAuth(t.Context()); err != nil {
		t.Fatalf("a restarted daemon must wait out the outage: %v", err)
	}
	if got := requests.Load(); got != 13 {
		t.Fatalf("workspace requests = %d, want 13", got)
	}
}

func TestStartupOutsideHandoffStillFailsOnOutage(t *testing.T) {
	defer noSleepRetry(t)()
	server, requests := handoffServer(t, http.StatusBadGateway, 100)
	err := handoffDaemon(server.URL, false).preflightAuth(t.Context())
	var response *requestError
	if !errors.As(err, &response) || response.StatusCode != http.StatusBadGateway {
		t.Fatalf("manual start = %v, want the 502", err)
	}
	if got := requests.Load(); got != 4 {
		t.Fatalf("workspace requests = %d, want 4", got)
	}
}

func TestHandoffStartupExitsOnRejectedToken(t *testing.T) {
	defer noSleepRetry(t)()
	server, requests := handoffServer(t, http.StatusUnauthorized, 100)
	if err := handoffDaemon(server.URL, true).preflightAuth(t.Context()); err == nil {
		t.Fatal("a rejected token must still end startup")
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("workspace requests = %d, want 1", got)
	}
}

func TestHandoffStartupStopsOnShutdown(t *testing.T) {
	server, _ := handoffServer(t, http.StatusBadGateway, 100)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var longest time.Duration
	previousSleep := retrySleep
	retrySleep = func(ctx context.Context, wait time.Duration) error {
		longest = max(longest, wait)
		if wait == handoffRetryMax {
			cancel()
		}
		return ctx.Err()
	}
	t.Cleanup(func() { retrySleep = previousSleep })
	if err := handoffDaemon(server.URL, true).preflightAuth(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("startup after shutdown = %v, want context cancellation", err)
	}
	if longest != handoffRetryMax {
		t.Fatalf("longest backoff = %s, want %s", longest, handoffRetryMax)
	}
}

func TestHandoffStartupRetriesFailedRegistration(t *testing.T) {
	if !isHandoffStartupRetryable(fmt.Errorf("%w for any of the 1 workspace(s)", errNoWorkspaceRuntimesRegistered)) {
		t.Fatal("a registration outage must be retried after a restart")
	}
}
