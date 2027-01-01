//go:build unix

package daemon

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

func TestExecuteAndDrainDoesNotRefreshModelsAfterShutdown(t *testing.T) {
	// The probes run real processes inside a synctest bubble. On macOS a run
	// scope hands them to a process-wide goroutine, which a bubble can neither
	// own nor share a channel with. Run in a child that turns run scopes off;
	// the switch is read once per process.
	const cleanupEnv = "MULTICA_AGENT_PROCESS_CLEANUP"
	if os.Getenv(cleanupEnv) != "group" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
		cmd.Env = append(os.Environ(), cleanupEnv+"=group")
		out, err := cmd.CombinedOutput()
		if err != nil || !strings.Contains(string(out), "--- PASS: "+t.Name()) {
			t.Fatalf("child: %v\n%s", err, out)
		}
		return
	}

	bin := filepath.Join(t.TempDir(), "agy")
	writeTestExecutable(t, bin, []byte(`#!/bin/sh
if [ "$1" = --help ]; then
  exit 0
fi
[ "$1" = models ] || exit 1
echo models >> "$0.calls"
echo verified
`))
	backend, err := agent.ResolveBackend("antigravity", agent.Config{ExecutablePath: bin, Logger: slog.Default()})
	if err != nil {
		t.Fatal(err)
	}

	synctest.Test(t, func(t *testing.T) {
		catalog, err := agent.ListModels(t.Context(), "antigravity", agent.Command{Path: bin})
		if err != nil || len(catalog.Models) != 1 || catalog.Models[0].ID != "verified" {
			t.Fatalf("initial catalog = %+v, err = %v", catalog, err)
		}
		time.Sleep(16 * time.Minute) // Inside the stale-while-revalidate window.

		root, stop := context.WithCancel(t.Context())
		d := &Daemon{}
		d.setLifecycleCtx(root)
		stop()
		// Antigravity validates the model inside Execute, even when the
		// daemon has no thinking level or service tier to validate first.
		_, _, err = d.executeAndDrain(t.Context(), backend, "test", agent.ExecOptions{Model: "missing"},
			slog.Default(), "task", "", new(atomic.Int32))
		if err == nil || !strings.Contains(err.Error(), "pick one of: verified") {
			t.Fatalf("expected validation against the stale catalog, got %v", err)
		}
	})

	// The bubble has joined any background refresh.
	if calls, err := os.ReadFile(bin + ".calls"); err != nil || string(calls) != "models\n" {
		t.Fatalf("model probes = %q, err = %v; want only the initial probe", calls, err)
	}
}
