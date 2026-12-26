package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/cli"
)

// TestDaemonForegroundLockConflictCLIHelper runs the real command entry point in
// a subprocess so main's error formatting and process exit status are covered.
func TestDaemonForegroundLockConflictCLIHelper(t *testing.T) {
	if os.Getenv("MULTICA_TEST_DAEMON_LOCK_CONFLICT_HELPER") != "1" {
		return
	}
	home := os.Getenv("MULTICA_TEST_DAEMON_LOCK_CONFLICT_HOME")
	if home == "" {
		t.Fatal("missing test home")
	}
	// The child's TestMain moved HOME to its own scratch dir; share the
	// parent's home so both processes contend for the same profile lock.
	if err := os.Setenv("HOME", home); err != nil {
		t.Fatal(err)
	}
	if err := os.Setenv("USERPROFILE", home); err != nil {
		t.Fatal(err)
	}
	// Never refresh a real Run key, LaunchAgent, or XDG/systemd entry.
	syncDaemonAutostart = func(string, bool) {}
	for i, arg := range os.Args {
		if arg == "--" {
			os.Args = append([]string{"multica"}, os.Args[i+1:]...)
			main()
			os.Exit(0)
		}
	}
	t.Fatal("missing CLI arguments")
}

func TestDaemonForegroundLockConflictExitsOne(t *testing.T) {
	clearDaemonTaskEnv(t)
	const profile = "daemon-lock-conflict-test"
	home := mkProfiles(t, profile)
	if err := cli.SaveCLIConfigForProfile(cli.CLIConfig{Token: "mul_fake"}, profile); err != nil {
		t.Fatal(err)
	}
	lock, err := acquireDaemonProfileLock(profile, false)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()

	// Run a copy of the test binary from a scratch dir: on Windows main()
	// removes a stale "<exe>.old" next to the running executable.
	executable := copyTestBinary(t)

	// LoadConfig runs before the lock and requires one agent CLI. Offer only
	// a fake one on an isolated PATH, and pin the providers that fall back to
	// fixed Desktop-app install paths to a missing file, so the child never
	// resolves a user-installed agent CLI.
	fakeBin := t.TempDir()
	fakeName, fakeBody := "claude", "#!/bin/sh\nexit 126\n"
	if runtime.GOOS == "windows" {
		fakeName, fakeBody = "claude.bat", "@exit /b 126\r\n"
	}
	if err := os.WriteFile(filepath.Join(fakeBin, fakeName), []byte(fakeBody), 0o755); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "missing-agent")
	// Child main exits directly, skipping its TestMain cleanup, so let the
	// parent test own the scratch dirs the child creates.
	childTemp := t.TempDir()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable, "-test.run=^TestDaemonForegroundLockConflictCLIHelper$", "--",
		"daemon", "start", "--foreground", "--profile", profile)
	cmd.Env = append(environWithoutMultica(),
		"MULTICA_TEST_DAEMON_LOCK_CONFLICT_HELPER=1",
		"MULTICA_TEST_DAEMON_LOCK_CONFLICT_HOME="+home,
		"PATH="+fakeBin,
		// An empty SHELL disables the login-shell agent lookup.
		"SHELL=",
		// A handoff start waits 35s for the lock, past this test's timeout.
		"MULTICA_DAEMON_HANDOFF=",
		"MULTICA_CODEX_PATH="+missing,
		"MULTICA_DSH_PATH="+missing,
		"MULTICA_ZCODE_PATH="+missing,
		"MULTICA_CODEARTS_PATH="+missing,
		"TMPDIR="+childTemp, "TMP="+childTemp, "TEMP="+childTemp,
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err = cmd.Run()
	// On Windows a non-terminal foreground daemon re-points stderr at the
	// profile's crash sink before taking the lock.
	output := stderr.String()
	if runtime.GOOS == "windows" {
		data, readErr := os.ReadFile(daemonStderrLogPathForProfile(profile))
		if readErr != nil && !os.IsNotExist(readErr) {
			t.Fatal(readErr)
		}
		output += string(data)
	}
	if ctx.Err() != nil {
		t.Fatalf("daemon start did not exit after the profile lock conflict: %v; output=%s", ctx.Err(), output)
	}
	exitErr, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("daemon start error = %v, want process exit error; output=%s", err, output)
	}
	if got := exitErr.ExitCode(); got != 1 {
		t.Fatalf("daemon start exit code = %d, want 1; output=%s", got, output)
	}
	want := `daemon profile "` + profile + `" is already running or starting`
	if !strings.Contains(output, want) {
		t.Fatalf("daemon start output = %q, want lock conflict %q", output, want)
	}
}

// environWithoutMultica drops inherited MULTICA_* variables: a host-pinned
// MULTICA_*_PATH would otherwise take precedence over the fake agent on PATH.
func environWithoutMultica() []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(strings.ToUpper(kv), "MULTICA_") {
			continue
		}
		env = append(env, kv)
	}
	return env
}

func copyTestBinary(t *testing.T) string {
	t.Helper()
	dst := filepath.Join(t.TempDir(), filepath.Base(os.Args[0]))
	in, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	_, copyErr := io.Copy(out, in)
	if closeErr := out.Close(); copyErr == nil {
		copyErr = closeErr
	}
	if copyErr != nil {
		t.Fatal(copyErr)
	}
	return dst
}
