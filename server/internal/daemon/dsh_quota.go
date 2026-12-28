package daemon

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/multica-ai/multica/server/pkg/agent"
)

// DSH's stdio protocol has no wallet command. An operator can explicitly
// pair one built-in runtime with a locally maintained usage ledger.
func dshQuotaTarget(rt *Runtime) bool {
	return rt != nil && rt.Provider == "dsh" && rt.ProfileID == "" &&
		rt.ID != "" && rt.ID == os.Getenv("MULTICA_DSH_QUOTA_RUNTIME_ID")
}

func dshQuotaSnapshot(rt *Runtime, now time.Time) *agent.RateLimitSnapshot {
	// Empty credits supersede a previous sample without claiming a zero balance.
	empty := &agent.RateLimitSnapshot{
		ObservedAt: now.UTC(), Windows: []agent.RateLimitWindow{}, Credits: &agent.RateLimitCredits{},
	}
	if !dshQuotaTarget(rt) || rt.Visibility != "private" || len(rt.SharedWith) != 0 {
		return empty
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return empty
	}
	base := filepath.Join(home, ".dsh")
	active := os.Getenv("DSH_HOME")
	if active == "" {
		active = base
	}
	if !filepath.IsAbs(active) {
		return empty
	}
	// Compare file identity without opening either credential file.
	desktop, err := os.Stat(filepath.Join(base, ".credentials.yaml"))
	if err != nil || !desktop.Mode().IsRegular() {
		return empty
	}
	current, err := os.Stat(filepath.Join(active, ".credentials.yaml"))
	if err != nil || !os.SameFile(desktop, current) {
		return empty
	}
	raw, err := os.ReadFile(filepath.Join(base, ".dshw-usage.json"))
	if err != nil {
		return empty
	}
	if s := parseDSHQuota(raw, now); s != nil {
		return s
	}
	return empty
}

func parseDSHQuota(raw []byte, now time.Time) *agent.RateLimitSnapshot {
	var ledger struct {
		Date        string
		LastBalance *float64
		Accounting  struct {
			Active string
			Books  map[string]struct {
				Currency string
				LastAt   int64
				Days     map[string]struct {
					LastAt    int64
					LastUnits *int64
				}
			}
		}
	}
	if json.Unmarshal(raw, &ledger) != nil || ledger.Accounting.Active == "" || ledger.Date == "" {
		return nil
	}
	book := ledger.Accounting.Books[ledger.Accounting.Active]
	day := book.Days[ledger.Date]
	if book.Currency != "CNY" || day.LastAt != book.LastAt || day.LastUnits == nil || ledger.LastBalance == nil {
		return nil
	}
	amount := float64(*day.LastUnits) / 1e8
	at := time.UnixMilli(day.LastAt).UTC()
	if amount != *ledger.LastBalance || !agent.FreshDSHBalance(at, now) {
		return nil
	}
	s := &agent.RateLimitSnapshot{
		ObservedAt: at, Windows: []agent.RateLimitWindow{},
		Credits: &agent.RateLimitCredits{HasCredits: true, Balance: fmt.Sprintf("¥%.8f", amount)},
	}
	if amount <= 0 {
		s.Status = agent.RateLimitStatusRejected
	}
	return s
}
