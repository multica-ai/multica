package main

import (
	"bytes"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/daemon"
)

// Exercise a real profile in two processes. The successor sees a changed
// state directory, a removed timeout and an explicit launcher path.
func TestDaemonHandoffReloadsProfile(t *testing.T) {
	const profile = "handoff"
	const successorHome = "MULTICA_TEST_HANDOFF_SUCCESSOR_HOME"
	overrides := daemon.Overrides{Profile: profile, AllowNoAgents: true}
	if home := os.Getenv(successorHome); home != "" {
		redirectTestHome(t, home)
		if os.Getenv("MULTICA_DAEMON_HANDOFF") != "1" {
			t.Fatal("missing daemon handoff marker")
		}
		if _, err := daemon.LoadConfig(overrides); err != nil {
			t.Fatal(err)
		}
		if got := os.Getenv("OPENCLAW_STATE_DIR"); got != filepath.Join(home, "new") {
			t.Errorf("successor state directory = %q, want updated profile value", got)
		}
		if _, set := os.LookupEnv("MULTICA_OPENCLAW_CLI_TIMEOUT"); set {
			t.Error("successor inherited the removed profile timeout")
		}
		if os.Getenv("MULTICA_OPENCLAW_PATH") != filepath.Join(home, "pinned") {
			t.Error("successor lost the launcher override")
		}
		return
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	child := exec.CommandContext(t.Context(), exe, "-test.run=^TestDaemonHandoffReloadsProfile$")
	home := t.TempDir()
	if os.Getenv("MULTICA_TEST_HANDOFF_LAUNCHER") == "" {
		// Isolate discovery from the host's shell, PATH and desktop bundles.
		missing := filepath.Join(home, "missing")
		child.Env = []string{
			"MULTICA_TEST_HANDOFF_LAUNCHER=1", "GORACE=" + os.Getenv("GORACE"),
			"TMP=" + home, "TEMP=" + home, "TMPDIR=" + home, "PATH=" + home,
			"MULTICA_CODEX_PATH=" + missing, "MULTICA_DSH_PATH=" + missing, "MULTICA_ZCODE_PATH=" + missing,
		}
	} else {
		redirectTestHome(t, home)
		t.Setenv("MULTICA_OPENCLAW_PATH", filepath.Join(home, "pinned"))
		oc := &cli.OpenClawOverride{
			BinaryPath: filepath.Join(home, "from-profile"),
			StateDir:   filepath.Join(home, "old"),
			CLITimeout: "45s",
		}
		cfg := cli.CLIConfig{Backends: &cli.BackendOverrides{OpenClaw: oc}}
		if err := cli.SaveCLIConfigForProfile(cfg, profile); err != nil {
			t.Fatal(err)
		}
		_, env, err := loadForegroundDaemonConfig(overrides)
		if err != nil {
			t.Fatal(err)
		}
		if os.Getenv("OPENCLAW_STATE_DIR") != oc.StateDir || os.Getenv("MULTICA_OPENCLAW_CLI_TIMEOUT") != oc.CLITimeout {
			t.Fatal("first daemon did not export the original profile values")
		}
		oc.StateDir, oc.CLITimeout = filepath.Join(home, "new"), ""
		if err := cli.SaveCLIConfigForProfile(cfg, profile); err != nil {
			t.Fatal(err)
		}
		child.Env = append(env, successorHome+"="+home)
	}
	if out, err := child.CombinedOutput(); err != nil {
		t.Fatalf("daemon handoff: %v\n%s", err, out)
	}
}

// TestDaemonAlive locks in the liveness predicate the lifecycle commands rely
// on: both a ready ("running") and a still-booting ("starting") daemon count as
// alive, so `daemon start` won't double-spawn over a starting daemon and
// `restart`/`stop` will act on one; only "stopped"/unknown is "no daemon".
func TestDaemonAlive(t *testing.T) {
	t.Parallel()

	cases := []struct {
		status any
		want   bool
	}{
		{"running", true},
		{"starting", true},
		{"stopped", false},
		{"", false},
		{nil, false},
		{"bogus", false},
	}
	for _, c := range cases {
		if got := daemonAlive(map[string]any{"status": c.status}); got != c.want {
			t.Errorf("daemonAlive(status=%v) = %v, want %v", c.status, got, c.want)
		}
	}
	// A response with no status key at all (e.g. malformed) is not alive.
	if daemonAlive(map[string]any{}) {
		t.Errorf("daemonAlive(no status) = true, want false")
	}
}

func TestDaemonLocalCommandsFailClosedInTaskContext(t *testing.T) {
	t.Setenv("MULTICA_AGENT_ID", "agent-test")
	t.Setenv("MULTICA_TASK_ID", "task-test")
	t.Setenv("MULTICA_TASK_CONFIG_ROOT", filepath.Join(t.TempDir(), "task-multica"))

	cases := map[string]func() error{
		"probe-runtimes":    func() error { return runDaemonProbeRuntimes(daemonProbeRuntimesCmd, nil) },
		"start":             func() error { return runDaemonStart(daemonStartCmd, nil) },
		"restart":           func() error { return runDaemonRestart(daemonRestartCmd, nil) },
		"stop":              func() error { return runDaemonStop(daemonStopCmd, nil) },
		"logs":              func() error { return runDaemonLogs(daemonLogsCmd, nil) },
		"autostart enable":  func() error { return runDaemonAutostartEnable(daemonAutostartEnableCmd, nil) },
		"autostart disable": func() error { return runDaemonAutostartDisable(daemonAutostartDisableCmd, nil) },
		"autostart status":  func() error { return runDaemonAutostartStatus(daemonAutostartStatusCmd, nil) },
	}
	for name, run := range cases {
		err := run()
		if err == nil || !strings.Contains(err.Error(), "not available inside a daemon-managed task") {
			t.Fatalf("daemon %s error = %v, want task-context guard", name, err)
		}
	}
}

func TestPrintDaemonStatusIncludesCLIVersion(t *testing.T) {
	t.Parallel()

	health := map[string]any{
		"status":      "running",
		"pid":         float64(1234),
		"uptime":      "1h2m3s",
		"cli_version": "v9.9.9",
		"agents":      []any{"codex"},
		"workspaces":  []any{map[string]any{"id": "ws-1"}},
	}

	var out bytes.Buffer
	printDaemonStatusReport(&out, "Daemon", health)

	got := out.String()
	if !strings.Contains(got, "Version:     v9.9.9\n") {
		t.Fatalf("daemon status output = %q, want CLI version line", got)
	}
}

func TestBuildDaemonStartArgsForwardsCodexHandshakeTimeout(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.Flags().Duration("codex-handshake-timeout", 0, "")
	if err := cmd.Flags().Set("codex-handshake-timeout", "42s"); err != nil {
		t.Fatalf("set flag: %v", err)
	}

	args := buildDaemonStartArgs(cmd)
	want := []string{"daemon", "start", "--foreground", "--codex-handshake-timeout", (42 * time.Second).String()}
	if strings.Join(args, " ") != strings.Join(want, " ") {
		t.Fatalf("buildDaemonStartArgs() = %q, want %q", args, want)
	}
}

func TestBuildDaemonStartArgsForwardsWSClaimPollInterval(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.Flags().Duration("ws-claim-poll-interval", 0, "")
	if err := cmd.Flags().Set("ws-claim-poll-interval", "3m"); err != nil {
		t.Fatalf("set flag: %v", err)
	}

	args := buildDaemonStartArgs(cmd)
	want := []string{"daemon", "start", "--foreground", "--ws-claim-poll-interval", (3 * time.Minute).String()}
	if strings.Join(args, " ") != strings.Join(want, " ") {
		t.Fatalf("buildDaemonStartArgs() = %q, want %q", args, want)
	}
}

func TestBuildDaemonStartArgsForwardsWorkspacesRoot(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.Flags().String("workspaces-root", "", "")
	if err := cmd.Flags().Set("workspaces-root", "/Volumes/Agent Workspaces"); err != nil {
		t.Fatalf("set flag: %v", err)
	}

	args := buildDaemonStartArgs(cmd)
	want := []string{"daemon", "start", "--foreground", "--workspaces-root", "/Volumes/Agent Workspaces"}
	if strings.Join(args, "\x00") != strings.Join(want, "\x00") {
		t.Fatalf("buildDaemonStartArgs() = %q, want %q", args, want)
	}
}

// TestBuildDaemonStartArgsForwardsNoAutoReload matters because `daemon start`
// re-execs itself as a foreground child: a flag the parent parsed but doesn't
// forward is silently dropped, so the opt-out would appear to work and not.
func TestBuildDaemonStartArgsForwardsNoAutoReload(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.Flags().Bool("no-auto-reload", false, "")
	if err := cmd.Flags().Set("no-auto-reload", "true"); err != nil {
		t.Fatalf("set flag: %v", err)
	}

	args := buildDaemonStartArgs(cmd)
	want := []string{"daemon", "start", "--foreground", "--no-auto-reload"}
	if strings.Join(args, " ") != strings.Join(want, " ") {
		t.Fatalf("buildDaemonStartArgs() = %q, want %q", args, want)
	}
}

// TestPrintDaemonStatusExplainsDeferredRestart: when the daemon has confirmed a
// version change but is still busy, `daemon status` is where a user finds out.
// The row is absent otherwise so it reads as an explanation, not a status line.
func TestPrintDaemonStatusExplainsDeferredRestart(t *testing.T) {
	t.Parallel()

	base := map[string]any{
		"status":      "running",
		"pid":         float64(1234),
		"uptime":      "1h2m3s",
		"cli_version": "0.3.7",
	}

	var idle bytes.Buffer
	printDaemonStatusReport(&idle, "Daemon", base)
	if strings.Contains(idle.String(), "Restart pending") {
		t.Errorf("status output = %q, want no restart row when nothing is pending", idle.String())
	}

	base["reload_pending_reason"] = "multica binary on disk reports 0.3.8, running 0.3.7"
	var pending bytes.Buffer
	printDaemonStatusReport(&pending, "Daemon", base)
	if !strings.Contains(pending.String(), "0.3.8") {
		t.Errorf("status output = %q, want the pending restart reason", pending.String())
	}
}

// TestPrintDaemonStatusOmitsVersionWhenMissing pins the back-compat contract:
// when the daemon doesn't report cli_version (older daemon paired with a newer
// CLI) or reports an empty string, the CLI must skip the line entirely instead
// of printing "Version: ".
func TestPrintDaemonStatusOmitsVersionWhenMissing(t *testing.T) {
	t.Parallel()

	cases := map[string]map[string]any{
		"key missing": {
			"status":     "running",
			"pid":        float64(1234),
			"uptime":     "1h2m3s",
			"workspaces": []any{},
		},
		"empty string": {
			"status":      "running",
			"pid":         float64(1234),
			"uptime":      "1h2m3s",
			"cli_version": "",
			"workspaces":  []any{},
		},
	}

	for name, health := range cases {
		health := health
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			printDaemonStatusReport(&out, "Daemon", health)
			if strings.Contains(out.String(), "Version:") {
				t.Fatalf("daemon status output = %q, want no Version line", out.String())
			}
		})
	}
}

// TestRequireDaemonAuth pins the fail-fast contract for `daemon start`: a
// user who never ran `multica login` must get an immediate, actionable error
// from the parent process instead of a 45s health poll against a child that
// already died with "not authenticated".
func TestRequireDaemonAuth(t *testing.T) {
	t.Run("not logged in", func(t *testing.T) {
		redirectTestHome(t, t.TempDir())
		err := requireDaemonAuth("")
		if err == nil || !strings.Contains(err.Error(), "multica login") {
			t.Fatalf("requireDaemonAuth() = %v, want error mentioning 'multica login'", err)
		}
	})

	t.Run("not logged in with profile", func(t *testing.T) {
		redirectTestHome(t, t.TempDir())
		err := requireDaemonAuth("staging")
		if err == nil || !strings.Contains(err.Error(), "multica login --profile staging") {
			t.Fatalf("requireDaemonAuth(staging) = %v, want error mentioning profile login hint", err)
		}
	})

	t.Run("authenticated", func(t *testing.T) {
		redirectTestHome(t, t.TempDir())
		if err := cli.SaveCLIConfig(cli.CLIConfig{Token: "mul_test_token"}); err != nil {
			t.Fatalf("SaveCLIConfig: %v", err)
		}
		if err := requireDaemonAuth(""); err != nil {
			t.Fatalf("requireDaemonAuth() = %v, want nil", err)
		}
	})
}

// TestDaemonStartBackgroundUnauthenticatedFailsFast exercises the real
// `daemon start` background path: without a stored token it must error out
// before spawning the child (and long before the 45s readiness wait).
func TestDaemonStartBackgroundUnauthenticatedFailsFast(t *testing.T) {
	// Run from a scratch directory: the human-local-command guard walks UP
	// from the CWD for a daemon-task marker, and this suite may run inside a
	// real task workdir — mkProfiles makes the same move for the same reason.
	t.Chdir(t.TempDir())
	redirectTestHome(t, t.TempDir())

	// A start that cannot succeed must not reach the autostart hook at all:
	// there is nothing to hint about or refresh when the start dies on auth.
	// The seam keeps the assertion off the real registry / LaunchAgents.
	origSync := syncDaemonAutostart
	autostartCalls := 0
	syncDaemonAutostart = func(string, bool) { autostartCalls++ }
	t.Cleanup(func() { syncDaemonAutostart = origSync })

	cmd := &cobra.Command{Use: "start"}
	cmd.Flags().Bool("foreground", false, "")
	cmd.Flags().String("profile", "", "")
	// A named profile keeps the pre-spawn health probe off the default port,
	// so a daemon running on the developer machine can't turn this into an
	// "already running" error.
	if err := cmd.Flags().Set("profile", "authtest-fail-fast"); err != nil {
		t.Fatalf("set profile flag: %v", err)
	}

	start := time.Now()
	err := runDaemonStart(cmd, nil)
	elapsed := time.Since(start)

	if err == nil || !strings.Contains(err.Error(), "multica login --profile authtest-fail-fast") {
		t.Fatalf("runDaemonStart() = %v, want not-logged-in error with login hint", err)
	}
	if elapsed > 10*time.Second {
		t.Fatalf("runDaemonStart took %s, want fail-fast before the readiness wait", elapsed)
	}
	if autostartCalls != 0 {
		t.Fatalf("syncDaemonAutostart called %d times before login, want 0", autostartCalls)
	}
}

// TestReadLogTailSince pins the log-excerpt helper used when the daemon child
// dies during startup: only content appended after the recorded offset is
// shown, capped to the last maxLines lines.
func TestReadLogTailSince(t *testing.T) {
	t.Parallel()

	logPath := filepath.Join(t.TempDir(), "daemon.log")
	if err := os.WriteFile(logPath, []byte("old line 1\nold line 2\n"), 0o644); err != nil {
		t.Fatalf("write log: %v", err)
	}
	info, err := os.Stat(logPath)
	if err != nil {
		t.Fatalf("stat log: %v", err)
	}
	offset := info.Size()

	f, err := os.OpenFile(logPath, os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		t.Fatalf("open log: %v", err)
	}
	for i := 1; i <= 5; i++ {
		fmt.Fprintf(f, "new line %d\n", i)
	}
	f.Close()

	lines := readLogTailSince(logPath, offset, 3)
	want := []string{"new line 3", "new line 4", "new line 5"}
	if len(lines) != len(want) {
		t.Fatalf("readLogTailSince = %q, want %q", lines, want)
	}
	for i := range want {
		if lines[i] != want[i] {
			t.Fatalf("readLogTailSince[%d] = %q, want %q", i, lines[i], want[i])
		}
	}

	if got := readLogTailSince(logPath, 1<<40, 3); len(got) != 0 {
		t.Fatalf("readLogTailSince(past EOF) = %q, want empty", got)
	}
}

// TestDaemonStartupFailureError pins the friendly classification of a daemon
// child that died during startup: the two failure modes users actually hit
// (token rejected, server unreachable) get a one-line reason plus an
// actionable next step instead of a raw log dump; only unrecognized failures
// fall back to a log excerpt, and even that excerpt drops DBG/INF noise.
// Classification reads both sinks: structured slog lines land in daemon.log,
// while the child's final cobra "Error: ..." line and panics land in the
// crash sink (daemon.err.log).
func TestDaemonStartupFailureError(t *testing.T) {
	t.Parallel()

	writeLog := func(t *testing.T, name, content string) string {
		t.Helper()
		logPath := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(logPath, []byte(content), 0o644); err != nil {
			t.Fatalf("write log: %v", err)
		}
		return logPath
	}

	t.Run("token rejected", func(t *testing.T) {
		t.Parallel()
		logPath := writeLog(t, "daemon.log", `18:29:58.416 INF authenticated component=daemon
18:29:58.425 WRN auth token rejected by server — run 'multica login' to re-authenticate component=daemon error="POST /api/tokens/current/renew returned 401: {\"error\":\"invalid token\"}"
list workspaces: GET /api/workspaces returned 401: {"error":"invalid token"}
`)
		err := daemonStartupFailureError(daemonStartupLogs{logPath: logPath}, nil, "", "http://localhost:8080")
		msg := err.Error()
		if !strings.Contains(msg, "rejected your login token") || !strings.Contains(msg, "multica login") {
			t.Fatalf("error = %q, want token-rejected reason with login hint", msg)
		}
		if strings.Contains(msg, "component=daemon") {
			t.Fatalf("error = %q, want no raw log lines for a classified failure", msg)
		}
	})

	t.Run("token rejected with profile", func(t *testing.T) {
		t.Parallel()
		logPath := writeLog(t, "daemon.log", "WRN auth token rejected by server error=\"returned 401\"\n")
		err := daemonStartupFailureError(daemonStartupLogs{logPath: logPath}, nil, "staging", "http://localhost:8080")
		if !strings.Contains(err.Error(), "multica login --profile staging") {
			t.Fatalf("error = %q, want profile-scoped login hint", err)
		}
	})

	t.Run("server unreachable via crash sink", func(t *testing.T) {
		t.Parallel()
		// The detached child routes slog into daemon.log, but its final cobra
		// error line goes to raw stderr — the crash sink. The "connection
		// refused" reason may therefore exist ONLY there.
		logPath := writeLog(t, "daemon.log", `18:40:46.588 DBG token renewal failed; will retry on next cycle component=daemon error="Post \"http://localhost:8080/api/tokens/current/renew\": dial tcp [::1]:8080: connect: connection refused"
`)
		errLogPath := writeLog(t, "daemon.err.log", `Error: list workspaces: Get "http://localhost:8080/api/workspaces": dial tcp [::1]:8080: connect: connection refused
`)
		err := daemonStartupFailureError(daemonStartupLogs{logPath: logPath, errLogPath: errLogPath}, nil, "", "http://localhost:8080")
		msg := err.Error()
		if !strings.Contains(msg, "cannot reach the Multica server at http://localhost:8080") {
			t.Fatalf("error = %q, want server-unreachable reason with URL", msg)
		}
		if strings.Contains(msg, "dial tcp") || strings.Contains(msg, "component=daemon") {
			t.Fatalf("error = %q, want no raw log lines for a classified failure", msg)
		}
	})

	t.Run("tls handshake timeout names the GODEBUG check", func(t *testing.T) {
		t.Parallel()
		// A network that drops Go's large post-quantum ClientHello lets the
		// TCP connection open, so this is neither "refused" nor an i/o
		// timeout; the shared CLI hint is what tells the user what to try.
		logPath := writeLog(t, "daemon.log", "18:40:46.588 INF starting daemon component=daemon\n")
		errLogPath := writeLog(t, "daemon.err.log", `Error: list workspaces: Get "https://api.multica.ai/api/daemon/workspaces": net/http: TLS handshake timeout
`)
		err := daemonStartupFailureError(daemonStartupLogs{logPath: logPath, errLogPath: errLogPath}, nil, "", "https://api.multica.ai")
		msg := err.Error()
		if !strings.Contains(msg, cli.TLSHandshakeTimeoutMessage()) || !strings.Contains(msg, "GODEBUG=tlsmlkem=0") {
			t.Fatalf("error = %q, want the TLS handshake timeout hint", msg)
		}
		if !strings.Contains(msg, logPath) {
			t.Fatalf("error = %q, want pointer to the log file", msg)
		}
		if strings.Contains(msg, "net/http") {
			t.Fatalf("error = %q, want no raw log lines for a classified failure", msg)
		}
	})

	// The opening token renewal only logs its failure at debug level and
	// startup carries on. The child then prints its final error as-is
	// (main writes cli.FormatError output, no "Error: " prefix) to the crash
	// sink. The TLS hint must follow that exit cause, not the earlier
	// debug line.
	const renewalTLSTimeout = `18:40:46.588 DBG token renewal failed; will retry on next cycle component=daemon error="Post \"https://api.multica.ai/api/tokens/current/renew\": net/http: TLS handshake timeout"
`

	t.Run("renewal tls timeout then workspace query 503 keeps the 503", func(t *testing.T) {
		t.Parallel()
		logPath := writeLog(t, "daemon.log", renewalTLSTimeout)
		errLogPath := writeLog(t, "daemon.err.log", `list workspaces: GET /api/daemon/workspaces returned 503: {"error":"service unavailable"}
`)
		err := daemonStartupFailureError(daemonStartupLogs{logPath: logPath, errLogPath: errLogPath}, nil, "", "https://api.multica.ai")
		msg := err.Error()
		if strings.Contains(msg, "GODEBUG=tlsmlkem=0") {
			t.Fatalf("error = %q, want no TLS hint when the exit cause is not a TLS handshake timeout", msg)
		}
		if !strings.Contains(msg, "returned 503") {
			t.Fatalf("error = %q, want the real exit cause kept", msg)
		}
	})

	t.Run("renewal and workspace query both hit tls timeout", func(t *testing.T) {
		t.Parallel()
		logPath := writeLog(t, "daemon.log", renewalTLSTimeout)
		errLogPath := writeLog(t, "daemon.err.log", `list workspaces: Get "https://api.multica.ai/api/daemon/workspaces": net/http: TLS handshake timeout
`)
		err := daemonStartupFailureError(daemonStartupLogs{logPath: logPath, errLogPath: errLogPath}, nil, "", "https://api.multica.ai")
		if msg := err.Error(); !strings.Contains(msg, cli.TLSHandshakeTimeoutMessage()) {
			t.Fatalf("error = %q, want the TLS handshake timeout hint", msg)
		}
	})

	t.Run("debug-only tls timeout with no crash output is not the exit cause", func(t *testing.T) {
		t.Parallel()
		logPath := writeLog(t, "daemon.log", renewalTLSTimeout)
		errLogPath := writeLog(t, "daemon.err.log", "")
		err := daemonStartupFailureError(daemonStartupLogs{logPath: logPath, errLogPath: errLogPath}, nil, "", "https://api.multica.ai")
		if msg := err.Error(); strings.Contains(msg, "GODEBUG=tlsmlkem=0") {
			t.Fatalf("error = %q, want no TLS hint from a debug-level renewal failure", msg)
		}
	})

	// Startup reports what the agent CLIs printed. Their own login and network
	// errors must not be blamed on the Multica server.
	const brokenAgentWarnings = `18:00:00.001 WRN skip registering runtime component=daemon name=claude attempts=2 error="detect version for /opt/claude: exit status 1; stderr: not authenticated"
18:00:00.002 WRN skip registering runtime component=daemon name=codex attempts=2 error="detect version for /opt/codex: exit status 1; stderr: connect to proxy: connection refused"
`

	t.Run("no usable agent CLI wins over the CLIs' own errors", func(t *testing.T) {
		t.Parallel()
		reason := "failed to register runtimes for any of the 1 workspace(s): no agent runtimes could be registered: " + daemon.NoUsableAgentCLI +
			": claude: version detection failed: detect version for /opt/claude: exit status 1; stderr: not authenticated; codex: version detection failed: detect version for /opt/codex: exit status 1; stderr: connect to proxy: connection refused; install claude"
		logPath := writeLog(t, "daemon.log", brokenAgentWarnings)
		errLogPath := writeLog(t, "daemon.err.log", reason+"\n")
		for name, logs := range map[string]daemonStartupLogs{
			"crash sink":     {logPath: logPath, errLogPath: errLogPath},
			"structured log": {logPath: writeLog(t, "daemon.log", brokenAgentWarnings+reason+"\n")},
		} {
			msg := daemonStartupFailureError(logs, nil, "", "http://localhost:8080").Error()
			if want := "daemon failed to start: " + reason + "\nFull log: " + logs.logPath; msg != want {
				t.Errorf("%s: error = %q, want %q", name, msg, want)
			}
		}
	})

	t.Run("a CLI's own error does not hide a server failure", func(t *testing.T) {
		t.Parallel()
		logPath := writeLog(t, "daemon.log", brokenAgentWarnings)
		errLogPath := writeLog(t, "daemon.err.log", "failed to register runtimes for any of the 1 workspace(s): no agent runtimes could be registered: custom runtimes could not be fetched: GET /api/daemon/workspaces/ws-1/runtime-profiles returned 500: boom\n")
		msg := daemonStartupFailureError(daemonStartupLogs{logPath: logPath, errLogPath: errLogPath}, nil, "", "http://localhost:8080").Error()
		if strings.Contains(msg, "rejected your login token") || strings.Contains(msg, "cannot reach") {
			t.Fatalf("error = %q, want no login or connection advice from an agent CLI's error", msg)
		}
		if !strings.Contains(msg, "returned 500") {
			t.Fatalf("error = %q, want the server failure kept", msg)
		}
	})

	t.Run("unrecognized failure keeps filtered excerpt plus crash output", func(t *testing.T) {
		t.Parallel()
		logPath := writeLog(t, "daemon.log", `18:00:00.001 DBG some debug detail component=daemon
18:00:00.002 INF starting daemon component=daemon
18:00:00.003 ERR something exploded component=daemon
`)
		errLogPath := writeLog(t, "daemon.err.log", "open /nope: permission denied\n")
		err := daemonStartupFailureError(daemonStartupLogs{logPath: logPath, errLogPath: errLogPath}, nil, "", "http://localhost:8080")
		msg := err.Error()
		if !strings.Contains(msg, "something exploded") || !strings.Contains(msg, "permission denied") {
			t.Fatalf("error = %q, want WRN/ERR and crash lines kept", msg)
		}
		if strings.Contains(msg, "some debug detail") || strings.Contains(msg, "starting daemon") {
			t.Fatalf("error = %q, want DBG/INF noise dropped", msg)
		}
		if !strings.Contains(msg, errLogPath) {
			t.Fatalf("error = %q, want pointer to the crash sink", msg)
		}
	})

	t.Run("empty logs", func(t *testing.T) {
		t.Parallel()
		logPath := writeLog(t, "daemon.log", "")
		err := daemonStartupFailureError(daemonStartupLogs{logPath: logPath}, nil, "", "")
		if !strings.Contains(err.Error(), "daemon exited during startup") || !strings.Contains(err.Error(), logPath) {
			t.Fatalf("error = %q, want generic failure pointing at the log file", err)
		}
	})
}

// TestDaemonStartBackgroundReportsEarlyChildExit pins the fail-fast contract
// for an authenticated `daemon start` whose child dies during preflight
// (unreachable server, token rejected with 401, ...): the parent must notice
// the exit and report failure immediately instead of polling the health port
// for the full 45s readiness window and ending with a vague "check logs"
// warning and exit code 0.
//
// The spawned child is stubbed to `false` via daemonExecutable so it dies
// immediately with a non-zero status, the same shape as a failed preflight.
func TestDaemonStartBackgroundReportsEarlyChildExit(t *testing.T) {
	// Out of the marker walk first (see the unauthenticated test above); the
	// home redirect keeps the profile config this test writes inside the
	// scratch home instead of the real one on Windows.
	t.Chdir(t.TempDir())
	redirectTestHome(t, t.TempDir())

	falseBin, err := exec.LookPath("false")
	if err != nil {
		t.Skipf("false binary unavailable: %v", err)
	}
	orig := daemonExecutable
	daemonExecutable = func() (string, error) { return falseBin, nil }
	t.Cleanup(func() { daemonExecutable = orig })

	// An authenticated start reaches the autostart hook (hint / owned-entry
	// refresh) — seammed so this test never touches the machine's real Run
	// key / LaunchAgents / user units.
	origSync := syncDaemonAutostart
	synced := make([]string, 0, 1)
	syncDaemonAutostart = func(profile string, _ bool) {
		synced = append(synced, profile)
	}
	t.Cleanup(func() { syncDaemonAutostart = origSync })

	const profile = "child-exit-test"
	if err := cli.SaveCLIConfigForProfile(cli.CLIConfig{Token: "mul_fake"}, profile); err != nil {
		t.Fatalf("SaveCLIConfigForProfile: %v", err)
	}

	cmd := &cobra.Command{Use: "start"}
	cmd.Flags().Bool("foreground", false, "")
	cmd.Flags().String("profile", "", "")
	cmd.Flags().String("server-url", "", "")
	if err := cmd.Flags().Set("profile", profile); err != nil {
		t.Fatalf("set profile flag: %v", err)
	}

	start := time.Now()
	err = runDaemonStart(cmd, nil)
	elapsed := time.Since(start)

	if err == nil || !strings.Contains(err.Error(), "daemon exited during startup") {
		t.Fatalf("runDaemonStart() = %v, want startup failure error", err)
	}
	if elapsed > 15*time.Second {
		t.Fatalf("runDaemonStart took %s, want early-exit detection well before the 45s readiness window", elapsed)
	}
	if len(synced) != 1 || synced[0] != profile {
		t.Fatalf("syncDaemonAutostart calls = %q, want exactly one for profile %q", synced, profile)
	}
}

// TestDaemonRestartUnauthenticatedFailsBeforeStopping pins the ordering that
// makes `daemon restart` safe when the user is not logged in: the auth check
// must run BEFORE the stop phase. Otherwise restart kills the running daemon
// and only then discovers it cannot start a replacement, leaving the user
// with no daemon at all.
func TestDaemonRestartUnauthenticatedFailsBeforeStopping(t *testing.T) {
	redirectTestHome(t, t.TempDir())

	const profile = "restart-authtest"

	// Fake running daemon on the profile's health port. Any shutdown attempt
	// means restart touched the daemon before checking auth.
	stopped := fakeRunningDaemon(t, profile)

	err := runDaemonRestart(newRestartTestCmd(t, profile), nil)
	if err == nil || !strings.Contains(err.Error(), "multica login --profile restart-authtest") {
		t.Fatalf("runDaemonRestart() = %v, want not-logged-in error with login hint", err)
	}
	select {
	case <-stopped:
		t.Fatal("restart asked the running daemon to shut down before the auth check")
	default:
	}
}

// fakeRunningDaemon serves a fake healthy daemon on the given profile's health
// port and reports any /shutdown request on the returned channel. The PID in
// /health is our own so a kill-fallback would be visible as a test crash too.
func fakeRunningDaemon(t *testing.T, profile string) <-chan struct{} {
	t.Helper()
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", healthPortForProfile(profile)))
	if err != nil {
		t.Skipf("health port for profile %s unavailable: %v", profile, err)
	}
	recordDaemonPID(t, profile, os.Getpid())
	stopped := make(chan struct{}, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			_, _ = w.Write([]byte(fmt.Sprintf(`{"status":"running","pid":%d}`, os.Getpid())))
		case "/shutdown":
			select {
			case stopped <- struct{}{}:
			default:
			}
		}
	})}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return stopped
}

func newRestartTestCmd(t *testing.T, profile string) *cobra.Command {
	t.Helper()
	cmd := &cobra.Command{Use: "restart"}
	cmd.Flags().Bool("foreground", false, "")
	cmd.Flags().String("profile", "", "")
	cmd.Flags().String("server-url", "", "")
	if err := cmd.Flags().Set("profile", profile); err != nil {
		t.Fatalf("set profile flag: %v", err)
	}
	return cmd
}

// TestDaemonRestartRejectedTokenFailsBeforeStopping pins the restart safety
// guarantee beyond the empty-token case: a stored token that the server
// rejects with 401 (expired or revoked) must abort the restart BEFORE the
// running daemon is stopped. Otherwise restart kills the working daemon and
// the replacement child dies in preflight, leaving no daemon at all (#5165).
func TestDaemonRestartRejectedTokenFailsBeforeStopping(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_SERVER_URL", "")

	const profile = "restart-401test"

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer api.Close()

	if err := cli.SaveCLIConfigForProfile(cli.CLIConfig{Token: "mul_revoked", ServerURL: api.URL}, profile); err != nil {
		t.Fatalf("SaveCLIConfigForProfile: %v", err)
	}

	stopped := fakeRunningDaemon(t, profile)

	err := runDaemonRestart(newRestartTestCmd(t, profile), nil)
	if err == nil || !strings.Contains(err.Error(), "rejected your login token") {
		t.Fatalf("runDaemonRestart() = %v, want token-rejected error", err)
	}
	if !strings.Contains(err.Error(), "multica login --profile restart-401test") {
		t.Fatalf("runDaemonRestart() = %v, want profile login hint", err)
	}
	select {
	case <-stopped:
		t.Fatal("restart asked the running daemon to shut down despite a rejected token")
	default:
	}
}

// TestDaemonRestartUnreachableServerFailsBeforeStopping pins the other half of
// the restart preflight: when the configured server cannot be reached at all,
// restart must abort before stopping the running daemon, because the
// replacement child would die in preflight against the same dead server.
func TestDaemonRestartUnreachableServerFailsBeforeStopping(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_SERVER_URL", "")

	const profile = "restart-unreachable-test"

	// Grab a port that is guaranteed closed: listen, record, close.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	deadURL := "http://" + ln.Addr().String()
	ln.Close()

	if err := cli.SaveCLIConfigForProfile(cli.CLIConfig{Token: "mul_fake", ServerURL: deadURL}, profile); err != nil {
		t.Fatalf("SaveCLIConfigForProfile: %v", err)
	}

	stopped := fakeRunningDaemon(t, profile)

	err = runDaemonRestart(newRestartTestCmd(t, profile), nil)
	if err == nil || !strings.Contains(err.Error(), "cannot reach the Multica server") {
		t.Fatalf("runDaemonRestart() = %v, want server-unreachable error", err)
	}
	select {
	case <-stopped:
		t.Fatal("restart asked the running daemon to shut down despite an unreachable server")
	default:
	}
}

// TestPrintDaemonStatusAlignsValuesWithProfileLabel guards the alignment fix:
// before, a "Daemon [profile]" label was wider than the other keys, so the
// Daemon row's value started further right than every subsequent row. The
// report now pads every key to the widest one, so the value column lines up.
func TestPrintDaemonStatusAlignsValuesWithProfileLabel(t *testing.T) {
	t.Parallel()

	health := map[string]any{
		"status":      "running",
		"pid":         float64(1234),
		"uptime":      "1h2m3s",
		"cli_version": "v9.9.9",
		"agents":      []any{"codex"},
		"workspaces":  []any{map[string]any{"id": "ws-1"}},
	}

	var out bytes.Buffer
	printDaemonStatusReport(&out, "Daemon [staging]", health)

	lines := strings.Split(strings.TrimRight(out.String(), "\n"), "\n")
	if len(lines) < 2 {
		t.Fatalf("expected multiple lines, got %q", out.String())
	}

	// Find the column where each row's value starts (first non-space after
	// the colon). Every row must share the same column.
	want := valueColumn(t, lines[0])
	for _, line := range lines[1:] {
		if got := valueColumn(t, line); got != want {
			t.Fatalf("value column drift: line %q starts at col %d, want %d (first line: %q)",
				line, got, want, lines[0])
		}
	}
}

func TestPrintDiskUsageOtherRootsHintSuggestsProfilesWithTasks(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	t.Setenv("MULTICA_WORKSPACES_ROOT", "")

	mkdirProfile(t, home, "empty")
	mkdirProfile(t, home, "one-task")
	mkdirProfile(t, home, "space profile")
	mkdirProfile(t, home, "two-tasks")

	writeDiskUsageTaskFile(t, home, "one-task", "ws1", "task1", "workdir/main.go")
	writeDiskUsageTaskFile(t, home, "space profile", "ws3", "task1", "workdir/main.go")
	writeDiskUsageTaskFile(t, home, "two-tasks", "ws2", "task1", "workdir/main.go")
	writeDiskUsageTaskFile(t, home, "two-tasks", "ws2", "task2", "workdir/main.go")

	var out bytes.Buffer
	printDiskUsageOtherRootsHint(&out, daemon.DiskUsageReport{
		WorkspacesRoot: filepath.Join(home, "multica_workspaces"),
	}, "", "", false)

	got := out.String()
	if !strings.Contains(got, "Other workspace roots contain run directories:") {
		t.Fatalf("hint output = %q, want profile suggestion header", got)
	}
	if !strings.Contains(got, "multica --profile two-tasks daemon disk-usage") {
		t.Fatalf("hint output = %q, want two-tasks profile command", got)
	}
	if !strings.Contains(got, "multica --profile one-task daemon disk-usage") {
		t.Fatalf("hint output = %q, want one-task profile command", got)
	}
	if !strings.Contains(got, "multica --profile 'space profile' daemon disk-usage") {
		t.Fatalf("hint output = %q, want shell-quoted profile command", got)
	}
	if !strings.Contains(got, "multica daemon disk-usage --all-profiles") {
		t.Fatalf("hint output = %q, want --all-profiles tip", got)
	}
	if strings.Contains(got, "(0 run") {
		t.Fatalf("hint output = %q, want empty profile omitted", got)
	}
	if strings.Index(got, "two-tasks") > strings.Index(got, "one-task") {
		t.Fatalf("hint output = %q, want larger profile first", got)
	}
}

// TestPrintDiskUsageOtherRootsHintFiresWhenCurrentRootNonEmpty is the core
// MUL-3404 behavior: the hint must surface other roots even when the scanned
// root already has tasks, otherwise the Desktop app's root stays hidden behind
// a non-empty default root.
func TestPrintDiskUsageOtherRootsHintFiresWhenCurrentRootNonEmpty(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	t.Setenv("MULTICA_WORKSPACES_ROOT", "")

	mkdirProfile(t, home, "desktop-host")
	writeDiskUsageTaskFile(t, home, "desktop-host", "ws1", "task1", "workdir/main.go")

	var out bytes.Buffer
	printDiskUsageOtherRootsHint(&out, daemon.DiskUsageReport{
		WorkspacesRoot: filepath.Join(home, "multica_workspaces"),
		TotalTaskCount: 7, // current root is NOT empty
	}, "", "", false)

	got := out.String()
	if !strings.Contains(got, "multica --profile desktop-host daemon disk-usage") {
		t.Fatalf("hint output = %q, want desktop-host suggestion even with a non-empty current root", got)
	}
}

func TestPrintDiskUsageOtherRootsHintSuggestsDefaultFromNamedProfile(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	t.Setenv("MULTICA_WORKSPACES_ROOT", "")

	writeDefaultDiskUsageTaskFile(t, home, "ws0", "task0", "workdir/main.go")

	var out bytes.Buffer
	printDiskUsageOtherRootsHint(&out, daemon.DiskUsageReport{
		WorkspacesRoot: filepath.Join(home, "multica_workspaces_named"),
	}, "named", "", false)

	got := out.String()
	if !strings.Contains(got, "multica daemon disk-usage  #") {
		t.Fatalf("hint output = %q, want default profile command", got)
	}
}

func TestPrintDiskUsageOtherRootsHintUsesProfileConfig(t *testing.T) {
	home := t.TempDir()
	customRoot := filepath.Join(t.TempDir(), "custom-profile-root")
	redirectTestHome(t, home)
	t.Setenv("MULTICA_WORKSPACES_ROOT", "")
	if err := cli.SaveCLIConfigForProfile(cli.CLIConfig{WorkspacesRoot: customRoot}, "custom"); err != nil {
		t.Fatalf("SaveCLIConfigForProfile: %v", err)
	}
	writeDiskUsageFile(t, filepath.Join(customRoot, "ws1", "task1", "workdir", "main.go"))

	var out bytes.Buffer
	printDiskUsageOtherRootsHint(&out, daemon.DiskUsageReport{
		WorkspacesRoot: filepath.Join(home, "multica_workspaces"),
	}, "", "", false)

	got := out.String()
	if !strings.Contains(got, customRoot) {
		t.Fatalf("hint output = %q, want configured root %q", got, customRoot)
	}
	if strings.Contains(got, filepath.Join(home, "multica_workspaces_custom")) {
		t.Fatalf("hint output = %q, must not suggest the profile's old default root", got)
	}
}

func TestPrintDiskUsageOtherRootsHintSkipsExplicitRootOverride(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	t.Setenv("MULTICA_WORKSPACES_ROOT", "")

	mkdirProfile(t, home, "has-task")
	writeDiskUsageTaskFile(t, home, "has-task", "ws1", "task1", "workdir/main.go")

	var out bytes.Buffer
	printDiskUsageOtherRootsHint(&out, daemon.DiskUsageReport{
		WorkspacesRoot: filepath.Join(home, "custom-root"),
	}, "", filepath.Join(home, "custom-root"), false)

	if got := out.String(); got != "" {
		t.Fatalf("hint output = %q, want no hint for explicit root override", got)
	}
}

func TestEnumerateDiskUsageRoots(t *testing.T) {
	home := t.TempDir()
	redirectTestHome(t, home)
	t.Setenv("MULTICA_WORKSPACES_ROOT", "")

	// A flat profile can still have disk usage even without config.json.
	// A profile with no workspaces root is skipped.
	mkdirProfile(t, home, "desktop-host")
	mkdirProfile(t, home, "never-ran")
	writeDiskUsageTaskFile(t, home, "desktop-host", "ws1", "task1", "workdir/main.go")
	writeDefaultDiskUsageTaskFile(t, home, "ws0", "task0", "workdir/main.go")

	roots, err := enumerateDiskUsageRoots()
	if err != nil {
		t.Fatalf("enumerateDiskUsageRoots: %v", err)
	}

	if len(roots) != 2 {
		t.Fatalf("roots = %+v, want default + desktop-host only", roots)
	}
	if roots[0].Profile != "" || roots[0].Root != filepath.Join(home, "multica_workspaces") {
		t.Fatalf("roots[0] = %+v, want default root first", roots[0])
	}
	if roots[1].Profile != "desktop-host" || roots[1].Root != filepath.Join(home, "multica_workspaces_desktop-host") {
		t.Fatalf("roots[1] = %+v, want desktop-host root", roots[1])
	}
}

func TestPrintAggregateDiskUsageShowsRootsAndGrandTotal(t *testing.T) {
	agg := daemon.AggregateDiskUsageReport{
		Roots: []daemon.RootDiskUsage{
			{Profile: "", Report: daemon.DiskUsageReport{
				WorkspacesRoot: "/home/u/multica_workspaces",
				Tasks:          []daemon.TaskDiskUsage{{WorkspaceShort: "ws0", TaskShort: "t0", SizeBytes: 100}},
				TotalTaskCount: 1,
				TotalSizeBytes: 100,
			}},
			{Profile: "desktop-host", Report: daemon.DiskUsageReport{
				WorkspacesRoot: "/home/u/multica_workspaces_desktop-host",
				Tasks:          []daemon.TaskDiskUsage{{WorkspaceShort: "ws1", TaskShort: "t1", SizeBytes: 900}},
				TotalTaskCount: 1,
				TotalSizeBytes: 900,
			}},
		},
		TotalTaskCount: 2,
		TotalSizeBytes: 1000,
	}

	var out bytes.Buffer
	printAggregateDiskUsage(&out, agg, false)
	got := out.String()

	if !strings.Contains(got, "Scanned 2 workspace root(s).") {
		t.Fatalf("output = %q, want scanned-roots header", got)
	}
	if !strings.Contains(got, "[default]") || !strings.Contains(got, "[desktop-host]") {
		t.Fatalf("output = %q, want per-root section labels", got)
	}
	if !strings.Contains(got, "/home/u/multica_workspaces_desktop-host") {
		t.Fatalf("output = %q, want desktop root path", got)
	}
	if !strings.Contains(got, "Grand total:") || !strings.Contains(got, "across 2 run(s) in 2 root(s)") {
		t.Fatalf("output = %q, want grand total line", got)
	}
}

func valueColumn(t *testing.T, line string) int {
	t.Helper()
	colon := strings.Index(line, ":")
	if colon < 0 {
		t.Fatalf("line missing colon: %q", line)
	}
	for i := colon + 1; i < len(line); i++ {
		if line[i] != ' ' {
			return i
		}
	}
	t.Fatalf("line missing value: %q", line)
	return 0
}

func mkdirProfile(t *testing.T, home, profile string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(home, ".multica", "profiles", profile), 0o755); err != nil {
		t.Fatal(err)
	}
}

func writeDiskUsageTaskFile(t *testing.T, home, profile, workspaceID, taskID, rel string) {
	t.Helper()
	path := filepath.Join(home, "multica_workspaces_"+profile, workspaceID, taskID, rel)
	writeDiskUsageFile(t, path)
}

func writeDefaultDiskUsageTaskFile(t *testing.T, home, workspaceID, taskID, rel string) {
	t.Helper()
	path := filepath.Join(home, "multica_workspaces", workspaceID, taskID, rel)
	writeDiskUsageFile(t, path)
}

func writeDiskUsageFile(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// TestVersionTemplateMatchesDaemonProbe pins a contract that spans two packages
// and would otherwise break in silence.
//
// The daemon's auto-reload check runs `<binary> --version` and parses the result
// back into a version string it compares against its own compile-time version
// (MUL-3269). That only works while cobra's version template keeps rendering
// "multica <version> ..." as its first line — a reasonable-looking edit here
// would leave the daemon reading a version that never matches, restarting on
// every check, and nothing else in the suite would notice.
func TestVersionTemplateMatchesDaemonProbe(t *testing.T) {
	tmpl, err := template.New("version").Parse(rootCmd.VersionTemplate())
	if err != nil {
		t.Fatalf("parse version template: %v", err)
	}
	var rendered bytes.Buffer
	if err := tmpl.Execute(&rendered, rootCmd); err != nil {
		t.Fatalf("render version template: %v", err)
	}

	if got := daemon.ParseSelfVersion(rendered.String()); got != version {
		t.Fatalf("daemon.ParseSelfVersion(%q) = %q, want the build version %q — "+
			"the --version template and the auto-reload probe have diverged",
			rendered.String(), got, version)
	}
}

// `daemon status` is allowed inside a task, but only against the daemon that
// hosts it. healthPortForProfile hashes whatever --profile it is handed, so a
// task must take the port the daemon injected instead of re-deriving one:
// re-deriving reports the default daemon when the task is actually hosted by a
// named-profile daemon, and lets a task probe an unrelated one on purpose.
func TestDaemonStatusHealthPortInTaskContext(t *testing.T) {
	const injectedPort = 19601

	t.Run("outside a task derives the port from the profile", func(t *testing.T) {
		t.Chdir(t.TempDir())
		clearDaemonTaskEnv(t)

		got, err := daemonStatusHealthPort(testCmd())
		if err != nil {
			t.Fatalf("daemonStatusHealthPort: %v", err)
		}
		if want := healthPortForProfile(""); got != want {
			t.Fatalf("health port = %d, want %d", got, want)
		}
	})

	t.Run("port-only host context derives the port from the profile", func(t *testing.T) {
		t.Chdir(t.TempDir())
		clearDaemonTaskEnv(t)
		t.Setenv("MULTICA_DAEMON_PORT", strconv.Itoa(injectedPort))

		cmd := &cobra.Command{}
		cmd.Flags().String("profile", "", "")
		if err := cmd.Flags().Set("profile", "staging"); err != nil {
			t.Fatalf("set profile flag: %v", err)
		}
		got, err := daemonStatusHealthPort(cmd)
		if err != nil {
			t.Fatalf("daemonStatusHealthPort: %v", err)
		}
		if want := healthPortForProfile("staging"); got != want {
			t.Fatalf("health port = %d, want profile-derived %d", got, want)
		}
		if got == injectedPort {
			t.Fatal("port-only host context used the stale injected port")
		}
	})

	t.Run("inside a task uses the injected port", func(t *testing.T) {
		t.Chdir(t.TempDir())
		clearDaemonTaskEnv(t)
		t.Setenv("MULTICA_TASK_ID", "task-test")
		t.Setenv("MULTICA_DAEMON_PORT", strconv.Itoa(injectedPort))

		got, err := daemonStatusHealthPort(testCmd())
		if err != nil {
			t.Fatalf("daemonStatusHealthPort: %v", err)
		}
		if got != injectedPort {
			t.Fatalf("health port = %d, want the injected %d", got, injectedPort)
		}
		if got == healthPortForProfile("") {
			t.Fatal("injected port collided with the profile-derived port; the test proves nothing")
		}
	})

	t.Run("inside a task rejects --profile", func(t *testing.T) {
		t.Chdir(t.TempDir())
		clearDaemonTaskEnv(t)
		t.Setenv("MULTICA_TASK_ID", "task-test")
		t.Setenv("MULTICA_DAEMON_PORT", strconv.Itoa(injectedPort))

		cmd := &cobra.Command{}
		cmd.Flags().String("profile", "", "")
		if err := cmd.Flags().Set("profile", "staging"); err != nil {
			t.Fatalf("set profile flag: %v", err)
		}
		_, err := daemonStatusHealthPort(cmd)
		if err == nil || !strings.Contains(err.Error(), "not available inside a daemon-managed task") {
			t.Fatalf("error = %v, want a --profile rejection", err)
		}
	})

	t.Run("inside a task fails closed on a missing or invalid port", func(t *testing.T) {
		for name, value := range map[string]string{"missing": "", "invalid": "not-a-port", "zero": "0"} {
			t.Run(name, func(t *testing.T) {
				t.Chdir(t.TempDir())
				clearDaemonTaskEnv(t)
				t.Setenv("MULTICA_TASK_ID", "task-test")
				t.Setenv("MULTICA_DAEMON_PORT", value)

				if _, err := daemonStatusHealthPort(testCmd()); err == nil {
					t.Fatalf("MULTICA_DAEMON_PORT=%q resolved a port, want fail closed", value)
				}
			})
		}
	})
}

// clearDaemonTaskEnv drops every daemon-injected marker so a subtest starts
// from a known context and can opt back in to exactly the ones it needs.
func clearDaemonTaskEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"MULTICA_AGENT_ID",
		"MULTICA_TASK_ID",
		"MULTICA_DAEMON_PORT",
		"MULTICA_TASK_CONFIG_ROOT",
		daemon.TaskWorkspacesRootEnv,
	} {
		t.Setenv(key, "")
	}
}

func TestPrintDaemonStatusShowsSkippedAgents(t *testing.T) {
	t.Parallel()

	health := map[string]any{
		"pid":        1234,
		"uptime":     "1m",
		"agents":     []any{"claude", "codex", "dsh", "pi"},
		"workspaces": []any{},
		"skipped_agents": map[string]any{
			"pi":     "version below minimum",
			"claude": "version probe timed out (limit 10s)",
			"dsh":    "exit status 1\nstdout: booting\r\nstderr: invalid profile at /tmp/DSH  workspace",
		},
	}
	var out bytes.Buffer
	printDaemonStatusReport(&out, "Daemon", health)
	got := out.String()
	want := "Skipped agents:  claude: version probe timed out (limit 10s); " +
		"dsh: exit status 1 stdout: booting stderr: invalid profile at /tmp/DSH  workspace; " +
		"pi: version below minimum\nWorkspaces:"
	if !strings.Contains(got, want) {
		t.Fatalf("daemon status output = %q, want it to contain %q", got, want)
	}
}

func TestPrintDaemonStatusRendersLargePIDPlainly(t *testing.T) {
	t.Parallel()

	// A pid arrives from the health response as a float64. Above 999999,
	// fmt's %v switches to exponent notation, so a long-running daemon used
	// to print "pid 1.531839e+06" — unreadable, and unsearchable in ps.
	// 1531839 is a real pid from a daemon that had been up for 31 hours.
	health := map[string]any{
		"status": "running",
		"pid":    float64(1531839),
		"uptime": "31h0m0s",
	}

	var out bytes.Buffer
	printDaemonStatusReport(&out, "Daemon", health)

	got := out.String()
	if !strings.Contains(got, "running (pid 1531839, uptime 31h0m0s)") {
		t.Fatalf("daemon status output = %q, want the pid printed as decimal digits", got)
	}
	if strings.Contains(got, "e+06") {
		t.Fatalf("daemon status output = %q, must not use exponent notation for the pid", got)
	}
}

func TestFormatHealthPID(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   any
		want string
	}{
		{"float64 below exponent threshold", float64(4242), "4242"},
		{"float64 at exponent threshold", float64(1000000), "1000000"},
		{"float64 well above threshold", float64(1531839), "1531839"},
		{"float32", float32(4242), "4242"},
		{"int", 4242, "4242"},
		{"int64", int64(4242), "4242"},
		{"string passthrough", "4242", "4242"},
		{"missing pid", nil, "?"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := formatHealthPID(tc.in); got != tc.want {
				t.Fatalf("formatHealthPID(%#v) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
