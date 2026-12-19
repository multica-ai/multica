//go:build !windows

package agent

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
	"time"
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
	const gateway = "wrapped --profile default gateway run --quiet --external-supervisor lazy=1\n"
	const repair = "wrapped --profile default pm repair lazy=\n"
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
			home, tools := t.TempDir(), t.TempDir()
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

func TestStopHermesTaskGateway(t *testing.T) {
	home, tools := t.TempDir(), t.TempDir()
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
	if want := "wrapped\n--profile\ndefault\ngateway\nstop\n--yes\n" + home + "\n"; string(got) != want {
		t.Fatalf("cleanup invocation = %q, want %q", got, want)
	}
}

func TestStopHermesTaskGatewayLeavesSharedOwner(t *testing.T) {
	for _, name := range []string{"gateway.lock", "gateway.pid"} {
		t.Run(name, func(t *testing.T) {
			home, owner, tools := t.TempDir(), t.TempDir(), t.TempDir()
			record, path := filepath.Join(tools, "invocation"), filepath.Join(tools, "hermes")
			writeTestExecutable(t, path, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$RECORD\"\n"))
			target := filepath.Join(owner, name)
			if err := os.WriteFile(target, []byte("container gateway"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, filepath.Join(home, name)); err != nil {
				t.Fatal(err)
			}
			cfg := Config{ExecutablePath: path, Logger: slog.Default(), Env: map[string]string{"HERMES_HOME": home, "RECORD": record}}
			if err := StopHermesTaskGateway(cfg, home); err != nil {
				t.Fatalf("cleanup of an attached home = %v, want nil", err)
			}
			if _, err := os.Stat(record); !os.IsNotExist(err) {
				t.Fatal("cleanup must not stop a gateway owned by another home")
			}
		})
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
