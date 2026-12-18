//go:build darwin

package agent

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// macOS hides the environment of its own binaries, so a detached tree of
// them carries the scope's value where no scan can read it, and the group it
// runs in is led by a shell that is already gone. This is MUL-11349's
// reproduction, run the way Claude Code's Bash tool runs every command: in a
// session of its own. The lineage tracker saw the shell lead that session.
//
// The shell exits as soon as it has detached the job. While another run keeps
// the tracker busy, that used to happen before the tracker looked at the
// shell's fork.
func TestWaitOwnedProcessTreeStopsDetachedSystemBinaries(t *testing.T) {
	t.Parallel()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	busy := NewCommand("/bin/sh", nil).exec(context.Background(), "-c", `while :; do /usr/bin/true; done`)
	if err := startOwnedProcessTree(busy, logger); err != nil {
		t.Fatal(err)
	}
	defer func() {
		signalProcessGroup(busy, syscall.SIGKILL)
		_ = waitOwnedProcessTree(busy)
	}()
	for i := range 3 {
		cmd, pidFile := startRunScopeFixture(t, context.Background(), `/usr/bin/perl -e 'use POSIX (); POSIX::setsid(); exec "/bin/sh", "-c", shift' '
(sleep 99994 | tail -n 5) &
echo $! >> "$SCOPE_PID_FILE"
/bin/sh -c "while :; do sleep 1; done" </dev/null >/dev/null 2>&1 &
echo $! >> "$SCOPE_PID_FILE"
exit 144
' </dev/null >/dev/null 2>&1 &
sleep 0.5
exit 0
`)
		if err := waitOwnedProcessTree(cmd); err != nil {
			t.Fatalf("run %d: err = %v", i, err)
		}
		pids := readRunScopePIDs(t, pidFile)
		if len(pids) != 2 {
			t.Fatalf("run %d: pids = %v, want the pipeline's subshell and the loop", i, pids)
		}
		waitRunScopeProcessesGone(t, pids, time.Second)
	}
}

// BenchmarkRunScopeLineage measures what following a fork-heavy run costs
// the daemon: its own CPU time as a share of one core while the run lasts,
// with ("scoped") and without ("plain") a run scope. The cc workload is a
// parallel C build of 400 files, a few thousand processes a second.
//
//	go test ./pkg/agent -run '^$' -bench RunScopeLineage -benchtime 5x
func BenchmarkRunScopeLineage(b *testing.B) {
	dir := b.TempDir()
	for i := range 400 {
		src := fmt.Sprintf("int f%d(int x) { return x * %d; }\n", i, i)
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%d.c", i)), []byte(src), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	workloads := []struct{ name, script string }{
		{"fork-loop", `i=0; while [ $i -lt 3000 ]; do /usr/bin/true; i=$((i+1)); done`},
		{"cc-400-j8", `cd "` + dir + `" && rm -f *.o && ls *.c | xargs -P 8 -n 1 cc -O1 -c`},
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, w := range workloads {
		for _, scoped := range []bool{false, true} {
			name := w.name + "/plain"
			if scoped {
				name = w.name + "/scoped"
			}
			b.Run(name, func(b *testing.B) {
				var cpu, wall time.Duration
				for range b.N {
					cmd := NewCommand("/bin/sh", nil).exec(context.Background(), "-c", w.script)
					c0, w0 := runScopeBenchCPU(), time.Now()
					var err error
					if scoped {
						if err = startOwnedProcessTree(cmd, logger); err == nil {
							err = waitOwnedProcessTree(cmd)
						}
					} else {
						err = cmd.Run()
					}
					if err != nil {
						b.Fatal(err)
					}
					wall += time.Since(w0)
					cpu += runScopeBenchCPU() - c0
				}
				b.ReportMetric(100*float64(cpu)/float64(wall), "daemon-cpu-%")
			})
		}
	}
}

func runScopeBenchCPU() time.Duration {
	var ru syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru)
	return time.Duration(ru.Utime.Nano() + ru.Stime.Nano())
}
