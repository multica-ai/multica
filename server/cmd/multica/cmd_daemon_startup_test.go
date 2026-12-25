package main

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/cli"
)

func TestWaitForDaemonStartup(t *testing.T) {
	const pid = 12345
	interval := daemonStartupPollInterval
	daemonStartupPollInterval = 20 * time.Millisecond
	t.Cleanup(func() { daemonStartupPollInterval = interval })
	cases := []struct {
		name      string
		profile   string
		recordPID int
		responses []string
		wantReady bool
		wantError bool
	}{
		{name: "no port record", profile: "startup", wantError: true},
		{name: "stale port record", profile: "startup", recordPID: pid + 1,
			responses: []string{`{"status":"starting","profile":"startup","pid":12346}`}, wantError: true},
		{name: "no health response", profile: "startup", recordPID: pid,
			responses: []string{"unavailable"}, wantError: true},
		{name: "starting", profile: "startup", recordPID: pid,
			responses: []string{`{"status":"starting","profile":"startup","pid":12345}`}},
		{name: "running", profile: "startup", recordPID: pid,
			responses: []string{`{"status":"running","profile":"startup","pid":12345}`}, wantReady: true},
		{name: "starting with wrong profile", profile: "startup", recordPID: pid,
			responses: []string{`{"status":"starting","profile":"other","pid":12345}`}, wantError: true},
		{name: "starting with wrong PID", profile: "startup", recordPID: pid,
			responses: []string{`{"status":"starting","profile":"startup","pid":12346}`}, wantError: true},
		{name: "starting without profile", recordPID: pid,
			responses: []string{`{"status":"starting","pid":12345}`}, wantError: true},
		{name: "starting without PID", profile: "startup", recordPID: pid,
			responses: []string{`{"status":"starting","profile":"startup"}`}, wantError: true},
		{name: "starting with unreadable profile", recordPID: pid,
			responses: []string{`{"status":"starting","profile":null,"pid":12345}`}, wantError: true},
		{name: "running with wrong profile", profile: "startup", recordPID: pid,
			responses: []string{`{"status":"running","profile":"other","pid":12345}`}, wantError: true},
		{name: "running with wrong PID", profile: "startup", recordPID: pid,
			responses: []string{`{"status":"running","profile":"startup","pid":12346}`}, wantError: true},
		{name: "default profile starting", recordPID: pid,
			responses: []string{`{"status":"starting","profile":"","pid":12345}`}},
		{name: "default profile running", recordPID: pid,
			responses: []string{`{"status":"running","profile":"","pid":12345}`}, wantReady: true},
		{name: "starting then temporary health failure", profile: "startup", recordPID: pid,
			responses: []string{`{"status":"starting","profile":"startup","pid":12345}`, "unavailable"}},
		{name: "starting then running", profile: "startup", recordPID: pid,
			responses: []string{`{"status":"starting","profile":"startup","pid":12345}`, `{"status":"running","profile":"startup","pid":12345}`}, wantReady: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			clearDaemonTaskEnv(t)
			mkProfiles(t, "startup")
			var requests atomic.Int32
			if tc.recordPID != 0 {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path != "/health" {
						t.Errorf("unexpected request to %s", r.URL.Path)
						http.NotFound(w, r)
						return
					}
					index := min(int(requests.Add(1))-1, len(tc.responses)-1)
					fmt.Fprint(w, tc.responses[index])
				}))
				t.Cleanup(server.Close)
				if err := publishDaemonPort(tc.profile, daemonPortRecord{
					Port: server.Listener.Addr().(*net.TCPAddr).Port,
					PID:  tc.recordPID,
				}); err != nil {
					t.Fatal(err)
				}
			}
			logs := daemonStartupLogs{
				logPath:    filepath.Join(daemonDirForProfile(tc.profile), "daemon.log"),
				errLogPath: filepath.Join(daemonDirForProfile(tc.profile), "daemon.err.log"),
			}
			// Both windows leave room for several probes on a loaded runner.
			timeout := 100 * time.Millisecond
			if len(tc.responses) > 1 {
				timeout = 500 * time.Millisecond
			}
			stderr := captureStderr(t)
			defer stderr.restore()
			// An open channel models a child that stays alive. No daemon is
			// launched or signalled; all health endpoints belong to this test.
			ready, err := waitForDaemonStartup(make(chan error), pid, tc.profile, timeout, logs, "")
			out := stderr.read()
			if ready != tc.wantReady || (err != nil) != tc.wantError {
				t.Fatalf("waitForDaemonStartup = (%v, %v), want ready=%v error=%v", ready, err, tc.wantReady, tc.wantError)
			}
			if tc.wantError {
				for _, hint := range []string{"timed out", timeout.String(), logs.logPath, logs.errLogPath} {
					if !strings.Contains(err.Error(), hint) {
						t.Errorf("error %q missing %q", err, hint)
					}
				}
			} else if !tc.wantReady && !strings.Contains(out, "Daemon is still starting") {
				t.Errorf("stderr = %q, want slow-start warning", out)
			}
			if tc.recordPID != pid && requests.Load() != 0 {
				t.Errorf("probed a stale port record %d times", requests.Load())
			}
			if tc.recordPID == pid && int(requests.Load()) < len(tc.responses) {
				t.Errorf("health requests = %d, want at least %d", requests.Load(), len(tc.responses))
			}
		})
	}
}

func TestManualRestartChecksCurrentAccountAndServer(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_SERVER_URL", "")
	const profile = "check-account"
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/me" {
			t.Errorf("unexpected preflight path %s", r.URL.Path)
		}
		fmt.Fprint(w, `{"id":"owner"}`)
	}))
	defer api.Close()
	if err := cli.SaveCLIConfigForProfile(cli.CLIConfig{ServerURL: api.URL, Token: "mul_test"}, profile); err != nil {
		t.Fatal(err)
	}
	cmd := newRestartTestCmd(t, profile)
	for _, tt := range []struct {
		server, owner string
		allowed       bool
	}{
		{api.URL, "owner", true}, {api.URL, "other", false}, {api.URL, "", false}, {api.URL + "/old", "owner", false},
	} {
		err := checkRestartLogin(t.Context(), cmd, profile, tt.server, tt.owner)
		if (err == nil) != tt.allowed {
			t.Errorf("check %v: %v", tt, err)
		}
	}
}

func TestStopRunningDaemonRejectsMissingOrInvalidPID(t *testing.T) {
	for _, pid := range []any{nil, 0.0, -1.0, 1.0, 12.5, "unknown"} {
		if err := stopRunningDaemon("work", 0, map[string]any{"pid": pid}); err == nil || !strings.Contains(err.Error(), "PID") {
			t.Errorf("pid %v, got %v", pid, err)
		}
	}
}

func TestDaemonStatusShowsFallback(t *testing.T) {
	var out strings.Builder
	printDaemonStatusReport(&out, "Daemon", map[string]any{"command_fallbacks": float64(2)})
	if !strings.Contains(out.String(), "2 custom runtime(s)") {
		t.Fatal(out.String())
	}
}
