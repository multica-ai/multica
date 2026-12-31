package qoderruntime

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// idleServers fake an idle runtime: Multica serves registration, heartbeats
// and empty claims, reporting each claim on the returned channel; Qoder only
// validates the environment.
func idleServers(t *testing.T, heartbeats, claims *atomic.Int32) (multicaURL, qoderURL string, claimed <-chan struct{}) {
	t.Helper()
	claimedCh := make(chan struct{}, 64)
	m := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("X-Client-Platform"); got != "server" {
			t.Errorf("%s sent X-Client-Platform %q, want server", r.URL.Path, got)
		}
		switch r.URL.Path {
		case "/api/workspaces/" + workspaceID:
			json.NewEncoder(w).Encode(map[string]string{"id": workspaceID})
		case "/api/daemon/register":
			io.WriteString(w, `{"runtimes":[{"id":"runtime-1","provider":"qoder_cloud"}]}`)
		case "/api/daemon/heartbeat":
			heartbeats.Add(1)
			io.WriteString(w, `{}`)
		case "/api/daemon/runtimes/runtime-1/tasks/claim":
			claims.Add(1)
			io.WriteString(w, `{"task":null}`)
			select {
			case claimedCh <- struct{}{}:
			default:
			}
		default:
			t.Errorf("unexpected Multica request %s", r.URL)
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(m.Close)
	q := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Client-Platform") != "" {
			t.Error("client platform header sent to Qoder")
		}
		json.NewEncoder(w).Encode(map[string]string{"id": "env_1"})
	}))
	t.Cleanup(q.Close)
	return m.URL, q.URL, claimedCh
}

func startBridge(t *testing.T, cfg Config) (cancel func() error) {
	t.Helper()
	b, err := New(cfg, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx, stop := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- b.Run(ctx) }()
	return func() error {
		stop()
		return <-done
	}
}

func waitForClaim(t *testing.T, claimed <-chan struct{}) {
	t.Helper()
	select {
	case <-claimed:
	case <-time.After(10 * time.Second):
		t.Fatal("bridge did not claim")
	}
}

// An idle managed bridge must not heartbeat or claim on every poll: it claims
// once at startup, then only when a task signal arrives.
func TestIdleBridgeClaimsOnSignalInsteadOfEveryPoll(t *testing.T) {
	var heartbeats, claims atomic.Int32
	multicaURL, qoderURL, claimed := idleServers(t, &heartbeats, &claims)
	signals := make(chan struct{}, 1)
	subscribed := make(chan string, 1)
	var steps, unsubscribed atomic.Int32
	stop := startBridge(t, Config{
		MulticaURL: multicaURL, MulticaToken: "multica-secret", WorkspaceID: workspaceID,
		QoderURL: qoderURL, QoderToken: "qoder-secret", EnvironmentID: "env_1", StateDir: t.TempDir(),
		PollInterval: 5 * time.Millisecond, IdleClaimInterval: time.Hour, ClientPlatform: "server",
		BeforeStep: func(context.Context) (func(), error) {
			steps.Add(1)
			return func() {}, nil
		},
		TaskSignals: func(runtimeID string) (<-chan struct{}, func()) {
			subscribed <- runtimeID
			return signals, func() { unsubscribed.Add(1) }
		},
	})
	if got := <-subscribed; got != "runtime-1" {
		t.Fatalf("subscribed to runtime %q, want runtime-1", got)
	}
	waitForClaim(t, claimed)

	// About 40 polls pass with nothing to do.
	time.Sleep(200 * time.Millisecond)
	if n := claims.Load(); n != 1 {
		t.Fatalf("idle bridge claimed %d times without a signal, want 1", n)
	}
	if n := steps.Load(); n != 1 {
		t.Fatalf("idle bridge took the step guard %d times, want 1", n)
	}
	if n := heartbeats.Load(); n != 1 {
		t.Fatalf("bridge heartbeated %d times inside one heartbeat interval, want 1", n)
	}

	signals <- struct{}{}
	waitForClaim(t, claimed)
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if n := claims.Load(); n != 2 {
		t.Fatalf("claims = %d after one signal, want 2", n)
	}
	if unsubscribed.Load() != 1 {
		t.Fatal("bridge did not unsubscribe from task signals on shutdown")
	}
}

// Lost signals and deferred retries are covered by a slower fallback claim.
func TestIdleBridgeFallbackClaim(t *testing.T) {
	var heartbeats, claims atomic.Int32
	multicaURL, qoderURL, claimed := idleServers(t, &heartbeats, &claims)
	stop := startBridge(t, Config{
		MulticaURL: multicaURL, MulticaToken: "multica-secret", WorkspaceID: workspaceID,
		QoderURL: qoderURL, QoderToken: "qoder-secret", EnvironmentID: "env_1", StateDir: t.TempDir(),
		PollInterval: time.Millisecond, IdleClaimInterval: 20 * time.Millisecond, HeartbeatInterval: 20 * time.Millisecond, ClientPlatform: "server",
		TaskSignals: func(string) (<-chan struct{}, func()) { return nil, func() {} },
	})
	for range 3 {
		waitForClaim(t, claimed)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if heartbeats.Load() < 2 {
		t.Fatalf("heartbeats = %d, want the heartbeat to repeat", heartbeats.Load())
	}
}

// Without task signals (the standalone bridge) every poll still claims.
func TestBridgeWithoutSignalsClaimsEveryPoll(t *testing.T) {
	var heartbeats, claims atomic.Int32
	multicaURL, qoderURL, claimed := idleServers(t, &heartbeats, &claims)
	stop := startBridge(t, Config{
		MulticaURL: multicaURL, MulticaToken: "multica-secret", WorkspaceID: workspaceID,
		QoderURL: qoderURL, QoderToken: "qoder-secret", EnvironmentID: "env_1", StateDir: t.TempDir(),
		PollInterval: time.Millisecond, IdleClaimInterval: time.Hour, ClientPlatform: "server",
	})
	for range 3 {
		waitForClaim(t, claimed)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if n := heartbeats.Load(); n != 1 {
		t.Fatalf("bridge heartbeated %d times inside one heartbeat interval, want 1", n)
	}
}

func TestJitteredStaysWithinQuarter(t *testing.T) {
	for range 1000 {
		if d := jittered(time.Minute); d < 45*time.Second || d > 75*time.Second {
			t.Fatalf("jittered(1m) = %s, want within ±25%%", d)
		}
	}
}
