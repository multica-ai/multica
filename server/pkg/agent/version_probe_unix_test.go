//go:build !windows

package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/pkg/taskfailure"
)

// fakeHermesForVersionProbe writes a fake hermes that appends each argv it is
// called with to a log, one line per invocation, and answers with body. It
// returns the script path and the log path.
func fakeHermesForVersionProbe(t *testing.T, body string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "hermes")
	record := filepath.Join(dir, "argv.log")
	content := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> %q\n%s\n", record, body)
	writeTestExecutable(t, script, []byte(content))
	return script, record
}

func readProbeInvocations(t *testing.T, record string) []string {
	t.Helper()
	data, err := os.ReadFile(record)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		t.Fatalf("read argv log: %v", err)
	}
	return strings.Split(strings.TrimRight(string(data), "\n"), "\n")
}

func TestDetectVersionPreservesPublicTraeInstallation(t *testing.T) {
	for _, tc := range []struct {
		name, output, want string
		loadsProjectFile   bool
	}{
		{"public release", "traecli 0.209.1\ninstallation: public", "traecli 0.209.1(public edition)", true},
		{"older public release", "traecli 0.209.0\ninstallation: public", "traecli 0.209.0(public edition)", false},
		{"missing installation marker", "traecli 0.216.0", "traecli 0.216.0", false},
		{"different CLI", "mock-cli 0.216.0\ninstallation: public", "mock-cli 0.216.0", false},
		{"legacy CLI", "trae-cli version 0.121.3", "trae-cli version 0.121.3", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "traecli")
			script := "#!/bin/sh\ncat <<'VERSION'\n" + tc.output + "\nVERSION\n"
			writeTestExecutable(t, path, []byte(script))
			got, err := DetectVersion(t.Context(), NewCommand(path, nil))
			if err != nil || got != tc.want {
				t.Fatalf("version = %q, error = %v; want %q", got, err, tc.want)
			}
			if loads := TraeLoadsProjectInstructions(got); loads != tc.loadsProjectFile {
				t.Fatalf("TraeLoadsProjectInstructions(%q) = %v; want %v", got, loads, tc.loadsProjectFile)
			}
		})
	}
}

// MUL-9132: `hermes --version` runs an update check against GitHub, so the
// Hermes probe must go through `acp --version`, and a Hermes that answers it
// must never see the root `--version`.
func TestDetectVersionHermesUsesACPVersion(t *testing.T) {
	// The root --version "hangs" here, standing in for the slow network fetch:
	// reaching it would fail the test on the timeout as well as the argv check.
	script, record := fakeHermesForVersionProbe(t, `
if [ "$1" = "acp" ] && [ "$2" = "--version" ]; then echo 0.22.5; exit 0; fi
if [ "$1" = "--version" ]; then exec sleep 30; fi
exit 2`)
	orig := detectVersionTimeout
	detectVersionTimeout = 5 * time.Second
	t.Cleanup(func() { detectVersionTimeout = orig })

	version, err := DetectVersion(context.Background(), Command{Path: script}.ForVersionProbe("hermes"))
	if err != nil {
		t.Fatalf("DetectVersion: %v", err)
	}
	if version != "0.22.5" {
		t.Fatalf("version = %q, want 0.22.5", version)
	}
	if got, want := readProbeInvocations(t, record), []string{"acp --version"}; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("invocations = %q, want %q", got, want)
	}
}

// A custom runtime's fixed_args are Hermes global flags (`-p <profile>`), which
// argparse accepts only before the subcommand — the same position the backend
// launches them in.
func TestDetectVersionHermesKeepsLaunchPrefixBeforeACP(t *testing.T) {
	script, record := fakeHermesForVersionProbe(t, `echo 0.22.5`)

	cmd := NewCommand(script, []string{"-p", "work"}).ForVersionProbe("hermes")
	if _, err := DetectVersion(context.Background(), cmd); err != nil {
		t.Fatalf("DetectVersion: %v", err)
	}
	if got, want := readProbeInvocations(t, record), []string{"-p work acp --version"}; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("invocations = %q, want %q", got, want)
	}
}

// A Hermes older than v0.14.0 has no `acp --version`; argparse rejects it with
// exit 2 and the probe falls back to the root `--version`.
func TestDetectVersionHermesFallsBackWhenACPVersionIsRejected(t *testing.T) {
	script, record := fakeHermesForVersionProbe(t, `
if [ "$1" = "--version" ]; then echo "Hermes Agent v0.13.0 (2026.5.7)"; exit 0; fi
echo "hermes: error: unrecognized arguments: --version" >&2
exit 2`)

	version, err := DetectVersion(context.Background(), Command{Path: script}.ForVersionProbe("hermes"))
	if err != nil {
		t.Fatalf("DetectVersion: %v", err)
	}
	if version != "Hermes Agent v0.13.0 (2026.5.7)" {
		t.Fatalf("version = %q, want the root --version line", version)
	}
	if got, want := readProbeInvocations(t, record), []string{"acp --version", "--version"}; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("invocations = %q, want %q", got, want)
	}
}

// A hang is not a rejection: falling back would spend the rest of the budget on
// the root `--version` and its network check, the thing this probe avoids.
func TestDetectVersionHermesDoesNotFallBackOnTimeout(t *testing.T) {
	script, record := fakeHermesForVersionProbe(t, `exec sleep 30`)
	orig := detectVersionTimeout
	detectVersionTimeout = time.Second
	t.Cleanup(func() { detectVersionTimeout = orig })

	_, err := DetectVersion(context.Background(), Command{Path: script}.ForVersionProbe("hermes"))
	if !errors.Is(err, context.DeadlineExceeded) || !strings.Contains(err.Error(), "version probe timed out") {
		t.Fatalf("hanging Hermes probe error = %v, want an explicit timeout", err)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || !strings.Contains(err.Error(), exitErr.Error()) || !strings.Contains(err.Error(), script) {
		t.Fatalf("hanging Hermes probe error = %v, want the executable and original process error", err)
	}
	if got := taskfailure.Classify(err.Error()); got != taskfailure.ReasonAgentProcessFailure {
		t.Fatalf("hanging Hermes probe classification = %s, want %s; error: %v", got, taskfailure.ReasonAgentProcessFailure, err)
	}
	// The kill can land before a cold shell writes its log line, so assert only
	// that the root --version never ran.
	for _, got := range readProbeInvocations(t, record) {
		if got != "acp --version" {
			t.Fatalf("hermes was invoked as %q after the probe timed out; want no fallback", got)
		}
	}
}

func TestDetectVersionNonzeroExitIsNotATimeout(t *testing.T) {
	script, _ := fakeHermesForVersionProbe(t, `exit 3`)
	_, err := DetectVersion(context.Background(), Command{Path: script})
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 3 || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("version probe error = %v, want ordinary exit status 3", err)
	}
}

// Every other provider keeps the plain `--version` probe.
func TestDetectVersionOtherProvidersKeepRootVersion(t *testing.T) {
	script, record := fakeHermesForVersionProbe(t, `echo 1.2.3`)

	if _, err := DetectVersion(context.Background(), Command{Path: script}.ForVersionProbe("claude")); err != nil {
		t.Fatalf("DetectVersion: %v", err)
	}
	if got, want := readProbeInvocations(t, record), []string{"--version"}; strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("invocations = %q, want %q", got, want)
	}
}

func TestDetectVersionFailureIncludesStderr(t *testing.T) {
	script, _ := fakeHermesForVersionProbe(t, `
printf 'GitHub Copilot CLI was not found.\n  Run copilot to install it.\napi_key=hunter2\nproxy https://user:example-pass@proxy.invalid:8080 and http://example-token@proxy.invalid failed\n' >&2
exit 127`)
	_, err := DetectVersion(context.Background(), Command{Path: script})
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 127 {
		t.Fatalf("version probe error = %v, want exit status 127 in the chain", err)
	}
	msg := err.Error()
	if !strings.Contains(msg, "exit status 127; stderr: GitHub Copilot CLI was not found. Run copilot to install it.") {
		t.Errorf("version probe error = %q, want the stderr on one line", msg)
	}
	for _, secret := range []string{"hunter2", "example-pass", "example-token"} {
		if strings.Contains(msg, secret) {
			t.Errorf("version probe error leaked %q: %q", secret, msg)
		}
	}
	if !strings.Contains(msg, "@proxy.invalid:8080") {
		t.Errorf("version probe error = %q, want the proxy host kept", msg)
	}
}

func TestDetectVersionFailureBoundsStderr(t *testing.T) {
	script, _ := fakeHermesForVersionProbe(t, `
i=0; while [ $i -lt 400 ]; do echo "noise noise noise" >&2; i=$((i+1)); done
echo "the actual reason" >&2
exit 1`)
	_, err := DetectVersion(context.Background(), Command{Path: script})
	if err == nil || !strings.HasSuffix(err.Error(), "the actual reason") {
		t.Fatalf("version probe error = %v, want the end of stderr", err)
	}
	if _, excerpt, _ := strings.Cut(err.Error(), "stderr: "); len(excerpt) > versionProbeStderrBytes+len("...") {
		t.Errorf("stderr excerpt is %d bytes, want at most %d", len(excerpt), versionProbeStderrBytes)
	}
}
