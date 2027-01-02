package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

// antigravityHelperEnv re-executes the test binary as a stand-in `agy`; its
// value is the file the stand-in appends one JSON record per invocation to.
// Execute and antigravityHelp build the child environment through buildEnv,
// which strips every MULTICA_* key, so those launchers carry the flag in
// Config.Env as well; discovery and the version probe inherit it.
const antigravityHelperEnv = "MULTICA_ANTIGRAVITY_TEST_HELPER"

// fakeAntigravityInvocation is what the stand-in `agy` records: the argv it
// was given and every AGY_CLI_DISABLE_AUTO_UPDATE value it saw, whatever the
// key's case. The environment is the assertion; the output only has to be good
// enough for the launch path under test to succeed.
type fakeAntigravityInvocation struct {
	Args                  []string `json:"args"`
	AutoUpdate            []string `json:"auto_update"`
	ForceFileTokenStorage []string `json:"force_file_token_storage,omitempty"`
}

// runFakeAntigravity is dispatched from TestMain when the test binary runs
// with agy's argv, which the testing flag parser must never see.
func runFakeAntigravity(record string) {
	args := os.Args[1:]
	var autoUpdate, forceFileTokenStorage []string
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		if strings.EqualFold(key, "AGY_CLI_DISABLE_AUTO_UPDATE") {
			autoUpdate = append(autoUpdate, value)
		}
		if strings.EqualFold(key, antigravityForceFileTokenStorageKey) {
			forceFileTokenStorage = append(forceFileTokenStorage, value)
		}
	}
	line, err := json.Marshal(fakeAntigravityInvocation{
		Args:                  args,
		AutoUpdate:            autoUpdate,
		ForceFileTokenStorage: forceFileTokenStorage,
	})
	if err != nil {
		fmt.Fprintf(os.Stderr, "fake agy: encode record: %v\n", err)
		os.Exit(1)
	}
	f, err := os.OpenFile(record, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err == nil {
		_, _ = f.Write(append(line, '\n'))
		_ = f.Close()
	} else {
		fmt.Fprintf(os.Stderr, "fake agy: open record %s: %v\n", record, err)
	}
	switch {
	case len(args) > 0 && args[0] == "models":
		fmt.Println("gemini-3-pro\tGemini 3 Pro")
	case len(args) > 0 && args[0] == "usage":
		fmt.Println(`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Pro","buckets":[{"id":"b1","window":"5h","remaining_fraction":0.75}]}]}}}`)
	case slices.Contains(args, "--help"):
		fmt.Println("Usage: agy [options]\n  --disable-slash-commands  do not expand /skills")
	case slices.Contains(args, "--version"):
		fmt.Println("1.6.2")
	default:
		_, _ = io.Copy(io.Discard, os.Stdin)
		fmt.Println("ok")
	}
	os.Exit(0)
}

// readFakeAntigravityInvocations decodes the completed records in record.
func readFakeAntigravityInvocations(t *testing.T, record string) []fakeAntigravityInvocation {
	t.Helper()
	data, err := os.ReadFile(record)
	if err != nil {
		t.Fatalf("read fake agy record: %v", err)
	}
	lines := strings.Split(string(data), "\n")
	if !strings.HasSuffix(string(data), "\n") {
		lines = lines[:len(lines)-1]
	}
	var invocations []fakeAntigravityInvocation
	for _, line := range lines {
		if line == "" {
			continue
		}
		var invocation fakeAntigravityInvocation
		if err := json.Unmarshal([]byte(line), &invocation); err != nil {
			t.Fatalf("decode fake agy record %q: %v", line, err)
		}
		invocations = append(invocations, invocation)
	}
	return invocations
}

// clearAntigravityAutoUpdateEnv removes an inherited AGY_CLI_DISABLE_AUTO_UPDATE
// so the recorded value is exactly what the launch path under test produced;
// anyone who hit the console flash may well have it exported.
func clearAntigravityAutoUpdateEnv(t *testing.T) {
	t.Helper()
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		if !strings.EqualFold(key, "AGY_CLI_DISABLE_AUTO_UPDATE") {
			continue
		}
		if err := os.Unsetenv(key); err != nil {
			t.Fatalf("unset %s: %v", key, err)
		}
		t.Cleanup(func() { _ = os.Setenv(key, value) })
	}
}

func TestWithDefaultEnv(t *testing.T) {
	t.Parallel()

	const def = "AGY_CLI_DISABLE_AUTO_UPDATE=true"
	tests := []struct {
		name     string
		env      []string
		defaults []string
		want     []string
	}{
		{
			name: "no defaults leaves env untouched",
			env:  []string{"A=1", "B="},
			want: []string{"A=1", "B="},
		},
		{
			name:     "missing key is appended",
			env:      []string{"A=1"},
			defaults: []string{def},
			want:     []string{"A=1", def},
		},
		{
			name:     "an existing value wins whatever it says",
			env:      []string{"A=1", "AGY_CLI_DISABLE_AUTO_UPDATE=false"},
			defaults: []string{def},
			want:     []string{"A=1", "AGY_CLI_DISABLE_AUTO_UPDATE=false"},
		},
		{
			name:     "an empty value is not a choice",
			env:      []string{"A=1", "AGY_CLI_DISABLE_AUTO_UPDATE=", "B=2"},
			defaults: []string{def},
			want:     []string{"A=1", "B=2", def},
		},
		{
			name:     "a blank value is not a choice",
			env:      []string{"AGY_CLI_DISABLE_AUTO_UPDATE=  "},
			defaults: []string{def},
			want:     []string{def},
		},
		{
			name:     "only unsatisfied defaults are appended",
			env:      []string{"A=1", "B=2"},
			defaults: []string{"A=x", "C=3"},
			want:     []string{"A=1", "B=2", "C=3"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			if got := withDefaultEnv(tt.env, tt.defaults...); !slices.Equal(got, tt.want) {
				t.Fatalf("withDefaultEnv(%q, %q) = %q, want %q", tt.env, tt.defaults, got, tt.want)
			}
		})
	}
}

// A differently-cased key is the same variable on Windows, where the
// environment resolves names that way, and a different variable nowhere
// reads it elsewhere — so the default is still added there.
func TestWithDefaultEnvKeyCaseFollowsPlatform(t *testing.T) {
	t.Parallel()

	env := []string{"agy_cli_disable_auto_update=false"}
	want := []string{"agy_cli_disable_auto_update=false", "AGY_CLI_DISABLE_AUTO_UPDATE=true"}
	if runtime.GOOS == "windows" {
		want = env
	}
	if got := withDefaultEnv(env, "AGY_CLI_DISABLE_AUTO_UPDATE=true"); !slices.Equal(got, want) {
		t.Fatalf("withDefaultEnv(%q) on %s = %q, want %q", env, runtime.GOOS, got, want)
	}
}

func TestAntigravityEnvDefaultsToNoAutoUpdate(t *testing.T) {
	t.Parallel()

	// An empty HOME keeps the token storage default out of the result on a
	// Linux host that is itself signed in to agy.
	home := "HOME=" + t.TempDir()
	if got, want := antigravityEnv([]string{home}), []string{home, "AGY_CLI_DISABLE_AUTO_UPDATE=true"}; !slices.Equal(got, want) {
		t.Fatalf("antigravityEnv without the key = %q, want %q", got, want)
	}
	if got, want := antigravityEnv([]string{home, "AGY_CLI_DISABLE_AUTO_UPDATE=false"}), []string{home, "AGY_CLI_DISABLE_AUTO_UPDATE=false"}; !slices.Equal(got, want) {
		t.Fatalf("antigravityEnv with an explicit false = %q, want %q", got, want)
	}
}

// TestAntigravitySubprocessesDisableAutoUpdate runs the test binary as a
// stand-in `agy` through every launch path Multica has for the CLI and checks
// the environment each one hands it. agy pays its 15-minute update gate before
// doing anything else, and on Windows the updater's detached `agy --version`
// child flashes a console window (google-antigravity/antigravity-cli#942), so
// every path must disable the updater by default while keeping an explicit
// AGY_CLI_DISABLE_AUTO_UPDATE=false from the agent's custom_env.
func TestAntigravitySubprocessesDisableAutoUpdate(t *testing.T) {
	tests := []struct {
		name           string
		explicit       string // AGY_CLI_DISABLE_AUTO_UPDATE in the agent's environment; "" for none
		wantFirstArgs  []string
		wantAutoUpdate []string
		launch         func(t *testing.T, record string)
	}{
		{
			name:           "Execute",
			wantFirstArgs:  []string{"--input-format"},
			wantAutoUpdate: []string{"true"},
			launch:         launchFakeAntigravityExecute,
		},
		{
			name:           "Execute keeps an explicit false",
			explicit:       "false",
			wantFirstArgs:  []string{"--input-format"},
			wantAutoUpdate: []string{"false"},
			launch:         launchFakeAntigravityExecute,
		},
		{
			name:           "discoverAntigravityModels",
			wantFirstArgs:  []string{"models", "--help"},
			wantAutoUpdate: []string{"true"},
			launch:         launchFakeAntigravityModels,
		},
		{
			name:           "antigravityHelp",
			wantFirstArgs:  []string{"--help"},
			wantAutoUpdate: []string{"true"},
			launch:         launchFakeAntigravityHelp,
		},
		{
			name:           "DetectVersion",
			wantFirstArgs:  []string{"--version"},
			wantAutoUpdate: []string{"true"},
			launch:         launchFakeAntigravityVersionProbe,
		},
		{
			name:           "DetectVersion keeps an explicit false",
			explicit:       "false",
			wantFirstArgs:  []string{"--version"},
			wantAutoUpdate: []string{"false"},
			launch:         launchFakeAntigravityVersionProbe,
		},
		{
			name:           "DetectVersion for another provider's command adds nothing",
			wantFirstArgs:  []string{"--version"},
			wantAutoUpdate: nil,
			launch: func(t *testing.T, record string) {
				launchFakeAntigravityDetectVersion(t, NewCommand(os.Args[0], nil))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearAntigravityAutoUpdateEnv(t)
			t.Setenv("HOME", t.TempDir())
			if tt.explicit != "" {
				t.Setenv("AGY_CLI_DISABLE_AUTO_UPDATE", tt.explicit)
			}
			record := filepath.Join(t.TempDir(), "agy.jsonl")
			t.Setenv(antigravityHelperEnv, record)

			tt.launch(t, record)

			invocations := readFakeAntigravityInvocations(t, record)
			if len(invocations) != len(tt.wantFirstArgs) {
				t.Fatalf("fake agy recorded %d invocations (%+v), want %d", len(invocations), invocations, len(tt.wantFirstArgs))
			}
			for i, got := range invocations {
				if len(got.Args) == 0 || got.Args[0] != tt.wantFirstArgs[i] {
					t.Errorf("fake agy invocation %d argv = %q, want it to start with %q", i, got.Args, tt.wantFirstArgs[i])
				}
				if !slices.Equal(got.AutoUpdate, tt.wantAutoUpdate) {
					t.Errorf("fake agy invocation %d saw AGY_CLI_DISABLE_AUTO_UPDATE=%q, want %q", i, got.AutoUpdate, tt.wantAutoUpdate)
				}
			}
		})
	}
}

func launchFakeAntigravityExecute(t *testing.T, record string) {
	t.Helper()
	backend, err := New("antigravity", Config{
		ExecutablePath: os.Args[0],
		Logger:         quietAntigravityLogger(),
		Env:            map[string]string{antigravityHelperEnv: record},
	})
	if err != nil {
		t.Fatalf("new antigravity backend: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	session, err := backend.Execute(ctx, "prompt-ignored", ExecOptions{})
	if err != nil {
		t.Fatalf("execute: %v", err)
	}
	for range session.Messages {
	}
	result, ok := <-session.Result
	if !ok {
		t.Fatal("result channel closed without a value")
	}
	if result.Status != "completed" {
		t.Fatalf("expected status=completed, got %q (error=%q)", result.Status, result.Error)
	}
}

func launchFakeAntigravityModels(t *testing.T, record string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	models, err := discoverAntigravityModels(ctx, NewCommand(os.Args[0], nil))
	if err != nil {
		t.Fatalf("discoverAntigravityModels: %v", err)
	}
	if len(models) != 1 || models[0].ID != "gemini-3-pro" {
		t.Fatalf("discovered models %+v, want exactly gemini-3-pro", models)
	}
}

func launchFakeAntigravityHelp(t *testing.T, record string) {
	t.Helper()
	cfg := Config{
		ExecutablePath: os.Args[0],
		Logger:         quietAntigravityLogger(),
		Env:            map[string]string{antigravityHelperEnv: record},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if help := antigravityHelp(ctx, cfg, os.Args[0], ExecOptions{}); !strings.Contains(help, "--disable-slash-commands") {
		t.Fatalf("antigravityHelp = %q, want --disable-slash-commands", help)
	}
}

func launchFakeAntigravityVersionProbe(t *testing.T, record string) {
	t.Helper()
	launchFakeAntigravityDetectVersion(t, NewCommand(os.Args[0], nil).ForVersionProbe("antigravity"))
}

func launchFakeAntigravityDetectVersion(t *testing.T, cmd Command) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	version, err := DetectVersion(ctx, cmd)
	if err != nil {
		t.Fatalf("DetectVersion: %v", err)
	}
	if version != "1.6.2" {
		t.Fatalf("DetectVersion = %q, want 1.6.2", version)
	}
}

func createAntigravityUnifiedTokenFile(t *testing.T, home string) string {
	t.Helper()
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir antigravity token dir: %v", err)
	}
	path := filepath.Join(dir, "antigravity-oauth-token-unified")
	if err := os.WriteFile(path, []byte(`{"access_token":"test"}`), 0o600); err != nil {
		t.Fatalf("write unified token: %v", err)
	}
	return path
}

func clearAntigravityForceFileTokenStorageEnv(t *testing.T) {
	t.Helper()
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		if !strings.EqualFold(key, antigravityForceFileTokenStorageKey) {
			continue
		}
		if err := os.Unsetenv(key); err != nil {
			t.Fatalf("unset %s: %v", key, err)
		}
		t.Cleanup(func() { _ = os.Setenv(key, value) })
	}
}

func TestAntigravityEnvWith_ForceFileTokenStorage(t *testing.T) {
	t.Parallel()

	homeWithToken := t.TempDir()
	createAntigravityUnifiedTokenFile(t, homeWithToken)

	homeWithoutToken := t.TempDir()

	homeWithTokenDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(homeWithTokenDir, ".gemini", "antigravity-cli", "antigravity-oauth-token-unified"), 0o700); err != nil {
		t.Fatalf("mkdir token dir: %v", err)
	}

	neverCalled := func([]string) bool {
		t.Fatalf("secretServiceAvailable should not be probed")
		return true
	}

	tests := []struct {
		name            string
		goos            string
		env             []string
		secretAvailable func([]string) bool
		wantForceFile   bool
		wantExplicitVal string
	}{
		{
			name:            "linux headless with unified token sets force file storage",
			goos:            "linux",
			env:             []string{"HOME=" + homeWithToken},
			secretAvailable: func([]string) bool { return false },
			wantForceFile:   true,
		},
		{
			name:            "linux desktop with secret service leaves force file storage unset",
			goos:            "linux",
			env:             []string{"HOME=" + homeWithToken},
			secretAvailable: func([]string) bool { return true },
			wantForceFile:   false,
		},
		{
			name:            "linux without unified token file does not probe or force",
			goos:            "linux",
			env:             []string{"HOME=" + homeWithoutToken},
			secretAvailable: neverCalled,
			wantForceFile:   false,
		},
		{
			name:            "linux with directory at unified token path does not force",
			goos:            "linux",
			env:             []string{"HOME=" + homeWithTokenDir},
			secretAvailable: neverCalled,
			wantForceFile:   false,
		},
		{
			name:            "linux respects explicit false override without probing",
			goos:            "linux",
			env:             []string{"HOME=" + homeWithToken, "AGY_CLI_FORCE_FILE_TOKEN_STORAGE=false"},
			secretAvailable: neverCalled,
			wantExplicitVal: "false",
		},
		{
			name:            "linux treats empty value as unset and injects default",
			goos:            "linux",
			env:             []string{"HOME=" + homeWithToken, "AGY_CLI_FORCE_FILE_TOKEN_STORAGE="},
			secretAvailable: func([]string) bool { return false },
			wantForceFile:   true,
		},
		{
			name:            "darwin never forces file token storage",
			goos:            "darwin",
			env:             []string{"HOME=" + homeWithToken},
			secretAvailable: neverCalled,
			wantForceFile:   false,
		},
		{
			name:            "windows never forces file token storage",
			goos:            "windows",
			env:             []string{"HOME=" + homeWithToken},
			secretAvailable: neverCalled,
			wantForceFile:   false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := antigravityEnvWith(tt.goos, tt.env, tt.secretAvailable)
			gotVal := envValue(got, antigravityForceFileTokenStorageKey)
			switch {
			case tt.wantExplicitVal != "":
				if gotVal != tt.wantExplicitVal {
					t.Fatalf("got %s=%q, want %q (full env=%q)", antigravityForceFileTokenStorageKey, gotVal, tt.wantExplicitVal, got)
				}
			case tt.wantForceFile:
				if gotVal != "true" {
					t.Fatalf("got %s=%q, want true (full env=%q)", antigravityForceFileTokenStorageKey, gotVal, got)
				}
			default:
				if gotVal != "" {
					t.Fatalf("got %s=%q, want unset (full env=%q)", antigravityForceFileTokenStorageKey, gotVal, got)
				}
			}
		})
	}
}

func TestHasLinuxSessionBus(t *testing.T) {
	t.Parallel()

	runtimeDirWithBus := t.TempDir()
	if err := os.WriteFile(filepath.Join(runtimeDirWithBus, "bus"), nil, 0o600); err != nil {
		t.Fatalf("create fake bus socket file: %v", err)
	}
	runtimeDirNoBus := t.TempDir()

	if hasLinuxSessionBus([]string{"HOME=/tmp"}) {
		t.Fatal("expected false when neither DBUS_SESSION_BUS_ADDRESS nor XDG_RUNTIME_DIR is set")
	}
	if !hasLinuxSessionBus([]string{"DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus"}) {
		t.Fatal("expected true when DBUS_SESSION_BUS_ADDRESS is set")
	}
	if hasLinuxSessionBus([]string{"XDG_RUNTIME_DIR=" + runtimeDirNoBus}) {
		t.Fatal("expected false when XDG_RUNTIME_DIR/bus does not exist")
	}
	if !hasLinuxSessionBus([]string{"XDG_RUNTIME_DIR=" + runtimeDirWithBus}) {
		t.Fatal("expected true when XDG_RUNTIME_DIR/bus exists")
	}
}

func TestSecretServiceOutputParsers(t *testing.T) {
	t.Parallel()

	if !parseBusctlNameHasOwner("b true\n") {
		t.Fatal("parseBusctlNameHasOwner should accept b true")
	}
	if parseBusctlNameHasOwner("b false\n") {
		t.Fatal("parseBusctlNameHasOwner should reject b false")
	}
	if !parseBusctlListActivatableNames(`as 2 "org.freedesktop.DBus" "org.freedesktop.secrets"`) {
		t.Fatal("parseBusctlListActivatableNames should find org.freedesktop.secrets")
	}
	if parseBusctlListActivatableNames(`as 2 "org.freedesktop.DBus" "org.freedesktop.systemd1"`) {
		t.Fatal("parseBusctlListActivatableNames should reject absent service")
	}
	if path, ok := parseBusctlReadAlias(`o "/"` + "\n"); !ok || path != "/" {
		t.Fatalf("parseBusctlReadAlias(/) = (%q, %v), want (/, true)", path, ok)
	}
	if path, ok := parseBusctlReadAlias(`o "/org/freedesktop/secrets/collection/login"` + "\n"); !ok || path != "/org/freedesktop/secrets/collection/login" {
		t.Fatalf("parseBusctlReadAlias(login) = (%q, %v), want (/org/freedesktop/secrets/collection/login, true)", path, ok)
	}
	if path, ok := parseBusctlReadAlias(`o "/org/freedesktop/secrets/collection/Work"` + "\n"); !ok || path != "/org/freedesktop/secrets/collection/Work" {
		t.Fatalf("parseBusctlReadAlias(Work) = (%q, %v), want (/org/freedesktop/secrets/collection/Work, true)", path, ok)
	}
	if _, ok := parseBusctlReadAlias(`o "relative"`); ok {
		t.Fatal("parseBusctlReadAlias should reject non-path")
	}
	if _, ok := parseBusctlReadAlias(`o "/" "extra"` + "\n"); ok {
		t.Fatal("parseBusctlReadAlias should reject trailing fields")
	}
	if _, ok := parseBusctlReadAlias("b true\n"); ok {
		t.Fatal("parseBusctlReadAlias should reject non-object-path signature")
	}
	if cols, ok := parseBusctlCollections("ao 0\n"); !ok || len(cols) != 0 {
		t.Fatalf("parseBusctlCollections(empty) = (%q, %v), want ([], true)", cols, ok)
	}
	if cols, ok := parseBusctlCollections(`ao 2 "/org/freedesktop/secrets/collection/session" "/org/freedesktop/secrets/collection/login"` + "\n"); !ok || !slices.Equal(cols, []string{"/org/freedesktop/secrets/collection/session", "/org/freedesktop/secrets/collection/login"}) {
		t.Fatalf("parseBusctlCollections(session+login) = (%q, %v), want ([session, login], true)", cols, ok)
	}
	if _, ok := parseBusctlCollections(`ao 2 "/org/freedesktop/secrets/collection/session"` + "\n"); ok {
		t.Fatal("parseBusctlCollections should reject mismatched element count")
	}
	if _, ok := parseBusctlCollections(`as 1 "/org/freedesktop/secrets/collection/login"` + "\n"); ok {
		t.Fatal("parseBusctlCollections should reject non-object-path-array signature")
	}
	if _, ok := parseBusctlCollections(`ao 1 "relative"` + "\n"); ok {
		t.Fatal("parseBusctlCollections should reject non-path element")
	}
	if !parseDbusSendNameHasOwner("method return time=1\n   boolean true\n") {
		t.Fatal("parseDbusSendNameHasOwner should accept boolean true")
	}
	if parseDbusSendNameHasOwner("method return time=1\n   boolean false\n") {
		t.Fatal("parseDbusSendNameHasOwner should reject boolean false")
	}
	if !parseDbusSendListActivatableNames("method return\n   array [\n      string \"org.freedesktop.secrets\"\n   ]\n") {
		t.Fatal("parseDbusSendListActivatableNames should find org.freedesktop.secrets")
	}
	if parseDbusSendListActivatableNames("method return\n   array [\n      string \"org.freedesktop.systemd1\"\n   ]\n") {
		t.Fatal("parseDbusSendListActivatableNames should reject absent service")
	}
	if path, ok := parseDbusSendReadAlias("method return time=1\n   object path \"/\"\n"); !ok || path != "/" {
		t.Fatalf("parseDbusSendReadAlias(/) = (%q, %v), want (/, true)", path, ok)
	}
	if path, ok := parseDbusSendReadAlias("method return time=1\n   object path \"/org/freedesktop/secrets/collection/login\"\n"); !ok || path != "/org/freedesktop/secrets/collection/login" {
		t.Fatalf("parseDbusSendReadAlias(login) = (%q, %v), want (/org/freedesktop/secrets/collection/login, true)", path, ok)
	}
	if _, ok := parseDbusSendReadAlias("method return time=1\n   string \"/\"\n"); ok {
		t.Fatal("parseDbusSendReadAlias should reject non-object-path")
	}
	if cols, ok := parseDbusSendCollections("method return time=1\n   variant       array [\n   ]\n"); !ok || len(cols) != 0 {
		t.Fatalf("parseDbusSendCollections(empty multiline) = (%q, %v), want ([], true)", cols, ok)
	}
	if cols, ok := parseDbusSendCollections("method return time=1\n   variant       array []\n"); !ok || len(cols) != 0 {
		t.Fatalf("parseDbusSendCollections(empty inline) = (%q, %v), want ([], true)", cols, ok)
	}
	if cols, ok := parseDbusSendCollections("method return time=1\n   variant       array [\n      object path \"/org/freedesktop/secrets/collection/session\"\n      object path \"/org/freedesktop/secrets/collection/login\"\n   ]\n"); !ok || !slices.Equal(cols, []string{"/org/freedesktop/secrets/collection/session", "/org/freedesktop/secrets/collection/login"}) {
		t.Fatalf("parseDbusSendCollections(session+login) = (%q, %v), want ([session, login], true)", cols, ok)
	}
	if _, ok := parseDbusSendCollections("method return time=1\n   variant       array [\n      object path \"/org/freedesktop/secrets/collection/session\"\n"); ok {
		t.Fatal("parseDbusSendCollections should reject unclosed array")
	}
	if _, ok := parseDbusSendCollections("method return time=1\n   variant       array [\n      string \"/org/freedesktop/secrets/collection/login\"\n   ]\n"); ok {
		t.Fatal("parseDbusSendCollections should reject non-object-path element")
	}
	if _, ok := parseDbusSendCollections("method return time=1\n   variant       boolean true\n"); ok {
		t.Fatal("parseDbusSendCollections should reject non-array variant")
	}
}

// TestProbeLinuxSecretServiceAvailable puts a scripted busctl or dbus-send on
// PATH. Only an unreachable bus, a definite "not there", or a confirmed absence
// of both the "default" alias and the "login" collection may report false; a
// slow, malformed, or half-answering bus says nothing about the keyring.
func TestProbeLinuxSecretServiceAvailable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the probe only runs on Linux and the fakes are shell scripts")
	}

	oldTimeout := antigravitySecretServiceProbeTimeout
	t.Cleanup(func() { antigravitySecretServiceProbeTimeout = oldTimeout })

	const (
		unreachable = "echo 'connection refused' >&2; exit 1"
		slow        = "exec /bin/sleep 30"
		malformed   = "echo 'unexpected output'"
		unexpected  = "echo 'unexpected probe call' >&2; exit 97"
	)
	clis := []struct {
		name, notOwned, owned, listWithout, listWith string
		aliasRoot, aliasLogin, aliasCustom           string
		colsEmpty, colsSessionOnly, colsWithLogin    string
	}{
		{
			name:            "busctl",
			notOwned:        "echo 'b false'",
			owned:           "echo 'b true'",
			listWithout:     `echo 'as 1 "org.freedesktop.systemd1"'`,
			listWith:        `echo 'as 1 "org.freedesktop.secrets"'`,
			aliasRoot:       `echo 'o "/"'`,
			aliasLogin:      `echo 'o "/org/freedesktop/secrets/collection/login"'`,
			aliasCustom:     `echo 'o "/org/freedesktop/secrets/collection/Work"'`,
			colsEmpty:       "echo 'ao 0'",
			colsSessionOnly: `echo 'ao 1 "/org/freedesktop/secrets/collection/session"'`,
			colsWithLogin:   `echo 'ao 2 "/org/freedesktop/secrets/collection/session" "/org/freedesktop/secrets/collection/login"'`,
		},
		{
			name:            "dbus-send",
			notOwned:        "echo '   boolean false'",
			owned:           "echo '   boolean true'",
			listWithout:     `echo '      string "org.freedesktop.systemd1"'`,
			listWith:        `echo '      string "org.freedesktop.secrets"'`,
			aliasRoot:       `echo '   object path "/"'`,
			aliasLogin:      `echo '   object path "/org/freedesktop/secrets/collection/login"'`,
			aliasCustom:     `echo '   object path "/org/freedesktop/secrets/collection/Work"'`,
			colsEmpty:       "printf '   variant       array [\\n   ]\\n'",
			colsSessionOnly: "printf '   variant       array [\\n      object path \"/org/freedesktop/secrets/collection/session\"\\n   ]\\n'",
			colsWithLogin:   "printf '   variant       array [\\n      object path \"/org/freedesktop/secrets/collection/session\"\\n      object path \"/org/freedesktop/secrets/collection/login\"\\n   ]\\n'",
		},
	}
	for _, cli := range clis {
		// One script per CLI, answering from the probe's environment: macOS
		// scans every new executable, which would dominate the test's runtime.
		bin := t.TempDir()
		writeTestExecutable(t, filepath.Join(bin, cli.name), []byte(`#!/bin/sh
case "$*" in
*NameHasOwner*) eval "$FAKE_NAME_HAS_OWNER" ;;
*ListActivatableNames*) eval "$FAKE_LIST_NAMES" ;;
*ReadAlias*) eval "$FAKE_READ_ALIAS" ;;
*Collections*) eval "$FAKE_COLLECTIONS" ;;
*) echo "unexpected args: $*" >&2; exit 2 ;;
esac
`))
		tests := []struct {
			name         string
			nameHasOwner string
			listNames    string
			readAlias    string
			collections  string
			want         bool
		}{
			{"owned with default login", cli.owned, unexpected, cli.aliasLogin, unexpected, true},
			{"owned with custom default collection", cli.owned, unexpected, cli.aliasCustom, unexpected, true},
			{"activatable with default login", cli.notOwned, cli.listWith, cli.aliasLogin, unexpected, true},
			{"owned with missing default and session-only collections", cli.owned, unexpected, cli.aliasRoot, cli.colsSessionOnly, false},
			{"owned with missing default and empty collections", cli.owned, unexpected, cli.aliasRoot, cli.colsEmpty, false},
			{"activatable with missing default and session-only collections", cli.notOwned, cli.listWith, cli.aliasRoot, cli.colsSessionOnly, false},
			{"owned with missing default but login collection present", cli.owned, unexpected, cli.aliasRoot, cli.colsWithLogin, true},
			{"activatable with missing default but login collection present", cli.notOwned, cli.listWith, cli.aliasRoot, cli.colsWithLogin, true},
			{"confirmed absent", cli.notOwned, cli.listWithout, unexpected, unexpected, false},
			{"bus unreachable", unreachable, unexpected, unexpected, unexpected, false},
			{"NameHasOwner times out", slow, cli.listWithout, unexpected, unexpected, true},
			{"ListActivatableNames fails", cli.notOwned, unreachable, unexpected, unexpected, true},
			{"ListActivatableNames times out", cli.notOwned, slow, unexpected, unexpected, true},
			{"ReadAlias fails", cli.owned, unexpected, unreachable, unexpected, true},
			{"ReadAlias times out", cli.owned, unexpected, slow, unexpected, true},
			{"ReadAlias malformed", cli.owned, unexpected, malformed, unexpected, true},
			{"Collections fails", cli.owned, unexpected, cli.aliasRoot, unreachable, true},
			{"Collections times out", cli.owned, unexpected, cli.aliasRoot, slow, true},
			{"Collections malformed", cli.owned, unexpected, cli.aliasRoot, malformed, true},
		}
		for _, tt := range tests {
			t.Run(cli.name+"/"+tt.name, func(t *testing.T) {
				t.Setenv("PATH", bin)
				// Generous unless the case is about the timeout, so a loaded
				// machine cannot turn a prompt answer into a timed-out one.
				antigravitySecretServiceProbeTimeout = 30 * time.Second
				if tt.nameHasOwner == slow || tt.listNames == slow || tt.readAlias == slow || tt.collections == slow {
					antigravitySecretServiceProbeTimeout = 200 * time.Millisecond
				}

				env := []string{
					"DBUS_SESSION_BUS_ADDRESS=unix:path=/fake",
					"FAKE_NAME_HAS_OWNER=" + tt.nameHasOwner,
					"FAKE_LIST_NAMES=" + tt.listNames,
					"FAKE_READ_ALIAS=" + tt.readAlias,
					"FAKE_COLLECTIONS=" + tt.collections,
				}
				if got := probeLinuxSecretServiceAvailable(env); got != tt.want {
					t.Fatalf("probeLinuxSecretServiceAvailable = %v, want %v", got, tt.want)
				}
			})
		}
	}
}

func TestAntigravitySubprocessesForceFileTokenStorageOnHeadlessLinux(t *testing.T) {
	oldGOOS := antigravityGOOS
	oldProbe := antigravitySecretServiceAvailable
	t.Cleanup(func() {
		antigravityGOOS = oldGOOS
		antigravitySecretServiceAvailable = oldProbe
	})
	antigravityGOOS = "linux"

	home := t.TempDir()
	createAntigravityUnifiedTokenFile(t, home)

	tests := []struct {
		name            string
		secretAvailable bool
		explicit        string
		wantForce       []string
		launch          func(t *testing.T, record string)
	}{
		{
			name:            "Execute headless Linux injects force file storage",
			secretAvailable: false,
			wantForce:       []string{"true"},
			launch:          launchFakeAntigravityExecute,
		},
		{
			name:            "Execute desktop Linux leaves force file storage unset",
			secretAvailable: true,
			wantForce:       nil,
			launch:          launchFakeAntigravityExecute,
		},
		{
			name:            "Execute preserves explicit false",
			secretAvailable: false,
			explicit:        "false",
			wantForce:       []string{"false"},
			launch:          launchFakeAntigravityExecute,
		},
		{
			name:            "discoverAntigravityModels headless Linux injects force file storage",
			secretAvailable: false,
			wantForce:       []string{"true"},
			launch:          launchFakeAntigravityModels,
		},
		{
			name:            "antigravityHelp headless Linux injects force file storage",
			secretAvailable: false,
			wantForce:       []string{"true"},
			launch:          launchFakeAntigravityHelp,
		},
		{
			name:            "probeAntigravityRateLimits headless Linux injects force file storage",
			secretAvailable: false,
			wantForce:       []string{"true"},
			launch:          launchFakeAntigravityRateLimits,
		},
		{
			name:            "probeAntigravityRateLimits preserves explicit false",
			secretAvailable: false,
			explicit:        "false",
			wantForce:       []string{"false"},
			launch:          launchFakeAntigravityRateLimits,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearAntigravityAutoUpdateEnv(t)
			clearAntigravityForceFileTokenStorageEnv(t)
			t.Setenv("HOME", home)
			if tt.explicit != "" {
				t.Setenv(antigravityForceFileTokenStorageKey, tt.explicit)
			}
			antigravitySecretServiceAvailable = func([]string) bool { return tt.secretAvailable }

			record := filepath.Join(t.TempDir(), "agy.jsonl")
			t.Setenv(antigravityHelperEnv, record)

			tt.launch(t, record)

			invocations := readFakeAntigravityInvocations(t, record)
			if len(invocations) == 0 {
				t.Fatalf("fake agy recorded 0 invocations")
			}
			for _, inv := range invocations {
				if !slices.Equal(inv.ForceFileTokenStorage, tt.wantForce) {
					t.Errorf("fake agy %q saw %s=%q, want %q", inv.Args, antigravityForceFileTokenStorageKey, inv.ForceFileTokenStorage, tt.wantForce)
				}
			}
		})
	}
}

func launchFakeAntigravityRateLimits(t *testing.T, record string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	snap, err := probeAntigravityRateLimits(ctx, NewCommand(os.Args[0], nil))
	if err != nil {
		t.Fatalf("probeAntigravityRateLimits: %v", err)
	}
	if snap == nil || len(snap.Windows) == 0 {
		t.Fatalf("probeAntigravityRateLimits returned empty snapshot: %+v", snap)
	}
}
