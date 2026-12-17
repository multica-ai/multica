package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Active rate-limit probing for agent CLIs (MUL-11464).
//
// Alongside passive observations emitted during Claude Code and Codex tasks,
// the daemon periodically probes CLIs that expose an official, read-only local
// quota interface (Codex app-server `account/rateLimits/read`, Antigravity
// `agy usage --output-format json`, and Grok `grok usage --json`).
//
// Safety invariants:
//   - Official CLI-only: never reads local OAuth token files or OS keychains,
//     never spoofs CLI headers, and never calls undocumented internal web APIs.
//     Each prober invokes the runtime's own configured CLI binary and lets the
//     CLI handle its own authentication.
//   - Strictly bounded: every subprocess runs in an owned process tree with an
//     explicit timeout and stdout byte limit.
//   - Zero billed prompts: Antigravity requires >= 1.1.11, rejects truncated
//     output (fail-closed on stdout overflow), and permanently skips if any
//     output envelope reports model-turn evidence; API-key sessions skip cleanly.

// ErrRateLimitProbePermanentSkip tells the daemon to stop probing a runtime
// until the daemon restarts (for example, an older CLI build that lacks the
// non-interactive usage subcommand or an Antigravity build whose output cannot
// be proven turn-free).
var ErrRateLimitProbePermanentSkip = errors.New("rate limit probe unsupported for this runtime")

// errProbeOutputOverflow is returned when a probe subprocess writes more bytes
// to stdout than rateLimitProbeMaxBodyBytes, making it impossible to confirm
// that trailing safety markers were not truncated.
var errProbeOutputOverflow = errors.New("rate limit probe stdout exceeded limit")

const (
	rateLimitProbeMaxBodyBytes = 512 << 10
	codexRPCProbeTimeout       = 10 * time.Second
	antigravityVersionTimeout  = 5 * time.Second
	antigravityUsageTimeout    = 25 * time.Second
	grokUsageTimeout           = 8 * time.Second
)

var rateLimitProbeProviders = map[string]bool{
	"codex":       true,
	"antigravity": true,
	"grok":        true,
}

// SupportsRateLimitProbe reports whether provider has an active official-CLI
// rate-limit prober the daemon can run periodically.
func SupportsRateLimitProbe(provider string) bool {
	return rateLimitProbeProviders[provider]
}

// ProbeRateLimits queries the current account quota/rate-limit snapshot for
// provider using cmd. Returning (nil, nil) means no quota applies or the CLI
// is not signed in with a subscription account (not an error).
func ProbeRateLimits(ctx context.Context, provider string, cmd Command) (*RateLimitSnapshot, error) {
	switch provider {
	case "codex":
		return probeCodexRateLimits(ctx, cmd)
	case "antigravity":
		return probeAntigravityRateLimits(ctx, cmd)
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
				if u.IsZero() || u.Unix() <= 0 {
					return nil
				}
				return &u
			}
		}
	}
	return nil
}

// prepareProbeCommand isolates a rate-limit probe in an empty temporary working
// directory (never the daemon's inherited HOME) and runs the same Unix mise shim
// pre-check + offline env used by detectCLIVersion so missing mise-managed tools
// never trigger an automatic download during background probing.
func prepareProbeCommand(ctx context.Context, cmd Command, defaultBin string) (Command, []string, func(), error) {
	if strings.TrimSpace(cmd.Path) == "" {
		cmd.Path = defaultBin
	}
	probeCmd, cleanup, err := cmd.withProbeDirectory()
	if err != nil {
		return cmd, nil, nil, err
	}
	miseEnv, err := probeCmd.miseVersionProbeEnv(ctx)
	if err != nil {
		cleanup()
		return cmd, nil, nil, err
	}
	return probeCmd, miseEnv, cleanup, nil
}

func runProbeCommand(ctx context.Context, timeout time.Duration, extraEnv []string, cmd Command, args ...string) ([]byte, []byte, error) {
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var env []string
	if len(extraEnv) > 0 {
		env = append(os.Environ(), extraEnv...)
	}
	proc := cmd.exec(cmdCtx, args...)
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

// --- Codex (codex app-server JSON-RPC account/rateLimits/read) -------------

func probeCodexRateLimits(ctx context.Context, cmd Command) (*RateLimitSnapshot, error) {
	if strings.TrimSpace(os.Getenv("OPENAI_API_KEY")) != "" {
		return nil, nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, codexRPCProbeTimeout)
	defer cancel()

	probeCmd, miseEnv, cleanup, err := prepareProbeCommand(probeCtx, cmd, "codex")
	if err != nil {
		return nil, err
	}
	defer cleanup()

	proc := probeCmd.exec(probeCtx, "app-server")
	if len(miseEnv) > 0 {
		proc.Env = append(os.Environ(), miseEnv...)
	}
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
	// Safety guard: inspect the entire output first. If ANY envelope indicates
	// agy ran a billed model turn, reject the snapshot and signal permanent skip
	// even if an earlier line contained usage data.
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

func parseAntigravitySettingsDisablesSlash(raw []byte) (disabled bool, ok bool) {
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})
	var cfg struct {
		DisableSlashCommands *bool `json:"disableSlashCommands"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return true, false
	}
	if cfg.DisableSlashCommands != nil && *cfg.DisableSlashCommands {
		return true, true
	}
	return false, true
}

func antigravitySettingsFileDisablesSlash(path string) bool {
	data, err := os.ReadFile(path)
	if err != nil {
		// Missing user settings file means default (slash commands enabled);
		// any other read error fails closed.
		return !os.IsNotExist(err)
	}
	disabled, ok := parseAntigravitySettingsDisablesSlash(data)
	return !ok || disabled
}

// antigravityLegacySlashProbeUnsafe reports whether invoking legacy
// `agy -p /usage` (< 1.5.22) could send "/usage" as a billed model prompt
// because slash commands are disabled via CLI flags or settings.json. Fails
// closed when a settings source cannot be read or parsed.
func antigravityLegacySlashProbeUnsafe(prefix []string) bool {
	for i := 0; i < len(prefix); i++ {
		arg := unshellQuoteArg(prefix[i])
		if arg == "--disable-slash-commands" {
			if i+1 < len(prefix) {
				next := strings.ToLower(strings.TrimSpace(unshellQuoteArg(prefix[i+1])))
				if next == "false" || next == "0" {
					i++
					continue
				}
			}
			return true
		}
		if strings.HasPrefix(arg, "--disable-slash-commands=") {
			val := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(arg, "--disable-slash-commands=")))
			if val != "false" && val != "0" {
				return true
			}
			continue
		}
		var settingsArg string
		hasSettingsArg := false
		if arg == "--settings" && i+1 < len(prefix) {
			settingsArg = strings.TrimSpace(unshellQuoteArg(prefix[i+1]))
			hasSettingsArg = true
			i++
		} else if strings.HasPrefix(arg, "--settings=") {
			settingsArg = strings.TrimSpace(strings.TrimPrefix(arg, "--settings="))
			hasSettingsArg = true
		}
		if hasSettingsArg {
			if strings.HasPrefix(settingsArg, "{") {
				disabled, ok := parseAntigravitySettingsDisablesSlash([]byte(settingsArg))
				if !ok || disabled {
					return true
				}
			} else {
				// Custom --settings file path: fail closed if missing, unreadable,
				// malformed, or explicitly disabling slash commands.
				data, err := os.ReadFile(settingsArg)
				if err != nil {
					return true
				}
				disabled, ok := parseAntigravitySettingsDisablesSlash(data)
				if !ok || disabled {
					return true
				}
			}
		}
	}

	home, err := os.UserHomeDir()
	if err != nil || strings.TrimSpace(home) == "" {
		return true
	}
	for _, path := range []string{
		filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"),
		filepath.Join(home, ".gemini", "settings.json"),
	} {
		if antigravitySettingsFileDisablesSlash(path) {
			return true
		}
	}
	return false
}

func probeAntigravityRateLimits(ctx context.Context, cmd Command) (*RateLimitSnapshot, error) {
	probeCtx, cancel := context.WithTimeout(ctx, antigravityVersionTimeout+antigravityUsageTimeout)
	defer cancel()
	probeCmd, miseEnv, cleanup, err := prepareProbeCommand(probeCtx, cmd, "agy")
	if err != nil {
		return nil, err
	}
	defer cleanup()

	env := append([]string{"AGY_CLI_DISABLE_AUTO_UPDATE=true"}, miseEnv...)
	verOut, _, err := runProbeCommand(probeCtx, antigravityVersionTimeout, env, probeCmd, "--version")
	if err != nil {
		return nil, err
	}
	verStr := strings.TrimSpace(string(verOut))
	if !semverAtLeast(verStr, 1, 1, 11) {
		return nil, ErrRateLimitProbePermanentSkip
	}
	var usageArgs []string
	if semverAtLeast(verStr, 1, 5, 22) {
		usageArgs = []string{"usage", "--output-format", "json"}
	} else {
		if antigravityLegacySlashProbeUnsafe(probeCmd.Prefix) {
			return nil, ErrRateLimitProbePermanentSkip
		}
		usageArgs = []string{"-p", "/usage", "--output-format", "json", "--print-timeout", "20s"}
	}
	stdout, _, err := runProbeCommand(probeCtx, antigravityUsageTimeout, env, probeCmd, usageArgs...)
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
	probeCtx, cancel := context.WithTimeout(ctx, grokUsageTimeout)
	defer cancel()
	probeCmd, miseEnv, cleanup, err := prepareProbeCommand(probeCtx, cmd, "grok")
	if err != nil {
		return nil, err
	}
	defer cleanup()

	stdout, stderr, err := runProbeCommand(probeCtx, grokUsageTimeout, miseEnv, probeCmd, "usage", "--json")
	if err != nil {
		msg := strings.ToLower(string(stderr) + " " + string(stdout))
		if strings.Contains(msg, "unknown command") || strings.Contains(msg, "unrecognized subcommand") {
			return nil, ErrRateLimitProbePermanentSkip
		}
		return nil, nil
	}
	return parseGrokUsageStdout(stdout, time.Now())
}
