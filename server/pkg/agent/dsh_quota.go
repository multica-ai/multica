package agent

import "time"

// FreshDSHBalance bounds the age of an external wallet sample even if the
// daemon disconnects before it can withdraw a previously reported balance.
func FreshDSHBalance(observed, now time.Time) bool {
	return !observed.After(now) && now.Sub(observed) <= 15*time.Minute
}
