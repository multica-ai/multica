package service

import (
	"fmt"
	"strconv"
	"strings"
)

// WeeklyExclusions only removes cron candidates; it never broadens weekdays.
type WeeklyExclusions struct {
	ExcludeHolidays     bool `json:"exclude_holidays"`
	ExcludeSwapWorkdays bool `json:"exclude_swap_workdays"`
}

func (f WeeklyExclusions) Enabled() bool { return f.ExcludeHolidays || f.ExcludeSwapWorkdays }
func weeklyExclusions(filters []WeeklyExclusions) WeeklyExclusions {
	if len(filters) == 0 {
		return WeeklyExclusions{}
	}
	return filters[0]
}

// Validate restricts this additive feature to the weekly editor's numeric day list.
func (f WeeklyExclusions) Validate(expr, calendar string) error {
	if !f.Enabled() {
		return nil
	}
	if calendar != CalendarNone {
		return fmt.Errorf("weekly exclusions require calendar none")
	}
	fields := strings.Fields(expr)
	if len(fields) != 5 || fields[2] != "*" || fields[3] != "*" {
		return fmt.Errorf("weekly exclusions require weekly cron")
	}
	seen := map[int]bool{}
	for _, raw := range strings.Split(fields[4], ",") {
		bounds := strings.Split(raw, "-")
		lo, err := strconv.Atoi(bounds[0])
		hi := lo
		if err != nil || len(bounds) > 2 {
			return fmt.Errorf("invalid weekly weekday list")
		}
		if len(bounds) == 2 {
			hi, err = strconv.Atoi(bounds[1])
		}
		if err != nil || lo < 0 || hi > 6 || lo > hi {
			return fmt.Errorf("weekly weekdays must be within 0-6")
		}
		for day := lo; day <= hi; day++ {
			if seen[day] {
				return fmt.Errorf("weekly weekdays must be distinct")
			}
			seen[day] = true
		}
	}
	return nil
}
func (f WeeklyExclusions) Decide(cls CalendarDayClassification) CalendarDecision {
	if !cls.Known {
		return CalendarDecision{}
	}
	if f.ExcludeHolidays && cls.OffDay {
		return CalendarDecision{Skip: CalendarSkipOffday}
	}
	if f.ExcludeSwapWorkdays && cls.SwapWorkday {
		return CalendarDecision{Skip: CalendarSkipSwapWorkday}
	}
	if cls.OffDay {
		return CalendarDecision{Run: true, Badge: CalendarBadgeHoliday}
	}
	if cls.SwapWorkday {
		return CalendarDecision{Run: true, Badge: CalendarBadgeSwap}
	}
	return CalendarDecision{Run: true}
}
