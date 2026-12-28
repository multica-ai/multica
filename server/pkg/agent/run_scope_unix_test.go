//go:build linux || darwin

package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/testutil"
)

// runScopeLeftoverScript is a fake runtime body that leaves one process
// behind in the runtime's process group with its stdio detached, records that
// process's PID in $SCOPE_PID_FILE, and continues with the rest of the script.
// This is the GH #8153 shape: a headless browser or dev server that survives
// an agent CLI which itself exits normally.
const runScopeLeftoverScript = `( sleep 60 ) </dev/null >/dev/null 2>&1 &
printf '%s %s\n' "$$" "$!" > "$SCOPE_PID_FILE"
`

// waitRunScopeProcessesGone fails the test unless every pid is gone within the
// deadline, killing any survivor so a regression does not leak it.
func waitRunScopeProcessesGone(t *testing.T, pids []int, within time.Duration) {
	t.Helper()
	deadline := time.Now().Add(within)
	var alive []int
	for {
		alive = alive[:0]
		for _, pid := range pids {
			if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
				alive = append(alive, pid)
			}
		}
		if len(alive) == 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, pid := range alive {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
	if len(alive) > 0 {
		t.Fatalf("processes left behind by the runtime are still running: %v", alive)
	}
}

func readRunScopePIDs(t *testing.T, path string) []int {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the fake runtime did not record its leftover: %v", err)
	}
	var pids []int
	for _, field := range strings.Fields(string(raw)) {
		pid, err := strconv.Atoi(field)
		if err != nil {
			t.Fatalf("bad pid %q in %s", field, path)
		}
		pids = append(pids, pid)
	}
	return pids
}

// Every way a backend can end a normal run must stop what its CLI left in the
// process group: the default group-SIGKILL Cancel (qwen), a backend that owns
// cancellation itself (claude), and the ACP backends whose cleanup closes
// stdin and waits. Before the run scope, claude and qwen returned a completed
// result and left the sleep running under init (GH #8153); the ACP backends
// stopped it only because their cleanup cancels the context before Wait.
func TestRuntimeLeftoversStopWhenTheRunEndsNormally(t *testing.T) {
	t.Parallel()

	streamJSON := "#!/bin/sh\n" + runScopeLeftoverScript +
		`printf '%s\n' '{"type":"system","subtype":"init","session_id":"sess-ok","model":"m"}'
printf '%s\n' '{"type":"result","subtype":"success","session_id":"sess-ok","is_error":false,"result":"done"}'
exit 0
`
	cases := map[string]string{
		"claude": "#!/bin/sh\nIFS= read -r _\n" + strings.TrimPrefix(streamJSON, "#!/bin/sh\n"),
		"qwen":   streamJSON,
	}
	acpScript := strings.Replace(fakeACPStopReasonScript(), "while IFS= read -r line; do",
		runScopeLeftoverScript+"while IFS= read -r line; do", 1)
	for _, name := range []string{"kimi", "hermes", "kiro", "devin", "dim", "qoder", "traecli", "zeroclaw", "qwenpaw", "grok", "areal", "mcode", "reasonix", "opencode"} {
		cases[name] = acpScript
	}

	for name, script := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			dir := t.TempDir()
			pidFile := filepath.Join(dir, "pids")
			fakePath := filepath.Join(dir, name)
			writeTestExecutable(t, fakePath, []byte(script))
			backend, err := New(name, Config{
				ExecutablePath: fakePath,
				BuiltinRuntime: true,
				CLIVersion:     "1.15.0",
				Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
				Env: map[string]string{
					"MULTICA_TASK_CONFIG_ROOT": t.TempDir(),
					"MULTICA_CLI_PATH":         fakePath,
					"SCOPE_PID_FILE":           pidFile,
					"ACP_STOP_REASON":          "end_turn",
					"IS_SANDBOX":               "1",
					"HOME":                     t.TempDir(),
					"KIMI_CODE_HOME":           t.TempDir(),
					opencodeTransportEnv:       "",
				},
			})
			if err != nil {
				t.Fatalf("new %s backend: %v", name, err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), testFallbackTimeout)
			defer cancel()
			session, err := backend.Execute(ctx, "summarize status", ExecOptions{Cwd: dir, Timeout: testFallbackTimeout})
			if err != nil {
				t.Fatalf("execute: %v", err)
			}
			drained := make(chan struct{})
			go func() {
				defer close(drained)
				for range session.Messages {
				}
			}()
			result := <-session.Result
			if result.Status != "completed" {
				t.Fatalf("status=%q error=%q, want completed", result.Status, result.Error)
			}
			<-drained
			pids := readRunScopePIDs(t, pidFile)
			waitRunScopeProcessesGone(t, pids[len(pids)-1:], 10*time.Second)
		})
	}
}

func startRunScopeFixture(t *testing.T, ctx context.Context, script string) (*exec.Cmd, string) {
	t.Helper()
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "pids")
	fakePath := filepath.Join(dir, "runtime")
	writeTestExecutable(t, fakePath, []byte("#!/bin/sh\n"+script))
	cmd := NewCommand(fakePath, nil).exec(ctx)
	cmd.Env = append(os.Environ(), "SCOPE_PID_FILE="+pidFile)
	if err := startOwnedProcessTree(cmd, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatalf("start: %v", err)
	}
	return cmd, pidFile
}

// The stop happens before the leader is reaped and must not change what Wait
// reports: an exit code stays the exit code.
func TestWaitOwnedProcessTreeKeepsTheExitStatus(t *testing.T) {
	t.Parallel()

	cmd, pidFile := startRunScopeFixture(t, context.Background(), runScopeLeftoverScript+"exit 3\n")
	err := waitOwnedProcessTree(cmd)
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) || exitErr.ExitCode() != 3 {
		t.Fatalf("err = %v, want exit status 3", err)
	}
	pids := readRunScopePIDs(t, pidFile)
	waitRunScopeProcessesGone(t, pids[1:], time.Second)
}

// A leftover that ignores SIGTERM is killed once the grace runs out, and a
// cancellation that lands during that grace skips the rest of it without
// turning the leader's clean exit into a context error.
func TestWaitOwnedProcessTreeCancellationDuringStop(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd, pidFile := startRunScopeFixture(t, ctx, `( trap '' TERM; sleep 60 ) </dev/null >/dev/null 2>&1 &
printf '%s %s\n' "$$" "$!" > "$SCOPE_PID_FILE"
exit 0
`)
	time.AfterFunc(300*time.Millisecond, cancel)
	started := time.Now()
	if err := waitOwnedProcessTree(cmd); err != nil {
		t.Fatalf("err = %v, want the leader's clean exit", err)
	}
	if elapsed := time.Since(started); elapsed >= runScopeTermGrace {
		t.Fatalf("stop took %s; cancellation should have skipped the rest of the %s grace", elapsed, runScopeTermGrace)
	}
	pids := readRunScopePIDs(t, pidFile)
	waitRunScopeProcessesGone(t, pids[1:], time.Second)
}

// A leftover that keeps forking: a single group signal can miss a child that
// is mid-fork when it lands, so the stop rescans until nothing is left.
func TestWaitOwnedProcessTreeStopsAForkingLeftover(t *testing.T) {
	t.Parallel()

	cmd, pidFile := startRunScopeFixture(t, context.Background(), `(
  trap '' TERM
  i=0
  while [ "$i" -lt 400 ]; do
    sleep 60 </dev/null >/dev/null 2>&1 &
    printf '%s\n' "$!" >> "$SCOPE_PID_FILE"
    i=$((i + 1))
  done
) </dev/null >/dev/null 2>&1 &
sleep 0.3
exit 0
`)
	if err := waitOwnedProcessTree(cmd); err != nil {
		t.Fatalf("err = %v", err)
	}
	pids := readRunScopePIDs(t, pidFile)
	if len(pids) < 2 {
		t.Fatalf("the leftover forked only %d children", len(pids))
	}
	waitRunScopeProcessesGone(t, pids, time.Second)
}

// A leftover holding the runtime's stderr used to keep cmd.Wait blocked on
// the pipe for as long as it lived. It is stopped before Wait now.
func TestWaitOwnedProcessTreeDoesNotWaitForALeftoverHoldingStderr(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	fakePath := filepath.Join(dir, "runtime")
	writeTestExecutable(t, fakePath, []byte("#!/bin/sh\n( sleep 60 ) </dev/null >/dev/null &\nexit 0\n"))
	cmd := NewCommand(fakePath, nil).exec(context.Background())
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := startOwnedProcessTree(cmd, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatalf("start: %v", err)
	}
	done := make(chan error, 1)
	go func() { done <- waitOwnedProcessTree(cmd) }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("err = %v", err)
		}
	case <-time.After(runScopeTermGrace + 5*time.Second):
		signalProcessGroup(cmd, syscall.SIGKILL)
		t.Fatal("waitOwnedProcessTree waited for the leftover holding stderr")
	}
}

// A stopped leader has not exited. Treating it as exited would stop the tree
// of a runtime that was only suspended.
func TestWaitLeaderExitIgnoresAStoppedLeader(t *testing.T) {
	t.Parallel()

	cmd := NewCommand("/bin/sleep", nil).exec(context.Background(), "300")
	if err := startOwnedProcessTree(cmd, slog.Default()); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := syscall.Kill(cmd.Process.Pid, syscall.SIGSTOP); err != nil {
		t.Fatalf("stop: %v", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- waitLeaderExit(cmd.Process.Pid) }()
	select {
	case err := <-exited:
		t.Fatalf("waitLeaderExit returned for a stopped process: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	_ = syscall.Kill(cmd.Process.Pid, syscall.SIGKILL)
	_ = syscall.Kill(cmd.Process.Pid, syscall.SIGCONT)
	select {
	case err := <-exited:
		if err != nil {
			t.Fatalf("waitLeaderExit: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("waitLeaderExit did not return after the leader exited")
	}
	// Still waitable: the exit was observed without reaping.
	if err := waitOwnedProcessTree(cmd); err == nil {
		t.Fatal("Wait lost the leader's exit status")
	}
}

// sessionLeaderFixture is a runtime that starts a writer in a session of its
// own, out of every process group signal's reach, and exits. It returns the
// writer's PID.
func sessionLeaderFixture(t *testing.T) (cmd *exec.Cmd, writerPID func() int) {
	t.Helper()
	fake, dir, env := testutil.PiCleanupExecutable(t, "success")
	cmd = NewCommand(fake, nil).exec(context.Background())
	cmd.Env = os.Environ()
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	return cmd, func() int {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(dir, "pids.json"))
		if err != nil {
			t.Fatal(err)
		}
		var pids []int
		if err := json.Unmarshal(data, &pids); err != nil || len(pids) != 2 {
			t.Fatalf("pids.json = %s (%v), want the runtime and its writer", data, err)
		}
		return pids[1]
	}
}

// A descendant that moved into a session of its own (setsid, nohup in a new
// session, a tool's detached spawn) inherited the scope's marker, which proves
// it after the group no longer can.
func TestWaitOwnedProcessTreeStopsADescendantInItsOwnSession(t *testing.T) {
	t.Parallel()

	cmd, writerPID := sessionLeaderFixture(t)
	if err := startOwnedProcessTree(cmd, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatalf("start: %v", err)
	}
	if err := waitOwnedProcessTree(cmd); err != nil {
		t.Fatalf("err = %v", err)
	}
	waitRunScopeProcessesGone(t, []int{writerPID()}, 0)
}

// A daemon that crashed never ran the stop. The next start finds what left
// the recorded group through the scope token in the record.
func TestStopProcessGroupStopsWhatLeftTheGroup(t *testing.T) {
	t.Parallel() // Waits out the SIGTERM grace.

	cmd, writerPID := sessionLeaderFixture(t)
	token := newRunScopeToken()
	cmd.Env = withRunScopeEnv(cmd.Env, token)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	leader := identify(t, cmd.Process.Pid)
	_ = cmd.Wait() // The runtime exits on its own; nothing stopped its writer.
	writer := writerPID()
	if !runs(t, writer) {
		t.Fatal("the writer exited by itself")
	}
	g := ProcessGroup{Owner: exitedProcess(t), Leader: leader, Boot: bootID(), Scope: token}
	if stopped, err := StopProcessGroup(t.Context(), g, ignoreSave); err != nil || !stopped {
		t.Fatalf("stopped=%v err=%v", stopped, err)
	}
	waitRunScopeProcessesGone(t, []int{writer}, 0)
}

// TestHelperRunScopeProcess is a process the crash-cleanup tests start in
// place of a runtime. It is this test binary, so unlike /bin/sh its
// environment, and with it the scope's token, is readable on macOS too.
func TestHelperRunScopeProcess(t *testing.T) {
	pidFile := os.Getenv("MULTICA_TEST_RUN_SCOPE_PIDS")
	start := func(setsid bool) {
		exe, err := os.Executable()
		if err != nil {
			os.Exit(2)
		}
		child := exec.Command(exe, "-test.run=^TestHelperRunScopeProcess$")
		child.Env = append(os.Environ(), "MULTICA_TEST_RUN_SCOPE_ROLE=hold")
		child.SysProcAttr = &syscall.SysProcAttr{Setsid: setsid}
		if err := child.Start(); err != nil {
			os.Exit(3)
		}
		f, err := os.OpenFile(pidFile, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			os.Exit(4)
		}
		_, _ = f.WriteString(strconv.Itoa(child.Process.Pid) + "\n")
		_ = f.Close()
	}
	switch os.Getenv("MULTICA_TEST_RUN_SCOPE_ROLE") {
	case "hold":
		time.Sleep(time.Minute)
		os.Exit(0)
	case "detach-on-term":
		// A runtime still running when the daemon restarts, which starts a
		// detached tool while it handles SIGTERM.
		term := make(chan os.Signal, 1)
		signal.Notify(term, syscall.SIGTERM)
		if err := os.WriteFile(pidFile+".ready", nil, 0o600); err != nil {
			os.Exit(5)
		}
		<-term
		start(true)
		os.Exit(0)
	case "leave-child":
		// A runtime that exited while the daemon was down, leaving a child in
		// its group.
		start(false)
		os.Exit(0)
	}
}

// startRunScopeHelper starts TestHelperRunScopeProcess in role as the leader
// of a process group with token in its environment.
func startRunScopeHelper(t *testing.T, role, token string) (cmd *exec.Cmd, pidFile string) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	pidFile = filepath.Join(t.TempDir(), "pids")
	if err := os.WriteFile(pidFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd = exec.Command(exe, "-test.run=^TestHelperRunScopeProcess$")
	cmd.Env = withRunScopeEnv(append(os.Environ(), "MULTICA_TEST_RUN_SCOPE_ROLE="+role, "MULTICA_TEST_RUN_SCOPE_PIDS="+pidFile), token)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// The test reaps it; this only covers a test that failed before then.
	t.Cleanup(func() { _ = cmd.Process.Kill() })
	return cmd, pidFile
}

// A runtime still running when the daemon restarts can start a detached tool
// while the restart stops its group. The token proves that tool too, so the
// group is stopped before what left it is looked for.
func TestStopProcessGroupStopsWhatTheLeaderStartsWhileStopping(t *testing.T) {
	t.Parallel() // Waits out the SIGTERM grace.

	token := newRunScopeToken()
	cmd, pidFile := startRunScopeHelper(t, "detach-on-term", token)
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(pidFile + ".ready"); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the helper is not handling SIGTERM")
		}
	}
	go func() { _ = cmd.Wait() }()
	g := ProcessGroup{Owner: exitedProcess(t), Leader: identify(t, cmd.Process.Pid), Boot: bootID(), Scope: token}
	if stopped, err := StopProcessGroup(t.Context(), g, ignoreSave); err != nil || !stopped {
		t.Fatalf("stopped=%v err=%v", stopped, err)
	}
	pids := readRunScopePIDs(t, pidFile)
	if len(pids) != 1 {
		t.Fatalf("pids = %v, want the tool the leader started", pids)
	}
	waitRunScopeProcessesGone(t, pids, 0)
}

// A runtime that exited while the daemon was down leaves a group the record
// cannot prove is still its own. The token proves what is in it.
func TestStopProcessGroupStopsWhatTheLeaderLeftInItsGroup(t *testing.T) {
	t.Parallel()

	token := newRunScopeToken()
	cmd, pidFile := startRunScopeHelper(t, "leave-child", token)
	leader := identify(t, cmd.Process.Pid)
	_ = cmd.Wait()
	pids := readRunScopePIDs(t, pidFile)
	if len(pids) != 1 || !runs(t, pids[0]) {
		t.Fatalf("pids = %v, want the child the leader left running", pids)
	}
	g := ProcessGroup{Owner: exitedProcess(t), Leader: leader, Boot: bootID(), Scope: token}
	if stopped, err := StopProcessGroup(t.Context(), g, ignoreSave); err != nil || !stopped {
		t.Fatalf("stopped=%v err=%v", stopped, err)
	}
	waitRunScopeProcessesGone(t, pids, 0)
}

// startRunScopeOwner starts a fake runtime that runs setup and then stays up
// until its stdin closes, like a warm or ACP runtime between turns.
func startRunScopeOwner(t *testing.T, setup string) (cmd *exec.Cmd, stdin io.WriteCloser, pidFile string) {
	t.Helper()
	dir := t.TempDir()
	pidFile = filepath.Join(dir, "pids")
	fakePath := filepath.Join(dir, "runtime")
	writeTestExecutable(t, fakePath, []byte("#!/bin/sh\n"+setup+"cat >/dev/null\n"))
	cmd = NewCommand(fakePath, nil).exec(context.Background())
	cmd.Env = append(os.Environ(), "SCOPE_PID_FILE="+pidFile)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := startOwnedProcessTree(cmd, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() {
		_ = stdin.Close()
		signalProcessGroup(cmd, syscall.SIGKILL)
	})
	return cmd, stdin, pidFile
}

func waitRunScopePIDFile(t *testing.T, path string, n int) []int {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; {
		if raw, err := os.ReadFile(path); err == nil && len(strings.Fields(string(raw))) >= n {
			return readRunScopePIDs(t, path)
		}
		if time.Now().After(deadline) {
			t.Fatalf("the fixture did not record %d pids", n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// A warm runtime outlives its run. Parking it stops what the run left behind
// and keeps the runtime's own children (an MCP server); closing it stops the
// rest.
func TestReapRunScopeOrphansKeepsTheRuntimesOwnChildren(t *testing.T) {
	t.Parallel()

	cmd, stdin, pidFile := startRunScopeOwner(t, `sleep 60 </dev/null >/dev/null 2>&1 &
child=$!
( sleep 60 </dev/null >/dev/null 2>&1 & echo $! > "$SCOPE_PID_FILE.orphan" )
printf '%s %s\n' "$child" "$(cat "$SCOPE_PID_FILE.orphan")" > "$SCOPE_PID_FILE"
`)
	pids := waitRunScopePIDFile(t, pidFile, 2)
	child, orphan := pids[0], pids[1]

	reapRunScopeOrphans(cmd)
	waitRunScopeProcessesGone(t, []int{orphan}, 0)
	if !runs(t, child) || !runs(t, cmd.Process.Pid) {
		t.Fatal("parking stopped the runtime or its own child")
	}

	_ = stdin.Close()
	if err := waitOwnedProcessTree(cmd); err != nil {
		t.Fatalf("err = %v", err)
	}
	waitRunScopeProcessesGone(t, []int{child}, 0)
}

// Once a joined terminal's leader is gone, its PID, and with it the group ID,
// can be reused once the group is empty, so the ID proves nothing any more.
func TestJoinedGroupsNeedTheirLeader(t *testing.T) {
	gone := &runScope{leader: exitedProcess(t)}
	live := &runScope{leader: identify(t, os.Getpid())}
	s := &runScope{joined: []*runScope{gone, live}}
	groups := s.joinedGroups()
	if groups[gone.leader.PID] || !groups[live.leader.PID] {
		t.Fatalf("joinedGroups = %v, want only %d", groups, live.leader.PID)
	}
}

// An ACP terminal is the daemon's child, run for the agent. Its own exit stops
// nothing, so the agent can read output from what it left; the session's end
// stops what the agent never released.
func TestACPTerminalLeftoversStopWhenTheSessionEnds(t *testing.T) {
	t.Parallel()

	owner, stdin, _ := startRunScopeOwner(t, "")
	pidFile := filepath.Join(t.TempDir(), "terminal-pids")
	c := &hermesClient{
		terminalCtx:   context.Background(),
		terminalCwd:   t.TempDir(),
		terminalEnv:   append(os.Environ(), "SCOPE_PID_FILE="+pidFile),
		terminalOwner: owner,
		terminals:     make(map[string]*acpTerminal),
	}
	created, err := c.acpTerminalCreate(json.RawMessage(`{"command":` + jsonString(runScopeLeftoverScript) + `}`))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	id, _ := created["terminalId"].(string)
	if _, err := c.acpTerminalResponse("terminal/wait_for_exit", json.RawMessage(`{"terminalId":`+jsonString(id)+`}`)); err != nil {
		t.Fatalf("wait: %v", err)
	}
	leftover := readRunScopePIDs(t, pidFile)[1]
	time.Sleep(100 * time.Millisecond)
	if !runs(t, leftover) {
		t.Fatal("the terminal's exit stopped what it left behind")
	}

	_ = stdin.Close()
	if err := waitOwnedProcessTree(owner); err != nil {
		t.Fatalf("err = %v", err)
	}
	waitRunScopeProcessesGone(t, []int{leftover}, 0)
}
