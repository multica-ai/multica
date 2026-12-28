package service

import (
	"encoding/json"
	"time"
)

// CheckinQuietHours is a recurring local wall-clock interval, not a UTC offset.
type CheckinQuietHours struct {
	Enabled  bool   `json:"enabled"`
	Start    string `json:"start"`
	End      string `json:"end"`
	Timezone string `json:"timezone"`
}

func (h CheckinQuietHours) Valid() bool {
	if h.Start == h.End || h.Timezone == "" || h.Timezone == "Local" {
		return false
	}
	for _, v := range []string{h.Start, h.End} {
		if _, err := time.Parse("15:04", v); err != nil || len(v) != 5 {
			return false
		}
	}
	return ValidateTimezone(h.Timezone) == nil
}

func (h *CheckinQuietHours) JSON() []byte {
	if h == nil {
		return nil
	}
	data, _ := json.Marshal(h)
	return data
}

func ProjectQuietHours(data []byte) CheckinQuietHours {
	var h CheckinQuietHours
	if len(data) > 0 {
		_ = json.Unmarshal(data, &h)
	}
	return h
}

// Resolve a local minute against the constant-offset spans surrounding it.
// Both spans match during a fold. A gap ends at the transition itself.
func quietBoundary(wall time.Time, loc *time.Location, last bool) time.Time {
	var match time.Time
	for cursor := wall.Add(-24 * time.Hour); cursor.Before(wall.Add(24 * time.Hour)); {
		local := cursor.In(loc)
		_, offset := local.Zone()
		start, end := local.ZoneBounds()
		candidate := wall.Add(-time.Duration(offset) * time.Second)
		if candidate.Before(start) {
			if match.IsZero() {
				return start.UTC()
			}
			break
		}
		if end.IsZero() || candidate.Before(end) {
			match = candidate
			if !last || end.IsZero() {
				break
			}
		}
		if !end.After(cursor) {
			break
		}
		cursor = end
	}
	return match
}

// Boundary returns the end when quiet, otherwise the next start. Calendar
// arithmetic uses UTC as a wall-clock representation until each endpoint is resolved.
func (h CheckinQuietHours) Boundary(at time.Time) (quiet bool, boundary time.Time) {
	if !h.Enabled {
		return false, time.Time{}
	}
	loc, err := time.LoadLocation(h.Timezone)
	if err != nil {
		return false, time.Time{}
	}
	y, m, d := at.In(loc).Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	from, _ := time.Parse("15:04", h.Start)
	to, _ := time.Parse("15:04", h.End)
	begin := day.Add(time.Duration(from.Hour()*60+from.Minute()) * time.Minute)
	finish := day.Add(time.Duration(to.Hour()*60+to.Minute()) * time.Minute)
	if h.End < h.Start {
		finish = finish.AddDate(0, 0, 1)
	}
	for i := -1; i <= 1; i++ {
		start := quietBoundary(begin.AddDate(0, 0, i), loc, false)
		end := quietBoundary(finish.AddDate(0, 0, i), loc, true)
		if !end.After(at) || !end.After(start) {
			continue
		}
		if at.Before(start) {
			return false, start
		}
		return true, end
	}
	return false, time.Time{}
}

func (h CheckinQuietHours) Next(candidate time.Time) time.Time {
	if quiet, end := h.Boundary(candidate); quiet {
		return end
	}
	return candidate
}

// WindowEndingIn returns the latest quiet window [start, end) whose end falls
// within [from, to] (inclusive on both bounds). Used by schedulers to defer
// occurrences that landed inside a quiet window to its end timestamp.
func (h CheckinQuietHours) WindowEndingIn(from, to time.Time) (start, end time.Time, ok bool) {
	if !h.Enabled || to.Before(from) {
		return time.Time{}, time.Time{}, false
	}
	loc, err := time.LoadLocation(h.Timezone)
	if err != nil {
		return time.Time{}, time.Time{}, false
	}
	y, m, d := to.In(loc).Date()
	day := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	fromClock, _ := time.Parse("15:04", h.Start)
	toClock, _ := time.Parse("15:04", h.End)
	begin := day.Add(time.Duration(fromClock.Hour()*60+fromClock.Minute()) * time.Minute)
	finish := day.Add(time.Duration(toClock.Hour()*60+toClock.Minute()) * time.Minute)
	// Anchor finish on to's local date so the i = -1, 0, 1 loop checks windows
	// ending on day-1, day, and day+1 for both same-day and overnight schedules.
	if h.End < h.Start {
		begin = begin.AddDate(0, 0, -1)
	}
	for i := -1; i <= 1; i++ {
		s := quietBoundary(begin.AddDate(0, 0, i), loc, false)
		e := quietBoundary(finish.AddDate(0, 0, i), loc, true)
		if !e.After(s) {
			continue
		}
		if !e.Before(from) && !e.After(to) {
			if !ok || e.After(end) {
				start, end, ok = s, e, true
			}
		}
	}
	return start, end, ok
}
