package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/testutil"
	"github.com/multica-ai/multica/server/pkg/agent"
	"github.com/spf13/cobra"
)

func TestMain(m *testing.M) {
	// A task shell exports the daemon's identity, and a warm pooled session
	// also exports MULTICA_TASK_ENV_FILE. main() re-applies that file before
	// every command, so a fixture token set by a test would be replaced by the
	// live task token. Strip both, plus every key the file can deliver.
	for _, key := range append([]string{
		"MULTICA_AGENT_ID",
		"MULTICA_TASK_ID",
		"MULTICA_TOKEN",
		"MULTICA_DAEMON_PORT",
		"MULTICA_WORKSPACE_ID",
		"MULTICA_SERVER_URL",
		"MULTICA_TASK_CONFIG_ROOT",
		"MULTICA_TASK_WORKSPACES_ROOT",
		"MULTICA_AGENT_NAME",
		agent.TaskEnvFileEnv,
		devEnvHomeEnv,
		devEnvNameEnv,
	}, agent.TaskEnvVolatileKeys...) {
		os.Unsetenv(key)
	}

	// Redirect both home environment variables to one scratch directory for the
	// whole binary. On Windows os.UserHomeDir reads USERPROFILE, not HOME, so a
	// test that redirects only HOME still resolves ~/.multica against the real
	// home — which is how a full-suite run wrote SaveCLIConfig fixtures over a
	// real default-profile config.json. Process-wide redirection isolates tests
	// that forget their own redirect on every platform; per-test t.Setenv
	// overrides still take precedence.
	scratchHome, err := testutil.IsolateUserHome("multica-cli-tests-home-")
	if err != nil {
		fmt.Fprintf(os.Stderr, "isolate cmd/multica test home: %v\n", err)
		os.Exit(1)
	}

	// The daemon-task marker lookup walks up from the working directory. Run
	// from a checkout inside an agent task workdir, the package directory sits
	// below that task's real marker, and every API, config and daemon path
	// refuses. Tests that need a marker create one and t.Chdir into it.
	testLaunchDir, err = os.Getwd()
	if err == nil {
		err = os.Chdir(scratchHome)
	}
	if err != nil {
		_ = os.RemoveAll(scratchHome)
		fmt.Fprintf(os.Stderr, "move cmd/multica tests into scratch home: %v\n", err)
		os.Exit(1)
	}

	// Stop and restart release the profile's launchd job whenever no daemon
	// answers, and the default profile's label is the developer's own
	// LaunchAgent. Tests that check the hook stub it themselves.
	preventSupervisorRestart = func(string) {}

	code := m.Run()
	// Windows cannot remove the current working directory.
	_ = os.Chdir(os.TempDir())
	_ = os.RemoveAll(scratchHome)
	os.Exit(code)
}

// testLaunchDir is the working directory the test binary started in, before
// TestMain moved it into the scratch home. A helper process whose parent set
// exec.Cmd.Dir reads its fixtures from there.
var testLaunchDir string

var redirectTestHome = testutil.RedirectUserHome

// testCmd returns a minimal cobra.Command with the --profile persistent flag
// registered, matching the rootCmd setup used in production.
func testCmd() *cobra.Command {
	cmd := &cobra.Command{}
	cmd.PersistentFlags().String("profile", "", "")
	return cmd
}

func TestResolveAppURL(t *testing.T) {
	cmd := testCmd()

	t.Run("prefers MULTICA_APP_URL", func(t *testing.T) {
		t.Setenv("MULTICA_APP_URL", "http://localhost:14000")
		t.Setenv("FRONTEND_ORIGIN", "http://localhost:13000")

		if got := resolveAppURL(cmd); got != "http://localhost:14000" {
			t.Fatalf("resolveAppURL() = %q, want %q", got, "http://localhost:14000")
		}
	})

	t.Run("falls back to FRONTEND_ORIGIN", func(t *testing.T) {
		t.Setenv("MULTICA_APP_URL", "")
		t.Setenv("FRONTEND_ORIGIN", "http://localhost:13026")

		if got := resolveAppURL(cmd); got != "http://localhost:13026" {
			t.Fatalf("resolveAppURL() = %q, want %q", got, "http://localhost:13026")
		}
	})
}

func TestResolveCallbackBinding(t *testing.T) {
	// Fake outbound detector: pretends the CLI has a fixed LAN IP regardless
	// of which server it dials.
	fixed := func(ip string) func(string) net.IP {
		return func(string) net.IP { return net.ParseIP(ip).To4() }
	}
	failing := func(string) net.IP { return nil }

	type bindingCase struct {
		name         string
		flagHost     string
		serverURL    string
		appURL       string
		remoteSSH    bool
		allowPrivate bool
		detect       func(string) net.IP
		wantCallback string
		wantBind     string
		wantError    bool
	}
	cases := []bindingCase{
		{
			name:         "IPv6 app URL uses a supported loopback callback",
			appURL:       "http://[fd00::1]:3000",
			detect:       failing,
			wantCallback: "localhost",
			wantBind:     "127.0.0.1",
		},

		{
			name:         "public app URL stays on loopback",
			appURL:       "https://multica.ai",
			serverURL:    "https://api.multica.ai",
			detect:       failing,
			wantCallback: "localhost",
			wantBind:     "127.0.0.1",
		},
		{
			name:         "localhost app URL stays on loopback",
			appURL:       "http://localhost:3000",
			serverURL:    "http://localhost:8080",
			detect:       failing,
			wantCallback: "localhost",
			wantBind:     "127.0.0.1",
		},
		{
			name:         "same-machine self-host uses loopback (CLI IP matches app IP)",
			appURL:       "http://192.168.0.28:3000",
			serverURL:    "http://192.168.0.28:8080",
			detect:       fixed("192.168.0.28"),
			wantCallback: "localhost",
			wantBind:     "127.0.0.1",
		},
		{
			name:         "SSH session on the server box stays on loopback when the server rejects LAN callbacks",
			appURL:       "http://192.168.0.10:3000",
			serverURL:    "http://192.168.0.10:3000",
			remoteSSH:    true,
			detect:       fixed("192.168.0.10"),
			wantCallback: "localhost",
			wantBind:     "127.0.0.1",
		},
		{
			name:         "same machine outside SSH stays on loopback when the server allows LAN callbacks",
			appURL:       "http://192.168.0.10:3000",
			serverURL:    "http://192.168.0.10:3000",
			allowPrivate: true,
			detect:       fixed("192.168.0.10"),
			wantCallback: "localhost",
			wantBind:     "127.0.0.1",
		},
		{
			name:         "SSH session on the server box points callback at the server's LAN IP",
			appURL:       "http://192.168.0.10:3000",
			serverURL:    "http://192.168.0.10:3000",
			remoteSSH:    true,
			allowPrivate: true,
			detect:       fixed("192.168.0.10"),
			wantCallback: "192.168.0.10",
			wantBind:     "0.0.0.0",
		},
		{
			name:         "SSH session on a different LAN box still uses that box's IP",
			appURL:       "http://192.168.0.10:3000",
			serverURL:    "http://192.168.0.10:3000",
			remoteSSH:    true,
			detect:       fixed("192.168.0.47"),
			wantCallback: "192.168.0.47",
			wantBind:     "0.0.0.0",
		},
		{
			name:         "SSH session with a public app URL stays on loopback (tunnel hint)",
			appURL:       "https://multica.ai",
			serverURL:    "https://api.multica.ai",
			remoteSSH:    true,
			detect:       failing,
			wantCallback: "localhost",
			wantBind:     "127.0.0.1",
		},
		{
			name:         "--callback-host flag wins over the SSH rule",
			flagHost:     "127.0.0.1",
			appURL:       "http://192.168.0.10:3000",
			serverURL:    "http://192.168.0.10:3000",
			remoteSSH:    true,
			detect:       fixed("192.168.0.10"),
			wantCallback: "127.0.0.1",
			wantBind:     "0.0.0.0",
		},
		{
			name:         "cross-machine self-host points callback at CLI's LAN IP",
			appURL:       "http://192.168.0.28:3000",
			serverURL:    "http://192.168.0.28:8080",
			detect:       fixed("192.168.0.47"),
			wantCallback: "192.168.0.47",
			wantBind:     "0.0.0.0",
		},
		{
			name:         "outbound detection failure falls back to app IP",
			appURL:       "http://192.168.0.28:3000",
			serverURL:    "http://192.168.0.28:8080",
			detect:       failing,
			wantCallback: "192.168.0.28",
			wantBind:     "0.0.0.0",
		},
		{
			name:         "--callback-host flag overrides everything",
			flagHost:     "10.0.0.5",
			appURL:       "https://multica.ai",
			serverURL:    "https://api.multica.ai",
			detect:       fixed("10.0.0.5"),
			wantCallback: "10.0.0.5",
			wantBind:     "0.0.0.0",
		},
	}

	for _, host := range []string{"198.18.0.1", "8.8.8.8", "100.64.0.1", "169.254.1.1", "::1", "fd00::1", "::ffff:192.168.0.1", "cli.internal.example", "localhost:1234", "127.0.0.1@evil.example"} {
		cases = append(cases, bindingCase{name: "unsupported explicit host " + host, flagHost: host, wantError: true})
	}
	for _, ip := range []string{"198.18.0.1", "8.8.8.8", "100.64.0.1", "169.254.1.1"} {
		cases = append(cases, bindingCase{name: "unsupported outbound IP " + ip, appURL: "http://192.168.0.28:3000", detect: fixed(ip), wantError: true})
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			gotCallback, gotBind, err := resolveCallbackBinding(tc.flagHost, tc.serverURL, tc.appURL, tc.remoteSSH, func(string) bool { return tc.allowPrivate }, tc.detect)
			if tc.wantError {
				if err == nil || !strings.Contains(err.Error(), "--callback-host") {
					t.Fatalf("expected actionable callback error, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if gotCallback != tc.wantCallback {
				t.Errorf("callback host = %q, want %q", gotCallback, tc.wantCallback)
			}
			if gotBind != tc.wantBind {
				t.Errorf("bind addr = %q, want %q", gotBind, tc.wantBind)
			}
		})
	}
}

func TestServerAllowsPrivateCallback(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		want   bool
	}{
		{"enabled", http.StatusOK, `{"allow_private_cli_callback":true}`, true},
		{"omitted when disabled or unsupported", http.StatusOK, `{}`, false},
		{"lookup failed", http.StatusInternalServerError, `{"allow_private_cli_callback":true}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/config" {
					http.NotFound(w, r)
					return
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			if got := serverAllowsPrivateCallback(srv.URL); got != tc.want {
				t.Fatalf("serverAllowsPrivateCallback() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestBrowserLoginInstructionsSSHRemoteHint(t *testing.T) {
	const loginURL = "https://multica.ai/login?cli_callback=http%3A%2F%2Flocalhost%3A43689%2Fcallback"

	got := browserLoginInstructions(loginURL, "localhost", 43689, true)
	if !strings.Contains(got, "ssh -L 43689:127.0.0.1:43689 <user>@<remote-host>") {
		t.Fatalf("remote SSH instructions missing tunnel command:\n%s", got)
	}
	if !strings.Contains(got, loginURL) {
		t.Fatalf("instructions missing login URL:\n%s", got)
	}

	got = browserLoginInstructions(loginURL, "localhost", 43689, false)
	if strings.Contains(got, "ssh -L") {
		t.Fatalf("local instructions should not include SSH tunnel command:\n%s", got)
	}

	got = browserLoginInstructions(loginURL, "192.168.1.25", 43689, true)
	if strings.Contains(got, "ssh -L") {
		t.Fatalf("non-loopback callback should not include SSH tunnel command:\n%s", got)
	}
}

func TestBrowserLoginInstructionsLANCallbackHint(t *testing.T) {
	const loginURL = "https://multica.ai/login"

	got := browserLoginInstructions(loginURL, "192.168.1.25", 43689, false)
	for _, want := range []string{"192.168.1.25", "ALLOW_PRIVATE_CLI_CALLBACK=true", "cannot reach that address", "--callback-host 127.0.0.1", "multica login --token"} {
		if !strings.Contains(got, want) {
			t.Fatalf("LAN callback instructions missing %q:\n%s", want, got)
		}
	}

	for _, host := range []string{"localhost", "127.0.0.1"} {
		if got := browserLoginInstructions(loginURL, host, 43689, false); strings.Contains(got, "ALLOW_PRIVATE_CLI_CALLBACK") {
			t.Fatalf("loopback callback %q should not include the LAN hint:\n%s", host, got)
		}
	}
}

func TestCallbackHostFlagValueReadsParentSetupFlag(t *testing.T) {
	var got string
	setup := &cobra.Command{Use: "setup"}
	setup.Flags().String(callbackHostFlag, "", "")
	cloud := &cobra.Command{
		Use: "cloud",
		Run: func(cmd *cobra.Command, args []string) {
			got = callbackHostFlagValue(cmd)
		},
	}
	cloud.Flags().String(callbackHostFlag, "", "")
	setup.AddCommand(cloud)
	setup.SetArgs([]string{"--callback-host", "10.0.0.5", "cloud"})

	if err := setup.Execute(); err != nil {
		t.Fatalf("execute setup cloud: %v", err)
	}
	if got != "10.0.0.5" {
		t.Fatalf("callback host = %q, want parent flag value", got)
	}
}

// TestLoginTokenFlagWiring asserts the production loginCmd flag is registered
// the way #1994 needs it to be: a String flag (not Bool) with a NoOptDefVal
// so `--token` (no value) keeps its legacy prompt-mode behavior. This is the
// load-bearing regression guard — without these asserts a future change that
// reverts the flag to Bool could pass while a synthetic stand-in test happily
// keeps testing string-flag parsing.
func TestLoginTokenFlagWiring(t *testing.T) {
	tokenFlag := loginCmd.Flags().Lookup("token")
	if tokenFlag == nil {
		t.Fatal("loginCmd is missing the --token flag")
	}
	if got := tokenFlag.Value.Type(); got != "string" {
		t.Fatalf("loginCmd --token type = %q, want %q (regressed to bool?)", got, "string")
	}
	if tokenFlag.NoOptDefVal != tokenPromptSentinel {
		t.Fatalf("loginCmd --token NoOptDefVal = %q, want %q (legacy `multica login --token` prompt mode would break)", tokenFlag.NoOptDefVal, tokenPromptSentinel)
	}
}

// TestLoginTokenHelpOutputRendersCleanly renders loginCmd's flag help through
// the same pflag path `multica login -h` uses (FlagUsagesWrapped) and locks the
// user-visible help contract that regressed. The original bug had two causes,
// both invisible to the flag-wiring/parsing tests above:
//   - The NoOptDefVal sentinel was "\x00prompt". pflag renders NoOptDefVal
//     verbatim into the flag column AND uses "\x00" as its own column-alignment
//     marker, so the split-at-first-NUL logic mispadded the line and printed a
//     raw NUL to the terminal.
//   - The usage string wrapped the PAT example in backticks, so pflag's
//     UnquoteUsage hijacked it as the flag's value placeholder and stripped a
//     backtick pair from the description.
//
// A comment can't prevent either from recurring; only rendering the real output
// and asserting on it can. This is the regression guard for that output.
func TestLoginTokenHelpOutputRendersCleanly(t *testing.T) {
	help := loginCmd.Flags().FlagUsages()

	// No control byte may reach the terminal. pflag emits only spaces and
	// newlines for layout, so any other sub-0x20 rune (notably the NUL the old
	// "\x00prompt" sentinel leaked) means the help rendering is corrupted.
	for _, r := range help {
		if r < 0x20 && r != '\n' && r != '\t' {
			t.Fatalf("login help contains control byte %#x; rendered flag usage:\n%q", r, help)
		}
	}

	// The --token line must show the standard optional-value form. This single
	// assertion pins both root causes: the placeholder is `string` (backticks
	// removed, so UnquoteUsage no longer hijacks the PAT example) and the
	// optional value is the printable `prompt` (no NUL-prefixed sentinel).
	if want := `--token string[="prompt"]`; !strings.Contains(help, want) {
		t.Fatalf("login help missing %q; rendered flag usage:\n%q", want, help)
	}

	// The description must survive intact — a swallowed backtick pair used to
	// truncate it, so assert the tail of the sentence is still present.
	if want := "to be prompted interactively."; !strings.Contains(help, want) {
		t.Fatalf("login help missing description tail %q; rendered flag usage:\n%q", want, help)
	}
}

// TestLoginTokenFlagParsing exercises every documented invocation form
// against a cobra command wired up exactly the same way as the production
// loginCmd, then runs runAuthLogin's flag-resolution logic to confirm the
// right downstream branch is taken: `--token mul_xxx` and `--token=mul_xxx`
// both consume the value (the bug from #1994), `--token` alone falls
// through to the prompt sentinel (preserves the legacy headless form), and
// no flag at all leaves the browser flow untouched.
func TestLoginTokenFlagParsing(t *testing.T) {
	type want struct {
		changed         bool
		resolvedToken   string // empty == "fall through to prompt"
		expectsPrompted bool
	}

	cases := []struct {
		name string
		argv []string
		want want
	}{
		{
			name: "space-separated value (the form from #1994)",
			argv: []string{"--token", "mul_xxx"},
			want: want{changed: true, resolvedToken: "mul_xxx"},
		},
		{
			name: "equals-separated value",
			argv: []string{"--token=mul_yyy"},
			want: want{changed: true, resolvedToken: "mul_yyy"},
		},
		{
			name: "no value falls through to prompt (legacy CLI_INSTALL.md form)",
			argv: []string{"--token"},
			want: want{changed: true, expectsPrompted: true},
		},
		{
			name: "explicit empty value also falls through to prompt",
			argv: []string{"--token="},
			want: want{changed: true, expectsPrompted: true},
		},
		{
			name: "no flag at all → browser flow",
			argv: []string{},
			want: want{changed: false},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			cmd := &cobra.Command{Use: "login"}
			// Mirror loginCmd's exact flag wiring. If init() in cmd_login.go
			// regresses, TestLoginTokenFlagWiring catches that; here we test
			// the parsing behavior given the documented wiring.
			cmd.Flags().String("token", "", "")
			cmd.Flags().Lookup("token").NoOptDefVal = tokenPromptSentinel

			if err := cmd.ParseFlags(tc.argv); err != nil {
				t.Fatalf("ParseFlags(%v) error: %v", tc.argv, err)
			}
			if cmd.Flags().Changed("token") != tc.want.changed {
				t.Fatalf("Changed(token) = %v, want %v for argv=%v", cmd.Flags().Changed("token"), tc.want.changed, tc.argv)
			}
			if !tc.want.changed {
				return
			}

			// Replay runAuthLogin's resolution logic so the test fails if
			// either the flag wiring OR the space-form recovery breaks.
			tokenFlag, _ := cmd.Flags().GetString("token")
			positional := cmd.Flags().Args()
			if tokenFlag == tokenPromptSentinel && len(positional) == 1 {
				tokenFlag = positional[0]
			}

			if tc.want.expectsPrompted {
				if tokenFlag != tokenPromptSentinel && tokenFlag != "" {
					t.Fatalf("expected prompt fall-through, got resolved token %q", tokenFlag)
				}
			} else {
				if tokenFlag != tc.want.resolvedToken {
					t.Fatalf("resolved token = %q, want %q", tokenFlag, tc.want.resolvedToken)
				}
			}
		})
	}
}

func TestRunAuthStatusTaskContextDoesNotPrintCredential(t *testing.T) {
	const fakeTaskToken = "mat_task_status_sentinel"
	redirectTestHome(t, t.TempDir())
	t.Setenv("MULTICA_AGENT_ID", "agent-test")
	t.Setenv("MULTICA_TASK_ID", "task-test")
	t.Setenv("MULTICA_TOKEN", fakeTaskToken)
	t.Setenv("MULTICA_TASK_CONFIG_ROOT", filepath.Join(t.TempDir(), "task-multica"))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/me" {
			http.NotFound(w, r)
			return
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+fakeTaskToken {
			t.Errorf("Authorization = %q, want fake task token", got)
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"name": "Task Agent", "email": "task@example.test"})
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)

	stderr := captureStderr(t)
	if err := runAuthStatus(testCmd(), nil); err != nil {
		stderr.restore()
		t.Fatalf("runAuthStatus: %v", err)
	}
	out := stderr.read()
	for _, forbidden := range []string{fakeTaskToken, fakeTaskToken[:12], "Token:"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("auth status exposed credential material %q:\n%s", forbidden, out)
		}
	}
	for _, want := range []string{"Server:", "Task Agent", "task@example.test"} {
		if !strings.Contains(out, want) {
			t.Fatalf("auth status output missing %q:\n%s", want, out)
		}
	}
}

func TestRunAuthStatusReportsServerVersion(t *testing.T) {
	previous := cli.ClientVersion
	cli.ClientVersion = "0.14.1"
	t.Cleanup(func() { cli.ClientVersion = previous })

	cases := []struct {
		name          string
		serverVersion string
		wantServer    string
		wantWarning   bool
	}{
		{"older server warns", "v0.6.3", "(v0.6.3)", true},
		{"same version stays quiet", "v0.14.1", "(v0.14.1)", false},
		{"server without a version stays quiet", "", "", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			redirectTestHome(t, t.TempDir())
			t.Chdir(t.TempDir())
			clearDaemonTaskEnv(t)
			t.Setenv("MULTICA_TOKEN", "mul_status_test_token")

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/me":
					_ = json.NewEncoder(w).Encode(map[string]string{"name": "Human", "email": "human@example.test"})
				case "/api/config":
					config := map[string]any{}
					if tc.serverVersion != "" {
						config["server_version"] = tc.serverVersion
					}
					_ = json.NewEncoder(w).Encode(config)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			t.Setenv("MULTICA_SERVER_URL", srv.URL)

			stderr := captureStderr(t)
			if err := runAuthStatus(testCmd(), nil); err != nil {
				stderr.restore()
				t.Fatalf("runAuthStatus: %v", err)
			}
			out := stderr.read()
			if !strings.Contains(out, "Human") {
				t.Fatalf("auth status lost the user line:\n%s", out)
			}
			if tc.wantServer != "" && !strings.Contains(out, "Server:  "+srv.URL+" "+tc.wantServer) {
				t.Fatalf("auth status should show the server version %s:\n%s", tc.wantServer, out)
			}
			if tc.wantServer == "" && !strings.Contains(out, "Server:  "+srv.URL+"\n") {
				t.Fatalf("auth status should show the bare server URL:\n%s", out)
			}
			if got := strings.Contains(out, "Warning:"); got != tc.wantWarning {
				t.Fatalf("warning shown = %v, want %v:\n%s", got, tc.wantWarning, out)
			}
		})
	}
}

func TestRunAuthStatusDoesNotWaitOnAHangingVersionLookup(t *testing.T) {
	previous := authStatusVersionTimeout
	authStatusVersionTimeout = 50 * time.Millisecond
	t.Cleanup(func() { authStatusVersionTimeout = previous })

	redirectTestHome(t, t.TempDir())
	t.Chdir(t.TempDir())
	clearDaemonTaskEnv(t)
	t.Setenv("MULTICA_TOKEN", "mul_status_test_token")

	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/me":
			_ = json.NewEncoder(w).Encode(map[string]string{"name": "Human", "email": "human@example.test"})
		case "/api/config":
			select {
			case <-release:
			case <-r.Context().Done():
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer close(release)
	t.Setenv("MULTICA_SERVER_URL", srv.URL)

	stderr := captureStderr(t)
	done := make(chan error, 1)
	go func() { done <- runAuthStatus(testCmd(), nil) }()
	select {
	case err := <-done:
		out := stderr.read()
		if err != nil {
			t.Fatalf("runAuthStatus: %v", err)
		}
		if !strings.Contains(out, "Server:  "+srv.URL+"\nUser:    Human (human@example.test)\n") {
			t.Fatalf("auth status should fall back to the bare server URL:\n%s", out)
		}
	case <-time.After(3 * time.Second):
		stderr.restore()
		t.Fatal("auth status waited on the hanging /api/config lookup")
	}
}

func TestRunAuthStatusTaskContextRequiresTaskToken(t *testing.T) {
	ownerHome := t.TempDir()
	redirectTestHome(t, ownerHome)
	t.Setenv("MULTICA_AGENT_ID", "agent-test")
	t.Setenv("MULTICA_TASK_ID", "task-test")
	t.Setenv("MULTICA_TASK_CONFIG_ROOT", filepath.Join(t.TempDir(), "task-multica"))

	ownerPath := filepath.Join(ownerHome, ".multica", "config.json")
	if err := os.MkdirAll(filepath.Dir(ownerPath), 0o755); err != nil {
		t.Fatal(err)
	}
	ownerBytes := []byte("{\n  \"server_url\": \"https://owner.invalid\",\n  \"token\": \"mul_owner_sentinel\"\n}\n")
	if err := os.WriteFile(ownerPath, ownerBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	requestCount := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requestCount++
		_ = json.NewEncoder(w).Encode(map[string]string{"name": "Unexpected", "email": "unexpected@example.test"})
	}))
	defer srv.Close()
	t.Setenv("MULTICA_SERVER_URL", srv.URL)

	for _, tc := range []struct {
		name  string
		token string
	}{
		{name: "missing token", token: ""},
		{name: "human token", token: "mul_owner_sentinel"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("MULTICA_TOKEN", tc.token)
			requestCount = 0
			stderr := captureStderr(t)
			err := runAuthStatus(testCmd(), nil)
			stderr.restore()
			out := stderr.read()
			if err == nil || !strings.Contains(err.Error(), "task-scoped mat_ token") {
				t.Fatalf("runAuthStatus error = %v, want task token requirement", err)
			}
			if wantHint := tc.token != ""; strings.Contains(err.Error(), "--preserve-env=MULTICA_TOKEN") != wantHint {
				t.Fatalf("runAuthStatus error = %v, want secrets manager hint = %v", err, wantHint)
			}
			if tc.token != "" && strings.Contains(err.Error(), tc.token) {
				t.Fatalf("runAuthStatus error leaked the token: %v", err)
			}
			if requestCount != 0 {
				t.Fatalf("auth status made %d request(s) without a task token", requestCount)
			}
			for _, forbidden := range []string{tc.token, "Token:"} {
				if forbidden != "" && strings.Contains(out, forbidden) {
					t.Fatalf("auth status exposed credential material %q: %s", forbidden, out)
				}
			}
		})
	}

	after, err := os.ReadFile(ownerPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(ownerBytes) {
		t.Fatalf("owner config content changed: got %q", after)
	}
}

func TestHumanAuthCommandsFailClosedInTaskContext(t *testing.T) {
	ownerHome := t.TempDir()
	redirectTestHome(t, ownerHome)
	t.Setenv("MULTICA_AGENT_ID", "agent-test")
	t.Setenv("MULTICA_TASK_ID", "task-test")
	t.Setenv("MULTICA_TOKEN", "mat_task_sentinel")
	t.Setenv("MULTICA_SERVER_URL", "https://task.invalid")
	t.Setenv("MULTICA_TASK_CONFIG_ROOT", filepath.Join(t.TempDir(), "task-multica"))

	ownerPath := filepath.Join(ownerHome, ".multica", "config.json")
	if err := os.MkdirAll(filepath.Dir(ownerPath), 0o755); err != nil {
		t.Fatal(err)
	}
	ownerBytes := []byte("{\n  \"server_url\": \"https://owner.invalid\",\n  \"token\": \"mul_owner_sentinel\"\n}\n")
	if err := os.WriteFile(ownerPath, ownerBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	loginCmd := testCmd()
	loginCmd.Flags().String("token", "mul_fake_login", "")
	_ = loginCmd.Flags().Set("token", "mul_fake_login")
	for name, run := range map[string]func() error{
		"login":  func() error { return runAuthLogin(loginCmd, nil) },
		"logout": func() error { return runAuthLogout(testCmd(), nil) },
	} {
		err := run()
		if err == nil || !strings.Contains(err.Error(), "not available inside a daemon-managed task") {
			t.Fatalf("%s error = %v, want task-context guard", name, err)
		}
	}
	after, err := os.ReadFile(ownerPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(ownerBytes) {
		t.Fatalf("owner config content changed: got %q", after)
	}
}

func TestNormalizeAPIBaseURL(t *testing.T) {
	t.Run("converts websocket base URL", func(t *testing.T) {
		if got := normalizeAPIBaseURL("ws://localhost:18106/ws"); got != "http://localhost:18106" {
			t.Fatalf("normalizeAPIBaseURL() = %q, want %q", got, "http://localhost:18106")
		}
	})

	t.Run("keeps http base URL", func(t *testing.T) {
		if got := normalizeAPIBaseURL("http://localhost:8080"); got != "http://localhost:8080" {
			t.Fatalf("normalizeAPIBaseURL() = %q, want %q", got, "http://localhost:8080")
		}
	})

	t.Run("falls back to raw value for invalid URL", func(t *testing.T) {
		if got := normalizeAPIBaseURL("://bad-url"); got != "://bad-url" {
			t.Fatalf("normalizeAPIBaseURL() = %q, want %q", got, "://bad-url")
		}
	})
}

// TestValidateLoginTokenPrefix pins the accepted PAT prefix set for
// `multica login --token`: only user PATs (`mul_`).
func TestValidateLoginTokenPrefix(t *testing.T) {
	cases := []struct {
		name    string
		token   string
		wantErr bool
	}{
		{name: "mul_ PAT", token: "mul_abc123", wantErr: false},
		{name: "retired cloud node prefix mcn_", token: "mcn_abc123", wantErr: true},
		{name: "empty token", token: "", wantErr: true},
		{name: "no prefix", token: "abc123", wantErr: true},
		{name: "wrong prefix mdt_", token: "mdt_abc123", wantErr: true},
		{name: "wrong prefix mat_", token: "mat_abc123", wantErr: true},
		{name: "case-sensitive: MUL_ rejected", token: "MUL_abc123", wantErr: true},
		{name: "leading whitespace not allowed (callers TrimSpace first)", token: " mul_abc", wantErr: true},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			err := validateLoginTokenPrefix(tc.token)
			if tc.wantErr && err == nil {
				t.Fatalf("validateLoginTokenPrefix(%q) = nil, want error", tc.token)
			}
			if !tc.wantErr && err != nil {
				t.Fatalf("validateLoginTokenPrefix(%q) = %v, want nil", tc.token, err)
			}
		})
	}

	// The error string is user-facing; make sure it lists every accepted
	// prefix so users hitting it can self-serve. Hardcoding the exact
	// prefixes here is deliberate — if someone adds a new prefix to
	// loginTokenPrefixes they should also update the docs / this test.
	err := validateLoginTokenPrefix("nope_xxx")
	if err == nil {
		t.Fatal("expected error for unknown prefix")
	}
	for _, p := range []string{"mul_"} {
		if !strings.Contains(err.Error(), p) {
			t.Errorf("error %q does not mention prefix %q", err.Error(), p)
		}
	}
}

func TestRunAuthStatusDistinguishesVerificationFailure(t *testing.T) {
	t.Setenv("LC_ALL", "C")
	t.Setenv("MULTICA_DEBUG", "")

	debugOption := rootCmd.PersistentFlags().Lookup("debug")
	originalDebug, originalDebugChanged := debugFlag, debugOption.Changed
	t.Cleanup(func() {
		rootCmd.SetArgs(nil)
		debugFlag, debugOption.Changed = originalDebug, originalDebugChanged
	})

	for _, tc := range []struct {
		name    string
		status  int
		message string
		relogin bool
		task    bool
		debug   bool
	}{
		{"unauthorized", http.StatusUnauthorized, "Token is invalid or expired", true, false, false},
		{"task unauthorized", http.StatusUnauthorized, "This task token was rejected", false, true, false},
		{"unavailable", http.StatusServiceUnavailable, "Could not verify the token", false, false, false},
		{"unavailable with debug", http.StatusServiceUnavailable, "Could not verify the token", false, false, true},
		{"task unauthorized with debug", http.StatusUnauthorized, "This task token was rejected", false, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			token := "mul_test_auth_status"
			if tc.task {
				token = "mat_test_auth_status"
				t.Setenv("MULTICA_AGENT_ID", "agent-test")
				t.Setenv("MULTICA_TASK_ID", "task-test")
				t.Setenv("MULTICA_TASK_CONFIG_ROOT", filepath.Join(t.TempDir(), "task-multica"))
			}
			t.Setenv("MULTICA_TOKEN", token)
			const responseBody = "test verification failure"
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/api/me" {
					t.Errorf("unexpected request path %q", r.URL.Path)
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, responseBody)
			}))
			defer srv.Close()
			t.Setenv("MULTICA_SERVER_URL", srv.URL)
			stderr := captureStderr(t)
			defer stderr.restore()
			args := []string{"auth", "status"}
			debugFlag = false
			if tc.debug {
				args = append(args, "--debug")
			}
			rootCmd.SetArgs(args)
			if err := rootCmd.Execute(); err != nil {
				t.Fatal(err)
			}
			out := stderr.read()
			if !strings.Contains(out, tc.message) || strings.Contains(out, "multica login") != tc.relogin || strings.Contains(out, token) {
				t.Fatalf("unexpected auth status output: %q", out)
			}
			if tc.debug {
				detail := fmt.Sprintf("[debug] http: GET /api/me status=%d body=%s", tc.status, responseBody)
				if !strings.Contains(out, detail) {
					t.Fatalf("expected %q in auth status output: %q", detail, out)
				}
			} else if strings.Contains(out, "[debug]") || strings.Contains(out, responseBody) {
				t.Fatalf("unexpected debug details in auth status output: %q", out)
			}
		})
	}
}

func TestAuthStatusJSON(t *testing.T) {
	debugOption := rootCmd.PersistentFlags().Lookup("debug")
	originalDebug, originalDebugChanged := debugFlag, debugOption.Changed
	t.Cleanup(func() {
		debugFlag, debugOption.Changed = originalDebug, originalDebugChanged
	})
	const userID = "00000000-0000-4000-8000-000000000234"
	for _, tc := range []struct {
		name, tokenState, verificationError, body                   string
		status                                                      int
		task, noServer, noToken, disconnect, noTaskRoot, wrongScope bool
	}{
		{name: "ordinary profile", tokenState: "verified", status: http.StatusOK},
		{name: "managed task", tokenState: "verified", status: http.StatusOK, task: true},
		{name: "rejected", tokenState: "rejected", verificationError: "auth_required", status: http.StatusUnauthorized},
		{name: "managed task rejected", tokenState: "rejected", verificationError: "task_token_rejected", status: http.StatusUnauthorized, task: true},
		{name: "forbidden", tokenState: "unverified", verificationError: "forbidden", status: http.StatusForbidden},
		{name: "incomplete identity", tokenState: "unverified", verificationError: "invalid_response", status: http.StatusOK, body: `{"name":"test user"}`},
		{name: "null identity", tokenState: "unverified", verificationError: "invalid_response", status: http.StatusOK, body: "null"},
		{name: "server error", tokenState: "unverified", verificationError: "server_error", status: http.StatusServiceUnavailable},
		{name: "unreachable", tokenState: "unverified", verificationError: "network_refused", disconnect: true},
		{name: "missing server", tokenState: "unverified", verificationError: "server_unconfigured", noServer: true},
		{name: "missing token", tokenState: "missing", noToken: true},
		{name: "managed task missing token", tokenState: "missing", task: true, noToken: true},
		{name: "managed task missing config", tokenState: "unverified", verificationError: "task_config_unavailable", task: true, noTaskRoot: true},
		{name: "managed task with a personal token", tokenState: "invalid_scope", task: true, wrongScope: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const secret = "secret-token-material"
			const workspace = "00000000-0000-4000-8000-000000000123"
			token := "mul_" + secret
			if tc.task {
				if !tc.wrongScope {
					token = "mat_" + secret
				}
				t.Setenv("MULTICA_TASK_ID", "test-task-id")
				if !tc.noTaskRoot {
					t.Setenv("MULTICA_TASK_CONFIG_ROOT", t.TempDir())
				}
			}
			if tc.noToken {
				token = ""
			}
			t.Setenv("MULTICA_TOKEN", token)
			t.Setenv("MULTICA_WORKSPACE_ID", workspace)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if tc.noToken || tc.noTaskRoot || tc.wrongScope || r.URL.Path != "/api/me" || r.Header.Get("Authorization") != "Bearer "+token {
					t.Errorf("unexpected status request: %s %s", r.Method, r.URL.Path)
				}
				w.WriteHeader(tc.status)
				if tc.body != "" {
					fmt.Fprint(w, tc.body)
				} else if tc.status == http.StatusOK {
					fmt.Fprintf(w, `{"id":%q,"name":"test user","email":"private@example.test"}`, userID)
				} else {
					fmt.Fprint(w, "private server body")
				}
			}))
			defer srv.Close()
			if tc.disconnect {
				srv.Close()
			}
			origin := srv.URL
			if tc.noServer {
				origin = ""
			}
			t.Setenv("MULTICA_SERVER_URL", origin)

			stderr := captureStderr(t)
			defer stderr.restore()
			var out bytes.Buffer
			rootCmd.SetArgs([]string{"auth", "status", "--json", "--debug", "--profile", "bridge-diagnostics"})
			rootCmd.SetOut(&out)
			t.Cleanup(func() {
				rootCmd.SetArgs(nil)
				rootCmd.SetOut(nil)
				rootCmd.PersistentFlags().Set("profile", "")
				rootCmd.PersistentFlags().Lookup("profile").Changed = false
				if flag := authStatusCmd.Flags().Lookup("json"); flag != nil {
					_ = authStatusCmd.Flags().Set("json", "false")
					flag.Changed = false
				}
			})
			if err := rootCmd.Execute(); err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(out.Bytes(), &got); err != nil {
				t.Fatalf("invalid JSON status: %v", err)
			}
			for key, want := range map[string]any{
				"version": version, "commit": commit, "profile": "bridge-diagnostics",
				"server_origin": origin, "workspace_id": workspace,
				"daemon_managed": tc.task, "token_state": tc.tokenState,
			} {
				if got[key] != want {
					t.Errorf("%s = %v, want %v", key, got[key], want)
				}
			}
			if code, _ := got["verification_error"].(string); code != tc.verificationError {
				t.Errorf("verification_error = %q, want %q", code, tc.verificationError)
			}
			diagnostics := stderr.read()
			for _, forbidden := range []string{secret, userID, "test user", "private@example.test", "private server body", "test-task-id"} {
				if strings.Contains(out.String(), forbidden) || strings.Contains(diagnostics, forbidden) {
					t.Fatal("JSON status leaked private data")
				}
			}
		})
	}
}

func TestAuthStatusServerOriginOmitsURLCredentials(t *testing.T) {
	got := authStatusServerOrigin("https://user:private@example.test:8443/private-path?token=private#private")
	if got != "https://example.test:8443" {
		t.Fatalf("server origin = %q", got)
	}
}
