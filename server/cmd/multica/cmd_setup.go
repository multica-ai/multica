package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
)

var setupCmd = &cobra.Command{
	Use:   "setup",
	Short: "Configure the CLI, authenticate, and start the daemon",
	Long: `Configures the CLI to connect to Multica Cloud (multica.ai), then
authenticates via browser and starts the agent daemon.

If a configuration already exists, you will be prompted before overwriting.

Use 'multica setup self-host' to connect to a self-hosted server instead.

If you run this command over SSH on a remote machine, keep the localhost
callback and follow the SSH tunnel hint printed during browser login. If your
browser can reach this CLI directly on a private network address, pass
--callback-host <host-or-ip>.

Use --profile to create an isolated configuration for a separate environment:
  multica setup self-host --profile staging --server-url https://api-staging.co`,
	RunE: runSetupCloud,
}

var setupCloudCmd = &cobra.Command{
	Use:   "cloud",
	Short: "Configure the CLI for Multica Cloud (multica.ai)",
	Long: `Explicitly configures the CLI to connect to Multica Cloud (multica.ai).

If you run this command over SSH on a remote machine, keep the localhost
callback and follow the SSH tunnel hint printed during browser login. If your
browser can reach this CLI directly on a private network address, pass
--callback-host <host-or-ip>.

This is equivalent to running 'multica setup' without a subcommand.`,
	RunE: runSetupCloud,
}

var setupSelfHostCmd = &cobra.Command{
	Use:   "self-host",
	Short: "Configure the CLI for a self-hosted Multica server",
	Long: `Configures the CLI to connect to a self-hosted Multica server.

By default, connects to http://localhost:8080 (backend) and http://localhost:3000 (frontend).
Use --server-url and --app-url to specify a custom server (e.g. an on-premise deployment).

If you run this command from a different machine than the server, also pass
--callback-host <host-or-ip-the-browser-can-reach-back-to-this-machine-on> so
the OAuth login flow can return the token to the CLI.

Examples:
  multica setup self-host
  multica setup self-host --server-url https://api.internal.co --app-url https://app.internal.co
  multica setup self-host --port 9090 --frontend-port 4000`,
	RunE: runSetupSelfHost,
}

func init() {
	setupCmd.Flags().String(callbackHostFlag, "", callbackHostFlagHelp)
	setupCloudCmd.Flags().String(callbackHostFlag, "", callbackHostFlagHelp)

	setupSelfHostCmd.Flags().String("server-url", "", "Backend server URL (e.g. https://api.internal.co) (env: MULTICA_SERVER_URL)")
	setupSelfHostCmd.Flags().String("app-url", "", "Frontend app URL (e.g. https://app.internal.co) (env: MULTICA_APP_URL)")
	setupSelfHostCmd.Flags().Int("port", 8080, "Backend server port (used when --server-url is not set)")
	setupSelfHostCmd.Flags().Int("frontend-port", 3000, "Frontend port (used when --app-url is not set)")
	setupSelfHostCmd.Flags().String(callbackHostFlag, "", callbackHostFlagHelp)

	setupCmd.AddCommand(setupCloudCmd)
	setupCmd.AddCommand(setupSelfHostCmd)
}

// printConfigLocation prints the config file path and profile name.
func printConfigLocation(profile string) {
	path, err := cli.CLIConfigPathForProfile(profile)
	if err != nil {
		return
	}
	if profile != "" {
		fmt.Fprintf(os.Stderr, "  profile:    %s\n", profile)
	}
	fmt.Fprintf(os.Stderr, "  config:     %s\n", path)
}

// confirmOverwrite checks for an existing config and prompts the user before
// overwriting it. newServerURL/newAppURL are the values setup is about to
// write; they are shown as "old -> new" when they differ from the current
// config so the user can see the passed flags/env were received rather than
// silently ignored. Returns true if we should proceed, false if the user
// declined.
func confirmOverwrite(cfg cli.CLIConfig, newServerURL, newAppURL string) bool {
	if cfg.ServerURL == "" {
		return true // no server configured → fresh config
	}

	fmt.Fprintln(os.Stderr, "Current configuration:")
	fmt.Fprintf(os.Stderr, "  server_url: %s\n", formatURLChange(cfg.ServerURL, newServerURL))
	fmt.Fprintf(os.Stderr, "  app_url:    %s\n", formatURLChange(cfg.AppURL, newAppURL))
	if cfg.WorkspaceID != "" {
		fmt.Fprintf(os.Stderr, "  workspace:  %s\n", cfg.WorkspaceID)
	}
	fmt.Fprintln(os.Stderr, "")
	if sameSetupBackend(cfg.ServerURL, newServerURL) {
		fmt.Fprint(os.Stderr, "Keep the existing local settings and sign in again? [y/N] ")
	} else {
		fmt.Fprint(os.Stderr, "This will reset your configuration. Continue? [y/N] ")
	}

	reader := bufio.NewReader(os.Stdin)
	answer, _ := reader.ReadString('\n')
	answer = strings.TrimSpace(strings.ToLower(answer))
	if answer != "y" && answer != "yes" {
		fmt.Fprintln(os.Stderr, "Aborted.")
		return false
	}
	return true
}

// formatURLChange renders "old -> new" when setup is about to change the value,
// or just the current value when it stays the same.
func formatURLChange(oldVal, newVal string) string {
	if newVal != "" && newVal != oldVal {
		return fmt.Sprintf("%s  ->  %s", oldVal, newVal)
	}
	return oldVal
}

func runSetupCloud(cmd *cobra.Command, args []string) error {
	if err := requireHumanLocalCommand("setup"); err != nil {
		return err
	}
	profile := resolveProfile(cmd)

	cfg := cli.CLIConfig{
		ServerURL: defaultCloudServerURL,
		AppURL:    defaultCloudAppURL,
	}

	existing, err := cli.LoadCLIConfigForProfile(profile)
	if err != nil {
		return fmt.Errorf("read existing profile: %w", err)
	}
	if !confirmOverwrite(existing, cfg.ServerURL, cfg.AppURL) {
		return nil
	}

	if err := saveSetupTarget(profile, cfg.ServerURL, cfg.AppURL, existing); err != nil {
		return fmt.Errorf("save config: %w", err)
	}

	fmt.Fprintln(os.Stderr, "Configured for Multica Cloud (https://multica.ai).")
	fmt.Fprintf(os.Stderr, "  server_url: %s\n", cfg.ServerURL)
	fmt.Fprintf(os.Stderr, "  app_url:    %s\n", cfg.AppURL)
	printConfigLocation(profile)

	// Authenticate.
	fmt.Fprintln(os.Stderr, "")
	if err := runLogin(cmd, args); err != nil {
		return err
	}

	if err := runDaemonAfterSetup(cmd, args); err != nil {
		return fmt.Errorf("start or restart daemon: %w", err)
	}
	fmt.Fprintln(os.Stderr, "\n✓ Setup complete! Your machine is now connected to Multica.")

	return nil
}

func runSetupSelfHost(cmd *cobra.Command, args []string) error {
	if err := requireHumanLocalCommand("setup"); err != nil {
		return err
	}
	profile := resolveProfile(cmd)

	// Resolve the target URLs before confirming the overwrite so the prompt can
	// show the incoming values ("old -> new"), making it clear the passed flags
	// were received.
	//
	// Honor MULTICA_SERVER_URL / MULTICA_APP_URL when the matching flag is not
	// set — consistent with the rest of the CLI (resolveServerURL) and with the
	// env vars documented on the root --server-url flag and in `multica --help`.
	// Before this, setup self-host read only the flags, so a self-hoster who set
	// MULTICA_SERVER_URL still got the localhost default and an "unreachable"
	// error (GitHub #3912).
	existing, err := cli.LoadCLIConfigForProfile(profile)
	if err != nil {
		return fmt.Errorf("read existing profile: %w", err)
	}
	serverURL, userProvidedServerURL := resolveSelfHostServerURL(cmd, existing)
	appURL := resolveSelfHostAppURL(cmd, existing)
	frontendPort, _ := cmd.Flags().GetInt("frontend-port")

	if appURL == "" {
		if userProvidedServerURL && !serverHostIsLocal(serverURL) {
			// We can't guess the frontend URL for a remote server: api.x.co
			// and app.x.co, or an https-fronted deployment, would silently
			// produce a broken login URL. Ask the user instead.
			entered, err := promptAppURL(serverURL)
			if err != nil {
				return err
			}
			if entered == "" {
				return fmt.Errorf("--app-url is required when --server-url points at a remote host (e.g. --app-url https://app.internal.co)")
			}
			appURL = entered
		} else {
			appURL = fmt.Sprintf("http://localhost:%d", frontendPort)
		}
	}

	if !confirmOverwrite(existing, serverURL, appURL) {
		return nil
	}

	// Verify backend health before writing so a failed setup preserves the profile.
	probeResult, err := persistSelfHostConfigIfReachable(serverURL, appURL, profile, existing, probeServer)
	if err != nil {
		return fmt.Errorf("save config: %w", err)
	}
	if !probeResult.healthy {
		switch probeResult.statusCode {
		case 0:
			fmt.Fprintf(os.Stderr, "\n⚠ Server at %s is not reachable.\n", serverURL)
		case http.StatusOK:
			fmt.Fprintf(os.Stderr, "\n⚠ Server at %s did not return a healthy Multica backend response.\n", serverURL)
			fmt.Fprintln(os.Stderr, "  A login gateway may be intercepting the request to /health.")
		default:
			fmt.Fprintf(os.Stderr, "\n⚠ Server at %s returned HTTP %d (%s) from /health.\n", serverURL, probeResult.statusCode, http.StatusText(probeResult.statusCode))
		}
		fmt.Fprintln(os.Stderr, "  Your existing configuration was left unchanged.")
		fmt.Fprintln(os.Stderr, "  Verify the URL, then re-run 'multica setup self-host' once the backend is healthy.")
		return nil
	}

	fmt.Fprintln(os.Stderr, "Configured for self-hosted server.")
	fmt.Fprintf(os.Stderr, "  server_url: %s\n", serverURL)
	fmt.Fprintf(os.Stderr, "  app_url:    %s\n", appURL)
	printConfigLocation(profile)

	// Authenticate.
	fmt.Fprintln(os.Stderr, "")
	if err := runLogin(cmd, args); err != nil {
		return err
	}

	if err := runDaemonAfterSetup(cmd, args); err != nil {
		return fmt.Errorf("start or restart daemon: %w", err)
	}
	fmt.Fprintln(os.Stderr, "\n✓ Setup complete! Your machine is now connected to Multica.")

	return nil
}

// runDaemonAfterSetup makes the freshly authenticated profile effective in
// the daemon process. A daemon reads its server URL and token only at startup,
// so merely overwriting config.json while one is already running leaves it
// connected to the previous deployment. Restart that profile when needed;
// otherwise perform the normal first start.
func runDaemonAfterSetup(cmd *cobra.Command, args []string) error {
	profile := resolveProfile(cmd)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	health := checkDaemonHealthOnPort(ctx, resolveHealthPort(profile))

	// Two daemons on one computer share its runtimes, and each one's startup
	// recovery fails the other's in-flight tasks. When Desktop already runs
	// this computer's agents for the same server, sign in only.
	if !daemonAlive(health) {
		if cfg, err := cli.LoadCLIConfigForProfile(profile); err == nil {
			if desktop := desktopProfileForServer(cfg.ServerURL); desktop != "" && desktop != profile {
				dctx, dcancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer dcancel()
				if desktopDaemonServing(checkDaemonHealthOnPort(dctx, healthPortForProfile(desktop)), desktop) {
					fmt.Fprintln(os.Stderr, "\nMultica Desktop is already running this computer's agents, so no second daemon was started.")
					fmt.Fprintln(os.Stderr, "The CLI is signed in and ready to use.")
					return nil
				}
			}
		}
	}

	return dispatchDaemonAfterSetup(
		cmd,
		args,
		health,
		func(cmd *cobra.Command, _ []string) error {
			return runDaemonBackground(cmd)
		},
		runDaemonRestart,
	)
}

// desktopProfileForServer names the profile Multica Desktop keeps for a server.
// Keep in sync with deriveProfileName in apps/desktop/src/main/daemon-profile.ts.
func desktopProfileForServer(serverURL string) string {
	u, err := url.Parse(strings.TrimSpace(serverURL))
	if err != nil || u.Host == "" {
		return ""
	}
	return "desktop-" + strings.ToLower(strings.ReplaceAll(u.Host, ":", "-"))
}

// desktopDaemonServing reports whether a health response comes from a live
// daemon that identifies itself as the given Desktop profile.
func desktopDaemonServing(health map[string]any, profile string) bool {
	got, ok := health["profile"].(string)
	return ok && got == profile && daemonAlive(health)
}

type setupDaemonRunner func(*cobra.Command, []string) error

func dispatchDaemonAfterSetup(
	cmd *cobra.Command,
	args []string,
	health map[string]any,
	start setupDaemonRunner,
	restart setupDaemonRunner,
) error {
	if daemonAlive(health) {
		if activeTasks := daemonActiveTaskCount(health); activeTasks > 0 {
			taskLabel := "tasks"
			if activeTasks == 1 {
				taskLabel = "task"
			}
			restartCmd := "multica daemon restart"
			if profile := resolveProfile(cmd); profile != "" {
				restartCmd += " --profile " + profile
			}
			return fmt.Errorf(
				"daemon has %d active %s; setup saved the new configuration but left the running daemon unchanged to avoid cancelling work. Wait for the active work to finish, then run '%s' to apply the new configuration",
				activeTasks,
				taskLabel,
				restartCmd,
			)
		}
		fmt.Fprintln(os.Stderr, "\nRestarting daemon to apply the new configuration...")
		return restart(cmd, args)
	}

	fmt.Fprintln(os.Stderr, "\nStarting daemon...")
	return start(cmd, args)
}

func daemonActiveTaskCount(health map[string]any) int64 {
	switch count := health["active_task_count"].(type) {
	case float64:
		return int64(count)
	case int:
		return int64(count)
	case int64:
		return count
	default:
		return 0
	}
}

// persistSelfHostConfigIfReachable writes the self-host URLs only after a
// healthy Multica response, preserving the existing profile on probe failure.
func persistSelfHostConfigIfReachable(serverURL, appURL, profile string, expected cli.CLIConfig, probe func(string) serverProbeResult) (serverProbeResult, error) {
	result := probe(serverURL)
	if !result.healthy {
		return result, nil
	}
	if err := saveSetupTarget(profile, serverURL, appURL, expected); err != nil {
		return result, err
	}
	return result, nil
}

// Only trailing slashes are cosmetic when deciding whether local settings
// belong to the same backend.
func sameSetupBackend(old, next string) bool {
	return old != "" && strings.TrimRight(old, "/") == strings.TrimRight(next, "/")
}

func saveSetupTarget(profile, serverURL, appURL string, expected cli.CLIConfig) error {
	cfg, err := cli.LoadCLIConfigForProfile(profile)
	if err != nil {
		return err
	}
	// The prompt and health request can both outlive another writer. Never
	// apply an overwrite approved for an earlier version of the profile.
	if !reflect.DeepEqual(cfg, expected) {
		return fmt.Errorf("profile changed during setup; rerun setup")
	}
	if sameSetupBackend(cfg.ServerURL, serverURL) {
		if strings.TrimRight(cfg.AppURL, "/") == strings.TrimRight(appURL, "/") && cfg.Token == "" && cfg.WorkspaceID == "" {
			return nil
		}
	} else {
		cfg = cli.CLIConfig{}
	}
	cfg.Token, cfg.WorkspaceID = "", ""
	cfg.ServerURL, cfg.AppURL = serverURL, appURL
	return cli.SaveCLIConfigForProfile(cfg, profile)
}

// resolveSelfHostServerURL picks the backend URL for `setup self-host`: the
// --server-url flag wins, then the MULTICA_SERVER_URL env var (consistent with
// the rest of the CLI and the env var documented on the root flag), then an
// already-configured server_url from the existing config, then the localhost
// default built from --port. userProvided is true when the URL came from the
// user (flag, env, or an existing config) rather than the localhost fallback —
// the caller uses it to decide whether a remote host needs an explicit app_url.
//
// Falling back to existing.ServerURL means re-running setup self-host (e.g. to
// re-login or restart the daemon) keeps a configured remote deployment instead
// of silently resetting it to http://localhost:8080. An explicit --port opts
// back into the localhost path for the local-dev case.
//
// A user-supplied URL is run through normalizeAPIBaseURL, the same path
// resolveServerURL uses: MULTICA_SERVER_URL is documented as a ws:// daemon
// address (e.g. ws://localhost:8080/ws), so the ws/wss form and a trailing /ws
// are accepted and converted to the http(s) base that the reachability probe
// and the stored server_url expect.
func resolveSelfHostServerURL(cmd *cobra.Command, existing cli.CLIConfig) (serverURL string, userProvided bool) {
	if v := cli.FlagOrEnv(cmd, "server-url", "MULTICA_SERVER_URL", ""); v != "" {
		return normalizeAPIBaseURL(v), true
	}
	if !cmd.Flags().Changed("port") && existing.ServerURL != "" {
		// `config set server_url` stores the value as-is, so it may be the
		// documented ws:// daemon form; normalize it to the http(s) base the
		// probe and stored server_url expect, like resolveServerURL does.
		return normalizeAPIBaseURL(existing.ServerURL), true
	}
	port, _ := cmd.Flags().GetInt("port")
	return fmt.Sprintf("http://localhost:%d", port), false
}

// resolveSelfHostAppURL resolves the frontend URL for `setup self-host`: the
// --app-url flag wins, then MULTICA_APP_URL, then an already-configured app_url
// from the existing config (unless --frontend-port was passed). Returns "" when
// none of those is set, leaving the caller to infer it — prompt for a remote
// host, or fall back to localhost:<frontend-port>.
//
// Mirrors resolveSelfHostServerURL so re-running setup self-host keeps a
// configured remote frontend instead of resetting it to localhost. Unlike
// server_url, app_url is a plain frontend URL rather than a ws:// daemon
// address, so it is used as-is without normalizeAPIBaseURL.
func resolveSelfHostAppURL(cmd *cobra.Command, existing cli.CLIConfig) string {
	if v := cli.FlagOrEnv(cmd, "app-url", "MULTICA_APP_URL", ""); v != "" {
		return v
	}
	if !cmd.Flags().Changed("frontend-port") && existing.AppURL != "" {
		return existing.AppURL
	}
	return ""
}

// serverHostIsLocal reports whether serverURL points at the same machine as
// the CLI (loopback literal or "localhost"). Used to decide whether to infer
// app_url from server_url or fall back to the local-dev default.
func serverHostIsLocal(serverURL string) bool {
	parsed, err := url.Parse(serverURL)
	if err != nil {
		return false
	}
	h := parsed.Hostname()
	if h == "localhost" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil {
		return ip.IsLoopback()
	}
	return false
}

// promptAppURL asks the user for the frontend URL interactively. We can't
// derive it from a remote server_url — api.example.com ≠ app.example.com in
// most production setups — so guessing would just defer the failure to the
// browser login step. Returns an empty string if the user hits enter.
func promptAppURL(serverURL string) (string, error) {
	fmt.Fprintf(os.Stderr, "No --app-url provided, and --server-url (%s) is remote.\n", serverURL)
	fmt.Fprint(os.Stderr, "Enter the frontend app URL (e.g. https://app.internal.co): ")
	reader := bufio.NewReader(os.Stdin)
	line, err := reader.ReadString('\n')
	if err != nil && line == "" {
		return "", nil
	}
	return strings.TrimRight(strings.TrimSpace(line), "/"), nil
}

type serverProbeResult struct {
	statusCode int
	healthy    bool
}

const maxServerHealthResponseBytes = 4 * 1024

// probeServer requires a healthy Multica payload, including after redirects.
func probeServer(baseURL string) serverProbeResult {
	url := strings.TrimRight(baseURL, "/") + "/health"
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return serverProbeResult{}
	}

	resp, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return serverProbeResult{}
	}
	defer resp.Body.Close()
	result := serverProbeResult{statusCode: resp.StatusCode}
	if resp.StatusCode != http.StatusOK {
		return result
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxServerHealthResponseBytes+1))
	if err != nil || len(body) > maxServerHealthResponseBytes {
		return result
	}
	var health struct {
		Status string `json:"status"`
	}
	if err := json.Unmarshal(body, &health); err != nil || health.Status != "ok" {
		return result
	}
	result.healthy = true
	return result
}
