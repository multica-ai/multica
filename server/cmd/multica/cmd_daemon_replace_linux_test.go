//go:build linux

package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"testing"
)

const (
	replaceStageEnv = "MULTICA_TEST_REPLACE_STAGE"
	replaceHomeEnv  = "MULTICA_TEST_REPLACE_HOME"
	replacePortEnv  = "MULTICA_TEST_REPLACE_PORT"
)

// TestReplaceDaemonInPlaceProcess is the daemon under test. The "old" image
// takes the profile lock and the health port and replaces itself; the "new"
// one must get both.
func TestReplaceDaemonInPlaceProcess(t *testing.T) {
	stage := os.Getenv(replaceStageEnv)
	if stage == "" {
		t.Skip("subprocess helper")
	}
	t.Setenv("HOME", os.Getenv(replaceHomeEnv))
	if _, err := acquireDaemonProfileLock("", false); err != nil {
		t.Fatalf("%s image: %v", stage, err)
	}
	if _, err := net.Listen("tcp", os.Getenv(replacePortEnv)); err != nil {
		t.Fatalf("%s image: %v", stage, err)
	}
	fmt.Printf("%s image pid=%d\n", stage, os.Getpid())
	if stage == "new" {
		return
	}
	ctx, stop := notifyShutdownContext(context.Background())
	bin := os.Args[0]
	if stage == "broken" {
		bin = "/nonexistent/multica"
	}
	t.Setenv(replaceStageEnv, "new")
	err := replaceDaemonInPlace(ctx, stop, bin, []string{"-test.run=^TestReplaceDaemonInPlaceProcess$"}, os.Environ())
	t.Fatalf("still the old image: %v", err)
}

func TestReplaceDaemonInPlace(t *testing.T) {
	run := func(t *testing.T, stage string) (pid int, output string, err error) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		addr := ln.Addr().String()
		ln.Close()
		cmd := exec.Command(os.Args[0], "-test.run=^TestReplaceDaemonInPlaceProcess$")
		cmd.Env = append(os.Environ(), replaceStageEnv+"="+stage, replaceHomeEnv+"="+t.TempDir(), replacePortEnv+"="+addr)
		out, err := cmd.CombinedOutput()
		return cmd.Process.Pid, string(out), err
	}

	t.Run("the new image keeps the PID and gets the lock and port", func(t *testing.T) {
		pid, out, err := run(t, "old")
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		for _, stage := range []string{"old", "new"} {
			if want := fmt.Sprintf("%s image pid=%d\n", stage, pid); !strings.Contains(out, want) {
				t.Fatalf("output lacks %q:\n%s", want, out)
			}
		}
	})

	t.Run("a binary that cannot run is reported", func(t *testing.T) {
		_, out, err := run(t, "broken")
		if err == nil || !strings.Contains(out, "replace daemon with /nonexistent/multica") {
			t.Fatalf("err=%v\n%s", err, out)
		}
	})

	t.Run("a stop during the drain wins", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := replaceDaemonInPlace(ctx, func() {}, "/nonexistent/multica", nil, nil); err != nil {
			t.Fatalf("err = %v, want a plain exit without a restart", err)
		}
	})
}
