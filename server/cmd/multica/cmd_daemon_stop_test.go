package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Reuse the existing bounded lock-holder test process; never run an Agent CLI.
func startStopLockHolder(t *testing.T, profile string, daemonName bool) (*exec.Cmd, string) {
	t.Helper()
	executable := os.Args[0]
	if daemonName {
		name := "multica"
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		executable = filepath.Join(t.TempDir(), name)
		// A hard link renames the large test binary without copying it; fall
		// back to a copy when the temp dir is on another filesystem.
		if err := os.Link(os.Args[0], executable); err != nil {
			in, err := os.Open(os.Args[0])
			if err != nil {
				t.Fatal(err)
			}
			defer in.Close()
			out, err := os.OpenFile(executable, os.O_CREATE|os.O_WRONLY, 0o700)
			if err != nil {
				t.Fatal(err)
			}
			_, err = io.Copy(out, in)
			out.Close()
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	release := filepath.Join(t.TempDir(), "release")
	child := exec.Command(executable, "-test.run=^TestDaemonProfileLockHolderProcess$", "daemon", "start", "--foreground", "--profile", profile)
	child.Env = append(os.Environ(),
		"MULTICA_TEST_DAEMON_LOCK_PATH="+filepath.Join(daemonDirForProfile(profile), "daemon.lock"),
		"MULTICA_TEST_DAEMON_LOCK_RELEASE="+release,
		"MULTICA_TEST_DAEMON_STOP_RESULT="+daemonShutdownResultPath(profile))
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	if line, err := bufio.NewReader(stdout).ReadString('\n'); err != nil || line != "locked\n" {
		t.Fatalf("start lock holder: %q, %v", line, err)
	}
	if err := os.WriteFile(daemonPIDPathForProfile(profile), []byte(strconv.Itoa(child.Process.Pid)), 0o600); err != nil {
		t.Fatal(err)
	}
	return child, release
}

func stopTestServer(t *testing.T, health map[string]any, shutdown func()) (*httptest.Server, int) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/shutdown" {
			shutdown()
			fmt.Fprint(w, "{}")
			return
		}
		_ = json.NewEncoder(w).Encode(health)
	}))
	t.Cleanup(server.Close)
	return server, server.Listener.Addr().(*net.TCPAddr).Port
}

func TestDaemonStopForceWaitsForCleanupAfterHealthCloses(t *testing.T) {
	clearDaemonTaskEnv(t)
	const profile = "stop-cleanup-test"
	mkProfiles(t, profile)
	child, release := startStopLockHolder(t, profile, false)
	health := map[string]any{"status": "running", "profile": profile, "pid": float64(child.Process.Pid)}
	var shutdowns atomic.Int32
	_, port := stopTestServer(t, nil, func() {
		shutdowns.Add(1)
		go func() { time.Sleep(200 * time.Millisecond); _ = os.WriteFile(release, nil, 0o600) }()
	})
	start := time.Now()
	if err := stopDaemonAndWait(profile, port, health, time.Second, time.Second); err != nil {
		t.Fatal(err)
	}
	if time.Since(start) < 150*time.Millisecond || shutdowns.Load() != 1 {
		t.Fatal("stop returned before cleanup released the profile lock")
	}
	if err := child.Wait(); err != nil {
		t.Fatalf("graceful daemon was killed: %v", err)
	}
}

func TestDaemonStopForceWaitsForExistingCleanupWhenShutdownFails(t *testing.T) {
	for _, closed := range []bool{false, true} {
		t.Run(fmt.Sprintf("endpoint_closed_%t", closed), func(t *testing.T) {
			clearDaemonTaskEnv(t)
			const profile = "stop-existing-cleanup-test"
			mkProfiles(t, profile)
			child, release := startStopLockHolder(t, profile, true)
			health := map[string]any{"status": "running", "profile": profile, "pid": float64(child.Process.Pid)}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/shutdown" {
					http.Error(w, "already shutting down", http.StatusServiceUnavailable)
					return
				}
				_ = json.NewEncoder(w).Encode(health)
			}))
			t.Cleanup(server.Close)
			port := server.Listener.Addr().(*net.TCPAddr).Port
			if closed {
				server.Close()
				health = nil
			}
			go func() { time.Sleep(200 * time.Millisecond); _ = os.WriteFile(release, nil, 0o600) }()
			if err := stopDaemonAndWait(profile, port, health, time.Second, time.Second); err != nil {
				t.Fatal(err)
			}
			if err := child.Wait(); err != nil {
				t.Fatalf("daemon was killed during its cleanup grace period: %v", err)
			}
		})
	}
}

func TestDaemonStopForceKillsOnlyAfterGraceExpires(t *testing.T) {
	clearDaemonTaskEnv(t)
	const profile = "stop-force-test"
	mkProfiles(t, profile)
	child, _ := startStopLockHolder(t, profile, false)
	health := map[string]any{"status": "running", "profile": profile, "pid": float64(child.Process.Pid)}
	_, port := stopTestServer(t, health, func() {})
	start := time.Now()
	if err := stopDaemonAndWait(profile, port, health, 50*time.Millisecond, time.Second); err == nil || !strings.Contains(err.Error(), "task cleanup could not be confirmed") {
		t.Fatalf("forced termination must report uncertain task cleanup: %v", err)
	}
	if time.Since(start) < 50*time.Millisecond {
		t.Fatal("daemon was killed before the grace period expired")
	}
	if err := child.Wait(); err == nil {
		t.Fatal("unresponsive daemon was not force stopped")
	}
}

func TestDaemonStopForceHandlesUnresponsiveHealthWithVerifiedProfilePID(t *testing.T) {
	for _, portRecord := range []bool{false, true} {
		t.Run(fmt.Sprintf("port_record_%t", portRecord), func(t *testing.T) {
			clearDaemonTaskEnv(t)
			const profile = "stop-unresponsive-test"
			mkProfiles(t, profile)
			child, _ := startStopLockHolder(t, profile, true)
			_, port := stopTestServer(t, nil, func() {})
			if portRecord {
				if err := publishDaemonPort(profile, daemonPortRecord{Port: port, PID: child.Process.Pid}); err != nil {
					t.Fatal(err)
				}
				if err := os.Remove(daemonPIDPathForProfile(profile)); err != nil {
					t.Fatal(err)
				}
			}
			if err := stopDaemonAndWait(profile, port, nil, 0, time.Second); err == nil || !strings.Contains(err.Error(), "task cleanup could not be confirmed") {
				t.Fatalf("forced termination must report uncertain task cleanup: %v", err)
			}
			if err := child.Wait(); err == nil {
				t.Fatal("unresponsive verified daemon was not force stopped")
			}
		})
	}
}

func TestDaemonStopForceFlagUsesTheCLIStopPath(t *testing.T) {
	clearDaemonTaskEnv(t)
	const profile = "stop-command-test"
	mkProfiles(t, profile)
	child, release := startStopLockHolder(t, profile, false)
	health := map[string]any{"status": "running", "profile": profile, "pid": float64(child.Process.Pid)}
	_, port := stopTestServer(t, health, func() { _ = os.WriteFile(release, nil, 0o600) })
	if err := publishDaemonPort(profile, daemonPortRecord{Port: port, PID: child.Process.Pid}); err != nil {
		t.Fatal(err)
	}
	cmd := daemonStatusCmdFor(t, profile, "")
	cmd.Flags().Bool("force", true, "")
	if err := runDaemonStop(cmd, nil); err != nil {
		t.Fatal(err)
	}
	if err := child.Wait(); err != nil {
		t.Fatal(err)
	}
}

// Our daemon closes its health port before it finishes shutting down. The probe
// then falls back to the shared port, where another user's daemon can answer.
func TestDaemonStopForceWaitsForOursWhileAnotherUsersDaemonAnswers(t *testing.T) {
	const profile = "stop-shared-port-test"
	other := serveAnotherUsersDaemon(t, profile)
	child, release := startStopLockHolder(t, profile, true)
	closed := httptest.NewServer(http.NotFoundHandler())
	port := closed.Listener.Addr().(*net.TCPAddr).Port
	closed.Close()
	if err := publishDaemonPort(profile, daemonPortRecord{Port: port, PID: child.Process.Pid}); err != nil {
		t.Fatal(err)
	}
	go func() { time.Sleep(200 * time.Millisecond); _ = os.WriteFile(release, nil, 0o600) }()
	cmd := daemonStatusCmdFor(t, profile, "")
	cmd.Flags().Bool("force", true, "")
	if err := runDaemonStop(cmd, nil); err != nil {
		t.Fatal(err)
	}
	if stopped, err := daemonStopComplete(profile); err != nil || !stopped {
		t.Fatalf("stop returned before our daemon exited: stopped=%t, %v", stopped, err)
	}
	if err := child.Wait(); err != nil {
		t.Fatalf("our daemon was killed during its cleanup: %v", err)
	}
	if got := other.shutdownCount(); got != 0 {
		t.Fatalf("another user's daemon received %d shutdown requests", got)
	}
}

func TestDaemonStopForceRequiresMatchingCleanupResult(t *testing.T) {
	for _, outcome := range []string{"confirmed", "unconfirmed", "missing", "malformed", "stale"} {
		t.Run(outcome, func(t *testing.T) {
			clearDaemonTaskEnv(t)
			const profile = "stop-result-test"
			mkProfiles(t, profile)
			child, release := startStopLockHolder(t, profile, false)
			health := map[string]any{"status": "running", "profile": profile, "pid": float64(child.Process.Pid)}
			_, port := stopTestServer(t, health, func() { _ = os.WriteFile(release, nil, 0o600) })
			// The child writes these variants before releasing its lock.
			if err := os.WriteFile(release+".outcome", []byte(outcome), 0o600); err != nil {
				t.Fatal(err)
			}
			err := stopDaemonAndWait(profile, port, health, time.Second, time.Second)
			if (err == nil) != (outcome == "confirmed") {
				t.Fatalf("cleanup outcome %s: %v", outcome, err)
			}
			if err := child.Wait(); err != nil {
				t.Fatalf("graceful daemon was killed: %v", err)
			}
			// Cancelling the failure dialog and quitting again must keep the
			// failure, even when the daemon left no usable result behind.
			if err := stopDaemonAndWait(profile, 0, nil, 0, 0); (err == nil) != (outcome == "confirmed") {
				t.Fatalf("repeated stop after cleanup outcome %s: %v", outcome, err)
			}
		})
	}
}

func TestDaemonStopForceKeepsFailedCleanupOnRepeatedStop(t *testing.T) {
	clearDaemonTaskEnv(t)
	const profile = "stop-repeated-test"
	mkProfiles(t, profile)
	if err := stopDaemonAndWait(profile, 0, nil, 0, 0); err != nil {
		t.Fatalf("idle stop: %v", err)
	}
	for _, confirmed := range []bool{false, true} {
		if err := writeDaemonShutdownResult(profile, daemonShutdownResult{PID: 12345, CleanupConfirmed: confirmed}); err != nil {
			t.Fatal(err)
		}
		if err := stopDaemonAndWait(profile, 0, nil, 0, 0); (err == nil) != confirmed {
			t.Fatalf("previous cleanup confirmed=%t: %v", confirmed, err)
		}
	}
}

func TestDaemonStopForceRefusesUnverifiedPIDAndForeignProfile(t *testing.T) {
	clearDaemonTaskEnv(t)
	const profile = "stop-identity-test"
	mkProfiles(t, profile)
	child, _ := startStopLockHolder(t, profile, false)
	var shutdowns atomic.Int32
	_, port := stopTestServer(t, nil, func() { shutdowns.Add(1) })
	foreign := map[string]any{"status": "running", "profile": "other", "pid": float64(child.Process.Pid)}
	if err := stopDaemonAndWait(profile, port, foreign, 0, time.Second); err == nil || shutdowns.Load() != 0 {
		t.Fatalf("foreign profile was acted on: %v", err)
	}
	foreignOS := "windows"
	if runtime.GOOS == "windows" {
		foreignOS = "linux"
	}
	if err := stopDaemonAndWait(profile, port, map[string]any{"status": "running", "profile": profile, "os": foreignOS}, 0, time.Second); err == nil || shutdowns.Load() != 0 {
		t.Fatalf("foreign OS was acted on: %v", err)
	}
	if err := stopDaemonAndWait(profile, port, nil, 0, time.Second); err == nil || !strings.Contains(err.Error(), "does not identify") {
		t.Fatalf("unrelated test process was accepted as a daemon: %v", err)
	}
	if stopped, _ := daemonStopComplete(profile); stopped {
		t.Fatal("unverified process was terminated")
	}
}

func TestDaemonStopForceReportsFailureIfProfileRemainsLocked(t *testing.T) {
	clearDaemonTaskEnv(t)
	const profile = "stop-still-locked-test"
	mkProfiles(t, profile)
	lock, err := acquireDaemonProfileLock(profile, false)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	pid := startBlockingChild(t)
	recordDaemonPID(t, profile, pid)
	health := map[string]any{"status": "running", "profile": profile, "pid": float64(pid)}
	_, port := stopTestServer(t, health, func() {})
	if err := stopDaemonAndWait(profile, port, health, 0, 50*time.Millisecond); err == nil || !strings.Contains(err.Error(), "still locked") {
		t.Fatalf("incomplete stop was reported as success: %v", err)
	}
}

// With KeepAlive, launchd retries a job that keeps failing every 10 seconds,
// so between attempts no daemon answers and nothing holds the profile. Stop
// and restart must still release the job then, or launchd starts it again
// after a stop, or next to the daemon restart starts.
func TestDaemonStopAndRestartReleaseSupervisorWhenNothingRuns(t *testing.T) {
	clearDaemonTaskEnv(t)
	const profile = "stop-idle-supervisor-test"
	mkProfiles(t, profile)
	var released []string
	original := preventSupervisorRestart
	preventSupervisorRestart = func(p string) { released = append(released, p) }
	t.Cleanup(func() { preventSupervisorRestart = original })

	for _, tc := range []struct {
		name string
		run  func() error
	}{
		{"stop", func() error { return runDaemonStop(daemonStatusCmdFor(t, profile, ""), nil) }},
		{"stop --force", func() error {
			cmd := daemonStatusCmdFor(t, profile, "")
			cmd.Flags().Bool("force", true, "")
			return runDaemonStop(cmd, nil)
		}},
		// The start phase fails without a login; only the release matters.
		{"restart", func() error { return runDaemonRestart(newRestartTestCmd(t, profile), nil) }},
	} {
		released = nil
		_ = tc.run()
		if len(released) != 1 || released[0] != profile {
			t.Errorf("%s with no daemon running released %q, want exactly [%q]", tc.name, released, profile)
		}
	}
}

func TestDaemonStopReportsHeldLockWithoutHealth(t *testing.T) {
	clearDaemonTaskEnv(t)
	const profile = "stop-no-health-test"
	mkProfiles(t, profile)
	child, release := startStopLockHolder(t, profile, false)
	serveHealthAs(t, profile, map[string]any{"status": "stopped"})
	var released []string
	original := preventSupervisorRestart
	preventSupervisorRestart = func(p string) { released = append(released, p) }
	t.Cleanup(func() { preventSupervisorRestart = original })

	err := runDaemonStop(daemonStatusCmdFor(t, profile, ""), nil)
	if err == nil || !strings.Contains(err.Error(), "profile lock") || !strings.Contains(err.Error(), "--force --profile "+profile) {
		t.Fatalf("stop returned %v, want an unresponsive daemon diagnostic", err)
	}
	for _, fg := range []string{"false", "true"} {
		cmd := newRestartTestCmd(t, profile)
		_ = cmd.Flags().Set("foreground", fg)
		if err := runDaemonRestart(cmd, nil); err == nil || !strings.Contains(err.Error(), "profile lock") || !strings.Contains(err.Error(), "--force --profile "+profile) {
			t.Fatalf("restart(foreground=%s) returned %v, want an unresponsive daemon diagnostic", fg, err)
		}
	}
	// On macOS the release signals the daemon, so a refused stop must not do it.
	if len(released) != 0 {
		t.Fatalf("refused stop released supervisor for %q", released)
	}
	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := child.Wait(); err != nil {
		t.Fatalf("plain stop unexpectedly terminated the lock holder: %v", err)
	}
	if err := runDaemonStop(daemonStatusCmdFor(t, profile, ""), nil); err != nil {
		t.Fatalf("stop with no health and no lock holder: %v", err)
	}
	if len(released) != 1 || released[0] != profile {
		t.Fatalf("stop with no lock holder released %q, want exactly [%q]", released, profile)
	}
	released = nil
	if err := runDaemonRestart(newRestartTestCmd(t, profile), nil); err == nil || !strings.Contains(err.Error(), "not logged in") || len(released) != 1 || released[0] != profile {
		t.Fatalf("restart with no lock holder = %v (released=%q), want start phase and supervisor release", err, released)
	}
}

func TestDaemonStopWaitsForProfileCleanupAfterHealthCloses(t *testing.T) {
	clearDaemonTaskEnv(t)
	const profile = "plain-stop-cleanup-test"
	mkProfiles(t, profile)
	child, release := startStopLockHolder(t, profile, false)
	var stopping atomic.Bool
	var cleanupPolls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/shutdown" {
			stopping.Store(true)
			return
		}
		if stopping.Load() {
			if cleanupPolls.Add(1) == 2 {
				if err := os.WriteFile(release, nil, 0o600); err != nil {
					t.Errorf("release profile lock: %v", err)
				}
			}
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "running", "profile": profile, "pid": child.Process.Pid,
		})
	}))
	t.Cleanup(server.Close)
	if err := publishDaemonPort(profile, daemonPortRecord{
		Port: server.Listener.Addr().(*net.TCPAddr).Port, PID: child.Process.Pid,
	}); err != nil {
		t.Fatal(err)
	}

	if err := runDaemonStop(daemonStatusCmdFor(t, profile, ""), nil); err != nil {
		t.Fatal(err)
	}
	stopped, err := daemonStopComplete(profile)
	if err != nil || !stopped {
		t.Fatalf("stop returned before the profile lock was released: %v", err)
	}
	if err := child.Wait(); err != nil {
		t.Fatalf("graceful daemon was killed: %v", err)
	}
}

func TestDaemonStatusReportsHeldLockWithoutHealth(t *testing.T) {
	clearDaemonTaskEnv(t)
	const profile = "status-no-health-test"
	mkProfiles(t, profile)
	child, release := startStopLockHolder(t, profile, false)
	serveHealthAs(t, profile, map[string]any{"status": "stopped"})

	status := func(output string) string {
		t.Helper()
		out, err := captureStdout(t, func() error {
			return runDaemonStatus(daemonStatusCmdFor(t, profile, output), nil)
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}

	out := status("")
	if !strings.Contains(out, "health unavailable") || !strings.Contains(out, "profile lock held") || strings.Contains(out, ": stopped") {
		t.Errorf("status with held lock = %q, want health unavailable and profile lock held", out)
	}
	var held map[string]any
	if err := json.Unmarshal([]byte(status("json")), &held); err != nil {
		t.Fatal(err)
	}
	if held["status"] != "stopped" || held["profile_lock_held"] != true {
		t.Errorf("status JSON with held lock = %v, want stopped and the held-lock diagnostic", held)
	}

	if err := os.WriteFile(release, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := child.Wait(); err != nil {
		t.Fatal(err)
	}
	var idle map[string]any
	if err := json.Unmarshal([]byte(status("json")), &idle); err != nil {
		t.Fatal(err)
	}
	if idle["status"] != "stopped" || idle["profile_lock_held"] != nil {
		t.Errorf("status JSON after lock release = %v, want stopped without the held-lock diagnostic", idle)
	}
}

func TestCheckDaemonHealthOnPortRejectsNull(t *testing.T) {
	_, port := stopTestServer(t, nil, nil)
	health := checkDaemonHealthOnPort(t.Context(), port)
	if health["status"] != "stopped" {
		t.Fatalf("null health response = %#v, want stopped", health)
	}
}
