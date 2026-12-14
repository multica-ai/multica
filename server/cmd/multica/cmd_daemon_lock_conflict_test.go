package main

import (
	"bytes"
	"context"
	"os"
	"os/exec"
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
	if err := os.Setenv("HOME", home); err != nil {
		t.Fatal(err)
	}
	if err := os.Setenv("USERPROFILE", home); err != nil {
		t.Fatal(err)
	}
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

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestDaemonForegroundLockConflictCLIHelper$", "--",
		"daemon", "start", "--foreground", "--profile", profile)
	cmd.Env = append(os.Environ(),
		"MULTICA_TEST_DAEMON_LOCK_CONFLICT_HELPER=1",
		"MULTICA_TEST_DAEMON_LOCK_CONFLICT_HOME="+home,
	)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	err = cmd.Run()
	if ctx.Err() != nil {
		t.Fatalf("daemon start did not exit after the profile lock conflict: %v; stderr=%s", ctx.Err(), stderr.String())
	}
	exitErr, ok := err.(*exec.ExitError)
	if !ok {
		t.Fatalf("daemon start error = %v, want process exit error; stderr=%s", err, stderr.String())
	}
	if got := exitErr.ExitCode(); got != cli.ExitGeneric {
		t.Fatalf("daemon start exit code = %d, want %d; stderr=%s", got, cli.ExitGeneric, stderr.String())
	}
	want := `daemon profile "` + profile + `" is already running or starting`
	if !strings.Contains(stderr.String(), want) {
		t.Fatalf("daemon start stderr = %q, want lock conflict %q", stderr.String(), want)
	}
}
