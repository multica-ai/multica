package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// reconcileVersionServer fakes the three endpoints a reconnect reconcile reads.
// The listing carries the versions (with an ETag, like the real handler), and
// failRepos / failProfiles make the next N re-reads fail; failProfileCall
// fails only that (1-based) runtime-profiles request.
type reconcileVersionServer struct {
	workspaceID string

	mu              sync.Mutex
	configVersion   string
	profilesVersion string
	settings        string
	profiles        []RuntimeProfile
	failList        int
	failRepos       int
	failProfiles    int
	failProfileCall int32

	listCalls    atomic.Int32
	repoCalls    atomic.Int32
	profileCalls atomic.Int32
}

func (s *reconcileVersionServer) set(fn func(s *reconcileVersionServer)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(s)
}

func (s *reconcileVersionServer) take(counter *int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if *counter > 0 {
		*counter--
		return true
	}
	return false
}

func (s *reconcileVersionServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/api/daemon/workspaces":
		s.listCalls.Add(1)
		if s.take(&s.failList) {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		s.mu.Lock()
		info := WorkspaceInfo{ID: s.workspaceID, Name: "ws", ConfigVersion: s.configVersion, RuntimeProfilesVersion: s.profilesVersion}
		s.mu.Unlock()
		etag := `W/"` + info.ConfigVersion + "/" + info.RuntimeProfilesVersion + `"`
		if r.Header.Get("If-None-Match") == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("ETag", etag)
		_ = json.NewEncoder(w).Encode([]WorkspaceInfo{info})
	case "/api/daemon/workspaces/" + s.workspaceID + "/repos":
		s.repoCalls.Add(1)
		if s.take(&s.failRepos) {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		s.mu.Lock()
		settings := s.settings
		s.mu.Unlock()
		_ = json.NewEncoder(w).Encode(WorkspaceReposResponse{WorkspaceID: s.workspaceID, Settings: json.RawMessage(settings)})
	case "/api/daemon/workspaces/" + s.workspaceID + "/runtime-profiles":
		call := s.profileCalls.Add(1)
		s.mu.Lock()
		failThisCall := call == s.failProfileCall
		profiles := s.profiles
		s.mu.Unlock()
		if s.take(&s.failProfiles) || failThisCall {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		_ = json.NewEncoder(w).Encode(RuntimeProfilesResponse{WorkspaceID: s.workspaceID, RuntimeProfiles: profiles})
	case "/api/daemon/deregister":
		w.WriteHeader(http.StatusOK)
	default:
		http.NotFound(w, r)
	}
}

func newReconcileVersionFixture(t *testing.T, configVersion, profilesVersion string) (*Daemon, *reconcileVersionServer) {
	t.Helper()
	fake := &reconcileVersionServer{
		workspaceID:     "ws-1",
		configVersion:   configVersion,
		profilesVersion: profilesVersion,
		settings:        `{"co_authored_by_enabled":true}`,
	}
	srv := httptest.NewServer(fake)
	t.Cleanup(srv.Close)

	d := freshDaemon(srv.URL)
	// A tracked workspace with a live runtime, so the sync neither registers
	// nor recovers it — only the reconcile half can make requests.
	d.workspaces[fake.workspaceID] = newWorkspaceState(fake.workspaceID, []string{"rt-1"}, "", nil, json.RawMessage(`{"co_authored_by_enabled":true}`))
	d.workspaces[fake.workspaceID].profileSetSig = profileSetSignature(nil)
	d.runtimeIndex["rt-1"] = Runtime{ID: "rt-1", Provider: "codex"}
	return d, fake
}

func (s *reconcileVersionServer) wantCalls(t *testing.T, step string, repos, profiles int32) {
	t.Helper()
	if got := s.repoCalls.Load(); got != repos {
		t.Errorf("%s: repos fetched %d times, want %d", step, got, repos)
	}
	if got := s.profileCalls.Load(); got != profiles {
		t.Errorf("%s: runtime-profiles fetched %d times, want %d", step, got, profiles)
	}
}

func reconcileOnce(t *testing.T, d *Daemon) {
	t.Helper()
	if err := d.syncWorkspacesFromAPI(context.Background(), true); err != nil {
		t.Fatalf("syncWorkspacesFromAPI: %v", err)
	}
}

// A reconnect only re-reads what the server reports changed since the daemon
// last reconciled it (MUL-11124): unchanged versions — including a 304 on the
// listing — cost no repos or runtime-profiles request, and each version only
// triggers its own re-read.
func TestSyncWorkspacesReconcileSkipsUnchangedVersions(t *testing.T) {
	t.Parallel()
	d, fake := newReconcileVersionFixture(t, "cfg-1", "prof-1")

	reconcileOnce(t, d)
	fake.wantCalls(t, "first reconcile", 1, 1)

	reconcileOnce(t, d)
	fake.wantCalls(t, "unchanged reconcile", 1, 1)

	fake.set(func(s *reconcileVersionServer) {
		s.configVersion = "cfg-2"
		s.settings = `{"co_authored_by_enabled":false}`
	})
	reconcileOnce(t, d)
	fake.wantCalls(t, "config changed", 2, 1)
	if d.workspaceCoAuthoredByEnabled(fake.workspaceID) {
		t.Error("settings changed while offline were not applied on reconcile")
	}

	fake.set(func(s *reconcileVersionServer) { s.profilesVersion = "prof-2" })
	reconcileOnce(t, d)
	fake.wantCalls(t, "profiles changed", 2, 2)

	reconcileOnce(t, d)
	fake.wantCalls(t, "unchanged again", 2, 2)
}

// A failed re-read must not record the version, or every later reconcile
// would skip the workspace and the change would stay lost.
func TestSyncWorkspacesReconcileRetriesFailedRefresh(t *testing.T) {
	t.Parallel()
	d, fake := newReconcileVersionFixture(t, "cfg-1", "prof-1")
	fake.set(func(s *reconcileVersionServer) {
		s.failRepos = 1
		s.failProfiles = 1
	})

	reconcileOnce(t, d)
	fake.wantCalls(t, "failed reconcile", 1, 1)

	reconcileOnce(t, d)
	fake.wantCalls(t, "retry", 2, 2)

	reconcileOnce(t, d)
	fake.wantCalls(t, "after successful retry", 2, 2)
}

// The profiles version can return to an earlier value: deleting the profile a
// change notification added restores the old set. If the daemon applied that
// notification, its profile set no longer matches what the version stood for,
// so the reconcile must re-read instead of trusting the version.
func TestSyncWorkspacesReconcileRereadsProfilesChangedByNotification(t *testing.T) {
	t.Parallel()
	d, fake := newReconcileVersionFixture(t, "cfg-1", "prof-1")

	reconcileOnce(t, d)
	fake.wantCalls(t, "first reconcile", 1, 1)

	// What applying a change notification leaves behind.
	d.mu.Lock()
	d.workspaces[fake.workspaceID].profileSetSig = "sig-after-notification"
	d.mu.Unlock()

	// The re-read sees drift and re-registers (fetching profiles again), which
	// this fake does not serve; only that the re-read happened matters here.
	_ = d.syncWorkspacesFromAPI(context.Background(), true)
	if got := fake.profileCalls.Load(); got < 2 {
		t.Fatalf("reconcile after notification fetched runtime-profiles %d times in total, want a re-read", got)
	}
}

// A drift re-register whose own profile fetch fails still returns nil, but
// keeps the previous profileSetSig so the next refresh retries. The reconcile
// must not record the version then, or every later reconnect would skip that
// retry and the drift would never converge.
func TestSyncWorkspacesReconcileDoesNotRecordUnconvergedDrift(t *testing.T) {
	t.Parallel()
	d, fake := newReconcileVersionFixture(t, "cfg-1", "prof-2")
	fake.set(func(s *reconcileVersionServer) {
		s.profiles = []RuntimeProfile{{ID: "p-1", ProtocolFamily: "codex", CommandName: "missing-codex", Enabled: true}}
		// Call 1 is the reconcile's fetch (sees drift), call 2 the re-register's.
		s.failProfileCall = 2
	})

	// Drive the reconcile step alone: the full sync would follow the
	// re-register's convergence to zero runtimes with its own recovery.
	ctx := context.Background()
	d.reconcileTrackedWorkspace(ctx, ctx, WorkspaceInfo{ID: fake.workspaceID, ConfigVersion: "cfg-1", RuntimeProfilesVersion: "prof-2"})
	if got := fake.profileCalls.Load(); got != 2 {
		t.Fatalf("runtime-profiles fetched %d times, want the reconcile's and the re-register's", got)
	}

	d.mu.Lock()
	ws := d.workspaces[fake.workspaceID]
	sig, recorded := ws.profileSetSig, ws.reconciledProfilesVersion
	d.mu.Unlock()
	if sig != profileSetSignature(nil) {
		t.Fatalf("profileSetSig moved to %q although the re-register's fetch failed", sig)
	}
	if recorded == "prof-2" {
		t.Fatal("reconcile recorded the profiles version although the drift did not converge; later reconnects would skip the retry")
	}
}

// A server that lists no versions keeps the full re-read on every reconcile.
func TestSyncWorkspacesReconcileWithoutVersionsAlwaysRefreshes(t *testing.T) {
	t.Parallel()
	d, fake := newReconcileVersionFixture(t, "", "")

	reconcileOnce(t, d)
	reconcileOnce(t, d)
	fake.wantCalls(t, "two reconciles against an older server", 2, 2)
}

// A reconnect whose workspace listing fails never reaches the tracked
// workspaces. The next sync — here a workspace-change hint, which on its own
// never reads runtime profiles — must run the owed reconcile.
func TestWorkspaceSyncLoop_FailedReconcileIsRetriedOnNextSync(t *testing.T) {
	t.Parallel()
	d, fake := newReconcileVersionFixture(t, "cfg-1", "prof-1")
	fake.set(func(s *reconcileVersionServer) { s.failList = 1 })
	d.reconcile = newReconcileBroadcaster()
	d.reconcile.minBroadcastInterval = 0
	d.workspaceChanges = newWorkspaceChangeSignal()

	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	loopDone := make(chan struct{})
	go func() {
		defer close(loopDone)
		d.workspaceSyncLoop(ctx)
	}()
	waitFor := func(what string, cond func() bool) {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) && !cond() {
			time.Sleep(10 * time.Millisecond)
		}
		if !cond() {
			cancel()
			<-loopDone
			t.Fatalf("timed out waiting for %s", what)
		}
	}

	d.reconcile.broadcast()
	waitFor("the failed reconcile listing", func() bool { return fake.listCalls.Load() >= 1 })
	d.workspaceChanges.broadcast()
	waitFor("the owed reconcile", func() bool { return fake.profileCalls.Load() >= 1 })

	cancel()
	<-loopDone
}
