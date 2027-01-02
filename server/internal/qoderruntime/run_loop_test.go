package qoderruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// emptyClaim is the server's answer when nothing is queued or scheduled.
const emptyClaim = `{"task":null,"claim_poll_hint_supported":true}`

// idleServers fake an idle runtime: Multica serves registration, heartbeats
// and empty claims, reporting each claim on the returned channel; Qoder only
// validates the environment. The first claims are answered with claimBodies in
// order, later ones with emptyClaim.
func idleServers(t *testing.T, heartbeats, claims *atomic.Int32, claimBodies ...string) (multicaURL, qoderURL string, claimed <-chan struct{}) {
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
			// Registration stores what it is sent in the runtime's metadata.
			if got := r.Header.Get("X-Client-Capabilities"); got != "" {
				t.Errorf("registration advertised capabilities %q", got)
			}
			io.WriteString(w, `{"runtimes":[{"id":"runtime-1","provider":"qoder_cloud"}]}`)
		case "/api/daemon/heartbeat":
			heartbeats.Add(1)
			io.WriteString(w, `{}`)
		case "/api/daemon/runtimes/runtime-1/tasks/claim":
			body := emptyClaim
			if n := int(claims.Add(1)); n <= len(claimBodies) {
				body = claimBodies[n-1]
			}
			io.WriteString(w, body)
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

// A deferred task comes due without a signal, so an idle bridge claims again
// when the last claim said it would, or soon if the server could not say. It
// does not wait for the fallback interval, and it does not keep polling after.
func TestIdleBridgeClaimsWhenDeferredTaskComesDue(t *testing.T) {
	for _, tt := range []struct {
		name, firstClaim string
		minWait          time.Duration
	}{
		{"due time known", `{"task":null,"claim_poll_hint_supported":true,"next_deferred_task_after_ms":300}`, 300 * time.Millisecond},
		{"due time unknown", `{"task":null}`, 0},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var heartbeats, claims atomic.Int32
			multicaURL, qoderURL, claimed := idleServers(t, &heartbeats, &claims, tt.firstClaim)
			stop := startBridge(t, Config{
				MulticaURL: multicaURL, MulticaToken: "multica-secret", WorkspaceID: workspaceID,
				QoderURL: qoderURL, QoderToken: "qoder-secret", EnvironmentID: "env_1", StateDir: t.TempDir(),
				PollInterval: 5 * time.Millisecond, IdleClaimInterval: time.Hour, ClientPlatform: "server",
				TaskSignals: func(string) (<-chan struct{}, func()) { return nil, func() {} },
			})
			waitForClaim(t, claimed)
			first := time.Now()
			waitForClaim(t, claimed)
			// The bridge starts waiting before the test sees the first claim.
			if waited := time.Since(first); waited < tt.minWait-100*time.Millisecond {
				t.Fatalf("claimed again after %s, want about %s", waited, tt.minWait)
			}
			time.Sleep(200 * time.Millisecond)
			if err := stop(); err != nil {
				t.Fatal(err)
			}
			if n := claims.Load(); n != 2 {
				t.Fatalf("claims = %d, want 2", n)
			}
		})
	}
}

// A bridge inside the server heartbeats through the callback, never over HTTP.
// A failed heartbeat is retried on the next poll and holds back the claim.
func TestInProcessHeartbeat(t *testing.T) {
	var heartbeats, claims, beats atomic.Int32
	multicaURL, qoderURL, claimed := idleServers(t, &heartbeats, &claims)
	stop := startBridge(t, Config{
		MulticaURL: multicaURL, MulticaToken: "multica-secret", WorkspaceID: workspaceID,
		QoderURL: qoderURL, QoderToken: "qoder-secret", EnvironmentID: "env_1", StateDir: t.TempDir(),
		PollInterval: 5 * time.Millisecond, HeartbeatInterval: 20 * time.Millisecond, IdleClaimInterval: 20 * time.Millisecond, ClientPlatform: "server",
		TaskSignals: func(string) (<-chan struct{}, func()) { return nil, func() {} },
		Heartbeat: func(_ context.Context, runtimeID string) error {
			if runtimeID != "runtime-1" {
				t.Errorf("heartbeat for runtime %q, want runtime-1", runtimeID)
			}
			n := beats.Add(1)
			if n <= 3 {
				if claims.Load() != 0 {
					t.Error("bridge claimed before a heartbeat succeeded")
				}
				return errors.New("database unavailable")
			}
			return nil
		},
	})
	for range 3 {
		waitForClaim(t, claimed)
	}
	if err := stop(); err != nil {
		t.Fatal(err)
	}
	if n := beats.Load(); n < 5 {
		t.Fatalf("in-process heartbeats = %d, want three failures and a repeating success", n)
	}
	if n := heartbeats.Load(); n != 0 {
		t.Fatalf("bridge sent %d HTTP heartbeats with a heartbeat callback, want 0", n)
	}
}

// When the runtime was deleted the bridge cancels its remote session, waiting
// until that succeeds, and only then exits without claiming.
func TestDeletedRuntimeStopsRemoteWorkBeforeExit(t *testing.T) {
	for _, tt := range []struct {
		name      string
		heartbeat func(context.Context, string) error
	}{
		{"HTTP heartbeat", nil},
		{"in-process heartbeat", func(context.Context, string) error { return ErrRuntimeGone }},
	} {
		t.Run(tt.name, func(t *testing.T) {
			m := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/daemon/register":
					io.WriteString(w, `{"runtimes":[{"id":"runtime-1","provider":"qoder_cloud"}]}`)
				case "/api/daemon/heartbeat":
					http.NotFound(w, r)
				default:
					t.Errorf("unexpected Multica request %s", r.URL)
				}
			}))
			t.Cleanup(m.Close)
			var cancels atomic.Int32
			q := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/sessions/sess_1/cancel" && cancels.Add(1) == 1 {
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
					return
				}
				io.WriteString(w, `{"status":"idle"}`)
			}))
			t.Cleanup(q.Close)
			state, err := json.Marshal(journal{
				Binding: Binding("", workspaceID, q.URL, "env_1"), RuntimeID: "runtime-1",
				Runs: []*run{{TaskID: "task-1", SessionID: "sess_1", Phase: "running"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			b, err := New(Config{
				MulticaURL: m.URL, MulticaToken: "multica-secret", WorkspaceID: workspaceID,
				QoderURL: q.URL, QoderToken: "qoder-secret", EnvironmentID: "env_1",
				PollInterval: 5 * time.Millisecond, Heartbeat: tt.heartbeat,
				LoadState: func(context.Context) ([]byte, error) { return state, nil },
				SaveState: func(context.Context, []byte) error { return nil },
			}, nil)
			if err != nil {
				t.Fatal(err)
			}
			ctx, stop := context.WithTimeout(t.Context(), 10*time.Second)
			defer stop()
			if err := b.Run(ctx); err == nil {
				t.Fatal("bridge did not stop although its runtime is gone")
			}
			if n := cancels.Load(); n != 2 {
				t.Fatalf("remote session cancel requests = %d, want one failure and one success before exit", n)
			}
		})
	}
}

// Lost signals are covered by a slower fallback claim.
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

func TestJitteredNeverExceedsInterval(t *testing.T) {
	for range 1000 {
		if d := jittered(time.Minute); d < 45*time.Second || d > time.Minute {
			t.Fatalf("jittered(1m) = %s, want 45s to 1m", d)
		}
	}
}
