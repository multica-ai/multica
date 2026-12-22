package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// On macOS and Linux a runtime runs in its own process group, so it survives a
// daemon that is killed or crashes. The next daemon then has the server retry
// the task, and two agents work in one directory (GH #12944). To prevent that,
// the daemon keeps one file per running group and, on startup, stops what an
// earlier daemon left before it recovers tasks or claims new ones.
//
// The directory belongs to one server, profile and daemon ID, so daemons that
// share a machine never see each other's groups.

func leftoverAgentsDir(cfg Config) string {
	return daemonStateDir(cfg, ".running-agents")
}

// killedDaemonExitWait bounds how long StopLeftoverAgents waits for a daemon
// that was just killed to finish exiting, after it released its profile lock.
const killedDaemonExitWait = 2 * time.Second

// LeftoverAgentsReport is what a stop of leftover agents achieved.
type LeftoverAgentsReport struct {
	// Recorded is false when no daemon of this identity ever kept records,
	// for example one started by an older CLI. Nothing is known then.
	Recorded bool
	// Stopped counts the process groups that were running and are gone now.
	Stopped int
	// Failed lists the process groups that may still be running.
	Failed []LeftoverAgentFailure
	// Err reports that the records could not be read at all.
	Err error
}

// LeftoverAgentFailure is a process group that a stop could not prove gone.
type LeftoverAgentFailure struct {
	ProcessGroup int
	Err          error
}

func processGroupFileName(g agent.ProcessGroup) string {
	return fmt.Sprintf("%d-%d.json", g.Leader.PID, g.Leader.Start)
}

func persistProcessGroup(dir string, g agent.ProcessGroup, logger *slog.Logger) {
	body, err := json.Marshal(g)
	if err == nil {
		err = writeProcessCleanupFile(dir, processGroupFileName(g), body)
	}
	if err != nil {
		logger.Warn("could not record a running agent; a daemon crash would leave it running", "pid", g.Leader.PID, "error", err)
	}
}

func removeProcessGroupFile(path string, logger *slog.Logger) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		logger.Warn("could not remove the record of a finished agent", "path", path, "error", err)
	}
}

// recordRunningAgents keeps a file for every runtime process group until its
// backend is done with it.
func (d *Daemon) recordRunningAgents() (stop func()) {
	dir := leftoverAgentsDir(d.cfg)
	if dir == "" {
		return func() {}
	}
	stop, err := agent.ObserveProcessGroups(
		func(g agent.ProcessGroup, logger *slog.Logger) { persistProcessGroup(dir, g, logger) },
		func(g agent.ProcessGroup) {
			removeProcessGroupFile(filepath.Join(dir, processGroupFileName(g)), d.logger)
		},
	)
	if err == nil {
		// The directory tells StopLeftoverAgents that this daemon identity
		// records its agents, so no file in it means no agent is running.
		err = os.MkdirAll(dir, 0o700)
	}
	if err != nil {
		if stop != nil {
			stop()
		}
		d.logger.Warn("could not record running agents; a daemon crash would leave them running", "error", err)
		return func() {}
	}
	return stop
}

// stopLeftoverAgents stops the agents an earlier daemon left running. A group
// it cannot stop or cannot prove to be the recorded one is logged and kept on
// record for the next start, and startup goes on: after SIGKILL a process runs
// no more of its own code, and waiting longer would take every workspace of
// this daemon offline.
func (d *Daemon) stopLeftoverAgents(ctx context.Context) {
	stopLeftoverAgents(ctx, leftoverAgentsDir(d.cfg), d.logger, 0)
}

// StopLeftoverAgents stops the agents left running by the daemon with this
// configuration, which `multica daemon stop` has just killed. It needs only the
// identity fields of cfg: ServerBaseURL, Profile, DaemonID and WorkspacesRoot.
// The daemon may still be finishing its exit after it released its profile
// lock, so each group gets a moment for its owner to be gone before the check
// that refuses to touch the groups of a running daemon.
func StopLeftoverAgents(ctx context.Context, cfg Config, logger *slog.Logger) LeftoverAgentsReport {
	return stopLeftoverAgents(ctx, leftoverAgentsDir(cfg), logger, killedDaemonExitWait)
}

func stopLeftoverAgents(ctx context.Context, dir string, logger *slog.Logger, ownerExitWait time.Duration) LeftoverAgentsReport {
	var report LeftoverAgentsReport
	if dir == "" {
		return report
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			logger.Warn("could not read the agents left by an earlier daemon", "error", err)
			report.Err = err
		}
		return report
	}
	report.Recorded = true
	var (
		wg sync.WaitGroup
		mu sync.Mutex
	)
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if strings.HasSuffix(entry.Name(), ".tmp") {
			removeProcessGroupFile(path, logger)
			continue
		}
		body, err := os.ReadFile(path)
		var g agent.ProcessGroup
		if err == nil {
			err = json.Unmarshal(body, &g)
		}
		if err != nil || processGroupFileName(g) != entry.Name() {
			logger.Warn("discarding an unreadable record of a running agent", "file", entry.Name(), "error", err)
			removeProcessGroupFile(path, logger)
			continue
		}
		wg.Go(func() {
			waitProcessExited(ctx, g.Owner, ownerExitWait)
			stopped, err := agent.StopProcessGroup(ctx, g, func(g agent.ProcessGroup) { persistProcessGroup(dir, g, logger) })
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				logger.Warn("an agent left by an earlier daemon may still be running", "process_group", g.Leader.PID, "error", err)
				report.Failed = append(report.Failed, LeftoverAgentFailure{ProcessGroup: g.Leader.PID, Err: err})
				return
			}
			if stopped {
				logger.Info("stopped an agent left running by an earlier daemon", "process_group", g.Leader.PID)
				report.Stopped++
			}
			removeProcessGroupFile(path, logger)
		})
	}
	wg.Wait()
	return report
}

// waitProcessExited returns once p has exited, or after wait. A killed
// process can still look alive for a moment after its files were closed.
func waitProcessExited(ctx context.Context, p agent.ProcessIdentity, wait time.Duration) {
	for deadline := time.Now().Add(wait); time.Now().Before(deadline); {
		if exited, err := agent.ProcessesExited([]agent.ProcessIdentity{p}); err != nil || exited {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}
