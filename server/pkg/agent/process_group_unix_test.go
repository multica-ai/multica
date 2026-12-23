//go:build linux || darwin

package agent

import (
	"bufio"
	"context"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

type testGroupLeader struct {
	Process *os.Process
	Wait    func() error
}

// startTestGroup runs script as a process group leader and returns the group
// once the script printed a line. The line holds the PIDs of its children.
func startTestGroup(t *testing.T, script string) (g ProcessGroup, children []int, leader testGroupLeader) {
	t.Helper()
	cmd := newRuntimeCmd(exec.CommandContext(t.Context(), "/bin/sh", "-c", script))
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// Tests may reap the leader in a goroutine while cleanup still has to
	// kill its children. Both paths must share a single call to Cmd.Wait.
	leader = testGroupLeader{Process: cmd.Process, Wait: sync.OnceValue(cmd.Wait)}
	t.Cleanup(func() {
		_ = syscall.Kill(-leader.Process.Pid, syscall.SIGKILL)
		_ = leader.Wait()
	})
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range strings.Fields(line) {
		pid, err := strconv.Atoi(field)
		if err != nil {
			t.Fatal(err)
		}
		children = append(children, pid)
	}
	return ProcessGroup{Owner: exitedProcess(t), Leader: identify(t, leader.Process.Pid), Boot: bootID()}, children, leader
}

func identify(t *testing.T, pid int) ProcessIdentity {
	t.Helper()
	info, err := readCursorUnixProcessInfo(pid)
	if err != nil {
		t.Fatal(err)
	}
	return ProcessIdentity{PID: info.pid, Start: info.start}
}

// exitedProcess stands in for a daemon that crashed.
func exitedProcess(t *testing.T) ProcessIdentity {
	t.Helper()
	cmd := exec.Command("sleep", "600")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	id := identify(t, cmd.Process.Pid)
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	return id
}

func runs(t *testing.T, pid int) bool {
	t.Helper()
	info, err := readCursorUnixProcessInfo(pid)
	if piProcessMissing(pid, err) {
		return false
	}
	if err != nil {
		t.Fatal(err)
	}
	return !info.zombie
}

func ignoreSave(ProcessGroup) {}

func TestStopProcessGroupStopsEveryMember(t *testing.T) {
	g, children, _ := startTestGroup(t, `sleep 600 & echo $!; wait`)
	stopped, err := StopProcessGroup(t.Context(), g, ignoreSave)
	if err != nil || !stopped {
		t.Fatalf("stopped=%v err=%v", stopped, err)
	}
	if runs(t, g.Leader.PID) || runs(t, children[0]) {
		t.Fatal("the group is still running")
	}
	// Stopping it again finds nothing to do.
	if stopped, err := StopProcessGroup(t.Context(), g, ignoreSave); err != nil || stopped {
		t.Fatalf("second stop: stopped=%v err=%v", stopped, err)
	}
}

// A daemon that replaced itself in place finds its own PID and start time as
// the owner of what the image before it left running.
func TestStopProcessGroupStopsWhatThePreviousImageLeft(t *testing.T) {
	g, children, _ := startTestGroup(t, `sleep 600 & echo $!; wait`)
	g.Owner = identify(t, os.Getpid())
	stopped, err := StopProcessGroup(t.Context(), g, ignoreSave)
	if err != nil || !stopped {
		t.Fatalf("stopped=%v err=%v", stopped, err)
	}
	if runs(t, g.Leader.PID) || runs(t, children[0]) {
		t.Fatal("the group is still running")
	}
}

// Let one long-lived child inherit SIG_IGN, then restore SIGTERM on the
// leader before reporting readiness. Restarting sleep during the grace
// period can leave an unrecorded PID when the group is killed.
const termIgnoringChild = `trap '' TERM; sleep 600 & trap - TERM; echo $!; wait`

// The leader obeys SIGTERM and its child does not, so the rest of the group
// has to be stopped without the leader.
func TestStopProcessGroupKillsWhatIgnoresSIGTERM(t *testing.T) {
	t.Parallel() // Waits out the SIGTERM grace.
	g, children, leader := startTestGroup(t, termIgnoringChild)
	go func() { _ = leader.Wait() }()
	if stopped, err := StopProcessGroup(t.Context(), g, ignoreSave); err != nil || !stopped {
		t.Fatalf("stopped=%v err=%v", stopped, err)
	}
	if runs(t, children[0]) {
		t.Fatal("the child that ignores SIGTERM is still running")
	}
}

// The daemon is killed again after SIGTERM, when only a child is left. What it
// saved before the signal lets the next start finish.
func TestStopProcessGroupResumesAnInterruptedStop(t *testing.T) {
	t.Parallel() // Waits out the SIGTERM grace.
	g, children, leader := startTestGroup(t, termIgnoringChild)
	ctx, crash := context.WithCancel(t.Context())
	go func() { _ = leader.Wait(); crash() }()
	var saved ProcessGroup
	if _, err := StopProcessGroup(ctx, g, func(g ProcessGroup) { saved = g }); err == nil {
		t.Fatal("the interrupted stop reported success")
	}
	if runs(t, g.Leader.PID) || !runs(t, children[0]) {
		t.Fatal("want only the child left after the interrupted stop")
	}
	if stopped, err := StopProcessGroup(t.Context(), saved, ignoreSave); err != nil || !stopped {
		t.Fatalf("resumed stop: stopped=%v err=%v", stopped, err)
	}
	if runs(t, children[0]) {
		t.Fatal("the child is still running after the resumed stop")
	}
}

func TestStopProcessGroupLeavesWhatItCannotProve(t *testing.T) {
	for _, tc := range []struct {
		name    string
		change  func(*testing.T, *ProcessGroup)
		wantErr bool
	}{
		{name: "leader PID reused", change: func(_ *testing.T, g *ProcessGroup) { g.Leader.Start-- }},
		{name: "recorded before a reboot", change: func(_ *testing.T, g *ProcessGroup) { g.Boot = "another boot" }},
		{name: "no start time", change: func(_ *testing.T, g *ProcessGroup) { g.Leader.Start = 0 }, wantErr: true},
		{name: "no owner", change: func(_ *testing.T, g *ProcessGroup) { g.Owner = ProcessIdentity{} }, wantErr: true},
		{name: "owner still running", change: func(_ *testing.T, g *ProcessGroup) { g.Owner = g.Leader }, wantErr: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, children, _ := startTestGroup(t, `sleep 600 & echo $!; wait`)
			tc.change(t, &g)
			stopped, err := StopProcessGroup(t.Context(), g, ignoreSave)
			if stopped || (err != nil) != tc.wantErr {
				t.Fatalf("stopped=%v err=%v, want error %v", stopped, err, tc.wantErr)
			}
			if !runs(t, g.Leader.PID) || !runs(t, children[0]) {
				t.Fatal("signalled a group it could not prove")
			}
		})
	}
}

// With the leader gone and no member on record, the group's ID alone does not
// show whose processes these are.
func TestStopProcessGroupLeavesMembersOfAnExitedLeader(t *testing.T) {
	g, children, leader := startTestGroup(t, `sleep 600 >/dev/null & echo $!; exec sleep 600`)
	_ = leader.Process.Kill()
	_ = leader.Wait()
	if stopped, err := StopProcessGroup(t.Context(), g, ignoreSave); err == nil || stopped {
		t.Fatalf("stopped=%v err=%v, want an error", stopped, err)
	}
	// Neither does a recorded member whose PID was reused.
	g.Members = []ProcessIdentity{{PID: children[0], Start: 1}}
	if stopped, err := StopProcessGroup(t.Context(), g, ignoreSave); err == nil || stopped {
		t.Fatalf("with a reused member: stopped=%v err=%v, want an error", stopped, err)
	}
	if !runs(t, children[0]) {
		t.Fatal("signalled a process it could not prove")
	}
}

func TestStopProcessGroupRefusesBroadcastIDs(t *testing.T) {
	for _, pid := range []int{-5, 0, 1} {
		g := ProcessGroup{Owner: exitedProcess(t), Leader: ProcessIdentity{PID: pid, Start: 1}, Boot: bootID()}
		if stopped, err := StopProcessGroup(t.Context(), g, ignoreSave); err == nil || stopped {
			t.Fatalf("pid %d: stopped=%v err=%v, want an error", pid, stopped, err)
		}
	}
}

func TestObserveProcessGroupsFollowsARunToItsEnd(t *testing.T) {
	started, ended := make(chan ProcessGroup, 1), make(chan ProcessGroup, 1)
	stop, err := ObserveProcessGroups(
		func(g ProcessGroup, _ *slog.Logger) { started <- g },
		func(g ProcessGroup) { ended <- g },
	)
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	cmd := newRuntimeCmd(exec.CommandContext(t.Context(), "/bin/sh", "-c", "sleep 0.2"))
	done := make(chan error, 1)
	go func() { done <- runOwned(cmd, slog.Default()) }()
	var g ProcessGroup
	select {
	case g = <-started:
	case err := <-done:
		t.Fatalf("the run ended unobserved: %v", err)
	}
	if want := identify(t, g.Leader.PID); g.Leader != want || g.Owner != identify(t, os.Getpid()) {
		t.Fatalf("observed %+v, want leader %+v owned by this process", g, want)
	}
	select {
	case <-ended:
		t.Fatal("the group ended while it was running")
	case <-time.After(50 * time.Millisecond):
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-ended:
		if got.Leader != g.Leader {
			t.Fatalf("ended %+v, want %+v", got.Leader, g.Leader)
		}
	default:
		t.Fatal("the run ended and its group did not")
	}
	stop()
	if err := runOwned(newRuntimeCmd(exec.CommandContext(t.Context(), "true")), slog.Default()); err != nil {
		t.Fatal(err)
	}
	if len(started) != 0 {
		t.Fatal("observed a group after stop")
	}
}
