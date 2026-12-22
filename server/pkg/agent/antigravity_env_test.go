package agent

import (
	"context"
	"encoding/json"
	"fmt"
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
	Args       []string `json:"args"`
	AutoUpdate []string `json:"auto_update"`
}

// runFakeAntigravity is dispatched from TestMain when the test binary runs
// with agy's argv, which the testing flag parser must never see.
func runFakeAntigravity(record string) {
	args := os.Args[1:]
	var autoUpdate []string
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		if strings.EqualFold(key, "AGY_CLI_DISABLE_AUTO_UPDATE") {
			autoUpdate = append(autoUpdate, value)
		}
	}
	line, err := json.Marshal(fakeAntigravityInvocation{Args: args, AutoUpdate: autoUpdate})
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
	case slices.Contains(args, "--help"):
		fmt.Println("Usage: agy [options]\n  --disable-slash-commands  do not expand /skills")
	case slices.Contains(args, "--version"):
		fmt.Println("1.6.2")
	default:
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

	if got, want := antigravityEnv([]string{"PATH=/bin"}), []string{"PATH=/bin", "AGY_CLI_DISABLE_AUTO_UPDATE=true"}; !slices.Equal(got, want) {
		t.Fatalf("antigravityEnv without the key = %q, want %q", got, want)
	}
	if got, want := antigravityEnv([]string{"PATH=/bin", "AGY_CLI_DISABLE_AUTO_UPDATE=false"}), []string{"PATH=/bin", "AGY_CLI_DISABLE_AUTO_UPDATE=false"}; !slices.Equal(got, want) {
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
		wantFirstArg   string
		wantAutoUpdate []string
		launch         func(t *testing.T, record string)
	}{
		{
			name:           "Execute",
			wantFirstArg:   "-p",
			wantAutoUpdate: []string{"true"},
			launch:         launchFakeAntigravityExecute,
		},
		{
			name:           "Execute keeps an explicit false",
			explicit:       "false",
			wantFirstArg:   "-p",
			wantAutoUpdate: []string{"false"},
			launch:         launchFakeAntigravityExecute,
		},
		{
			name:           "discoverAntigravityModels",
			wantFirstArg:   "models",
			wantAutoUpdate: []string{"true"},
			launch:         launchFakeAntigravityModels,
		},
		{
			name:           "antigravityHelp",
			wantFirstArg:   "--help",
			wantAutoUpdate: []string{"true"},
			launch:         launchFakeAntigravityHelp,
		},
		{
			name:           "DetectVersion",
			wantFirstArg:   "--version",
			wantAutoUpdate: []string{"true"},
			launch:         launchFakeAntigravityVersionProbe,
		},
		{
			name:           "DetectVersion keeps an explicit false",
			explicit:       "false",
			wantFirstArg:   "--version",
			wantAutoUpdate: []string{"false"},
			launch:         launchFakeAntigravityVersionProbe,
		},
		{
			name:           "DetectVersion for another provider's command adds nothing",
			wantFirstArg:   "--version",
			wantAutoUpdate: nil,
			launch: func(t *testing.T, record string) {
				launchFakeAntigravityDetectVersion(t, NewCommand(os.Args[0], nil))
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearAntigravityAutoUpdateEnv(t)
			if tt.explicit != "" {
				t.Setenv("AGY_CLI_DISABLE_AUTO_UPDATE", tt.explicit)
			}
			record := filepath.Join(t.TempDir(), "agy.jsonl")
			t.Setenv(antigravityHelperEnv, record)

			tt.launch(t, record)

			invocations := readFakeAntigravityInvocations(t, record)
			if len(invocations) != 1 {
				t.Fatalf("fake agy recorded %d invocations (%+v), want 1", len(invocations), invocations)
			}
			got := invocations[0]
			if len(got.Args) == 0 || got.Args[0] != tt.wantFirstArg {
				t.Errorf("fake agy argv = %q, want it to start with %q", got.Args, tt.wantFirstArg)
			}
			if !slices.Equal(got.AutoUpdate, tt.wantAutoUpdate) {
				t.Errorf("fake agy saw AGY_CLI_DISABLE_AUTO_UPDATE=%q, want %q", got.AutoUpdate, tt.wantAutoUpdate)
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
