package agent

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestSupportsRateLimitProbe_OfficialCLIOnly(t *testing.T) {
	for _, provider := range []string{"codex", "antigravity", "grok"} {
		if !SupportsRateLimitProbe(provider) {
			t.Fatalf("expected SupportsRateLimitProbe(%q) = true", provider)
		}
	}
	for _, provider := range []string{"claude", "kimi", "copilot", "cursor", "opencode"} {
		if SupportsRateLimitProbe(provider) {
			t.Fatalf("expected SupportsRateLimitProbe(%q) = false (no ambient OAuth/internal-API probing)", provider)
		}
		snap, err := ProbeRateLimits(context.Background(), provider, Command{})
		if err != nil || snap != nil {
			t.Fatalf("ProbeRateLimits(%q) = (%+v, %v), want (nil, nil)", provider, snap, err)
		}
	}
}

func TestParseAntigravityUsageStdout(t *testing.T) {
	now := time.Date(2026, 12, 18, 1, 0, 0, 0, time.UTC)
	stdout := []byte("debug log line\n" + `{
		"status": "SUCCESS",
		"command": {
			"name": "usage",
			"data": {
				"groups": [
					{
						"name": "Gemini Pro",
						"buckets": [
							{"id": "gem-5h", "name": "5h", "window": "5h", "remaining_fraction": 0.65, "reset_time": "2026-12-18T05:00:00Z"},
							{"id": "gem-7d", "name": "Weekly", "window": "weekly", "remaining_fraction": 0.20, "reset_time": "2026-12-23T00:00:00Z"},
							{"id": "gem-off", "name": "Off", "window": "5h", "remaining_fraction": 1.0, "disabled": true}
						]
					},
					{
						"name": "Claude / GPT",
						"buckets": [
							{"id": "3p-5h", "window": "5h", "remaining_fraction": 0.0, "reset_time": "2026-12-18T03:00:00Z"}
						]
					},
					{
						"name": "Unused Model",
						"buckets": [
							{"id": "unused-5h", "window": "5h", "remaining_fraction": 1.0, "reset_time": "0001-01-01T00:00:00Z"}
						]
					},
					{
						"name": "Epoch Model",
						"buckets": [
							{"id": "epoch-5h", "window": "5h", "remaining_fraction": 1.0, "reset_time": "1970-01-01T00:00:00Z"}
						]
					}
				]
			}
		}
	}`)
	snap, ranTurn, err := parseAntigravityUsageStdout(stdout, now)
	if err != nil || ranTurn {
		t.Fatalf("err=%v ranTurn=%v", err, ranTurn)
	}
	if snap == nil || len(snap.Windows) != 5 {
		t.Fatalf("snap = %+v", snap)
	}
	// Disabled bucket must be excluded; remaining_fraction 0.0 becomes 100% used rejected;
	// zero/epoch timestamps normalize to nil so unused 100%-remaining windows do not appear reset.
	foundRejected := false
	foundUnusedNilReset := false
	foundEpochNilReset := false
	for _, w := range snap.Windows {
		if w.Label == "Claude / GPT" && *w.UsedPercent == 100 && w.Status == RateLimitStatusRejected {
			foundRejected = true
		}
		if w.Label == "Unused Model" && *w.UsedPercent == 0 && w.ResetsAt == nil {
			foundUnusedNilReset = true
		}
		if w.Label == "Epoch Model" && *w.UsedPercent == 0 && w.ResetsAt == nil {
			foundEpochNilReset = true
		}
	}
	if !foundRejected || !foundUnusedNilReset || !foundEpochNilReset {
		t.Fatalf("expected rejected + nil-reset unused/epoch buckets in %+v", snap.Windows)
	}

	// Safety guard: any conversation_id or num_turns must trigger ranTurn.
	_, ranTurn, _ = parseAntigravityUsageStdout([]byte(`{"status":"SUCCESS","num_turns":1,"conversation_id":"abc"}`), now)
	if !ranTurn {
		t.Fatalf("expected ranTurn=true when model turn evidence is present")
	}

	// A later line reporting a model turn must still reject an earlier SUCCESS
	// usage line so the runtime is permanently skipped.
	multiLine := []byte(
		`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Pro","buckets":[{"id":"b1","window":"5h","remaining_fraction":0.8}]}]}}}` + "\n" +
			`{"status":"SUCCESS","num_turns":1}` + "\n",
	)
	snap, ranTurn, err = parseAntigravityUsageStdout(multiLine, now)
	if err != nil || !ranTurn || snap != nil {
		t.Fatalf("multi-line with trailing num_turns: got (snap=%+v, ranTurn=%v, err=%v), want (nil, true, nil)", snap, ranTurn, err)
	}

	// Also catch conversation_id in a trailing pretty-printed object.
	trailingConv := []byte(
		`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Pro","buckets":[{"id":"b1","window":"5h","remaining_fraction":0.8}]}]}}}` + "\n" +
			"{\n  \"conversation_id\": \"conv-1\"\n}\n",
	)
	snap, ranTurn, err = parseAntigravityUsageStdout(trailingConv, now)
	if err != nil || !ranTurn || snap != nil {
		t.Fatalf("trailing conversation_id: got (snap=%+v, ranTurn=%v, err=%v), want (nil, true, nil)", snap, ranTurn, err)
	}
}

func TestParseGrokUsageStdout(t *testing.T) {
	now := time.Date(2026, 12, 18, 1, 0, 0, 0, time.UTC)
	snap, err := parseGrokUsageStdout([]byte(`{"status":"ok","plan":"supergrok","period":"weekly","usedPercent":64,"resetsAt":"2026-12-22T00:00:00Z"}`), now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if snap == nil || snap.PlanType != "supergrok" || len(snap.Windows) != 1 {
		t.Fatalf("snap = %+v", snap)
	}
	if snap.Windows[0].Kind != RateLimitWindowWeekly || *snap.Windows[0].UsedPercent != 64 {
		t.Fatalf("window = %+v", snap.Windows[0])
	}
}

func TestSemverAtLeast(t *testing.T) {
	if !semverAtLeast("agy 1.5.22 (build 9)", 1, 5, 22) {
		t.Fatalf("expected 1.5.22 >= 1.5.22")
	}
	if semverAtLeast("agy 1.1.10", 1, 1, 11) {
		t.Fatalf("expected 1.1.10 < 1.1.11")
	}
}

func TestProbeTimeoutReapsProcessTreePromptly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell process-group test")
	}

	// Child spawns a background descendant that inherits stdout and sleeps 2s.
	// With a 100ms timeout, both runProbeCommand and probeCodexRateLimits must
	// reap the process group and unblock pipe reads well under 500ms.
	t.Run("runProbeCommand", func(t *testing.T) {
		start := time.Now()
		_, _, err := runProbeCommand(context.Background(), 100*time.Millisecond, nil, Command{Path: "/bin/sh"}, "-c", "sleep 2 & wait")
		elapsed := time.Since(start)
		if err == nil {
			t.Fatal("expected timeout error")
		}
		if elapsed > 500*time.Millisecond {
			t.Fatalf("runProbeCommand took %v on 100ms timeout (grandchild held pipe open)", elapsed)
		}
	})

	t.Run("probeCodexRateLimits", func(t *testing.T) {
		t.Setenv("OPENAI_API_KEY", "")
		script := filepath.Join(t.TempDir(), "fake-codex")
		if err := os.WriteFile(script, []byte("#!/bin/sh\nsleep 2 &\nwait\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
		defer cancel()
		start := time.Now()
		_, err := probeCodexRateLimits(ctx, Command{Path: script})
		elapsed := time.Since(start)
		if err == nil {
			t.Fatal("expected timeout error")
		}
		if elapsed > 500*time.Millisecond {
			t.Fatalf("probeCodexRateLimits took %v on 100ms timeout (grandchild held stdout open)", elapsed)
		}
	})
}

func TestProbeAntigravityRateLimits_OverflowTriggersPermanentSkip(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script test")
	}
	usageLine := `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Pro","buckets":[{"id":"b1","window":"5h","remaining_fraction":0.8}]}]}}}`
	padding513K := strings.Repeat("x", 513*1024)
	script := filepath.Join(t.TempDir(), "fake-agy")
	body := fmt.Sprintf(`#!/bin/sh
if [ "$1" = "--version" ]; then
  echo "agy 1.5.22"
  exit 0
fi
printf '%%s\n' '%s'
printf '%%s\n' '%s'
printf '%%s\n' '{"status":"SUCCESS","num_turns":1}'
`, usageLine, padding513K)
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	snap, err := probeAntigravityRateLimits(context.Background(), Command{Path: script})
	if !errors.Is(err, ErrRateLimitProbePermanentSkip) || snap != nil {
		t.Fatalf("overflowed antigravity stdout = (%+v, %v), want (nil, ErrRateLimitProbePermanentSkip)", snap, err)
	}
}

func TestProbeAntigravityRateLimits_SkipsLegacyWhenSlashCommandsDisabled(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell script test")
	}

	makeFakeAgy := func(t *testing.T, binName, version, promptMarker string) string {
		t.Helper()
		usageJSON := `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Pro","buckets":[{"id":"b1","window":"5h","remaining_fraction":0.75}]}]}}}`
		binDir := t.TempDir()
		script := filepath.Join(binDir, binName)
		body := fmt.Sprintf(`#!/bin/sh
for arg in "$@"; do
  case "$arg" in
    --version)
      echo "agy %s"
      exit 0
      ;;
    -p)
      echo "called" > '%s'
      printf '%%s\n' '%s'
      exit 0
      ;;
    usage)
      printf '%%s\n' '%s'
      exit 0
      ;;
  esac
done
exit 1
`, version, promptMarker, usageJSON, usageJSON)
		if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		return script
	}

	// Legacy versions (< 1.5.22) must NEVER invoke `-p /usage` when slash
	// commands are disabled via flags, settings.json, or any custom command/profile.
	for _, tc := range []struct {
		name         string
		binName      string
		version      string
		prefix       []string
		custom       bool
		settingsJSON string
	}{
		{
			name:    "1.2.11 bare --disable-slash-commands",
			binName: "agy",
			version: "1.2.11",
			prefix:  []string{"--disable-slash-commands"},
		},
		{
			name:    "1.5.21 --disable-slash-commands=true",
			binName: "agy",
			version: "1.5.21",
			prefix:  []string{"--disable-slash-commands=true"},
		},
		{
			name:    "1.5.21 inline --settings disableSlashCommands",
			binName: "agy",
			version: "1.5.21",
			prefix:  []string{"--settings", `{"disableSlashCommands":true}`},
		},
		{
			name:    "1.5.21 custom profile wrapper named agy",
			binName: "agy",
			version: "1.5.21",
			custom:  true,
		},
		{
			name:         "1.5.21 user settings.json disableSlashCommands=true",
			binName:      "agy",
			version:      "1.5.21",
			settingsJSON: `{"disableSlashCommands": true}`,
		},
		{
			name:         "1.5.21 malformed user settings.json fails closed",
			binName:      "agy",
			version:      "1.5.21",
			settingsJSON: `{invalid json`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			if tc.settingsJSON != "" {
				dir := filepath.Join(home, ".gemini", "antigravity-cli")
				if err := os.MkdirAll(dir, 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(tc.settingsJSON), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			marker := filepath.Join(t.TempDir(), "prompt-called")
			script := makeFakeAgy(t, tc.binName, tc.version, marker)
			t.Setenv("PATH", filepath.Dir(script)+string(os.PathListSeparator)+os.Getenv("PATH"))
			cmd := Command{Path: script, Prefix: tc.prefix}
			if tc.custom {
				cmd = cmd.WithCustomProfile()
			}
			snap, err := probeAntigravityRateLimits(context.Background(), cmd)
			if !errors.Is(err, ErrRateLimitProbePermanentSkip) || snap != nil {
				t.Fatalf("got (%+v, %v), want (nil, ErrRateLimitProbePermanentSkip)", snap, err)
			}
			if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
				t.Fatalf("legacy -p /usage was invoked despite unsafe legacy configuration")
			}
		})
	}

	// Built-in agy (< 1.5.22) with default clean settings still works on -p /usage.
	t.Run("1.5.21 built-in agy with clean settings uses legacy -p /usage", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		marker := filepath.Join(t.TempDir(), "prompt-called")
		script := makeFakeAgy(t, "agy", "1.5.21", marker)
		t.Setenv("PATH", filepath.Dir(script)+string(os.PathListSeparator)+os.Getenv("PATH"))
		snap, err := probeAntigravityRateLimits(context.Background(), Command{Path: script})
		if err != nil || snap == nil || len(snap.Windows) != 1 {
			t.Fatalf("built-in 1.5.21 clean settings = (%+v, %v), want 1 window", snap, err)
		}
		if _, statErr := os.Stat(marker); statErr != nil {
			t.Fatalf("expected built-in 1.5.21 to invoke -p /usage")
		}
	})

	// 1.5.22+ uses the dedicated `agy usage` subcommand and still works even
	// for custom profiles or when --disable-slash-commands and settings.json are set.
	t.Run("1.5.22+ still uses agy usage subcommand", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		dir := filepath.Join(home, ".gemini", "antigravity-cli")
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "settings.json"), []byte(`{"disableSlashCommands": true}`), 0o600); err != nil {
			t.Fatal(err)
		}
		marker := filepath.Join(t.TempDir(), "prompt-called")
		script := makeFakeAgy(t, "fake-agy", "1.5.22", marker)
		snap, err := probeAntigravityRateLimits(context.Background(), Command{
			Path:   script,
			Prefix: []string{"--disable-slash-commands=true"},
		}.WithCustomProfile())
		if err != nil || snap == nil || len(snap.Windows) != 1 {
			t.Fatalf("1.5.22+ with disableSlashCommands = (%+v, %v), want 1 window", snap, err)
		}
		if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
			t.Fatalf("1.5.22+ must use `usage` subcommand, not `-p`")
		}
	})
}
