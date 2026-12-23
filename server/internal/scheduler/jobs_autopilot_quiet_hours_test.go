package scheduler

import (
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/service"
)

func TestAdvancedNextRunWithQuietHours(t *testing.T) {
	quiet := service.CheckinQuietHours{
		Enabled:  true,
		Start:    "23:00",
		End:      "08:00",
		Timezone: "Asia/Shanghai",
	}

	// Hourly cron at 22:00 CST (14:00 UTC): next slot 23:00 CST falls in quiet
	// hours [23:00, 08:00), so it must advance to 08:00 CST next day (00:00 UTC).
	loc, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatalf("load tz: %v", err)
	}
	now := time.Date(2026, 12, 23, 22, 0, 0, 0, loc).UTC()
	next, ok := advancedNextRunWithQuietHours("0 * * * *", "Asia/Shanghai", now, now, quiet)
	if !ok {
		t.Fatalf("expected ok=true")
	}
	want := time.Date(2026, 12, 24, 8, 0, 0, 0, loc).UTC()
	if !next.Equal(want) {
		t.Fatalf("got next=%s, want %s", next.In(loc), want.In(loc))
	}

	// When quiet hours are disabled, next slot stays 23:00 CST.
	disabled := quiet
	disabled.Enabled = false
	nextNoQuiet, ok := advancedNextRunWithQuietHours("0 * * * *", "Asia/Shanghai", now, now, disabled)
	if !ok {
		t.Fatalf("expected ok=true when disabled")
	}
	wantNoQuiet := time.Date(2026, 12, 23, 23, 0, 0, 0, loc).UTC()
	if !nextNoQuiet.Equal(wantNoQuiet) {
		t.Fatalf("got next=%s, want %s", nextNoQuiet.In(loc), wantNoQuiet.In(loc))
	}
}
