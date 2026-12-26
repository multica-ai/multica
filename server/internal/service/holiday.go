package service

import (
	"embed"
	"encoding/json"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"time"
)

// Calendar kinds stored on autopilot_trigger.calendar (migration
// 1073_autopilot_trigger_calendar). With a non-none kind the dispatcher
// filters each cron occurrence by the holiday arrangement: workday fires on
// arrangement working days (Mon–Fri minus designated rest days, plus weekends
// swapped in by adjusted-workday schedules), holiday fires only on designated rest days. Day
// selection no longer comes from the cron's day-of-week text, which the editor
// pins to a documentation value for the readback panel.
const (
	CalendarNone    = "none"
	CalendarWorkday = "workday"
	CalendarHoliday = "holiday"
)

// IsValidCalendarKind reports whether s is a storable calendar kind.
func IsValidCalendarKind(s string) bool {
	switch s {
	case CalendarNone, CalendarWorkday, CalendarHoliday:
		return true
	}
	return false
}

// NormalizeCalendarKind maps absent or unknown stored values onto none — the
// read rule for zero-value inputs and legacy rows, mirroring
// the scheduler's normalizeStoredCalendar.
func NormalizeCalendarKind(s string) string {
	if IsValidCalendarKind(s) {
		return s
	}
	return CalendarNone
}

// CalendarRegionCN names the region whose statutory arrangement the embedded
// data carries. Coverage is a property of that data, so "today" in coverage
// math is always a China Standard Time date, independent of any trigger's
// timezone.
const CalendarRegionCN = "CN"

// Calendar coverage statuses — the four states the schedule editor renders.
const (
	CalendarStatusOK          = "ok"
	CalendarStatusExpiring    = "expiring"
	CalendarStatusStale       = "stale"
	CalendarStatusUnavailable = "unavailable"
)

// CalendarExpiringThresholdDays is the lead time at which coverage flips from
// ok to expiring (30 days by default).
const CalendarExpiringThresholdDays = 30

// calendarBadge values returned alongside calendar-filtered occurrences. The
// schedule editor maps them one-to-one onto the preview badges designed on
// Badge values: "swap" (blue, running because the weekend was swapped into a
// working day), "holiday" (green, running because it is a designated rest
// day), "tentative" (amber, beyond coverage where the workday kind degrades
// to Mon–Fri). Plain in-coverage runs carry "".
const (
	CalendarBadgeSwap      = "swap"
	CalendarBadgeHoliday   = "holiday"
	CalendarBadgeTentative = "tentative"
)

// Skip reasons for candidates a calendar filter rejected. Only
// arrangement-driven skips are reported — an ordinary weekend not firing is
// the expected default and must not surface as a footnote.
const (
	CalendarSkipOffday      = "offday"       // designated rest day skipped by the workday kind
	CalendarSkipSwapWorkday = "swap_workday" // swapped-in working day skipped by the holiday kind
	CalendarSkipRestWeekend = "rest_weekend" // ordinary weekend; never footnoted
)

// holiday-cn yearly files, vendored verbatim from
// https://github.com/NateScarlet/holiday-cn (MIT), which mirrors the State
// Council notices linked in each file's "papers" array. Add the next year's
// file (published each November) via a normal release train; the degradation
// rules below bridge the gap if a release lands late.
//
//go:embed holidaydata/*.json
var holidayDataFS embed.FS

type holidayDataFile struct {
	Year   int              `json:"year"`
	Papers []string         `json:"papers"`
	Days   []holidayDataDay `json:"days"`
}

type holidayDataDay struct {
	Name     string `json:"name"`
	Date     string `json:"date"` // YYYY-MM-DD
	IsOffDay bool   `json:"isOffDay"`
}

type holidayDay struct {
	OffDay bool
	Name   string
}

type holidayCalendar struct {
	days      map[string]holidayDay // keyed "2006-01-02"
	startDate time.Time
	endDate   time.Time // inclusive
}

var holidayCalendarOnce = sync.OnceValues(func() (*holidayCalendar, error) {
	return loadHolidayCalendar(holidayDataFS)
})

// embeddedHolidayCalendar returns the parsed embedded arrangement, or an
// error when the vendored data is unreadable — in which case coverage reports
// unavailable and every calendar-filtered query degrades per the run rules.
func embeddedHolidayCalendar() (*holidayCalendar, error) {
	return holidayCalendarOnce()
}

func loadHolidayCalendar(fsys fs.FS) (*holidayCalendar, error) {
	entries, err := fs.ReadDir(fsys, "holidaydata")
	if err != nil {
		return nil, fmt.Errorf("holiday calendar: read data dir: %w", err)
	}
	cal := &holidayCalendar{days: make(map[string]holidayDay)}
	start, end := time.Time{}, time.Time{}
	loaded := 0
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		raw, err := fs.ReadFile(fsys, "holidaydata/"+entry.Name())
		if err != nil {
			return nil, fmt.Errorf("holiday calendar: read %s: %w", entry.Name(), err)
		}
		var file holidayDataFile
		if err := json.Unmarshal(raw, &file); err != nil {
			return nil, fmt.Errorf("holiday calendar: parse %s: %w", entry.Name(), err)
		}
		// A year file with no days is a placeholder for an arrangement that
		// has not been announced yet; it extends nothing.
		if len(file.Days) == 0 {
			continue
		}
		loaded++
		for _, day := range file.Days {
			date, err := time.ParseInLocation("2006-01-02", day.Date, calendarZone())
			if err != nil {
				return nil, fmt.Errorf("holiday calendar: %s: bad date %q: %w", entry.Name(), day.Date, err)
			}
			key := day.Date
			if _, dup := cal.days[key]; dup {
				return nil, fmt.Errorf("holiday calendar: duplicate date %q", day.Date)
			}
			cal.days[key] = holidayDay{OffDay: day.IsOffDay, Name: day.Name}
			if start.IsZero() || date.Before(start) {
				start = date
			}
			if end.IsZero() || date.After(end) {
				end = date
			}
		}
	}
	if loaded == 0 {
		return nil, fmt.Errorf("holiday calendar: no yearly data loaded")
	}
	// A published year file covers its WHOLE year: days without an entry are
	// ordinary working days or ordinary weekends, not unknowns. The covered
	// range therefore runs Jan 1 .. Dec 31 of the outermost loaded years,
	// even though the files only list the special days (the last 2026 entry
	// is in October, yet 2026-11-15 is a perfectly known Wednesday).
	cal.startDate = time.Date(start.Year(), time.January, 1, 0, 0, 0, 0, calendarZone())
	cal.endDate = time.Date(end.Year(), time.December, 31, 0, 0, 0, 0, calendarZone())
	return cal, nil
}

// calendarZone resolves Asia/Shanghai for coverage math. The arrangement is
// China's, which has had no DST since 1991, so a fixed +08:00 fallback is
// exact if the tzdata entry is somehow missing.
var calendarZone = sync.OnceValue(func() *time.Location {
	if loc, err := time.LoadLocation("Asia/Shanghai"); err == nil {
		return loc
	}
	return time.FixedZone("UTC+8", 8*60*60)
})

// CalendarDayClassification describes one civil date against the embedded
// arrangement. Dates outside [startDate, endDate] are Unknown: the run rules
// degrade there, never guess.
type CalendarDayClassification struct {
	// Known is true when the date falls inside the covered range. Unknown
	// dates carry no other signal.
	Known bool
	// OffDay is a designated rest day: a statutory holiday or an arranged
	// consecutive rest day (statutory holiday or adjusted day off).
	OffDay bool
	// SwapWorkday is a weekend turned into a working day by the arrangement
	// (adjusted working weekend).
	SwapWorkday bool
	// HolidayName echoes the arrangement entry name (e.g. "春节"), "" for
	// ordinary days.
	HolidayName string
	// WorkDay is true when the date is a working day per the arrangement:
	// a Mon–Fri that is not a designated rest day, or a swapped-in weekend.
	WorkDay bool
}

// ClassifyCalendarDay classifies the civil date y-m-d. Only the date parts of
// the inputs matter; callers pass the local date of the occurrence they are
// judging (the trigger's timezone, since that is the clock the run fires on).
func ClassifyCalendarDay(year int, month time.Month, day int) CalendarDayClassification {
	cal, err := embeddedHolidayCalendar()
	if err != nil {
		return CalendarDayClassification{}
	}
	zone := calendarZone()
	civil := time.Date(year, month, day, 0, 0, 0, 0, zone)
	if civil.Before(cal.startDate) || civil.After(cal.endDate) {
		return CalendarDayClassification{}
	}
	entry, has := cal.days[civil.Format("2006-01-02")]
	weekday := civil.Weekday()
	cls := CalendarDayClassification{Known: true, HolidayName: entry.Name}
	if has && entry.OffDay {
		cls.OffDay = true
	}
	if has && !entry.OffDay && (weekday == time.Saturday || weekday == time.Sunday) {
		cls.SwapWorkday = true
	}
	cls.WorkDay = !cls.OffDay && (weekday >= time.Monday && weekday <= time.Friday || cls.SwapWorkday)
	return cls
}

// CalendarCoverage is the deployment-wide view of the embedded arrangement —
// the payload of the holiday-calendar status endpoint and of the preview
// response's calendar object.
type CalendarCoverage struct {
	Status        string `json:"status"`
	Region        string `json:"region"`
	CoverageStart string `json:"coverage_start"` // YYYY-MM-DD, "" when unavailable
	CoverageEnd   string `json:"coverage_end"`   // YYYY-MM-DD, "" when unavailable
	DaysRemaining *int   `json:"days_remaining"` // calendar days to coverage_end, nil when unavailable
}

// CalendarCoverageNow evaluates coverage at the current time.
func CalendarCoverageNow() CalendarCoverage {
	return CalendarCoverageAt(time.Now())
}

// CalendarCoverageAt evaluates coverage at now: ok while more than
// CalendarExpiringThresholdDays of arrangement remain covered, expiring
// inside the threshold, stale past the covered range, unavailable when the
// embedded data itself is unreadable. On the last covered day remaining is 0
// — still expiring, still covered; stale starts the day after.
func CalendarCoverageAt(now time.Time) CalendarCoverage {
	cov := CalendarCoverage{Region: CalendarRegionCN}
	cal, err := embeddedHolidayCalendar()
	if err != nil {
		cov.Status = CalendarStatusUnavailable
		return cov
	}
	zone := calendarZone()
	today := now.In(zone)
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, zone)
	// Coverage bounds and classification use the same civil-date zone.
	end, start := cal.endDate, cal.startDate
	cov.CoverageStart = start.Format("2006-01-02")
	cov.CoverageEnd = end.Format("2006-01-02")
	remaining := int(end.Sub(today).Hours() / 24)
	cov.DaysRemaining = &remaining
	switch {
	case today.Before(start) || remaining < 0:
		cov.Status = CalendarStatusStale
	case remaining <= CalendarExpiringThresholdDays:
		cov.Status = CalendarStatusExpiring
	default:
		cov.Status = CalendarStatusOK
	}
	return cov
}

// CalendarDecision is the verdict for one candidate occurrence.
type CalendarDecision struct {
	// Run is true when the occurrence survives the calendar filter.
	Run bool
	// Badge carries the preview annotation for runs; "" for a plain
	// in-coverage workday run. See the CalendarBadge* constants.
	Badge string
	// Skip names why a candidate was rejected, "" when the skip is an
	// expected default (an ordinary weekend in either view). See the
	// CalendarSkip* constants.
	Skip string
}

// DecideCalendarRun applies the run rules for `calendar` to one civil date.
//
// workday: in coverage, run on working days (badge swap for swapped-in
// weekends); beyond coverage degrade to Mon–Fri with the tentative badge —
// a future arrangement may still cancel those days, and the editor marks
// them 待定 rather than hiding them.
//
// holiday: in coverage, run only on designated rest days; beyond coverage
// degrade to NOT running at all — holiday schedules are bound to specific
// dates, so a wrong-day run is worse than a missed one, and there is no
// "tentative" state to show (degradation skips runs instead of estimating).
func DecideCalendarRun(calendar string, cls CalendarDayClassification, weekday time.Weekday) CalendarDecision {
	isWeekend := weekday == time.Saturday || weekday == time.Sunday
	switch calendar {
	case CalendarWorkday:
		if !cls.Known {
			if isWeekend {
				return CalendarDecision{Skip: CalendarSkipRestWeekend}
			}
			return CalendarDecision{Run: true, Badge: CalendarBadgeTentative}
		}
		if cls.OffDay {
			return CalendarDecision{Skip: CalendarSkipOffday}
		}
		if isWeekend && !cls.SwapWorkday {
			return CalendarDecision{Skip: CalendarSkipRestWeekend}
		}
		if cls.SwapWorkday {
			return CalendarDecision{Run: true, Badge: CalendarBadgeSwap}
		}
		return CalendarDecision{Run: true}
	case CalendarHoliday:
		if !cls.Known {
			// 暂不执行: no run, no badge, and no footnote-worthy skip —
			// silence is the degradation, not a per-day judgement.
			return CalendarDecision{}
		}
		if cls.OffDay {
			return CalendarDecision{Run: true, Badge: CalendarBadgeHoliday}
		}
		if cls.SwapWorkday {
			return CalendarDecision{Skip: CalendarSkipSwapWorkday}
		}
		return CalendarDecision{}
	default:
		// CalendarNone: no filtering — callers should not route here, but
		// the safe verdict is "run" so a kind typo can never silence a
		// schedule.
		return CalendarDecision{Run: true}
	}
}

// ValidateCalendarCron checks that a cron expression is compatible with a
// non-none calendar. Day selection belongs to the calendar, so day-of-month
// and month must stay wildcards; day-of-week must use the canonical
// documentation form the editor writes ("1-5" for workday, "*" for holiday)
// so the stored expression always equals what the readback panel shows.
// Minute/hour validity is the caller's existing cron-parse concern.
func ValidateCalendarCron(cronExpr, calendar string) error {
	if calendar == CalendarNone {
		return nil
	}
	if !IsValidCalendarKind(calendar) {
		return fmt.Errorf("unknown calendar kind %q", calendar)
	}
	fields := strings.Fields(cronExpr)
	if len(fields) != 5 {
		return fmt.Errorf("calendar filter requires a 5-field cron expression")
	}
	if fields[2] != "*" {
		return fmt.Errorf("calendar filter requires an unrestricted day-of-month field")
	}
	if fields[3] != "*" {
		return fmt.Errorf("calendar filter requires an unrestricted month field")
	}
	wantDow := "*"
	if calendar == CalendarWorkday {
		wantDow = "1-5"
	}
	if fields[4] != wantDow {
		return fmt.Errorf("calendar %q requires day-of-week %q", calendar, wantDow)
	}
	return nil
}

// snapshot copies the current counts so a window can be frozen at its last
// accepted run.
func (s CalendarSkips) snapshot() CalendarSkips {
	out := make(CalendarSkips, len(s))
	for k, v := range s {
		out[k] = v
	}
	return out
}

// CalendarOccurrence is one calendar-filtered upcoming run.
type CalendarOccurrence struct {
	At    time.Time
	Badge string
}

// calendarOccurrenceHardCap bounds returned occurrences. Rejected civil days
// do not consume this budget; they are skipped in one step.
const calendarOccurrenceHardCap = 8192

// enumerateCalendarOccurrences walks candidate occurrences of `expr` in
// `timezone` starting strictly after `after`, filters each through the
// calendar run rules, feeds accepted runs to `accept` (return false to stop
// scanning), and accumulates arrangement-driven skips into `skips` for the
// whole scan. The preview freezes the counts at its last accepted run.
func enumerateCalendarOccurrences(
	cronExpr, timezone, calendar string,
	after, until time.Time,
	skips CalendarSkips,
	accept func(occ CalendarOccurrence) bool,
	exclusions ...WeeklyExclusions,
) error {
	filter := weeklyExclusions(exclusions)
	if err := filter.Validate(cronExpr, calendar); err != nil {
		return err
	}
	if calendar != CalendarNone {
		// Structural precondition of calendar filtering: day-of-month and
		// month unrestricted, so the day decision truly belongs to the
		// calendar. Also enforced at save time by ValidateCalendarCron; the
		// preview endpoint surfaces the same error for arbitrary text.
		if err := validateCalendarCronFields(cronExpr); err != nil {
			return err
		}
		// Day-of-week text is documentation under a calendar; candidates
		// must come from every day or a swapped-in weekend day would never
		// even be considered. Rewriting the field for enumeration (never
		// storage) turns the base expression into the daily grid the run
		// rules filter.
		var err error
		cronExpr, err = rewriteDowWildcard(cronExpr)
		if err != nil {
			return err
		}
	}
	sched, loc, err := parseCronSchedule(cronExpr, timezone)
	if err != nil {
		return err
	}

	skipDays := map[string]bool{}
	accepted := 0
	cursor := after.In(loc)
	var coverageEnd string
	if calendar == CalendarHoliday || filter.Enabled() {
		cal, err := embeddedHolidayCalendar()
		if err != nil {
			return nil // Unavailable holiday data never permits a run.
		}
		coverageEnd = cal.endDate.Format("2006-01-02")
		// Unknown dates before coverage do not imply that all future dates
		// are unknown. Jump directly to the first covered trigger-local day.
		start := time.Date(cal.startDate.Year(), cal.startDate.Month(), cal.startDate.Day(), 0, 0, 0, 0, loc)
		if cursor.Before(start) {
			cursor = start.Add(-time.Nanosecond)
		}
	}
	for accepted < calendarOccurrenceHardCap {
		next := sched.Next(cursor)
		if next.IsZero() || (!until.IsZero() && next.After(until)) {
			break
		}
		local := next.In(loc)
		if coverageEnd != "" && local.Format("2006-01-02") > coverageEnd {
			break
		}
		cls := ClassifyCalendarDay(local.Year(), local.Month(), local.Day())
		decision := DecideCalendarRun(calendar, cls, local.Weekday())
		if filter.Enabled() {
			decision = filter.Decide(cls)
		}
		if decision.Run {
			accepted++
			if !accept(CalendarOccurrence{At: next.UTC(), Badge: decision.Badge}) {
				break
			}
		} else if decision.Skip != "" {
			// Count skipped DAYS, not occurrences: an every-30-minutes
			// schedule should footnote the actual skipped statutory holidays, not duplicates.
			key := decision.Skip + "|" + local.Format("2006-01-02")
			if !skipDays[key] {
				skipDays[key] = true
				skips[decision.Skip]++
			}
		}
		cursor = next
		if !decision.Run {
			// All slots on this civil date share the verdict. Move to the
			// end of the local day, preserving the next day's midnight slot.
			// Do not add 24h: DST days can have 23 or 25 hours.
			cursor = time.Date(local.Year(), local.Month(), local.Day(), 23, 59, 59, 999999999, loc)
		}
	}
	return nil
}

// validateCalendarCronFields enforces the structural precondition of calendar
// filtering: day-of-month and month unrestricted, so the day decision truly
// belongs to the calendar.
func validateCalendarCronFields(cronExpr string) error {
	fields := strings.Fields(cronExpr)
	if len(fields) != 5 {
		return fmt.Errorf("calendar filter requires a 5-field cron expression")
	}
	if fields[2] != "*" || fields[3] != "*" {
		return fmt.Errorf("calendar filter requires unrestricted day-of-month and month fields")
	}
	return nil
}

// rewriteDowWildcard returns expr with its day-of-week field replaced by "*".
// The input must already be a 5-field expression.
func rewriteDowWildcard(cronExpr string) (string, error) {
	fields := strings.Fields(cronExpr)
	if len(fields) != 5 {
		return "", fmt.Errorf("calendar filter requires a 5-field cron expression")
	}
	fields[4] = "*"
	return strings.Join(fields, " "), nil
}
