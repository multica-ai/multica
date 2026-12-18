//go:build linux || darwin

package agent

import (
	"log/slog"
	"os"
	"os/exec"
	"sort"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

// runScope tracks one runtime launch from startOwnedProcessTree until its
// leader is reaped. See run_scope.go.
type runScope struct {
	cmd    *exec.Cmd
	logger *slog.Logger
	// leader is the runtime process itself. Its PID is also the ID of the
	// process group every descendant starts in.
	leader ProcessIdentity

	// cancelled records that the run's context ended before the leader was
	// reaped, so whatever is left gets SIGKILL straight away.
	cancelled atomic.Bool
	// exited is set once the leader's exit has been observed. It is still
	// unreaped, so its PID, and therefore its group ID, cannot be reused.
	exited atomic.Bool

	mu sync.Mutex
	// waited is set right before cmd.Wait reaps the leader. From then on the
	// group ID may name an unrelated group, so the leader group is not
	// signalled again.
	waited bool
	// remaining is what the stop before cmd.Wait could not end.
	remaining []runScopeProcess
}

var runScopes sync.Map // *exec.Cmd → *runScope

func forgetRunScope(cmd *exec.Cmd) { runScopes.Delete(cmd) }

func lookupRunScope(cmd *exec.Cmd) *runScope {
	if cmd == nil {
		return nil
	}
	if s, ok := runScopes.Load(cmd); ok {
		return s.(*runScope)
	}
	return nil
}

// prepareRunScope runs before Start. It takes over cmd.Cancel so a
// cancellation that lands while the leader is exited but not yet reaped
// neither signals the group a second time nor turns a clean exit into a
// context error: os/exec reports the context error whenever Cancel returns
// nil, and the window in which that can happen is now as long as the stop.
func prepareRunScope(cmd *exec.Cmd, logger *slog.Logger) *runScope {
	if logger == nil {
		logger = slog.Default()
	}
	s := &runScope{cmd: cmd, logger: logger}
	if cancel := cmd.Cancel; cancel != nil {
		cmd.Cancel = func() error {
			s.cancelled.Store(true)
			if s.exited.Load() {
				return os.ErrProcessDone
			}
			return cancel()
		}
	}
	return s
}

// attach records the started leader. A leader whose identity cannot be read
// gets no scope: without its start time nothing can be proven to be its own,
// and the backend falls back to reaping the leader alone.
func (s *runScope) attach() {
	info, err := readCursorUnixProcessInfo(s.cmd.Process.Pid)
	if err != nil {
		s.logger.Warn("could not identify a runtime process; processes it leaves behind will not be stopped",
			"pid", s.cmd.Process.Pid, "error", err)
		return
	}
	s.leader = ProcessIdentity{PID: info.pid, Start: info.start}
	runScopes.Store(s.cmd, s)
}

// waitOwnedProcessTree replaces cmd.Wait for a runtime process: it waits for
// the leader to exit, stops every process the launch left behind while the
// leader is still unreaped, then reaps the leader and returns Wait's result
// unchanged. Whatever cannot be stopped within the budget is logged and kept
// on record for the next daemon start; it never changes the result.
//
// Call it where the backend has decided the run is over, after its output has
// been read: a launch wrapper may exit before the program it started has
// written everything.
func waitOwnedProcessTree(cmd *exec.Cmd) error {
	err := waitOwnedProcessLeader(cmd)
	releaseProcessGroup(cmd)
	return err
}

// waitOwnedProcessLeader is waitOwnedProcessTree for a caller that has to
// inspect the reaped tree before it drops ownership with releaseProcessGroup
// (codex confirms the group is gone, which on Windows needs the Job Object).
func waitOwnedProcessLeader(cmd *exec.Cmd) error {
	awaitLeaderExit(cmd)
	return reapOwnedLeader(cmd)
}

// awaitLeaderExit blocks until the leader exits and leaves it unreaped.
func awaitLeaderExit(cmd *exec.Cmd) {
	if err := waitLeaderExit(cmd.Process.Pid); err != nil {
		// The leader may already have been reaped elsewhere; from here only
		// the identity check in signalLeaderGroup keeps the group safe.
		slog.Default().Warn("could not observe the runtime's exit before reaping it", "pid", cmd.Process.Pid, "error", err)
	}
	if s := lookupRunScope(cmd); s != nil {
		s.exited.Store(true)
	}
}

// reapOwnedLeader stops what the exited leader left behind, then reaps it.
// releaseProcessGroup reports the outcome of the stop.
func reapOwnedLeader(cmd *exec.Cmd) error {
	s := lookupRunScope(cmd)
	if s == nil {
		return cmd.Wait()
	}
	remaining := s.stop(!s.cancelled.Load())
	s.mu.Lock()
	s.waited = true
	s.remaining = remaining
	s.mu.Unlock()
	return cmd.Wait()
}

func (w *ownedProcessExit) watch() {
	awaitLeaderExit(w.cmd)
	close(w.exited)
}

func (w *ownedProcessExit) reap() error {
	err := reapOwnedLeader(w.cmd)
	releaseProcessGroup(w.cmd)
	return err
}

// releaseRunScope ends the scope for releaseProcessGroup, keeping the record
// of a stop that did not converge.
func releaseRunScope(cmd *exec.Cmd) {
	s := lookupRunScope(cmd)
	if s == nil {
		observeProcessGroupEnd(cmd)
		return
	}
	s.mu.Lock()
	remaining := s.remaining
	s.mu.Unlock()
	s.finish(remaining)
}

// releaseOwnedProcessTree is the exit path for a process whose leader was
// already reaped by cmd.Wait: probes, whose wrapper may exit before the
// program it started has printed, and the collector, which drains its own
// pipes. Everything left goes straight to SIGKILL, as it always has for a
// probe.
func releaseOwnedProcessTree(cmd *exec.Cmd) {
	s := lookupRunScope(cmd)
	if s == nil {
		signalProcessGroup(cmd, syscall.SIGKILL)
		releaseProcessGroup(cmd)
		return
	}
	remaining := s.stop(false)
	s.mu.Lock()
	s.remaining = remaining
	s.mu.Unlock()
	releaseProcessGroup(cmd)
}

// killOwnedProcessTree is the teardown of a discovery probe that is done
// with its process: everything in the scope gets SIGKILL now, the leader
// first, and the leader is reaped with Process.Wait rather than cmd.Wait,
// which would also wait for a descendant outside every proof that still holds
// an inherited pipe.
func killOwnedProcessTree(cmd *exec.Cmd) {
	s := lookupRunScope(cmd)
	if s == nil {
		signalProcessGroup(cmd, syscall.SIGKILL)
		_, _ = cmd.Process.Wait()
		releaseProcessGroup(cmd)
		return
	}
	s.cancelled.Store(true)
	s.signalLeaderGroup(syscall.SIGKILL)
	awaitLeaderExit(cmd)
	remaining := s.stop(false)
	s.mu.Lock()
	s.waited = true
	s.remaining = remaining
	s.mu.Unlock()
	_, _ = cmd.Process.Wait()
	releaseProcessGroup(cmd)
}

// finish drops the scope. A stop that did not converge keeps the record of
// the leader group, with its remaining members, so the next daemon start
// tries again.
func (s *runScope) finish(remaining []runScopeProcess) {
	forgetRunScope(s.cmd)
	if len(remaining) == 0 {
		observeProcessGroupEnd(s.cmd)
		return
	}
	pids := make([]int, 0, len(remaining))
	var members []ProcessIdentity
	for _, p := range remaining {
		pids = append(pids, p.pid)
		if p.pgid == s.leader.PID {
			members = append(members, ProcessIdentity{PID: p.pid, Start: p.start})
		}
	}
	sort.Ints(pids)
	s.logger.Warn("processes left behind by the runtime are still running after SIGKILL; the next daemon start will try again",
		"runtime_pid", s.leader.PID, "pids", pids)
	keepProcessGroupRecord(s.cmd, members)
}

// signalLeaderGroup sends sig to the leader's group while that group can
// still only be this launch's: before cmd.Wait reaps the leader, or after it
// when no other process holds the leader's PID.
func (s *runScope) signalLeaderGroup(sig syscall.Signal) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.waited || !s.leaderGroupIsOurs() {
		return
	}
	if err := syscall.Kill(-s.leader.PID, sig); err != nil {
		_ = s.cmd.Process.Signal(sig)
	}
}

// leaderGroupIsOurs reports whether the group ID still names the leader's
// group. The kernel does not reuse a PID while a group has it as its ID, so
// the group is ours while the leader holds the PID, or while nothing does.
func (s *runScope) leaderGroupIsOurs() bool {
	info, err := readCursorUnixProcessInfo(s.leader.PID)
	if err != nil {
		return piProcessMissing(s.leader.PID, err)
	}
	return info.start == s.leader.Start
}

// runScopeProcess is one process a scan proved to belong to the scope.
type runScopeProcess struct {
	pid, ppid, pgid int
	start           uint64
}

// stop signals what the scope left behind until a scan finds nothing:
// SIGTERM once, SIGKILL after the grace (or at once unless gentle), and
// SIGKILL again for anything forked in the meantime. Rescanning rather than
// signalling once is what catches a process that forked while the first
// signal was on its way (actions/runner#4601).
//
// It returns what is still running when the budget runs out.
func (s *runScope) stop(gentle bool) []runScopeProcess {
	deadline := time.Now().Add(runScopeStopBudget)
	var termUntil time.Time
	termed := false
	reported := false
	for {
		targets, err := s.scan()
		if err != nil {
			s.logger.Warn("could not list processes left behind by the runtime", "runtime_pid", s.leader.PID, "error", err)
		}
		if len(targets) == 0 {
			if err == nil {
				return nil
			}
		} else if !reported {
			reported = true
			pids := make([]int, 0, len(targets))
			for _, p := range targets {
				pids = append(pids, p.pid)
			}
			sort.Ints(pids)
			s.logger.Info("stopping processes left behind by the runtime", "runtime_pid", s.leader.PID, "pids", pids)
		}
		now := time.Now()
		if !now.Before(deadline) {
			return targets
		}
		if gentle && s.cancelled.Load() {
			gentle = false
		}
		if gentle && termUntil.IsZero() {
			termUntil = now.Add(runScopeTermGrace)
		}
		kill := !gentle || !now.Before(termUntil)
		switch {
		case kill:
			s.signalLeaderGroup(syscall.SIGKILL)
		case !termed:
			termed = true
			s.signalLeaderGroup(syscall.SIGTERM)
		}
		pause := 50 * time.Millisecond
		if kill {
			pause = 10 * time.Millisecond
		}
		time.Sleep(pause)
	}
}

// scan lists the running members of the leader's process group.
func (s *runScope) scan() ([]runScopeProcess, error) {
	if !s.leaderGroupIsOurs() {
		return nil, nil
	}
	all, err := listCursorUnixProcessInfos()
	if err != nil {
		return nil, err
	}
	self := os.Getpid()
	var targets []runScopeProcess
	for _, info := range all {
		if info.zombie || info.pid == self || info.pgid != s.leader.PID || info.start < s.leader.Start {
			continue
		}
		targets = append(targets, runScopeProcess{pid: info.pid, ppid: info.ppid, pgid: info.pgid, start: info.start})
	}
	return targets, nil
}
