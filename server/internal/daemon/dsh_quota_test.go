package daemon

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDSHQuota(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("DSH_HOME", "")
	t.Setenv("MULTICA_DSH_QUOTA_RUNTIME_ID", "")
	base := filepath.Join(home, ".dsh")
	if err := os.Mkdir(base, 0700); err != nil {
		t.Fatal(err)
	}
	const data = `{"date":"today","lastBalance":1.5,"accounting":{"active":"a","books":{"a":{"currency":"CNY","lastAt":1000000,"days":{"today":{"lastAt":1000000,"lastUnits":150000000}}}}}}`
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(base, ".credentials.yaml"), "")
	write(filepath.Join(base, ".dshw-usage.json"), data)
	rt := Runtime{ID: "wallet", Provider: "dsh", Visibility: "private"}
	if dshQuotaTarget(&rt) {
		t.Fatal("wallet probe enabled by default")
	}
	t.Setenv("MULTICA_DSH_QUOTA_RUNTIME_ID", rt.ID)
	now := time.Unix(1001, 0)
	s := dshQuotaSnapshot(&rt, now)
	if !s.Credits.HasCredits || s.Credits.Balance != "¥1.50000000" || !s.ObservedAt.Equal(time.Unix(1000, 0)) {
		t.Fatal("missing wallet sample")
	}
	for _, other := range []Runtime{
		{ID: "other", Provider: "dsh", Visibility: "private"},
		{ID: rt.ID, Provider: "dsh", Visibility: "public"},
		{ID: rt.ID, Provider: "dsh", Visibility: "private", SharedWith: []string{"reader"}},
		{ID: rt.ID, Provider: "dsh", Visibility: "private", ProfileID: "custom"},
	} {
		if dshQuotaSnapshot(&other, now).Credits.HasCredits {
			t.Fatal("exposed wallet on another runtime or profile")
		}
	}
	second := t.TempDir()
	write(filepath.Join(second, ".credentials.yaml"), "")
	t.Setenv("DSH_HOME", second)
	if dshQuotaSnapshot(&rt, now).Credits.HasCredits {
		t.Fatal("mismatched credential files")
	}
	for _, raw := range []string{"{}", "invalid", strings.Replace(data, "CNY", "USD", 1), strings.Replace(data, "1.5", "9", 1)} {
		if parseDSHQuota([]byte(raw), now) != nil {
			t.Fatal("accepted invalid ledger")
		}
	}
	for _, at := range []int64{999, 1901} {
		if parseDSHQuota([]byte(data), time.Unix(at, 0)) != nil {
			t.Fatal("accepted future or stale observation")
		}
	}
	zero := strings.NewReplacer("1.5", "0", "150000000", "0").Replace(data)
	if s := parseDSHQuota([]byte(zero), now); s == nil || !s.Credits.HasCredits || s.Credits.Balance != "¥0.00000000" || s.Status != "rejected" {
		t.Fatal("lost observed zero")
	}
}
