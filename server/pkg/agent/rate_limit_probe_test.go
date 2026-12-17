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

func TestParseClaudeOAuthUsageResponse(t *testing.T) {
	now := time.Date(2026, 12, 18, 1, 0, 0, 0, time.UTC)
	raw := []byte(`{
		"five_hour": {"utilization": 32.5, "resets_at": "2026-12-18T04:00:00Z"},
		"seven_day": {"utilization": 74.0, "resets_at": "2026-12-22T00:00:00Z"},
		"seven_day_opus": {"utilization": 91.2, "resets_at": "2026-12-22T00:00:00Z"}
	}`)
	snap, err := parseClaudeOAuthUsageResponse(raw, "max_20x", now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if snap == nil || snap.PlanType != "max_20x" || len(snap.Windows) != 3 {
		t.Fatalf("snap = %+v", snap)
	}
	if snap.Windows[0].Kind != RateLimitWindowSession || *snap.Windows[0].UsedPercent != 32.5 {
		t.Fatalf("session window = %+v", snap.Windows[0])
	}
	if snap.Windows[1].Kind != RateLimitWindowWeekly || snap.Windows[1].Status != RateLimitStatusWarning {
		t.Fatalf("weekly window = %+v", snap.Windows[1])
	}
	if snap.Windows[2].Kind != RateLimitWindowWeeklyOpus || *snap.Windows[2].UsedPercent != 91.2 {
		t.Fatalf("opus window = %+v", snap.Windows[2])
	}
}

func TestParseClaudeCredentialsJSON(t *testing.T) {
	raw := []byte("\xef\xbb\xbf" + `{"claudeAiOauth":{"accessToken":"tok-123","subscriptionType":"max","rateLimitTier":"default_claude_max_20x"}}`)
	tok, plan := parseClaudeCredentialsJSON(raw)
	if tok != "tok-123" || plan != "max_20x" {
		t.Fatalf("got (%q, %q), want (tok-123, max_20x)", tok, plan)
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
					}
				]
			}
		}
	}`)
	snap, ranTurn, err := parseAntigravityUsageStdout(stdout, now)
	if err != nil || ranTurn {
		t.Fatalf("err=%v ranTurn=%v", err, ranTurn)
	}
	if snap == nil || len(snap.Windows) != 3 {
		t.Fatalf("snap = %+v", snap)
	}
	// Disabled bucket must be excluded; remaining_fraction 0.0 becomes 100% used rejected.
	foundRejected := false
	for _, w := range snap.Windows {
		if w.Label == "Claude / GPT" && *w.UsedPercent == 100 && w.Status == RateLimitStatusRejected {
			foundRejected = true
		}
	}
	if !foundRejected {
		t.Fatalf("expected rejected Claude / GPT bucket in %+v", snap.Windows)
	}

	// Safety guard: any conversation_id or num_turns must trigger ranTurn.
	_, ranTurn, _ = parseAntigravityUsageStdout([]byte(`{"status":"SUCCESS","num_turns":1,"conversation_id":"abc"}`), now)
	if !ranTurn {
		t.Fatalf("expected ranTurn=true when model turn evidence is present")
	}

	// Regression (Must-fix 4): a later line reporting a model turn must still
	// reject an earlier SUCCESS usage line so the runtime is permanently skipped.
	multiLine := []byte(
		`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Pro","buckets":[{"id":"b1","window":"5h","remaining_fraction":0.8}]}]}}}` + "\n" +
			`{"status":"SUCCESS","num_turns":1}` + "\n",
	)
	snap, ranTurn, err = parseAntigravityUsageStdout(multiLine, now)
	if err != nil || !ranTurn || snap != nil {
		t.Fatalf("multi-line with trailing num_turns: got (snap=%+v, ranTurn=%v, err=%v), want (nil, true, nil)", snap, ranTurn, err)
	}

	// Also catch denied_actions or conversation_id in a trailing pretty-printed object.
	trailingConv := []byte(
		`{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[{"name":"Gemini Pro","buckets":[{"id":"b1","window":"5h","remaining_fraction":0.8}]}]}}}` + "\n" +
			"{\n  \"conversation_id\": \"conv-1\"\n}\n",
	)
	snap, ranTurn, err = parseAntigravityUsageStdout(trailingConv, now)
	if err != nil || !ranTurn || snap != nil {
		t.Fatalf("trailing conversation_id: got (snap=%+v, ranTurn=%v, err=%v), want (nil, true, nil)", snap, ranTurn, err)
	}
}

func TestParseCopilotUserResponse(t *testing.T) {
	now := time.Date(2026, 12, 18, 1, 0, 0, 0, time.UTC)
	raw := []byte(`{
		"copilot_plan": "individual_pro",
		"quota_reset_date_utc": "2027-01-01T00:00:00Z",
		"quota_snapshots": {
			"premium_interactions": {"percent_remaining": 42.5, "unlimited": false},
			"chat": {"unlimited": true}
		}
	}`)
	snap, err := parseCopilotUserResponse(raw, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if snap == nil || snap.PlanType != "individual_pro" || len(snap.Windows) != 1 {
		t.Fatalf("snap = %+v", snap)
	}
	w := snap.Windows[0]
	if w.Kind != RateLimitWindowMonthly || w.Label != "Premium" || *w.UsedPercent != 57.5 || w.ResetsAt == nil {
		t.Fatalf("window = %+v", w)
	}
}

func TestParseKimiUsageResponse(t *testing.T) {
	now := time.Date(2026, 12, 18, 1, 0, 0, 0, time.UTC)
	raw := []byte(`{
		"usage": {"limit": "1000", "remaining": "300", "resetTime": "2026-12-24T00:00:00Z"},
		"limits": [
			{"window": {"duration": 5, "timeUnit": "HOURS"}, "detail": {"limit": 100, "used": 25, "resetTime": "2026-12-18T05:00:00Z"}}
		],
		"usages": {"limit_month_total": {"used_ratio": 0.4, "reset_time": "2027-01-01T00:00:00Z"}}
	}`)
	snap, err := parseKimiUsageResponse(raw, now)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if snap == nil || len(snap.Windows) != 3 {
		t.Fatalf("snap = %+v", snap)
	}
	if snap.Windows[0].Kind != RateLimitWindowSession || *snap.Windows[0].UsedPercent != 25 {
		t.Fatalf("session = %+v", snap.Windows[0])
	}
	if snap.Windows[1].Kind != RateLimitWindowWeekly || *snap.Windows[1].UsedPercent != 70 {
		t.Fatalf("weekly = %+v", snap.Windows[1])
	}
	if snap.Windows[2].Kind != RateLimitWindowMonthly || *snap.Windows[2].UsedPercent != 40 {
		t.Fatalf("monthly = %+v", snap.Windows[2])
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

func TestIsDefaultCLICommand(t *testing.T) {
	if !isDefaultCLICommand(Command{}, "claude") {
		t.Fatal("empty command should be treated as default")
	}
	if !isDefaultCLICommand(Command{Path: "claude"}, "claude") {
		t.Fatal("bare default binary name should be treated as default")
	}
	if isDefaultCLICommand(Command{Path: "claude", Prefix: []string{"--profile", "team"}}, "claude") {
		t.Fatal("command with launch prefix must not be treated as default")
	}
	if isDefaultCLICommand(Command{Path: "/opt/team/team-claude"}, "claude") {
		t.Fatal("custom wrapper binary must not be treated as default")
	}
	if isDefaultCLICommand(Command{Path: "ccms", Prefix: []string{"start", "q36"}}, "claude") {
		t.Fatal("wrapper subcommand must not be treated as default")
	}
}

func TestProbeRateLimits_SkipsCustomAmbientProviders(t *testing.T) {
	// Even when ambient credentials exist on disk, non-default launch commands
	// for ambient-credential providers (claude, copilot, kimi) must skip active
	// probing so a team/custom runtime never shows the user's personal quota.
	dir := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", dir)
	t.Setenv("ANTHROPIC_API_KEY", "")
	if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"tok-personal","subscriptionType":"max"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	for _, tc := range []struct {
		provider string
		cmd      Command
	}{
		{"claude", Command{Path: "/opt/team/team-claude"}},
		{"claude", Command{Path: "claude", Prefix: []string{"--profile", "team"}}},
		{"kimi", Command{Path: "/opt/team/team-kimi"}},
		{"copilot", Command{Path: "copilot", Prefix: []string{"--profile", "work"}}},
	} {
		snap, err := ProbeRateLimits(ctx, tc.provider, tc.cmd)
		if err != nil || snap != nil {
			t.Fatalf("ProbeRateLimits(%s, %+v) = (%+v, %v), want (nil, nil)", tc.provider, tc.cmd, snap, err)
		}
	}
}

func TestProbeTimeoutReapsProcessTreePromptly(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell process-group test")
	}

	// Child spawns a background descendant that inherits stdout and sleeps 2s.
	// With a 100ms timeout, both runProbeCommand and probeCodexRateLimits must
	// reap the process group and unblock pipe reads well under 500ms (never ~1s+).
	t.Run("runProbeCommand", func(t *testing.T) {
		start := time.Now()
		_, _, err := runProbeCommand(context.Background(), 100*time.Millisecond, nil, "/bin/sh", "-c", "sleep 2 & wait")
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

func TestReadClaudeOAuthToken_CustomConfigDirDoesNotFallbackToKeychain(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS Keychain fallback test")
	}
	// Put a mock `security` binary ahead of PATH that returns a personal OAuth credential.
	binDir := t.TempDir()
	mockSec := filepath.Join(binDir, "security")
	script := "#!/bin/sh\nprintf '%s' '{\"claudeAiOauth\":{\"accessToken\":\"tok-keychain\",\"subscriptionType\":\"max\"}}'\n"
	if err := os.WriteFile(mockSec, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ANTHROPIC_API_KEY", "")

	homeDir := t.TempDir()
	t.Setenv("HOME", homeDir)
	customDir := t.TempDir()

	// 1. Isolated CLAUDE_CONFIG_DIR with no credentials file must NOT fall back to default Keychain.
	t.Setenv("CLAUDE_CONFIG_DIR", customDir)
	if tok, plan := readClaudeOAuthToken(context.Background()); tok != "" || plan != "" {
		t.Fatalf("isolated CLAUDE_CONFIG_DIR leaked keychain token: (%q, %q)", tok, plan)
	}

	// 2. Isolated CLAUDE_CONFIG_DIR with its own .credentials.json reads that file.
	if err := os.WriteFile(filepath.Join(customDir, ".credentials.json"), []byte(`{"claudeAiOauth":{"accessToken":"tok-custom","subscriptionType":"pro"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if tok, plan := readClaudeOAuthToken(context.Background()); tok != "tok-custom" || plan != "pro" {
		t.Fatalf("isolated CLAUDE_CONFIG_DIR with file = (%q, %q), want (tok-custom, pro)", tok, plan)
	}

	// 3. Default config dir (CLAUDE_CONFIG_DIR unset) still reads the macOS Keychain fallback.
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if tok, plan := readClaudeOAuthToken(context.Background()); tok != "tok-keychain" || plan != "max" {
		t.Fatalf("default config dir keychain fallback = (%q, %q), want (tok-keychain, max)", tok, plan)
	}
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
