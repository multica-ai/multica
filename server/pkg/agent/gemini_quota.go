package agent

import (
	"strings"
	"time"
)

// GeminiQuota selects Gemini pools from agy usage. An empty model selects
// all Gemini pools for the runtime. Do not mutate the shared probe result.
func GeminiQuota(s RateLimitSnapshot, model string, now time.Time) (RateLimitSnapshot, string) {
	out := RateLimitSnapshot{ObservedAt: s.ObservedAt, Windows: []RateLimitWindow{}}
	reason := "missing"
	if len(s.Windows) > 0 {
		reason = "no_matching_pool"
	}
	for _, w := range s.Windows {
		group, _, _ := strings.Cut(w.Label, " · ")
		switch group {
		case "Gemini Models":
		case "Gemini Pro", "Gemini Flash":
			family := strings.ToLower(strings.TrimPrefix(group, "Gemini "))
			if model != "" && !strings.Contains("-"+model+"-", "-"+family+"-") {
				continue
			}
		default:
			continue
		}
		if w.ResetsAt != nil && !w.ResetsAt.After(now) {
			reason = "reset"
			continue
		}
		out.Windows = append(out.Windows, w)
	}
	if len(out.Windows) > 0 {
		return out, "reported"
	}
	return out, reason
}
