package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/daemon"
)

// stopAgentsOfKilledDaemon stops the Agent process groups that a daemon killed
// by `daemon stop` left running: on Unix each Agent owns its process group and
// survives the daemon. It uses the records the daemon keeps for its next start,
// so it stops exactly what that start would, and reports what it achieved.
func stopAgentsOfKilledDaemon(profile string, pid int, health map[string]any) error {
	cfg, err := killedDaemonConfig(profile, health)
	if err != nil {
		return fmt.Errorf("daemon was forcibly terminated; task cleanup could not be confirmed (%v) and background tasks may still be running", err)
	}
	report := daemon.StopLeftoverAgents(context.Background(), cfg, slog.New(slog.DiscardHandler))
	switch {
	case report.Err != nil:
		return fmt.Errorf("daemon was forcibly terminated; could not read its Agent records (%v), so background tasks may still be running", report.Err)
	case len(report.Failed) > 0:
		failures := make([]string, 0, len(report.Failed))
		for _, f := range report.Failed {
			failures = append(failures, fmt.Sprintf("process group %d: %v", f.ProcessGroup, f.Err))
		}
		return fmt.Errorf("daemon was forcibly terminated; %d Agent process group(s) may still be running: %s", len(report.Failed), strings.Join(failures, "; "))
	case !report.Recorded:
		// A daemon started by an older CLI keeps no records, so an empty
		// result proves nothing.
		return errors.New("daemon was forcibly terminated; it kept no record of its Agent processes, so task cleanup could not be confirmed and background tasks may still be running")
	}
	// A repeated stop must not report the earlier, unconfirmed cleanup.
	_ = writeDaemonShutdownResult(profile, daemonShutdownResult{PID: pid, CleanupConfirmed: true})
	if report.Stopped > 0 {
		fmt.Fprintf(os.Stderr, "Stopped %d Agent process group(s) the daemon left running.\n", report.Stopped)
	}
	return nil
}

// killedDaemonConfig names the daemon identity whose Agent records to read.
// The identity the daemon reported on its health endpoint wins; otherwise it is
// resolved the way `daemon start` resolves it without flags.
func killedDaemonConfig(profile string, health map[string]any) (daemon.Config, error) {
	serverURL, daemonID := "", ""
	if daemonAlive(health) {
		serverURL, _ = health["server_url"].(string)
		daemonID, _ = health["daemon_id"].(string)
	}
	if serverURL == "" {
		serverURL = strings.TrimSpace(os.Getenv("MULTICA_SERVER_URL"))
	}
	if serverURL == "" {
		if c, err := cli.LoadCLIConfigForProfile(profile); err == nil && c.ServerURL != "" {
			serverURL = c.ServerURL
		}
	}
	if serverURL == "" {
		serverURL = daemon.DefaultServerURL
	}
	serverURL, err := daemon.NormalizeServerBaseURL(serverURL)
	if err != nil {
		return daemon.Config{}, err
	}
	if daemonID == "" {
		daemonID = strings.TrimSpace(os.Getenv("MULTICA_DAEMON_ID"))
	}
	if daemonID == "" {
		if daemonID, err = daemon.EnsureDaemonID(profile); err != nil {
			return daemon.Config{}, err
		}
	}
	workspacesRoot, err := resolveWorkspacesRootForProfile(profile, "")
	if err != nil {
		return daemon.Config{}, err
	}
	return daemon.Config{
		ServerBaseURL:  serverURL,
		Profile:        profile,
		DaemonID:       daemonID,
		WorkspacesRoot: workspacesRoot,
	}, nil
}
