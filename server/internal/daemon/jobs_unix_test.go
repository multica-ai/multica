//go:build !windows

package daemon

import (
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/wakeupcallback"
)

func requireShell(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("needs sh")
	}
}

// A command ended by a signal is reported as that signal, not as a made-up
// exit code.
func TestJobReportsSignal(t *testing.T) {
	rep := &fakeJobReporter{}
	m := newTestJobManager(t, rep)
	runTestJob(t, m, time.Minute, "sh", "-c", "kill -KILL $$")
	o := rep.outcomes()[0]
	if o.Status != wakeupcallback.StatusSignaled || o.Signal != "SIGKILL" || o.ExitCode != nil || *o.Success || o.Summary != "killed by signal SIGKILL" {
		t.Errorf("outcome %+v", o)
	}
}

// A shell that reports its child's signal as 128+n exited with that code; it
// is reported as the code the shell returned.
func TestJobKeepsShellConventionAsExitCode(t *testing.T) {
	rep := &fakeJobReporter{}
	m := newTestJobManager(t, rep)
	runTestJob(t, m, time.Minute, "sh", "-c", "sh -c 'kill -TERM $$'; exit $?")
	o := rep.outcomes()[0]
	if o.Status != wakeupcallback.StatusExited || o.ExitCode == nil || *o.ExitCode != 143 {
		t.Errorf("outcome %+v", o)
	}
}

// A service manager stopping the daemon stops its jobs with it; the report
// says so instead of leaving the agent to guess where the SIGTERM came from.
func TestJobKilledWhileTheDaemonStopsSaysSo(t *testing.T) {
	rep := &fakeJobReporter{}
	m := newTestJobManager(t, rep)
	m.MarkStopping()
	runTestJob(t, m, time.Minute, "sh", "-c", "kill -TERM $$")
	o := rep.outcomes()[0]
	if o.Status != wakeupcallback.StatusSignaled || o.Signal != "SIGTERM" || !strings.Contains(o.Summary, "daemon was stopping") {
		t.Errorf("outcome %+v", o)
	}
	// A job killed by SIGKILL while the daemon runs is not blamed on it.
	rep = &fakeJobReporter{}
	m = newTestJobManager(t, rep)
	runTestJob(t, m, time.Minute, "sh", "-c", "kill -TERM $$")
	if o := rep.outcomes()[0]; strings.Contains(o.Summary, "daemon") {
		t.Errorf("outcome %+v", o)
	}
}
