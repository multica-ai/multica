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

// handoffServer answers the workspace list with the given status until
// failures requests were served, then with an empty list.
func handoffServer(t *testing.T, status int, failures int32) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/me" {
			_, _ = w.Write([]byte(`{"id":"owner"}`))
			return
		}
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

func runHandoffPreflight(t *testing.T, ctx context.Context, d *Daemon) error {
	t.Helper()
	redirectTestHome(t, t.TempDir())
	lock, err := d.preflightAuth(ctx)
	if lock != nil {
		lock.Close()
	}
	return err
}

func TestHandoffStartupAccountLookup(t *testing.T) {
	defer noSleepRetry(t)()
	for _, tc := range []struct {
		name        string
		status      int
		wantLookups int32
		wantSyncs   int32
	}{
		{"outage", http.StatusBadGateway, 2, 1},
		{"rejected token", http.StatusUnauthorized, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var lookups, syncs atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/tokens/current/renew":
					_, _ = w.Write([]byte(`{"renewed":false}`))
				case "/api/me":
					if lookups.Add(1) == 1 {
						w.WriteHeader(tc.status)
						return
					}
					_, _ = w.Write([]byte(`{"id":"owner"}`))
				case "/api/daemon/workspaces":
					syncs.Add(1)
					_, _ = w.Write([]byte(`[]`))
				default:
					t.Errorf("unexpected request to %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			err := runHandoffPreflight(t, ctx, handoffDaemon(server.URL, true))
			if (err != nil) != (tc.status == http.StatusUnauthorized) || ctx.Err() != nil {
				t.Fatalf("startup = %v (context: %v)", err, ctx.Err())
			}
			if lookups.Load() != tc.wantLookups || syncs.Load() != tc.wantSyncs {
				t.Fatalf("account lookups = %d, workspace syncs = %d, want %d and %d", lookups.Load(), syncs.Load(), tc.wantLookups, tc.wantSyncs)
			}
		})
	}
}

func TestHandoffStartupOutlastsServerOutage(t *testing.T) {
	defer noSleepRetry(t)()
	// Three full startup rounds of four requests each, then recovery.
	server, requests := handoffServer(t, http.StatusBadGateway, 12)
	if err := runHandoffPreflight(t, t.Context(), handoffDaemon(server.URL, true)); err != nil {
		t.Fatalf("a restarted daemon must wait out the outage: %v", err)
	}
	if got := requests.Load(); got != 13 {
		t.Fatalf("workspace requests = %d, want 13", got)
	}
}

func TestStartupOutsideHandoffStillFailsOnOutage(t *testing.T) {
	defer noSleepRetry(t)()
	server, requests := handoffServer(t, http.StatusBadGateway, 100)
	err := runHandoffPreflight(t, t.Context(), handoffDaemon(server.URL, false))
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
	if err := runHandoffPreflight(t, t.Context(), handoffDaemon(server.URL, true)); err == nil {
		t.Fatal("a rejected token must still end startup")
	}
	if got := requests.Load(); got != 1 {
		t.Fatalf("workspace requests = %d, want 1", got)
	}
}

// TestHandoffStartupWaitsUnlessRefused covers what a proxy may answer while the
// server behind it is down. Only a definite refusal ends the start.
func TestHandoffStartupWaitsUnlessRefused(t *testing.T) {
	for _, tc := range []struct {
		name    string
		status  int
		body    string
		wantErr bool
	}{
		{"proxy without a backend", http.StatusNotFound, "404 page not found", false},
		{"rate limited", http.StatusTooManyRequests, `{"error":"slow down"}`, false},
		{"request timeout", http.StatusRequestTimeout, "", false},
		{"maintenance page", http.StatusOK, "<html>maintenance</html>", false},
		{"forbidden without a reason", http.StatusForbidden, "", false},
		{"forbidden with a reason", http.StatusForbidden, `{"error":"refused"}`, true},
		{"rejected token", http.StatusUnauthorized, `{"error":"invalid token"}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer noSleepRetry(t)()
			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/api/me" {
					_, _ = w.Write([]byte(`{"id":"owner"}`))
					return
				}
				if r.URL.Path == "/api/tokens/current/renew" {
					_, _ = w.Write([]byte(`{"renewed":false}`))
					return
				}
				if requests.Add(1) <= 12 {
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
					return
				}
				_, _ = w.Write([]byte(`[]`))
			}))
			t.Cleanup(server.Close)
			d := handoffDaemon(server.URL, true)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			err := runHandoffPreflight(t, ctx, d)
			if (err != nil) != tc.wantErr || ctx.Err() != nil {
				t.Fatalf("startup = %v (context: %v), want error %v", err, ctx.Err(), tc.wantErr)
			}
			want := int32(13)
			if tc.wantErr {
				want = 1
			}
			if got := requests.Load(); got != want {
				t.Errorf("workspace requests = %d, want %d", got, want)
			}
			// An outage must not pin the daemon to the pre-/api/daemon endpoint.
			if d.client.usesLegacyWorkspaceEndpoint() {
				t.Error("daemon switched to the legacy workspace endpoint")
			}
		})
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
		// Waits are jittered down by at most a fifth, so only the last step
		// of the backoff is longer than 20s.
		if wait > 20*time.Second {
			cancel()
		}
		return ctx.Err()
	}
	t.Cleanup(func() { retrySleep = previousSleep })
	if err := runHandoffPreflight(t, ctx, handoffDaemon(server.URL, true)); !errors.Is(err, context.Canceled) {
		t.Fatalf("startup after shutdown = %v, want context cancellation", err)
	}
	if longest > handoffRetryMax {
		t.Fatalf("longest backoff = %s, want at most %s", longest, handoffRetryMax)
	}
}

// TestHandoffStartupRegistration covers a server that lists the workspace but
// fails a later step: it is waited out unless it is a definite refusal.
func TestHandoffStartupRegistration(t *testing.T) {
	builtin := map[string]AgentEntry{"claude": {Path: "/fake/claude"}}
	const refused, page = `{"error":"refused"}`, "<html>maintenance</html>"
	const legacyServer = "no tools and a server older than custom runtimes"
	for _, tc := range []struct {
		name          string
		agents        map[string]AgentEntry
		profileStatus int // answer of the first two runtime-profile requests, without builtin agents
		status        int // answer of the first `failures` registrations
		failures      int32
		body          string // answer body of those failed requests
		wantErr       bool
		wantProfiles  int32
		wantRegisters int32
	}{
		{"registration outage", builtin, http.StatusOK, http.StatusServiceUnavailable, 2, refused, false, 3, 3},
		{"custom runtimes unknown during outage", nil, http.StatusServiceUnavailable, http.StatusOK, 0, refused, false, 3, 1},
		{"registration behind a proxy without a backend", builtin, http.StatusOK, http.StatusNotFound, 2, refused, false, 3, 3},
		{"registration rate limited", builtin, http.StatusOK, http.StatusTooManyRequests, 2, refused, false, 3, 3},
		{"registration maintenance page", builtin, http.StatusOK, http.StatusOK, 2, page, false, 3, 3},
		{"custom runtimes unknown while rate limited", nil, http.StatusTooManyRequests, http.StatusOK, 0, refused, false, 3, 1},
		{"custom runtimes unknown behind a maintenance page", nil, http.StatusOK, http.StatusOK, 0, page, false, 3, 1},
		{"token rejected while fetching custom runtimes", nil, http.StatusUnauthorized, http.StatusOK, 0, refused, true, 1, 0},
		{"rejected token", builtin, http.StatusOK, http.StatusUnauthorized, 100, refused, true, 1, 1},
		{"runtime owned by another user", builtin, http.StatusOK, http.StatusForbidden, 100, refused, true, 1, 1},
		{"custom runtimes unknown behind a proxy without a backend", nil, http.StatusNotFound, http.StatusOK, 0, refused, false, 3, 1},
		{"no tools on this machine", nil, http.StatusOK, http.StatusOK, 0, `{"runtime_profiles":[]}`, true, 1, 0},
		{legacyServer, nil, http.StatusNotFound, http.StatusOK, 0, refused, true, 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			defer noSleepRetry(t)()
			t.Cleanup(stubAgentVersion(t))
			previousLookPath := lookPath
			lookPath = func(string) (string, error) { return "/fake/custom", nil }
			t.Cleanup(func() { lookPath = previousLookPath })

			var profiles, registers atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/me":
					_, _ = w.Write([]byte(`{"id":"owner"}`))
				case "/api/tokens/current/renew":
					_, _ = w.Write([]byte(`{"renewed":false}`))
				case "/api/daemon/workspaces":
					if tc.name == legacyServer {
						http.NotFound(w, r)
						return
					}
					_, _ = w.Write([]byte(`[{"id":"ws-1","name":"one"}]`))
				case "/api/workspaces":
					_, _ = w.Write([]byte(`[{"id":"ws-1","name":"one"}]`))
				case "/api/daemon/workspaces/ws-1/runtime-profiles":
					call := profiles.Add(1)
					if tc.agents != nil {
						_, _ = w.Write([]byte(`{"runtime_profiles":[]}`))
						return
					}
					if call <= 2 {
						w.WriteHeader(tc.profileStatus)
						_, _ = w.Write([]byte(tc.body))
						return
					}
					_, _ = w.Write([]byte(`{"runtime_profiles":[{"id":"p-1","display_name":"Custom","protocol_family":"claude","command_name":"custom","enabled":true}]}`))
				case "/api/daemon/register":
					if registers.Add(1) <= tc.failures {
						w.WriteHeader(tc.status)
						_, _ = w.Write([]byte(tc.body))
						return
					}
					_, _ = w.Write([]byte(`{"runtimes":[{"id":"rt-1","provider":"claude"}]}`))
				default:
					_, _ = w.Write([]byte(`{}`))
				}
			}))
			t.Cleanup(server.Close)

			d := freshDaemon(server.URL)
			d.profileLaunchSpecs = make(map[string]profileLaunchSpec)
			d.cfg.Agents = tc.agents
			d.cfg.HandoffSuccessor = true
			// Bounds a regression that would otherwise retry forever.
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			err := runHandoffPreflight(t, ctx, d)
			if (err != nil) != tc.wantErr || ctx.Err() != nil {
				t.Fatalf("startup = %v (context: %v), want error %v", err, ctx.Err(), tc.wantErr)
			}
			if tc.wantErr && !errors.Is(err, errNoWorkspaceRuntimesRegistered) {
				t.Fatalf("startup = %v, want the registration failure", err)
			}
			if got := profiles.Load(); got != tc.wantProfiles {
				t.Errorf("runtime-profile requests = %d, want %d", got, tc.wantProfiles)
			}
			if got := registers.Load(); got != tc.wantRegisters {
				t.Errorf("registrations = %d, want %d", got, tc.wantRegisters)
			}
		})
	}
}
