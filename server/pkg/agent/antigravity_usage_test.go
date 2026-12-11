package agent

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Output of `agy usage --json` from agy 1.5.29, with the prose shortened.
const antigravityUsageJSON = `{"conversation_id":"","status":"SUCCESS","response":"Gemini Models\tWeekly Limit Remaining\t78%\t2026-12-17T04:34:10Z\n","duration_seconds":0,"num_turns":0,"usage":{"input_tokens":0,"output_tokens":0,"thinking_tokens":0,"cache_read_tokens":0,"total_tokens":0},"command":{"name":"usage","data":{"description":"Within each group, models share a weekly limit and a 5-hour limit.","groups":[{"name":"Gemini Models","description":"Models within this group: Gemini 4 Neon","buckets":[{"id":"gemini-weekly","name":"Weekly Limit Remaining","description":"You have used some of your weekly limit.","window":"weekly","remaining_fraction":0.78091961145401,"reset_time":"2026-12-17T04:34:10Z"},{"id":"gemini-5h","name":"Five Hour Limit Remaining","description":"You have used some of your 5-hour limit.","window":"5h","remaining_fraction":0.981506884098053,"reset_time":"2026-12-11T21:31:00Z"}]},{"name":"Claude and GPT models","description":"Models within this group: Claude Opus 5.5, Claude Sonnet 5.5","buckets":[{"id":"3p-weekly","name":"Weekly Limit Remaining","window":"weekly","remaining_fraction":1},{"id":"3p-5h","name":"Five Hour Limit Remaining","window":"5h","remaining_fraction":1}]}]}}}`

func TestParseAntigravityUsageKeepsPoolsApart(t *testing.T) {
	windows, err := parseAntigravityUsage([]byte(antigravityUsageJSON))
	if err != nil {
		t.Fatal(err)
	}
	want := []struct {
		kind    string
		used    float64
		minutes int64
		reset   string
		pool    string
	}{
		{RateLimitWindowSessionGemini, 1.849, 300, "2026-12-11T21:31:00Z", "Gemini Models"},
		{RateLimitWindowWeeklyGemini, 21.908, 10080, "2026-12-17T04:34:10Z", "Gemini Models"},
		// agy's own spelling, lowercase "models" included.
		{RateLimitWindowSessionThirdParty, 0, 300, "", "Claude and GPT models"},
		{RateLimitWindowWeeklyThirdParty, 0, 10080, "", "Claude and GPT models"},
	}
	if len(windows) != len(want) {
		t.Fatalf("windows = %+v", windows)
	}
	for i, w := range want {
		got := windows[i]
		if got.Kind != w.kind || got.WindowMinutes != w.minutes || got.Pool != w.pool {
			t.Fatalf("window %d = %+v, want %s", i, got, w.kind)
		}
		if got.UsedPercent == nil || *got.UsedPercent < w.used-0.001 || *got.UsedPercent > w.used+0.001 {
			t.Fatalf("%s used = %v, want %v", w.kind, got.UsedPercent, w.used)
		}
		reset := ""
		if got.ResetsAt != nil {
			reset = got.ResetsAt.Format(time.RFC3339)
		}
		if reset != w.reset {
			t.Fatalf("%s reset = %q, want %q", w.kind, reset, w.reset)
		}
	}
}

func TestParseAntigravityUsageUnknownIsNotZeroOrFull(t *testing.T) {
	// agy omits remaining_fraction when it does not know it.
	partial := strings.Replace(antigravityUsageJSON, `"window":"5h","remaining_fraction":1`, `"window":"5h"`, 1)
	windows, err := parseAntigravityUsage([]byte(partial))
	if err != nil {
		t.Fatal(err)
	}
	if len(windows) != 4 || windows[2].Kind != RateLimitWindowSessionThirdParty || windows[2].UsedPercent != nil {
		t.Fatalf("windows = %+v, want an unknown third-party session window", windows)
	}

	// A group without a name leaves the pool for the UI to name.
	unnamed := strings.Replace(antigravityUsageJSON, `"name":"Gemini Models",`, ``, 1)
	windows, err = parseAntigravityUsage([]byte(unnamed))
	if err != nil {
		t.Fatal(err)
	}
	if windows[0].Pool != "" || windows[2].Pool != "Claude and GPT models" {
		t.Fatalf("windows = %+v, want only the named group to carry a pool", windows)
	}

	for name, out := range map[string]string{
		"nothing known":   `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"buckets":[{"id":"gemini-5h"},{"id":"3p-5h","remaining_fraction":7}]}]}}}`,
		"unknown buckets": `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"buckets":[{"id":"video-daily","remaining_fraction":0.5}]}]}}}`,
		"failed command":  strings.Replace(antigravityUsageJSON, `"SUCCESS"`, `"ERROR"`, 1),
		"not json":        "Gemini Models\tWeekly Limit Remaining\t78%",
		"empty":           "",
	} {
		if windows, err := parseAntigravityUsage([]byte(out)); err == nil {
			t.Errorf("%s: windows = %+v, want an error", name, windows)
		}
	}
}

func TestSupportsAntigravityRateLimits(t *testing.T) {
	for _, tc := range []struct {
		version string
		builtin bool
		want    bool
	}{
		{"1.5.28", true, true},
		{"1.6.0", true, true},
		{"1.5.27", true, false}, // unknown quota still read as 0 remaining
		{"", true, false},
		{"1.5.29", false, false}, // a wrapper may treat `usage` as a prompt
	} {
		if got := SupportsAntigravityRateLimits(Config{CLIVersion: tc.version, BuiltinRuntime: tc.builtin}); got != tc.want {
			t.Errorf("version %q builtin %v = %v, want %v", tc.version, tc.builtin, got, tc.want)
		}
	}
}

func TestReadAntigravityRateLimitsRunsUsageCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("uses a shell script fixture")
	}
	dir := t.TempDir()
	argsFile := filepath.Join(dir, "args")
	if err := os.WriteFile(filepath.Join(dir, "usage.json"), []byte(antigravityUsageJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(dir, "agy")
	writeTestExecutable(t, fake, []byte(`#!/bin/sh
printf '%s\n' "$*" >> "$AGY_DIR/args"
if [ -n "$AGY_SIGNED_OUT" ]; then
  echo 'Error: Please sign in to view account usage.' >&2
  exit 1
fi
cat "$AGY_DIR/usage.json"
`))
	cfg := Config{
		ExecutablePath: fake, CLIVersion: "1.5.29", BuiltinRuntime: true,
		Env: map[string]string{"AGY_DIR": dir}, Logger: slog.Default(),
	}
	snapshot, err := ReadAntigravityRateLimits(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(snapshot.Windows) != 4 || snapshot.ObservedAt.IsZero() {
		t.Fatalf("snapshot = %+v", snapshot)
	}

	cfg.Env["AGY_SIGNED_OUT"] = "1"
	if _, err := ReadAntigravityRateLimits(context.Background(), cfg); err == nil {
		t.Fatal("a signed-out account must be an error, not empty limits")
	}

	cfg.CLIVersion = "1.5.21"
	if _, err := ReadAntigravityRateLimits(context.Background(), cfg); !errors.Is(err, ErrRateLimitsUnsupported) {
		t.Fatalf("err = %v, want ErrRateLimitsUnsupported", err)
	}
	args, err := os.ReadFile(argsFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(args); got != "usage --json\nusage --json\n" {
		t.Fatalf("agy was run with %q", got)
	}
}
