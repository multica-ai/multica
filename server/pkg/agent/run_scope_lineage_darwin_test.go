//go:build darwin

package agent

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

// macOS hides the environment of its own binaries, so a detached tree of
// them carries the scope's value where no scan can read it, and the group it
// runs in is led by a shell that is already gone. This is MUL-11349's
// reproduction, run the way Claude Code's Bash tool runs every command: in a
// session of its own. The lineage tracker saw the shell lead that session.
//
// The run ends as soon as the shell has detached the job, while the tracker
// may still be waiting to list what was forked; another run keeps it busy in
// the second pass. In the zombie case the shell is not reaped until later, so
// it can no longer be watched when the tracker lists it, but it still links
// the job to the run.
func TestWaitOwnedProcessTreeStopsDetachedSystemBinaries(t *testing.T) {
	t.Parallel()

	detach := `/usr/bin/perl -e 'use POSIX (); POSIX::setsid(); exec "/bin/sh", "-c", shift' '
(sleep 99994 | tail -n 5) &
echo $! >> "$SCOPE_PID_FILE"
/bin/sh -c "while :; do sleep 1; done" </dev/null >/dev/null 2>&1 &
echo $! >> "$SCOPE_PID_FILE"
exit 144
' </dev/null >/dev/null 2>&1
exit 0
`
	zombie := `/usr/bin/perl -e 'use POSIX (); if (fork) { select undef, undef, undef, 0.3; exit 0 } POSIX::setsid(); exec "/bin/sh", "-c", shift' '
(sleep 99994 | tail -n 5) &
echo $! >> "$SCOPE_PID_FILE"
exit 144
' </dev/null >/dev/null 2>&1
exit 0
`
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, busy := range []bool{false, true} {
		if busy {
			other := NewCommand("/bin/sh", nil).exec(context.Background(), "-c", `while :; do /usr/bin/true; done`)
			if err := startOwnedProcessTree(other, logger); err != nil {
				t.Fatal(err)
			}
			defer func() {
				signalProcessGroup(other, syscall.SIGKILL)
				_ = waitOwnedProcessTree(other)
			}()
		}
		for _, c := range []struct {
			name   string
			script string
			pids   int
		}{{"detach", detach, 2}, {"zombie", zombie, 1}} {
			for i := range 5 {
				cmd, pidFile := startRunScopeFixture(t, context.Background(), c.script)
				if err := waitOwnedProcessTree(cmd); err != nil {
					t.Fatalf("%s busy=%v run %d: err = %v", c.name, busy, i, err)
				}
				pids := readRunScopePIDs(t, pidFile)
				if len(pids) != c.pids {
					t.Fatalf("%s busy=%v run %d: pids = %v, want %d", c.name, busy, i, pids, c.pids)
				}
				waitRunScopeProcessesGone(t, pids, time.Second)
			}
		}
	}
}

// The kernel reports an exit slightly before the process reads as gone. An
// entry kept because its process still looked alive would never be dropped,
// and would claim whatever is given that PID next (GH #13914).
func TestRunScopeLineageForgetsEveryExitedProcess(t *testing.T) {
	t.Parallel()

	cmd, _ := startRunScopeFixture(t, context.Background(), `i=0; while [ $i -lt 1500 ]; do /usr/bin/true; i=$((i+1)); done`)
	scope := lookupRunScope(cmd)
	if err := waitOwnedProcessTree(cmd); err != nil {
		t.Fatal(err)
	}
	followed := func() (pids []int) {
		runScopeLineage.mu.Lock()
		defer runScopeLineage.mu.Unlock()
		for pid, e := range runScopeLineage.procs {
			if e.scope == scope {
				pids = append(pids, pid)
			}
		}
		return pids
	}
	deadline := time.Now().Add(5 * time.Second)
	for len(followed()) > 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if pids := followed(); len(pids) > 0 {
		t.Fatalf("%d processes of an ended run are still followed: %v", len(pids), pids)
	}
}

// A `multica env start` job leads a session of its own. When its PID once
// belonged to a run's process, neither the job nor its children are the run's
// (GH #13914).
func TestRunScopeLineageDoesNotAdoptAReusedPID(t *testing.T) {
	t.Parallel()

	job := exec.Command("/bin/sh", "-c", "sleep 60 & wait")
	job.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := job.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = syscall.Kill(-job.Process.Pid, syscall.SIGKILL)
		_ = job.Wait()
	}()
	var children []int
	for deadline := time.Now().Add(5 * time.Second); len(children) == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the job did not start its child")
		}
		children, _ = listLineagePIDs(procPPIDOnly, job.Process.Pid)
	}
	info, err := readLineageInfo(job.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}

	kq, err := unix.Kqueue()
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(kq)
	// The run's process that had the job's PID before it.
	l := &lineageTracker{kq: kq, procs: map[int]lineageEntry{
		info.pid: {start: info.start - 1, scope: &runScope{}},
	}}
	l.adoptNew()
	for _, pid := range append(children, info.pid) {
		if e, ok := l.procs[pid]; ok {
			t.Errorf("process %d of the job was adopted by the run: %+v", pid, e)
		}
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
