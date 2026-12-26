package main

import (
	"flag"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"

	"github.com/multica-ai/multica/server/internal/cli"
	"github.com/multica-ai/multica/server/internal/daemon/execenv"
)

func newConfigTestCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "config"}
	cmd.Flags().String("profile", "", "")
	return cmd
}

func TestRunConfigSetPersistsSupportedKeysInProfile(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	workspacesRoot := filepath.Join(t.TempDir(), "multica-dev")

	cmd := newConfigTestCmd()
	_ = cmd.Flags().Set("profile", "dev")

	stderr := captureStderr(t)
	defer stderr.restore()
	if err := runConfigSet(cmd, []string{"server_url", "http://127.0.0.1:8080"}); err != nil {
		t.Fatalf("runConfigSet server_url: %v", err)
	}
	if err := runConfigSet(cmd, []string{"app_url", "http://127.0.0.1:3000"}); err != nil {
		t.Fatalf("runConfigSet app_url: %v", err)
	}
	if err := runConfigSet(cmd, []string{"workspace_id", "ws-123"}); err != nil {
		t.Fatalf("runConfigSet workspace_id: %v", err)
	}
	if err := runConfigSet(cmd, []string{"codex_inherit_user_hooks", "true"}); err != nil {
		t.Fatal(err)
	}
	if err := runConfigSet(cmd, []string{"workspaces_root", workspacesRoot}); err != nil {
		t.Fatalf("runConfigSet workspaces_root: %v", err)
	}
	if err := runConfigSet(cmd, []string{"log_level", "info"}); err != nil {
		t.Fatalf("runConfigSet log_level: %v", err)
	}
	_ = stderr.read()

	cfg, err := cli.LoadCLIConfigForProfile("dev")
	if err != nil {
		t.Fatalf("LoadCLIConfigForProfile: %v", err)
	}
	if cfg.ServerURL != "http://127.0.0.1:8080" || cfg.AppURL != "http://127.0.0.1:3000" || cfg.WorkspaceID != "ws-123" || cfg.WorkspacesRoot != workspacesRoot || cfg.LogLevel != "info" || !cfg.CodexInheritUserHooks {
		t.Fatalf("config = %#v, want persisted supported keys", cfg)
	}
}

func TestRunConfigShowIncludesProfileAndDefaults(t *testing.T) {
	redirectTestHome(t, t.TempDir())

	cmd := newConfigTestCmd()
	_ = cmd.Flags().Set("profile", "empty")

	out, err := captureStdout(t, func() error { return runConfigShow(cmd, nil) })
	if err != nil {
		t.Fatalf("runConfigShow: %v", err)
	}
	// Match on "key:" + eventual "(not set)" — the column width is a
	// formatting detail, not something worth pinning byte-for-byte.
	for _, key := range []string{
		"server_url:",
		"app_url:",
		"workspace_id:",
		"device_name:",
		"runtime_name:",
		"workspaces_root:",
		"max_concurrent_tasks:",
		"poll_interval:",
		"ws_claim_poll_interval:",
		"heartbeat_interval:",
		"agent_timeout:",
		"codex_first_turn_timeout:",
		"codex_semantic_inactivity_timeout:",
		"codex_handshake_timeout:",
		"codex_inherit_user_hooks:",
		"disable_auto_update:",
		"auto_update_check_interval:",
		"disable_auto_reload:",
		"disable_tls_mlkem:",
	} {
		if !strings.Contains(out, key) {
			t.Fatalf("runConfigShow output missing %q:\n%s", key, out)
		}
	}
	if !strings.Contains(out, "(not set)") {
		t.Fatalf("runConfigShow output missing (not set) placeholder:\n%s", out)
	}
	if !strings.Contains(out, "disable_auto_update:") || !strings.Contains(out, "false") {
		t.Fatalf("runConfigShow disable_auto_update default should print false:\n%s", out)
	}
	if !strings.Contains(out, "Profile:      empty") {
		t.Fatalf("runConfigShow missing profile header:\n%s", out)
	}
}

func TestRunConfigCommandsUseTaskLocalConfigWithoutTouchingOwner(t *testing.T) {
	ownerHome := t.TempDir()
	taskRoot := filepath.Join(t.TempDir(), "task-multica")
	redirectTestHome(t, ownerHome)
	t.Setenv("MULTICA_AGENT_ID", "agent-test")
	t.Setenv("MULTICA_TASK_ID", "task-test")
	t.Setenv("MULTICA_TASK_CONFIG_ROOT", taskRoot)

	ownerPath := filepath.Join(ownerHome, ".multica", "config.json")
	if err := os.MkdirAll(filepath.Dir(ownerPath), 0o755); err != nil {
		t.Fatal(err)
	}
	ownerBytes := []byte("{\n  \"server_url\": \"https://owner.invalid\",\n  \"workspace_id\": \"owner-workspace-sentinel\",\n  \"token\": \"mul_owner_sentinel\"\n}\n")
	if err := os.WriteFile(ownerPath, ownerBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	ownerBefore, err := os.Stat(ownerPath)
	if err != nil {
		t.Fatal(err)
	}

	cmd := newConfigTestCmd()
	if err := runConfigSet(cmd, []string{"server_url", "https://task.invalid"}); err != nil {
		t.Fatalf("runConfigSet: %v", err)
	}
	out, err := captureStdout(t, func() error { return runConfigShow(cmd, nil) })
	if err != nil {
		t.Fatalf("runConfigShow: %v", err)
	}
	for _, forbidden := range []string{ownerHome, "https://owner.invalid", "owner-workspace-sentinel", "mul_owner_sentinel"} {
		if strings.Contains(out, forbidden) {
			t.Fatalf("task config output exposed owner sentinel %q:\n%s", forbidden, out)
		}
	}
	if !strings.Contains(out, filepath.Join(taskRoot, "config.json")) || !strings.Contains(out, "https://task.invalid") {
		t.Fatalf("task config output missing task-local state:\n%s", out)
	}

	after, err := os.ReadFile(ownerPath)
	if err != nil {
		t.Fatal(err)
	}
	ownerAfter, err := os.Stat(ownerPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(ownerBytes) {
		t.Fatalf("owner config content changed: got %q", after)
	}
	if !ownerAfter.ModTime().Equal(ownerBefore.ModTime()) {
		t.Fatalf("owner config mtime changed: before %v after %v", ownerBefore.ModTime(), ownerAfter.ModTime())
	}
}

func TestRunConfigCommandsFailClosedWithoutTaskRoot(t *testing.T) {
	ownerHome := t.TempDir()
	redirectTestHome(t, ownerHome)
	t.Setenv("MULTICA_AGENT_ID", "agent-test")
	t.Setenv("MULTICA_TASK_ID", "task-test")
	t.Setenv("MULTICA_TASK_CONFIG_ROOT", "")

	ownerPath := filepath.Join(ownerHome, ".multica", "config.json")
	if err := os.MkdirAll(filepath.Dir(ownerPath), 0o755); err != nil {
		t.Fatal(err)
	}
	ownerBytes := []byte("{\n  \"server_url\": \"https://owner.invalid\",\n  \"token\": \"mul_owner_sentinel\"\n}\n")
	if err := os.WriteFile(ownerPath, ownerBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	cmd := newConfigTestCmd()
	if _, err := captureStdout(t, func() error { return runConfigShow(cmd, nil) }); err == nil || !strings.Contains(err.Error(), "task-local") {
		t.Fatalf("runConfigShow error = %v, want missing task-local config root", err)
	}
	if err := runConfigSet(cmd, []string{"server_url", "https://task.invalid"}); err == nil || !strings.Contains(err.Error(), "task-local") {
		t.Fatalf("runConfigSet error = %v, want missing task-local config root", err)
	}
	after, err := os.ReadFile(ownerPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(after) != string(ownerBytes) {
		t.Fatalf("owner config content changed: got %q", after)
	}
}

func TestRunConfigSetRejectsUnknownKey(t *testing.T) {
	redirectTestHome(t, t.TempDir())

	cmd := newConfigTestCmd()
	err := runConfigSet(cmd, []string{"token", "secret"})
	if err == nil || !strings.Contains(err.Error(), "unknown config key") {
		t.Fatalf("runConfigSet error = %v, want unknown key", err)
	}
}

// TestApplyConfigSetSupportsDaemonKeys locks in the daemon keys added
// for issue #3824 (device_name, runtime_name, max_concurrent_tasks,
// poll_interval) plus the follow-up knobs that use the same shape
// (heartbeat_interval, codex_*, disable_auto_update,
// auto_update_check_interval). applyConfigSet is the split-out validator
// so tests don't have to touch disk on every case.
func TestApplyConfigSetSupportsDaemonKeys(t *testing.T) {
	t.Parallel()

	cfg := cli.CLIConfig{}
	workspacesRoot := filepath.Join(t.TempDir(), "multica")
	pairs := []struct{ key, val string }{
		{"device_name", "vm-1-custom-name"},
		{"runtime_name", "worker-a"},
		{"workspaces_root", workspacesRoot},
		{"max_concurrent_tasks", "4"},
		{"poll_interval", "10s"},
		{"ws_claim_poll_interval", "3m"},
		{"heartbeat_interval", "5s"},
		{"codex_semantic_inactivity_timeout", "15m"},
		{"codex_handshake_timeout", "45s"},
		{"disable_auto_update", "true"},
		{"auto_update_check_interval", "12h"},
		{"disable_auto_reload", "true"},
		{"disable_tls_mlkem", "true"},
	}
	for _, p := range pairs {
		if err := applyConfigSet(&cfg, p.key, p.val); err != nil {
			t.Fatalf("applyConfigSet(%s=%s): %v", p.key, p.val, err)
		}
	}
	if cfg.DeviceName != "vm-1-custom-name" ||
		cfg.RuntimeName != "worker-a" ||
		cfg.WorkspacesRoot != workspacesRoot ||
		cfg.MaxConcurrentTasks != 4 ||
		cfg.PollInterval != "10s" ||
		cfg.WSClaimPollInterval != "3m" ||
		cfg.HeartbeatInterval != "5s" ||
		cfg.CodexSemanticInactivityTimeout != "15m" ||
		cfg.CodexHandshakeTimeout != "45s" ||
		cfg.DisableAutoUpdate != true ||
		cfg.AutoUpdateCheckInterval != "12h" ||
		cfg.DisableAutoReload != true ||
		cfg.DisableTLSMLKEM != true {
		t.Fatalf("cfg after set = %+v", cfg)
	}
}

func TestApplyConfigSetNormalizesWorkspacesRoot(t *testing.T) {
	cwd := t.TempDir()
	t.Chdir(cwd)

	cfg := cli.CLIConfig{}
	if err := applyConfigSet(&cfg, "workspaces_root", filepath.Join("data", "multica")); err != nil {
		t.Fatalf("applyConfigSet: %v", err)
	}
	want := filepath.Join(cwd, "data", "multica")
	if cfg.WorkspacesRoot != want {
		t.Fatalf("WorkspacesRoot = %q, want absolute path %q", cfg.WorkspacesRoot, want)
	}
	if err := applyConfigSet(&cfg, "workspaces_root", ""); err != nil {
		t.Fatalf("clear workspaces_root: %v", err)
	}
	if cfg.WorkspacesRoot != "" {
		t.Fatalf("WorkspacesRoot = %q, want empty after clear", cfg.WorkspacesRoot)
	}
}

func TestApplyConfigSetPositiveDurationRoundTripsToDaemonResolver(t *testing.T) {
	const envName = "TEST_MULTICA_PERSISTED_DURATION"
	t.Setenv(envName, "")

	cases := []struct {
		key  string
		read func(cli.CLIConfig) string
	}{
		{"ws_claim_poll_interval", func(cfg cli.CLIConfig) string { return cfg.WSClaimPollInterval }},
		{"heartbeat_interval", func(cfg cli.CLIConfig) string { return cfg.HeartbeatInterval }},
		{"codex_semantic_inactivity_timeout", func(cfg cli.CLIConfig) string { return cfg.CodexSemanticInactivityTimeout }},
		{"codex_handshake_timeout", func(cfg cli.CLIConfig) string { return cfg.CodexHandshakeTimeout }},
		{"auto_update_check_interval", func(cfg cli.CLIConfig) string { return cfg.AutoUpdateCheckInterval }},
	}
	for _, tc := range cases {
		t.Run(tc.key, func(t *testing.T) {
			cfg := cli.CLIConfig{}
			if err := applyConfigSet(&cfg, tc.key, " 5s "); err != nil {
				t.Fatalf("applyConfigSet: %v", err)
			}

			stored := tc.read(cfg)
			if stored != "5s" {
				t.Fatalf("stored value = %q, want canonical %q", stored, "5s")
			}
			got, err := resolveDaemonDurationOverride(0, envName, stored)
			if err != nil {
				t.Fatalf("resolve persisted value: %v", err)
			}
			if got != 5*time.Second {
				t.Fatalf("resolved duration = %v, want %v", got, 5*time.Second)
			}
		})
	}
}

func TestCodexFirstTurnTimeoutProfile(t *testing.T) {
	// TestMain isolates each child in its own home. Share only the parent's
	// temporary profile directory across CLI invocations.
	if home := os.Getenv("MULTICA_TEST_FIRST_TURN_HOME"); home != "" {
		redirectTestHome(t, home)
		os.Args = append([]string{"multica"}, flag.Args()...)
		main()
		return
	}

	home := t.TempDir()
	redirectTestHome(t, home)
	const first, second = "desktop-example.org", "other"
	for _, tc := range []struct {
		profile, value, wantErr, wantFirst, wantSecond string
	}{
		{first, " 75s ", "", "75s", ""},
		{second, "2m", "", "75s", "2m"},
		{first, "-1s", "must be >= 0", "75s", "2m"},
		{first, "bad", "must be a Go duration", "75s", "2m"},
		{first, "9223372036854775808ns", "must be a Go duration", "75s", "2m"},
		{first, "0", "", "0", "2m"},
		{first, "0s", "", "0s", "2m"},
		{first, "", "", "", "2m"},
	} {
		cmd := exec.Command(os.Args[0], "-test.run=^TestCodexFirstTurnTimeoutProfile$", "--",
			"config", "set", "--profile", tc.profile, "codex_first_turn_timeout", "--", tc.value)
		// main exits directly on validation errors, so own the child's scratch files.
		cmd.Env = append(os.Environ(), "MULTICA_TEST_FIRST_TURN_HOME="+home,
			"TMPDIR="+home, "TMP="+home, "TEMP="+home)
		out, err := cmd.CombinedOutput()
		if (err != nil) != (tc.wantErr != "") || !strings.Contains(string(out), tc.wantErr) {
			t.Fatalf("set %s to %q: %v, %s", tc.profile, tc.value, err, out)
		}
		for profile, want := range map[string]string{first: tc.wantFirst, second: tc.wantSecond} {
			cfg, err := cli.LoadCLIConfigForProfile(profile)
			if err != nil || cfg.CodexFirstTurnTimeout != want {
				t.Fatalf("after setting %s to %q: %s got %q, %v; want %q", tc.profile, tc.value, profile, cfg.CodexFirstTurnTimeout, err, want)
			}
		}
	}
}

func TestApplyConfigSetWatchdogDurationsAllowZero(t *testing.T) {
	cases := []string{"agent_idle_watchdog", "agent_tool_watchdog"}
	for _, key := range cases {
		t.Run(key, func(t *testing.T) {
			cfg := cli.CLIConfig{}
			if err := applyConfigSet(&cfg, key, "15m"); err != nil {
				t.Fatalf("set positive duration: %v", err)
			}
			if err := applyConfigSet(&cfg, key, "0s"); err != nil {
				t.Fatalf("set zero duration: %v", err)
			}
			if err := applyConfigSet(&cfg, key, ""); err != nil {
				t.Fatalf("clear duration: %v", err)
			}
			if got := cfg.AgentIdleWatchdog + cfg.AgentToolWatchdog; got != "" {
				t.Fatalf("cleared config = %q, want empty", got)
			}
			if err := applyConfigSet(&cfg, key, "-1s"); err == nil {
				t.Fatal("expected negative duration to be rejected")
			}
		})
	}
}

// TestApplyConfigSetAgentTimeoutTriState pins the agent_timeout
// pointer-based semantics: "" clears, "0s" persists as an explicit
// "disabled" sentinel, positive durations persist as-is. Negative
// values are rejected up front so the daemon doesn't fall back to the
// default and quietly lose the operator's intent.
func TestApplyConfigSetAgentTimeoutTriState(t *testing.T) {
	t.Parallel()

	cfg := cli.CLIConfig{}
	if err := applyConfigSet(&cfg, "agent_timeout", "30m"); err != nil {
		t.Fatalf("set 30m: %v", err)
	}
	if cfg.AgentTimeout == nil || *cfg.AgentTimeout != "30m" {
		t.Fatalf("AgentTimeout = %v, want &\"30m\"", cfg.AgentTimeout)
	}
	if err := applyConfigSet(&cfg, "agent_timeout", "0s"); err != nil {
		t.Fatalf("set 0s: %v", err)
	}
	if cfg.AgentTimeout == nil || *cfg.AgentTimeout != "0s" {
		t.Fatalf("AgentTimeout = %v, want explicit &\"0s\"", cfg.AgentTimeout)
	}
	if err := applyConfigSet(&cfg, "agent_timeout", ""); err != nil {
		t.Fatalf("clear: %v", err)
	}
	if cfg.AgentTimeout != nil {
		t.Fatalf("AgentTimeout = %v, want nil after clear", cfg.AgentTimeout)
	}
	if err := applyConfigSet(&cfg, "agent_timeout", "-1s"); err == nil {
		t.Fatalf("expected error for negative agent_timeout")
	}
}

// TestApplyConfigSetRejectsBadValues covers the typed keys — ints must
// be non-negative, most durations must be strictly positive, booleans
// must parse. Catching bad values at write time keeps the error next to
// the user's typo instead of surfacing later at daemon start.
//
// The "poll zero" case is the regression from #3824's review: `config
// set poll_interval 0s` used to be accepted and persisted, then
// silently ignored at daemon start because the resolver only
// substitutes strictly positive durations. Reject it up front so
// `config show` and daemon behavior agree.
func TestApplyConfigSetRejectsBadValues(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name  string
		key   string
		value string
		want  string
	}{
		{"max non-int", "max_concurrent_tasks", "many", "integer"},
		{"max negative", "max_concurrent_tasks", "-1", ">= 0"},
		{"poll bad duration", "poll_interval", "10", "duration"},
		{"poll zero", "poll_interval", "0s", "positive"},
		{"poll negative", "poll_interval", "-5s", "positive"},
		{"ws claim poll bad duration", "ws_claim_poll_interval", "three", "duration"},
		{"ws claim poll zero", "ws_claim_poll_interval", "0s", "positive"},
		{"heartbeat bad duration", "heartbeat_interval", "abc", "duration"},
		{"heartbeat zero", "heartbeat_interval", "0s", "positive"},
		{"unknown log level", "log_level", "trace", "debug, info, warn, or error"},
		{"codex semantic zero", "codex_semantic_inactivity_timeout", "0s", "positive"},
		{"codex hooks bad", "codex_inherit_user_hooks", "sometimes", "true"},
		{"codex handshake bad", "codex_handshake_timeout", "10", "duration"},
		{"agent_timeout bad duration", "agent_timeout", "abc", "duration"},
		{"agent_timeout negative", "agent_timeout", "-1s", ">= 0"},
		{"disable_auto_update bad bool", "disable_auto_update", "maybe", "true"},
		{"auto_update_check_interval zero", "auto_update_check_interval", "0s", "positive"},
		{"disable_auto_reload bad bool", "disable_auto_reload", "maybe", "true"},
		{"disable_tls_mlkem bad bool", "disable_tls_mlkem", "maybe", "true"},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cfg := cli.CLIConfig{}
			err := applyConfigSet(&cfg, tc.key, tc.value)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error = %q; want to contain %q", err.Error(), tc.want)
			}
		})
	}
}

// TestApplyConfigSetNormalizesLogLevel keeps config set in step with the
// spellings LOG_LEVEL already accepts.
func TestApplyConfigSetNormalizesLogLevel(t *testing.T) {
	t.Parallel()

	for value, want := range map[string]string{"INFO": "info", " Debug ": "debug", "warning": "warn", "ERROR": "error", "": ""} {
		cfg := cli.CLIConfig{LogLevel: "info"}
		if err := applyConfigSet(&cfg, "log_level", value); err != nil {
			t.Fatalf("applyConfigSet(log_level, %q): %v", value, err)
		}
		if cfg.LogLevel != want {
			t.Fatalf("applyConfigSet(log_level, %q) stored %q, want %q", value, cfg.LogLevel, want)
		}
	}
}

// TestApplyConfigSetPollIntervalZeroDoesNotOverwrite ensures a rejected
// "0s" write leaves any previously persisted value intact — the caller
// only saves when applyConfigSet returns nil, but pin the invariant so
// a future refactor can't quietly drop it.
func TestApplyConfigSetPollIntervalZeroDoesNotOverwrite(t *testing.T) {
	t.Parallel()

	cfg := cli.CLIConfig{PollInterval: "10s"}
	if err := applyConfigSet(&cfg, "poll_interval", "0s"); err == nil {
		t.Fatalf("expected error for poll_interval=0s, got nil")
	}
	if cfg.PollInterval != "10s" {
		t.Fatalf("PollInterval mutated on rejected write: got %q, want %q", cfg.PollInterval, "10s")
	}
}

// TestApplyConfigSetEmptyStringClearsTypedKeys — parity with the existing
// "set server_url ”" clearing behavior. For int and duration keys, ""
// resets to the zero value rather than surfacing an Atoi/ParseDuration
// error the user didn't ask for.
func TestApplyConfigSetEmptyStringClearsTypedKeys(t *testing.T) {
	t.Parallel()

	cfg := cli.CLIConfig{MaxConcurrentTasks: 8, PollInterval: "10s"}
	if err := applyConfigSet(&cfg, "max_concurrent_tasks", ""); err != nil {
		t.Fatalf("clear max_concurrent_tasks: %v", err)
	}
	if err := applyConfigSet(&cfg, "poll_interval", ""); err != nil {
		t.Fatalf("clear poll_interval: %v", err)
	}
	if cfg.MaxConcurrentTasks != 0 || cfg.PollInterval != "" {
		t.Fatalf("cfg after clear = %+v", cfg)
	}
}

// TestPollIntervalRoundTripThroughDuration ensures the string persisted
// by applyConfigSet parses back to the same Go duration the daemon will
// consume at start-up. Cheap sanity check — the daemon calls
// time.ParseDuration on the same string.
func TestPollIntervalRoundTripThroughDuration(t *testing.T) {
	t.Parallel()

	cfg := cli.CLIConfig{}
	if err := applyConfigSet(&cfg, "poll_interval", "1m30s"); err != nil {
		t.Fatalf("set: %v", err)
	}
	got, err := time.ParseDuration(cfg.PollInterval)
	if err != nil {
		t.Fatalf("re-parse %q: %v", cfg.PollInterval, err)
	}
	if want := time.Minute + 30*time.Second; got != want {
		t.Fatalf("parsed = %v, want %v", got, want)
	}
}

func TestConfigSetHelpMatchesDaemonStartFlags(t *testing.T) {
	configSetHelp := renderHelp(t, configSetCmd)
	daemonStartHelp := renderHelp(t, daemonStartCmd)

	supportedPrefix := "Supported keys: "
	supportedStart := strings.Index(configSetHelp, supportedPrefix)
	if supportedStart < 0 {
		t.Fatalf("config set --help missing %q:\n%s", supportedPrefix, configSetHelp)
	}
	supportedRest := configSetHelp[supportedStart+len(supportedPrefix):]
	supportedEnd := strings.Index(supportedRest, ".\n")
	if supportedEnd < 0 {
		t.Fatalf("config set --help missing end of supported keys list:\n%s", configSetHelp)
	}
	supportedKeys := strings.Split(supportedRest[:supportedEnd], ",")
	foundCodexHooksSupported := false
	for _, k := range supportedKeys {
		if strings.TrimSpace(k) == "codex_inherit_user_hooks" {
			foundCodexHooksSupported = true
			break
		}
	}
	if !foundCodexHooksSupported {
		t.Fatalf("codex_inherit_user_hooks missing from Supported keys:\n%s", supportedRest[:supportedEnd])
	}

	daemonKeysPrefix := "The daemon keys ("
	daemonKeysStart := strings.Index(configSetHelp, daemonKeysPrefix)
	if daemonKeysStart < 0 {
		t.Fatalf("config set --help missing %q:\n%s", daemonKeysPrefix, configSetHelp)
	}
	daemonKeysRest := configSetHelp[daemonKeysStart+len(daemonKeysPrefix):]
	daemonKeysEnd := strings.Index(daemonKeysRest, ")")
	if daemonKeysEnd < 0 {
		t.Fatalf("config set --help missing closing paren for daemon keys:\n%s", configSetHelp)
	}

	flagOverrides := map[string]string{
		"disable_auto_update":        "no-auto-update",
		"auto_update_check_interval": "auto-update-interval",
		"disable_auto_reload":        "no-auto-reload",
	}
	for _, rawKey := range strings.Split(daemonKeysRest[:daemonKeysEnd], ",") {
		key := strings.TrimSpace(rawKey)
		if key == "codex_inherit_user_hooks" {
			t.Fatalf("codex_inherit_user_hooks must not be listed under flag-backed daemon keys:\n%s", daemonKeysRest[:daemonKeysEnd])
		}
		flagName, ok := flagOverrides[key]
		if !ok {
			flagName = strings.ReplaceAll(key, "_", "-")
		}
		if daemonStartCmd.Flags().Lookup(flagName) == nil {
			t.Errorf("daemon key %q listed in config set --help has no --%s flag on daemon start", key, flagName)
		}
		if !strings.Contains(daemonStartHelp, "--"+flagName) {
			t.Errorf("daemon start --help missing --%s for daemon key %q", flagName, key)
		}
		if daemonRestartCmd.Flags().Lookup(flagName) == nil {
			t.Errorf("daemon key %q listed in config set --help has no --%s flag on daemon restart", key, flagName)
		}
	}

	if daemonStartCmd.Flags().Lookup("codex-inherit-user-hooks") != nil || strings.Contains(daemonStartHelp, "--codex-inherit-user-hooks") {
		t.Fatalf("daemon start unexpectedly defines --codex-inherit-user-hooks:\n%s", daemonStartHelp)
	}

	wantHooksHelp := "codex_inherit_user_hooks accepts true or false (default false). MULTICA_CODEX_INHERIT_USER_HOOKS overrides the profile. There is no startup flag. Restart the daemon to apply changes."
	if !strings.Contains(configSetHelp, wantHooksHelp) {
		t.Fatalf("config set --help missing expected codex_inherit_user_hooks guidance %q:\n%s", wantHooksHelp, configSetHelp)
	}
}

// workspaces_root accepts any path, so pointing it at a directory the user
// already works in has to say what that costs: once the daemon marks the root,
// every command they run under it is refused (#13819).
func TestRunConfigSetWarnsOnOccupiedWorkspacesRoot(t *testing.T) {
	const warning = "already contains files"
	for _, tc := range []struct {
		name string
		seed func(t *testing.T, root string)
		want bool
	}{
		{"missing", func(t *testing.T, root string) {
			if err := os.Remove(root); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"empty", func(*testing.T, string) {}, false},
		{"existing daemon root", func(t *testing.T, root string) {
			if err := execenv.EnsureWorkspacesRootMarker(root); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"user files", func(t *testing.T, root string) {
			if err := os.WriteFile(filepath.Join(root, "main.py"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			redirectTestHome(t, t.TempDir())
			clearDaemonEnvSignals(t)
			t.Chdir(t.TempDir())
			root := t.TempDir()
			tc.seed(t, root)

			stderr := captureStderr(t)
			defer stderr.restore()
			if err := runConfigSet(newConfigTestCmd(), []string{"workspaces_root", root}); err != nil {
				t.Fatalf("runConfigSet: %v", err)
			}
			out := stderr.read()
			if got := strings.Contains(out, warning); got != tc.want {
				t.Fatalf("warned = %v, want %v; stderr = %q", got, tc.want, out)
			}
			if tc.want && !strings.Contains(out, filepath.Join(root, "multica_workspaces")) {
				t.Fatalf("warning should suggest a dedicated subdirectory; got %q", out)
			}

			cfg, err := cli.LoadCLIConfigForProfile("")
			if err != nil {
				t.Fatal(err)
			}
			if cfg.WorkspacesRoot != root {
				t.Fatalf("workspaces_root = %q, want %q stored either way", cfg.WorkspacesRoot, root)
			}
		})
	}
}

// Changing workspaces_root leaves the old directory marked, so the refusals that
// prompted the change would continue unexplained (#13819). The note must not
// suggest removing the marker: the old root can still be the effective one, and
// a task that keeps its own config root is allowed to run `config set`.
func TestRunConfigSetNotesPreviousWorkspacesRootStillMarked(t *testing.T) {
	for _, tc := range []struct {
		name                 string
		marked, change, task bool
		want                 bool
	}{
		{name: "moved off a marked root", marked: true, change: true, want: true},
		{name: "moved off an unmarked root", change: true},
		{name: "set to the same root", marked: true},
		{name: "task editing its own config", marked: true, change: true, task: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			redirectTestHome(t, t.TempDir())
			clearDaemonEnvSignals(t)
			t.Chdir(t.TempDir())
			if tc.task {
				t.Setenv(cli.TaskConfigRootEnv, t.TempDir())
			}
			oldRoot := t.TempDir()
			if err := cli.SaveCLIConfig(cli.CLIConfig{WorkspacesRoot: oldRoot}); err != nil {
				t.Fatal(err)
			}
			if tc.marked {
				if err := execenv.EnsureWorkspacesRootMarker(oldRoot); err != nil {
					t.Fatal(err)
				}
			}
			newRoot := oldRoot
			if tc.change {
				newRoot = filepath.Join(oldRoot, "multica_workspaces")
			}

			stderr := captureStderr(t)
			defer stderr.restore()
			if err := runConfigSet(newConfigTestCmd(), []string{"workspaces_root", newRoot}); err != nil {
				t.Fatalf("runConfigSet: %v", err)
			}
			out := stderr.read()
			markerPath := filepath.Join(oldRoot, execenv.TaskContextMarkerRelPath)
			if got := strings.Contains(out, markerPath); got != tc.want {
				t.Fatalf("named the old marker = %v, want %v; stderr = %q", got, tc.want, out)
			}
			for _, advice := range []string{"delete", "remove"} {
				if strings.Contains(out, advice) {
					t.Fatalf("must not advise removing the marker; stderr = %q", out)
				}
			}
			cfg, err := cli.LoadCLIConfig()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.WorkspacesRoot != newRoot {
				t.Fatalf("workspaces_root = %q, want %q", cfg.WorkspacesRoot, newRoot)
			}
		})
	}
}

// --workspaces-root bypasses `config set`, so a start warns itself, exactly once:
// the --foreground child of a background start, recognized by its stderr being
// the profile's daemon.err.log, must not repeat its parent. A foreground start
// without a terminal, such as a container entrypoint, has no such parent.
func TestWarnOccupiedWorkspacesRootFlag(t *testing.T) {
	for _, tc := range []struct {
		name       string
		foreground bool
		stderrLog  string // profile whose daemon.err.log is stderr; "" for a pipe
		want       int
	}{
		{"background", false, "", 1},
		{"direct foreground without a terminal", true, "", 1},
		{"foreground child of a background start", true, "dev", 0},
		{"foreground writing to another profile's log", true, "other", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			redirectTestHome(t, t.TempDir())
			for _, profile := range []string{"dev", "other"} {
				if err := os.MkdirAll(daemonDirForProfile(profile), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(daemonStderrLogPathForProfile(profile), nil, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			root := t.TempDir()
			if err := os.WriteFile(filepath.Join(root, "main.py"), nil, 0o644); err != nil {
				t.Fatal(err)
			}
			cmd := newConfigTestCmd()
			_ = cmd.Flags().Set("profile", "dev")
			cmd.Flags().String("workspaces-root", root, "")

			var out string
			if tc.stderrLog == "" {
				stderr := captureStderr(t)
				defer stderr.restore()
				warnOccupiedWorkspacesRootFlag(cmd, tc.foreground)
				out = stderr.read()
			} else {
				path := daemonStderrLogPathForProfile(tc.stderrLog)
				log, err := openBoundedErrLog(path)
				if err != nil {
					t.Fatal(err)
				}
				previous := os.Stderr
				os.Stderr = log
				warnOccupiedWorkspacesRootFlag(cmd, tc.foreground)
				os.Stderr = previous
				_ = log.Close()
				data, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				out = string(data)
			}
			if got := strings.Count(out, "already contains files"); got != tc.want {
				t.Fatalf("warned %d times, want %d; stderr = %q", got, tc.want, out)
			}
		})
	}
}

// The start command itself must reach the warning, even when it then fails.
func TestRunDaemonStartWarnsOnOccupiedWorkspacesRootFlag(t *testing.T) {
	redirectTestHome(t, t.TempDir())
	clearDaemonEnvSignals(t)
	t.Chdir(t.TempDir())
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "main.py"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := newConfigTestCmd()
	_ = cmd.Flags().Set("profile", "occupied-root-test")
	cmd.Flags().Bool("foreground", false, "")
	cmd.Flags().String("workspaces-root", root, "")

	stderr := captureStderr(t)
	defer stderr.restore()
	if err := runDaemonStart(cmd, nil); err == nil {
		t.Fatal("daemon started without a login")
	}
	if got := strings.Count(stderr.read(), "already contains files"); got != 1 {
		t.Fatalf("warned %d times, want 1", got)
	}
}
