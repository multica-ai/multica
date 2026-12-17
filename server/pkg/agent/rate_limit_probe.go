package agent

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Active rate-limit probing for agent CLIs (MUL-11464).
//
// Alongside passive observations emitted during Claude Code and Codex tasks,
// the daemon periodically probes installed CLIs so users can inspect remaining
// quota in the bottom bar and runtime pages even when a runtime is idle — and
// across providers whose CLIs do not emit passive rate-limit events during
// execution (Antigravity, Copilot, Kimi, Grok).
//
// Safety invariants:
//   - Strictly read-only: never writes, refreshes, or mutates local CLI credentials.
//   - Strictly bounded: every subprocess and HTTP request carries an explicit timeout
//     and response size limit.
//   - Zero billed prompts: Antigravity requires >= 1.1.11 and guards against any
//     model turn evidence; API-key sessions skip silently.

// ErrRateLimitProbePermanentSkip tells the daemon to stop probing a runtime
// until the daemon restarts (for example, an older CLI build that lacks the
// non-interactive usage subcommand).
var ErrRateLimitProbePermanentSkip = errors.New("rate limit probe unsupported for this runtime")

// errProbeOutputOverflow is returned when a probe subprocess writes more bytes
// to stdout than rateLimitProbeMaxBodyBytes, making it impossible to confirm
// that trailing safety markers were not truncated.
var errProbeOutputOverflow = errors.New("rate limit probe stdout exceeded limit")

const (
	claudeOAuthUsageURL        = "https://api.anthropic.com/api/oauth/usage"
	claudeKeychainServiceName  = "Claude Code-credentials"
	defaultKimiOAuthHost       = "https://auth.kimi.com"
	defaultKimiBaseURL         = "https://api.kimi.com/coding/v1"
	rateLimitProbeHTTPTimeout  = 10 * time.Second
	rateLimitProbeMaxBodyBytes = 512 << 10
	codexRPCProbeTimeout       = 10 * time.Second
	antigravityVersionTimeout  = 5 * time.Second
	antigravityUsageTimeout    = 25 * time.Second
	copilotUsageTimeout        = 8 * time.Second
	grokUsageTimeout           = 8 * time.Second
)

var rateLimitProbeProviders = map[string]bool{
	"claude":      true,
	"codex":       true,
	"antigravity": true,
	"copilot":     true,
	"kimi":        true,
	"grok":        true,
}

// SupportsRateLimitProbe reports whether provider has an active rate-limit
// prober the daemon can run periodically.
func SupportsRateLimitProbe(provider string) bool {
	return rateLimitProbeProviders[provider]
}

// ProbesRateLimitsViaCommand reports whether provider's active rate-limit
// prober executes the runtime's configured Command (so custom profile binaries
// and launch prefixes apply to the probe). Providers returning false read
// ambient host credentials instead and must not be actively probed for custom
// runtime profiles whose command may target a different account.
func ProbesRateLimitsViaCommand(provider string) bool {
	switch provider {
	case "codex", "antigravity", "grok":
		return true
	default:
		return false
	}
}

func sameExecutablePath(a, b string) bool {
	absA, errA := filepath.Abs(a)
	absB, errB := filepath.Abs(b)
	if errA != nil || errB != nil {
		return filepath.Clean(a) == filepath.Clean(b)
	}
	if evalA, err := filepath.EvalSymlinks(absA); err == nil {
		absA = evalA
	}
	if evalB, err := filepath.EvalSymlinks(absB); err == nil {
		absB = evalB
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(absA, absB)
	}
	return absA == absB
}

// isDefaultCLICommand reports whether cmd represents the built-in default CLI
// executable without a custom wrapper or launch prefix. Providers whose active
// prober reads ambient host credentials (Claude, Copilot, Kimi) refuse to probe
// non-default commands so a custom profile never reports the user's personal
// subscription quota under a different account's runtime.
func isDefaultCLICommand(cmd Command, defaultNames ...string) bool {
	if len(cmd.Prefix) > 0 {
		return false
	}
	p := strings.TrimSpace(cmd.Path)
	if p == "" {
		return true
	}
	base := strings.ToLower(filepath.Base(p))
	base = strings.TrimSuffix(base, ".exe")
	base = strings.TrimSuffix(base, ".cmd")
	base = strings.TrimSuffix(base, ".bat")
	matched := false
	for _, name := range defaultNames {
		if base == name {
			matched = true
			break
		}
	}
	if !matched {
		return false
	}
	if filepath.Base(p) != p && len(defaultNames) > 0 {
		if looked, err := exec.LookPath(defaultNames[0]); err == nil {
			if !sameExecutablePath(p, looked) {
				return false
			}
		}
	}
	return true
}

// ProbeRateLimits queries the current account quota/rate-limit snapshot for
// provider using cmd. Returning (nil, nil) means no quota applies or the CLI
// is not signed in with a subscription account (not an error).
func ProbeRateLimits(ctx context.Context, provider string, cmd Command) (*RateLimitSnapshot, error) {
	switch provider {
	case "claude":
		if !isDefaultCLICommand(cmd, "claude") {
			return nil, nil
		}
		return probeClaudeRateLimits(ctx)
	case "codex":
		return probeCodexRateLimits(ctx, cmd)
	case "antigravity":
		return probeAntigravityRateLimits(ctx, cmd)
	case "copilot":
		if !isDefaultCLICommand(cmd, "copilot", "github-copilot-cli") {
			return nil, nil
		}
		return probeCopilotRateLimits(ctx)
	case "kimi":
		if !isDefaultCLICommand(cmd, "kimi") {
			return nil, nil
		}
		return probeKimiRateLimits(ctx)
	case "grok":
		return probeGrokRateLimits(ctx, cmd)
	default:
		return nil, nil
	}
}

func sortRateLimitWindows(windows []RateLimitWindow) {
	sort.SliceStable(windows, func(i, j int) bool {
		a, b := windows[i], windows[j]
		if rateLimitWindowOrder[a.Kind] != rateLimitWindowOrder[b.Kind] {
			return rateLimitWindowOrder[a.Kind] < rateLimitWindowOrder[b.Kind]
		}
		if a.WindowMinutes != b.WindowMinutes {
			return a.WindowMinutes < b.WindowMinutes
		}
		return a.Label < b.Label
	})
}

func clampPercent(v float64) *float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return nil
	}
	if v < 0 {
		v = 0
	}
	if v > 100 {
		v = 100
	}
	return &v
}

func parseFlexibleTimestamp(raw any) *time.Time {
	switch v := raw.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 {
			return nil
		}
		sec := int64(v)
		if v > 1e10 {
			t := time.UnixMilli(int64(v)).UTC()
			return &t
		}
		t := time.Unix(sec, 0).UTC()
		return &t
	case int64:
		if v <= 0 {
			return nil
		}
		if v > 1e10 {
			t := time.UnixMilli(v).UTC()
			return &t
		}
		t := time.Unix(v, 0).UTC()
		return &t
	case string:
		s := strings.TrimSpace(v)
		if s == "" {
			return nil
		}
		if n, err := strconv.ParseFloat(s, 64); err == nil && n > 0 {
			return parseFlexibleTimestamp(n)
		}
		for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02"} {
			if t, err := time.Parse(layout, s); err == nil {
				u := t.UTC()
				return &u
			}
		}
	}
	return nil
}

func probeHTTPClient(timeout time.Duration) *http.Client {
	return &http.Client{Timeout: timeout}
}

func runProbeCommand(ctx context.Context, timeout time.Duration, extraEnv []string, bin string, args ...string) ([]byte, []byte, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var env []string
	if len(extraEnv) > 0 {
		env = append(os.Environ(), extraEnv...)
	}
	proc := Command{Path: bin}.exec(cmdCtx, args...)
	col, err := startCollector(proc, env)
	if err != nil {
		return nil, nil, err
	}
	col.stdout.mu.Lock()
	col.stdout.max = rateLimitProbeMaxBodyBytes
	col.stdout.mu.Unlock()

	finalize := func(runErr error) ([]byte, []byte, error) {
		out := col.stdout.snapshot()
		errOut := col.stderr.snapshot()
		overflowed := col.stdout.overflowed() || len(out) > rateLimitProbeMaxBodyBytes
		if len(out) > rateLimitProbeMaxBodyBytes {
			out = out[:rateLimitProbeMaxBodyBytes]
		}
		if overflowed {
			if runErr != nil {
				return out, errOut, fmt.Errorf("%w: %w", runErr, errProbeOutputOverflow)
			}
			return out, errOut, errProbeOutputOverflow
		}
		return out, errOut, runErr
	}

	select {
	case <-col.waitDone:
		col.awaitOutputAfterExit(cmdCtx, nil)
		col.finish()
		return finalize(col.waitErr)
	case <-cmdCtx.Done():
		col.finish()
		return finalize(cmdCtx.Err())
	}
}

// --- Claude Code (read-only OAuth usage endpoint) --------------------------

type claudeCredentialsFile struct {
	ClaudeAiOauth *struct {
		AccessToken      string `json:"accessToken"`
		SubscriptionType string `json:"subscriptionType"`
		RateLimitTier    string `json:"rateLimitTier"`
	} `json:"claudeAiOauth"`
}

var claudeMaxMultiplierRe = regexp.MustCompile(`(?i)(?:^|_)max_(\d+x)$`)

func formatClaudePlanType(subscription, tier string) string {
	plan := strings.TrimSpace(subscription)
	if plan == "" {
		return ""
	}
	if strings.EqualFold(plan, "max") {
		if m := claudeMaxMultiplierRe.FindStringSubmatch(strings.TrimSpace(tier)); len(m) == 2 {
			return "max_" + strings.ToLower(m[1])
		}
	}
	return plan
}

func parseClaudeCredentialsJSON(raw []byte) (token, planType string) {
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	var creds claudeCredentialsFile
	if err := json.Unmarshal(raw, &creds); err != nil || creds.ClaudeAiOauth == nil {
		return "", ""
	}
	return strings.TrimSpace(creds.ClaudeAiOauth.AccessToken),
		formatClaudePlanType(creds.ClaudeAiOauth.SubscriptionType, creds.ClaudeAiOauth.RateLimitTier)
}

func readClaudeOAuthToken(ctx context.Context) (token, planType string) {
	if strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY")) != "" {
		return "", ""
	}
	var defaultDir string
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		defaultDir = filepath.Join(home, ".claude")
	}
	envDir := strings.TrimSpace(os.Getenv("CLAUDE_CONFIG_DIR"))
	isCustomConfigDir := envDir != "" && (defaultDir == "" || !sameExecutablePath(envDir, defaultDir))
	configDir := envDir
	if configDir == "" {
		configDir = defaultDir
	}
	if configDir != "" {
		if data, err := os.ReadFile(filepath.Join(configDir, ".credentials.json")); err == nil {
			if tok, plan := parseClaudeCredentialsJSON(data); tok != "" {
				return tok, plan
			}
		}
	}
	// Only fall back to macOS's default personal Keychain item when using the
	// default ~/.claude config directory. When an isolated CLAUDE_CONFIG_DIR is
	// explicitly set and has no credentials file, skip probing rather than
	// attributing the default personal subscription to a separate account.
	if runtime.GOOS == "darwin" && !isCustomConfigDir {
		stdout, _, err := runProbeCommand(ctx, 5*time.Second, nil, "security", "find-generic-password", "-s", claudeKeychainServiceName, "-w")
		if err == nil && len(bytes.TrimSpace(stdout)) > 0 {
			if tok, plan := parseClaudeCredentialsJSON(bytes.TrimSpace(stdout)); tok != "" {
				return tok, plan
			}
		}
	}
	return "", ""
}

type claudeOAuthUsageWindow struct {
	Utilization    *float64 `json:"utilization"`
	UsedPercentage *float64 `json:"used_percentage"`
	ResetsAt       any      `json:"resets_at"`
}

type claudeOAuthUsageResponse struct {
	FiveHour       *claudeOAuthUsageWindow `json:"five_hour"`
	SevenDay       *claudeOAuthUsageWindow `json:"seven_day"`
	SevenDayOpus   *claudeOAuthUsageWindow `json:"seven_day_opus"`
	SevenDaySonnet *claudeOAuthUsageWindow `json:"seven_day_sonnet"`
	ExtraUsage     *struct {
		IsEnabled    bool     `json:"is_enabled"`
		MonthlyLimit *float64 `json:"monthly_limit"`
		UsedCredits  *float64 `json:"used_credits"`
	} `json:"extra_usage"`
}

func parseClaudeOAuthUsageResponse(raw []byte, planType string, now time.Time) (*RateLimitSnapshot, error) {
	var resp claudeOAuthUsageResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	addWindow := func(windows *[]RateLimitWindow, kind string, minutes int64, w *claudeOAuthUsageWindow) {
		if w == nil {
			return
		}
		var pct *float64
		if w.Utilization != nil {
			pct = clampPercent(*w.Utilization)
		} else if w.UsedPercentage != nil {
			pct = clampPercent(*w.UsedPercentage)
		}
		if pct == nil {
			return
		}
		status := RateLimitStatusAllowed
		if *pct >= 100 {
			status = RateLimitStatusRejected
		} else if *pct >= 70 {
			status = RateLimitStatusWarning
		}
		*windows = append(*windows, RateLimitWindow{
			Kind:          kind,
			UsedPercent:   pct,
			WindowMinutes: minutes,
			ResetsAt:      parseFlexibleTimestamp(w.ResetsAt),
			Status:        status,
		})
	}
	var windows []RateLimitWindow
	addWindow(&windows, RateLimitWindowSession, sessionWindowMinutes, resp.FiveHour)
	addWindow(&windows, RateLimitWindowWeekly, weeklyWindowMinutes, resp.SevenDay)
	addWindow(&windows, RateLimitWindowWeeklyOpus, weeklyWindowMinutes, resp.SevenDayOpus)
	addWindow(&windows, RateLimitWindowWeeklySonnet, weeklyWindowMinutes, resp.SevenDaySonnet)
	if len(windows) == 0 {
		return nil, nil
	}
	sortRateLimitWindows(windows)
	snap := &RateLimitSnapshot{
		PlanType:   planType,
		Windows:    windows,
		ObservedAt: now.UTC(),
	}
	return snap, nil
}

func probeClaudeRateLimits(ctx context.Context) (*RateLimitSnapshot, error) {
	token, planType := readClaudeOAuthToken(ctx)
	if token == "" {
		return nil, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, claudeOAuthUsageURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("User-Agent", "claude-code/2.1.0")
	req.Header.Set("Accept", "application/json")

	res, err := probeHTTPClient(rateLimitProbeHTTPTimeout).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return nil, nil
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("claude oauth usage http %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, rateLimitProbeMaxBodyBytes))
	if err != nil {
		return nil, err
	}
	return parseClaudeOAuthUsageResponse(body, planType, time.Now())
}

// --- Codex (codex app-server JSON-RPC account/rateLimits/read) -------------

func probeCodexRateLimits(ctx context.Context, cmd Command) (*RateLimitSnapshot, error) {
	if strings.TrimSpace(os.Getenv("OPENAI_API_KEY")) != "" {
		return nil, nil
	}
	bin := cmd.Path
	if bin == "" {
		bin = "codex"
	}
	probeCtx, cancel := context.WithTimeout(ctx, codexRPCProbeTimeout)
	defer cancel()

	proc := Command{Path: bin, Prefix: cmd.Prefix}.exec(probeCtx, "app-server")
	hideAgentWindow(proc)

	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		_ = stdinR.Close()
		_ = stdinW.Close()
		return nil, err
	}
	proc.Stdin = stdinR
	proc.Stdout = stdoutW
	// Leave Stderr nil so os/exec wires fd 2 directly to os.DevNull with no
	// extra pipe or io.Copy goroutine (io.Discard creates a pipe that blocks
	// proc.Wait() if a detached grandchild inherits stderr).
	proc.Stderr = nil

	if err := startOwnedProcessTree(proc, slog.Default()); err != nil {
		releaseProcessGroup(proc)
		_ = stdinR.Close()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		_ = stdoutW.Close()
		return nil, err
	}
	// Drop child ends immediately so parent never holds write end of stdout open.
	_ = stdinR.Close()
	_ = stdoutW.Close()

	// On context expiry/cancel, kill the full process tree and close the pipe
	// read end immediately so scanner.Scan() unblocks even if a descendant
	// inherited stdout.
	stopWatch := context.AfterFunc(probeCtx, func() {
		reapProcessTree(proc)
		_ = stdinW.Close()
		_ = stdoutR.Close()
	})
	defer func() {
		stopWatch()
		_ = stdinW.Close()
		_ = stdoutR.Close()
		reapProcessTree(proc)
		_ = waitProcessGroupGone(proc, collectReapWindow)
		_ = proc.Wait()
		releaseProcessGroup(proc)
	}()

	writeRPC := func(msg any) error {
		b, err := json.Marshal(msg)
		if err != nil {
			return err
		}
		_, err = stdinW.Write(append(b, '\n'))
		return err
	}
	if err := writeRPC(map[string]any{
		"jsonrpc": "2.0",
		"id":      1,
		"method":  "initialize",
		"params": map[string]any{
			"clientInfo": map[string]any{"name": "multica", "version": "1.0.0"},
		},
	}); err != nil {
		if probeCtx.Err() != nil {
			return nil, probeCtx.Err()
		}
		return nil, err
	}

	scanner := bufio.NewScanner(stdoutR)
	scanner.Buffer(make([]byte, 0, 64<<10), rateLimitProbeMaxBodyBytes)
	sentRead := false
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var env struct {
			ID     *int            `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  *struct {
				Code    int    `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal(line, &env); err != nil || env.ID == nil {
			continue
		}
		if *env.ID == 1 && !sentRead {
			if env.Error != nil {
				return nil, fmt.Errorf("codex initialize rpc error %d: %s", env.Error.Code, env.Error.Message)
			}
			sentRead = true
			_ = writeRPC(map[string]any{"jsonrpc": "2.0", "method": "initialized", "params": map[string]any{}})
			if err := writeRPC(map[string]any{"jsonrpc": "2.0", "id": 2, "method": "account/rateLimits/read", "params": map[string]any{}}); err != nil {
				if probeCtx.Err() != nil {
					return nil, probeCtx.Err()
				}
				return nil, err
			}
			continue
		}
		if *env.ID == 2 {
			if env.Error != nil {
				// Method not found or unauthenticated/API-key account: skip cleanly.
				if env.Error.Code == -32601 || strings.Contains(strings.ToLower(env.Error.Message), "auth") || strings.Contains(strings.ToLower(env.Error.Message), "api key") {
					return nil, nil
				}
				return nil, fmt.Errorf("codex rateLimits/read rpc error %d: %s", env.Error.Code, env.Error.Message)
			}
			var resultMap map[string]any
			if err := json.Unmarshal(env.Result, &resultMap); err != nil {
				return nil, err
			}
			u, ok := parseCodexRateLimitsUpdated(resultMap)
			if !ok || len(u.windows) == 0 {
				return nil, nil
			}
			sortRateLimitWindows(u.windows)
			return &RateLimitSnapshot{
				PlanType:   u.planType,
				Status:     u.status,
				Windows:    u.windows,
				Credits:    u.credits,
				ObservedAt: time.Now().UTC(),
			}, nil
		}
	}
	if probeCtx.Err() != nil {
		return nil, probeCtx.Err()
	}
	return nil, scanner.Err()
}

// --- Antigravity (agy usage --output-format json) --------------------------

var semverExtractRe = regexp.MustCompile(`\b(\d+)\.(\d+)\.(\d+)\b`)

func parseSemverTriple(raw string) (major, minor, patch int, ok bool) {
	m := semverExtractRe.FindStringSubmatch(raw)
	if len(m) != 4 {
		return 0, 0, 0, false
	}
	a, err1 := strconv.Atoi(m[1])
	b, err2 := strconv.Atoi(m[2])
	c, err3 := strconv.Atoi(m[3])
	if err1 != nil || err2 != nil || err3 != nil {
		return 0, 0, 0, false
	}
	return a, b, c, true
}

func semverAtLeast(raw string, minMajor, minMinor, minPatch int) bool {
	a, b, c, ok := parseSemverTriple(raw)
	if !ok {
		return false
	}
	if a != minMajor {
		return a > minMajor
	}
	if b != minMinor {
		return b > minMinor
	}
	return c >= minPatch
}

type antigravityRawBucket struct {
	ID                string   `json:"id"`
	Name              string   `json:"name"`
	Window            string   `json:"window"`
	RemainingFraction *float64 `json:"remaining_fraction"`
	ResetTime         any      `json:"reset_time"`
	Disabled          bool     `json:"disabled"`
}

type antigravityRawGroup struct {
	Name    string                 `json:"name"`
	Buckets []antigravityRawBucket `json:"buckets"`
}

type antigravityEnvelope struct {
	Status         string `json:"status"`
	NumTurns       int    `json:"num_turns"`
	ConversationID string `json:"conversation_id"`
	DeniedActions  []any  `json:"denied_actions"`
	Command        *struct {
		Name string `json:"name"`
		Data *struct {
			Groups []antigravityRawGroup `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

func antigravityWindowKindAndMinutes(window string) (string, int64) {
	w := strings.ToLower(strings.TrimSpace(window))
	switch {
	case w == "5h" || w == "5_hour" || w == "five_hour" || w == "session":
		return RateLimitWindowSession, sessionWindowMinutes
	case w == "weekly" || w == "7d" || w == "7_day" || w == "seven_day" || w == "week":
		return RateLimitWindowWeekly, weeklyWindowMinutes
	case w == "monthly" || w == "30d" || w == "month":
		return RateLimitWindowMonthly, monthlyWindowMinutes
	default:
		return RateLimitWindowOther, 0
	}
}

func isAntigravityEnvelope(env antigravityEnvelope) bool {
	return env.Status != "" || env.NumTurns > 0 || strings.TrimSpace(env.ConversationID) != "" || len(env.DeniedActions) > 0 || env.Command != nil
}

func decodeAntigravityEnvelopes(stdout []byte) []antigravityEnvelope {
	var out []antigravityEnvelope
	rest := stdout
	for len(rest) > 0 {
		idx := bytes.IndexByte(rest, '{')
		if idx < 0 {
			break
		}
		rest = rest[idx:]
		dec := json.NewDecoder(bytes.NewReader(rest))
		var env antigravityEnvelope
		if err := dec.Decode(&env); err == nil {
			if isAntigravityEnvelope(env) {
				out = append(out, env)
			}
			consumed := int(dec.InputOffset())
			if consumed <= 0 {
				consumed = 1
			}
			rest = rest[consumed:]
			continue
		}
		rest = rest[1:]
	}
	return out
}

func parseAntigravityUsageStdout(stdout []byte, now time.Time) (*RateLimitSnapshot, bool, error) {
	envelopes := decodeAntigravityEnvelopes(stdout)
	// Safety guard (matching Orca): inspect the entire output first. If ANY
	// envelope indicates agy ran a billed model turn, reject the snapshot and
	// signal permanent skip even if an earlier line contained usage data.
	for _, env := range envelopes {
		if env.NumTurns > 0 || strings.TrimSpace(env.ConversationID) != "" || len(env.DeniedActions) > 0 {
			return nil, true, nil
		}
	}
	for _, env := range envelopes {
		if env.Status != "SUCCESS" || env.Command == nil || env.Command.Name != "usage" || env.Command.Data == nil {
			continue
		}
		var windows []RateLimitWindow
		for _, g := range env.Command.Data.Groups {
			groupName := strings.TrimSpace(g.Name)
			if groupName == "" {
				continue
			}
			var enabled []antigravityRawBucket
			for _, b := range g.Buckets {
				if !b.Disabled && strings.TrimSpace(b.ID) != "" && b.RemainingFraction != nil {
					enabled = append(enabled, b)
				}
			}
			for _, b := range enabled {
				used := clampPercent((1 - *b.RemainingFraction) * 100)
				if used == nil {
					continue
				}
				kind, mins := antigravityWindowKindAndMinutes(b.Window)
				label := groupName
				bucketName := strings.TrimSpace(b.Name)
				if len(enabled) > 1 && bucketName != "" {
					label = groupName + " · " + bucketName
				}
				if len(label) > 64 {
					label = label[:64]
				}
				status := RateLimitStatusAllowed
				if *used >= 100 {
					status = RateLimitStatusRejected
				} else if *used >= 70 {
					status = RateLimitStatusWarning
				}
				windows = append(windows, RateLimitWindow{
					Kind:          kind,
					Label:         label,
					UsedPercent:   used,
					WindowMinutes: mins,
					ResetsAt:      parseFlexibleTimestamp(b.ResetTime),
					Status:        status,
				})
			}
		}
		if len(windows) == 0 {
			return nil, false, nil
		}
		sortRateLimitWindows(windows)
		return &RateLimitSnapshot{
			Windows:    windows,
			ObservedAt: now.UTC(),
		}, false, nil
	}
	return nil, false, nil
}

func probeAntigravityRateLimits(ctx context.Context, cmd Command) (*RateLimitSnapshot, error) {
	bin := cmd.Path
	if bin == "" {
		bin = "agy"
	}
	env := []string{"AGY_CLI_DISABLE_AUTO_UPDATE=true"}
	verArgs := append(append([]string{}, cmd.Prefix...), "--version")
	verOut, _, err := runProbeCommand(ctx, antigravityVersionTimeout, env, bin, verArgs...)
	if err != nil {
		return nil, err
	}
	verStr := strings.TrimSpace(string(verOut))
	if !semverAtLeast(verStr, 1, 1, 11) {
		return nil, ErrRateLimitProbePermanentSkip
	}
	var usageArgs []string
	if semverAtLeast(verStr, 1, 5, 22) {
		usageArgs = append(append([]string{}, cmd.Prefix...), "usage", "--output-format", "json")
	} else {
		usageArgs = append(append([]string{}, cmd.Prefix...), "-p", "/usage", "--output-format", "json", "--print-timeout", "20s")
	}
	stdout, _, err := runProbeCommand(ctx, antigravityUsageTimeout, env, bin, usageArgs...)
	if errors.Is(err, errProbeOutputOverflow) {
		// Stdout was truncated, so trailing billed-turn evidence may have been
		// dropped. Fail closed: discard any partial snapshot and permanently
		// skip further automatic retries.
		return nil, ErrRateLimitProbePermanentSkip
	}
	snap, ranTurn, parseErr := parseAntigravityUsageStdout(stdout, time.Now())
	if ranTurn {
		return nil, ErrRateLimitProbePermanentSkip
	}
	if parseErr != nil {
		return nil, parseErr
	}
	if snap != nil {
		return snap, nil
	}
	return nil, err
}

// --- GitHub Copilot CLI (gh api /copilot_internal/user) --------------------

type copilotQuotaBucket struct {
	Entitlement      *float64 `json:"entitlement"`
	Remaining        *float64 `json:"remaining"`
	QuotaRemaining   *float64 `json:"quota_remaining"`
	PercentRemaining *float64 `json:"percent_remaining"`
	Unlimited        bool     `json:"unlimited"`
}

type copilotUserResponse struct {
	CopilotPlan       string `json:"copilot_plan"`
	AccessTypeSKU     string `json:"access_type_sku"`
	QuotaResetDateUTC string `json:"quota_reset_date_utc"`
	QuotaResetDate    string `json:"quota_reset_date"`
	QuotaSnapshots    *struct {
		PremiumInteractions *copilotQuotaBucket `json:"premium_interactions"`
		Chat                *copilotQuotaBucket `json:"chat"`
		Completions         *copilotQuotaBucket `json:"completions"`
	} `json:"quota_snapshots"`
}

func parseCopilotUserResponse(raw []byte, now time.Time) (*RateLimitSnapshot, error) {
	var resp copilotUserResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	if resp.QuotaSnapshots == nil {
		return nil, nil
	}
	resetStr := resp.QuotaResetDateUTC
	if resetStr == "" {
		resetStr = resp.QuotaResetDate
	}
	resetsAt := parseFlexibleTimestamp(resetStr)

	var windows []RateLimitWindow
	addBucket := func(label string, b *copilotQuotaBucket) {
		if b == nil || b.Unlimited {
			return
		}
		var used *float64
		if b.PercentRemaining != nil {
			used = clampPercent(100 - *b.PercentRemaining)
		} else if b.Entitlement != nil && *b.Entitlement > 0 {
			rem := b.Remaining
			if rem == nil {
				rem = b.QuotaRemaining
			}
			if rem != nil {
				used = clampPercent(((*b.Entitlement - *rem) / *b.Entitlement) * 100)
			}
		}
		if used == nil {
			return
		}
		status := RateLimitStatusAllowed
		if *used >= 100 {
			status = RateLimitStatusRejected
		} else if *used >= 70 {
			status = RateLimitStatusWarning
		}
		windows = append(windows, RateLimitWindow{
			Kind:          RateLimitWindowMonthly,
			Label:         label,
			UsedPercent:   used,
			WindowMinutes: monthlyWindowMinutes,
			ResetsAt:      resetsAt,
			Status:        status,
		})
	}
	addBucket("Premium", resp.QuotaSnapshots.PremiumInteractions)
	addBucket("Chat", resp.QuotaSnapshots.Chat)
	addBucket("Completions", resp.QuotaSnapshots.Completions)
	if len(windows) == 0 {
		return nil, nil
	}
	plan := strings.TrimSpace(resp.CopilotPlan)
	if plan == "" {
		plan = strings.TrimSpace(resp.AccessTypeSKU)
	}
	return &RateLimitSnapshot{
		PlanType:   plan,
		Windows:    windows,
		ObservedAt: now.UTC(),
	}, nil
}

func probeCopilotRateLimits(ctx context.Context) (*RateLimitSnapshot, error) {
	if host := strings.TrimSpace(os.Getenv("GH_HOST")); host != "" && !strings.EqualFold(host, "github.com") {
		return nil, nil
	}
	ghPath, err := exec.LookPath("gh")
	if err != nil {
		return nil, nil
	}
	stdout, _, err := runProbeCommand(ctx, copilotUsageTimeout, []string{"GH_HOST=github.com"}, ghPath, "api", "/copilot_internal/user")
	if err != nil {
		return nil, nil
	}
	return parseCopilotUserResponse(stdout, time.Now())
}

// --- Kimi Code (read-only ~/.kimi/credentials + GET /usages) ---------------

func resolveKimiAuthLocation(baseURLOverride, oauthHostOverride string) (tokenName, usageURL string) {
	baseURL := strings.TrimRight(strings.TrimSpace(baseURLOverride), "/")
	oauthHost := strings.TrimRight(strings.TrimSpace(oauthHostOverride), "/")
	if baseURL == "" {
		baseURL = defaultKimiBaseURL
	}
	if oauthHost == "" {
		oauthHost = defaultKimiOAuthHost
	}
	if oauthHost == defaultKimiOAuthHost && baseURL == defaultKimiBaseURL {
		return "kimi-code", baseURL + "/usages"
	}
	scope := fmt.Sprintf(`{"oauthHost":%q,"baseUrl":%q}`, oauthHost, baseURL)
	sum := sha256.Sum256([]byte(scope))
	return "kimi-code-env-" + hex.EncodeToString(sum[:])[:16], baseURL + "/usages"
}

type kimiUsageDetail struct {
	Limit     json.RawMessage `json:"limit"`
	Used      json.RawMessage `json:"used"`
	Remaining json.RawMessage `json:"remaining"`
	ResetTime string          `json:"resetTime"`
	ResetAt   string          `json:"resetAt"`
}

type kimiUsageResponse struct {
	Usage  *kimiUsageDetail `json:"usage"`
	Limits []struct {
		Window *struct {
			Duration json.RawMessage `json:"duration"`
			TimeUnit string          `json:"timeUnit"`
		} `json:"window"`
		Detail *kimiUsageDetail `json:"detail"`
	} `json:"limits"`
	Usages *struct {
		LimitMonthTotal *struct {
			UsedRatio json.RawMessage `json:"used_ratio"`
			ResetTime string          `json:"reset_time"`
		} `json:"limit_month_total"`
	} `json:"usages"`
}

func parseFlexibleNumber(raw json.RawMessage) (float64, bool) {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return 0, false
	}
	s = strings.Trim(s, `"`)
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

func kimiWindowMinutes(duration float64, unit string) int64 {
	u := strings.ToUpper(strings.TrimSpace(unit))
	switch {
	case strings.Contains(u, "MINUTE"):
		return int64(math.Round(duration))
	case strings.Contains(u, "HOUR"):
		return int64(math.Round(duration * 60))
	case strings.Contains(u, "DAY"):
		return int64(math.Round(duration * 60 * 24))
	case strings.Contains(u, "SECOND"):
		return int64(math.Round(duration / 60))
	default:
		return int64(math.Round(duration))
	}
}

func parseKimiUsageResponse(raw []byte, now time.Time) (*RateLimitSnapshot, error) {
	var resp kimiUsageResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, err
	}
	mapDetail := func(d *kimiUsageDetail, kind string, mins int64) *RateLimitWindow {
		if d == nil {
			return nil
		}
		limit, okL := parseFlexibleNumber(d.Limit)
		if !okL || limit <= 0 {
			return nil
		}
		used, okU := parseFlexibleNumber(d.Used)
		if !okU {
			rem, okR := parseFlexibleNumber(d.Remaining)
			if !okR {
				return nil
			}
			used = limit - rem
		}
		pct := clampPercent((used / limit) * 100)
		if pct == nil {
			return nil
		}
		reset := d.ResetTime
		if reset == "" {
			reset = d.ResetAt
		}
		return &RateLimitWindow{
			Kind:          kind,
			UsedPercent:   pct,
			WindowMinutes: mins,
			ResetsAt:      parseFlexibleTimestamp(reset),
		}
	}

	var windows []RateLimitWindow
	var bestSession *RateLimitWindow
	var bestSessionDiff int64 = math.MaxInt64
	for _, entry := range resp.Limits {
		mins := int64(sessionWindowMinutes)
		if entry.Window != nil {
			if dur, ok := parseFlexibleNumber(entry.Window.Duration); ok && dur > 0 {
				mins = kimiWindowMinutes(dur, entry.Window.TimeUnit)
			}
		}
		w := mapDetail(entry.Detail, RateLimitWindowSession, mins)
		if w == nil {
			continue
		}
		diff := mins - sessionWindowMinutes
		if diff < 0 {
			diff = -diff
		}
		if bestSession == nil || diff < bestSessionDiff {
			bestSession = w
			bestSessionDiff = diff
		}
	}
	if bestSession != nil {
		windows = append(windows, *bestSession)
	}
	if weekly := mapDetail(resp.Usage, RateLimitWindowWeekly, weeklyWindowMinutes); weekly != nil {
		windows = append(windows, *weekly)
	}
	if resp.Usages != nil && resp.Usages.LimitMonthTotal != nil {
		if ratio, ok := parseFlexibleNumber(resp.Usages.LimitMonthTotal.UsedRatio); ok {
			if pct := clampPercent(ratio * 100); pct != nil {
				windows = append(windows, RateLimitWindow{
					Kind:          RateLimitWindowMonthly,
					UsedPercent:   pct,
					WindowMinutes: monthlyWindowMinutes,
					ResetsAt:      parseFlexibleTimestamp(resp.Usages.LimitMonthTotal.ResetTime),
				})
			}
		}
	}
	if len(windows) == 0 {
		return nil, nil
	}
	sortRateLimitWindows(windows)
	return &RateLimitSnapshot{
		Windows:    windows,
		ObservedAt: now.UTC(),
	}, nil
}

func probeKimiRateLimits(ctx context.Context) (*RateLimitSnapshot, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil, nil
	}
	kimiHome := filepath.Join(home, ".kimi")
	if envHome := strings.TrimSpace(os.Getenv("KIMI_HOME")); envHome != "" {
		kimiHome = envHome
	}
	oauthHost := os.Getenv("KIMI_CODE_OAUTH_HOST")
	if oauthHost == "" {
		oauthHost = os.Getenv("KIMI_OAUTH_HOST")
	}
	tokenName, usageURL := resolveKimiAuthLocation(os.Getenv("KIMI_CODE_BASE_URL"), oauthHost)
	rawCreds, err := os.ReadFile(filepath.Join(kimiHome, "credentials", tokenName+".json"))
	if err != nil {
		return nil, nil
	}
	var creds struct {
		AccessToken string   `json:"access_token"`
		ExpiresAt   *float64 `json:"expires_at"`
	}
	if err := json.Unmarshal(rawCreds, &creds); err != nil || strings.TrimSpace(creds.AccessToken) == "" {
		return nil, nil
	}
	if creds.ExpiresAt != nil {
		exp := parseFlexibleTimestamp(*creds.ExpiresAt)
		if exp != nil && time.Now().After(*exp) {
			// Never refresh Kimi rotating tokens from the daemon; wait for next CLI use.
			return nil, nil
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, usageURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(creds.AccessToken))
	req.Header.Set("Accept", "application/json")
	res, err := probeHTTPClient(rateLimitProbeHTTPTimeout).Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusUnauthorized || res.StatusCode == http.StatusForbidden {
		return nil, nil
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return nil, fmt.Errorf("kimi usage http %d", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, rateLimitProbeMaxBodyBytes))
	if err != nil {
		return nil, err
	}
	return parseKimiUsageResponse(body, time.Now())
}

// --- Grok CLI (grok usage --json) ------------------------------------------

type grokCLIUsageResponse struct {
	Status      string   `json:"status"`
	Plan        string   `json:"plan"`
	Period      string   `json:"period"`
	UsedPercent *float64 `json:"usedPercent"`
	ResetsAt    any      `json:"resetsAt"`
}

func parseGrokUsageStdout(stdout []byte, now time.Time) (*RateLimitSnapshot, error) {
	for _, rawLine := range bytes.Split(stdout, []byte("\n")) {
		line := bytes.TrimSpace(rawLine)
		if len(line) == 0 || line[0] != '{' {
			continue
		}
		var resp grokCLIUsageResponse
		if err := json.Unmarshal(line, &resp); err != nil || resp.Status != "ok" || resp.UsedPercent == nil {
			continue
		}
		pct := clampPercent(*resp.UsedPercent)
		if pct == nil {
			continue
		}
		kind := RateLimitWindowMonthly
		mins := int64(monthlyWindowMinutes)
		period := strings.ToLower(strings.TrimSpace(resp.Period))
		if strings.Contains(period, "week") || period == "7d" {
			kind = RateLimitWindowWeekly
			mins = weeklyWindowMinutes
		} else if strings.Contains(period, "hour") || strings.Contains(period, "session") || period == "5h" {
			kind = RateLimitWindowSession
			mins = sessionWindowMinutes
		}
		return &RateLimitSnapshot{
			PlanType: strings.TrimSpace(resp.Plan),
			Windows: []RateLimitWindow{{
				Kind:          kind,
				UsedPercent:   pct,
				WindowMinutes: mins,
				ResetsAt:      parseFlexibleTimestamp(resp.ResetsAt),
			}},
			ObservedAt: now.UTC(),
		}, nil
	}
	return nil, nil
}

func probeGrokRateLimits(ctx context.Context, cmd Command) (*RateLimitSnapshot, error) {
	bin := cmd.Path
	if bin == "" {
		bin = "grok"
	}
	args := append(append([]string{}, cmd.Prefix...), "usage", "--json")
	stdout, stderr, err := runProbeCommand(ctx, grokUsageTimeout, nil, bin, args...)
	if err != nil {
		msg := strings.ToLower(string(stderr) + " " + string(stdout))
		if strings.Contains(msg, "unknown command") || strings.Contains(msg, "unrecognized subcommand") {
			return nil, ErrRateLimitProbePermanentSkip
		}
		return nil, nil
	}
	return parseGrokUsageStdout(stdout, time.Now())
}
