package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// MiniMax Code (mcode) M Plan quota.
//
// mcode exposes no non-interactive quota command, and its app-server
// account/read only reports sign-in state. Its CLI/Desktop keeps a file-backed
// OAuth session under <data dir>/auth/<buildEnv>/<region>/mcode-public/ and
// the official M Plan usage endpoint accepts that session's access token
// (the same flow the mcode TUI /usage view uses).
//
// This prober reads only that file-store session (storeKind=file, never OS
// keychains), validates the active generation and expiry, and calls the
// documented M Plan quota endpoint. Tokens are never logged or persisted.

const (
	mcodeQuotaTimeout      = 12 * time.Second
	mcodeAuthMaxBytes      = 1 << 20
	mcodeQuotaMaxBodyBytes = 512 << 10
	mcodeMaxWindowMinutes  = 366 * 24 * 60
)

var mcodeQuotaEndpointURL = func(region string) string {
	if strings.EqualFold(region, "en") {
		return "https://api.minimax.io/backend/account/token_plan/remains_percent"
	}
	return "https://api.minimaxi.com/backend/account/token_plan/remains_percent"
}

type mcodeAuthState struct {
	SchemaVersion *int   `json:"schemaVersion"`
	Status        string `json:"status"`
	StoreKind     string `json:"storeKind"`
	ClientID      string `json:"clientId"`
	Audience      string `json:"audience"`
	BuildEnv      string `json:"buildEnv"`
	Region        string `json:"region"`
	Generation    *int64 `json:"generation"`
	ExpiresAtMs   *int64 `json:"expiresAtMs"`
}

type mcodeAuthRecord struct {
	AccessToken string `json:"accessToken"`
	Audience    string `json:"audience"`
	ClientID    string `json:"clientId"`
	Generation  *int64 `json:"generation"`
	ExpiresAtMs *int64 `json:"expiresAtMs"`
}

type mcodeAuthFile struct {
	Records map[string]mcodeAuthRecord `json:"records"`
}

type mcodeQuotaResponse struct {
	ModelRemains []map[string]any `json:"model_remains"`
	BaseResp     *struct {
		StatusCode *int   `json:"status_code"`
		StatusMsg  string `json:"status_msg"`
	} `json:"base_resp"`
}

func mcodeDataDir(prefix []string) (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	profile := ""
	for i := 0; i < len(prefix); i++ {
		if prefix[i] == "--profile" && i+1 < len(prefix) {
			profile = prefix[i+1]
			break
		}
		if strings.HasPrefix(prefix[i], "--profile=") {
			profile = strings.TrimPrefix(prefix[i], "--profile=")
			break
		}
	}
	profile = strings.TrimSpace(profile)
	if profile == "" || profile == "default" {
		return filepath.Join(home, ".minimax"), nil
	}
	return filepath.Join(home, ".minimax-"+profile), nil
}

func mcodeAuthDirs(dataDir string) []string {
	return []string{
		filepath.Join(dataDir, "auth", "prod", "cn", "mcode-public"),
		filepath.Join(dataDir, "auth", "prod", "en", "mcode-public"),
	}
}

func readBoundedFile(path string, maxBytes int64) ([]byte, bool) {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxBytes {
		return nil, false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	return data, true
}

// cleanMcodeToken strips an optional Bearer prefix and rejects malformed or
// oversized tokens. It mirrors the CLI's own stored credential validation.
func cleanMcodeToken(raw string) (string, bool) {
	value := strings.TrimSpace(raw)
	if strings.HasPrefix(strings.ToLower(value), "bearer ") {
		value = strings.TrimSpace(value[7:])
	}
	if len(value) < 8 || len(value) > 16384 {
		return "", false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 33 || value[i] > 126 {
			return "", false
		}
	}
	return value, true
}

// readMcodeAccessToken returns the active file-store session token for mcode.
// Missing, expired, keychain-backed, or mismatched sessions return ok=false.
func readMcodeAccessToken(dataDir string, now time.Time) (region, token string, ok bool) {
	for _, dir := range mcodeAuthDirs(dataDir) {
		stateBytes, stateOK := readBoundedFile(filepath.Join(dir, "auth-state.json"), mcodeAuthMaxBytes)
		if !stateOK {
			continue
		}
		var state mcodeAuthState
		if err := json.Unmarshal(stateBytes, &state); err != nil {
			continue
		}
		if state.Status != "authenticated" || state.StoreKind != "file" ||
			state.ClientID != "mcode-public" || state.Audience != "agent-backend" ||
			state.BuildEnv != "prod" || (state.Region != "cn" && state.Region != "en") ||
			state.Generation == nil || *state.Generation < 0 ||
			state.ExpiresAtMs == nil || *state.ExpiresAtMs <= now.UnixMilli() {
			continue
		}
		authBytes, authOK := readBoundedFile(filepath.Join(dir, "auth.json"), mcodeAuthMaxBytes)
		if !authOK {
			continue
		}
		var auth mcodeAuthFile
		if err := json.Unmarshal(authBytes, &auth); err != nil {
			continue
		}
		var active []mcodeAuthRecord
		for _, record := range auth.Records {
			if record.Audience != "agent-backend" || record.ClientID != "mcode-public" ||
				record.Generation == nil || *record.Generation != *state.Generation ||
				record.ExpiresAtMs == nil || *record.ExpiresAtMs != *state.ExpiresAtMs {
				continue
			}
			active = append(active, record)
		}
		if len(active) != 1 {
			continue
		}
		cleaned, valid := cleanMcodeToken(active[0].AccessToken)
		if !valid {
			continue
		}
		return state.Region, cleaned, true
	}
	return "", "", false
}

func mcodeNumeric(raw any) (float64, bool) {
	switch v := raw.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return 0, false
		}
		return v, true
	case float32:
		f := float64(v)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case string:
		s := strings.TrimSpace(v)
		s = strings.TrimSuffix(s, "%")
		s = strings.TrimSpace(s)
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func mcodeInt(raw any) (int64, bool) {
	f, ok := mcodeNumeric(raw)
	if !ok || math.Trunc(f) != f {
		return 0, false
	}
	return int64(f), true
}

func mcodeWindowMinutes(row map[string]any, startKey, endKey string, fallback int64) int64 {
	start := parseFlexibleTimestamp(row[startKey])
	end := parseFlexibleTimestamp(row[endKey])
	if start != nil && end != nil {
		if minutes := int64(end.Sub(*start) / time.Minute); minutes > 0 && minutes <= mcodeMaxWindowMinutes {
			return minutes
		}
	}
	return fallback
}

// parseMcodeQuotaBody maps the M Plan remains_percent payload onto the shared
// rate-limit snapshot. Each plan window is independent: status 3 means the
// plan has no such window, status 2 means it is exhausted.
func parseMcodeQuotaBody(body []byte, now time.Time) (*RateLimitSnapshot, error) {
	var resp mcodeQuotaResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		return nil, fmt.Errorf("mcode quota: invalid response: %w", err)
	}
	if resp.BaseResp != nil && resp.BaseResp.StatusCode != nil && *resp.BaseResp.StatusCode != 0 {
		switch *resp.BaseResp.StatusCode {
		case 1003, 1004, 1016, 401, 403:
			return nil, nil
		default:
			return nil, fmt.Errorf("mcode quota: status %d: %s", *resp.BaseResp.StatusCode, resp.BaseResp.StatusMsg)
		}
	}
	var row map[string]any
	for _, candidate := range resp.ModelRemains {
		name, _ := candidate["model_name"].(string)
		if strings.EqualFold(strings.TrimSpace(name), "general") {
			row = candidate
			break
		}
	}
	if row == nil {
		return nil, nil
	}

	type windowSpec struct {
		kind       string
		prefix     string
		startKey   string
		endKey     string
		defaultMin int64
	}
	specs := []windowSpec{
		{kind: RateLimitWindowSession, prefix: "current_interval_", startKey: "start_time", endKey: "end_time", defaultMin: sessionWindowMinutes},
		{kind: RateLimitWindowWeekly, prefix: "current_weekly_", startKey: "weekly_start_time", endKey: "weekly_end_time", defaultMin: weeklyWindowMinutes},
	}
	var windows []RateLimitWindow
	for _, spec := range specs {
		statusValue, hasStatus := mcodeInt(row[spec.prefix+"status"])
		if hasStatus && statusValue == 3 {
			continue // plan does not have this window
		}
		limited := hasStatus && statusValue == 2

		var used *float64
		if remaining, ok := mcodeNumeric(row[spec.prefix+"remaining_percent"]); ok {
			used = clampPercent(100 - remaining)
		} else if usedRaw, ok := mcodeNumeric(row[spec.prefix+"used_percent"]); ok {
			total := 100.0
			if totalRaw, ok := mcodeNumeric(row[spec.prefix+"total_percent"]); ok && totalRaw > 0 {
				total = totalRaw
			}
			used = clampPercent(usedRaw / total * 100)
		} else if remains, ok := mcodeNumeric(row[spec.prefix+"remains_count"]); ok {
			if total, ok := mcodeNumeric(row[spec.prefix+"total_count"]); ok && total > 0 {
				used = clampPercent(100 * (1 - remains/total))
			}
		}
		if used == nil {
			if !limited {
				continue
			}
			used = clampPercent(100)
		}
		windowStatus := RateLimitStatusAllowed
		if limited || *used >= 100 {
			windowStatus = RateLimitStatusRejected
			if limited {
				used = clampPercent(100)
			}
		}
		windows = append(windows, RateLimitWindow{
			Kind:          spec.kind,
			UsedPercent:   used,
			WindowMinutes: mcodeWindowMinutes(row, spec.startKey, spec.endKey, spec.defaultMin),
			ResetsAt:      parseFlexibleTimestamp(row[spec.endKey]),
			Status:        windowStatus,
		})
	}
	if len(windows) == 0 {
		return nil, nil
	}
	sortRateLimitWindows(windows)
	status := RateLimitStatusAllowed
	for _, window := range windows {
		if window.Status == RateLimitStatusRejected {
			status = RateLimitStatusRejected
			break
		}
	}
	return &RateLimitSnapshot{
		PlanType:   "M Plan",
		Status:     status,
		Windows:    windows,
		ObservedAt: now.UTC(),
	}, nil
}

func probeMcodeRateLimits(ctx context.Context, cmd Command) (*RateLimitSnapshot, error) {
	dataDir, err := mcodeDataDir(cmd.Prefix)
	if err != nil {
		return nil, nil
	}
	now := time.Now()
	region, token, ok := readMcodeAccessToken(dataDir, now)
	if !ok {
		return nil, nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, mcodeQuotaTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, mcodeQuotaEndpointURL(region), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	client := &http.Client{
		Timeout: mcodeQuotaTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("mcode quota request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("mcode quota: http %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, mcodeQuotaMaxBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(body) > mcodeQuotaMaxBodyBytes {
		return nil, fmt.Errorf("mcode quota response exceeded %d bytes", mcodeQuotaMaxBodyBytes)
	}
	return parseMcodeQuotaBody(body, now)
}
