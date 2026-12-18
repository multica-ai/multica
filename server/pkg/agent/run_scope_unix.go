//go:build linux || darwin

package agent

import (
	"context"
	"errors"
	"fmt"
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
	// token is this scope's runScopeEnv entry; empty in group-only mode.
	token string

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
	// joined are the scopes of processes the daemon started on the runtime's
	// behalf (ACP terminals). Their process groups belong to this scope.
	joined []*runScope
	// lineageGroups are the process groups led by processes the lineage
	// tracker saw this scope start (macOS only).
	lineageGroups []ProcessIdentity
	// owner is the scope this one joined, if any.
	owner atomic.Pointer[runScope]
	// stopCtx ends a stop early; only a scope rebuilt from a crash record,
	// which a daemon shutdown must be able to interrupt, has one.
	stopCtx context.Context

	markersMu sync.Mutex
	// markers caches what a process's environment says about the scope. It
	// cannot change after the process starts.
	markers map[ProcessIdentity]runScopeMarker
}

type runScopeMarker uint8

const (
	markerAbsent  runScopeMarker = iota // the environment is readable and does not name the scope
	markerPresent                       // the environment names the scope
	markerUnknown                       // the environment cannot be read
)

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
	if !runScopeGroupOnly() {
		s.token = newRunScopeToken()
		cmd.Env = withRunScopeEnv(cmd.Environ(), s.token)
	}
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
	if s.token != "" {
		trackRunScopeLineage(s)
	}
}

func (s *runScope) addLineageGroup(id ProcessIdentity) {
	s.mu.Lock()
	s.lineageGroups = append(s.lineageGroups, id)
	s.mu.Unlock()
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
	remaining := s.stop(!s.cancelled.Load(), false)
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
	remaining := s.stop(false, false)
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
	remaining := s.stop(false, false)
	s.mu.Lock()
	s.waited = true
	s.remaining = remaining
	s.mu.Unlock()
	_, _ = cmd.Process.Wait()
	releaseProcessGroup(cmd)
}

// reapRunScopeOrphans stops what a warm runtime's finished run left behind
// while the runtime itself, and every process still descending from it, keeps
// running for the next run. The full stop happens when the process exits.
// Whatever survives is left for that stop.
func reapRunScopeOrphans(cmd *exec.Cmd) {
	if s := lookupRunScope(cmd); s != nil {
		s.stop(true, true)
	}
}

// withOwnerRunScope adds owner's scope to env, for a process the daemon starts
// on the runtime's behalf (an ACP terminal), so the runtime's exit stops
// whatever that process leaves behind.
func withOwnerRunScope(owner *exec.Cmd, env []string) []string {
	if s := lookupRunScope(owner); s != nil && s.token != "" {
		return withRunScopeEnv(env, s.token)
	}
	return env
}

// joinRunScope puts member's process group into owner's scope. member is
// reaped on its own schedule; its group is stopped with the owner's.
func joinRunScope(owner, member *exec.Cmd) {
	s, m := lookupRunScope(owner), lookupRunScope(member)
	if s == nil || m == nil {
		return
	}
	m.owner.Store(s)
	s.mu.Lock()
	s.joined = append(s.joined, m)
	s.mu.Unlock()
}

// stopRunScopeLeftovers stops the processes that carry token and started no
// earlier than since, for a scope whose daemon died before it could, along
// with the rest of their process groups. StopProcessGroup stops since's group
// first. It reports whether it found any, and an error for those it could not
// stop.
func stopRunScopeLeftovers(ctx context.Context, token string, since ProcessIdentity) (found bool, err error) {
	s := &runScope{logger: slog.Default(), leader: since, token: token, stopCtx: ctx}
	if targets, err := s.scan(false); err != nil || len(targets) == 0 {
		return false, err
	}
	remaining := s.stop(true, false)
	if err := ctx.Err(); err != nil {
		return true, err
	}
	if len(remaining) > 0 {
		return true, fmt.Errorf("%d processes of the run are still running after SIGKILL", len(remaining))
	}
	return true, nil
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
// signalling a fixed list is what catches a process that forked while the
// first signal was on its way (actions/runner#4601).
//
// It returns what is still running when the budget runs out.
// With orphans set it stops only what scan(true) lists, by identity, and
// leaves the leader's group alone.
func (s *runScope) stop(gentle, orphans bool) []runScopeProcess {
	deadline := time.Now().Add(runScopeStopBudget)
	var termUntil time.Time
	termed := make(map[ProcessIdentity]bool)
	groupTermed := false
	reported := false
	for {
		targets, err := s.scan(orphans)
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
		if !now.Before(deadline) || (s.stopCtx != nil && s.stopCtx.Err() != nil) {
			return targets
		}
		if gentle && s.cancelled.Load() {
			gentle = false
		}
		if gentle && termUntil.IsZero() {
			termUntil = now.Add(runScopeTermGrace)
		}
		kill := !gentle || !now.Before(termUntil)
		groupSignalled := false
		for _, p := range targets {
			// A scope rebuilt from a crash record has no leader to hold the
			// group ID, so it signals each process by identity instead.
			if p.pgid == s.leader.PID && s.cmd != nil && !orphans {
				if groupSignalled {
					continue
				}
				groupSignalled = true
				switch {
				case kill:
					s.signalLeaderGroup(syscall.SIGKILL)
				case !groupTermed:
					groupTermed = true
					s.signalLeaderGroup(syscall.SIGTERM)
				}
				continue
			}
			id := ProcessIdentity{PID: p.pid, Start: p.start}
			switch {
			case kill:
				s.signalProcess(p, syscall.SIGKILL)
			case !termed[id]:
				termed[id] = true
				s.signalProcess(p, syscall.SIGTERM)
			}
		}
		pause := 50 * time.Millisecond
		if kill {
			pause = 10 * time.Millisecond
		}
		time.Sleep(pause)
	}
}

var runScopeIdentityWarning sync.Once

// signalProcess signals one process by identity, never by a bare PID that
// may have been reused since the scan.
func (s *runScope) signalProcess(p runScopeProcess, sig syscall.Signal) {
	id, err := capturePiProcessIdentity(cursorUnixProcessInfo{pid: p.pid, ppid: p.ppid, pgid: p.pgid, start: p.start})
	if err != nil {
		if !errors.Is(err, syscall.ESRCH) {
			runScopeIdentityWarning.Do(func() {
				s.logger.Warn("this kernel cannot signal a process by identity; processes a runtime moves out of its process group will not be stopped",
					"error", err)
			})
		}
		return
	}
	defer id.close()
	_ = id.signal(sig)
}

// scan lists the running processes the scope can prove are its own; see
// run_scope.go for the proofs. With orphans set it lists only those that are
// not descendants of the live leader: what a warm process's finished run left
// behind, as opposed to its own children such as MCP servers.
func (s *runScope) scan(orphans bool) ([]runScopeProcess, error) {
	all, err := listCursorUnixProcessInfos()
	if err != nil {
		return nil, err
	}
	self := os.Getpid()
	ownGroup := syscall.Getpgrp()
	// A scope rebuilt from a crash record has no command, and nothing on
	// record proves the leader's group is still its own: only the token does.
	crashed := s.cmd == nil
	leaderGroup := !crashed && s.leaderGroupIsOurs()
	joined := s.joinedGroups()
	byPID := make(map[int]cursorUnixProcessInfo, len(all))
	proven := make(map[int]bool)
	var candidates []cursorUnixProcessInfo
	for _, info := range all {
		byPID[info.pid] = info
		// A process older than the leader cannot be its descendant.
		if info.zombie || info.pid == self || info.start < s.leader.Start {
			continue
		}
		candidates = append(candidates, info)
		switch marker := s.marker(info); {
		case leaderGroup && info.pgid == s.leader.PID, marker == markerPresent, s.startedByLineage(info):
			proven[info.pid] = true
		case joined[info.pgid] && marker != markerAbsent:
			// The group ID is only reused once the group is empty, so
			// a member that is not visibly someone else's is ours.
			proven[info.pid] = true
		}
	}
	s.pruneLineageGroups(all)
	// The rest of a proven process's group goes too, unless the group is led
	// by a live process that is provably someone else's.
	groups := make(map[int]bool)
	for pid := range proven {
		group := byPID[pid].pgid
		if group <= 1 || group == ownGroup || (group == s.leader.PID && !crashed) || joined[group] || groups[group] {
			continue
		}
		if leader, ok := byPID[group]; ok && !leader.zombie && !proven[group] &&
			(leader.start < s.leader.Start || s.marker(leader) == markerAbsent) {
			continue
		}
		groups[group] = true
	}
	var targets []runScopeProcess
	for _, info := range candidates {
		if !proven[info.pid] && !groups[info.pgid] {
			continue
		}
		if orphans && s.descendsFromLeader(info, byPID) {
			continue
		}
		targets = append(targets, runScopeProcess{pid: info.pid, ppid: info.ppid, pgid: info.pgid, start: info.start})
	}
	return targets, nil
}

// joinedGroups returns the IDs of the groups the scope took in that can still
// only be those groups: their leader still holds the ID, or nothing does.
func (s *runScope) joinedGroups() map[int]bool {
	s.mu.Lock()
	ids := append([]ProcessIdentity(nil), s.lineageGroups...)
	members := append([]*runScope(nil), s.joined...)
	s.mu.Unlock()
	for _, m := range members {
		m.mu.Lock()
		ids = append(ids, m.leader)
		ids = append(ids, m.lineageGroups...)
		m.mu.Unlock()
	}
	groups := make(map[int]bool, len(ids))
	for _, id := range ids {
		info, err := readCursorUnixProcessInfo(id.PID)
		if (err != nil && piProcessMissing(id.PID, err)) || (err == nil && info.start == id.Start) {
			groups[id.PID] = true
		}
	}
	return groups
}

// pruneLineageGroups drops the recorded groups that no process is in any
// more. An empty group is gone for good: its ID can only come back as a new
// group, which is not ours.
func (s *runScope) pruneLineageGroups(all []cursorUnixProcessInfo) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.lineageGroups) == 0 {
		return
	}
	live := make(map[int]bool)
	for _, info := range all {
		live[info.pgid] = true
	}
	kept := s.lineageGroups[:0]
	for _, id := range s.lineageGroups {
		if live[id.PID] {
			kept = append(kept, id)
		}
	}
	s.lineageGroups = kept
}

// startedByLineage reports whether the lineage tracker saw this scope, or a
// scope that joined it, start the process.
func (s *runScope) startedByLineage(info cursorUnixProcessInfo) bool {
	started := runScopeLineageOf(info.pid, info.start)
	return started != nil && (started == s || started.owner.Load() == s)
}

// descendsFromLeader reports whether info is the live leader or one of its
// descendants. Every link is checked against start times, so a parent PID that
// was reused since cannot make a process look like a descendant.
func (s *runScope) descendsFromLeader(info cursorUnixProcessInfo, byPID map[int]cursorUnixProcessInfo) bool {
	for range len(byPID) {
		if info.pid == s.leader.PID {
			return info.start == s.leader.Start && !info.zombie
		}
		parent, ok := byPID[info.ppid]
		if !ok || info.ppid <= 1 || parent.start > info.start {
			return false
		}
		info = parent
	}
	return false
}

func (s *runScope) marker(info cursorUnixProcessInfo) runScopeMarker {
	if s.token == "" {
		return markerAbsent
	}
	id := ProcessIdentity{PID: info.pid, Start: info.start}
	s.markersMu.Lock()
	cached, ok := s.markers[id]
	s.markersMu.Unlock()
	if ok {
		return cached
	}
	value, known, err := readRunScopeEnv(info.pid)
	marker := markerUnknown
	switch {
	case err != nil:
		// Gone, or not ours to read. Not cached: a process that vanished
		// between the listing and this read is not worth remembering.
		return markerUnknown
	case runScopeValueHas(value, s.token):
		marker = markerPresent
	case known:
		marker = markerAbsent
	}
	s.markersMu.Lock()
	if s.markers == nil {
		s.markers = make(map[ProcessIdentity]runScopeMarker)
	}
	s.markers[id] = marker
	s.markersMu.Unlock()
	return marker
}
