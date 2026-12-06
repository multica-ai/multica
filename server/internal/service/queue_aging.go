package service

import (
	"log/slog"
	"math"
	"os"
	"strconv"
	"strings"
)

// PriorityAgingPerHourEnv configures how fast a queued task's claim priority
// grows while it waits.
const PriorityAgingPerHourEnv = "MULTICA_TASK_PRIORITY_AGING_PER_HOUR"

// DefaultPriorityAgingPerHour is the priority boost a queued task earns for
// every hour it waits. Priorities run from 0 (none) to 4 (urgent), so at 1.0 a
// medium task that has waited an hour ties a fresh high task and passes it
// after that: under sustained higher-priority traffic, lower-priority work is
// delayed by a bounded amount instead of starving.
const DefaultPriorityAgingPerHour = 1.0

// PriorityAgingPerHourFromEnv reads MULTICA_TASK_PRIORITY_AGING_PER_HOUR.
// Empty or invalid values (negative, NaN, Inf, unparsable) fall back to the
// default; 0 restores strict priority-then-age claim order.
func PriorityAgingPerHourFromEnv() float64 {
	return parsePriorityAgingPerHour(os.Getenv(PriorityAgingPerHourEnv))
}

func parsePriorityAgingPerHour(raw string) float64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultPriorityAgingPerHour
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || v < 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		slog.Warn("invalid "+PriorityAgingPerHourEnv+"; using default",
			"value", raw, "default", DefaultPriorityAgingPerHour)
		return DefaultPriorityAgingPerHour
	}
	return v
}
