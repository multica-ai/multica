package handler

import (
	"net/http"
	"strconv"
	"time"

	"github.com/multica-ai/multica/server/internal/service"
)

// Rejection codes let the editor say which input is at fault: a timezone the
// server's tzdata does not know is not the user's cron being wrong, and the
// two are fixed in different controls.
const (
	cronPreviewInvalidCron     = "invalid_cron"
	cronPreviewInvalidTimezone = "invalid_timezone"
	// Calendar-preview codes: an unknown calendar kind is a client bug in the
	// kind selector, while an expression the calendar cannot filter (pinned
	// day-of-month, or a day-of-week text that disagrees with the kind) is
	// fixed in the cron control.
	cronPreviewInvalidCalendar      = "invalid_calendar"
	cronPreviewCronCalendarMismatch = "invalid_cron_for_calendar"
)

func writeCronPreviewError(w http.ResponseWriter, code, msg string) {
	writeJSON(w, http.StatusBadRequest, map[string]any{"error": msg, "code": code})
}

// calendarPreviewOccurrence annotates one preview run for the schedule
// editor. Badge is service.CalendarBadge* ("swap" / "holiday" / "tentative")
// or null for a plain in-coverage run.
type calendarPreviewOccurrence struct {
	At    string  `json:"at"`
	Badge *string `json:"badge"`
}

// calendarPreviewSection is the "calendar" object added to the preview
// response when the request carries a non-none calendar parameter.
type calendarPreviewSection struct {
	Kind          string                      `json:"kind"`
	Status        string                      `json:"status"`
	Region        string                      `json:"region"`
	CoverageStart string                      `json:"coverage_start"`
	CoverageEnd   string                      `json:"coverage_end"`
	DaysRemaining *int                        `json:"days_remaining"`
	Items         []calendarPreviewOccurrence `json:"items"`
	Skipped       map[string]int              `json:"skipped"`
}

// CronPreview computes the next occurrences of a candidate cron expression
// so schedule editors can show an authoritative preview before saving.
// Compute-only: workspace membership is enforced by the router group and no
// other resource is touched.
//
// With the optional `calendar` query parameter (workday | holiday) the
// occurrences are additionally filtered through the holiday arrangement and
// the response carries a `calendar` section with per-run badges and
// arrangement-driven skip counts. Without it the response is exactly the
// legacy shape, so existing clients are untouched.
func (h *Handler) CronPreview(w http.ResponseWriter, r *http.Request) {
	expr := r.URL.Query().Get("expr")
	if expr == "" {
		writeCronPreviewError(w, cronPreviewInvalidCron, "expr is required")
		return
	}
	tz := r.URL.Query().Get("tz")
	if tz == "" {
		tz = "UTC"
	}
	if err := service.ValidateTimezone(tz); err != nil {
		writeCronPreviewError(w, cronPreviewInvalidTimezone, err.Error())
		return
	}

	// Absent, empty and "none" all mean the legacy unfiltered preview.
	calendar := service.CalendarNone
	if raw := r.URL.Query().Get("calendar"); raw != "" && raw != service.CalendarNone {
		if !service.IsValidCalendarKind(raw) {
			writeCronPreviewError(w, cronPreviewInvalidCalendar, "calendar must be none, workday or holiday")
			return
		}
		calendar = raw
		if err := service.ValidateCalendarCron(expr, calendar); err != nil {
			writeCronPreviewError(w, cronPreviewCronCalendarMismatch, err.Error())
			return
		}
	}

	filter := service.WeeklyExclusions{}
	for key, target := range map[string]*bool{"exclude_holidays": &filter.ExcludeHolidays, "exclude_swap_workdays": &filter.ExcludeSwapWorkdays} {
		if raw, ok := r.URL.Query()[key]; ok {
			if len(raw) != 1 || (raw[0] != "true" && raw[0] != "false") {
				writeCronPreviewError(w, "invalid_exclusions", key+" must be true or false")
				return
			}
			*target, _ = strconv.ParseBool(raw[0])
		}
	}
	if err := filter.Validate(expr, calendar); err != nil {
		writeCronPreviewError(w, "invalid_exclusions", err.Error())
		return
	}
	const previewCount = 3
	// A syntactically valid expression that never fires comes back as a short (or
	// empty) slice, not an error: the editor tells "never runs" from "your cron is
	// wrong" by the status code.
	occurrences, skips, err := service.NextCalendarOccurrencesAfter(
		expr, tz, calendar, time.Now().UTC(), previewCount, filter)
	if err != nil {
		writeCronPreviewError(w, cronPreviewInvalidCron, err.Error())
		return
	}
	nextRuns := make([]string, 0, len(occurrences))
	items := make([]calendarPreviewOccurrence, 0, len(occurrences))
	for _, occ := range occurrences {
		nextRuns = append(nextRuns, occ.At.Format(time.RFC3339))
		badge := occ.Badge
		var badgePtr *string
		if badge != "" {
			badgePtr = &badge
		}
		items = append(items, calendarPreviewOccurrence{
			At:    occ.At.Format(time.RFC3339),
			Badge: badgePtr,
		})
	}
	if calendar == service.CalendarNone && !filter.Enabled() {
		writeJSON(w, http.StatusOK, map[string]any{"next_runs": nextRuns})
		return
	}
	coverage := service.CalendarCoverageNow()
	if filter.Enabled() {
		calendar = "weekly"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"next_runs": nextRuns,
		"calendar": calendarPreviewSection{
			Kind:          calendar,
			Status:        coverage.Status,
			Region:        service.CalendarRegionCN,
			CoverageStart: coverage.CoverageStart,
			CoverageEnd:   coverage.CoverageEnd,
			DaysRemaining: coverage.DaysRemaining,
			Items:         items,
			Skipped:       skippedCountsForView(calendar, skips),
		},
	})
}

// skippedCountsForView projects the raw skip counts onto the footnote the
// view needs: the workday view footnotes skipped statutory holidays, while the
// holiday view footnotes skipped adjusted working weekends. Ordinary weekend
// skips are expected defaults in both views and stay out of the response.
func skippedCountsForView(calendar string, skips service.CalendarSkips) map[string]int {
	out := map[string]int{"offday": 0, "swap_workday": 0}
	switch calendar {
	case "weekly":
		out[service.CalendarSkipOffday] = skips.Count(service.CalendarSkipOffday)
		out[service.CalendarSkipSwapWorkday] = skips.Count(service.CalendarSkipSwapWorkday)
	case service.CalendarWorkday:
		out[service.CalendarSkipOffday] = skips.Count(service.CalendarSkipOffday)
	case service.CalendarHoliday:
		out[service.CalendarSkipSwapWorkday] = skips.Count(service.CalendarSkipSwapWorkday)
	}
	return out
}

// HolidayCalendarStatus reports the coverage state of the embedded holiday
// arrangement — the four-state signal behind the editor's data status row.
// Compute-only and workspace-membership-gated like CronPreview.
func (h *Handler) HolidayCalendarStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, service.CalendarCoverageNow())
}
