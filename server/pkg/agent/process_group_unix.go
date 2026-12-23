//go:build linux || darwin

package agent

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	// processGroupStopGrace is how long StopProcessGroup waits after each of
	// SIGTERM and SIGKILL.
	processGroupStopGrace = 5 * time.Second
	processGroupStopPoll  = 50 * time.Millisecond
)

type processGroupObserver struct {
	started func(ProcessGroup, *slog.Logger)
	ended   func(ProcessGroup)
	owner   ProcessIdentity
	boot    string
}

type observedProcessGroup struct {
	observer *processGroupObserver
	group    ProcessGroup
}

var (
	currentProcessGroupObserver atomic.Pointer[processGroupObserver]
	observedProcessGroups       sync.Map // *exec.Cmd → observedProcessGroup
)

// ObserveProcessGroups reports every runtime process group this process starts
// from now on, until stop is called. ended follows started once the backend is
// done with the group, also after stop.
func ObserveProcessGroups(started func(ProcessGroup, *slog.Logger), ended func(ProcessGroup)) (stop func(), err error) {
	self, err := readCursorUnixProcessInfo(os.Getpid())
	if err != nil {
		return nil, fmt.Errorf("identify this process: %w", err)
	}
	observer := &processGroupObserver{
		started: started, ended: ended,
		owner: ProcessIdentity{PID: self.pid, Start: self.start}, boot: bootID(),
	}
	currentProcessGroupObserver.Store(observer)
	return func() { currentProcessGroupObserver.CompareAndSwap(observer, nil) }, nil
}

func observeProcessGroupStart(cmd *exec.Cmd, logger *slog.Logger) {
	observer := currentProcessGroupObserver.Load()
	if observer == nil {
		return
	}
	if logger == nil {
		logger = slog.Default()
	}
	// The child is not reaped yet, so its PID cannot name anything else.
	info, err := readCursorUnixProcessInfo(cmd.Process.Pid)
	if err != nil {
		logger.Warn("could not identify a runtime process; a daemon crash would leave it running", "pid", cmd.Process.Pid, "error", err)
		return
	}
	group := ProcessGroup{Owner: observer.owner, Boot: observer.boot, Leader: ProcessIdentity{PID: info.pid, Start: info.start}}
	if scope := lookupRunScope(cmd); scope != nil {
		group.Scope = scope.token
	}
	observedProcessGroups.Store(cmd, observedProcessGroup{observer, group})
	observer.started(group, logger)
}

func observeProcessGroupEnd(cmd *exec.Cmd) {
	if observed, ok := observedProcessGroups.LoadAndDelete(cmd); ok {
		o := observed.(observedProcessGroup)
		o.observer.ended(o.group)
	}
}

// keepProcessGroupRecord ends the observation of a group whose members
// outlived the stop without forgetting it: the record is rewritten with those
// members, which let StopProcessGroup prove the group is still this one after
// its leader is gone, and stays for the next daemon start.
func keepProcessGroupRecord(cmd *exec.Cmd, members []ProcessIdentity) {
	observed, ok := observedProcessGroups.LoadAndDelete(cmd)
	if !ok {
		return
	}
	o := observed.(observedProcessGroup)
	o.group.Members = members
	o.observer.started(o.group, slog.Default())
}

// bootID tells Linux boots apart: its process start times count from boot, so
// they can repeat after one. Darwin's are wall-clock times and need no help.
func bootID() string {
	id, _ := os.ReadFile("/proc/sys/kernel/random/boot_id")
	return strings.TrimSpace(string(id))
}

// StopProcessGroup stops a process group left behind by a process that died
// without doing so, and returns nil once the group is gone. It sends SIGTERM,
// then SIGKILL, and gives up with an error when the group outlives both.
//
// It signals only a group it can prove is the recorded one, and otherwise
// returns an error. It must not be given a group the caller started itself.
// save receives the group's members before each signal; a caller that stores
// them can finish an interrupted stop after the leader is gone.
func StopProcessGroup(ctx context.Context, g ProcessGroup, save func(ProcessGroup)) (stopped bool, err error) {
	// kill(-1) and kill(0) address far more than one group.
	if g.Leader.PID <= 1 || g.Leader.Start == 0 {
		return false, fmt.Errorf("invalid process group leader %+v", g.Leader)
	}
	if g.Boot != bootID() {
		return false, nil // Nothing survives a reboot.
	}
	// A daemon that replaced itself in place kept its PID and start time, so a
	// group owned by this very process was started by the image before it.
	if g.Owner.PID != os.Getpid() {
		ownerExited, err := ProcessesExited([]ProcessIdentity{g.Owner})
		if err != nil {
			return false, fmt.Errorf("check the process that started the group: %w", err)
		}
		if !ownerExited {
			return false, fmt.Errorf("process %d, which started the group, is still running", g.Owner.PID)
		}
	}
	stopped, err = stopRecordedGroup(ctx, &g, save)
	if ctx.Err() != nil {
		return stopped, ctx.Err()
	}
	if g.Scope == "" || runScopeGroupOnly() {
		return stopped, err
	}
	// Then what carries the run's scope token: what left the group, and what
	// is still in it when nothing on record proves the group is the run's.
	// After the group, because a leader still running could start more of it
	// until then.
	found, leftoverErr := stopRunScopeLeftovers(ctx, g.Scope, g.Leader)
	stopped = stopped || found
	if ctx.Err() != nil {
		return stopped, ctx.Err()
	}
	if err != nil && leftoverErr == nil {
		if members, recheck := g.liveMembers(); recheck == nil && len(members) == 0 {
			err = nil
		}
	}
	return stopped, errors.Join(err, leftoverErr)
}

// stopRecordedGroup stops the members of the recorded group: SIGTERM, then
// SIGKILL.
func stopRecordedGroup(ctx context.Context, g *ProcessGroup, save func(ProcessGroup)) (stopped bool, err error) {
	var signalErr error
	for _, sig := range []syscall.Signal{syscall.SIGTERM, syscall.SIGKILL} {
		if g.Members, err = g.liveMembers(); err != nil || len(g.Members) == 0 {
			return stopped, err
		}
		save(*g)
		// Darwin answers EPERM for a group whose last members just became
		// zombies, so only the check below decides whether it is gone.
		signalErr = syscall.Kill(-g.Leader.PID, sig)
		stopped = true
		for deadline := time.Now().Add(processGroupStopGrace); time.Now().Before(deadline); {
			select {
			case <-ctx.Done():
				return stopped, ctx.Err()
			case <-time.After(processGroupStopPoll):
			}
			if g.Members, err = g.liveMembers(); err != nil || len(g.Members) == 0 {
				return stopped, err
			}
		}
	}
	return stopped, errors.Join(fmt.Errorf("%d processes still running after SIGKILL", len(g.Members)), signalErr)
}

// liveMembers lists the running processes of the recorded group. It returns an
// error when processes use the group's ID but nothing proves they belong to
// the recorded group.
func (g ProcessGroup) liveMembers() ([]ProcessIdentity, error) {
	// List first: a leader found alive afterwards held the ID all along.
	current, err := listCursorUnixProcessGroup(g.Leader.PID)
	if err != nil {
		return nil, fmt.Errorf("list process group: %w", err)
	}
	leader, err := readCursorUnixProcessInfo(g.Leader.PID)
	leaderMissing := piProcessMissing(g.Leader.PID, err)
	if err != nil && !leaderMissing {
		return nil, fmt.Errorf("inspect process group leader: %w", err)
	}
	if !leaderMissing && leader.start != g.Leader.Start {
		// The kernel never reuses a PID that a process group still has as its
		// ID, so a new process under it proves that the whole group is gone.
		return nil, nil
	}
	proven := !leaderMissing
	for _, member := range g.Members {
		proven = proven || current[member.PID] == member.Start
	}
	if !proven && len(current) > 0 {
		return nil, fmt.Errorf("the leader exited and %d processes in its group cannot be proven to be its own", len(current))
	}
	members := make([]ProcessIdentity, 0, len(current))
	for pid, start := range current {
		members = append(members, ProcessIdentity{PID: pid, Start: start})
	}
	return members, nil
}
