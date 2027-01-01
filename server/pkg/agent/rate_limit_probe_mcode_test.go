package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func setMcodeTestHome(t *testing.T, home string) {
	t.Helper()
	t.Setenv("HOME", home)
	if runtime.GOOS == "windows" {
		t.Setenv("USERPROFILE", home)
	}
}

func writeMcodeAuthFixture(t *testing.T, home, region string, state map[string]any, records map[string]map[string]any) {
	t.Helper()
	dir := filepath.Join(home, ".minimax", "auth", "prod", region, "mcode-public")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	stateBytes, err := json.Marshal(state)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "auth-state.json"), stateBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	authBytes, err := json.Marshal(map[string]any{"schemaVersion": 1, "records": records})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "auth.json"), authBytes, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestMcodeDataDir(t *testing.T) {
	home := t.TempDir()
	setMcodeTestHome(t, home)
	for _, tc := range []struct {
		name   string
		prefix []string
		want   string
	}{
		{name: "default", prefix: nil, want: filepath.Join(home, ".minimax")},
		{name: "default profile", prefix: []string{"--profile", "default"}, want: filepath.Join(home, ".minimax")},
		{name: "named profile", prefix: []string{"--profile", "work"}, want: filepath.Join(home, ".minimax-work")},
		{name: "inline profile", prefix: []string{"--profile=work"}, want: filepath.Join(home, ".minimax-work")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := mcodeDataDir(tc.prefix)
			if err != nil {
				t.Fatal(err)
			}
			if got != tc.want {
				t.Fatalf("mcodeDataDir(%v) = %q, want %q", tc.prefix, got, tc.want)
			}
		})
	}
}

func TestReadMcodeAccessToken(t *testing.T) {
	now := time.Date(2026, 12, 28, 8, 0, 0, 0, time.UTC)
	expiry := now.Add(time.Hour).UnixMilli()
	state := func() map[string]any {
		return map[string]any{
			"schemaVersion": 2,
			"status":        "authenticated",
			"storeKind":     "file",
			"clientId":      "mcode-public",
			"audience":      "agent-backend",
			"buildEnv":      "prod",
			"region":        "cn",
			"generation":    35,
			"expiresAtMs":   expiry,
		}
	}
	record := func(token string) map[string]any {
		return map[string]any{
			"schemaVersion": 1,
			"accessToken":   token,
			"audience":      "agent-backend",
			"clientId":      "mcode-public",
			"generation":    35,
			"expiresAtMs":   expiry,
		}
	}

	t.Run("reads active file-store session", func(t *testing.T) {
		home := t.TempDir()
		writeMcodeAuthFixture(t, home, "cn", state(), map[string]map[string]any{"k": record("Bearer abcdefgh12345678")})
		region, token, ok := readMcodeAccessToken(filepath.Join(home, ".minimax"), now)
		if !ok || region != "cn" || token != "abcdefgh12345678" {
			t.Fatalf("readMcodeAccessToken = (%q, %q, %v)", region, token, ok)
		}
	})

	t.Run("rejects expired session", func(t *testing.T) {
		home := t.TempDir()
		st := state()
		st["expiresAtMs"] = now.Add(-time.Second).UnixMilli()
		writeMcodeAuthFixture(t, home, "cn", st, map[string]map[string]any{"k": record("abcdefgh12345678")})
		if _, _, ok := readMcodeAccessToken(filepath.Join(home, ".minimax"), now); ok {
			t.Fatal("expired session must not be used")
		}
	})

	t.Run("rejects OS keychain session", func(t *testing.T) {
		home := t.TempDir()
		st := state()
		st["storeKind"] = "os-keyring"
		writeMcodeAuthFixture(t, home, "cn", st, map[string]map[string]any{"k": record("abcdefgh12345678")})
		if _, _, ok := readMcodeAccessToken(filepath.Join(home, ".minimax"), now); ok {
			t.Fatal("keychain-backed session must not be read")
		}
	})

	t.Run("rejects mismatched generation", func(t *testing.T) {
		home := t.TempDir()
		rec := record("abcdefgh12345678")
		rec["generation"] = 34
		writeMcodeAuthFixture(t, home, "cn", state(), map[string]map[string]any{"k": rec})
		if _, _, ok := readMcodeAccessToken(filepath.Join(home, ".minimax"), now); ok {
			t.Fatal("stale generation must not be used")
		}
	})

	t.Run("rejects ambiguous active records", func(t *testing.T) {
		home := t.TempDir()
		writeMcodeAuthFixture(t, home, "cn", state(), map[string]map[string]any{
			"a": record("abcdefgh12345678"),
			"b": record("abcdefgh87654321"),
		})
		if _, _, ok := readMcodeAccessToken(filepath.Join(home, ".minimax"), now); ok {
			t.Fatal("ambiguous active records must not be used")
		}
	})
}

func TestParseMcodeQuotaBody(t *testing.T) {
	now := time.UnixMilli(1798445000000).UTC()
	body := []byte(`{
		"model_remains": [{
			"model_name": "general",
			"start_time": 1798442971901,
			"end_time": 1798460971901,
			"current_interval_used_percent": "12%",
			"current_interval_total_percent": "100%",
			"current_interval_status": 1,
			"weekly_start_time": 1798052284349,
			"weekly_end_time": 1798657084349,
			"current_weekly_used_percent": "65%",
			"current_weekly_total_percent": "100%",
			"current_weekly_status": 1
		}],
		"base_resp": {"status_code": 0, "status_msg": "success"}
	}`)
	snap, err := parseMcodeQuotaBody(body, now)
	if err != nil || snap == nil {
		t.Fatalf("parseMcodeQuotaBody = (%+v, %v)", snap, err)
	}
	if snap.PlanType != "M Plan" || snap.Status != RateLimitStatusAllowed || len(snap.Windows) != 2 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}
	session, weekly := snap.Windows[0], snap.Windows[1]
	if session.Kind != RateLimitWindowSession || session.WindowMinutes != 300 || session.UsedPercent == nil || *session.UsedPercent != 12 || session.ResetsAt == nil {
		t.Fatalf("unexpected session window: %+v", session)
	}
	if weekly.Kind != RateLimitWindowWeekly || weekly.WindowMinutes != 10080 || weekly.UsedPercent == nil || *weekly.UsedPercent != 65 || weekly.ResetsAt == nil {
		t.Fatalf("unexpected weekly window: %+v", weekly)
	}
	if !session.ResetsAt.Equal(time.UnixMilli(1798460971901)) || !weekly.ResetsAt.Equal(time.UnixMilli(1798657084349)) {
		t.Fatalf("unexpected reset times: %v %v", session.ResetsAt, weekly.ResetsAt)
	}

	t.Run("skips a window the plan does not have", func(t *testing.T) {
		scale := []byte(`{"model_remains":[{"model_name":"general","current_interval_status":3,"current_weekly_status":1,"current_weekly_used_percent":"19%","current_weekly_total_percent":"100%","weekly_end_time":1797274352477}],"base_resp":{"status_code":0}}`)
		snap, err := parseMcodeQuotaBody(scale, now)
		if err != nil || snap == nil || len(snap.Windows) != 1 || snap.Windows[0].Kind != RateLimitWindowWeekly {
			t.Fatalf("scale snapshot = (%+v, %v)", snap, err)
		}
	})

	t.Run("marks an exhausted window rejected", func(t *testing.T) {
		exhausted := []byte(`{"model_remains":[{"model_name":"general","current_interval_status":2,"current_interval_used_percent":"100%","current_weekly_status":1,"current_weekly_used_percent":"40%","current_weekly_total_percent":"100%"}],"base_resp":{"status_code":0}}`)
		snap, err := parseMcodeQuotaBody(exhausted, now)
		if err != nil || snap == nil || snap.Status != RateLimitStatusRejected || len(snap.Windows) != 2 {
			t.Fatalf("exhausted snapshot = (%+v, %v)", snap, err)
		}
		if snap.Windows[0].Status != RateLimitStatusRejected || snap.Windows[0].UsedPercent == nil || *snap.Windows[0].UsedPercent != 100 {
			t.Fatalf("exhausted session window = %+v", snap.Windows[0])
		}
	})

	t.Run("uses remaining_percent when present", func(t *testing.T) {
		remaining := []byte(`{"model_remains":[{"model_name":"general","current_interval_status":1,"current_interval_remaining_percent":"40%","current_weekly_status":1,"current_weekly_used_percent":"10%"}],"base_resp":{"status_code":0}}`)
		snap, err := parseMcodeQuotaBody(remaining, now)
		if err != nil || snap == nil || len(snap.Windows) != 2 {
			t.Fatalf("remaining snapshot = (%+v, %v)", snap, err)
		}
		if snap.Windows[0].UsedPercent == nil || *snap.Windows[0].UsedPercent != 60 {
			t.Fatalf("remaining-derived used = %+v", snap.Windows[0])
		}
	})

	t.Run("skips invalid api key", func(t *testing.T) {
		snap, err := parseMcodeQuotaBody([]byte(`{"base_resp":{"status_code":1016,"status_msg":"invalid api key"}}`), now)
		if err != nil || snap != nil {
			t.Fatalf("invalid key = (%+v, %v), want (nil, nil)", snap, err)
		}
	})
}

func TestProbeMcodeRateLimits(t *testing.T) {
	origEndpoint := mcodeQuotaEndpointURL
	t.Cleanup(func() { mcodeQuotaEndpointURL = origEndpoint })

	home := t.TempDir()
	setMcodeTestHome(t, home)
	expiry := time.Now().Add(time.Hour).UnixMilli()
	writeMcodeAuthFixture(t, home, "cn",
		map[string]any{
			"schemaVersion": 2, "status": "authenticated", "storeKind": "file",
			"clientId": "mcode-public", "audience": "agent-backend",
			"buildEnv": "prod", "region": "cn", "generation": 35, "expiresAtMs": expiry,
		},
		map[string]map[string]any{
			"k": {
				"accessToken": "abcdefgh12345678", "audience": "agent-backend",
				"clientId": "mcode-public", "generation": 35, "expiresAtMs": expiry,
			},
		},
	)

	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"model_remains":[{"model_name":"general","current_interval_status":1,"current_interval_used_percent":"0%","current_interval_total_percent":"100%","weekly_start_time":1798052284349,"weekly_end_time":1798657084349,"current_weekly_status":1,"current_weekly_used_percent":"65%","current_weekly_total_percent":"100%"}],"base_resp":{"status_code":0,"status_msg":"success"}}`)
	}))
	t.Cleanup(srv.Close)
	mcodeQuotaEndpointURL = func(string) string { return srv.URL }

	snap, err := probeMcodeRateLimits(context.Background(), Command{})
	if err != nil || snap == nil || len(snap.Windows) != 2 {
		t.Fatalf("probeMcodeRateLimits = (%+v, %v)", snap, err)
	}
	if gotAuth != "Bearer abcdefgh12345678" {
		t.Fatalf("Authorization = %q", gotAuth)
	}
	if snap.Windows[0].UsedPercent == nil || *snap.Windows[0].UsedPercent != 0 {
		t.Fatalf("session window = %+v", snap.Windows[0])
	}
	if snap.Windows[1].UsedPercent == nil || *snap.Windows[1].UsedPercent != 65 {
		t.Fatalf("weekly window = %+v", snap.Windows[1])
	}

	t.Run("missing login skips cleanly", func(t *testing.T) {
		emptyHome := t.TempDir()
		setMcodeTestHome(t, emptyHome)
		snap, err := probeMcodeRateLimits(context.Background(), Command{})
		if err != nil || snap != nil {
			t.Fatalf("missing login = (%+v, %v), want (nil, nil)", snap, err)
		}
	})
}
