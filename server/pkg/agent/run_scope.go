package agent

import (
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// A run scope is everything one runtime launch started, and the unit the
// daemon cleans up when that launch is over (GH #8153, #12889, #7615).
//
// A process group is not that unit. A runtime leader that exits on its own
// leaves the descendants still in its group running, and os/exec's Cancel only
// fires when the context ends first; a tool that moves a command into a group
// of its own (Claude Code's Bash tool does this for every command) is out of
// the group's reach entirely. So on Linux and macOS the daemon proves which
// processes belong to the launch and stops them itself, right before it reaps
// the leader. On Windows the Job Object every runtime is started in already is
// that unit; see startOwnedProcessTree in proc_windows.go.
//
// waitOwnedProcessTree is the one exit path: every backend calls it where it
// used to call cmd.Wait and releaseProcessGroup.
//
// A process belongs to the scope when one of these proves it:
//   - it is in the leader's process group;
//   - it inherited the scope's runScopeEnv value, which reaches descendants
//     that changed process group or session, like Jenkins' JENKINS_NODE_COOKIE
//     and the GitHub Actions runner's RUNNER_TRACKING_ID;
//   - on macOS, the lineage tracker saw one of the scope's processes start
//     it, or saw it lead the process group it is in; see
//     run_scope_lineage_darwin.go;
//   - it is in the process group of a process proven by the above, which
//     reaches a pipeline whose other members cannot be read (macOS hides the
//     environment of its own platform binaries such as /bin/sh and tail).
//
// A scope lasts as long as its runtime process. A warm Claude or Codex
// process outlives its run, so parking it stops only the scope's orphans,
// what no longer descends from the live process (reapRunScopeOrphans); its
// MCP servers keep running until it exits. An ACP terminal is the daemon's
// child but joins its runtime's scope (joinRunScope): the terminal's own exit
// stops nothing, the runtime's does.
//
// Nothing started through `multica env start` carries the value: the daemon
// starts those services itself, outside every run's tree, and they are the
// supported way to keep a service running after a run.

// runScopeEnv carries the scope token to every descendant. The name avoids
// KEY, SECRET and TOKEN, which Codex's shell environment policy filters out
// by default. A nested run (an agent running a daemon or this package's
// tests) appends its token, so the outer scope still recognises the inner
// one's processes.
const runScopeEnv = "MULTICA_RUN_SCOPE"

// runScopeCleanupEnv selects how much of the scope is stopped: "run" (the
// default) stops everything above, "group" only the leader's process group.
// It exists to roll the wider cleanup back without a release.
const runScopeCleanupEnv = "MULTICA_AGENT_PROCESS_CLEANUP"

var runScopeGroupOnly = sync.OnceValue(func() bool {
	switch mode := strings.TrimSpace(os.Getenv(runScopeCleanupEnv)); mode {
	case "", "run":
		return false
	case "group":
		return true
	default:
		slog.Default().Warn("unknown "+runScopeCleanupEnv+" value; using run", "value", mode)
		return false
	}
})

func newRunScopeToken() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// withRunScopeEnv returns env with token added to runScopeEnv. os/exec uses
// the last value of a repeated key, so that is the one extended.
func withRunScopeEnv(env []string, token string) []string {
	out := make([]string, 0, len(env)+1)
	value := token
	for _, kv := range env {
		if key, existing, ok := strings.Cut(kv, "="); ok && key == runScopeEnv {
			if existing != "" {
				value = existing + ":" + token
			} else {
				value = token
			}
			continue
		}
		out = append(out, kv)
	}
	return append(out, runScopeEnv+"="+value)
}

// environValue returns the last value of key in a NUL-separated environment
// block, stopping at the first empty entry, which is where Darwin's
// KERN_PROCARGS2 ends the environment.
// known is false for a block with no entries at all, which is how Darwin
// answers for a process whose environment it will not reveal.
func environValue(block []byte, key string) (value string, known bool) {
	prefix := key + "="
	for _, entry := range strings.Split(string(block), "\x00") {
		if entry == "" {
			break
		}
		known = true
		if strings.HasPrefix(entry, prefix) {
			value = entry[len(prefix):]
		}
	}
	return value, known
}

// runScopeValueHas reports whether a runScopeEnv value names token.
func runScopeValueHas(value, token string) bool {
	if token == "" {
		return false
	}
	for _, t := range strings.Split(value, ":") {
		if t == token {
			return true
		}
	}
	return false
}

const (
	// runScopeTermGrace is how long processes left behind by a run that ended
	// normally get to exit after SIGTERM before SIGKILL. A cancelled or timed
	// out run skips it. Matches piCleanupBudget's per-step grace.
	runScopeTermGrace = 2 * time.Second
	// runScopeStopBudget bounds the whole stop. A process that is still there
	// after it is logged and kept on record for the next daemon start; the
	// run's own result is never changed by it.
	runScopeStopBudget = piCleanupBudget
)

// ownedProcessExit lets a backend that must react to the leader's exit while
// it is still reading output (amp, droid) keep the leader unreaped until it
// decides the run is over. exited closes when the leader exits; finish then
// does what waitOwnedProcessTree does and returns Wait's result.
type ownedProcessExit struct {
	cmd     *exec.Cmd
	exited  chan struct{}
	once    sync.Once
	waitErr error // set by watch on platforms that must reap to observe exit
	err     error
}

func watchOwnedProcessExit(cmd *exec.Cmd) *ownedProcessExit {
	w := &ownedProcessExit{cmd: cmd, exited: make(chan struct{})}
	go w.watch()
	return w
}

// finish blocks until the leader has exited.
func (w *ownedProcessExit) finish() error {
	w.once.Do(func() {
		<-w.exited
		w.err = w.reap()
	})
	return w.err
}
