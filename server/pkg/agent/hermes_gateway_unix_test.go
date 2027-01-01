//go:build !windows

package agent

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestStartHermesTaskGatewayLifecycle(t *testing.T) {
	for _, mode := range []string{"ready", "cancel startup", "cancel running", "exit", "probe error"} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			path, record := filepath.Join(home, "hermes"), filepath.Join(home, "invocation")
			writeTestExecutable(t, path, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" \"$HERMES_HOME\" \"$PYTHONIOENCODING\" \"$HERMES_GATEWAY_DETACHED\" > \"$RECORD\"\nif [ \"$MODE\" = exit ]; then exit 7; fi\nexec sleep 60\n"))
			cfg := Config{ExecutablePath: path, LaunchPrefix: []string{"wrapped"}, Logger: slog.Default(),
				Env: map[string]string{"HERMES_HOME": home, "RECORD": record, "MODE": mode, "PYTHONIOENCODING": "ascii", "HERMES_GATEWAY_DETACHED": "0"}}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			stop, err := startHermesTaskGateway(ctx, cfg, home, func(string) (bool, error) {
				if _, err := os.Stat(record); err != nil {
					return false, nil
				}
				switch mode {
				case "cancel startup":
					cancel()
					return false, nil
				case "probe error":
					return false, errors.New("probe failed")
				case "exit":
					return false, nil
				}
				return true, nil
			})
			if mode == "ready" || mode == "cancel running" {
				if err != nil {
					t.Fatal(err)
				}
				if mode == "cancel running" {
					cancel()
				}
				stop()
				stop() // Deferred cleanup may follow cancellation.
			} else if err == nil {
				stop()
				t.Fatal("expected startup failure")
			}
			got, readErr := os.ReadFile(record)
			if readErr != nil {
				t.Fatal(readErr)
			}
			want := "wrapped\n--profile\ndefault\ngateway\nrun\n--quiet\n--external-supervisor\n" + home + "\nutf-8\n1\n"
			if string(got) != want {
				t.Fatalf("invocation = %q, want %q", got, want)
			}
		})
	}
}

// A first-use home makes the gateway exit with Hermes's repair hint (#11605).
// The daemon repairs once, without lazy installs disabled, and starts again.
func TestStartHermesTaskGatewayRepair(t *testing.T) {
	// The repair must not inherit a host-level flag; the fake records what it sees.
	t.Setenv("HERMES_DISABLE_LAZY_INSTALLS", "")
	const hint = "hermes: no dependency environment is committed for this install; run `hermes pm repair`"
	const gateway = "wrapped gateway run --quiet --external-supervisor lazy=1\n"
	const repair = "wrapped pm repair lazy=\n"
	for _, tc := range []struct {
		name, stderr, repair, want string
		wantErr                    bool
	}{
		{name: "cold home", stderr: hint, repair: "commit", want: gateway + repair + gateway},
		{name: "repair fails", stderr: hint, repair: "fail", wantErr: true, want: gateway + repair},
		{name: "still cold after repair", stderr: hint, repair: "noop", wantErr: true, want: gateway + repair + gateway},
		{name: "other failure", stderr: "hermes: config error", wantErr: true, want: gateway},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, tools := testHermesGatewayProfile(t), t.TempDir()
			path, record := filepath.Join(tools, "hermes"), filepath.Join(tools, "invocation")
			writeTestExecutable(t, path, []byte(`#!/bin/sh
echo "$* lazy=${HERMES_DISABLE_LAZY_INSTALLS-}" >> "$RECORD"
case "$*" in *" pm repair")
	[ "$REPAIR" = fail ] && exit 9
	[ "$REPAIR" = commit ] && : > "$HERMES_HOME/committed"
	exit 0;;
esac
[ -e "$HERMES_HOME/committed" ] || { echo "$STDERR" >&2; exit 1; }
: > "$HERMES_HOME/reserved"
exec sleep 60
`))
			cfg := Config{ExecutablePath: path, LaunchPrefix: []string{"wrapped"}, Logger: slog.Default(),
				Env: map[string]string{"HERMES_HOME": home, "RECORD": record, "REPAIR": tc.repair, "STDERR": tc.stderr}}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			stop, err := startHermesTaskGateway(ctx, cfg, home, func(string) (bool, error) {
				_, err := os.Stat(filepath.Join(home, "reserved"))
				return err == nil, nil
			})
			if tc.wantErr != (err != nil) {
				t.Fatalf("err = %v, wantErr %v", err, tc.wantErr)
			}
			if err == nil {
				stop()
			}
			got, readErr := os.ReadFile(record)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if string(got) != tc.want {
				t.Fatalf("invocations = %q, want %q", got, tc.want)
			}
		})
	}
}

func testHermesGatewayProfile(t *testing.T) string {
	t.Helper()
	home := filepath.Join(t.TempDir(), "profiles", "reviewer")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	return home
}

func TestStopHermesTaskGateway(t *testing.T) {
	home, tools := testHermesGatewayProfile(t), t.TempDir()
	record := filepath.Join(tools, "invocation")
	path := filepath.Join(tools, "hermes")
	writeTestExecutable(t, path, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" \"$HERMES_HOME\" > \"$RECORD\"\n"))
	cfg := Config{ExecutablePath: path, LaunchPrefix: []string{"wrapped"}, Logger: slog.Default(),
		Env: map[string]string{"HERMES_HOME": home, "RECORD": record}}
	if err := StopHermesTaskGateway(cfg, home); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(record); !os.IsNotExist(err) {
		t.Fatal("in-process ACP must not invoke gateway cleanup")
	}
	if err := os.WriteFile(filepath.Join(home, "gateway.lock"), []byte("owned gateway"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := StopHermesTaskGateway(cfg, home); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	if want := "wrapped\ngateway\nstop\n--yes\n" + home + "\n"; string(got) != want {
		t.Fatalf("cleanup invocation = %q, want %q", got, want)
	}
}

// A follow-up run claimed right after the previous one must wait for that run's
// gateway instead of failing on Hermes's first answer (#11907).
func TestStopHermesTaskGatewayWaitsForExit(t *testing.T) {
	for _, tc := range []struct {
		name, script string
		wantCalls    int
	}{
		{"still in the process table", `[ "$n" -ge 3 ] || unconfirmed`, 3},
		// The gateway removes its records before it exits, so their absence must
		// not end the wait.
		{"records already gone", `rm -f "$HERMES_HOME/gateway.lock"; [ "$n" -ge 2 ] || unconfirmed`, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, home, calls := fakeHermesGatewayStop(t, tc.script)
			if err := StopHermesTaskGateway(cfg, home); err != nil {
				t.Fatal(err)
			}
			if got := calls(); got != tc.wantCalls {
				t.Fatalf("stop ran %d times, want %d", got, tc.wantCalls)
			}
		})
	}

	// Hermes reports success after a bounded wait even if the gateway outlived it.
	t.Run("success while the home is held", func(t *testing.T) {
		cfg, home, calls := fakeHermesGatewayStop(t, "")
		gateway, err := os.OpenFile(filepath.Join(home, "gateway.lock"), os.O_RDWR, 0)
		if err != nil {
			t.Fatal(err)
		}
		defer gateway.Close()
		if err := unix.Flock(int(gateway.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
			t.Fatal(err)
		}
		var exited atomic.Bool
		done := make(chan struct{})
		go func() {
			defer close(done)
			for deadline := time.Now().Add(10 * time.Second); calls() < 2 && time.Now().Before(deadline); {
				time.Sleep(10 * time.Millisecond)
			}
			exited.Store(true)
			_ = unix.Flock(int(gateway.Fd()), unix.LOCK_UN)
		}()
		err = StopHermesTaskGateway(cfg, home)
		if err != nil || !exited.Load() {
			t.Errorf("stop returned err=%v before the gateway exited", err)
		}
		<-done
	})

	t.Run("never exits", func(t *testing.T) {
		cfg, home, _ := fakeHermesGatewayStop(t, "unconfirmed")
		err := stopHermesTaskGateway(cfg, home, time.Second)
		if err == nil || !strings.Contains(err.Error(), "still running after 1s") {
			t.Fatalf("stop error = %v, want a timeout", err)
		}
	})
}

// fakeHermesGatewayStop installs a Hermes whose `gateway stop` runs script with
// n set to the number of calls so far, and returns a counter of those calls.
func fakeHermesGatewayStop(t *testing.T, script string) (Config, string, func() int) {
	t.Helper()
	home, tools := t.TempDir(), t.TempDir()
	path, record := filepath.Join(tools, "hermes"), filepath.Join(tools, "calls")
	writeTestExecutable(t, path, []byte(`#!/bin/sh
unconfirmed() {
	echo "Gateway stop was not confirmed; a gateway may still be running." >&2
	exit 1
}
echo stop >> "$RECORD"
n=$(($(wc -l < "$RECORD")))
`+script+"\nexit 0\n"))
	if err := os.WriteFile(filepath.Join(home, "gateway.lock"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{ExecutablePath: path, Logger: slog.Default(), Env: map[string]string{"HERMES_HOME": home, "RECORD": record}}
	return cfg, home, func() int {
		data, _ := os.ReadFile(record)
		return strings.Count(string(data), "\n")
	}
}

func TestStopHermesTaskGatewayRejectsHostState(t *testing.T) {
	home, host := t.TempDir(), t.TempDir()
	path := filepath.Join(host, "gateway.pid")
	if err := os.WriteFile(path, []byte("host gateway"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(path, filepath.Join(home, "gateway.pid")); err != nil {
		t.Fatal(err)
	}
	cfg := Config{ExecutablePath: filepath.Join(home, "must-not-run"), Env: map[string]string{"HERMES_HOME": home}}
	if err := StopHermesTaskGateway(cfg, home); err == nil || !strings.Contains(err.Error(), "non-local") {
		t.Fatalf("cleanup through host PID link = %v, want refusal", err)
	}
}

func TestStopHermesTaskGatewayLegacyFlag(t *testing.T) {
	for _, tc := range []struct {
		name, output, code string
		wantCalls          int
		wantErr            bool
	}{
		{"unsupported flag", "hermes: error: unrecognized arguments: --yes", "2", 2, false},
		{"busy gateway", "Refusing to stop the gateway while sessions are live", "1", 1, true},
		{"other parser error", "hermes: error: unrecognized arguments: --profile", "2", 1, true},
		{"runtime error", "hermes: error: unrecognized arguments: --yes", "1", 1, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home, tools := t.TempDir(), t.TempDir()
			record, path := filepath.Join(tools, "invocation"), filepath.Join(tools, "hermes")
			writeTestExecutable(t, path, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" >> \"$RECORD\"\ncase \"$*\" in *--yes) printf '%s\\n' \"$STOP_ERROR\" >&2; exit \"$STOP_EXIT\";; esac\n"))
			if err := os.WriteFile(filepath.Join(home, "gateway.lock"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
			cfg := Config{ExecutablePath: path, Logger: slog.Default(), Env: map[string]string{
				"HERMES_HOME": home, "RECORD": record, "STOP_ERROR": tc.output, "STOP_EXIT": tc.code,
			}}
			if err := StopHermesTaskGateway(cfg, home); (err != nil) != tc.wantErr {
				t.Fatalf("stop error = %v, wantErr=%v", err, tc.wantErr)
			}
			got, err := os.ReadFile(record)
			if err != nil {
				t.Fatal(err)
			}
			want := "--profile\ndefault\ngateway\nstop\n--yes\n"
			if tc.wantCalls == 2 {
				want += "--profile\ndefault\ngateway\nstop\n"
			}
			if string(got) != want {
				t.Fatalf("cleanup invocations = %q, want %q", got, want)
			}
		})
	}
}
