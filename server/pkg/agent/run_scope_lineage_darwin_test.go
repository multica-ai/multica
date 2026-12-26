//go:build darwin

package agent

import (
	"context"
	"errors"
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

// startLineageJob starts a shell and its child in a session of their own, as
// `multica env start` does, outside every run scope.
func startLineageJob(t *testing.T) (job cursorUnixProcessInfo, child int) {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", "sleep 60 & wait")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
	})
	for deadline := time.Now().Add(5 * time.Second); child == 0; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the job did not start its child")
		}
		if children, _ := listLineagePIDs(procPPIDOnly, cmd.Process.Pid); len(children) > 0 {
			child = children[0]
		}
	}
	job, err := readLineageInfo(cmd.Process.Pid)
	if err != nil {
		t.Fatal(err)
	}
	return job, child
}

// newLineageTracker returns a tracker that nothing else uses and that handles
// only what the test hands it.
func newLineageTracker(t *testing.T, procs map[int]lineageEntry) *lineageTracker {
	t.Helper()
	kq, err := unix.Kqueue()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = unix.Close(kq) })
	return &lineageTracker{kq: kq, procs: procs}
}

// When a job's PID once belonged to a run's process, neither the job nor its
// child is the run's (GH #13914).
func TestRunScopeLineageDoesNotAdoptAReusedPID(t *testing.T) {
	t.Parallel()

	job, child := startLineageJob(t)
	l := newLineageTracker(t, map[int]lineageEntry{
		job.pid: {start: job.start - 1, scope: &runScope{}},
	})
	l.adoptNew()
	for _, pid := range []int{job.pid, child} {
		if e, ok := l.procs[pid]; ok {
			t.Errorf("process %d of the job was adopted by the run: %+v", pid, e)
		}
	}
}

// An exit report names only a PID. One that is handled after a newer process
// with that PID was recorded must not drop the newer process, whose own exit
// must still drop it.
func TestRunScopeLineageExitReportKeepsANewerProcess(t *testing.T) {
	t.Parallel()

	job, _ := startLineageJob(t)
	l := newLineageTracker(t, map[int]lineageEntry{
		job.pid: {start: job.start, scope: &runScope{}},
	})
	l.exited(job.pid)
	if e, ok := l.procs[job.pid]; !ok || e.start != job.start {
		t.Fatalf("the report of an older process dropped the newer one: %+v", l.procs)
	}

	_ = syscall.Kill(job.pid, syscall.SIGKILL)
	events := make([]unix.Kevent_t, 1)
	for exited := false; !exited; {
		n, err := unix.Kevent(l.kq, nil, events, &unix.Timespec{Sec: 10})
		if err != nil && !errors.Is(err, syscall.EINTR) {
			t.Fatal(err)
		}
		if err == nil && n == 0 {
			t.Fatal("the newer process is not watched")
		}
		exited = n > 0 && events[0].Fflags&unix.NOTE_EXIT != 0
	}
	l.exited(job.pid)
	if len(l.procs) != 0 {
		t.Fatalf("the exited process is still followed: %+v", l.procs)
	}

	// The same report, with the older process still on record.
	other, _ := startLineageJob(t)
	l.procs[other.pid] = lineageEntry{start: other.start - 1, scope: &runScope{}}
	l.exited(other.pid)
	if len(l.procs) != 0 {
		t.Fatalf("the older process is still followed: %+v", l.procs)
	}
}

// A listing can be out of date by the time it is used: a newer process recorded
// under the PID since then stays.
func TestRunScopeLineageOldListingKeepsANewerProcess(t *testing.T) {
	t.Parallel()

	job, _ := startLineageJob(t)
	newer := lineageEntry{start: job.start + 1, scope: &runScope{}}
	l := newLineageTracker(t, map[int]lineageEntry{job.pid: newer})
	if added, err := l.follow(&runScope{}, job); added || err != nil {
		t.Errorf("follow = %v, %v; want false, nil", added, err)
	}
	if e := l.procs[job.pid]; e != newer {
		t.Fatalf("an old listing replaced the newer process: %+v", e)
	}
}

// A process that is running but cannot be read may still be the one on record,
// so the run keeps its identity. launchd stands in for it: anyone can watch
// it, only root can read it.
func TestRunScopeLineageExitReportKeepsWhatItCannotRead(t *testing.T) {
	t.Parallel()

	const launchd = 1
	if _, err := readLineageInfo(launchd); err == nil || errors.Is(err, unix.ESRCH) {
		t.Skipf("launchd is readable here (err = %v)", err)
	}
	scope := &runScope{}
	l := newLineageTracker(t, map[int]lineageEntry{launchd: {start: 1, scope: scope}})
	if err := l.watch(launchd); err != nil {
		t.Skipf("launchd cannot be watched here: %v", err)
	}
	l.exited(launchd)
	if len(l.procs) != 0 {
		t.Errorf("a process that cannot be identified can still link others to the run: %+v", l.procs)
	}
	if !scope.unwatched[ProcessIdentity{PID: launchd, Start: 1}] {
		t.Error("the run lost the identity of a process that is still running")
	}
}

// A process that is running but cannot be watched is still stopped with its
// run, by its exact identity, and its PID links nothing else to the run.
func TestRunScopeLineageKeepsWhatItCannotWatch(t *testing.T) {
	t.Parallel()

	self, err := readLineageInfo(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	job, _ := startLineageJob(t)
	// The job is this process's child, so a run that this process belongs to
	// started it.
	scope := &runScope{logger: slog.New(slog.NewTextHandler(io.Discard, nil)), leader: ProcessIdentity{PID: self.pid, Start: self.start}}
	l := &lineageTracker{kq: -1, procs: map[int]lineageEntry{
		self.pid: {start: self.start, scope: scope},
	}}
	l.adoptNew()
	if e, ok := l.procs[job.pid]; ok {
		t.Errorf("a process that is not watched can still link others to the run: %+v", e)
	}
	targets, err := scope.scan(false)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range targets {
		found = found || p.pid == job.pid && p.start == job.start
	}
	if !found {
		t.Errorf("the run would not stop process %d; targets = %+v", job.pid, targets)
	}
	owner := &runScope{joined: []*runScope{scope}}
	if !owner.startedByLineage(job) {
		t.Error("the scope this one joined does not claim the process")
	}
	reused := job
	reused.start++
	if scope.startedByLineage(reused) {
		t.Error("the run claims a newer process with the same PID")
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
