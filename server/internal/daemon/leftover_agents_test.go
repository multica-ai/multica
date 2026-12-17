//go:build linux || darwin

package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

const crashingDaemonEnv = "MULTICA_TEST_CRASHING_DAEMON"

// crashFixture is one daemon identity on one machine: a fake server, a state
// directory and a fake agent CLI that keeps working until it is stopped.
type crashFixture struct {
	dir       string
	serverURL string
	recovered atomic.Int32
	onRecover func()
}

// newCrashFixture takes the shell command the agent runs next to itself in its
// process group.
func newCrashFixture(t *testing.T, tool string) *crashFixture {
	t.Helper()
	f := &crashFixture{dir: t.TempDir()}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/me":
			_, _ = w.Write([]byte(`{"id":"crash-account"}`))
		case r.URL.Path == "/api/daemon/workspaces":
			_, _ = w.Write([]byte(`[{"id":"ws-1","name":"crash"}]`))
		case r.URL.Path == "/api/daemon/register":
			_ = json.NewEncoder(w).Encode(RegisterResponse{
				Runtimes: []Runtime{{ID: "rt-1", Name: "Claude", Provider: "claude", Status: "online"}},
			})
		case strings.HasSuffix(r.URL.Path, "/recover-orphans"):
			if f.onRecover != nil {
				f.onRecover()
			}
			f.recovered.Add(1)
			_, _ = w.Write([]byte(`{}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	f.serverURL = srv.URL

	for _, profile := range []string{"crash", "other"} {
		config := filepath.Join(f.dir, ".multica", "profiles", profile, "config.json")
		if err := os.MkdirAll(filepath.Dir(config), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(config, []byte(`{"token":"mul_test"}`), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	script := fmt.Sprintf(`#!/bin/sh
if [ "$1" = --version ]; then echo "2.1.100 (Claude Code)"; exit 0; fi
%[2]s &
echo $$ > %[1]s.tmp && mv %[1]s.tmp %[1]s
wait
`, crashFixtureAgentPID(f.dir), tool)
	if err := os.WriteFile(filepath.Join(f.dir, "claude"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return f
}

func crashFixtureAgentPID(dir string) string { return filepath.Join(dir, "agent.pid") }

// crashFixtureStarted appears once the daemon's backend has started the agent.
// The agent can run before that, while the daemon is still recording it.
func crashFixtureStarted(dir string) string { return filepath.Join(dir, "started") }

func crashFixtureDaemon(dir, serverURL, profile string) *Daemon {
	return New(Config{
		ServerBaseURL:      serverURL,
		DaemonID:           "daemon-1",
		Profile:            profile,
		WorkspacesRoot:     filepath.Join(dir, "workspaces"),
		Agents:             map[string]AgentEntry{"claude": {Path: filepath.Join(dir, "claude")}},
		PollInterval:       time.Hour,
		HeartbeatInterval:  time.Hour,
		MaxConcurrentTasks: 1,
	}, slog.New(slog.NewTextHandler(os.Stderr, nil)))
}

// start runs a daemon until it has recovered orphans and is ready, then stops
// it the normal way.
func (f *crashFixture) start(t *testing.T, profile string) {
	t.Helper()
	if err := f.tryStart(t, profile); err != nil {
		t.Fatalf("daemon stopped during startup: %v", err)
	}
}

func (f *crashFixture) tryStart(t *testing.T, profile string) error {
	t.Helper()
	t.Setenv("HOME", f.dir)
	before := f.recovered.Load()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	d := crashFixtureDaemon(f.dir, f.serverURL, profile)
	done := make(chan error, 1)
	go func() { done <- d.RunWithHealthListener(ctx, ln) }()
	for !d.ready.Load() {
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("daemon exited before becoming ready")
			}
			return err
		case <-time.After(10 * time.Millisecond):
		}
	}
	cancel()
	<-done
	if f.recovered.Load() == before {
		t.Fatal("daemon became ready without recovering orphaned tasks")
	}
	return nil
}

// startCrashingDaemon runs a real daemon with one working agent in another
// process. It returns the agent's process group and a func that kills the
// daemon the way a crash does.
func (f *crashFixture) startCrashingDaemon(t *testing.T) (pgid int, crash func()) {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashingDaemonProcess$")
	cmd.Env = append(os.Environ(), crashingDaemonEnv+"="+f.dir, "MULTICA_TEST_SERVER="+f.serverURL)
	cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	crash = func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
	}
	t.Cleanup(crash)
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		_, startedErr := os.Stat(crashFixtureStarted(f.dir))
		if body, err := os.ReadFile(crashFixtureAgentPID(f.dir)); err == nil && startedErr == nil {
			pgid, err = strconv.Atoi(strings.TrimSpace(string(body)))
			if err != nil {
				t.Fatal(err)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("agent did not start")
		}
	}
	t.Cleanup(func() { _ = syscall.Kill(-pgid, syscall.SIGKILL) })
	return pgid, crash
}

// TestCrashingDaemonProcess is the daemon startCrashingDaemon kills.
func TestCrashingDaemonProcess(t *testing.T) {
	dir := os.Getenv(crashingDaemonEnv)
	if dir == "" {
		t.Skip("runs only as a child of the crash tests")
	}
	t.Setenv("HOME", dir)
	d := crashFixtureDaemon(dir, os.Getenv("MULTICA_TEST_SERVER"), "crash")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = d.RunWithHealthListener(context.Background(), ln) }()
	for !d.ready.Load() {
		time.Sleep(10 * time.Millisecond)
	}
	backend, err := agent.New("claude", agent.Config{ExecutablePath: filepath.Join(dir, "claude"), Logger: d.logger})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backend.Execute(context.Background(), "work", agent.ExecOptions{Cwd: dir}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(crashFixtureStarted(dir), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	select {}
}

func processGroupAlive(pgid int) bool { return syscall.Kill(-pgid, 0) == nil }

func (f *crashFixture) records(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(f.dir, "workspaces", ".running-agents", "v1", "*", "*"))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func TestRestartStopsAgentsOfCrashedDaemonBeforeRecoveringTasks(t *testing.T) {
	f := newCrashFixture(t, "sleep 600")
	pgid, crash := f.startCrashingDaemon(t)
	crash()
	if !processGroupAlive(pgid) {
		t.Fatal("the agent died with its daemon; this test proves nothing")
	}

	var aliveAtRecovery atomic.Bool
	f.onRecover = func() { aliveAtRecovery.Store(processGroupAlive(pgid)) }
	f.start(t, "crash")
	if aliveAtRecovery.Load() {
		t.Fatalf("daemon told the server to retry while the previous agent (process group %d) was still running", pgid)
	}
	if left := f.records(t); len(left) != 0 {
		t.Fatalf("records left after the agent was stopped: %v", left)
	}
	// The next start has nothing left to do.
	f.start(t, "crash")
}

// The daemon is killed again while it stops a leftover agent: the agent itself
// has exited, a tool that ignores SIGTERM has not. The start after that
// finishes the job.
func TestStartFinishesAStopThatWasInterrupted(t *testing.T) {
	f := newCrashFixture(t, "(trap '' TERM; while :; do sleep 1; done)")
	pgid, crash := f.startCrashingDaemon(t)
	crash()

	ctx, crashAgain := context.WithCancel(t.Context())
	defer crashAgain()
	go func() {
		for syscall.Kill(pgid, 0) == nil {
			time.Sleep(time.Millisecond)
		}
		crashAgain()
	}()
	crashFixtureDaemon(f.dir, f.serverURL, "crash").stopLeftoverAgents(ctx)
	if !processGroupAlive(pgid) || len(f.records(t)) != 1 {
		t.Fatal("want the tool still running and on record after the interrupted stop")
	}

	f.start(t, "crash")
	if processGroupAlive(pgid) || len(f.records(t)) != 0 {
		t.Fatal("the next start did not finish the interrupted stop")
	}
}

func TestStartLeavesAgentsOfOtherDaemonsRunning(t *testing.T) {
	f := newCrashFixture(t, "sleep 600")
	pgid, crash := f.startCrashingDaemon(t)

	// Neither the same profile nor another profile can take over a live runtime.
	before := f.recovered.Load()
	for _, profile := range []string{"crash", "other"} {
		err := f.tryStart(t, profile)
		if err == nil || !strings.Contains(err.Error(), `already served by profile "crash"`) {
			t.Fatalf("profile %q: expected runtime ownership refusal, got %v", profile, err)
		}
		if f.recovered.Load() != before || !processGroupAlive(pgid) {
			t.Fatalf("profile %q recovered tasks or stopped the live agent", profile)
		}
	}
	crash()
	// Another profile on the same machine, even with the same directories.
	f.start(t, "other")
	if !processGroupAlive(pgid) {
		t.Fatal("stopped an agent of another profile's daemon")
	}
	if left := f.records(t); len(left) != 1 {
		t.Fatalf("records = %v, want the agent's own", left)
	}
}

func TestStartDiscardsUnreadableAgentRecords(t *testing.T) {
	f := newCrashFixture(t, "sleep 600")
	dir := leftoverAgentsDir(crashFixtureDaemon(f.dir, f.serverURL, "crash").cfg)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"12-34.json":     `{"leader":`,
		"56-78.json":     `{"leader":{"pid":1,"start":78}}`,
		".56-78-1.tmp":   `{}`,
		"not-a-pid.json": `{}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f.start(t, "crash")
	if left := f.records(t); len(left) != 0 {
		t.Fatalf("unreadable records left: %v", left)
	}
}

func TestStopLeftoverAgentsReportsWhatItStopped(t *testing.T) {
	f := newCrashFixture(t, "sleep 600")
	t.Setenv("HOME", f.dir)
	cfg := crashFixtureDaemon(f.dir, f.serverURL, "crash").cfg
	logger := slog.New(slog.DiscardHandler)
	if report := StopLeftoverAgents(t.Context(), cfg, logger); report.Recorded || report.Stopped != 0 || len(report.Failed) != 0 || report.Err != nil {
		t.Fatalf("report before any daemon ran = %+v, want nothing recorded", report)
	}

	pgid, crash := f.startCrashingDaemon(t)
	// The daemon still runs, so its agent is not ours to stop.
	report := StopLeftoverAgents(t.Context(), cfg, logger)
	if !report.Recorded || report.Stopped != 0 || len(report.Failed) != 1 || report.Failed[0].ProcessGroup != pgid {
		t.Fatalf("report while the daemon runs = %+v, want its agent as a failure", report)
	}
	if !processGroupAlive(pgid) || len(f.records(t)) != 1 {
		t.Fatal("stopped or forgot the agent of a running daemon")
	}

	crash()
	report = StopLeftoverAgents(t.Context(), cfg, logger)
	if !report.Recorded || report.Stopped != 1 || len(report.Failed) != 0 || report.Err != nil {
		t.Fatalf("report after the crash = %+v, want one stopped group", report)
	}
	if processGroupAlive(pgid) || len(f.records(t)) != 0 {
		t.Fatal("the agent or its record is left after the stop")
	}
}
