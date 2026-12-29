package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/daemon"
)

var daemonGCCmd = &cobra.Command{
	Use:   "gc",
	Short: "Reclaim disk space from daemon workspaces and repo caches",
	Long: "Runs workspace garbage collection on demand.\n\n" +
		"When the daemon for the active profile is running (and --workspaces-root is not overridden),\n" +
		"the request is forwarded to the live daemon so running tasks, active local environments,\n" +
		"and repository locks are respected atomically. When the daemon is stopped, GC runs directly\n" +
		"against the workspaces root using the profile's stored credentials when available.\n\n" +
		"Use --dry-run to preview what would be reclaimed without modifying disk, or --artifacts-only\n" +
		"to remove only regenerable build/dependency caches.",
	RunE: runDaemonGC,
}

func init() {
	f := daemonGCCmd.Flags()
	f.Bool("dry-run", false, "Preview what would be reclaimed without deleting anything")
	f.Bool("artifacts-only", false, "Reclaim only regenerable build/dependency artifacts and daemon-managed caches")
	f.String("max-bytes", "", "Override the disk quota ceiling for this run (e.g. 20GB, 50GiB, 0 to disable)")
	f.String("workspaces-root", "", "Override the workspaces root path (default: same as the daemon)")
	f.String("output", "table", "Output format: table or json")
}

func runDaemonGC(cmd *cobra.Command, _ []string) error {
	if err := requireHumanLocalDaemonCommand(cmd, "daemon gc"); err != nil {
		return err
	}

	profile := resolveProfile(cmd)
	dryRun, _ := cmd.Flags().GetBool("dry-run")
	artifactsOnly, _ := cmd.Flags().GetBool("artifacts-only")
	maxBytesStr, _ := cmd.Flags().GetString("max-bytes")
	rootOverride, _ := cmd.Flags().GetString("workspaces-root")
	output, _ := cmd.Flags().GetString("output")

	if output != "table" && output != "json" {
		return fmt.Errorf("invalid --output %q: expected table or json", output)
	}

	opts := daemon.ManualGCOptions{
		DryRun:        dryRun,
		ArtifactsOnly: artifactsOnly,
	}
	if cmd.Flags().Changed("max-bytes") {
		parsed, err := daemon.ParseByteSize(maxBytesStr)
		if err != nil {
			return fmt.Errorf("invalid --max-bytes %q: %w", maxBytesStr, err)
		}
		opts.MaxBytes = parsed
		opts.HasMaxBytes = true
	}

	// If targeting the profile's default workspaces root (either omitted or
	// explicitly resolving to the same canonical path) and a live daemon is
	// running for this profile, delegate to its /gc endpoint so in-memory task
	// and localenv guards remain authoritative.
	targetsProfileRoot := rootOverride == ""
	if !targetsProfileRoot {
		if targetRoot, err := resolveWorkspacesRootForProfile(profile, rootOverride); err == nil {
			if daemonRoot, err := resolveWorkspacesRootForProfile(profile, ""); err == nil && samePath(targetRoot, daemonRoot) {
				targetsProfileRoot = true
			}
		}
	}
	if targetsProfileRoot {
		healthPort := resolveHealthPort(profile)
		probeCtx, probeCancel := context.WithTimeout(cmd.Context(), 2*time.Second)
		health := checkDaemonHealthOnPort(probeCtx, healthPort)
		probeCancel()
		if daemonAlive(health) && daemonIdentityMismatch(health, profile, healthPort) == nil {
			report, statusCode, err := requestDaemonGC(cmd.Context(), healthPort, opts)
			if err == nil {
				return renderDaemonGCReport(os.Stdout, report, output)
			}
			if statusCode == http.StatusNotFound {
				if !dryRun {
					return fmt.Errorf("running daemon %s does not support on-demand /gc; restart the daemon or re-run with --dry-run", describeProfile(profile))
				}
				fmt.Fprintf(os.Stderr, "warning: running daemon does not support /gc; running read-only local dry-run preview\n")
			} else {
				return fmt.Errorf("daemon gc request failed: %w", err)
			}
		} else {
			stopped, err := daemonStopComplete(profile)
			if err != nil {
				if !dryRun {
					return fmt.Errorf("check daemon profile lock: %w", err)
				}
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: could not check %s profile lock (%v); running read-only local dry-run preview\n", daemonProfileLabel(profile), err)
			} else if !stopped {
				if !dryRun {
					return fmt.Errorf("%s is not responding to health checks and its profile lock is held; wait for it to exit, preview with --dry-run, or try %s", daemonProfileLabel(profile), daemonForceStopHint(profile))
				}
				fmt.Fprintf(cmd.ErrOrStderr(), "warning: %s is not responding to health checks and its profile lock is held; running read-only local dry-run preview\n", daemonProfileLabel(profile))
			}
		}
	}

	report, err := runStandaloneDaemonGC(cmd, profile, rootOverride, opts)
	if err != nil {
		return err
	}
	return renderDaemonGCReport(os.Stdout, report, output)
}

func requestDaemonGC(ctx context.Context, port int, opts daemon.ManualGCOptions) (daemon.ManualGCReport, int, error) {
	body, err := json.Marshal(opts)
	if err != nil {
		return daemon.ManualGCReport{}, 0, err
	}
	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/gc", port), bytes.NewReader(body))
	if err != nil {
		return daemon.ManualGCReport{}, 0, err
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return daemon.ManualGCReport{}, 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return daemon.ManualGCReport{}, resp.StatusCode, fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}

	var report daemon.ManualGCReport
	if err := json.NewDecoder(resp.Body).Decode(&report); err != nil {
		return daemon.ManualGCReport{}, resp.StatusCode, fmt.Errorf("decode response: %w", err)
	}
	return report, resp.StatusCode, nil
}

func runStandaloneDaemonGC(cmd *cobra.Command, profile, rootOverride string, opts daemon.ManualGCOptions) (daemon.ManualGCReport, error) {
	workspacesRoot, err := resolveWorkspacesRootForProfile(profile, rootOverride)
	if err != nil {
		return daemon.ManualGCReport{}, fmt.Errorf("resolve workspaces root: %w", err)
	}

	rawURL := resolveDaemonServerURL(cmd, profile)
	if rawURL == "" {
		rawURL = daemon.DefaultServerURL
	}
	cfg, err := daemon.LoadConfig(daemon.Overrides{
		Profile:        profile,
		WorkspacesRoot: workspacesRoot,
		ServerURL:      rawURL,
		AllowNoAgents:  true,
	})
	if err != nil {
		return daemon.ManualGCReport{}, fmt.Errorf("load daemon config: %w", err)
	}

	d := daemon.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if cliCfg, err := cli.LoadCLIConfigForProfile(profile); err == nil && strings.TrimSpace(cliCfg.Token) != "" {
		d.SetClientToken(cliCfg.Token)
	} else {
		d.SetClientToken("")
	}

	return d.RunManualGC(cmd.Context(), opts), nil
}

func renderDaemonGCReport(w io.Writer, report daemon.ManualGCReport, output string) error {
	if output == "json" {
		return cli.PrintJSON(w, report)
	}
	printDaemonGCTable(w, report)
	return nil
}

func printDaemonGCTable(w io.Writer, report daemon.ManualGCReport) {
	mode := "apply"
	if report.DryRun {
		mode = "dry-run"
	}
	if report.ArtifactsOnly {
		mode += ", artifacts-only"
	}
	fmt.Fprintf(w, "Workspaces root: %s (%s)\n", report.WorkspacesRoot, mode)
	if len(report.Items) == 0 {
		if report.DryRun {
			fmt.Fprintln(w, "Nothing to reclaim.")
		} else {
			fmt.Fprintln(w, "Reclaimed 0 B (nothing eligible).")
		}
		if report.SkippedActive > 0 {
			fmt.Fprintf(w, "Skipped %d active workspace(s).\n", report.SkippedActive)
		}
		return
	}

	rows := make([][]string, 0, len(report.Items))
	for _, item := range report.Items {
		displayPath := item.Path
		if rel, err := filepath.Rel(report.WorkspacesRoot, item.Path); err == nil && !strings.HasPrefix(rel, "..") {
			displayPath = filepath.ToSlash(rel)
		}
		rows = append(rows, []string{
			item.Action,
			displayPath,
			formatBytes(item.Bytes),
			item.Reason,
		})
	}
	cli.PrintTable(w, []string{"ACTION", "PATH", "SIZE", "REASON"}, rows)

	verb := "Reclaimed"
	if report.DryRun {
		verb = "Would reclaim"
	}
	fmt.Fprintf(w, "\n%s %s across %d item(s).\n", verb, formatBytes(report.TotalBytesReclaimed), report.TotalItems)
	if report.SkippedActive > 0 {
		fmt.Fprintf(w, "Skipped %d active workspace(s).\n", report.SkippedActive)
	}
}
