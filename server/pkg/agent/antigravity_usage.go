package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ErrRateLimitsUnsupported reports that the runtime's CLI cannot be asked for
// its rate limits.
var ErrRateLimitsUnsupported = errors.New("agent CLI does not report rate limits")

// minAntigravityUsageVersion is the oldest agy whose `agy usage` output can be
// trusted. The subcommand appeared in 1.5.22, but until 1.5.28 a bucket whose
// remaining quota was unknown was reported as 0 remaining, which would read as
// an exhausted limit.
var minAntigravityUsageVersion = semver{Major: 1, Minor: 5, Patch: 28}

const antigravityUsageTimeout = 20 * time.Second

// antigravityRateLimitWindows maps agy's bucket ids onto window kinds, in
// display order. Buckets with other ids are dropped: the UI could not say
// which models they cover.
var antigravityRateLimitWindows = []struct {
	bucketID string
	kind     string
	minutes  int64
}{
	{"gemini-5h", RateLimitWindowSessionGemini, sessionWindowMinutes},
	{"gemini-weekly", RateLimitWindowWeeklyGemini, weeklyWindowMinutes},
	{"3p-5h", RateLimitWindowSessionThirdParty, sessionWindowMinutes},
	{"3p-weekly", RateLimitWindowWeeklyThirdParty, weeklyWindowMinutes},
}

type antigravityUsageBucket struct {
	ID string `json:"id"`
	// RemainingFraction is 0-1 and absent when agy does not know it.
	RemainingFraction *float64 `json:"remaining_fraction"`
	// ResetTime is absent while the window is untouched.
	ResetTime *time.Time `json:"reset_time"`
}

type antigravityUsageOutput struct {
	Status  string `json:"status"`
	Command struct {
		Name string `json:"name"`
		Data struct {
			Groups []struct {
				// Name is agy's name for the model group, such as
				// "Gemini Models".
				Name    string                   `json:"name"`
				Buckets []antigravityUsageBucket `json:"buckets"`
			} `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

// SupportsAntigravityRateLimits reports whether the configured runtime can be
// asked with `agy usage`. Anything uncertain answers no, because an executable
// without the subcommand may take the words as a prompt and start a paid turn:
// that covers older and unparseable versions, and custom profile commands,
// which need not forward subcommands to agy.
func SupportsAntigravityRateLimits(cfg Config) bool {
	if !cfg.BuiltinRuntime {
		return false
	}
	detected, err := parseSemver(cfg.CLIVersion)
	return err == nil && !detected.lessThan(minAntigravityUsageVersion)
}

// ReadAntigravityRateLimits asks agy for its account quota. agy's task stream
// carries no quota, so unlike Claude Code and Codex it has to be asked;
// `agy usage --json` is its documented scripting interface, runs no agent turn
// and spends no quota. cfg must be the configuration the task ran with, so the
// answer is for the account the task used.
//
// An error means the limits are unknown, never that nothing was used.
func ReadAntigravityRateLimits(ctx context.Context, cfg Config) (RateLimitSnapshot, error) {
	if !SupportsAntigravityRateLimits(cfg) {
		return RateLimitSnapshot{}, ErrRateLimitsUnsupported
	}
	runCtx, cancel := context.WithTimeout(ctx, antigravityUsageTimeout)
	defer cancel()
	cmd := cfg.commandAt(cfg.ExecutablePath).exec(runCtx, "usage", "--json")
	hideAgentWindow(cmd)
	cmd.Env = buildEnv(cfg.Env)
	cmd.WaitDelay = time.Second
	out, err := outputOwned(cmd, cfg.Logger)
	if err != nil {
		// Signed-out and API-key accounts end here: agy exits non-zero.
		return RateLimitSnapshot{}, fmt.Errorf("agy usage: %w", err)
	}
	windows, err := parseAntigravityUsage(out)
	if err != nil {
		return RateLimitSnapshot{}, err
	}
	return RateLimitSnapshot{Windows: windows, ObservedAt: time.Now().UTC()}, nil
}

func parseAntigravityUsage(out []byte) ([]RateLimitWindow, error) {
	var parsed antigravityUsageOutput
	if err := json.Unmarshal(out, &parsed); err != nil {
		return nil, fmt.Errorf("parse agy usage: %w", err)
	}
	if parsed.Status != "SUCCESS" || parsed.Command.Name != "usage" {
		return nil, fmt.Errorf("agy usage returned status %q for command %q", parsed.Status, parsed.Command.Name)
	}
	type groupedBucket struct {
		antigravityUsageBucket
		group string
	}
	buckets := map[string]groupedBucket{}
	for _, group := range parsed.Command.Data.Groups {
		name := strings.TrimSpace(group.Name)
		for _, bucket := range group.Buckets {
			buckets[bucket.ID] = groupedBucket{antigravityUsageBucket: bucket, group: name}
		}
	}
	var windows []RateLimitWindow
	known := false
	for _, spec := range antigravityRateLimitWindows {
		bucket, ok := buckets[spec.bucketID]
		if !ok {
			continue
		}
		window := RateLimitWindow{
			Kind:          spec.kind,
			WindowMinutes: spec.minutes,
			ResetsAt:      bucket.ResetTime,
			Pool:          bucket.group,
		}
		if left := bucket.RemainingFraction; left != nil && *left >= 0 && *left <= 1 {
			used := (1 - *left) * 100
			window.UsedPercent = &used
			known = true
		}
		windows = append(windows, window)
	}
	if !known {
		// Replacing the last good snapshot with blanks would lose data.
		return nil, errors.New("agy usage reported no known quota bucket")
	}
	return windows, nil
}
