package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/pkg/protocol"
)

func TestManualRestartHandoff(t *testing.T) {
	const owner = "owner"
	rid := uuid.NewString()
	req := protocol.PendingRestart{ID: strings.Repeat("1", 32), WorkspaceID: "workspace", OwnerID: owner}
	receipt := strings.Repeat("2", 32)
	reports := make(chan protocol.RestartReport, 8)
	var reject atomic.Bool
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/daemon/runtimes/"+rid+"/restart/"+req.ID+"/result" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		var report protocol.RestartReport
		if err := json.NewDecoder(r.Body).Decode(&report); err != nil {
			t.Error(err)
		}
		reports <- report
		if reject.Load() {
			w.WriteHeader(http.StatusConflict)
			return
		}
		json.NewEncoder(w).Encode(protocol.RestartGrant{ID: req.ID, Receipt: receipt})
	}))
	defer api.Close()
	d, calls := newSelfReloadTestDaemon(t, "v1")
	d.client = NewClient(api.URL)
	d.cfg.ServerBaseURL = api.URL
	d.workspaces = map[string]*workspaceState{req.WorkspaceID: {runtimeIDs: []string{rid}}}
	d.ready.Store(true)
	invalid := false
	d.EnableManualRestart(func(_ context.Context, user string) error {
		if user != owner || !d.pauseClaims || !d.updating.Load() {
			t.Fatal("preflight outside idle barrier")
		}
		if invalid {
			return errors.New("invalid login")
		}
		return nil
	}, nil)
	d.handleRestart(rid, req) // wrong boot
	req.InstanceID = d.bootID
	d.handleRestart(uuid.NewString(), req)
	// A claim made before the barrier can still turn into a running task.
	if !d.tryEnterClaim() {
		t.Fatal("claim rejected before restart")
	}
	done := make(chan struct{})
	go func() {
		d.handleRestart(rid, req)
		close(done)
	}()
	waitForServerUpdateBarrier(t, d)
	if d.tryEnterClaim() {
		t.Fatal("new claim passed the barrier")
	}
	d.activeTasks.Store(1)
	d.exitClaim()
	<-done
	if d.waitingRestartRuntime != rid || !d.tryEnterClaim() {
		t.Fatal("busy restart did not restore claims")
	}
	d.exitClaim()
	d.handleRestart(rid, req)
	d.activeTasks.Store(0)
	d.updating.Store(true)
	d.handleRestart(rid, req)
	d.updating.Store(false)
	if d.pauseClaims || calls.Load() != 0 || len(reports) != 0 {
		t.Fatal("ignored boot, busy or update guard")
	}
	d.queuedUpdate = &queuedServerUpdate{id: "another"}
	d.handleRestart(rid, req)
	if (<-reports).Status != "unavailable" {
		t.Fatal("queued update conflict")
	}
	d.queuedUpdate = nil
	target := filepath.Join(t.TempDir(), "multica.exe")
	resolveSelfExecutable = func() (string, error) { return target, nil }
	d.handleRestart(rid, req)
	if (<-reports).Status != "unavailable" || d.pauseClaims {
		t.Fatal("missing binary must keep the old process alive")
	}
	writeTestExecutable(t, target, []byte("fixture"))
	invalid = true
	d.handleRestart(rid, req)
	if (<-reports).Status != "preflight_failed" || d.pauseClaims || d.updating.Load() || calls.Load() != 0 {
		t.Fatal("failed preflight did not resume claims")
	}
	invalid = false
	reject.Store(true)
	d.handleRestart(rid, req)
	if (<-reports).Status != "restarting" || d.pauseClaims || d.updating.Load() || calls.Load() != 0 {
		t.Fatal("cancelled request stopped daemon")
	}
	reject.Store(false)
	d.handleRestart(rid, req)
	d.handleRestart(rid, req)
	if calls.Load() != 1 || !d.updating.Load() || !d.pauseClaims || len(reports) != 1 {
		t.Fatal("must restart exactly once with claims paused")
	}
	<-reports
	handoff := d.RestartHandoff()
	if handoff == nil || handoff.Receipt != receipt {
		t.Fatal("missing handoff")
	}
	next, _ := newSelfReloadTestDaemon(t, "v1")
	next.client = NewClient(api.URL)
	next.cfg.ServerBaseURL = api.URL
	next.EnableManualRestart(nil, handoff)
	next.recordRestartRegistration("other", protocol.RestartRegistration{Registered: 100})
	next.recordRestartRegistration("workspace", protocol.RestartRegistration{Registered: 1, Fallback: []string{"wrapper"}})
	next.confirmRestart(t.Context())
	got := <-reports
	if got.Status != "completed" || got.Receipt != receipt || got.Instance.ID == d.bootID || got.Registration.Registered != 1 || next.fallbackCount() != 1 {
		t.Fatalf("wrong receipt %+v", got)
	}
}

func TestManualRestartNotAdvertisedForDesktopOrStaleHandoff(t *testing.T) {
	d, _ := newSelfReloadTestDaemon(t, "v1")
	d.client = NewClient("http://localhost")
	d.cfg.LaunchedBy = "desktop"
	d.EnableManualRestart(nil, nil)
	if d.client.heartbeatInstance() != nil || d.restartInstance() != nil {
		t.Fatal("desktop accepted CLI restart")
	}
	d.cfg.LaunchedBy = ""
	d.EnableManualRestart(nil, &RestartHandoff{At: time.Now().Add(-time.Hour), Receipt: strings.Repeat("1", 32)})
	if d.previousRestart != nil {
		t.Fatal("stale receipt accepted")
	}
}

func TestManualRestartAcceptsHandoffFromCloudWebsiteAddress(t *testing.T) {
	for previous, want := range map[string]bool{
		"https://multica.ai":         true, // an older CLI's address for the same server
		"https://api.multica.ai":     true,
		"https://staging.multica.ai": false,
		"":                           false,
	} {
		d, _ := newSelfReloadTestDaemon(t, "v1")
		d.client = NewClient("https://api.multica.ai")
		d.cfg.ServerBaseURL = "https://api.multica.ai"
		d.EnableManualRestart(nil, &RestartHandoff{Server: previous, At: time.Now(), Receipt: strings.Repeat("1", 32)})
		if got := d.previousRestart != nil; got != want {
			t.Errorf("handoff from %q accepted = %v, want %v", previous, got, want)
		}
	}
}

func TestRestartRereadsLocalOverrideAndSurfacesFallback(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	stubAgentProbe(t, map[string]AgentEntry{})
	t.Cleanup(stubAgentVersion(t))
	stubLookPath(t, map[string]string{"team-claude": "/fixture/fallback"})
	stubResolveProfileOverridePath(t, map[string]string{"/fixture/old": "/fixture/old", "/fixture/new": "/fixture/new"})
	const p = "restart-test"
	save := func(path string) {
		if err := cli.SaveCLIConfigForProfile(cli.CLIConfig{ProfileCommandOverrides: map[string]string{"custom": path}}, p); err != nil {
			t.Fatal(err)
		}
	}
	profiles := []RuntimeProfile{{ID: "custom", WorkspaceID: "ws-1", DisplayName: "Routing", CommandName: "team-claude", ProtocolFamily: "claude", Visibility: "workspace", Enabled: true}}
	start := func() *Daemon {
		c, err := LoadConfig(Overrides{Profile: p, AllowNoAgents: true, ServerURL: "http://localhost:8080", WorkspacesRoot: t.TempDir()})
		if err != nil {
			t.Fatal(err)
		}
		d := newDriftFixture(t, profiles).daemon
		d.cfg.Agents = c.Agents
		d.cfg.ProfileCommandOverrides = c.ProfileCommandOverrides
		resp, sig, _, err := d.registerRuntimesForWorkspaceLocked(t.Context(), "ws-1")
		if err != nil || len(resp.Runtimes) != 1 {
			t.Fatal("register", err)
		}
		d.workspaces["ws-1"] = newWorkspaceState("ws-1", []string{resp.Runtimes[0].ID}, "", nil, nil)
		d.workspaces["ws-1"].profileSetSig = sig
		for _, r := range resp.Runtimes {
			d.runtimeIndex[r.ID] = r
		}
		return d
	}
	save("/fixture/old")
	first := start()
	save("/fixture/new")
	if err := first.refreshWorkspaceRuntimeProfiles(t.Context(), "ws-1"); err != nil {
		t.Fatal(err)
	}
	current := first.profileLaunchSpecs["custom"].path
	fresh := start().profileLaunchSpecs["custom"].path
	save("/fixture/missing")
	fallbackDaemon := start()
	if fallbackDaemon.fallbackCount() != 1 {
		t.Fatal("missing fallback warning")
	}
	fallback := fallbackDaemon.profileLaunchSpecs["custom"].path
	t.Logf("unchanged server profile + local path edit: live refresh=%s; new config and registration=%s; invalid pinned executable=%s", current, fresh, fallback)
	if current != "/fixture/old" || fresh != "/fixture/new" || fallback != "/fixture/fallback" {
		t.Fatal("unexpected command resolution")
	}
}
