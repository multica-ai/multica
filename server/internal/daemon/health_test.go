package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/daemon/localenv"
	"github.com/multica-ai/multica/server/internal/daemon/repocache"
	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

func TestHealthHandlerReportsEmptyCLICommitWithoutFallback(t *testing.T) {
	d := &Daemon{
		cfg:        Config{CLIVersion: "v9.9.9", DaemonID: "daemon-test", ServerBaseURL: "https://api.example.test"},
		workspaces: map[string]*workspaceState{},
		logger:     slog.Default(),
	}
	rec := httptest.NewRecorder()
	d.healthHandler(time.Now()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode health response: %v", err)
	}
	if got, present := raw["cli_commit"]; !present || got != "" {
		t.Fatalf("cli_commit: got %v, present %v; want an explicit empty string without version fallback", got, present)
	}
}

func TestHealthHandlerReportsCLICommitAndSameIdentitySnapshot(t *testing.T) {
	for _, commit := range []string{strings.Repeat("a", 40), "", "unknown", "2ae2dbb", "malformed"} {
		t.Run("commit="+commit, func(t *testing.T) {
			d := New(Config{
				WorkspacesRoot: t.TempDir(), CLICommit: commit, CLIVersion: "v9.9.9",
				CodexInheritUserHooks: true, CodexHooksEnvOverride: true,
				Profile: "profile-test", DaemonID: "daemon-test", DeviceName: "device-test",
				ServerBaseURL: "https://api.example.test",
			}, slog.New(slog.NewTextHandler(io.Discard, nil)))
			d.workspaces["workspace-test"] = &workspaceState{runtimeIDs: []string{"runtime-test"}}
			d.ready.Store(true)
			d.activeTasks.Store(2)
			d.runningTasks.Store(1)
			d.resourceWaitTasks.Store(1)
			rec := httptest.NewRecorder()
			d.healthHandler(time.Now()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
			if rec.Code != http.StatusOK {
				t.Fatalf("health status: got %d, want 200", rec.Code)
			}
			var raw map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
				t.Fatalf("decode raw health response: %v", err)
			}
			for key, want := range map[string]any{
				"codex_inherit_user_hooks": true, "codex_hooks_env_override": true,
				"cli_commit": commit, "cli_version": "v9.9.9", "profile": "profile-test",
				"daemon_id": "daemon-test", "server_url": "https://api.example.test",
				"device_name": "device-test", "status": "running", "os": runtime.GOOS,
				"active_task_count": float64(2), "running_task_count": float64(1),
				"resource_wait_task_count": float64(1),
			} {
				if got, present := raw[key]; !present || got != want {
					t.Errorf("%s: got %v, present %v; want %v", key, got, present, want)
				}
			}
			var typed HealthResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &typed); err != nil {
				t.Fatalf("decode typed health response: %v", err)
			}
			if typed.CLICommit != commit || len(typed.Workspaces) != 1 ||
				typed.Workspaces[0].ID != "workspace-test" || len(typed.Workspaces[0].Runtimes) != 1 ||
				typed.Workspaces[0].Runtimes[0] != "runtime-test" {
				t.Fatalf("commit or workspace/runtime projection changed: %+v", typed)
			}
		})
	}
}

func TestHealthHandlerCLICommitIsCopiedAtDaemonConstruction(t *testing.T) {
	cfg := Config{WorkspacesRoot: t.TempDir(), CLICommit: strings.Repeat("a", 40),
		CLIVersion: "v9.9.9", Profile: "profile-test", DaemonID: "daemon-test",
		ServerBaseURL: "https://api.example.test"}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := New(cfg, logger)
	read := func(d *Daemon) HealthResponse {
		t.Helper()
		rec := httptest.NewRecorder()
		d.healthHandler(time.Now()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
		var resp HealthResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode health response: %v", err)
		}
		return resp
	}
	// Changing the input for a later instance cannot change the running instance's build identity.
	cfg.CLICommit = strings.Repeat("b", 40)
	cfg.CLIVersion = "v10.0.0"
	if got := read(d); got.CLICommit != strings.Repeat("a", 40) || got.CLIVersion != "v9.9.9" {
		t.Fatalf("original daemon identity changed: %+v", got)
	}
	if got := read(New(cfg, logger)); got.CLICommit != strings.Repeat("b", 40) || got.CLIVersion != "v10.0.0" {
		t.Fatalf("new daemon did not use new build identity: %+v", got)
	}
}

func TestHealthEnvironmentActivity(t *testing.T) {
	d := &Daemon{logger: slog.Default()}
	d.environments = newEnvironmentService(Config{WorkspacesRoot: t.TempDir()}, nil, nil, d.logger)
	read := func() any {
		rec := httptest.NewRecorder()
		d.healthHandler(time.Now()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
		var raw map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
			t.Fatal(err)
		}
		return raw["has_active_environments"]
	}
	if read() != nil {
		t.Fatal("reported idle before adoption")
	}
	d.environments.initialized.Store(true)
	if read() != false {
		t.Fatal("expected explicit idle state")
	}
	d.environments.detected = []localenv.Environment{{State: localenv.StateRunning}}
	if read() != true {
		t.Fatal("missed environment without active runs")
	}
}

func TestHealthHandlerReportsCLIVersionAndTaskCounts(t *testing.T) {
	t.Parallel()

	d := &Daemon{
		cfg: Config{
			CLIVersion:    "v9.9.9",
			DaemonID:      "daemon-test",
			DeviceName:    "dev",
			ServerBaseURL: "http://localhost:8080",
		},
		workspaces: map[string]*workspaceState{},
		logger:     slog.Default(),
	}
	d.activeTasks.Store(2)
	d.runningTasks.Store(1)
	d.resourceWaitTasks.Store(1)
	d.ready.Store(true) // preflight done -> status should be "running"

	req := httptest.NewRequest(http.MethodGet, "/health", nil)
	rec := httptest.NewRecorder()
	d.healthHandler(time.Now()).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	// Decode into a raw map so the test locks in the exact wire-level JSON
	// keys — the desktop TS client depends on snake_case (cli_version,
	// active_task_count), so a silent struct-tag rename must fail here. The
	// execution/wait split is additive: active_task_count keeps its ownership
	// semantics for old clients and restart barriers.
	var raw map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
		t.Fatalf("decode raw response: %v", err)
	}
	if got, want := raw["cli_version"], "v9.9.9"; got != want {
		t.Errorf("cli_version key: got %v, want %q", got, want)
	}
	// JSON numbers decode to float64 through map[string]any.
	if got, want := raw["active_task_count"], float64(2); got != want {
		t.Errorf("active_task_count key: got %v, want %v", got, want)
	}
	if got, want := raw["running_task_count"], float64(1); got != want {
		t.Errorf("running_task_count key: got %v, want %v", got, want)
	}
	if got, want := raw["resource_wait_task_count"], float64(1); got != want {
		t.Errorf("resource_wait_task_count key: got %v, want %v", got, want)
	}
	if got, want := raw["status"], "running"; got != want {
		t.Errorf("status key: got %v, want %q", got, want)
	}
	// The desktop relies on the `os` key (runtime.GOOS) to detect a daemon it
	// can't manage (e.g. Linux-in-WSL behind a Windows desktop). A rename or
	// drop would silently re-break #3916, so lock both the key and its value.
	if got, want := raw["os"], runtime.GOOS; got != want {
		t.Errorf("os key: got %v, want %q", got, want)
	}

	// Also round-trip into the typed struct as a separate check that the
	// field values match, independent of key naming.
	var resp HealthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode typed response: %v", err)
	}
	if resp.CLIVersion != "v9.9.9" {
		t.Errorf("CLIVersion: got %q, want %q", resp.CLIVersion, "v9.9.9")
	}
	if resp.ActiveTaskCount != 2 {
		t.Errorf("ActiveTaskCount: got %d, want 2", resp.ActiveTaskCount)
	}
	if resp.RunningTaskCount != 1 {
		t.Errorf("RunningTaskCount: got %d, want 1", resp.RunningTaskCount)
	}
	if resp.ResourceWaitTaskCount != 1 {
		t.Errorf("ResourceWaitTaskCount: got %d, want 1", resp.ResourceWaitTaskCount)
	}
}

func TestHealthHandlerReportsTerminalReportQueueCountsAndBytes(t *testing.T) {
	d := New(Config{
		WorkspacesRoot: t.TempDir(),
		ServerBaseURL:  "https://api.example.test",
		DaemonID:       "health-terminal-reports",
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	d.ready.Store(true)
	report := terminalTaskReport{kind: terminalTaskReportComplete, taskID: "pending", output: "private output"}
	if err := d.terminalReports.enqueue(report); err != nil {
		t.Fatalf("enqueue pending report: %v", err)
	}
	if err := os.MkdirAll(d.terminalReports.failedDir(), 0o700); err != nil {
		t.Fatalf("create failed queue: %v", err)
	}
	if err := os.WriteFile(filepath.Join(d.terminalReports.failedDir(), "failed.json"), []byte("failed payload"), 0o600); err != nil {
		t.Fatalf("write failed report: %v", err)
	}

	rec := httptest.NewRecorder()
	d.healthHandler(time.Now()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	var resp HealthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode health response: %v", err)
	}
	if resp.PendingTerminalReportCount != 1 || resp.PendingTerminalReportBytes == 0 ||
		resp.FailedTerminalReportCount != 1 || resp.FailedTerminalReportBytes != int64(len("failed payload")) {
		t.Fatalf("terminal report health = pending:%d/%d failed:%d/%d",
			resp.PendingTerminalReportCount, resp.PendingTerminalReportBytes,
			resp.FailedTerminalReportCount, resp.FailedTerminalReportBytes)
	}
}

func TestHealthHandlerRespondsWhileTerminalReportWriteHoldsQueue(t *testing.T) {
	d := New(Config{
		WorkspacesRoot: t.TempDir(),
		ServerBaseURL:  "https://api.example.test",
		DaemonID:       "health-terminal-report-lock",
	}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	d.ready.Store(true)
	if err := d.terminalReports.enqueue(terminalTaskReport{
		kind: terminalTaskReportComplete, taskID: "pending",
	}); err != nil {
		t.Fatalf("enqueue pending report: %v", err)
	}

	handler := d.healthHandler(time.Now())
	probe := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
		return rec
	}
	want := probe()

	// Queue writes hold this lock across file and directory syncs.
	d.terminalReports.mu.Lock()
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() { result <- probe() }()
	select {
	case rec := <-result:
		d.terminalReports.mu.Unlock()
		var resp, previous HealthResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode health response: %v", err)
		}
		if err := json.Unmarshal(want.Body.Bytes(), &previous); err != nil {
			t.Fatalf("decode previous health response: %v", err)
		}
		if rec.Code != http.StatusOK || resp.Status != "running" ||
			resp.PendingTerminalReportCount != 1 || resp.PendingTerminalReportBytes != previous.PendingTerminalReportBytes {
			t.Fatalf("health during queue write = HTTP %d %s, pending %d/%d",
				rec.Code, resp.Status, resp.PendingTerminalReportCount, resp.PendingTerminalReportBytes)
		}
	case <-time.After(time.Second):
		d.terminalReports.mu.Unlock()
		<-result
		t.Fatal("health waited for the terminal report queue write")
	}
}

// TestHealthHandlerReportsDeferredReload covers the "while waiting to restart,
// the reason and state are visible" criterion. When trySelfReload has confirmed
// a multica version change but the daemon was busy at the barrier check, the
// only way a user can tell why the daemon is still on the old version is this
// field. It is omitempty, so an idle daemon must not emit the key at all.
func TestHealthHandlerReportsDeferredReload(t *testing.T) {
	t.Parallel()

	newHealthProbe := func(t *testing.T) (*Daemon, func() map[string]any) {
		t.Helper()
		d := &Daemon{
			cfg:        Config{CLIVersion: "0.3.7"},
			workspaces: map[string]*workspaceState{},
			logger:     slog.Default(),
		}
		d.ready.Store(true)
		return d, func() map[string]any {
			rec := httptest.NewRecorder()
			d.healthHandler(time.Now()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
			var raw map[string]any
			if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
				t.Fatalf("decode raw response: %v", err)
			}
			return raw
		}
	}

	t.Run("absent when nothing pending", func(t *testing.T) {
		_, probe := newHealthProbe(t)
		if _, present := probe()["reload_pending_reason"]; present {
			t.Error("reload_pending_reason must be omitted when no restart is pending")
		}
	})

	t.Run("explains a deferred restart", func(t *testing.T) {
		d, probe := newHealthProbe(t)
		d.setReloadPending("multica binary on disk reports 0.3.8, running 0.3.7")

		got, _ := probe()["reload_pending_reason"].(string)
		if !strings.Contains(got, "0.3.8") {
			t.Errorf("reload_pending_reason = %q, want it to name the version on disk", got)
		}
	})
}

// TestHealthHandlerReportsStartingUntilReady pins the liveness/readiness split:
// the health server binds and answers before preflight finishes, but it must
// report "starting" until d.ready is set, and only then "running". Otherwise a
// slow or failing preflight would be misreported to `daemon start` (and the
// desktop) as a fully started daemon.
func TestHealthHandlerReportsStartingUntilReady(t *testing.T) {
	t.Parallel()

	d := &Daemon{
		cfg:        Config{CLIVersion: "v1.0.0"},
		workspaces: map[string]*workspaceState{},
		logger:     slog.Default(),
	}
	handler := d.healthHandler(time.Now())

	readStatus := func() string {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
		var resp HealthResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode response: %v", err)
		}
		return resp.Status
	}

	if got := readStatus(); got != "starting" {
		t.Fatalf("status before ready: got %q, want \"starting\"", got)
	}

	d.ready.Store(true)

	if got := readStatus(); got != "running" {
		t.Fatalf("status after ready: got %q, want \"running\"", got)
	}
}

func TestHealthHandlerActiveTaskCountTracksCounter(t *testing.T) {
	t.Parallel()

	d := &Daemon{
		cfg:        Config{CLIVersion: "v1.0.0"},
		workspaces: map[string]*workspaceState{},
		logger:     slog.Default(),
	}
	handler := d.healthHandler(time.Now())

	// Simulate the pollLoop increment/decrement protocol.
	d.activeTasks.Add(1)
	d.activeTasks.Add(1)
	assertActiveTaskCount(t, handler, 2)

	d.activeTasks.Add(-1)
	assertActiveTaskCount(t, handler, 1)

	d.activeTasks.Add(-1)
	assertActiveTaskCount(t, handler, 0)
}

func TestHealthHandlerReportsRepoCoordinationActivity(t *testing.T) {
	t.Parallel()

	cache := &activityRepoCache{
		activity: repocache.Activity{MaintenanceActive: 1, ForegroundWaiters: 3},
	}
	d := &Daemon{
		cfg:        Config{CLIVersion: "v1.0.0"},
		repoCache:  cache,
		workspaces: map[string]*workspaceState{},
		logger:     slog.Default(),
	}
	rec := httptest.NewRecorder()
	d.healthHandler(time.Now()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))

	var resp HealthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.RepoMaintenanceActive != 1 || resp.RepoCheckoutWaiters != 3 {
		t.Fatalf("repo activity = maintenance:%d waiters:%d, want 1/3", resp.RepoMaintenanceActive, resp.RepoCheckoutWaiters)
	}
}

func TestShutdownHandlerPostCancelsDaemonContext(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	d := &Daemon{cancelFunc: cancel}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/shutdown", nil)
	d.shutdownHandler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}

	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("daemon context was not cancelled after POST /shutdown")
	}
}

func TestShutdownHandlerRejectsNonPost(t *testing.T) {
	t.Parallel()

	cancelled := false
	d := &Daemon{cancelFunc: func() { cancelled = true }}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/shutdown", nil)
	d.shutdownHandler().ServeHTTP(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected 405, got %d", rec.Code)
	}
	// Give the handler's deferred cancel goroutine a moment to fire
	// in case a bug causes it to run anyway.
	time.Sleep(10 * time.Millisecond)
	if cancelled {
		t.Fatal("GET request should not trigger cancellation")
	}
}

func TestHealthHandlerRespondsWhileTaskRepoLookupWaits(t *testing.T) {
	const workspaceID = "ws-health"
	const repoURL = "https://github.com/org/repo.git"
	cache := newBlockingLookupRepoCache("/cache/org/repo.git")
	d := &Daemon{
		cfg: Config{CLIVersion: "v1.0.0"},
		workspaces: map[string]*workspaceState{
			workspaceID: {
				workspaceID:     workspaceID,
				runtimeIDs:      []string{"rt-1"},
				allowedRepoURLs: map[string]struct{}{repoURL: {}},
				taskRepoURLs:    map[string]struct{}{},
			},
		},
		repoCache: cache,
		logger:    slog.Default(),
	}
	defer cache.release()

	registerDone := make(chan struct{})
	go func() {
		d.registerTaskRepos(workspaceID, "task-health", []RepoData{{URL: repoURL}})
		close(registerDone)
	}()
	cache.waitForLookup(t)

	rec := httptest.NewRecorder()
	healthDone := make(chan struct{})
	go func() {
		d.healthHandler(time.Now()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
		close(healthDone)
	}()

	select {
	case <-healthDone:
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
	case <-time.After(time.Second):
		t.Fatal("/health blocked behind task repo cache lookup")
	}

	cache.release()
	select {
	case <-registerDone:
	case <-time.After(time.Second):
		t.Fatal("registerTaskRepos did not unblock after repo lookup finished")
	}
}

func TestRepoCheckoutUsesTaskScopedProjectRefByDefault(t *testing.T) {
	t.Parallel()

	const workspaceID = "ws-checkout"
	const repoURL = "https://github.com/org/repo.git"
	cache := &recordingRepoCache{lookupPath: "/cache/org/repo.git"}
	workDir := t.TempDir()
	d := newRepoCheckoutTestDaemon(t, workspaceID, repoURL, workDir, cache)
	d.registerTaskRepos(workspaceID, "task-1", []RepoData{{URL: repoURL, Ref: "release/v2"}})

	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"url":"` + repoURL + `","workspace_id":"` + workspaceID + `","workdir":"` + workDir + `","agent_name":"Other Agent","task_id":"task-1"}`)
	d.repoCheckoutHandler().ServeHTTP(rec, authorizedRepoCheckoutRequest(body))

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := cache.lastCreateParams().Ref; got != "release/v2" {
		t.Fatalf("CreateWorktree Ref = %q, want release/v2", got)
	}
	if got := cache.lastCreateParams().AgentName; got != "Test Agent" {
		t.Fatalf("CreateWorktree AgentName = %q, want token-bound active agent", got)
	}
}

// A request with no Authorization header can only come from a CLI older than
// repoCheckoutMinCLIVersion, which is a permanent failure. The rejection has to
// say so: the agent sees this string and nothing else (#7520).
func TestRepoCheckoutRejectsMissingTaskCredential(t *testing.T) {
	t.Parallel()

	const workspaceID = "ws-checkout"
	const repoURL = "https://github.com/org/repo.git"
	cache := &recordingRepoCache{lookupPath: "/cache/org/repo.git"}
	workDir := t.TempDir()
	d := newRepoCheckoutTestDaemon(t, workspaceID, repoURL, workDir, cache)
	var logs bytes.Buffer
	d.logger = captureLogger(&logs)

	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"url":"` + repoURL + `","workspace_id":"` + workspaceID + `","workdir":"` + workDir + `","task_id":"task-1"}`)
	d.repoCheckoutHandler().ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/repo/checkout", body))

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := cache.lastCreateParams(); !reflect.DeepEqual(got, repocache.WorktreeParams{}) {
		t.Fatalf("unauthorized checkout reached repo cache: %+v", got)
	}
	for _, want := range []string{
		repoCheckoutMinCLIVersion,
		repoCheckoutListBinariesCommand(),
		"multica update",
		"v1.0.0",
	} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Fatalf("rejection body missing %q: %s", want, rec.Body.String())
		}
	}
	// The endpoint serves Windows and Linux too, so the self-help commands must
	// not be a macOS/Homebrew recipe. `multica update` resolves the install
	// method itself; a literal `brew upgrade` is unrunnable for most readers.
	if strings.Contains(rec.Body.String(), "brew upgrade") {
		t.Fatalf("rejection body hardcodes a platform-specific upgrade command: %s", rec.Body.String())
	}
	// The silent 401 branch is what made this undiagnosable from daemon.log.
	if !strings.Contains(logs.String(), "repo checkout rejected") || !strings.Contains(logs.String(), "no_credential") {
		t.Fatalf("expected a log line naming the reason, got: %s", logs.String())
	}
	// Asserted explicitly so a later downgrade to Debug — filtered out of
	// daemon.log by default — cannot silently pass this test.
	if !strings.Contains(logs.String(), "level=WARN") {
		t.Fatalf("rejection must be logged at WARN, got: %s", logs.String())
	}
}

// A token that no active task owns is a different failure with a different fix,
// so it must not be reported as (or advised like) a stale-CLI problem.
func TestRepoCheckoutRejectsUnknownTaskCredential(t *testing.T) {
	t.Parallel()

	const workspaceID = "ws-checkout"
	const repoURL = "https://github.com/org/repo.git"
	cache := &recordingRepoCache{lookupPath: "/cache/org/repo.git"}
	workDir := t.TempDir()
	d := newRepoCheckoutTestDaemon(t, workspaceID, repoURL, workDir, cache)
	var logs bytes.Buffer
	d.logger = captureLogger(&logs)

	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"url":"` + repoURL + `","workspace_id":"` + workspaceID + `","workdir":"` + workDir + `","task_id":"task-1"}`)
	req := httptest.NewRequest(http.MethodPost, "/repo/checkout", body)
	req.Header.Set("Authorization", "Bearer mat_not_an_active_task")
	d.repoCheckoutHandler().ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := cache.lastCreateParams(); !reflect.DeepEqual(got, repocache.WorktreeParams{}) {
		t.Fatalf("unauthorized checkout reached repo cache: %+v", got)
	}
	if !strings.Contains(rec.Body.String(), "not bound to a task running in this daemon") {
		t.Fatalf("rejection body should explain the task is gone: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "multica update") {
		t.Fatalf("a live CLI must not be told to upgrade: %s", rec.Body.String())
	}
	if !strings.Contains(logs.String(), "unknown_credential") {
		t.Fatalf("expected a WARN naming the reason, got: %s", logs.String())
	}
	// The token is a live task credential and must never reach the log.
	if strings.Contains(logs.String(), "mat_not_an_active_task") {
		t.Fatalf("task credential leaked into daemon.log: %s", logs.String())
	}
}

// The daemon can name where it started from, which narrows the search — but it
// has not probed that file's version, and the daemon explicitly supports the
// binary being replaced out of band. So the message must describe provenance
// and ask the reader to verify, never assert a match.
func TestRepoCheckoutAuthErrorNamesDaemonBinaryWithoutClaimingAMatch(t *testing.T) {
	original := resolveSelfExecutable
	t.Cleanup(func() { resolveSelfExecutable = original })
	resolveSelfExecutable = func() (string, error) { return "/opt/multica/bin/multica", nil }

	d := &Daemon{cfg: Config{CLIVersion: "v0.4.33"}}
	message := d.repoCheckoutAuthErrorMessage(repoCheckoutAuthNoCredential)
	if !strings.Contains(message, "/opt/multica/bin/multica") {
		t.Fatalf("rejection should name the daemon's own binary: %s", message)
	}
	if !strings.Contains(message, "check that copy's version") {
		t.Fatalf("rejection should ask the reader to verify the version: %s", message)
	}
	for _, unwanted := range []string{"version-matched", "matches this daemon"} {
		if strings.Contains(message, unwanted) {
			t.Fatalf("rejection must not assert an unverified version match (%q): %s", unwanted, message)
		}
	}

	resolveSelfExecutable = func() (string, error) { return "", errors.New("unresolvable") }
	if message := d.repoCheckoutAuthErrorMessage(repoCheckoutAuthNoCredential); !strings.Contains(message, repoCheckoutMinCLIVersion) {
		t.Fatalf("rejection must stay useful when the daemon path is unknown: %s", message)
	}
}

// When the daemon already knows its on-disk copy drifted (a reload deferred
// because tasks were running), staying silent would point a version-skew victim
// at a second stale binary.
func TestRepoCheckoutAuthErrorSurfacesDeferredReload(t *testing.T) {
	original := resolveSelfExecutable
	t.Cleanup(func() { resolveSelfExecutable = original })
	resolveSelfExecutable = func() (string, error) { return "/opt/multica/bin/multica", nil }

	d := &Daemon{cfg: Config{CLIVersion: "v0.4.33"}}
	d.setReloadPending("multica binary on disk reports v0.4.20, running v0.4.33")

	message := d.repoCheckoutAuthErrorMessage(repoCheckoutAuthNoCredential)
	if !strings.Contains(message, "on-disk copy has since changed") {
		t.Fatalf("rejection should warn that the daemon's own binary drifted: %s", message)
	}
	if !strings.Contains(message, "reports v0.4.20, running v0.4.33") {
		t.Fatalf("rejection should carry the drift detail the daemon already has: %s", message)
	}
}

func TestRepoCheckoutRejectsAnotherTaskWorkdir(t *testing.T) {
	t.Parallel()

	const workspaceID = "ws-checkout"
	const repoURL = "https://github.com/org/repo.git"
	cache := &recordingRepoCache{lookupPath: "/cache/org/repo.git"}
	workDir := t.TempDir()
	d := newRepoCheckoutTestDaemon(t, workspaceID, repoURL, workDir, cache)
	var logs bytes.Buffer
	d.logger = captureLogger(&logs)
	otherWorkDir := t.TempDir()

	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"url":"` + repoURL + `","workspace_id":"` + workspaceID + `","workdir":"` + otherWorkDir + `","task_id":"task-1"}`)
	d.repoCheckoutHandler().ServeHTTP(rec, authorizedRepoCheckoutRequest(body))

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := cache.lastCreateParams(); !reflect.DeepEqual(got, repocache.WorktreeParams{}) {
		t.Fatalf("cross-task workdir checkout reached repo cache: %+v", got)
	}
	// #8946: a bare "not owned" with nothing in daemon.log hid that the real
	// failure was resolving a junctioned path. The agent and the log both get
	// the reason now.
	if !strings.Contains(rec.Body.String(), "outside the active task workdir") {
		t.Fatalf("rejection body should say why the workdir was refused: %s", rec.Body.String())
	}
	for _, want := range []string{"repo checkout rejected", "workdir_not_owned", "level=WARN"} {
		if !strings.Contains(logs.String(), want) {
			t.Fatalf("rejection log missing %q, got: %s", want, logs.String())
		}
	}
}

// A workdir that cannot be resolved at all is refused, and the refusal names
// the resolution failure instead of reading as an ownership question.
func TestRepoCheckoutRejectsUnresolvableWorkdirWithTheReason(t *testing.T) {
	t.Parallel()

	const workspaceID = "ws-checkout"
	const repoURL = "https://github.com/org/repo.git"
	cache := &recordingRepoCache{lookupPath: "/cache/org/repo.git"}
	workDir := t.TempDir()
	d := newRepoCheckoutTestDaemon(t, workspaceID, repoURL, workDir, cache)
	missing := filepath.Join(workDir, "does-not-exist")

	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"url":"` + repoURL + `","workspace_id":"` + workspaceID + `","workdir":"` + missing + `","task_id":"task-1"}`)
	d.repoCheckoutHandler().ServeHTTP(rec, authorizedRepoCheckoutRequest(body))

	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := cache.lastCreateParams(); !reflect.DeepEqual(got, repocache.WorktreeParams{}) {
		t.Fatalf("unresolvable workdir checkout reached repo cache: %+v", got)
	}
	if !strings.Contains(rec.Body.String(), "resolve requested workdir") {
		t.Fatalf("rejection body should name the resolution failure: %s", rec.Body.String())
	}
}

// repoCheckoutHarness drives the /repo/checkout handler against a real repo
// cache holding every repository in urls, for one task rooted at root.
type repoCheckoutHarness struct {
	d        *Daemon
	root     string
	isolated bool
}

func newRepoCheckoutHarness(t *testing.T, isolated bool, urls ...string) *repoCheckoutHarness {
	t.Helper()
	const workspaceID = "ws-1"
	repos := make([]RepoData, 0, len(urls))
	infos := make([]repocache.RepoInfo, 0, len(urls))
	for _, url := range urls {
		repos = append(repos, RepoData{URL: url})
		infos = append(infos, repocache.RepoInfo{URL: url})
	}
	d := newRepoReadyTestDaemon(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/daemon/workspaces/"+workspaceID+"/repos" {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(WorkspaceReposResponse{WorkspaceID: workspaceID, Repos: repos, ReposVersion: "v1"})
	})
	if err := d.repoCache.Sync(workspaceID, infos); err != nil {
		t.Fatalf("seed repo cache: %v", err)
	}
	d.workspaces[workspaceID] = newWorkspaceState(workspaceID, nil, "v1", repos, nil)
	root := t.TempDir()
	d.registerActiveRepoCheckoutTask("mat_repo_checkout_test", activeRepoCheckoutTask{
		WorkspaceID: workspaceID,
		TaskID:      "task-1",
		AgentName:   "Test Agent",
		WorkDir:     root,
	})
	return &repoCheckoutHarness{d: d, root: root, isolated: isolated}
}

func (h *repoCheckoutHarness) checkout(t *testing.T, url, from string, fresh bool) (int, repocache.WorktreeResult, string) {
	t.Helper()
	req := repoCheckoutRequest{URL: url, WorkspaceID: "ws-1", WorkDir: from, TaskID: "task-1", Fresh: fresh}
	if h.isolated {
		req.CheckoutMode = repoCheckoutModeIsolated
	}
	body, err := json.Marshal(req)
	if err != nil {
		t.Fatalf("encode request: %v", err)
	}
	rec := httptest.NewRecorder()
	h.d.repoCheckoutHandler().ServeHTTP(rec, authorizedRepoCheckoutRequest(bytes.NewReader(body)))
	var result repocache.WorktreeResult
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
			t.Fatalf("decode checkout result: %v", err)
		}
	}
	return rec.Code, result, rec.Body.String()
}

func (h *repoCheckoutHarness) mustCheckout(t *testing.T, url, from string) repocache.WorktreeResult {
	t.Helper()
	status, result, body := h.checkout(t, url, from, false)
	if status != http.StatusOK {
		t.Fatalf("checkout of %s from %s: expected 200, got %d: %s", url, from, status, body)
	}
	return result
}

func runDaemonTestGit(t *testing.T, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@test.com",
		"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@test.com",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %s: %v", args, out, err)
	}
	return strings.TrimSpace(string(out))
}

// createNamedDaemonTestRepo creates a repository whose directory, and so whose
// checkout directory, is named "repo", holding identity.txt = label.
func createNamedDaemonTestRepo(t *testing.T, label string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "repo")
	runDaemonTestGit(t, "init", "-b", "main", path)
	if err := os.WriteFile(filepath.Join(path, "identity.txt"), []byte(label), 0o644); err != nil {
		t.Fatalf("write identity: %v", err)
	}
	runDaemonTestGit(t, "-C", path, "add", "identity.txt")
	runDaemonTestGit(t, "-C", path, "commit", "-m", label)
	return path
}

var repoCheckoutModes = []struct {
	name     string
	isolated bool
}{
	{name: "linked", isolated: false},
	{name: "isolated", isolated: true},
}

// Re-running checkout from inside the checkout it created, as an agent whose
// shell stayed there does, reuses that checkout instead of nesting a new
// worktree on a new branch inside it (MUL-9099).
func TestRepoCheckoutFromInsideExistingCheckoutReusesIt(t *testing.T) {
	t.Parallel()

	for _, mode := range repoCheckoutModes {
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()

			sourceRepo := createDaemonTestRepo(t)
			h := newRepoCheckoutHarness(t, mode.isolated, sourceRepo)
			first := h.mustCheckout(t, sourceRepo, h.root)
			subdir := filepath.Join(first.Path, "server")
			if err := os.Mkdir(subdir, 0o755); err != nil {
				t.Fatalf("mkdir inside checkout: %v", err)
			}

			for _, from := range []string{first.Path, subdir} {
				again := h.mustCheckout(t, sourceRepo, from)
				if again.Path != first.Path || again.BranchName != first.BranchName {
					t.Fatalf("checkout from %s = %s on %s, want the existing %s on %s", from, again.Path, again.BranchName, first.Path, first.BranchName)
				}
				if again.Kept != repocache.KeptTaskBranch {
					t.Fatalf("checkout from %s: Kept = %q, want %q", from, again.Kept, repocache.KeptTaskBranch)
				}
			}
			if _, err := os.Lstat(filepath.Join(first.Path, filepath.Base(first.Path))); !os.IsNotExist(err) {
				t.Fatalf("a checkout was nested inside the existing one (lstat err = %v)", err)
			}
		})
	}
}

// A different repository whose checkout directory has the same name — an
// upstream and its fork — requested from inside the first one's checkout is
// placed inside it as before, and never retargets, resets, or cleans it.
// Re-running either one later, from anywhere inside, reuses its own checkout.
func TestRepoCheckoutOfSameNamedRepoInsideCheckoutLeavesItAlone(t *testing.T) {
	t.Parallel()

	for _, mode := range repoCheckoutModes {
		for _, fresh := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/fresh=%t", mode.name, fresh), func(t *testing.T) {
				t.Parallel()

				a, b := createNamedDaemonTestRepo(t, "repo-A"), createNamedDaemonTestRepo(t, "repo-B")
				h := newRepoCheckoutHarness(t, mode.isolated, a, b)
				first := h.mustCheckout(t, a, h.root)
				originBefore := runDaemonTestGit(t, "-C", first.Path, "remote", "get-url", "origin")
				headBefore := runDaemonTestGit(t, "-C", first.Path, "rev-parse", "HEAD")
				note := filepath.Join(first.Path, "local-work.txt")
				if err := os.WriteFile(note, []byte("keep repo A work"), 0o644); err != nil {
					t.Fatalf("write local work: %v", err)
				}

				status, second, body := h.checkout(t, b, first.Path, fresh)
				if status != http.StatusOK {
					t.Fatalf("checkout of B from inside A: expected 200, got %d: %s", status, body)
				}
				if got := runDaemonTestGit(t, "-C", first.Path, "remote", "get-url", "origin"); got != originBefore {
					t.Errorf("requesting B changed A's origin: %q -> %q", originBefore, got)
				}
				if got := runDaemonTestGit(t, "-C", first.Path, "rev-parse", "HEAD"); got != headBefore {
					t.Errorf("requesting B moved A's HEAD: %s -> %s", headBefore, got)
				}
				if data, err := os.ReadFile(note); err != nil || string(data) != "keep repo A work" {
					t.Errorf("requesting B discarded A's local work: %q %v", data, err)
				}
				if want := filepath.Join(first.Path, "repo"); second.Path != want {
					t.Fatalf("B checkout path = %s, want it placed inside A at %s", second.Path, want)
				}
				if data, err := os.ReadFile(filepath.Join(second.Path, "identity.txt")); err != nil || string(data) != "repo-B" {
					t.Fatalf("B checkout holds the wrong repository: %q %v", data, err)
				}

				// B's checkout sits inside A's; each re-run climbs only out of
				// its own repository's checkout.
				if again := h.mustCheckout(t, b, second.Path); again.Path != second.Path {
					t.Errorf("re-running B from its checkout = %s, want %s", again.Path, second.Path)
				}
				if again := h.mustCheckout(t, a, second.Path); again.Path != first.Path {
					t.Errorf("re-running A from inside B's checkout = %s, want %s", again.Path, first.Path)
				}
			})
		}
	}
}

func TestRepoCheckoutOccupiedPathReportsConflict(t *testing.T) {
	t.Parallel()
	for _, mode := range repoCheckoutModes {
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			sourceRepo := createNamedDaemonTestRepo(t, "source")
			h := newRepoCheckoutHarness(t, mode.isolated, sourceRepo)
			occupied := filepath.Join(h.root, "repo")
			if err := os.Mkdir(occupied, 0o755); err != nil {
				t.Fatal(err)
			}
			note := filepath.Join(occupied, "local-work.txt")
			if err := os.WriteFile(note, []byte("keep local work"), 0o644); err != nil {
				t.Fatal(err)
			}

			status, _, body := h.checkout(t, sourceRepo, h.root, true)
			if status != http.StatusConflict || !strings.Contains(body, "run the checkout from a different directory") {
				t.Fatalf("occupied checkout: got %d %s, want 409 with recovery instructions", status, body)
			}
			if data, err := os.ReadFile(note); err != nil || string(data) != "keep local work" {
				t.Fatalf("checkout changed the existing files: %q, %v", data, err)
			}

			alternate := filepath.Join(h.root, "another-checkout")
			if err := os.Mkdir(alternate, 0o755); err != nil {
				t.Fatal(err)
			}
			h.mustCheckout(t, sourceRepo, alternate)
		})
	}
}

func TestRepoCheckoutDanglingSymlinkReportsConflict(t *testing.T) {
	t.Parallel()
	for _, mode := range repoCheckoutModes {
		t.Run(mode.name, func(t *testing.T) {
			t.Parallel()
			sourceRepo := createNamedDaemonTestRepo(t, "source")
			h := newRepoCheckoutHarness(t, mode.isolated, sourceRepo)
			destination := filepath.Join(h.root, "repo")
			missingTarget := filepath.Join(h.root, "missing")
			if err := os.Symlink(missingTarget, destination); err != nil {
				if runtime.GOOS == "windows" {
					t.Skipf("symlink unavailable: %v", err)
				}
				t.Fatal(err)
			}

			status, _, body := h.checkout(t, sourceRepo, h.root, true)
			if status != http.StatusConflict || !strings.Contains(body, "run the checkout from a different directory") {
				t.Errorf("dangling checkout link: got %d %s, want 409 with recovery instructions", status, body)
			}
			if got, err := os.Readlink(destination); err != nil || got != missingTarget {
				t.Fatalf("checkout changed the destination link: got %q (%v), want %q", got, err, missingTarget)
			}
			if _, err := os.Stat(missingTarget); !os.IsNotExist(err) {
				t.Fatalf("checkout should leave the target absent, got %v", err)
			}
		})
	}
}

func TestRepoCheckoutExplicitRefOverridesProjectDefault(t *testing.T) {
	t.Parallel()

	const workspaceID = "ws-checkout"
	const repoURL = "https://github.com/org/repo.git"
	cache := &recordingRepoCache{lookupPath: "/cache/org/repo.git"}
	workDir := t.TempDir()
	d := newRepoCheckoutTestDaemon(t, workspaceID, repoURL, workDir, cache)
	d.registerTaskRepos(workspaceID, "task-1", []RepoData{{URL: repoURL, Ref: "release/v2"}})

	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"url":"` + repoURL + `","workspace_id":"` + workspaceID + `","workdir":"` + workDir + `","task_id":"task-1","ref":"hotfix"}`)
	d.repoCheckoutHandler().ServeHTTP(rec, authorizedRepoCheckoutRequest(body))

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := cache.lastCreateParams().Ref; got != "hotfix" {
		t.Fatalf("CreateWorktree Ref = %q, want explicit hotfix", got)
	}
}

func TestRepoCheckoutForwardsIsolatedMode(t *testing.T) {
	t.Parallel()

	const workspaceID = "ws-checkout"
	const repoURL = "https://github.com/org/repo.git"
	cache := &recordingRepoCache{lookupPath: "/cache/org/repo.git"}
	workDir := t.TempDir()
	d := newRepoCheckoutTestDaemon(t, workspaceID, repoURL, workDir, cache)

	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"url":"` + repoURL + `","workspace_id":"` + workspaceID + `","workdir":"` + workDir + `","task_id":"task-1","checkout_mode":"isolated"}`)
	d.repoCheckoutHandler().ServeHTTP(rec, authorizedRepoCheckoutRequest(body))

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if !cache.lastCreateParams().IsolatedGitMetadata {
		t.Fatal("isolated checkout_mode was not forwarded to repo cache")
	}
}

func TestRepoCheckoutForwardsFresh(t *testing.T) {
	t.Parallel()

	const workspaceID = "ws-checkout"
	const repoURL = "https://github.com/org/repo.git"
	cache := &recordingRepoCache{lookupPath: "/cache/org/repo.git"}
	workDir := t.TempDir()
	d := newRepoCheckoutTestDaemon(t, workspaceID, repoURL, workDir, cache)

	for _, tc := range []struct {
		body string
		want bool
	}{
		{body: `{"url":"` + repoURL + `","workspace_id":"` + workspaceID + `","workdir":"` + workDir + `","task_id":"task-1"}`, want: false},
		{body: `{"url":"` + repoURL + `","workspace_id":"` + workspaceID + `","workdir":"` + workDir + `","task_id":"task-1","fresh":true}`, want: true},
	} {
		rec := httptest.NewRecorder()
		d.repoCheckoutHandler().ServeHTTP(rec, authorizedRepoCheckoutRequest(strings.NewReader(tc.body)))
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
		}
		if got := cache.lastCreateParams().Fresh; got != tc.want {
			t.Fatalf("CreateWorktree Fresh = %v, want %v for %s", got, tc.want, tc.body)
		}
	}
}

func TestRepoCheckoutRejectsUnknownMode(t *testing.T) {
	t.Parallel()

	const workspaceID = "ws-checkout"
	const repoURL = "https://github.com/org/repo.git"
	cache := &recordingRepoCache{lookupPath: "/cache/org/repo.git"}
	workDir := t.TempDir()
	d := newRepoCheckoutTestDaemon(t, workspaceID, repoURL, workDir, cache)

	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"url":"` + repoURL + `","workspace_id":"` + workspaceID + `","workdir":"` + workDir + `","task_id":"task-1","checkout_mode":"unsafe"}`)
	d.repoCheckoutHandler().ServeHTTP(rec, authorizedRepoCheckoutRequest(body))

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := cache.lastCreateParams(); !reflect.DeepEqual(got, repocache.WorktreeParams{}) {
		t.Fatalf("invalid checkout mode reached repo cache: %+v", got)
	}
}

func TestRepoCheckoutReturnsRetryableBusyToCapableClient(t *testing.T) {
	t.Parallel()

	const workspaceID = "ws-checkout"
	const repoURL = "https://github.com/org/repo.git"
	cache := &busyRepoCache{recordingRepoCache: recordingRepoCache{lookupPath: "/cache/org/repo.git"}}
	workDir := t.TempDir()
	d := newRepoCheckoutTestDaemon(t, workspaceID, repoURL, workDir, cache)

	rec := httptest.NewRecorder()
	body := strings.NewReader(`{"url":"` + repoURL + `","workspace_id":"` + workspaceID + `","workdir":"` + workDir + `","task_id":"task-1","retry_busy":true}`)
	d.repoCheckoutHandler().ServeHTTP(rec, authorizedRepoCheckoutRequest(body))

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Retry-After"); got != "2" {
		t.Fatalf("Retry-After = %q, want 2", got)
	}
	if got := rec.Header().Get(repoCheckoutRetryHeader); got != repoCheckoutRetryValueBusy {
		t.Fatalf("%s = %q, want %q", repoCheckoutRetryHeader, got, repoCheckoutRetryValueBusy)
	}
	if got := cache.lastCreateParams().LockWaitTimeout; got != repoCheckoutLockWaitTimeout {
		t.Fatalf("lock wait timeout = %s, want %s", got, repoCheckoutLockWaitTimeout)
	}
}

func newRepoCheckoutTestDaemon(t *testing.T, workspaceID, repoURL, workDir string, cache repoCacheBackend) *Daemon {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/daemon/workspaces/"+workspaceID+"/repos" {
			http.NotFound(w, r)
			return
		}
		json.NewEncoder(w).Encode(WorkspaceReposResponse{
			WorkspaceID:  workspaceID,
			Repos:        []RepoData{{URL: repoURL}},
			ReposVersion: "v1",
		})
	}))
	t.Cleanup(srv.Close)
	d := &Daemon{
		cfg:       Config{CLIVersion: "v1.0.0"},
		client:    NewClient(srv.URL),
		repoCache: cache,
		workspaces: map[string]*workspaceState{
			workspaceID: newWorkspaceState(workspaceID, nil, "", []RepoData{{URL: repoURL}}, nil),
		},
		logger: slog.Default(),
	}
	d.registerActiveRepoCheckoutTask("mat_repo_checkout_test", activeRepoCheckoutTask{
		WorkspaceID: workspaceID,
		TaskID:      "task-1",
		AgentID:     "agent-1",
		AgentName:   "Test Agent",
		WorkDir:     workDir,
	})
	return d
}

func authorizedRepoCheckoutRequest(body io.Reader) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/repo/checkout", body)
	req.Header.Set("Authorization", "Bearer mat_repo_checkout_test")
	return req
}

type busyRepoCache struct {
	recordingRepoCache
}

type activityRepoCache struct {
	recordingRepoCache
	activity repocache.Activity
}

func (c *activityRepoCache) Activity() repocache.Activity { return c.activity }

func (c *busyRepoCache) CreateWorktreeContext(_ context.Context, params repocache.WorktreeParams) (*repocache.WorktreeResult, error) {
	c.mu.Lock()
	c.params = append(c.params, params)
	c.mu.Unlock()
	return nil, repocache.ErrRepoBusy
}

type blockingLookupRepoCache struct {
	path          string
	lookupSeen    chan struct{}
	releaseLookup chan struct{}
	releaseOnce   sync.Once
}

func newBlockingLookupRepoCache(path string) *blockingLookupRepoCache {
	return &blockingLookupRepoCache{
		path:          path,
		lookupSeen:    make(chan struct{}),
		releaseLookup: make(chan struct{}),
	}
}

func (c *blockingLookupRepoCache) BarePath(_, _ string) string {
	return ""
}

func (c *blockingLookupRepoCache) Lookup(_, _ string) string {
	select {
	case <-c.lookupSeen:
	default:
		close(c.lookupSeen)
	}
	<-c.releaseLookup
	return c.path
}

func (c *blockingLookupRepoCache) Sync(string, []repocache.RepoInfo) error {
	return nil
}

func (c *blockingLookupRepoCache) WithRepoLock(_ string, fn func() error) error {
	return fn()
}

func (c *blockingLookupRepoCache) CreateWorktree(repocache.WorktreeParams) (*repocache.WorktreeResult, error) {
	return nil, nil
}

type recordingRepoCache struct {
	lookupPath string
	mu         sync.Mutex
	params     []repocache.WorktreeParams
}

func (c *recordingRepoCache) Lookup(_, _ string) string {
	return c.lookupPath
}

func (c *recordingRepoCache) BarePath(_, _ string) string {
	return c.lookupPath
}

func (c *recordingRepoCache) Sync(string, []repocache.RepoInfo) error {
	return nil
}

func (c *recordingRepoCache) WithRepoLock(_ string, fn func() error) error {
	return fn()
}

func (c *recordingRepoCache) CreateWorktree(params repocache.WorktreeParams) (*repocache.WorktreeResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.params = append(c.params, params)
	return &repocache.WorktreeResult{Path: params.WorkDir, BranchName: "agent/test"}, nil
}

func (c *recordingRepoCache) lastCreateParams() repocache.WorktreeParams {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.params) == 0 {
		return repocache.WorktreeParams{}
	}
	return c.params[len(c.params)-1]
}

func (c *blockingLookupRepoCache) waitForLookup(t *testing.T) {
	t.Helper()
	select {
	case <-c.lookupSeen:
	case <-time.After(time.Second):
		t.Fatal("registerTaskRepos did not call repo lookup")
	}
}

func (c *blockingLookupRepoCache) release() {
	c.releaseOnce.Do(func() {
		close(c.releaseLookup)
	})
}

func assertActiveTaskCount(t *testing.T, h http.HandlerFunc, want int64) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	var resp HealthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.ActiveTaskCount != want {
		t.Errorf("active_task_count: got %d, want %d", resp.ActiveTaskCount, want)
	}
}

// The health port is a hash of the profile name, so distinct names collide and
// a caller cannot otherwise tell whose daemon answered. These pin the wire
// contract the CLI's collision check depends on (#6694).
func TestHealthHandlerReportsProfileIdentity(t *testing.T) {
	t.Parallel()

	rawHealth := func(t *testing.T, cfg Config) map[string]any {
		t.Helper()
		d := &Daemon{cfg: cfg, workspaces: map[string]*workspaceState{}, logger: slog.Default()}
		d.ready.Store(true)

		rec := httptest.NewRecorder()
		d.healthHandler(time.Now()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("expected 200, got %d", rec.Code)
		}
		var raw map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &raw); err != nil {
			t.Fatalf("decode raw response: %v", err)
		}
		return raw
	}

	t.Run("named profile reports its name", func(t *testing.T) {
		t.Parallel()
		raw := rawHealth(t, Config{Profile: "desktop-api.multica.ai", LaunchedBy: "desktop"})
		if got, want := raw["profile"], "desktop-api.multica.ai"; got != want {
			t.Errorf("profile key: got %v, want %q", got, want)
		}
		if got, want := raw["launched_by"], "desktop"; got != want {
			t.Errorf("launched_by key: got %v, want %q", got, want)
		}
	})

	// The empty string is the default profile identifying itself. It has to
	// stay on the wire: a caller distinguishes "I am the default daemon" from
	// "I am too old to say" by whether the key is present at all, so omitempty
	// here would make every default daemon look unidentifiable.
	t.Run("default profile still emits the key", func(t *testing.T) {
		t.Parallel()
		raw := rawHealth(t, Config{Profile: ""})
		got, ok := raw["profile"]
		if !ok {
			t.Fatal("profile key missing for the default profile; it must be present and empty")
		}
		if got != "" {
			t.Errorf("profile key: got %v, want the empty string", got)
		}
	})

	// launched_by is display-only, so absence and empty mean the same thing
	// and omitempty keeps a standalone daemon's payload unchanged.
	t.Run("standalone daemon omits launched_by", func(t *testing.T) {
		t.Parallel()
		raw := rawHealth(t, Config{Profile: "dev"})
		if _, ok := raw["launched_by"]; ok {
			t.Errorf("launched_by should be omitted for a standalone daemon, got %v", raw["launched_by"])
		}
	})
}

func TestHealthHandlerTaskSummaries(t *testing.T) {
	t.Parallel()

	d := &Daemon{
		cfg:        Config{DaemonID: "d-1", DeviceName: "MacBook"},
		workspaces: map[string]*workspaceState{},
		logger:     slog.Default(),
	}
	d.ready.Store(true)

	// Issue task with identifier + title.
	d.beginActiveTaskSummary(Task{
		ID:              "task-issue",
		IssueID:         "issue-1",
		IssueIdentifier: "MUL-10894",
		ThreadName:      "Optimize   menu bar   app",
		WorkspaceSlug:   "multica-ai",
		Agent:           &AgentData{Name: "Lambda"},
	}, "claude")

	// Untitled chat task where ThreadName fell back to ChatMessage: raw message
	// text must NOT leak on /health.
	d.beginActiveTaskSummary(Task{
		ID:            "task-chat-untitled",
		ChatSessionID: "chat-1",
		ThreadName:    "secret prompt body",
		ChatMessage:   "secret prompt body",
		WorkspaceSlug: "multica-ai",
		Agent:         &AgentData{Name: "Xeon"},
	}, "codex")

	// Quick-create task: raw prompt must NOT leak on /health.
	d.beginActiveTaskSummary(Task{
		ID:                "task-qc",
		QuickCreatePrompt: "private quick create prompt",
		WorkspaceSlug:     "multica-ai",
		Agent:             &AgentData{Name: "Emacs"},
	}, "claude")

	d.setActiveTaskPhase("task-issue", healthTaskPhaseWaitingDir)

	rec := httptest.NewRecorder()
	d.healthHandler(time.Now()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	var resp HealthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(resp.ActiveTasks) != 3 {
		t.Fatalf("active_tasks len = %d, want 3", len(resp.ActiveTasks))
	}
	byID := map[string]HealthTaskSummary{}
	for _, item := range resp.ActiveTasks {
		byID[item.TaskID] = item
	}
	issueTask := byID["task-issue"]
	if issueTask.Kind != "issue" || issueTask.IssueIdentifier != "MUL-10894" || issueTask.Title != "Optimize menu bar app" || issueTask.Phase != healthTaskPhaseWaitingDir || issueTask.Provider != "claude" {
		t.Errorf("unexpected issue summary: %+v", issueTask)
	}
	if got := byID["task-chat-untitled"].Title; got != "" {
		t.Errorf("untitled chat task leaked raw message as title: %q", got)
	}
	if got := byID["task-qc"].Title; got != "" {
		t.Errorf("quick_create task leaked raw prompt as title: %q", got)
	}

	// Finish more than maxRecentHealthTasks to verify ring cap & newest-first order.
	d.finishActiveTaskSummary("task-issue", "completed")
	d.finishActiveTaskSummary("task-chat-untitled", "failed")
	d.finishActiveTaskSummary("task-qc", "") // rejected claim should not enter recent list

	for i := 0; i < maxRecentHealthTasks+2; i++ {
		id := fmt.Sprintf("task-extra-%d", i)
		d.beginActiveTaskSummary(Task{
			ID:         id,
			IssueID:    "i",
			ThreadName: id,
			Agent:      &AgentData{Name: "Lambda"},
		}, "claude")
		d.finishActiveTaskSummary(id, "completed")
	}

	active, recent := d.snapshotTaskSummaries()
	if len(active) != 0 {
		t.Errorf("expected 0 active after finish, got %d", len(active))
	}
	if len(recent) != maxRecentHealthTasks {
		t.Fatalf("expected %d recent tasks, got %d", maxRecentHealthTasks, len(recent))
	}
	if recent[0].TaskID != fmt.Sprintf("task-extra-%d", maxRecentHealthTasks+1) {
		t.Errorf("newest recent task = %q, want %q", recent[0].TaskID, fmt.Sprintf("task-extra-%d", maxRecentHealthTasks+1))
	}
}

func TestHandleTask_RecentTaskSummaryPhase(t *testing.T) {
	t.Parallel()
	cleanupReason := taskfailure.ReasonProcessCleanupUnconfirmed.String()
	cases := []struct {
		name, status, reason, wantEndpoint, wantReason, wantPhase string
		runErr                                                    error
		shutdown                                                  bool
	}{
		{"completed", "completed", "", "/complete", "", "completed", nil, false},
		{"blocked generic failure", "blocked", "", "/fail", "", "failed", nil, false},
		{"blocked timeout during shutdown", "blocked", "timeout", "/fail", "timeout", "failed", nil, true},
		{"blocked idle watchdog", "blocked", "idle_watchdog", "/fail", "idle_watchdog", "failed", nil, false},
		{"blocked cleanup unconfirmed with error", "blocked", cleanupReason, "/fail", cleanupReason, "failed", errors.New("worktree finalize failed"), false},
		{"explicit cancelled", "cancelled", "", "/fail", "cancelled", "cancelled", nil, false},
		{"shutdown runtime recovery", "cancelled", "", "/fail", "runtime_recovery", "cancelled", nil, true},
		{"unknown status fails closed", "stalled", "", "/fail", "", "failed", nil, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var (
				mu       sync.Mutex
				endpoint string
				payload  map[string]any
			)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.HasSuffix(r.URL.Path, "/status") {
					w.Header().Set("Content-Type", "application/json")
					_ = json.NewEncoder(w).Encode(map[string]string{"status": "running"})
					return
				}
				mu.Lock()
				endpoint = r.URL.Path
				_ = json.NewDecoder(r.Body).Decode(&payload)
				mu.Unlock()
				w.WriteHeader(http.StatusOK)
			}))
			defer srv.Close()
			d := &Daemon{
				client:             NewClient(srv.URL),
				logger:             slog.New(slog.NewTextHandler(io.Discard, nil)),
				runtimeIndex:       map[string]Runtime{"rt": {ID: "rt", Provider: "codex"}},
				cancelPollInterval: time.Hour,
			}
			d.runner = taskRunnerFunc(func(runCtx context.Context, _ Task, _ string, _ int, _ *slog.Logger) (TaskResult, error) {
				if tc.shutdown {
					cancel()
					<-runCtx.Done()
				}
				return TaskResult{Status: tc.status, FailureReason: tc.reason}, tc.runErr
			})
			d.handleTask(ctx, Task{ID: "task-1", RuntimeID: "rt"}, newTestTaskSlot(0))
			mu.Lock()
			gotEndpoint, gotReason := endpoint, payload["failure_reason"]
			mu.Unlock()
			if !strings.HasSuffix(gotEndpoint, tc.wantEndpoint) {
				t.Fatalf("endpoint = %q, want suffix %q", gotEndpoint, tc.wantEndpoint)
			}
			if tc.wantReason != "" && gotReason != tc.wantReason {
				t.Fatalf("failure_reason = %v, want %q", gotReason, tc.wantReason)
			}
			rec := httptest.NewRecorder()
			d.healthHandler(time.Now()).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
			var resp HealthResponse
			if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &resp) != nil {
				t.Fatalf("health status=%d body=%s", rec.Code, rec.Body.String())
			}
			if len(resp.ActiveTasks) != 0 || len(resp.RecentTasks) != 1 || resp.RecentTasks[0].TaskID != "task-1" {
				t.Fatalf("unexpected /health summaries: active=%+v recent=%+v", resp.ActiveTasks, resp.RecentTasks)
			}
			if got := resp.RecentTasks[0].Phase; got != tc.wantPhase {
				t.Errorf("recent_tasks[0].phase = %q, want %q", got, tc.wantPhase)
			}
		})
	}
}
