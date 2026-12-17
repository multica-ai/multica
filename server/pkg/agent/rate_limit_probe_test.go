package agent

import (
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
