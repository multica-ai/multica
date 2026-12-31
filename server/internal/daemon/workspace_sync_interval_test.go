package daemon

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestWorkspaceSyncBaseInterval(t *testing.T) {
	t.Parallel()
	noRuntimes := map[string]*workspaceState{"ws-1": {workspaceID: "ws-1"}}
	withRuntime := map[string]*workspaceState{"ws-1": {workspaceID: "ws-1", runtimeIDs: []string{"rt-1"}}}
	tests := []struct {
		name         string
		workspaces   map[string]*workspaceState
		settled      bool
		connected    bool
		legacyServer bool
		want         time.Duration
	}{
		{name: "no workspace, settled, connected", settled: true, connected: true, want: 5 * time.Minute},
		{name: "no workspace, settled, disconnected", settled: true, want: 30 * time.Second},
		{name: "no workspace, not settled, connected", connected: true, want: 30 * time.Second},
		{name: "no workspace, server without the push", settled: true, connected: true, legacyServer: true, want: 30 * time.Second},
		{name: "workspace waiting for its runtimes", workspaces: noRuntimes, settled: true, connected: true, want: 30 * time.Second},
		{name: "runtimes registered", workspaces: withRuntime, settled: true, connected: true, want: 30 * time.Minute},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := &Daemon{
				client:     NewClient("http://daemon.test"),
				workspaces: tt.workspaces,
				wsRPC:      newWSRPCClient(wsRPCResponseGrace),
			}
			d.client.legacyWorkspaceEndpointEnabled = tt.legacyServer
			if tt.connected {
				d.wsRPC.attach(func([]byte) (*wsOutbound, error) { return nil, errWSRPCUnavailable })
			}
			if got := d.workspaceSyncBaseInterval(tt.settled); got != tt.want {
				t.Fatalf("workspaceSyncBaseInterval(%v) = %s, want %s", tt.settled, got, tt.want)
			}
		})
	}
}

// startSyncLoop runs workspaceSyncLoop inside a synctest bubble against a
// server that lists listing and answers every other request with a 500. It
// returns the number of workspace listings served so far.
func startSyncLoop(t *testing.T, connected bool, listing string) (*Daemon, *atomic.Int32) {
	t.Helper()
	d := &Daemon{
		client:           NewClient("http://daemon.test"),
		logger:           slog.New(slog.NewTextHandler(io.Discard, nil)),
		workspaces:       make(map[string]*workspaceState),
		reconcile:        newReconcileBroadcaster(),
		workspaceChanges: newWorkspaceChangeSignal(),
		wsRPC:            newWSRPCClient(wsRPCResponseGrace),
	}
	if connected {
		d.wsRPC.attach(func([]byte) (*wsOutbound, error) { return nil, errWSRPCUnavailable })
	}
	calls := &atomic.Int32{}
	d.client.client.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		status, body := http.StatusInternalServerError, ""
		if req.URL.Path == "/api/daemon/workspaces" {
			calls.Add(1)
			status, body = http.StatusOK, listing
		}
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": {"application/json"}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    req,
		}, nil
	})

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.workspaceSyncLoop(ctx)
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	synctest.Wait()
	return d, calls
}

// Timers are jittered by a fifth, so a 30s wait ends within 36s and a
// five-minute wait lasts at least four minutes.
const (
	shortSyncWait   = 37 * time.Second
	relaxedSyncWait = 3 * time.Minute
)

func TestWorkspaceSyncLoop_NoWorkspaceRelaxesWhileConnected(t *testing.T) {
	t.Parallel()
	signals := map[string]func(*Daemon){
		"workspace change": func(d *Daemon) { d.workspaceChanges.broadcast() },
		"reconnect":        func(d *Daemon) { d.reconcile.broadcast() },
	}
	for name, signal := range signals {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				d, calls := startSyncLoop(t, true, `[]`)
				wantCalls := func(when string, want int32) {
					t.Helper()
					synctest.Wait()
					if got := calls.Load(); got != want {
						t.Fatalf("workspace listings %s = %d, want %d", when, got, want)
					}
				}

				time.Sleep(shortSyncWait)
				wantCalls("after the first timer", 1)
				time.Sleep(relaxedSyncWait)
				wantCalls("while relaxed", 1)

				// The signal is acted on at once, and its empty answer is
				// checked once more before the loop relaxes again. A reconnect
				// may be replayed to the loop, so only a lower bound holds here.
				signal(d)
				synctest.Wait()
				synced := calls.Load()
				if synced < 2 {
					t.Fatalf("workspace listings right after the signal = %d, want an immediate sync", synced)
				}
				time.Sleep(shortSyncWait)
				wantCalls("after the confirming sync", synced+1)
				time.Sleep(relaxedSyncWait)
				wantCalls("while relaxed again", synced+1)
			})
		})
	}
}

func TestWorkspaceSyncLoop_NoWorkspaceKeepsPollingWhileDisconnected(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		_, calls := startSyncLoop(t, false, `[]`)
		for want := int32(1); want <= 5; want++ {
			time.Sleep(shortSyncWait)
			synctest.Wait()
			if got := calls.Load(); got < want {
				t.Fatalf("workspace listings = %d, want at least %d", got, want)
			}
		}
	})
}

func TestWorkspaceSyncLoop_FailedRegistrationKeepsShortBackoff(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		_, calls := startSyncLoop(t, true, `[{"id":"ws-1","name":"One"}]`)
		time.Sleep(shortSyncWait)
		synctest.Wait()
		if got := calls.Load(); got != 1 {
			t.Fatalf("workspace listings after the first timer = %d, want 1", got)
		}
		// One failure doubles the 30s base to a minute, jittered up to 72s.
		time.Sleep(73 * time.Second)
		synctest.Wait()
		if got := calls.Load(); got != 2 {
			t.Fatalf("workspace listings after one failure = %d, want 2", got)
		}
	})
}
