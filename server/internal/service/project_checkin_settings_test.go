package service

import (
	"strings"
	"testing"
	"time"

	"github.com/multica-ai/multica/server/internal/util"
	db "github.com/multica-ai/multica/server/pkg/db/generated"
)

func TestNextProjectCheckin(t *testing.T) {
	utc := func(s string) time.Time {
		at, err := time.Parse("2006-01-02 15:04", s)
		if err != nil {
			t.Fatal(err)
		}
		return at
	}
	shanghai := &CheckinDailyTime{"10:00", "Asia/Shanghai"}
	newYork := &CheckinDailyTime{"02:30", "America/New_York"}
	for _, tc := range []struct {
		name        string
		interval    int32
		daily       *CheckinDailyTime
		anchor, now string
		want        string
	}{
		{"later today", ProjectCheckinIntervalDaily, shanghai, "2026-12-24 01:00", "2026-12-24 01:00", "2026-12-24 02:00"},
		{"exactly at the slot moves on", ProjectCheckinIntervalDaily, shanghai, "2026-12-24 02:00", "2026-12-24 02:00", "2026-12-25 02:00"},
		{"a late run does not drift", ProjectCheckinIntervalDaily, shanghai, "2026-12-24 02:00", "2026-12-24 05:41", "2026-12-25 02:00"},
		{"skipped wall time runs when clocks jump", ProjectCheckinIntervalDaily, newYork, "2027-03-14 05:00", "2027-03-14 05:00", "2027-03-14 07:00"},
		{"daily without a time keeps 24 hours", ProjectCheckinIntervalDaily, nil, "2026-12-24 05:41", "2026-12-24 05:41", "2026-12-25 05:41"},
		{"the time only applies to daily", ProjectCheckinInterval4h, shanghai, "2026-12-24 01:00", "2026-12-24 01:00", "2026-12-24 05:00"},
		{"catching up keeps the interval cadence", ProjectCheckinInterval1h, nil, "2026-12-24 01:10", "2026-12-24 03:30", "2026-12-24 04:10"},
		{"unset interval uses the default", 0, nil, "2026-12-24 01:00", "2026-12-24 01:00", "2026-12-24 05:00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := NextProjectCheckin(tc.interval, tc.daily.JSON(), utc(tc.anchor), utc(tc.now))
			if !got.Equal(utc(tc.want)) {
				t.Fatalf("got %v, want %v", got.UTC(), tc.want)
			}
		})
	}
	if got := NextProjectCheckin(ProjectCheckinIntervalDaily, []byte(`{"time":"25:00","timezone":"UTC"}`), utc("2026-12-24 01:00"), utc("2026-12-24 01:00")); !got.Equal(utc("2026-12-25 01:00")) {
		t.Fatalf("a malformed stored time must fall back to 24 hours, got %v", got)
	}
}

func TestCheckinDailyTimeValid(t *testing.T) {
	for _, tc := range []struct {
		in   CheckinDailyTime
		want bool
	}{
		{CheckinDailyTime{"00:00", "UTC"}, true},
		{CheckinDailyTime{"23:59", "Asia/Shanghai"}, true},
		{CheckinDailyTime{"24:00", "UTC"}, false},
		{CheckinDailyTime{"9:00", "UTC"}, false},
		{CheckinDailyTime{"", "UTC"}, false},
		{CheckinDailyTime{"10:00", ""}, false},
		{CheckinDailyTime{"10:00", "Local"}, false},
		{CheckinDailyTime{"10:00", "Mars/Base"}, false},
	} {
		if got := tc.in.Valid(); got != tc.want {
			t.Errorf("%+v: got %t", tc.in, got)
		}
	}
}

func TestDefaultCheckinInstructions(t *testing.T) {
	for _, tc := range []struct {
		languages []string
		starts    string
	}{
		{nil, "Write the brief"},
		{[]string{"", ""}, "Write the brief"},
		{[]string{"zh-Hans"}, "按这个顺序"},
		{[]string{"zh-Hant"}, "依這個順序"},
		{[]string{"ja"}, "次の順番"},
		{[]string{"ko"}, "다음 순서"},
		{[]string{"fr"}, "Rédigez"},
		{[]string{"es"}, "Escribe"},
		{[]string{"ru"}, "Пишите"},
		{[]string{"pt-BR"}, "Escreva"},
		// A saved language wins over the browser; without one the browser decides.
		{[]string{"en", "zh-CN,zh;q=0.9"}, "Write the brief"},
		{[]string{"", "zh-CN,zh;q=0.9,en;q=0.8"}, "按这个顺序"},
		{[]string{"", "zh-TW"}, "依這個順序"},
		{[]string{"", "nl"}, "Write the brief"},
		{[]string{"", "not a header;;"}, "Write the brief"},
	} {
		if got := defaultCheckinInstructions(tc.languages...); !strings.HasPrefix(got, tc.starts) {
			t.Errorf("%q: got %.20q, want %q", tc.languages, got, tc.starts)
		}
	}
	for i, text := range defaultCheckinInstructionsText {
		normalized, ok := NormalizeProjectCheckinInstructions(text)
		if !ok || normalized != text {
			t.Errorf("default %d would not survive a save unchanged", i)
		}
	}
}

// The text in the editor is the text the check-in runs, and the fixed rules
// stay outside it.
func TestProjectCheckinInstructionsReachThePrompt(t *testing.T) {
	f := newManualCheckin(t)
	prompt := func() string {
		t.Helper()
		var text string
		if err := sharedTestPool(t).QueryRow(t.Context(), `SELECT content FROM chat_message WHERE task_id=$1 AND message_kind='project_checkin'`, f.load(t).CheckinLastTaskID).Scan(&text); err != nil {
			t.Fatal(err)
		}
		return text
	}
	assert := func(text string, want bool, tokens ...string) {
		t.Helper()
		for _, token := range tokens {
			if strings.Contains(text, token) != want {
				t.Fatalf("contains %q = %t, want %t:\n%s", token, !want, want, text)
			}
		}
	}
	fixed := []string{"Fixed rules", "Do not create issues", "do not change the check-in settings", "checkin-silent", "mention://agent/"}

	f.fx.Exec(t, `UPDATE "user" SET language='zh-Hans' WHERE id=$1`, f.owner)
	state := f.check(t, true, "running")
	if state.Instructions != "" || !strings.HasPrefix(state.DefaultInstructions, "按这个顺序") {
		t.Fatalf("status %+v", state)
	}
	first := prompt()
	assert(first, true, append(fixed, state.DefaultInstructions)...)
	assert(first, false, "<previous_brief>")
	f.complete(t, `{"output":"[AC-1](mention://issue/1) needs your review."}`)

	// The next turn is a fresh session, so the last brief travels with it even
	// when a silent check-in and newer chat messages came in between.
	f.check(t, true, "running")
	assert(prompt(), true, "<previous_brief>\n[AC-1](mention://issue/1) needs your review.\n</previous_brief>")
	f.complete(t, `{"output":""}`)
	f.check(t, false, "silent")

	custom := "Only tell me about blocked issues."
	f.fx.Exec(t, `UPDATE project SET checkin_instructions=$2,checkin_enabled=true,checkin_next_at=now()-interval '1 minute',description='edited',overview_updated_at=now() WHERE id=$1`, f.project, custom)
	if err := f.processProject(t.Context(), f.project); err != nil {
		t.Fatal(err)
	}
	state = f.check(t, false, "running")
	if state.Manual || state.Instructions != custom || state.DefaultInstructions == "" {
		t.Fatalf("status %+v", state)
	}
	scheduled := prompt()
	assert(scheduled, true, append(fixed, custom, "<previous_brief>", "Project Overview was updated")...)
	assert(scheduled, false, state.DefaultInstructions)
}

func TestProjectCheckinDailyTimeSchedule(t *testing.T) {
	for _, tc := range []struct {
		name  string
		quiet *CheckinQuietHours
		time  string
		due   string
		want  string
	}{
		{"keeps the clock time after a late tick", nil, "10:00", "2026-12-24T10:00:00Z", "2026-12-25T10:00:00Z"},
		{"waits for quiet hours to end", &CheckinQuietHours{true, "23:00", "08:00", "UTC"}, "02:00", "2026-12-24T08:00:00Z", "2026-12-25T08:00:00Z"},
	} {
		for _, afterManual := range []bool{false, true} {
			name := tc.name
			if afterManual {
				name += " after a manual run"
			}
			t.Run(name, func(t *testing.T) {
				f := newManualCheckin(t)
				if afterManual {
					f.check(t, true, "running")
					f.complete(t, `{"output":"Done"}`)
				}
				due, _ := time.Parse(time.RFC3339, tc.due)
				want, _ := time.Parse(time.RFC3339, tc.want)
				f.now = func() time.Time { return due.Add(95 * time.Second) }
				f.fx.Exec(t, `UPDATE project SET checkin_enabled=true,checkin_interval_seconds=86400,checkin_next_at=$2,checkin_daily_time=$3,checkin_quiet_hours=$4 WHERE id=$1`,
					f.project, due, (&CheckinDailyTime{tc.time, "UTC"}).JSON(), tc.quiet.JSON())
				if err := f.processProject(t.Context(), f.project); err != nil {
					t.Fatal(err)
				}
				if got := f.load(t).CheckinNextAt.Time; !got.Equal(want) {
					t.Fatalf("got %v, want %v", got.UTC(), want)
				}
			})
		}
	}
}

func TestBuildProjectCheckinPrompt_Manual(t *testing.T) {
	prompt := buildProjectCheckinPrompt(db.Project{ID: util.MustParseUUID("01020304-0000-0000-0000-000000000000"), Title: "Launch"},
		projectCheckinChangeSummary{Manual: true, Instructions: defaultCheckinInstructions(), MemberLanguageLabel: "Simplified Chinese (zh-Hans)"}, time.Date(2026, 12, 24, 2, 0, 0, 0, time.UTC))
	for _, want := range []string{
		"Manual review",
		"including unchanged issues",
		"Send at most one brief",
		"Write the brief in this order",
		"- Language: write this private brief in the language of this member's project conversation",
		"fall back to the member's UI language: Simplified Chinese (zh-Hans)",
		"Do not let this English prompt, default check-in instructions, previous briefs",
		"project's existing language convention",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("missing %q in:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "previous_brief") {
		t.Errorf("no previous brief to show:\n%s", prompt)
	}

	// Scheduled check-in with no saved user.language and no HTTP locale hints
	// leaves MemberLanguageLabel empty and uses the honest English fallback.
	unsetPrompt := buildProjectCheckinPrompt(db.Project{ID: util.MustParseUUID("01020304-0000-0000-0000-000000000000"), Title: "Launch"},
		projectCheckinChangeSummary{Manual: false, Instructions: defaultCheckinInstructions()}, time.Date(2026, 12, 24, 2, 0, 0, 0, time.UTC))
	if !strings.Contains(unsetPrompt, "fall back to English (no saved UI language is set for this member)") {
		t.Errorf("unset language scheduled prompt missing honest English fallback:\n%s", unsetPrompt)
	}
}

func TestResolveSupportedUILocale(t *testing.T) {
	for _, tc := range []struct {
		in        []string
		wantTag   string
		wantLabel string
	}{
		{nil, "en", "English (en)"},
		{[]string{"", ""}, "en", "English (en)"},
		{[]string{"zh-Hans"}, "zh-Hans", "Simplified Chinese (zh-Hans)"},
		{[]string{"zh-Hant"}, "zh-Hant", "Traditional Chinese (zh-Hant)"},
		{[]string{"ja"}, "ja", "Japanese (ja)"},
		{[]string{"ko"}, "ko", "Korean (ko)"},
		{[]string{"fr"}, "fr", "French (fr)"},
		{[]string{"es"}, "es", "Spanish (es)"},
		{[]string{"ru"}, "ru", "Russian (ru)"},
		{[]string{"pt-BR"}, "pt-BR", "Brazilian Portuguese (pt-BR)"},
		// Saved user language wins over cookie and Accept-Language.
		{[]string{"en", "zh-Hans", "zh-CN,zh;q=0.9"}, "en", "English (en)"},
		{[]string{"zh-Hans", "en", "en-US,en;q=0.9"}, "zh-Hans", "Simplified Chinese (zh-Hans)"},
		// Without saved user language, cookie beats Accept-Language.
		{[]string{"", "zh-Hans", "en-US,en;q=0.9"}, "zh-Hans", "Simplified Chinese (zh-Hans)"},
		{[]string{"", "", "zh-CN,zh;q=0.9,en;q=0.8"}, "zh-Hans", "Simplified Chinese (zh-Hans)"},
		{[]string{"", "", "zh-TW"}, "zh-Hant", "Traditional Chinese (zh-Hant)"},
		{[]string{"", "", "de-DE"}, "en", "English (en)"},
	} {
		tag, label := ResolveSupportedUILocale(tc.in...)
		if tag != tc.wantTag || label != tc.wantLabel {
			t.Errorf("ResolveSupportedUILocale(%q) = (%q, %q), want (%q, %q)", tc.in, tag, label, tc.wantTag, tc.wantLabel)
		}
	}
}
