package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/multica-ai/multica/server/internal/cli"
)

// loginTokenPrefixes are the token prefixes `multica login --token` accepts.
// Keep this list in sync with the prefix branches in
// server/internal/middleware/auth.go.
var loginTokenPrefixes = []string{"mul_"}

// validateLoginTokenPrefix returns nil if token starts with one of the
// CLI-recognised PAT prefixes, or an error describing the accepted set.
// Extracted so the prefix list has one obvious test surface.
func validateLoginTokenPrefix(token string) error {
	for _, p := range loginTokenPrefixes {
		if strings.HasPrefix(token, p) {
			return nil
		}
	}
	return fmt.Errorf("invalid token format: must start with %s", strings.Join(loginTokenPrefixes, " or "))
}

var authCmd = &cobra.Command{
	Use:   "auth",
	Short: "Authenticate multica with Multica",
}

var authStatusCmd = &cobra.Command{
	Use:   "status",
	Short: "Show current authentication status",
	RunE:  runAuthStatus,
}

var authLogoutCmd = &cobra.Command{
	Use:   "logout",
	Short: "Remove stored authentication token",
	RunE:  runAuthLogout,
}

// callbackHostFlag lets users override the host that goes into the OAuth
// cli_callback URL when the auto-detected address isn't one the browser can
// reach. The value must pass isSupportedCallbackHost; hostnames other than
// localhost are rejected because the web login never accepts them.
const callbackHostFlag = "callback-host"

const callbackHostFlagHelp = "Callback host reachable from the browser: localhost or 127.0.0.1 by default, or an RFC 1918 IPv4 address when the server enables ALLOW_PRIVATE_CLI_CALLBACK=true. For SSH-only machines, use --remote or the printed tunnel hint instead."

func init() {
	authStatusCmd.Flags().Bool("json", false, "Print connection and token status as JSON without credentials")
	authCmd.AddCommand(authStatusCmd)
	authCmd.AddCommand(authLogoutCmd)
}

func resolveToken(cmd *cobra.Command) string {
	if v := strings.TrimSpace(os.Getenv("MULTICA_TOKEN")); v != "" {
		return v
	}
	// Inside a daemon-managed task, never fall back to the user-global config
	// token: that silent fallback is how agent writes land as the wrong actor.
	// inDaemonManagedExecutionContext already covers the MULTICA_DAEMON_PORT
	// signal for subprocesses that lost MULTICA_AGENT_ID / MULTICA_TASK_ID.
	if inDaemonManagedExecutionContext() {
		return ""
	}
	profile := resolveProfile(cmd)
	cfg, _ := cli.LoadCLIConfigForProfile(profile)
	return cfg.Token
}

func resolveAppURL(cmd *cobra.Command) string {
	for _, key := range []string{"MULTICA_APP_URL", "FRONTEND_ORIGIN"} {
		if val := strings.TrimSpace(os.Getenv(key)); val != "" {
			return strings.TrimRight(val, "/")
		}
	}
	profile := resolveProfile(cmd)
	cfg, err := cli.LoadCLIConfigForProfile(profile)
	if err == nil && cfg.AppURL != "" {
		return strings.TrimRight(cfg.AppURL, "/")
	}
	fmt.Fprintln(os.Stderr, "No app URL configured. Run 'multica setup' first.")
	os.Exit(1)
	return "" // unreachable
}

func openBrowser(url string) error {
	var cmd string
	var args []string
	switch runtime.GOOS {
	case "darwin":
		cmd = "open"
		args = []string{url}
	case "linux":
		cmd = "xdg-open"
		args = []string{url}
	case "windows":
		cmd = "rundll32"
		args = []string{"url.dll,FileProtocolHandler", url}
	default:
		return fmt.Errorf("unsupported platform: %s", runtime.GOOS)
	}
	return exec.Command(cmd, args...).Start()
}

func runAuthLogin(cmd *cobra.Command, args []string) error {
	if err := requireHumanLocalCommand("login"); err != nil {
		return err
	}
	if remoteLoginRequested(cmd) {
		return runAuthLoginRemote(cmd, os.Stdin)
	}
	if cmd.Flags().Changed("token") {
		tokenFlag, _ := cmd.Flags().GetString("token")
		// `--token mul_xxx` (space form) is what users actually type — that's
		// the form from the docs and from #1994. NoOptDefVal prevents pflag
		// from consuming the next arg as the flag value, so it lands here as
		// a positional. Promote it to the token value.
		if tokenFlag == tokenPromptSentinel && len(args) == 1 {
			tokenFlag = args[0]
		}
		return runAuthLoginToken(cmd, tokenFlag)
	}
	return runAuthLoginBrowser(cmd)
}

// resolveCallbackBinding picks the host that goes into the `cli_callback`
// URL and the interface the CLI should bind its local HTTP listener to.
//
// The browser running the login flow is on the *server's* machine (or
// wherever the user clicked the link), not on the CLI host. That means the
// callback URL must resolve to an address the browser can actually reach,
// which is different in each topology:
//
//   - hosted / public app URL: browser and CLI are on the same machine,
//     localhost works.
//   - self-host, CLI on server box: same as above.
//   - self-host, CLI on server box over SSH: the browser is on the user's
//     own computer, where localhost is not the server. Use the server's LAN
//     IP, which that browser already reaches to open the app, but only when
//     the server allows private callbacks; the web app rejects them otherwise.
//   - self-host, CLI on a different LAN box: the callback URL must point at
//     the CLI's own LAN IP, not the server's.
//   - routes through a virtual adapter: the detected address may not be a
//     supported callback host; ask the user to supply --callback-host.
//
// allowsPrivateCallback and detectOutbound are injected so tests can exercise
// the routing decisions without real network calls.
func resolveCallbackBinding(flagHost, serverURL, appURL string, remoteSSH bool, allowsPrivateCallback func(string) bool, detectOutbound func(string) net.IP) (callbackHost, bindAddr string, err error) {
	// Explicit flag always wins. Bind on all interfaces so the browser can
	// reach us regardless of which interface the host name resolves to.
	if h := strings.TrimSpace(flagHost); h != "" {
		if !isSupportedCallbackHost(h) {
			return "", "", callbackHostError(h)
		}
		return h, "0.0.0.0", nil
	}

	appIP := urlPrivateIP(appURL)
	if appIP == nil {
		// Public hostname, FQDN without private-IP mapping, or parse error.
		// Loopback is the only safe default — on hosted/public setups the
		// browser and CLI live on the same machine.
		return "localhost", "127.0.0.1", nil
	}

	// app_url is a private LAN IP. Figure out whether the CLI is on that
	// same box or a different one by asking the kernel which local address
	// it would use to reach the server. Same box → loopback is fine.
	// Different box → use the CLI's outbound IP so the browser can reach us.
	cliIP := detectOutbound(serverURL)
	if cliIP == nil {
		// Detection failed (offline, unreachable server, etc.). Fall back to
		// the app IP — preserves the pre-existing same-machine behaviour.
		return appIP.String(), "0.0.0.0", nil
	}
	if cliIP.Equal(appIP) {
		if remoteSSH && allowsPrivateCallback(serverURL) {
			return appIP.String(), "0.0.0.0", nil
		}
		return "localhost", "127.0.0.1", nil
	}
	if !isSupportedCallbackHost(cliIP.String()) {
		return "", "", callbackHostError(cliIP.String())
	}
	return cliIP.String(), "0.0.0.0", nil
}

// Keep this host policy aligned with validateCliCallback in packages/views/auth.
func isSupportedCallbackHost(host string) bool {
	if host == "localhost" || host == "127.0.0.1" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && !strings.Contains(host, ":") && ip.To4() != nil && ip.IsPrivate()
}

func callbackHostError(host string) error {
	return fmt.Errorf("cannot use %q as the login callback host: the web app accepts loopback hosts (localhost, 127.0.0.1, [::1]) by default, or RFC 1918 IPv4 addresses when the server sets ALLOW_PRIVATE_CLI_CALLBACK=true. If the browser runs on this machine, retry with --callback-host 127.0.0.1; otherwise enable ALLOW_PRIVATE_CLI_CALLBACK=true on the server and use --callback-host <this-machine-LAN-IP>, or sign in with multica login --remote or multica login --token", host)
}

// serverAllowsPrivateCallback reports whether the server set
// ALLOW_PRIVATE_CLI_CALLBACK=true. A failed lookup or a server that does not
// report the setting counts as no, which keeps the loopback callback.
func serverAllowsPrivateCallback(serverURL string) bool {
	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()
	var config struct {
		AllowPrivateCLICallback bool `json:"allow_private_cli_callback"`
	}
	err := cli.NewAPIClient(serverURL, "", "").GetJSON(ctx, "/api/config", &config)
	return err == nil && config.AllowPrivateCLICallback
}

// urlPrivateIP returns the hostname of rawURL parsed as an RFC 1918 IP, or
// nil if the URL is unparsable or the host is not a private literal.
func urlPrivateIP(rawURL string) net.IP {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil
	}
	ip := net.ParseIP(parsed.Hostname())
	if ip == nil || ip.To4() == nil || !ip.IsPrivate() {
		return nil
	}
	return ip
}

// detectOutboundIP returns the local IPv4 address the OS would use to reach
// serverURL, or nil if detection fails. The UDP dial does not send packets —
// it just causes the kernel to pick a source IP for the destination route.
func detectOutboundIP(serverURL string) net.IP {
	parsed, err := url.Parse(serverURL)
	if err != nil || parsed.Hostname() == "" {
		return nil
	}
	port := parsed.Port()
	if port == "" {
		if parsed.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	conn, err := net.Dial("udp4", net.JoinHostPort(parsed.Hostname(), port))
	if err != nil {
		return nil
	}
	defer conn.Close()
	local, ok := conn.LocalAddr().(*net.UDPAddr)
	if !ok || local.IP == nil {
		return nil
	}
	// Normalise to 4-byte form so Equal() comparisons match net.ParseIP
	// output consistently.
	if v4 := local.IP.To4(); v4 != nil {
		return v4
	}
	return local.IP
}

func runAuthLoginBrowser(cmd *cobra.Command) error {
	serverURL := resolveHumanServerURL(cmd)
	appURL := resolveAppURL(cmd)

	flagHost := callbackHostFlagValue(cmd)
	remoteSSH := runningInSSHSession()
	callbackHost, bindAddr, err := resolveCallbackBinding(flagHost, serverURL, appURL, remoteSSH, serverAllowsPrivateCallback, detectOutboundIP)
	if err != nil {
		return err
	}

	// Pin to "tcp4" — a bare "tcp" on macOS can produce an IPv6-only socket
	// that IPv4 clients (including browsers resolving localhost → 127.0.0.1)
	// cannot reach. The callback host is always localhost or an IPv4 literal,
	// so an IPv4 listener is what the browser actually needs.
	listener, err := net.Listen("tcp4", bindAddr+":0")
	if err != nil {
		return fmt.Errorf("could not start the local login callback server (used to receive the browser sign-in); a firewall or another process may be blocking local ports: %w", err)
	}
	defer listener.Close()

	port := listener.Addr().(*net.TCPAddr).Port
	callbackURL := fmt.Sprintf("http://%s:%d/callback", callbackHost, port)

	// Generate a random state parameter for CSRF protection.
	stateBytes := make([]byte, 16)
	if _, err := rand.Read(stateBytes); err != nil {
		return fmt.Errorf("failed to generate state: %w", err)
	}
	state := hex.EncodeToString(stateBytes)

	loginURL := fmt.Sprintf("%s/login?cli_callback=%s&cli_state=%s", appURL, url.QueryEscape(callbackURL), url.QueryEscape(state))

	// Channel to receive the JWT from the browser callback.
	jwtCh := make(chan string, 1)
	errCh := make(chan error, 1)

	mux := http.NewServeMux()
	mux.HandleFunc("/callback", func(w http.ResponseWriter, r *http.Request) {
		token := r.URL.Query().Get("token")
		if token == "" {
			http.Error(w, "missing token", http.StatusBadRequest)
			return
		}
		returnedState := r.URL.Query().Get("state")
		if returnedState != state {
			http.Error(w, "invalid state parameter", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte(callbackSuccessHTML))
		jwtCh <- token
	})

	srv := &http.Server{Handler: mux}
	go func() {
		if err := srv.Serve(listener); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()
	defer srv.Close()

	// Open the browser.
	fmt.Fprintln(os.Stderr, "Opening browser to authenticate...")
	if err := openBrowser(loginURL); err != nil {
		fmt.Fprintf(os.Stderr, "Could not open browser automatically.\n")
	}
	fmt.Fprint(os.Stderr, browserLoginInstructions(loginURL, callbackHost, port, remoteSSH))

	// Wait for the JWT from the callback (timeout 5 minutes).
	var jwtToken string
	select {
	case jwtToken = <-jwtCh:
	case err := <-errCh:
		return fmt.Errorf("local server error: %w", err)
	case <-time.After(5 * time.Minute):
		return fmt.Errorf("timed out waiting for authentication")
	}

	return finishBrowserLogin(cmd, serverURL, appURL, jwtToken)
}

// finishBrowserLogin trades the session JWT from a browser sign-in (loopback
// callback or --remote code) for a CLI personal access token, verifies it,
// and saves it to the selected profile.
func finishBrowserLogin(cmd *cobra.Command, serverURL, appURL, jwtToken string) error {
	client := cli.NewAPIClient(serverURL, "", jwtToken)

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	hostname, _ := os.Hostname()
	if hostname == "" {
		hostname = "unknown"
	}
	patName := fmt.Sprintf("CLI (%s)", hostname)
	expiresInDays := 90

	var patResp struct {
		Token string `json:"token"`
	}
	err := client.PostJSON(ctx, "/api/tokens", map[string]any{
		"name":            patName,
		"expires_in_days": expiresInDays,
	}, &patResp)
	if err != nil {
		return cli.WithUserMessageUnlessNetwork("Sign-in did not complete: the server could not issue an access token for the CLI. Run `multica login` again.", err)
	}

	// Verify the PAT works.
	patClient := cli.NewAPIClient(serverURL, "", patResp.Token)
	var me struct {
		Name  string `json:"name"`
		Email string `json:"email"`
	}
	if err := patClient.GetJSON(ctx, "/api/me", &me); err != nil {
		return cli.WithUserMessageUnlessNetwork("Sign-in did not complete: the server did not accept the new credential. Run `multica login` again.", err)
	}

	// Save to config. Reset workspace data on every login — the user or
	// server may have changed, so stale workspaces must not persist.
	profile := resolveProfile(cmd)
	cfg, _ := cli.LoadCLIConfigForProfile(profile)
	cfg.WorkspaceID = ""
	cfg.Token = patResp.Token
	cfg.ServerURL = serverURL
	cfg.AppURL = appURL
	if err := cli.SaveCLIConfigForProfile(cfg, profile); err != nil {
		return fmt.Errorf("failed to save config: %w", err)
	}

	fmt.Fprintf(os.Stderr, "Authenticated as %s (%s)\nToken saved to config.\n", me.Name, me.Email)
	return nil
}

func runningInSSHSession() bool {
	for _, key := range []string{"SSH_CONNECTION", "SSH_CLIENT", "SSH_TTY"} {
		if strings.TrimSpace(os.Getenv(key)) != "" {
			return true
		}
	}
	return false
}

func callbackHostFlagValue(cmd *cobra.Command) string {
	for c := cmd; c != nil; c = c.Parent() {
		if value := nonEmptyFlagValue(c.Flags(), callbackHostFlag); value != "" {
			return value
		}
		if value := nonEmptyFlagValue(c.PersistentFlags(), callbackHostFlag); value != "" {
			return value
		}
		if value := nonEmptyFlagValue(c.InheritedFlags(), callbackHostFlag); value != "" {
			return value
		}
	}
	return ""
}

func nonEmptyFlagValue(flags *pflag.FlagSet, name string) string {
	if flag := flags.Lookup(name); flag != nil {
		return strings.TrimSpace(flag.Value.String())
	}
	return ""
}

func callbackHostIsLoopback(host string) bool {
	h := strings.Trim(strings.TrimSpace(host), "[]")
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func browserLoginInstructions(loginURL, callbackHost string, port int, remoteSSH bool) string {
	var b strings.Builder
	fmt.Fprintf(&b, "If the browser didn't open, visit:\n  %s\n", loginURL)
	if remoteSSH && callbackHostIsLoopback(callbackHost) {
		fmt.Fprintf(&b, "\nRemote SSH session detected. Before opening that URL on your local computer, forward the callback port in another terminal:\n  ssh -L %d:127.0.0.1:%d <user>@<remote-host>\nThen open the URL above in your local browser.\nOr press Ctrl+C and run multica login --remote to sign in by pasting a code instead.\n", port, port)
	}
	if !callbackHostIsLoopback(callbackHost) {
		fmt.Fprintf(&b, "\nThe browser will send your login to this machine's LAN address (%s). The web app accepts that only when the server sets ALLOW_PRIVATE_CLI_CALLBACK=true. If the browser cannot reach that address or says it is not allowed, press Ctrl+C and either run multica login --callback-host 127.0.0.1 through an SSH port forward, or sign in with multica login --remote or multica login --token.\n", callbackHost)
	}
	fmt.Fprintln(&b, "\nWaiting for authentication...")
	return b.String()
}

func runAuthLoginToken(cmd *cobra.Command, providedToken string) error {
	// The prompt sentinel is what pflag substitutes for `--token` with no
	// value (see loginCmd init); treat it the same as an empty string so we
	// fall through to the interactive prompt.
	if providedToken == tokenPromptSentinel {
		providedToken = ""
	}
	token := strings.TrimSpace(providedToken)
	if token == "" {
		fmt.Print("Enter your personal access token: ")
		scanner := bufio.NewScanner(os.Stdin)
		if !scanner.Scan() {
			return fmt.Errorf("no input")
		}
		token = strings.TrimSpace(scanner.Text())
	}
	if token == "" {
		return fmt.Errorf("token is required")
	}
	if err := validateLoginTokenPrefix(token); err != nil {
		return err
	}

	serverURL := resolveLoginTokenServerURL(cmd)
	client := cli.NewAPIClient(serverURL, "", token)

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	var me struct {
		Name  string `json:"name"`
		Email string `json:"email"`
	}
	if err := client.GetJSON(ctx, "/api/me", &me); err != nil {
		return cli.WithUserMessageUnlessNetwork("Could not sign in with that token — make sure it is valid and not expired, then run `multica login --token <token>` again.", err)
	}

	profile := resolveProfile(cmd)
	cfg, _ := cli.LoadCLIConfigForProfile(profile)
	cfg.WorkspaceID = ""
	cfg.Token = token
	cfg.ServerURL = serverURL
	if cfg.AppURL == "" && serverURL == defaultCloudServerURL {
		cfg.AppURL = defaultCloudAppURL
	}
	if err := cli.SaveCLIConfigForProfile(cfg, profile); err != nil {
		return fmt.Errorf("failed to save config: %w", err)
	}

	fmt.Fprintf(os.Stderr, "Authenticated as %s (%s)\nToken saved to config.\n", me.Name, me.Email)
	return nil
}

// authStatusVersionTimeout caps the optional server version lookup in
// auth status, so a slow /api/config never delays the identity output.
var authStatusVersionTimeout = time.Second

func runAuthStatus(cmd *cobra.Command, _ []string) error {
	if asJSON, _ := cmd.Flags().GetBool("json"); asJSON {
		return runAuthStatusJSON(cmd)
	}
	if err := requireTaskLocalConfigRoot(); err != nil {
		return err
	}
	taskContext := inDaemonManagedExecutionContext()
	token := resolveToken(cmd)
	if taskContext && !strings.HasPrefix(token, "mat_") {
		return fmt.Errorf("agent execution context requires MULTICA_TOKEN to be a task-scoped mat_ token%s", replacedTaskTokenHint(token))
	}
	serverURL := resolveServerURL(cmd)

	if token == "" {
		fmt.Fprintln(os.Stderr, "Not authenticated. Run 'multica login' to authenticate.")
		return nil
	}

	client := cli.NewAPIClient(serverURL, "", token)

	ctx, cancel := cli.APIContext(context.Background())
	defer cancel()

	var me struct {
		Name  string `json:"name"`
		Email string `json:"email"`
	}
	if err := client.GetJSON(ctx, "/api/me", &me); err != nil {
		var httpErr *cli.HTTPError
		if errors.As(err, &httpErr) && httpErr.Kind() == cli.KindAuthRequired {
			if taskContext {
				fmt.Fprintln(os.Stderr, cli.FormatError(err, debugFlag))
			} else {
				fmt.Fprintln(os.Stderr, "Token is invalid or expired. Run 'multica login' to re-authenticate.")
			}
		} else {
			fmt.Fprintf(os.Stderr, "Could not verify the token: %s\n", cli.FormatError(err, debugFlag))
		}
		return nil
	}

	// The server version is best-effort: the managed cloud and dev builds do
	// not report one, and a failed lookup must not turn a valid token into an
	// error.
	serverLine := serverURL
	versionWarning := ""
	versionCtx, cancelVersion := context.WithTimeout(ctx, authStatusVersionTimeout)
	serverVersion, err := client.FetchServerVersion(versionCtx)
	cancelVersion()
	if err == nil && serverVersion != "" {
		serverLine = fmt.Sprintf("%s (%s)", serverURL, serverVersion)
		versionWarning = cli.CLINewerThanServerWarning(cli.ClientVersion, serverVersion)
	}

	if taskContext {
		fmt.Fprintf(os.Stderr, "Server:  %s\nUser:    %s (%s)\n", serverLine, me.Name, me.Email)
	} else {
		prefix := token
		if len(prefix) > 12 {
			prefix = prefix[:12] + "..."
		}
		fmt.Fprintf(os.Stderr, "Server:  %s\nUser:    %s (%s)\nToken:   %s\n", serverLine, me.Name, me.Email, prefix)
	}
	if versionWarning != "" {
		fmt.Fprintln(os.Stderr, versionWarning)
	}
	return nil
}

type authStatusJSON struct {
	Version           string `json:"version"`
	Commit            string `json:"commit"`
	Profile           string `json:"profile"`
	ServerOrigin      string `json:"server_origin"`
	WorkspaceID       string `json:"workspace_id"`
	DaemonManaged     bool   `json:"daemon_managed"`
	TokenState        string `json:"token_state"`
	VerificationError string `json:"verification_error,omitempty"`
}

func runAuthStatusJSON(cmd *cobra.Command) error {
	serverURL := tryResolveServerURL(cmd)
	status := authStatusJSON{
		Version:       version,
		Commit:        commit,
		Profile:       resolveProfile(cmd),
		ServerOrigin:  authStatusServerOrigin(serverURL),
		WorkspaceID:   resolveWorkspaceID(cmd),
		DaemonManaged: inDaemonManagedExecutionContext(),
		TokenState:    "unverified",
	}
	if status.Profile == "" {
		status.Profile = "default"
	}

	token := resolveToken(cmd)
	switch {
	case token == "":
		status.TokenState = "missing"
	case status.DaemonManaged && !strings.HasPrefix(token, "mat_"):
		status.TokenState = "invalid_scope"
	}
	switch {
	case requireTaskLocalConfigRoot() != nil:
		status.VerificationError = "task_config_unavailable"
	case serverURL == "":
		status.VerificationError = "server_unconfigured"
	case status.ServerOrigin == "":
		status.VerificationError = "server_invalid"
	case status.TokenState == "unverified":
		ctx, cancel := cli.APIContext(cmd.Context())
		defer cancel()
		var me struct {
			ID string `json:"id"`
		}
		err := cli.NewAPIClient(serverURL, "", token).GetJSON(ctx, "/api/me", &me)
		if err != nil {
			kind := authStatusErrorKind(err)
			status.VerificationError = kind.String()
			if kind == cli.KindAuthRequired || kind == cli.KindTaskTokenRejected {
				status.TokenState = "rejected"
			}
		} else if strings.TrimSpace(me.ID) == "" {
			status.VerificationError = "invalid_response"
		} else {
			status.TokenState = "verified"
		}
	}
	return cli.PrintJSON(cmd.OutOrStdout(), status)
}

// Report only the origin so diagnosing a caller does not expose URL
// credentials or values embedded in a path, query, or fragment.
func authStatusServerOrigin(raw string) string {
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" {
		return ""
	}
	return parsed.Scheme + "://" + parsed.Host
}

func authStatusErrorKind(err error) cli.ErrorKind {
	var httpErr *cli.HTTPError
	if errors.As(err, &httpErr) {
		kind := httpErr.Kind()
		if kind == cli.KindAuthRequired && httpErr.TaskScoped {
			return cli.KindTaskTokenRejected
		}
		return kind
	}
	var networkErr *cli.NetworkError
	if errors.As(err, &networkErr) {
		return networkErr.Kind
	}
	return cli.KindUnknown
}

// The .brand SVG is written by `node scripts/brand/sync.mjs` from
// packages/ui/lib/multica-brand.ts; CI fails when it drifts.
const callbackSuccessHTML = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Multica — Authenticated</title>
<style>
  *, *::before, *::after { box-sizing: border-box; margin: 0; padding: 0; }
  @media (prefers-color-scheme: dark) {
    :root { --bg: #0b0b0f; --card-bg: #16161d; --border: rgba(255,255,255,0.10); --fg: #f5f5f5; --fg2: #a1a1aa; --accent: #22c55e; --accent-bg: rgba(34,197,94,0.12); }
  }
  @media (prefers-color-scheme: light) {
    :root { --bg: #f8f8fa; --card-bg: #ffffff; --border: rgba(0,0,0,0.08); --fg: #0f0f12; --fg2: #71717a; --accent: #16a34a; --accent-bg: rgba(22,163,74,0.08); }
  }
  body { font-family: -apple-system, "Segoe UI", Helvetica, Arial, sans-serif; background: var(--bg); color: var(--fg); display: flex; align-items: center; justify-content: center; min-height: 100vh; }
  .card { width: 100%; max-width: 380px; border: 1px solid var(--border); border-radius: 12px; background: var(--card-bg); padding: 40px 32px; text-align: center; }
  .icon-wrap { width: 48px; height: 48px; margin: 0 auto 24px; background: var(--accent-bg); border-radius: 50%; display: flex; align-items: center; justify-content: center; }
  .icon-wrap svg { width: 24px; height: 24px; color: var(--accent); }
  .brand { display: flex; align-items: center; justify-content: center; gap: 6px; margin-bottom: 8px; }
  .brand svg { display: block; color: var(--fg); }
  h1 { font-size: 20px; font-weight: 600; margin-bottom: 8px; }
  p { font-size: 14px; color: var(--fg2); line-height: 1.5; }
  .hint { margin-top: 24px; font-size: 13px; color: var(--fg2); opacity: 0.7; }
</style>
</head>
<body>
  <div class="card">
    <div class="icon-wrap">
      <svg xmlns="http://www.w3.org/2000/svg" fill="none" viewBox="0 0 24 24" stroke-width="2" stroke="currentColor"><path stroke-linecap="round" stroke-linejoin="round" d="M4.5 12.75l6 6 9-13.5"/></svg>
    </div>
    <div class="brand"><svg xmlns="http://www.w3.org/2000/svg" viewBox="0 -39.5 421.36 115.5" role="img" aria-label="Multica" height="19.5" width="71"><g fill="none" stroke="currentColor" stroke-width="16"><path d="M8 76V31A23 23 0 0 1 54 31V76M54 31A23 23 0 0 1 100 31V76"/><path d="M128 0V45A23 23 0 0 0 174 45M174 0V76"/><path d="M202 -30V76"/><path d="M239.6 -19.8V76M219.6 8H259.6"/><path d="M277.8 0V76"/><path d="M274.92 -23L274.92 -38.739A16 16 0 0 1 280.68 -38.739L280.68 -23ZM275.764 -25.036L286.892 -36.165A16 16 0 0 1 290.965 -32.092L279.836 -20.964ZM277.8 -25.88L293.539 -25.88A16 16 0 0 1 293.539 -20.12L277.8 -20.12ZM279.836 -25.036L290.965 -13.908A16 16 0 0 1 286.892 -9.835L275.764 -20.964ZM280.68 -23L280.68 -7.261A16 16 0 0 1 274.92 -7.261L274.92 -23ZM279.836 -20.964L268.708 -9.835A16 16 0 0 1 264.635 -13.908L275.764 -25.036ZM277.8 -20.12L262.061 -20.12A16 16 0 0 1 262.061 -25.88L277.8 -25.88ZM275.764 -20.964L264.635 -32.092A16 16 0 0 1 268.708 -36.165L279.836 -25.036Z" fill="currentColor" stroke="none"/><path d="M344.103 14.737A23 23 0 0 0 304.84 31V45A23 23 0 0 0 344.103 61.263"/><path d="M367.36 31A23 23 0 0 1 413.36 31V45A23 23 0 0 1 367.36 45ZM413.36 0V76"/></g></svg></div>
    <h1>Authentication successful</h1>
    <p>You can close this tab and return to the terminal.</p>
    <p class="hint">Your CLI session is now authenticated.</p>
  </div>
  <script>setTimeout(function(){window.close()},3000)</script>
</body>
</html>`

func runAuthLogout(cmd *cobra.Command, _ []string) error {
	if err := requireHumanLocalCommand("logout"); err != nil {
		return err
	}
	profile := resolveProfile(cmd)
	cfg, _ := cli.LoadCLIConfigForProfile(profile)
	if cfg.Token == "" {
		fmt.Fprintln(os.Stderr, "Not authenticated.")
		return nil
	}

	cfg.Token = ""
	if err := cli.SaveCLIConfigForProfile(cfg, profile); err != nil {
		return fmt.Errorf("failed to save config: %w", err)
	}

	fmt.Fprintln(os.Stderr, "Token removed. You are now logged out.")
	return nil
}
