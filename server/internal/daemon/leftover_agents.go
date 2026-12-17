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

func (d *Daemon) removeProcessGroupFile(path string) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		d.logger.Warn("could not remove the record of a finished agent", "path", path, "error", err)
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
		func(g agent.ProcessGroup) { d.removeProcessGroupFile(filepath.Join(dir, processGroupFileName(g))) },
	)
	if err != nil {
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
	dir := leftoverAgentsDir(d.cfg)
	if dir == "" {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			d.logger.Warn("could not read the agents left by an earlier daemon", "error", err)
		}
		return
	}
	var wg sync.WaitGroup
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if strings.HasSuffix(entry.Name(), ".tmp") {
			d.removeProcessGroupFile(path)
			continue
		}
		body, err := os.ReadFile(path)
		var g agent.ProcessGroup
		if err == nil {
			err = json.Unmarshal(body, &g)
		}
		if err != nil || processGroupFileName(g) != entry.Name() {
			d.logger.Warn("discarding an unreadable record of a running agent", "file", entry.Name(), "error", err)
			d.removeProcessGroupFile(path)
			continue
		}
		wg.Go(func() {
			stopped, err := agent.StopProcessGroup(ctx, g, func(g agent.ProcessGroup) { persistProcessGroup(dir, g, d.logger) })
			if err != nil {
				d.logger.Warn("an agent left by an earlier daemon may still be running", "process_group", g.Leader.PID, "error", err)
				return
			}
			if stopped {
				d.logger.Info("stopped an agent left running by an earlier daemon", "process_group", g.Leader.PID)
			}
			d.removeProcessGroupFile(path)
		})
	}
	wg.Wait()
}
