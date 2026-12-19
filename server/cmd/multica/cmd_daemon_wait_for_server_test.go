package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
)

func shrinkDaemonStartupRetry(t *testing.T) {
	t.Helper()
	oldBase, oldMax := daemonStartupRetryBaseDelay, daemonStartupRetryMaxDelay
	daemonStartupRetryBaseDelay = time.Second
	daemonStartupRetryMaxDelay = 5 * time.Second
	t.Cleanup(func() {
		daemonStartupRetryBaseDelay, daemonStartupRetryMaxDelay = oldBase, oldMax
	})
}

func TestRunDaemonStartupWithRetryDefaultFailsFast(t *testing.T) {
	shrinkDaemonStartupRetry(t)
	transient := &daemonStartupFailure{kind: daemonStartupFailureServerUnreachable, err: errors.New("cannot reach server")}
	calls := 0
	started, err := runDaemonStartupWithRetry(0, func() (bool, error) {
		calls++
		return false, transient
	}, time.Now, func(time.Duration) {
		t.Fatal("default startup must not sleep")
	}, func(time.Duration) {
		t.Fatal("default startup must not retry")
	})
	if started || !errors.Is(err, transient) {
		t.Fatalf("result = (%v, %v), want the original error unchanged", started, err)
	}
	if calls != 1 {
		t.Fatalf("attempts = %d, want 1", calls)
	}
}

func TestRunDaemonStartupWithRetryRetriesTransientThenSucceeds(t *testing.T) {
	shrinkDaemonStartupRetry(t)
	now := time.Unix(0, 0)
	var sleeps []time.Duration
	calls := 0
	started, err := runDaemonStartupWithRetry(10*time.Second, func() (bool, error) {
		calls++
		if calls < 3 {
			return false, &daemonStartupFailure{kind: daemonStartupFailureServerUnreachable, err: errors.New("cannot reach server")}
		}
		return true, nil
	}, func() time.Time { return now }, func(d time.Duration) {
		sleeps = append(sleeps, d)
		now = now.Add(d)
	}, func(time.Duration) {})
	if err != nil || !started {
		t.Fatalf("result = (%v, %v), want ready", started, err)
	}
	if calls != 3 {
		t.Fatalf("attempts = %d, want 3", calls)
	}
	want := []time.Duration{time.Second, 2 * time.Second}
	if len(sleeps) != len(want) {
		t.Fatalf("sleeps = %v, want %v", sleeps, want)
	}
	for i := range want {
		if sleeps[i] != want[i] {
			t.Fatalf("sleeps = %v, want %v", sleeps, want)
		}
	}
}

func TestRunDaemonStartupWithRetryDoesNotRetryPermanentFailure(t *testing.T) {
	shrinkDaemonStartupRetry(t)
	calls := 0
	authErr := &daemonStartupFailure{kind: daemonStartupFailureAuthRejected, err: errors.New("token rejected")}
	_, err := runDaemonStartupWithRetry(10*time.Second, func() (bool, error) {
		calls++
		return false, authErr
	}, time.Now, func(time.Duration) {
		t.Fatal("permanent failure must not sleep")
	}, func(time.Duration) {
		t.Fatal("permanent failure must not retry")
	})
	if !errors.Is(err, authErr) {
		t.Fatalf("err = %v, want the auth error unchanged", err)
	}
	if calls != 1 {
		t.Fatalf("attempts = %d, want 1", calls)
	}
}

func TestRunDaemonStartupWithRetryStopsAtBudgetAndKeepsSpecificError(t *testing.T) {
	shrinkDaemonStartupRetry(t)
	now := time.Unix(0, 0)
	var sleeps []time.Duration
	calls := 0
	last := &daemonStartupFailure{kind: daemonStartupFailureTLSHandshakeTimeout, err: errors.New("TLS handshake timeout hint")}
	_, err := runDaemonStartupWithRetry(3*time.Second, func() (bool, error) {
		calls++
		return false, last
	}, func() time.Time { return now }, func(d time.Duration) {
		sleeps = append(sleeps, d)
		now = now.Add(d)
	}, func(time.Duration) {})
	if err == nil || err.Error() != last.Error() {
		t.Fatalf("err = %v, want the specific startup error preserved", err)
	}
	if calls != 2 {
		t.Fatalf("attempts = %d, want 2 within the 3s budget", calls)
	}
	if len(sleeps) != 2 || sleeps[0] != time.Second || sleeps[1] != 2*time.Second {
		t.Fatalf("sleeps = %v, want [1s 2s]", sleeps)
	}
	if now.Sub(time.Unix(0, 0)) != 3*time.Second {
		t.Fatalf("slept until %v, want the exact budget boundary", now.Sub(time.Unix(0, 0)))
	}
}

func TestDaemonStartupFailureRetryClassification(t *testing.T) {
	t.Parallel()
	writeLog := func(t *testing.T, name, content string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatalf("write log: %v", err)
		}
		return path
	}
	cases := []struct {
		name string
		logs daemonStartupLogs
		want bool
	}{
		{
			name: "connection refused retries",
			logs: daemonStartupLogs{errLogPath: writeLog(t, "err.log", "list workspaces: dial tcp: connect: connection refused\n")},
			want: true,
		},
		{
			name: "tls handshake timeout retries",
			logs: daemonStartupLogs{errLogPath: writeLog(t, "err.log", "list workspaces: net/http: TLS handshake timeout\n")},
			want: true,
		},
		{
			name: "transient 503 retries",
			logs: daemonStartupLogs{errLogPath: writeLog(t, "err.log", "list workspaces: GET /api/daemon/workspaces returned 503: {\"error\":\"service unavailable\"}\n")},
			want: true,
		},
		{
			name: "rejected token does not retry",
			logs: daemonStartupLogs{logPath: writeLog(t, "daemon.log", "auth token rejected by server returned 401\n")},
			want: false,
		},
		{
			name: "unrecognized failure does not retry",
			logs: daemonStartupLogs{errLogPath: writeLog(t, "err.log", "open /nope: permission denied\n")},
			want: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := daemonStartupFailureError(tc.logs, nil, "", "http://localhost:8080")
			if got := isRetryableDaemonStartupError(err); got != tc.want {
				t.Fatalf("isRetryableDaemonStartupError(%q) = %v, want %v", err, got, tc.want)
			}
		})
	}
}

func TestDaemonWaitForServerFlag(t *testing.T) {
	t.Parallel()
	cmd := &cobra.Command{}
	cmd.Flags().Duration("wait-for-server", 0, "")
	if got, err := daemonWaitForServerFlag(cmd); err != nil || got != 0 {
		t.Fatalf("default flag = (%v, %v), want (0, nil)", got, err)
	}
	if err := cmd.Flags().Set("wait-for-server", "60s"); err != nil {
		t.Fatalf("set flag: %v", err)
	}
	if got, err := daemonWaitForServerFlag(cmd); err != nil || got != time.Minute {
		t.Fatalf("set flag = (%v, %v), want (1m, nil)", got, err)
	}
	if err := cmd.Flags().Set("wait-for-server", "-1s"); err != nil {
		t.Fatalf("set negative flag: %v", err)
	}
	if _, err := daemonWaitForServerFlag(cmd); err == nil || !strings.Contains(err.Error(), "must not be negative") {
		t.Fatalf("negative flag error = %v, want validation error", err)
	}
}
