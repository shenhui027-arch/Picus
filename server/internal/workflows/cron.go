package workflows

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// CronSchedule is a parsed standard 5-field cron expression:
//
//	<minute 0-59> <hour 0-23> <day-of-month 1-31> <month 1-12> <day-of-week 0-7 (0 and 7 = Sunday)>
//
// Supported field syntax: *, */n, a, a-b, a-b/n, a/n, and comma-separated lists of these.
// Standard Vixie cron DOM/DOW matching applies: when both DOM and DOW are restricted (neither is
// unrestricted *), a day matches if either DOM or DOW matches; otherwise both must match.
type CronSchedule struct {
	minute  uint64
	hour    uint64
	dom     uint64
	month   uint64
	dow     uint64
	domWild bool
	dowWild bool
}

var (
	cronMonthNames = map[string]int{
		"JAN": 1, "FEB": 2, "MAR": 3, "APR": 4, "MAY": 5, "JUN": 6,
		"JUL": 7, "AUG": 8, "SEP": 9, "OCT": 10, "NOV": 11, "DEC": 12,
	}
	cronDOWNames = map[string]int{
		"SUN": 0, "MON": 1, "TUE": 2, "WED": 3, "THU": 4, "FRI": 5, "SAT": 6,
	}
	// Leap-year day counts per month (1..12) to reject impossible dates such as Feb 30.
	maxDaysInMonth = [13]int{0, 31, 29, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}
)

// ParseCron parses a standard 5-field cron expression.
func ParseCron(expr string) (CronSchedule, error) {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return CronSchedule{}, fmt.Errorf("cron must have 5 fields, got %d", len(fields))
	}
	minute, _, err := parseCronField(fields[0], 0, 59, nil, false)
	if err != nil {
		return CronSchedule{}, fmt.Errorf("cron minute: %w", err)
	}
	hour, _, err := parseCronField(fields[1], 0, 23, nil, false)
	if err != nil {
		return CronSchedule{}, fmt.Errorf("cron hour: %w", err)
	}
	dom, domWild, err := parseCronField(fields[2], 1, 31, nil, false)
	if err != nil {
		return CronSchedule{}, fmt.Errorf("cron day-of-month: %w", err)
	}
	month, _, err := parseCronField(fields[3], 1, 12, cronMonthNames, false)
	if err != nil {
		return CronSchedule{}, fmt.Errorf("cron month: %w", err)
	}
	dow, dowWild, err := parseCronField(fields[4], 0, 7, cronDOWNames, true)
	if err != nil {
		return CronSchedule{}, fmt.Errorf("cron day-of-week: %w", err)
	}
	sched := CronSchedule{
		minute:  minute,
		hour:    hour,
		dom:     dom,
		month:   month,
		dow:     dow,
		domWild: domWild,
		dowWild: dowWild,
	}
	if !sched.hasPossibleDate() {
		return CronSchedule{}, fmt.Errorf("cron matches no valid calendar date")
	}
	return sched, nil
}

func (s CronSchedule) hasPossibleDate() bool {
	if s.domWild || !s.dowWild {
		return true
	}
	for m := 1; m <= 12; m++ {
		if s.month&(uint64(1)<<m) == 0 {
			continue
		}
		for d := 1; d <= maxDaysInMonth[m]; d++ {
			if s.dom&(uint64(1)<<d) != 0 {
				return true
			}
		}
	}
	return false
}

func parseCronField(raw string, minVal, maxVal int, names map[string]int, mapSevenToZero bool) (uint64, bool, error) {
	if raw == "" {
		return 0, false, fmt.Errorf("empty field")
	}
	parts := strings.Split(raw, ",")
	var mask uint64
	wildcard := len(parts) == 1 && (parts[0] == "*" || strings.HasPrefix(parts[0], "*/"))
	for _, part := range parts {
		if part == "" {
			return 0, false, fmt.Errorf("empty list element")
		}
		var base string
		step := 1
		if slash := strings.IndexByte(part, '/'); slash >= 0 {
			if strings.IndexByte(part[slash+1:], '/') >= 0 {
				return 0, false, fmt.Errorf("invalid step syntax %q", part)
			}
			base = part[:slash]
			stepVal, err := strconv.Atoi(part[slash+1:])
			if err != nil || stepVal <= 0 {
				return 0, false, fmt.Errorf("invalid step %q", part[slash+1:])
			}
			step = stepVal
		} else {
			base = part
		}
		start, end, err := parseCronRange(base, minVal, maxVal, names, strings.Contains(part, "/"))
		if err != nil {
			return 0, false, err
		}
		for v := start; v <= end; v += step {
			bit := v
			if mapSevenToZero && bit == 7 {
				bit = 0
			}
			mask |= uint64(1) << bit
		}
	}
	if mask == 0 {
		return 0, false, fmt.Errorf("field matches no values")
	}
	return mask, wildcard, nil
}

func parseCronRange(base string, minVal, maxVal int, names map[string]int, hasStep bool) (int, int, error) {
	if base == "*" {
		return minVal, maxVal, nil
	}
	if dash := strings.IndexByte(base, '-'); dash >= 0 {
		if strings.IndexByte(base[dash+1:], '-') >= 0 {
			return 0, 0, fmt.Errorf("invalid range %q", base)
		}
		start, err := parseCronAtom(base[:dash], minVal, maxVal, names)
		if err != nil {
			return 0, 0, err
		}
		end, err := parseCronAtom(base[dash+1:], minVal, maxVal, names)
		if err != nil {
			return 0, 0, err
		}
		if start > end {
			return 0, 0, fmt.Errorf("range start %d exceeds end %d", start, end)
		}
		return start, end, nil
	}
	val, err := parseCronAtom(base, minVal, maxVal, names)
	if err != nil {
		return 0, 0, err
	}
	if hasStep {
		return val, maxVal, nil
	}
	return val, val, nil
}

func parseCronAtom(token string, minVal, maxVal int, names map[string]int) (int, error) {
	if token == "" {
		return 0, fmt.Errorf("missing value")
	}
	if names != nil {
		if v, ok := names[strings.ToUpper(token)]; ok {
			return v, nil
		}
	}
	v, err := strconv.Atoi(token)
	if err != nil {
		return 0, fmt.Errorf("invalid value %q", token)
	}
	if v < minVal || v > maxVal {
		return 0, fmt.Errorf("value %d out of range [%d,%d]", v, minVal, maxVal)
	}
	return v, nil
}

func (s CronSchedule) matchDay(t time.Time) bool {
	domMatch := s.dom&(uint64(1)<<t.Day()) != 0
	dowMatch := s.dow&(uint64(1)<<int(t.Weekday())) != 0
	if !s.domWild && !s.dowWild {
		return domMatch || dowMatch
	}
	return domMatch && dowMatch
}

// Next returns the earliest instant strictly after after that matches the schedule in loc.
// Advancement across hours and minutes is strictly monotonic so DST spring-forward skips
// nonexistent wall-clock times and DST fall-back never loops.
func (s CronSchedule) Next(after time.Time, loc *time.Location) (time.Time, error) {
	if loc == nil {
		loc = time.UTC
	}
	// Advance to the next whole minute strictly after after in monotonic time.
	base := after.In(loc)
	rem := time.Duration(base.Second())*time.Second + time.Duration(base.Nanosecond())
	t := base.Add(-rem).Add(time.Minute)
	limitYear := t.Year() + 8

	for t.Year() <= limitYear {
		if s.month&(uint64(1)<<int(t.Month())) == 0 {
			next := time.Date(t.Year(), t.Month()+1, 1, 0, 0, 0, 0, loc)
			if !next.After(t) {
				next = t.Add(24 * time.Hour)
			}
			t = next
			continue
		}
		if !s.matchDay(t) {
			next := time.Date(t.Year(), t.Month(), t.Day()+1, 0, 0, 0, 0, loc)
			if !next.After(t) {
				next = t.Add(time.Hour)
			}
			t = next
			continue
		}
		if s.hour&(uint64(1)<<t.Hour()) == 0 {
			step := time.Duration(60-t.Minute()) * time.Minute
			if step <= 0 {
				step = time.Hour
			}
			t = t.Add(step)
			continue
		}
		if s.minute&(uint64(1)<<t.Minute()) == 0 {
			t = t.Add(time.Minute)
			continue
		}
		return t, nil
	}
	return time.Time{}, fmt.Errorf("no matching cron run found within 8 years")
}

// NextN returns the next count matching instants strictly after after in loc.
func (s CronSchedule) NextN(after time.Time, loc *time.Location, count int) ([]time.Time, error) {
	if count <= 0 {
		return []time.Time{}, nil
	}
	runs := make([]time.Time, 0, count)
	cursor := after
	for range count {
		next, err := s.Next(cursor, loc)
		if err != nil {
			return nil, err
		}
		runs = append(runs, next)
		cursor = next
	}
	return runs, nil
}

// resolveLocation returns the time.Location for zone, falling back to fallback and then UTC.
func resolveLocation(zone, fallback string) (*time.Location, string, error) {
	name := strings.TrimSpace(zone)
	if name == "" {
		name = strings.TrimSpace(fallback)
	}
	if name == "" {
		return time.UTC, "UTC", nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, "", err
	}
	return loc, name, nil
}
