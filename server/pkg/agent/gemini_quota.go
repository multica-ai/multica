package agent

import (
	"strings"
	"time"
)

// GeminiQuota selects the Gemini Models pool from agy usage. The same probe
// result can also be used by other runtimes, so never edit its backing slice.
func GeminiQuota(s RateLimitSnapshot, now time.Time) (RateLimitSnapshot, string) {
	out := RateLimitSnapshot{ObservedAt: s.ObservedAt, Windows: []RateLimitWindow{}}
	reason := "missing"
	if len(s.Windows) > 0 {
		reason = "no_matching_pool"
	}
	for _, w := range s.Windows {
		if w.Label != "Gemini Models" && !strings.HasPrefix(w.Label, "Gemini Models · ") {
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
