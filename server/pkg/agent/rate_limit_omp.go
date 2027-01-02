package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"
)

const (
	ompVersionTimeout = 5 * time.Second
	ompUsageTimeout   = 25 * time.Second
	ompMaxWindows     = 16 // runtimeRateLimitSnapshot.normalize
)

func probeOmpRateLimits(ctx context.Context, cmd Command) (*RateLimitSnapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, ompVersionTimeout+ompUsageTimeout)
	defer cancel()
	probe, miseEnv, cleanup, err := prepareProbeCommand(ctx, cmd, "omp")
	if err != nil {
		return nil, err
	}
	defer cleanup()

	// Old builds can send "usage" as a prompt. Require a version that
	// supports the read-only subcommand with extensions disabled.
	version, _, err := runProbeCommand(ctx, ompVersionTimeout, miseEnv, probe, "--version")
	if err != nil {
		return nil, err
	}
	if !semverAtLeast(string(version), 18, 4, 1) {
		return nil, ErrRateLimitProbePermanentSkip
	}
	out, _, err := runProbeCommand(ctx, ompUsageTimeout, miseEnv, probe, "usage", "--json", "--redact", "--no-extensions")
	if err != nil {
		return nil, err
	}
	return parseOmpUsage(out, time.Now().UTC())
}

// One report per account. Even redacted metadata, labels and credential
// diagnostics can identify a user, so only emit locally generated labels.
type ompUsageReport struct {
	Provider string `json:"provider"`
	Policy   struct {
		State      string   `json:"state"`
		ReservePct *float64 `json:"reservePct"`
	} `json:"policy"`
	Limits []ompUsageLimit `json:"limits"`
}

type ompUsageLimit struct {
	Status string `json:"status"`
	Scope  struct {
		WindowID    string `json:"windowId"`
		Tier        string `json:"tier"`
		Shared      bool   `json:"shared"`
		SharedGroup string `json:"sharedGroup"`
		ModelID     string `json:"modelId"`
	} `json:"scope"`
	Window struct {
		ID         string  `json:"id"`
		DurationMS float64 `json:"durationMs"`
		ResetsAt   any     `json:"resetsAt"`
	} `json:"window"`
	Amount struct {
		UsedFraction      *float64 `json:"usedFraction"`
		Used              *float64 `json:"used"`
		Limit             float64  `json:"limit"`
		Unit              string   `json:"unit"`
		RemainingFraction *float64 `json:"remainingFraction"`
	} `json:"amount"`
}

// Follow omp's resolveUsedFraction precedence. Missing usage is not zero.
func (l ompUsageLimit) usedPercent() *float64 {
	a := l.Amount
	switch {
	case a.UsedFraction != nil:
		if finitePercent(*a.UsedFraction) == nil {
			return nil
		}
		return clampPercent(*a.UsedFraction * 100)
	case a.Used != nil && finitePercent(*a.Used) == nil:
		return nil
	case a.Used != nil && a.Limit > 0:
		return clampPercent(*a.Used / a.Limit * 100)
	case a.Used != nil && a.Unit == "percent":
		return clampPercent(*a.Used)
	case a.RemainingFraction != nil && *a.RemainingFraction >= 0 && *a.RemainingFraction <= 1:
		return clampPercent((1 - *a.RemainingFraction) * 100)
	}
	return nil
}

func (l ompUsageLimit) period() (string, string, int64) {
	var minutes int64
	if ms := l.Window.DurationMS; ms >= 60_000 && ms <= 366*24*60*60_000 {
		minutes = int64(ms) / time.Minute.Milliseconds()
	} else {
		_, minutes = rateLimitWindowKindAndMinutes(l.Window.ID)
		if minutes == 0 {
			_, minutes = rateLimitWindowKindAndMinutes(l.Scope.WindowID)
		}
	}
	switch minutes {
	case 0:
		return "Usage", RateLimitWindowOther, 0
	case sessionWindowMinutes:
		return "5h", RateLimitWindowSession, minutes
	case weeklyWindowMinutes:
		return "Weekly", RateLimitWindowWeekly, minutes
	case monthlyWindowMinutes:
		return "Monthly", RateLimitWindowMonthly, minutes
	}
	if minutes%60 == 0 {
		return fmt.Sprintf("%dh", minutes/60), RateLimitWindowOther, minutes
	}
	return fmt.Sprintf("%dm", minutes), RateLimitWindowOther, minutes
}

// Only display public provider names. Unknown providers get a local ordinal.
var ompProviderNames = map[string]string{
	"anthropic": "Anthropic", "openai-codex": "Codex", "google-ai-ultra": "Google AI Ultra",
	"kimi-code": "Kimi Code", "kimi-code-global": "Kimi Code Global", "zai": "Z.AI",
	"github-copilot": "Copilot", "cursor": "Cursor", "xai-oauth": "xAI",
	"alibaba-token-plan": "Alibaba Token Plan", "minimax-code": "MiniMax", "devin": "Devin",
	"charm-hyper": "Charm Hyper", "cline-pass": "Cline Pass", "commandcode": "Command Code",
	"fireworks-nexus": "Fireworks Nexus", "kiro": "Kiro", "muse-code": "Muse Code",
	"neuralwatt": "NeuralWatt", "ollama": "Ollama", "ollama-cloud": "Ollama Cloud",
	"opencode-go": "OpenCode Go", "stencil": "Stencil", "synthetic": "Synthetic",
	"umans": "Umans", "venice": "Venice",
}

type ompAccount struct {
	windows  []RateLimitWindow
	tightest int
}

// Some providers omit shared on their main quota and list model limits
// alongside it. Use model limits only when they are the only plan data.
func (r ompUsageReport) planLimits() []*ompUsageLimit {
	var accountWide, general, models []*ompUsageLimit
	for i := range r.Limits {
		limit := &r.Limits[i]
		s := limit.Scope
		if s.Tier == "media" || s.Tier == "credits" {
			continue
		}
		switch s.WindowID {
		case "extra", "concurrency", "prepaid", "balance":
			continue
		}
		switch {
		case s.ModelID != "":
			models = append(models, limit)
		case s.Shared && s.SharedGroup == "":
			accountWide = append(accountWide, limit)
		default:
			general = append(general, limit)
		}
	}
	if len(accountWide) > 0 {
		return accountWide
	}
	if len(general) > 0 {
		return general
	}
	return models
}

func ompFutureReset(w RateLimitWindow, now time.Time) *time.Time {
	if w.ResetsAt != nil && w.ResetsAt.After(now) {
		return w.ResetsAt
	}
	return nil
}

func tighterOmpWindow(w, other RateLimitWindow, now time.Time) bool {
	rejected, otherRejected := w.Status == RateLimitStatusRejected, other.Status == RateLimitStatusRejected
	if rejected != otherRejected {
		return rejected
	}
	if rejected {
		// Both must reset before the account recovers. An unknown reset wins.
		reset, otherReset := ompFutureReset(w, now), ompFutureReset(other, now)
		return otherReset != nil && (reset == nil || reset.After(*otherReset))
	}
	return *w.UsedPercent > *other.UsedPercent
}

func (r ompUsageReport) account(now time.Time) ompAccount {
	var a ompAccount
	periods := make(map[string]int)
	limits := r.planLimits()
	rejectAt := 100.0
	if pct := r.Policy.ReservePct; pct != nil {
		// Match omp's inclusive reserve check with its 1e-9 fraction tolerance.
		rejectAt -= min(100, max(0, *pct)) + 1e-7
	}
	for _, limit := range limits {
		used := limit.usedPercent()
		if used == nil && limit.Status != "exhausted" {
			continue
		}
		period, kind, minutes := limit.period()
		w := RateLimitWindow{
			Label: period, Kind: kind, WindowMinutes: minutes, UsedPercent: used,
			ResetsAt: parseFlexibleTimestamp(limit.Window.ResetsAt), Status: RateLimitStatusAllowed,
		}
		if limit.Status == "exhausted" || *used >= rejectAt {
			w.Status = RateLimitStatusRejected
		} else if limit.Status == "warning" {
			w.Status = RateLimitStatusWarning
		}
		// Keep a single canonical period suffix for the UI's label parser.
		if i, ok := periods[period]; ok {
			if tighterOmpWindow(w, a.windows[i], now) {
				a.windows[i] = w
			}
		} else {
			periods[period] = len(a.windows)
			a.windows = append(a.windows, w)
		}
	}
	for i, w := range a.windows {
		if tighterOmpWindow(w, a.windows[a.tightest], now) {
			a.tightest = i
		}
	}
	// Fall back to account state when the threshold is missing. Filtered
	// model or balance limits can also cause aggregate exhaustion.
	exhausted := r.Policy.State == "exhausted" && len(limits) == len(r.Limits)
	if r.Policy.ReservePct == nil && len(a.windows) > 0 && (r.Policy.State == "inside-reserve" || exhausted) {
		a.windows[a.tightest].Status = RateLimitStatusRejected
	}
	return a
}

func parseOmpUsage(out []byte, now time.Time) (*RateLimitSnapshot, error) {
	var payload struct {
		Reports []ompUsageReport `json:"reports"`
	}
	if json.Unmarshal(out, &payload) != nil || payload.Reports == nil {
		return nil, errors.New("invalid omp usage report")
	}

	pools := make(map[string][]ompAccount)
	var providers []string
	total := 0
	for _, report := range payload.Reports {
		account := report.account(now)
		if len(account.windows) == 0 {
			continue
		}
		if pools[report.Provider] == nil {
			providers = append(providers, report.Provider)
		}
		pools[report.Provider] = append(pools[report.Provider], account)
		total += len(account.windows)
	}
	if total == 0 {
		return nil, nil
	}

	snap := &RateLimitSnapshot{ObservedAt: now}
	// Leave room for at least one row per provider even if summaries overflow.
	providers = providers[:min(len(providers), ompMaxWindows)]
	for i, provider := range providers {
		name := ompProviderNames[provider]
		if name == "" {
			name = fmt.Sprintf("Provider %d", i+1)
		}
		accounts := pools[provider]
		room := ompMaxWindows - len(snap.Windows) - (len(providers) - i - 1)
		var rows []RateLimitWindow
		switch {
		case len(accounts) == 1:
			account := accounts[0]
			rows = slices.Clone(account.windows[:min(room, len(account.windows))])
			if account.tightest >= room {
				// A single account can overflow too. Keep its binding window.
				rows[room-1] = account.windows[account.tightest]
			}
			for j := range rows {
				rows[j].Label = truncateUTF8(name+" · "+rows[j].Label, 64)
			}
		case total > ompMaxWindows:
			rows = summarizeOmpPool(name, accounts, now)
		default:
			for j, account := range accounts {
				for _, w := range account.windows {
					rows = append(rows, ompNumberedWindow(w, name, j+1))
				}
			}
		}
		snap.Windows = append(snap.Windows, rows[:min(room, len(rows))]...)
	}
	return snap, nil
}

func ompNumberedWindow(w RateLimitWindow, name string, number int) RateLimitWindow {
	w.Label = truncateUTF8(fmt.Sprintf("%s #%d · %s", name, number, w.Label), 64)
	return w
}

// Each account contributes the headroom of its tightest window, or zero
// while blocked. Only the best usable account has a meaningful pace.
func summarizeOmpPool(name string, accounts []ompAccount, now time.Time) []RateLimitWindow {
	var remaining float64
	var best RateLimitWindow
	var earliest *time.Time
	for i, account := range accounts {
		w := account.windows[account.tightest]
		if w.Status != RateLimitStatusRejected {
			remaining += 100 - *w.UsedPercent
			if best.UsedPercent == nil || *w.UsedPercent < *best.UsedPercent {
				best = ompNumberedWindow(w, name, i+1)
			}
			continue
		}
		// The tightest window is the account's last blocker.
		if reset := ompFutureReset(w, now); reset != nil && (earliest == nil || reset.Before(*earliest)) {
			earliest = reset
		}
	}
	pool := RateLimitWindow{
		Label: name + " pool", Kind: RateLimitWindowOther, Status: RateLimitStatusAllowed,
		UsedPercent: clampPercent(100 - remaining/float64(len(accounts))),
	}
	if best.UsedPercent == nil {
		pool.Status = RateLimitStatusRejected
		pool.ResetsAt = earliest
		return []RateLimitWindow{pool}
	}
	return []RateLimitWindow{pool, best}
}
