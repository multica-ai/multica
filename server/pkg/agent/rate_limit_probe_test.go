package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestSupportsRateLimitProbe_OfficialCLIOnly(t *testing.T) {
	for _, provider := range []string{"codex", "antigravity", "grok", "omp"} {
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

// Grok Build pretty-prints `grok usage --json` across several lines.
func TestParseGrokUsageStdout_PrettyPrinted(t *testing.T) {
	now := time.Date(2026, 12, 18, 1, 0, 0, 0, time.UTC)
	const usage = `{
  "status": "ok",
  "plan": "Premium",
  "period": "weekly",
  "usedPercent": 27.5,
  "resetsAt": "2026-12-20T20:40:39Z",
  "payAsYouGo": {
    "mode": "unlimited",
    "usedCents": 0
  },
  "partialFailure": null
}
`
	for name, stdout := range map[string]string{
		"object only":           usage,
		"surrounding log lines": "INFO checking {quota}\n{\"level\":\"info\"}\n" + usage + "INFO done\n",
	} {
		t.Run(name, func(t *testing.T) {
			snap, err := parseGrokUsageStdout([]byte(stdout), now)
			if err != nil || snap == nil || len(snap.Windows) != 1 {
				t.Fatalf("got (%+v, %v), want one window", snap, err)
			}
			w := snap.Windows[0]
			if snap.PlanType != "Premium" || w.Kind != RateLimitWindowWeekly || *w.UsedPercent != 27.5 {
				t.Fatalf("snap = %+v, window = %+v", snap, w)
			}
			if want := time.Date(2026, 12, 20, 20, 40, 39, 0, time.UTC); w.ResetsAt == nil || !w.ResetsAt.Equal(want) {
				t.Fatalf("ResetsAt = %v, want %v", w.ResetsAt, want)
			}
		})
	}

	// A failed response must not yield a snapshot from an object nested in it.
	failed := "{\n  \"status\": \"error\",\n  \"cached\": {\"status\": \"ok\", \"usedPercent\": 5}\n}\n"
	if snap, err := parseGrokUsageStdout([]byte(failed), now); snap != nil || err != nil {
		t.Fatalf("failed response = (%+v, %v), want (nil, nil)", snap, err)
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

func TestProbeAntigravityRateLimits_RequiresNativeUsageSubcommand(t *testing.T) {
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

	// Any agy < 1.5.22 (built-in or wrapped) must skip permanently with zero `-p` calls.
	for _, ver := range []string{"1.1.11", "1.2.11", "1.5.21"} {
		t.Run("legacy_"+ver+"_skipped_with_zero_prompt_calls", func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			marker := filepath.Join(t.TempDir(), "prompt-called")
			script := makeFakeAgy(t, "agy", ver, marker)
			t.Setenv("PATH", filepath.Dir(script)+string(os.PathListSeparator)+os.Getenv("PATH"))

			snap, err := probeAntigravityRateLimits(context.Background(), Command{Path: script})
			if !errors.Is(err, ErrRateLimitProbePermanentSkip) || snap != nil {
				t.Fatalf("agy %s = (%+v, %v), want (nil, ErrRateLimitProbePermanentSkip)", ver, snap, err)
			}
			if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
				t.Fatalf("agy %s invoked -p /usage", ver)
			}
		})
	}

	// 1.5.22+ uses the dedicated `agy usage --output-format json` subcommand
	// cleanly even with --disable-slash-commands and settings.json disabled.
	t.Run("1.5.22+_uses_native_usage_subcommand", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("HOME", home)
		marker := filepath.Join(t.TempDir(), "prompt-called")
		script := makeFakeAgy(t, "agy", "1.5.22", marker)
		snap, err := probeAntigravityRateLimits(context.Background(), Command{
			Path:   script,
			Prefix: []string{"--disable-slash-commands=true"},
		})
		if err != nil || snap == nil || len(snap.Windows) != 1 {
			t.Fatalf("1.5.22+ = (%+v, %v), want 1 window", snap, err)
		}
		if _, statErr := os.Stat(marker); !os.IsNotExist(statErr) {
			t.Fatalf("1.5.22+ must use `usage` subcommand, not `-p`")
		}
	})
}

func TestParseAntigravityUsageStdout_TruncatesLabelsOnUTF8Boundary(t *testing.T) {
	now := time.Date(2026, 12, 18, 1, 0, 0, 0, time.UTC)
	// Case 1: 62 ASCII bytes + " · " (middle dot is 0xc2 0xb7) puts byte 63 on
	// the first byte of "·". Raw byte slicing label[:64] leaves invalid UTF-8
	// that encoding/json replaces with U+FFFD (3 bytes), expanding the decoded
	// label to 66 bytes and causing the server's maxRateLimitString (64) check
	// to reject the entire snapshot with 400.
	group62 := strings.Repeat("a", 62)
	// Case 2: 61 or 60 ASCII bytes + " · " puts byte 64 right after "·" or its
	// trailing space; truncation should drop the dangling separator too.
	group61 := strings.Repeat("b", 61)
	group60 := strings.Repeat("c", 60)
	// Case 3: 59 ASCII bytes + " · " + multi-byte bucket drops the partial
	// leading rune of the bucket name; drop the dangling separator as well.
	group59 := strings.Repeat("d", 59)
	// Case 4: truncation landing mid-bucket on a CJK bucket keeps the valid
	// prefix without dropping the bucket entirely.
	group50 := strings.Repeat("e", 50)
	// Case 5: 22 3-byte CJK characters (66 bytes) straddles byte 64.
	groupCJK := strings.Repeat("模", 22)

	payload, err := json.Marshal(map[string]any{
		"status": "SUCCESS",
		"command": map[string]any{
			"name": "usage",
			"data": map[string]any{
				"groups": []map[string]any{
					{
						"name": group62,
						"buckets": []map[string]any{
							{"id": "b1", "name": "5h", "window": "5h", "remaining_fraction": 0.75},
							{"id": "b2", "name": "Weekly", "window": "weekly", "remaining_fraction": 0.50},
						},
					},
					{
						"name": group61,
						"buckets": []map[string]any{
							{"id": "b3", "name": "5h", "window": "5h", "remaining_fraction": 0.75},
							{"id": "b4", "name": "Weekly", "window": "weekly", "remaining_fraction": 0.50},
						},
					},
					{
						"name": group60,
						"buckets": []map[string]any{
							{"id": "b5", "name": "5h", "window": "5h", "remaining_fraction": 0.75},
							{"id": "b6", "name": "Weekly", "window": "weekly", "remaining_fraction": 0.50},
						},
					},
					{
						"name": group59,
						"buckets": []map[string]any{
							{"id": "b7", "name": "五小时", "window": "5h", "remaining_fraction": 0.75},
							{"id": "b8", "name": "每周", "window": "weekly", "remaining_fraction": 0.50},
						},
					},
					{
						"name": group50,
						"buckets": []map[string]any{
							{"id": "b9", "name": "五小时限额剩余", "window": "5h", "remaining_fraction": 0.75},
							{"id": "b10", "name": "每周限额剩余", "window": "weekly", "remaining_fraction": 0.50},
						},
					},
					{
						"name": groupCJK,
						"buckets": []map[string]any{
							{"id": "c1", "window": "5h", "remaining_fraction": 0.80},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}

	wantWindows := []struct {
		kind  string
		label string
	}{
		{RateLimitWindowSession, group62},
		{RateLimitWindowSession, group61},
		{RateLimitWindowSession, group60},
		{RateLimitWindowSession, group59},
		{RateLimitWindowSession, group50 + " · 五小时"},
		{RateLimitWindowSession, strings.Repeat("模", 21)},
		{RateLimitWindowWeekly, group62},
		{RateLimitWindowWeekly, group61},
		{RateLimitWindowWeekly, group60},
		{RateLimitWindowWeekly, group59},
		{RateLimitWindowWeekly, group50 + " · 每周限"},
	}

	snap, ranTurn, err := parseAntigravityUsageStdout(payload, now)
	if err != nil || ranTurn || snap == nil || len(snap.Windows) != len(wantWindows) {
		t.Fatalf("parseAntigravityUsageStdout = (%+v, ranTurn=%v, err=%v), want %d windows", snap, ranTurn, err, len(wantWindows))
	}

	raw, err := json.Marshal(snap)
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	var roundTripped RateLimitSnapshot
	if err := json.Unmarshal(raw, &roundTripped); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}

	for i, w := range snap.Windows {
		want := wantWindows[i]
		if w.Kind != want.kind || w.Label != want.label {
			t.Errorf("window[%d] = (%q, %q), want (%q, %q)", i, w.Kind, w.Label, want.kind, want.label)
		}
		if !utf8.ValidString(w.Label) {
			t.Errorf("window[%d] raw label is invalid UTF-8: %q", i, w.Label)
		}
		if len(w.Label) > 64 {
			t.Errorf("window[%d] raw label exceeds 64 bytes: %d (%q)", i, len(w.Label), w.Label)
		}
		rtLabel := roundTripped.Windows[i].Label
		if rtLabel != want.label {
			t.Errorf("window[%d] JSON round-tripped label = %q, want %q", i, rtLabel, want.label)
		}
		if len(rtLabel) > 64 {
			t.Errorf("window[%d] JSON round-tripped label exceeds 64 bytes: %d (%q)", i, len(rtLabel), rtLabel)
		}
		if strings.ContainsRune(rtLabel, utf8.RuneError) {
			t.Errorf("window[%d] JSON round-tripped label contains replacement rune: %q", i, rtLabel)
		}
	}
}
