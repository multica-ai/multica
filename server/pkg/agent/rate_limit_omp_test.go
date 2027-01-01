package agent

import (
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

func TestProbeOmpRateLimits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable fixture")
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "omp")
	writeTestExecutable(t, bin, []byte(`#!/usr/bin/env fake-bun
`))
	writeTestExecutable(t, filepath.Join(dir, "fake-bun"), []byte(`#!/bin/sh
shift
[ -z "$(ls -A)" ] || exit 3
if [ "$*" = "--version" ]; then
  case "$SCENARIO" in
    legacy) echo omp/15.10.9 ;;
    old) echo omp/18.4.0 ;;
    unknown) echo dev ;;
    version-error) exit 1 ;;
    *) echo omp/18.4.1 ;;
  esac
  exit 0
fi
echo "$*" > "$USAGE_LOG"
[ "$*" = "usage --json --redact --no-extensions" ] || exit 2
case "$SCENARIO" in
  failure) echo "private diagnostic" >&2; exit 1 ;;
  overflow) printf '%524289s' x ;;
  empty) echo '{"reports":[],"accountsWithoutUsage":[{"type":"api_key"}]}' ;;
  invalid) echo '{"error":"private diagnostic"}' ;;
  *) echo '{"reports":[{"provider":"openai-codex","limits":[{"window":{"durationMs":18000000.5,"resetsAt":1900000000123.75},"amount":{"usedFraction":0.25}}]}]}' ;;
esac
`))
	t.Setenv("PATH", dir+":/usr/bin:/bin")
	for _, scenario := range []string{"success", "empty", "legacy", "old", "unknown", "version-error", "failure", "overflow", "invalid"} {
		t.Run(scenario, func(t *testing.T) {
			t.Setenv("SCENARIO", scenario)
			log := filepath.Join(dir, scenario)
			t.Setenv("USAGE_LOG", log)
			snap, err := ProbeRateLimits(t.Context(), "omp", Command{Path: bin})
			if scenario != "success" && snap != nil {
				t.Fatalf("unexpected snapshot: %+v", snap)
			}
			switch scenario {
			case "success":
				if err != nil || snap == nil || len(snap.Windows) != 1 || snap.ObservedAt.IsZero() {
					t.Fatalf("probe = (%+v, %v)", snap, err)
				}
				w := snap.Windows[0]
				if w.Label != "Codex · 5h" || w.Kind != RateLimitWindowSession || *w.UsedPercent != 25 ||
					w.ResetsAt == nil || w.ResetsAt.UnixMilli() != 1900000000123 {
					t.Fatalf("wrong window: %+v", w)
				}
			case "empty":
				if err != nil {
					t.Fatal(err)
				}
			case "legacy", "old", "unknown", "version-error":
				if _, statErr := os.Stat(log); !os.IsNotExist(statErr) {
					t.Fatal("ran usage without a supported version")
				}
				wantSkip := scenario != "version-error"
				if err == nil || errors.Is(err, ErrRateLimitProbePermanentSkip) != wantSkip {
					t.Fatalf("unexpected version check result: %v", err)
				}
			case "overflow":
				if !errors.Is(err, errProbeOutputOverflow) {
					t.Fatalf("expected overflow, got %v", err)
				}
			default:
				if err == nil || errors.Is(err, ErrRateLimitProbePermanentSkip) || strings.Contains(err.Error(), "private") {
					t.Fatalf("expected sanitized transient failure, got %v", err)
				}
			}
		})
	}
}

func TestOmpAnonymousWindows(t *testing.T) {
	report := `{"reports":[
		{"provider":"anthropic","metadata":{"email":"private@example.test","orgName":"private"},"limits":[
			{"amount":{"usedFraction":0.2},"window":{"id":"5h","label":"private"}},
			{"amount":{"used":3,"limit":4},"scope":{"windowId":"7d","accountId":"private"},"window":{"resetsAt":1900000000000}}
		],"policy":{"state":"inside-reserve"}},
		{"provider":"anthropic","metadata":{"email":"pr*"},"limits":[{"window":{"id":"5h"},"amount":{"remainingFraction":0.5}}]},
		{"provider":"kimi-code","limits":[{"window":{"id":"7d"},"status":"exhausted","amount":{"used":90,"unit":"percent"}}]},
		{"provider":"private","limits":[{"window":{"id":"private"},"amount":{"usedFraction":0.1}}]}
	],"disabledCredentials":[{"cause":"private"}]}`
	snap, err := parseOmpUsage([]byte(report), time.Now())
	if err != nil || snap == nil || len(snap.Windows) != 5 {
		t.Fatalf("parse = (%+v, %v)", snap, err)
	}
	raw, _ := json.Marshal(snap)
	if strings.Contains(string(raw), "private") || strings.Contains(string(raw), "pr*") {
		t.Fatal("identity or diagnostic copied to snapshot")
	}
	w := snap.Windows
	if w[0].Label != "Anthropic #1 · 5h" || w[1].Label != "Anthropic #1 · Weekly" || w[2].Label != "Anthropic #2 · 5h" ||
		w[1].Status != RateLimitStatusRejected || *w[1].UsedPercent != 75 || w[1].ResetsAt.Unix() != 1900000000 ||
		*w[2].UsedPercent != 50 || w[2].Status != RateLimitStatusAllowed ||
		w[3].Label != "Kimi Code · Weekly" || w[3].Status != RateLimitStatusRejected || *w[3].UsedPercent != 90 {
		t.Fatalf("wrong account windows: %s", raw)
	}
}

func TestOmpPlanWindows(t *testing.T) {
	report := `{"reports":[
		{"provider":"openai-codex","limits":[
			{"scope":{"shared":true,"modelId":"codex-spark","windowId":"5h"},"status":"exhausted"},
			{"scope":{"shared":true,"windowId":"5h"},"amount":{"usedFraction":0.25}},
			{"scope":{"shared":true,"sharedGroup":"group"},"status":"exhausted"},
			{"scope":{"shared":true,"tier":"credits","windowId":"spend-cap"},"status":"exhausted"}
		]},
		{"provider":"anthropic","limits":[
			{"scope":{"shared":true,"windowId":"7d"},"amount":{"usedFraction":0.4}},
			{"scope":{"tier":"opus","windowId":"7d"},"status":"exhausted"},
			{"scope":{"windowId":"extra"},"status":"exhausted"}
		]},
		{"provider":"anthropic","limits":[
			{"scope":{"shared":true,"tier":"media"},"status":"exhausted"},
			{"scope":{"windowId":"extra"},"status":"exhausted"},
			{"window":{"id":"7d"},"amount":{"usedFraction":0.1}},
			{"window":{"id":"7d","resetsAt":"2030-01-01T00:00:00Z"},"amount":{"usedFraction":0.8}},
			{"window":{"id":"7d"},"amount":{"usedFraction":0.3}}
		],"policy":{"state":"inside-reserve"}}
	]}`
	snap, err := parseOmpUsage([]byte(report), time.Now())
	if err != nil || snap == nil || len(snap.Windows) != 3 {
		t.Fatalf("parse = (%+v, %v)", snap, err)
	}
	w := snap.Windows
	if w[0].Label != "Codex · 5h" || w[0].Status != RateLimitStatusAllowed || *w[0].UsedPercent != 25 ||
		w[1].Label != "Anthropic #1 · Weekly" || w[1].Status != RateLimitStatusAllowed || *w[1].UsedPercent != 40 ||
		w[2].Label != "Anthropic #2 · Weekly" || w[2].Status != RateLimitStatusRejected || *w[2].UsedPercent != 80 ||
		w[2].ResetsAt == nil || w[2].ResetsAt.Unix() != 1893456000 {
		t.Fatalf("wrong plan windows: %+v", w)
	}
}

func TestOmpUnsharedPlanWindows(t *testing.T) {
	report := `{"reports":[
		{"provider":"github-copilot","policy":{"state":"exhausted"},"limits":[
			{"scope":{"windowId":"monthly","modelId":"preview"},"status":"exhausted"},
			{"scope":{"windowId":"monthly"},"window":{"durationMs":31622400001},"amount":{"usedFraction":0.25}}
		]},
		{"provider":"cursor","limits":[
			{"scope":{"windowId":"prepaid"},"status":"exhausted"},
			{"scope":{"windowId":"balance"},"status":"exhausted"},
			{"scope":{"windowId":"concurrency"},"status":"exhausted"},
			{"scope":{"modelId":"preview"},"window":{"id":"7d","durationMs":1e30},"amount":{"usedFraction":0}}
		]}
	]}`
	snap, err := parseOmpUsage([]byte(report), time.Now())
	if err != nil || snap == nil || len(snap.Windows) != 2 {
		t.Fatalf("parse = (%+v, %v)", snap, err)
	}
	w := snap.Windows
	if w[0].Label != "Copilot · Monthly" || w[0].Status != RateLimitStatusAllowed || *w[0].UsedPercent != 25 ||
		w[1].Label != "Cursor · Weekly" || w[1].Status != RateLimitStatusAllowed || *w[1].UsedPercent != 0 {
		t.Fatalf("wrong fallback windows: %+v", w)
	}
}

func TestOmpInvalidUsage(t *testing.T) {
	report := `{"reports":[{"provider":"cursor","limits":[
		{"amount":{"usedFraction":-1}},
		{"amount":{"used":-1,"limit":10}},
		{"amount":{"used":-1,"unit":"percent"}},
		{"amount":{"remainingFraction":-1}},
		{"amount":{"remainingFraction":1.1}}
	]}]}`
	if snap, err := parseOmpUsage([]byte(report), time.Now()); err != nil || snap != nil {
		t.Fatalf("invalid measurements produced (%+v, %v)", snap, err)
	}
}

func TestOmpWindowBudget(t *testing.T) {
	now := time.Unix(1800000000, 0)
	parse := func(reports []string) []RateLimitWindow {
		t.Helper()
		raw := `{"reports":[` + strings.Join(reports, ",") + `]}`
		snap, err := parseOmpUsage([]byte(raw), now)
		if err != nil || snap == nil || len(snap.Windows) > 16 {
			t.Fatalf("parse = (%+v, %v)", snap, err)
		}
		for _, w := range snap.Windows {
			if len(w.Label) > 64 || !utf8.ValidString(w.Label) {
				t.Fatalf("invalid label: %q", w.Label)
			}
		}
		return snap.Windows
	}
	const blocked = `{"provider":"anthropic","limits":[
		{"amount":{"usedFraction":1},"window":{"id":"5h","resetsAt":1800003600000}},
		{"status":"exhausted","window":{"id":"7d","resetsAt":1800003600000}},
		{"status":"exhausted","window":{"id":"7d","resetsAt":1800010800000}},
		{"amount":{"usedFraction":0.9},"window":{"id":"7d","resetsAt":1800003600000}}]}`
	reports := make([]string, 8)
	for i := range reports {
		reports[i] = blocked
	}
	if w := parse(reports); len(w) != 16 || w[15].Label != "Anthropic #8 · Weekly" {
		t.Fatalf("collapsed too early: %+v", w)
	}
	const reserved = `{"provider":"anthropic","policy":{"state":"inside-reserve","reservePct":10},"limits":[
		{"amount":{"usedFraction":0.95},"window":{"id":"5h","resetsAt":1800000600000}},
		{"amount":{"usedFraction":0.92},"window":{"id":"7d","resetsAt":1800259200000}}]}`
	if w := parse([]string{reserved, blocked}); len(w) != 4 || w[0].Status != RateLimitStatusRejected || w[1].Status != RateLimitStatusRejected {
		t.Fatalf("both windows are within reserve: %+v", w)
	}
	mixed := strings.NewReplacer("inside-reserve", "exhausted", "0.95", "1", "0.92", "0.90").Replace(reserved)
	for _, tc := range []struct {
		report string
		want   time.Duration
	}{
		{reserved, 3 * time.Hour},
		{mixed, 3 * time.Hour},
		{strings.Replace(reserved, "7d", "5h", 1), 3 * time.Hour},
		{strings.Replace(reserved, "0.92", "0.8", 1), 10 * time.Minute},
		{strings.Replace(reserved, "1800259200000", "null", 1), 3 * time.Hour},
		{strings.Replace(reserved, "1800259200000", "1800000000000", 1), 3 * time.Hour},
	} {
		w := parse(append(reports, tc.report))
		if len(w) != 1 || w[0].Status != RateLimitStatusRejected || w[0].ResetsAt == nil || !w[0].ResetsAt.Equal(now.Add(tc.want)) {
			t.Fatalf("pool recovery for %s: got %+v, want %v", tc.report, w, now.Add(tc.want))
		}
	}
	reports = append(reports, reserved,
		`{"provider":"anthropic","limits":[{"amount":{"usedFraction":0.05}},{"amount":{"usedFraction":0.7}}]}`,
		`{"provider":"anthropic","limits":[{"amount":{"usedFraction":0.2},"window":{"id":"5h","resetsAt":1800000400000}}]}`)
	w := parse(reports)
	if len(w) != 2 || w[0].Label != "Anthropic pool" || *w[0].UsedPercent != 90 || w[0].ResetsAt != nil ||
		w[1].Label != "Anthropic #11 · 5h" || *w[1].UsedPercent != 20 || w[1].ResetsAt.Unix() != 1800000400 {
		t.Fatalf("wrong capacity or best account: %+v", w)
	}
	// One provider can also return more than 16 distinct meters.
	var meters []string
	for i := range 16 {
		meters = append(meters, fmt.Sprintf(`{"window":{"durationMs":%d},"amount":{"usedFraction":0.2}}`, (i+1)*60000))
	}
	meters = append(meters, `{"status":"exhausted"}`)
	if w := parse([]string{`{"provider":"anthropic","limits":[` + strings.Join(meters, ",") + `]}`}); len(w) != 16 || w[15].Status != RateLimitStatusRejected {
		t.Fatal("lost the only exhausted meter")
	}
	for i := range 18 {
		reports = append(reports, fmt.Sprintf(`{"provider":"%s%d","limits":[{"amount":{"usedFraction":0.3}}]}`, strings.Repeat("界", 30), i))
	}
	if w := parse(reports); len(w) != 16 || w[0].Label != "Anthropic pool" {
		t.Fatalf("wrong bounded rows: %+v", w)
	}
}
